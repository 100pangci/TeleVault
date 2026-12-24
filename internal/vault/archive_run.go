package vault

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
)

const archiveRunPrefix = "progress:"

// finished: 0 active, 1 completed, 2 cancelled awaiting terminal card,
// 3 cancelled with terminal card delivered. No schema migration is needed.
const (
	archiveRunActive = iota
	archiveRunCompleted
	archiveRunCancelled
	archiveRunCancelDelivered
)

// Track the exact approved set independently of the security grant, which is
// reduced as receipts are committed. A second explicit approval for the same
// unfinished target extends its progress card without changing the grant rules.
func recordApprovedRun(ctx context.Context, tx *sql.Tx, id, target string, b batch) error {
	var run string
	err := tx.QueryRowContext(ctx, `SELECT id FROM archive_runs WHERE target=? AND finished=0`, target).Scan(&run)
	if errors.Is(err, sql.ErrNoRows) {
		run = id
		_, err = tx.ExecContext(ctx, `INSERT INTO archive_runs(id,target) VALUES(?,?)`, run, target)
	}
	if err != nil {
		return err
	}
	var added bool
	for _, f := range b {
		result, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO archive_run_files(run,job,name,sha,size) VALUES(?,?,?,?,?)`, run, f.Task, f.Name, f.SHA256, f.Size)
		if err != nil {
			return err
		}
		n, err := result.RowsAffected()
		if err != nil {
			return err
		}
		added = added || n > 0
	}
	// If a later approval extends the visible batch, first deliver the
	// updated summary before retiring any newly included task cards.
	if added {
		_, err = tx.ExecContext(ctx, `UPDATE archive_runs SET delivered=0 WHERE id=?`, run)
	}
	return err
}

// A cancelled run still owns its completed and held cards. Matching the
// exact hold lets a later, explicitly restored task receive updates again.
const groupedArchiveMember = `(r.finished IN (0,1) OR (r.finished IN (2,3) AND
	(j.state IN ('COMPLETED','CANCELLED') OR EXISTS(SELECT 1 FROM archive_holds h WHERE h.job=j.id AND h.run=r.id))))`

// Only the owner's task cards are consolidated; another allowed user's own
// chat is not altered by the owner's batch approval.
func (s *service) groupedArchiveTask(j job) bool {
	if s.q.DB == nil || j.User != s.Owner || s.Owner <= 0 {
		return false
	}
	var grouped int
	return s.q.QueryRow(`SELECT EXISTS(SELECT 1 FROM archive_run_files f JOIN archive_runs r ON r.id=f.run JOIN jobs j ON j.id=f.job WHERE f.job=? AND `+groupedArchiveMember+`)`, j.ID).Scan(&grouped) == nil && grouped != 0
}

type archiveRun struct {
	id, target string
	delivered  bool
	finished   int
}

type archiveRunStats struct {
	files, verified, tasks, completed int
	total, verifiedBytes, copied      int64
	current                           string
	grant                             string
	delivery                          string
	undoSeconds                       int
}

func (v archiveRunStats) awaitingDelivery() bool {
	return v.delivery == awaitingWeb || v.delivery == awaitingTelegram
}

func (v archiveRunStats) done() bool {
	return v.files > 0 && v.verified == v.files && v.completed == v.tasks
}

func (s *service) archiveRunStats(ctx context.Context, run archiveRun) (archiveRunStats, error) {
	var v archiveRunStats
	var until int64
	err := s.q.QueryRowContext(ctx, `SELECT count(*),count(f.receipt),count(DISTINCT r.job),count(DISTINCT CASE WHEN j.state='COMPLETED' THEN r.job END),
		COALESCE(sum(r.size),0),COALESCE(sum(CASE WHEN f.receipt IS NOT NULL THEN r.size ELSE 0 END),0),
		COALESCE(a.id,''),COALESCE(a.state,''),COALESCE(a.write_after_ms,0)
		FROM archive_run_files r LEFT JOIN files f ON f.job=r.job AND f.name=r.name AND f.sha=r.sha AND f.size=r.size
		LEFT JOIN jobs j ON j.id=r.job
		LEFT JOIN archive_requests a ON a.target=? AND a.state IN ('approved','awaiting_telegram','awaiting_web') WHERE r.run=?`, run.target, run.id).Scan(&v.files, &v.verified, &v.tasks, &v.completed, &v.total, &v.verifiedBytes, &v.grant, &v.delivery, &until)
	if err != nil {
		return v, err
	}
	if run.finished == archiveRunActive && v.files > v.verified {
		if v.awaitingDelivery() {
			// The initial message itself carries the five-second label.
			v.undoSeconds = int(archiveUndoWindow / time.Second)
		} else if remaining := until - time.Now().UnixMilli(); remaining > 0 {
			v.undoSeconds = min(5, int((remaining+999)/1000))
		}
	}
	// The worker publishes current copy bytes atomically. Count them only for
	// a matching, not-yet-receipted file in this run (never a different job).
	if p := s.progress.Load(); p != nil && p.Target == run.target {
		var active int
		if err = s.q.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM archive_run_files r JOIN files f ON f.job=r.job AND f.name=r.name AND f.sha=r.sha AND f.size=r.size WHERE r.run=? AND r.job=? AND r.name=? AND r.size=? AND r.sha=? AND f.receipt IS NULL)`, run.id, p.Task, p.Name, p.Size, p.SHA).Scan(&active); err != nil {
			return v, err
		}
		if active != 0 {
			v.copied = min(max(p.copied.Load(), 0), p.Size)
			v.current = p.Name
		}
	}
	return v, nil
}

