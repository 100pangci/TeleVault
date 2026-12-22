package vault

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
)

type archivePrompt struct {
	request   string
	bot, chat int64
	msg       int
}

// Persist only message handles returned by Telegram or recovered from a
// verified legacy callback. Do not retain tokens or the prompt content.
func (s *service) recordArchivePrompt(request string, botID, chat int64, msg int) {
	if request == "" || botID <= 0 || chat <= 0 || msg <= 0 {
		return
	}
	if _, err := s.q.Exec(`INSERT OR IGNORE INTO archive_prompt_messages(request,bot,chat,msg) VALUES(?,?,?,?)`, request, botID, chat, msg); err != nil {
		slog.Warn("archive prompt tracking failed")
	}
}

// Observe only ordinary owner-chat messages, not archive prompts themselves.
// A durable watermark prevents multiple target cards from continually moving
// past one another and keeps the decision correct across a service restart.
func archiveChatFloorKey(botID, chat int64) string {
	return fmt.Sprintf("archive_chat_floor:%d:%d", botID, chat)
}

func (s *service) noteArchiveChatActivity(botID, chat int64, msg int) {
	if s.q.DB == nil || botID <= 0 || chat <= 0 || chat != s.Owner || msg <= 0 {
		return
	}
	_, err := s.q.Exec(`INSERT INTO meta(key,value) VALUES(?,CAST(? AS TEXT))
		ON CONFLICT(key) DO UPDATE SET value=excluded.value WHERE CAST(excluded.value AS INTEGER)>CAST(meta.value AS INTEGER)`, archiveChatFloorKey(botID, chat), msg)
	if err != nil {
		slog.Warn("archive chat activity tracking failed")
	}
}

func (s *service) sendChatMessage(ctx context.Context, b *bot.Bot, chat int64, params *bot.SendMessageParams) (*models.Message, error) {
	m, err := b.SendMessage(ctx, params)
	if err == nil && m != nil {
		s.noteArchiveChatActivity(b.ID(), chat, m.ID)
	}
	return m, err
}

func (s *service) archivePromptBuried(p archivePrompt) bool {
	var latest int
	return s.q.QueryRow(`SELECT CAST(value AS INTEGER) FROM meta WHERE key=?`, archiveChatFloorKey(p.bot, p.chat)).Scan(&latest) == nil && latest > p.msg
}

