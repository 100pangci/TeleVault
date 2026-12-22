package vault

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf16"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
	"televault/internal/storage"
)

// Preview handles share the existing durable message table, but are never
// request IDs and can never authorize a write. No schema change is necessary.
const archivePreviewPrefix = "preview:"
const archivePageBudget = 3000

type archiveAllResult struct {
	Tasks, Files, Targets int
}

// Explicit bulk retry is owner/admin-only. It wakes existing eligible jobs,
// reopens declined requests, and refreshes the current pending prompt. It
// never approves a mount or changes any task's state.
func (s *service) archiveAll(ctx context.Context, user int64) (archiveAllResult, error) {
	var out archiveAllResult
	if s.q.DB == nil {
		return out, errStorage
	}
	if user != 0 && (user <= 0 || user != s.Owner) {
		return out, errUnauthorized
	}
	s.archiveMu.RLock()
	defer s.archiveMu.RUnlock()
	s.promptMu.Lock()
	defer s.promptMu.Unlock()
	tx, err := s.q.BeginTx(ctx, nil)
	if err != nil {
		return out, err
	}
	defer tx.Rollback()
	const eligible = "state IN ('STAGED','WAITING_FOR_VOLUME') AND error<>'archive_refused'"
	if err = tx.QueryRowContext(ctx, `SELECT count(*),count(DISTINCT backend) FROM jobs WHERE `+eligible).Scan(&out.Tasks, &out.Targets); err != nil {
		return out, err
	}
	if err = tx.QueryRowContext(ctx, `SELECT count(*) FROM files JOIN jobs ON job=jobs.id WHERE receipt IS NULL AND `+eligible).Scan(&out.Files); err != nil {
		return out, err
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM archive_holds WHERE job IN (SELECT id FROM jobs WHERE `+eligible+`)`); err != nil {
		return out, err
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM archive_requests WHERE state='declined' AND target IN (SELECT backend FROM jobs WHERE `+eligible+`)`); err != nil {
		return out, err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE archive_requests SET notified=0 WHERE state='pending' AND target IN (SELECT backend FROM jobs WHERE `+eligible+`)`); err != nil {
		return out, err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE jobs SET due=0,error=CASE WHEN error='archive_held' THEN '' ELSE error END,updated=unixepoch() WHERE `+eligible); err != nil {
		return out, err
	}
	if err = tx.Commit(); err != nil {
		return out, err
	}
	clear(s.archivePreviewText)
	s.eventsLog.emit("archive_all", "")
	return out, nil
}

// Move exactly one live pending or preview message to the new revision in
// the same SQLite transaction as replacing the request. A crash before
// editing leaves a recoverable handle and an unnotified, new request.
func (s *service) replaceArchiveRequest(ctx context.Context, old, next confirmation) error {
	tx, e := s.q.BeginTx(ctx, nil)
	if e != nil {
		return e
	}
	defer tx.Rollback()
	if s.bot != nil && s.Owner > 0 {
		_, e = tx.ExecContext(ctx, `UPDATE archive_prompt_messages SET request=?,due=0 WHERE bot=? AND chat=? AND msg=(
   SELECT msg FROM archive_prompt_messages WHERE bot=? AND chat=? AND (
    request=? OR (request=? AND EXISTS (SELECT 1 FROM archive_requests WHERE id=? AND state='pending'))
   ) ORDER BY request LIKE 'preview:%',msg DESC LIMIT 1)`,
			next.ID, s.bot.ID(), s.Owner, s.bot.ID(), s.Owner, archivePreviewPrefix+next.Target, old.ID, old.ID)
		if e != nil {
			return e
		}
	}
	if e = changed(tx.ExecContext(ctx, `INSERT INTO archive_requests(target,id,identity,manifest,state) VALUES(?,?,?,?,'pending')
		ON CONFLICT(target) DO UPDATE SET id=excluded.id,identity=excluded.identity,manifest=excluded.manifest,state='pending',notified=0,write_after_ms=0,delivery_by_ms=0
		WHERE archive_requests.id=?`, next.Target, next.ID, next.identity, next.manifest, old.ID)); e != nil {
		return e
	}
	if e = tx.Commit(); e != nil {
		return e
	}
	delete(s.archivePreviewText, archivePreviewPrefix+next.Target)
	return nil
}

func archiveShort(s string, size int) string {
	// Names are untrusted Telegram/file metadata. Keep each name on one line
	// and avoid letting it imitate the controls or the prompt header.
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.In(r, unicode.Cf) {
			return ' '
		}
		return r
	}, s)
	runes := []rune(s)
	if len(runes) > size {
		return string(runes[:size-1]) + "…"
	}
	return s
}