func archiveRunView(lang Lang, run archiveRun, v archiveRunStats) string {
	if run.finished == archiveRunCancelled {
		return fmt.Sprintf("%s · %s\n%s", text(lang, "archive_run_cancelled", v.verified, v.files-v.verified), archiveShort(run.target, 64),
			text(lang, "archive_run_counts", v.verified, v.files, v.completed, v.tasks))
	}
	bytes := v.verifiedBytes + v.copied
	percent := 0
	if v.total > 0 {
		percent = int(100 * float64(bytes) / float64(v.total))
	} else if v.files > 0 {
		percent = 100 * v.verified / v.files
	}
	key := "archive_run_wait"
	switch {
	case v.done():
		key, percent = "archive_run_complete", 100
	case v.files > 0 && v.verified == v.files:
		key = "archive_run_finishing"
	case v.current != "":
		key = "archive_run_active"
	case v.grant != "":
		key = "archive_run_ready"
	}
	if !v.done() {
		percent = min(percent, 99)
	}
	percent = max(0, min(100, percent))
	n := percent / 10
	title := text(lang, key)
	if v.undoSeconds > 0 && v.current == "" {
		title = text(lang, "archive_undo_timer", v.undoSeconds)
	}
	msg := fmt.Sprintf("%s · %s\n\n%s%s %d%%\n%s\n%s", title, archiveShort(run.target, 64), strings.Repeat("█", n), strings.Repeat("░", 10-n), percent,
		text(lang, "archive_run_counts", v.verified, v.files, v.completed, v.tasks), text(lang, "archive_run_bytes", formatBytes(bytes), formatBytes(v.total)))
	if v.current != "" && !v.done() {
		msg += "\n" + text(lang, "archive_run_current", archiveShort(v.current, 160))
	}
	return msg
}

func archiveRunKeyboard(lang Lang, run archiveRun, v archiveRunStats, terminal bool) *models.InlineKeyboardMarkup {
	if terminal || v.files == v.verified {
		return emptyKeyboard()
	}
	button := models.InlineKeyboardButton{Text: text(lang, "archive_run_cancel"), CallbackData: "storage_cancel " + run.id}
	if v.undoSeconds > 0 && v.current == "" {
		button = models.InlineKeyboardButton{Text: text(lang, "archive_undo"), CallbackData: "storage_undo " + v.grant}
	}
	return &models.InlineKeyboardMarkup{InlineKeyboard: [][]models.InlineKeyboardButton{{button}}}
}