// Move a card only after a newer ordinary chat message has been observed.
// Send before retiring the old card: a failed send leaves the active handle
// intact. On success, the durable handoff makes the old controls stale even
// when Telegram temporarily refuses to delete the old message.
// Called under promptMu, with archiveMu held by the caller.
func (s *service) moveArchivePrompt(ctx context.Context, p archivePrompt, msg string, markup *models.InlineKeyboardMarkup) error {
	sendCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	m, err := s.bot.SendMessage(sendCtx, &bot.SendMessageParams{ChatID: p.chat, Text: msg, ReplyMarkup: markup})
	if err != nil {
		return err
	}
	if m == nil || m.ID <= p.msg {
		return errors.New("archive prompt replacement not acknowledged")
	}
	// Use a single transaction to change which Telegram message may act
	// on this request. A failed transaction leaves the original intact.
	err = func() error {
		tx, err := s.q.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer tx.Rollback()
		if err = changed(tx.ExecContext(ctx, `UPDATE archive_prompt_messages SET request='closed:'||request,due=0 WHERE bot=? AND chat=? AND msg=? AND request=?`, p.bot, p.chat, p.msg, p.request)); err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO archive_prompt_messages(request,bot,chat,msg) VALUES(?,?,?,?)`, p.request, p.bot, p.chat, m.ID); err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `UPDATE archive_requests SET notified=1 WHERE id=? AND state='pending'`, p.request); err != nil {
			return err
		}
		return tx.Commit()
	}()
	if err != nil {
		// The replacement never became authoritative; best effort removal.
		_ = s.retireArchivePrompt(ctx, archivePrompt{request: p.request, bot: p.bot, chat: p.chat, msg: m.ID})
		return err
	}
	s.deferArchiveEdit(m.ID, time.Second)
	// The existing sweeper retires the closed handle and retries failures.
	return nil
}

func emptyKeyboard() *models.InlineKeyboardMarkup {
	return &models.InlineKeyboardMarkup{InlineKeyboard: [][]models.InlineKeyboardButton{}}
}

func hasCallback(m *models.Message, data string) bool {
	if m == nil || m.ReplyMarkup == nil {
		return false
	}
	for _, row := range m.ReplyMarkup.InlineKeyboard {
		for _, button := range row {
			if button.CallbackData == data {
				return true
			}
		}
	}
	return false
}

// A legacy prompt may predate message tracking. Only adopt the handle of a
// verified owner/bot message actually containing both buttons for this ID.
func (s *service) recoverArchivePrompt(m *models.Message, b *bot.Bot, request string) {
	if m != nil && m.Chat.ID == s.Owner && m.Chat.Type == models.ChatTypePrivate &&
		m.From != nil && m.From.ID == b.ID() &&
		hasCallback(m, "storage_confirm "+request) && hasCallback(m, "storage_decline "+request) {
		s.recordArchivePrompt(request, b.ID(), m.Chat.ID, m.ID)
	}
}

// A relocated prompt keeps the same request ID, but only its currently
// tracked message may approve or decline it. Serialize verification and
// decision with a move to eliminate races with deletion or replacement.
func (s *service) decideArchiveCallback(ctx context.Context, b *bot.Bot, m *models.Message, op, request string) error {
	s.archiveMu.RLock()
	defer s.archiveMu.RUnlock()
	s.promptMu.Lock()
	defer s.promptMu.Unlock()
	if op == "storage_cancel" || op == "storage_undo" {
		run := request
		grant := ""
		if op == "storage_undo" {
			var err error
			run, err = s.approvedRun(ctx, request)
			if err != nil {
				return err
			}
			grant = request
		}
		// Only the current aggregate progress card may revoke its run.
		p, err := s.archiveHandle(archiveRunPrefix + run)
		if err != nil || m == nil || p.msg != m.ID || p.chat != m.Chat.ID || p.bot != b.ID() {
			return errConflict
		}
		return s.cancelArchiveRun(ctx, run, grant)
	}
	p, err := s.archiveHandle(request)
	if err == nil {
		if p.msg != m.ID {
			return errConflict
		}
	} else if errors.Is(err, sql.ErrNoRows) {
		// Only genuine legacy cards without any handle can be recovered.
		var tracked string
		err = s.q.QueryRow(`SELECT request FROM archive_prompt_messages WHERE bot=? AND chat=? AND msg=?`, b.ID(), m.Chat.ID, m.ID).Scan(&tracked)
		if err == nil || !errors.Is(err, sql.ErrNoRows) {
			return errConflict
		}
		s.recoverArchivePrompt(m, b, request)
		p, err = s.archiveHandle(request)
		if err != nil || p.msg != m.ID {
			return errConflict
		}
	} else {
		return err
	}
	return s.decideLocked(ctx, op, request, awaitingTelegram)
}

func telegramBadRequest(err error, fragment string) bool {
	return errors.Is(err, bot.ErrorBadRequest) && strings.Contains(strings.ToLower(err.Error()), fragment)
}

// Telegram only deletes recent messages. For older messages, replace the
// misleading question with a neutral closed notice and explicitly remove its
// inline keyboard. A transient failure is retried rather than treated as success.
func (s *service) retireArchivePrompt(ctx context.Context, p archivePrompt) error {
	return s.retireTelegramMessage(ctx, p, text(s.userLang(ctx, p.chat), "prompt_closed"))
}

func (s *service) retireTelegramMessage(ctx context.Context, p archivePrompt, notice string) error {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	ok, err := s.bot.DeleteMessage(ctx, &bot.DeleteMessageParams{ChatID: p.chat, MessageID: p.msg})
	if ok && err == nil || telegramBadRequest(err, "message to delete not found") {
		return nil
	}
	if telegramBadRequest(err, "message can't be deleted") || telegramBadRequest(err, "message can not be deleted") {
		_, err = s.bot.EditMessageText(ctx, &bot.EditMessageTextParams{
			ChatID: p.chat, MessageID: p.msg,
			Text: notice, ReplyMarkup: emptyKeyboard(),
		})
		if err == nil || telegramBadRequest(err, "message is not modified") || telegramBadRequest(err, "message to edit not found") {
			return nil
		}
	}
	if err == nil {
		err = errors.New("archive prompt cleanup not acknowledged")
	}
	return err
}

func (s *service) cleanArchivePrompts(ctx context.Context, request string) {
	if s.bot == nil || s.q.DB == nil || !s.promptMu.TryLock() {
		return
	}
	defer s.promptMu.Unlock()

	// A pending request must never lose its message. An approved, declined,
	// superseded or invalidated ID can never become pending again.
	query := `SELECT p.request,p.bot,p.chat,p.msg FROM archive_prompt_messages p
	WHERE p.bot=? AND p.due<=unixepoch() AND p.request NOT LIKE 'preview:%' AND p.request NOT LIKE 'progress:%'
	AND NOT EXISTS (SELECT 1 FROM archive_requests r WHERE r.id=p.request AND r.state='pending')`
	args := []any{s.bot.ID()}
	if request != "" {
		query += " AND p.request=?"
		args = append(args, request)
	}
	rows, err := s.q.QueryContext(ctx, query+" ORDER BY p.due,p.msg LIMIT 8", args...)
	if err != nil {
		return
	}
	var prompts []archivePrompt
	for rows.Next() {
		var p archivePrompt
		if err := rows.Scan(&p.request, &p.bot, &p.chat, &p.msg); err != nil {
			rows.Close()
			return
		}
		prompts = append(prompts, p)
	}
	err = rows.Err()
	rows.Close() // SQLite uses one connection; never hold rows during writes/I/O.
	if err != nil {
		return
	}
	for _, p := range prompts {
		if ctx.Err() != nil {
			return
		}
		err := s.retireArchivePrompt(ctx, p)
		if err == nil {
			delete(s.archiveEditNotBefore, p.msg)
			_, _ = s.q.ExecContext(ctx, `DELETE FROM archive_prompt_messages WHERE bot=? AND chat=? AND msg=?`, p.bot, p.chat, p.msg)
			continue
		}
		delay := 60
		var limited *bot.TooManyRequestsError
		if errors.As(err, &limited) {
			delay = max(delay, limited.RetryAfter)
		}
		_, _ = s.q.ExecContext(ctx, `UPDATE archive_prompt_messages SET due=unixepoch()+? WHERE bot=? AND chat=? AND msg=?`, delay, p.bot, p.chat, p.msg)
	}
}

func (s *service) archivePromptLoop(ctx context.Context) {
	// Keep ordinary sweeps at three seconds. Only progress cards need
	// one-second updates during delivery, countdown and expiry.
	for tick := 0; ctx.Err() == nil; tick = (tick + 1) % 3 {
		if s.online.Load() && s.q.DB != nil {
			if tick == 0 {
				s.refreshArchivePreviews(ctx)
				s.refreshArchiveRuns(ctx)
				s.cleanArchivePrompts(ctx, "")
				s.cleanGroupedArchiveCards(ctx)
			} else {
				var active bool
				err := s.q.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM archive_requests
					WHERE state IN ('awaiting_web','awaiting_telegram') OR (state='approved' AND write_after_ms>?))`, time.Now().Add(-time.Second).UnixMilli()).Scan(&active)
				if err == nil && active {
					s.refreshArchiveRuns(ctx)
				}
			}
		}
		wait(ctx, time.Second)
	}
}