// Pack as many names as fit in a single message; keep ample room for the
// localized heading, path, totals, and page instructions.
func archivePages(b batch) [][]string {
	var pages [][]string
	var lines []string
	units := 0
	for i, r := range b {
		line := fmt.Sprintf("%d. %s · %s\n", i+1, archiveShort(r.Name, 160), formatBytes(r.Size))
		n := len(utf16.Encode([]rune(line)))
		if len(lines) > 0 && units+n > archivePageBudget {
			pages = append(pages, lines)
			lines = nil
			units = 0
		}
		lines = append(lines, line)
		units += n
	}
	if len(lines) > 0 {
		pages = append(pages, lines)
	}
	return pages
}

func archivePromptView(l Lang, c confirmation, b batch, page int, preview bool) (string, *models.InlineKeyboardMarkup, error) {
	parts := archivePages(b)
	pages := len(parts)
	if page < 0 || page >= pages {
		return "", nil, invalid
	}
	heading := "archive_batch_title"
	if preview {
		heading = "archive_preview_title"
	}
	var out strings.Builder
	totals := text(l, "archive_batch_size", len(b), formatBytes(b.size()), formatBytes(c.Free))
	if preview {
		totals = text(l, "archive_preview_size", len(b), formatBytes(b.size()))
	}
	fmt.Fprintf(&out, "%s\n%s\n", text(l, heading, archiveShort(c.Target+" · "+c.Path, 250)), totals)
	out.WriteString("\n")
	for _, line := range parts[page] {
		out.WriteString(line)
	}
	out.WriteString("\n" + text(l, "archive_batch_page", page+1, pages))
	if preview {
		out.WriteString("\n" + text(l, "archive_preview_hint"))
	} else {
		out.WriteString("\n" + text(l, "archive_batch_hint"))
	}
	markup := emptyKeyboard()
	if !preview {
		markup.InlineKeyboard = append(markup.InlineKeyboard, []models.InlineKeyboardButton{
			{Text: text(l, "archive_batch_confirm", len(b)), CallbackData: "storage_confirm " + c.ID},
			{Text: text(l, "archive_batch_decline"), CallbackData: "storage_decline " + c.ID},
		})
	}
	var nav []models.InlineKeyboardButton
	pageAction := "storage_page " + c.ID + " "
	if preview {
		pageAction = "storage_preview_page "
	}
	if page > 0 {
		nav = append(nav, models.InlineKeyboardButton{Text: "‹", CallbackData: pageAction + strconv.Itoa(page-1)})
	}
	if page+1 < pages {
		nav = append(nav, models.InlineKeyboardButton{Text: "›", CallbackData: pageAction + strconv.Itoa(page+1)})
	}
	if len(nav) > 0 {
		markup.InlineKeyboard = append(markup.InlineKeyboard, nav)
	}
	return out.String(), markup, nil
}

func (s *service) archiveHandle(request string) (archivePrompt, error) {
	p := archivePrompt{request: request, bot: s.bot.ID(), chat: s.Owner}
	err := s.q.QueryRow(`SELECT msg FROM archive_prompt_messages WHERE request=? AND bot=? AND chat=? ORDER BY msg DESC LIMIT 1`, request, p.bot, p.chat).Scan(&p.msg)
	return p, err
}

func (s *service) editArchiveMessage(ctx context.Context, p archivePrompt, msg string, markup *models.InlineKeyboardMarkup) error {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	_, e := s.bot.EditMessageText(ctx, &bot.EditMessageTextParams{ChatID: p.chat, MessageID: p.msg, Text: msg, ReplyMarkup: markup})
	if telegramBadRequest(e, "message is not modified") {
		return nil
	}
	return e
}

// Reuse the message if it still exists; ordinary network errors are retried
// in place. Only a genuinely missing/uneditable handle permits a new message.
func (s *service) updateArchiveMessage(ctx context.Context, p archivePrompt, msg string, markup *models.InlineKeyboardMarkup) (bool, error) {
	e := s.editArchiveMessage(ctx, p, msg, markup)
	if e == nil {
		return true, nil
	}
	if telegramBadRequest(e, "message to edit not found") {
		_, e = s.q.ExecContext(ctx, `DELETE FROM archive_prompt_messages WHERE bot=? AND chat=? AND msg=? AND request=?`, p.bot, p.chat, p.msg, p.request)
		return false, e
	}
	if telegramBadRequest(e, "message can't be edited") || telegramBadRequest(e, "message can not be edited") {
		_, e = s.q.ExecContext(ctx, `UPDATE archive_prompt_messages SET request='closed:'||request,due=0 WHERE bot=? AND chat=? AND msg=? AND request=?`, p.bot, p.chat, p.msg, p.request)
		return false, e
	}
	return false, e
}