// Deliver/update one bottom progress card per explicitly approved unfinished
// target. The DB retains the handle and the batch until a terminal message is
// acknowledged. No file or task state changes are performed by this loop.
func (s *service) refreshArchiveRuns(ctx context.Context) {
	if s.q.DB == nil || s.bot == nil || s.Owner <= 0 || !s.archiveMu.TryRLock() {
		return
	}
	defer s.archiveMu.RUnlock()
	if !s.promptMu.TryLock() {
		return
	}
	defer s.promptMu.Unlock()
	rows, err := s.q.QueryContext(ctx, `SELECT id,target,delivered,finished FROM archive_runs WHERE finished IN (0,2) ORDER BY rowid`)
	if err != nil {
		return
	}
	var runs []archiveRun
	for rows.Next() {
		var run archiveRun
		if err = rows.Scan(&run.id, &run.target, &run.delivered, &run.finished); err != nil {
			rows.Close()
			return
		}
		runs = append(runs, run)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return
	}
	if s.archiveRunText == nil {
		s.archiveRunText = make(map[string]string)
	}
	lang := s.userLang(ctx, s.Owner)
	for _, run := range runs {
		v, err := s.archiveRunStats(ctx, run)
		if err != nil || v.files == 0 {
			continue
		}
		// Do not publish a final cancellation while the local copy worker
		// is still releasing its temp file and pinned directory.
		if run.finished == archiveRunCancelled && v.current != "" {
			continue
		}
		terminal := v.done() || run.finished == archiveRunCancelled
		msg := archiveRunView(lang, run, v)
		keys := archiveRunKeyboard(lang, run, v, terminal)
		cacheKey := msg + "\x00" + v.grant
		needsAck := v.awaitingDelivery() && v.undoSeconds > 0 && v.current == ""
		p, err := s.archiveHandle(archiveRunPrefix + run.id)
		if err == nil {
			if time.Now().Before(s.archiveEditNotBefore[p.msg]) {
				continue
			}
			if s.archivePromptBuried(p) {
				if err = s.moveArchivePrompt(ctx, p, msg, keys); err != nil {
					s.deferArchiveMoveFailure(p.msg, err)
					continue
				}
				p, err = s.archiveHandle(archiveRunPrefix + run.id)
				if err != nil {
					continue
				}
			} else if needsAck || s.archiveRunText[run.id] != cacheKey {
				var edited bool
				edited, err = s.updateArchiveMessage(ctx, p, msg, keys)
				if err != nil {
					s.deferArchiveMoveFailure(p.msg, err)
					continue
				}
				if !edited {
					err = sql.ErrNoRows
				}
			}
		}
		if errors.Is(err, sql.ErrNoRows) {
			if time.Now().Before(s.archiveRunSendAfter) {
				continue
			}
			sendCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
			m, sendErr := s.bot.SendMessage(sendCtx, &bot.SendMessageParams{ChatID: s.Owner, Text: msg, ReplyMarkup: keys})
			cancel()
			if sendErr != nil || m == nil || m.ID <= 0 {
				var limited *bot.TooManyRequestsError
				if errors.As(sendErr, &limited) {
					s.archiveRunSendAfter = time.Now().Add(time.Duration(max(1, limited.RetryAfter)) * time.Second)
				}
				continue
			}
			p = archivePrompt{request: archiveRunPrefix + run.id, bot: s.bot.ID(), chat: s.Owner, msg: m.ID}
			if _, err = s.q.ExecContext(ctx, `INSERT INTO archive_prompt_messages(request,bot,chat,msg) VALUES(?,?,?,?)`, p.request, p.bot, p.chat, p.msg); err != nil {
				_ = s.retireArchivePrompt(ctx, p)
				continue
			}
		} else if err != nil {
			continue
		}
		// All paths here with needsAck have sent, moved or edited the
		// actionable card and persisted its handle. A cache hit cannot arm it.
		if needsAck {
			if _, err = s.startArchiveUndo(ctx, v.grant); err != nil {
				continue
			}
			select {
			case s.storageChanged <- struct{}{}:
			default:
			}
		}
		s.archiveRunText[run.id] = cacheKey
		// Keep the final Telegram message visible as the batch's receipt. Drop
		// only its live handle, so restarts cannot send another completion.
		if !run.delivered || terminal {
			if err = s.finishRunDelivery(ctx, run, p, terminal); err != nil {
				continue
			}
		}
		if terminal {
			delete(s.archiveRunText, run.id)
			delete(s.archiveEditNotBefore, p.msg)
		}
	}
}

