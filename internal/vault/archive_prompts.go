package vault

import (
	"context"
	"errors"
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

func telegramBadRequest(err error, fragment string) bool {
	return errors.Is(err, bot.ErrorBadRequest) && strings.Contains(strings.ToLower(err.Error()), fragment)
}

// Telegram only deletes recent messages. For older messages, replace the
// misleading question with a neutral closed notice and explicitly remove its
// inline keyboard. A transient failure is retried rather than treated as success.
func (s *service) retireArchivePrompt(ctx context.Context, p archivePrompt) error {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	ok, err := s.bot.DeleteMessage(ctx, &bot.DeleteMessageParams{ChatID: p.chat, MessageID: p.msg})
	if ok && err == nil || telegramBadRequest(err, "message to delete not found") {
		return nil
	}
	if telegramBadRequest(err, "message can't be deleted") || telegramBadRequest(err, "message can not be deleted") {
		_, err = s.bot.EditMessageText(ctx, &bot.EditMessageTextParams{
			ChatID: p.chat, MessageID: p.msg,
			Text: text(s.userLang(ctx, p.chat), "prompt_closed"), ReplyMarkup: emptyKeyboard(),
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
	WHERE p.bot=? AND p.due<=unixepoch() AND p.request NOT LIKE 'preview:%'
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
	for ctx.Err() == nil {
		if s.online.Load() {
			s.refreshArchivePreviews(ctx)
			s.cleanArchivePrompts(ctx, "")
		}
		wait(ctx, 3*time.Second)
	}
}