// Called under promptMu. The edit is idempotent and can retry after a crash;
// a new send retains the existing reservation-before-I/O protection.
func (s *service) sendRequest(ctx context.Context, c confirmation, b batch) {
	msg, markup, e := archivePromptView(s.userLang(ctx, s.Owner), c, b, 0, false)
	if e != nil {
		return
	}
	p, e := s.archiveHandle(c.ID)
	if e == nil {
		if time.Now().Before(s.archiveEditNotBefore[p.msg]) {
			return
		}
		if s.archivePromptBuried(p) {
			if e := s.moveArchivePrompt(ctx, p, msg, markup); e != nil {
				s.deferArchiveMoveFailure(p.msg, e)
			}
			return
		}
		edited, e := s.updateArchiveMessage(ctx, p, msg, markup)
		if e != nil {
			var limited *bot.TooManyRequestsError
			if errors.As(e, &limited) {
				s.deferArchiveEdit(p.msg, time.Duration(max(1, limited.RetryAfter))*time.Second)
			}
			return
		}
		if edited {
			s.deferArchiveEdit(p.msg, time.Second)
			_, _ = s.q.Exec(`UPDATE archive_requests SET notified=1 WHERE id=? AND state='pending'`, c.ID)
			return
		}
	} else if !errors.Is(e, sql.ErrNoRows) {
		return
	}
	if changed(s.q.Exec(`UPDATE archive_requests SET notified=1 WHERE id=? AND notified=0 AND state='pending'`, c.ID)) != nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	m, e := s.bot.SendMessage(ctx, &bot.SendMessageParams{ChatID: s.Owner, Text: msg, ReplyMarkup: markup})
	if e != nil || m == nil || m.ID <= 0 {
		_, _ = s.q.Exec(`UPDATE archive_requests SET notified=0 WHERE id=?`, c.ID)
		return
	}
	s.recordArchivePrompt(c.ID, s.bot.ID(), s.Owner, m.ID)
}

// A burst of staged jobs can replace the request several times between
// edits. The existing 3-second prompt loop sends the newest eligible revision.
func (s *service) deferArchiveEdit(msg int, delay time.Duration) {
	if s.archiveEditNotBefore == nil {
		s.archiveEditNotBefore = map[int]time.Time{}
	}
	s.archiveEditNotBefore[msg] = time.Now().Add(delay)
}

func (s *service) deferArchiveMoveFailure(msg int, err error) {
	delay := time.Second
	var limited *bot.TooManyRequestsError
	if errors.As(err, &limited) {
		delay = time.Duration(max(1, limited.RetryAfter)) * time.Second
	}
	s.deferArchiveEdit(msg, delay)
}