func (s *service) finishRunDelivery(ctx context.Context, run archiveRun, p archivePrompt, done bool) error {
	tx, err := s.q.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	finished := archiveRunActive
	if done {
		finished = archiveRunCompleted
		if run.finished == archiveRunCancelled {
			finished = archiveRunCancelDelivered
		}
	}
	// A cross-process management cancellation can happen while Telegram
	// is being updated. Never resurrect an already revoked run.
	if err = changed(tx.ExecContext(ctx, `UPDATE archive_runs SET delivered=1,finished=? WHERE id=? AND finished=?`, finished, run.id, run.finished)); err != nil {
		return err
	}
	if done {
		if _, err = tx.ExecContext(ctx, `DELETE FROM archive_prompt_messages WHERE request=? AND bot=? AND chat=? AND msg=?`, p.request, p.bot, p.chat, p.msg); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// Remove only tracked owner task messages, and only after their aggregate
// card has been delivered. Bulk deletion handles long queues without flooding
// Telegram. Old/non-deletable messages fall back to a compact disabled notice.
func (s *service) cleanGroupedArchiveCards(ctx context.Context) {
	if s.q.DB == nil || s.bot == nil || s.Owner <= 0 || !s.messageMu.TryLock() {
		return
	}
	defer s.messageMu.Unlock()
	rows, err := s.q.QueryContext(ctx, `SELECT DISTINCT j.id,j.msg FROM jobs j JOIN archive_run_files f ON j.id=f.job JOIN archive_runs r ON r.id=f.run WHERE j.user=? AND j.msg>0 AND r.delivered=1 AND `+groupedArchiveMember+` AND f.cleanup_due<=unixepoch()
		UNION SELECT id,msg FROM jobs WHERE user=? AND msg>0 AND state='CANCELLED' AND cleaned=1 AND due<=unixepoch()
			AND EXISTS(SELECT 1 FROM files WHERE job=jobs.id)
		ORDER BY 2 LIMIT 100`, s.Owner, s.Owner)
	if err != nil {
		return
	}
	var cards []job
	for rows.Next() {
		var j job
		if err = rows.Scan(&j.ID, &j.Msg); err != nil {
			rows.Close()
			return
		}
		cards = append(cards, j)
	}
	err = rows.Err()
	rows.Close()
	if err != nil || len(cards) == 0 {
		return
	}
	ids := make([]int, 0, len(cards))
	for _, j := range cards {
		ids = append(ids, j.Msg)
	}
	deleteCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	ok, err := s.bot.DeleteMessages(deleteCtx, &bot.DeleteMessagesParams{ChatID: s.Owner, MessageIDs: ids})
	cancel()
	if ok && err == nil {
		for _, j := range cards {
			s.clearGroupedArchiveCard(ctx, j)
		}
		return
	}
	var limited *bot.TooManyRequestsError
	if errors.As(err, &limited) {
		for _, j := range cards {
			s.deferGroupedArchiveCard(ctx, j, max(1, limited.RetryAfter))
		}
		return
	}
	// For a rejected bulk operation (e.g. Telegram's deletion age limit),
	// fallback individually in bounded chunks, with persisted retry delays.
	if !errors.Is(err, bot.ErrorBadRequest) {
		for _, j := range cards {
			s.deferGroupedArchiveCard(ctx, j, 10)
		}
		return
	}
	lang := s.userLang(ctx, s.Owner)
	for i, j := range cards[:min(8, len(cards))] {
		p := archivePrompt{bot: s.bot.ID(), chat: s.Owner, msg: j.Msg}
		notice := text(lang, "archive_run_grouped")
		if current, e := s.q.get(j.ID); e == nil && current.State == StateCancelled && current.Cleaned {
			notice = text(lang, "staging_cleaned")
		}
		if err = s.retireTelegramMessage(ctx, p, notice); err == nil {
			s.clearGroupedArchiveCard(ctx, j)
		} else {
			if errors.As(err, &limited) {
				for _, remaining := range cards[i:] {
					s.deferGroupedArchiveCard(ctx, remaining, max(1, limited.RetryAfter))
				}
				return
			}
			s.deferGroupedArchiveCard(ctx, j, 30)
		}
	}
}

func (s *service) clearGroupedArchiveCard(ctx context.Context, j job) {
	_, _ = s.q.ExecContext(ctx, `UPDATE jobs SET msg=0 WHERE id=? AND user=? AND msg=?`, j.ID, s.Owner, j.Msg)
}

func (s *service) deferGroupedArchiveCard(ctx context.Context, j job, delay int) {
	_, _ = s.q.ExecContext(ctx, `UPDATE jobs SET due=unixepoch()+? WHERE id=? AND state='CANCELLED' AND cleaned=1`, delay, j.ID)
	_, _ = s.q.ExecContext(ctx, `UPDATE archive_run_files SET cleanup_due=unixepoch()+? WHERE job=?`, delay, j.ID)
}