// Preview messages show staged names before the volume is ready, without
// a confirmation button. The scheduler promotes the same durable handle
// to the actual request once the mount can be authorized.
func (s *service) refreshArchivePreviews(ctx context.Context) {
	if s.bot == nil || s.Owner <= 0 || !s.archiveMu.TryRLock() {
		return
	}
	defer s.archiveMu.RUnlock()
	if !s.promptMu.TryLock() {
		return
	}
	defer s.promptMu.Unlock()
	ts, e := s.targets()
	if e != nil {
		return
	}
	keep := map[string]bool{}
	if s.archivePreviewText == nil {
		s.archivePreviewText = map[string]string{}
	}
	for _, t := range ts {
		if t.Strategy != storage.StrategyMountConfirm {
			continue
		}
		b, e := s.pending(t.Name)
		if e != nil {
			return
		} // never retire handles based on a failed scan
		if len(b) == 0 {
			continue
		}
		key := archivePreviewPrefix + t.Name
		c, e := s.request(t.Name)
		if e == nil {
			// Coalesce rapid manifest changes and retry transient delivery errors.
			// Never create a request or touch a grant from the notification loop.
			if c.State == "pending" && c.manifest == b.hash() {
				p, err := s.archiveHandle(c.ID)
				if c.notified && (err != nil || !s.archivePromptBuried(p)) {
					continue
				}
				st := s.probe(t)
				if st.Identity == c.identity && enough(t, st, b.size()) {
					c.Path, c.Count, c.Bytes, c.Free = t.Path, len(b), b.size(), st.Free
					s.sendRequest(ctx, c, b)
				}
			}
			continue
		} // an actual request or explicit refusal takes precedence
		if !errors.Is(e, sql.ErrNoRows) {
			return
		}
		keep[key] = true
		st := s.probe(t)
		if enough(t, st, b.size()) {
			continue
		} // the worker will promote this handle
		c = confirmation{Target: t.Name, Path: t.Path, Free: st.Free}
		msg, markup, e := archivePromptView(s.userLang(ctx, s.Owner), c, b, 0, true)
		if e != nil {
			continue
		}
		p, e := s.archiveHandle(key)
		if e == nil {
			if s.archivePromptBuried(p) {
				if time.Now().Before(s.archiveEditNotBefore[p.msg]) {
					continue
				}
				if err := s.moveArchivePrompt(ctx, p, msg, markup); err != nil {
					s.deferArchiveMoveFailure(p.msg, err)
				} else {
					s.archivePreviewText[key] = msg
				}
				continue
			}
			if s.archivePreviewText[key] == msg {
				continue
			}
			edited, e := s.updateArchiveMessage(ctx, p, msg, markup)
			if e != nil {
				continue
			}
			if edited {
				s.archivePreviewText[key] = msg
				continue
			}
		} else if !errors.Is(e, sql.ErrNoRows) {
			continue
		}
		sendCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
		m, e := s.bot.SendMessage(sendCtx, &bot.SendMessageParams{ChatID: s.Owner, Text: msg, ReplyMarkup: markup})
		cancel()
		if e == nil && m != nil && m.ID > 0 {
			s.recordArchivePrompt(key, s.bot.ID(), s.Owner, m.ID)
			s.archivePreviewText[key] = msg
		}
	}
	// Retire previews for removed targets, completed batches, and resolved
	// requests. Handles promoted by the worker no longer have this prefix.
	rows, e := s.q.Query(`SELECT request,chat,msg FROM archive_prompt_messages WHERE bot=? AND request LIKE 'preview:%'`, s.bot.ID())
	if e != nil {
		return
	}
	var obsolete []archivePrompt
	for rows.Next() {
		var p archivePrompt
		if e = rows.Scan(&p.request, &p.chat, &p.msg); e != nil {
			rows.Close()
			return
		}
		if !keep[p.request] || p.chat != s.Owner {
			obsolete = append(obsolete, p)
		}
	}
	e = rows.Err()
	rows.Close()
	if e != nil {
		return
	}
	for _, p := range obsolete {
		_, _ = s.q.Exec(`UPDATE archive_prompt_messages SET request='closed:'||request,due=0 WHERE bot=? AND chat=? AND msg=? AND request=?`, s.bot.ID(), p.chat, p.msg, p.request)
	}
	for key := range s.archivePreviewText {
		if !keep[key] {
			delete(s.archivePreviewText, key)
		}
	}
}

// Pagination operates on the same message and exact current manifest.
func (s *service) archivePage(ctx context.Context, m *models.Message, request string, page int, preview bool) error {
	s.archiveMu.RLock()
	defer s.archiveMu.RUnlock()
	s.promptMu.Lock()
	defer s.promptMu.Unlock()
	if m == nil || m.Chat.ID != s.Owner || m.Chat.Type != models.ChatTypePrivate || s.bot == nil {
		return errUnauthorized
	}
	var tracked string
	if e := s.q.QueryRow(`SELECT request FROM archive_prompt_messages WHERE bot=? AND chat=? AND msg=?`, s.bot.ID(), s.Owner, m.ID).Scan(&tracked); e != nil {
		return errConflict
	}
	var c confirmation
	var target string
	if preview {
		if !strings.HasPrefix(tracked, archivePreviewPrefix) {
			return errConflict
		}
		target = strings.TrimPrefix(tracked, archivePreviewPrefix)
		if _, e := s.request(target); !errors.Is(e, sql.ErrNoRows) {
			return errConflict
		}
	} else {
		if tracked != request {
			return errConflict
		}
		if e := s.q.QueryRow(`SELECT target FROM archive_requests WHERE id=? AND state='pending'`, request).Scan(&target); e != nil {
			return errConflict
		}
		var e error
		c, e = s.request(target)
		if e != nil || c.ID != request || c.State != "pending" {
			return errConflict
		}
	}
	t, e := s.target(target)
	if e != nil || t.Strategy != storage.StrategyMountConfirm {
		return errStorage
	}
	b, e := s.pending(target)
	if e != nil {
		return e
	}
	st := s.probe(t)
	if !preview && (st.Identity != c.identity || b.hash() != c.manifest || !enough(t, st, b.size())) {
		return errConflict
	}
	c.Path, c.Free = t.Path, st.Free
	msg, markup, e := archivePromptView(s.userLang(ctx, s.Owner), c, b, page, preview)
	if e != nil {
		return e
	}
	return s.editArchiveMessage(ctx, archivePrompt{request: tracked, bot: s.bot.ID(), chat: s.Owner, msg: m.ID}, msg, markup)
}
