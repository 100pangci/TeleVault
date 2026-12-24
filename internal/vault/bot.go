package vault

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
	"slices"
	"strconv"
	"strings"
	"time"
)

func buttons(j job, lang Lang, owner int64) *models.InlineKeyboardMarkup {
	var keys []models.InlineKeyboardButton
	add := func(label, action string) {
		keys = append(keys, models.InlineKeyboardButton{Text: label, CallbackData: action + " " + j.ID})
	}
	switch j.State {
	case StateConfirm:
		add(text(lang, "button_confirm"), string(ActionConfirm))
		add(text(lang, "button_cancel"), string(ActionCancel))
	case StateQueued, StateResolving, StateDownloading, StateRetryWait:
		add(text(lang, "button_pause"), string(ActionPause))
		add(text(lang, "button_cancel"), string(ActionCancel))
	case StatePaused:
		add(text(lang, "button_resume"), string(ActionResume))
		add(text(lang, "button_cancel"), string(ActionCancel))
	case StateFailed, StateCancelled:
		if !j.Cleaning {
			add(text(lang, "button_retry"), string(ActionRetry))
		}
		if !j.Cleaned && !j.Cleaning {
			add(text(lang, "button_clean"), "clean")
		}
	case StateStaged, StateWaitingVolume:
		if j.Error == CodeArchiveHeld {
			return nil
		}
		if j.Error != CodeRefused || j.User == owner {
			add(text(lang, "button_archive"), string(ActionArchive))
		}
		if j.User == owner && owner > 0 && j.Error != CodeRefused {
			add(text(lang, "button_refuse"), string(ActionRefuse))
		}
	}
	if len(keys) == 0 {
		return nil
	}
	return &models.InlineKeyboardMarkup{InlineKeyboard: [][]models.InlineKeyboardButton{keys}}
}

func (s *service) submit(ctx context.Context, user int64, src Source, confirm bool, lang Lang) error {
	t, e := s.Submit(ctx, user, src, confirm)
	if e != nil {
		return e
	}
	j, e := s.q.get(t.ID)
	if e != nil {
		return e
	}
	if s.bot == nil {
		return nil
	}
	sendCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	// A repeated link resolves to the same durable job. Do not create another
	// interactive card or replace the handle used for status updates.
	if j.Msg > 0 || s.groupedArchiveTask(j) {
		_, _ = s.sendChatMessage(sendCtx, s.bot, user, &bot.SendMessageParams{ChatID: user, Text: text(lang, "task_exists", j.ID)})
		return nil
	}
	m, e := s.sendChatMessage(sendCtx, s.bot, user, &bot.SendMessageParams{
		ChatID:      user,
		Text:        describe(taskFrom(j, nil, 0, 0, 0), lang, false),
		ReplyMarkup: buttons(j, lang, s.Owner),
	})
	if e != nil {
		s.eventsLog.limited("notification_error", j.ID)
		return nil // the durable task remains available in /tasks
	}
	if _, e = s.q.Exec(`UPDATE jobs SET msg=? WHERE id=?`, m.ID, j.ID); e != nil {
		return e
	}
	// The worker may have changed state before Telegram returned the card ID.
	if fresh, err := s.q.get(j.ID); err == nil &&
		(fresh.State != j.State || fresh.Cleaned != j.Cleaned || fresh.Cleaning != j.Cleaning ||
			describe(taskFrom(fresh, nil, 0, 0, 0), lang, false) != describe(taskFrom(j, nil, 0, 0, 0), lang, false)) {
		s.notify(ctx, fresh)
	}
	return nil
}

func (s *service) notify(ctx context.Context, j job) {
	if s.q.DB == nil || s.bot == nil || j.ID == "" {
		return
	}
	s.messageMu.Lock()
	defer s.messageMu.Unlock()
	j, e := s.q.get(j.ID)
	if e != nil || j.Msg == 0 || !slices.Contains(s.Users, j.User) || s.groupedArchiveTask(j) {
		return
	}
	lang := s.userLang(ctx, j.User)
	nctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	markup := buttons(j, lang, s.Owner)
	if markup == nil {
		markup = emptyKeyboard()
	}
	_, err := s.bot.EditMessageText(nctx, &bot.EditMessageTextParams{
		ChatID:      j.User,
		MessageID:   j.Msg,
		Text:        describe(taskFrom(j, nil, 0, 0, 0), lang, false),
		ReplyMarkup: markup,
	})
	if err != nil && !telegramBadRequest(err, "message is not modified") {
		s.eventsLog.limited("notification_error", j.ID)
	}
	if telegramBadRequest(err, "message to edit not found") {
		// If the user removed the status card, a subsequent submission can
		// recreate it without replacing the underlying task.
		_, _ = s.q.ExecContext(ctx, `UPDATE jobs SET msg=0 WHERE id=? AND msg=?`, j.ID, j.Msg)
	}
}

func (s *service) forward(m *models.Message) (Source, error) {
	if m == nil || m.From == nil {
		return Source{}, fail(CodeForward, errForward)
	}
	if m.From.ID != s.Owner || m.Chat.ID != s.Owner || m.Chat.Type != models.ChatTypePrivate {
		return Source{}, fail(CodeUnauthorized, errUnauthorized)
	}
	if s.bot == nil || s.username == "" {
		return Source{}, fail(CodeInternal, errors.New("bot identity unavailable"))
	}
	if m.ID <= 0 || m.Date <= 0 || m.EditDate != 0 || m.HasProtectedContent || m.ViaBot != nil || m.SenderChat != nil {
		return Source{}, fail(CodeForward, errForward)
	}
	f := &Forward{BotID: s.bot.ID(), Date: m.Date, Update: m.ID, Caption: m.Caption}
	switch {
	case m.Document != nil:
		f.Name, f.Size = m.Document.FileName, m.Document.FileSize
	case m.Video != nil:
		f.Name, f.Size = m.Video.FileName, m.Video.FileSize
	case m.Animation != nil:
		f.Name, f.Size = m.Animation.FileName, m.Animation.FileSize
	case m.Audio != nil:
		f.Name, f.Size = m.Audio.FileName, m.Audio.FileSize
	case m.Voice != nil:
		f.Size = m.Voice.FileSize
	case m.VideoNote != nil:
		f.Size = int64(m.VideoNote.FileSize)
	case len(m.Photo) > 0:
		f.Photo = true
	default:
		return Source{}, fail(CodeForward, errForward)
	}
	if f.Size < 0 {
		return Source{}, fail(CodeForward, errForward)
	}
	if s.MaxBytes > 0 && f.Size > s.MaxBytes {
		return Source{}, fail(CodeTooLarge, errTooLarge)
	}
	// Bot API file_size and file_name are both optional. A large file with no
	// usable metadata cannot be correlated safely, so reject it early.
	if !f.Photo && f.Size <= 0 && f.Name == "" {
		return Source{}, fail(CodeForward, errForward)
	}
	return Source{Peer: s.username, Mode: "time", First: m.Date - 1, Last: m.Date + 1, Forward: f}, nil
}

func (c Config) allows(user, chat int64) bool {
	return user > 0 && user == chat && slices.Contains(c.Users, user)
}

func errorText(lang Lang, err error) string {
	code := ErrorCodeOf(err)
	if code == "" {
		code = CodeInternal
	}
	return code.Message(lang)
}

func okText(lang Lang, action TaskAction, id string) string {
	key := map[TaskAction]string{
		ActionConfirm: "ok_confirm",
		ActionPause:   "ok_pause",
		ActionResume:  "ok_resume",
		ActionCancel:  "ok_cancel",
		ActionRetry:   "ok_retry",
		ActionArchive: "ok_archive",
		ActionRefuse:  "ok_refuse",
	}[action]
	if key == "" {
		return id
	}
	return text(lang, key, id)
}

func (s *service) handle(ctx context.Context, b *bot.Bot, u *models.Update) {
	if s.q.DB == nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	m := u.Message
	var user int64
	var code, textInput string
	callback := false
	if cb := u.CallbackQuery; cb != nil {
		callback = true
		user = cb.From.ID
		code = cb.From.LanguageCode
		m = cb.Message.Message
		if m == nil || !s.allows(user, m.Chat.ID) || m.From == nil || m.From.ID != b.ID() {
			_, _ = b.AnswerCallbackQuery(ctx, &bot.AnswerCallbackQueryParams{CallbackQueryID: cb.ID})
			return
		}
		textInput = "/" + cb.Data
	} else {
		if m == nil || m.From == nil || !s.allows(m.From.ID, m.Chat.ID) {
			return
		}
		user = m.From.ID
		code = m.From.LanguageCode
		textInput = strings.TrimSpace(m.Text)
		s.noteArchiveChatActivity(b.ID(), user, m.ID)
	}
	lang := s.resolveLang(ctx, user, code)
	answer := func(txt string) {
		if txt == "" {
			txt = "—"
		}
		r := []rune(txt)
		_, _ = s.sendChatMessage(ctx, b, user, &bot.SendMessageParams{ChatID: user, Text: string(r[:min(len(r), 3500)])})
	}
	notice := ""
	var archiveRequest, taskCard string
	staleTaskCard := false
	checkTaskCard := func(id string) error {
		if !callback {
			return nil
		}
		j, err := s.q.getOwned(ctx, user, id)
		if err != nil {
			return err
		}
		taskCard = j.ID
		if j.Msg <= 0 || m.ID != j.Msg || j.Error == CodeArchiveHeld || s.groupedArchiveTask(j) {
			staleTaskCard = true
			return fail(CodeConflict, errConflict)
		}
		return nil
	}
	run := func() error {
		if textInput == "" {
			src, e := s.forward(m)
			if e != nil {
				return e
			}
			return s.submit(ctx, user, src, false, lang)
		}
		cmd, arg, _ := strings.Cut(textInput, " ")
		arg = strings.TrimSpace(arg)
		switch cmd {
		case "/help", "/start":
			answer(text(lang, "help"))
		case "/settings":
			answer(text(lang, "lang_current", langName(lang)) + "\n" + text(lang, "lang_usage"))
		case "/language", "/lang":
			if arg == "" {
				answer(text(lang, "lang_current", langName(lang)) + "\n" + text(lang, "lang_usage"))
				return nil
			}
			l, ok := ParseLanguage(arg)
			if !ok {
				return fail(CodeInvalid, invalid)
			}
			if e := s.q.setLang(ctx, user, l); e != nil {
				return e
			}
			lang = l
			answer(text(lang, "lang_set"))
		case "/queue", "/tasks":
			var states []State
			if arg != "" {
				var e error
				states, e = ParseStates(arg)
				if e != nil {
					return e
				}
			}
			tasks, e := s.List(ctx, TaskFilter{User: user, States: states, Limit: 20, HideHeld: len(states) == 0})
			if e != nil {
				return e
			}
			if len(tasks) == 0 {
				answer(text(lang, "queue_empty"))
				return nil
			}
			var out strings.Builder
			for _, t := range tasks {
				out.WriteString(brief(t, lang))
				out.WriteByte('\n')
			}
			answer(out.String())
		case "/task":
			if arg == "" {
				return fail(CodeInvalid, invalid)
			}
			t, e := s.Get(ctx, user, arg)
			if e != nil {
				return e
			}
			answer(describe(t, lang, true))
		case "/status":
			n, e := usage(s.Stage)
			if e != nil {
				return e
			}
			node := "?"
			if s.api != nil {
				if v, err := s.api.Current(ctx); err == nil {
					node = v
				}
			}
			answer(text(lang, "status", supported, s.online.Load(), node, formatBytes(n), formatBytes(s.MaxBytes)))
		case "/storage":
			v, e := s.storageView()
			if e != nil {
				return e
			}
			var summary strings.Builder
			for _, t := range v.Targets {
				st := v.Status[t.Name]
				fmt.Fprintf(&summary, "%s %s · %s · ready=%t · %s / %s\n", t.Name, t.Path, t.Strategy, st.Ready, formatBytes(st.Free), formatBytes(st.Total))
			}
			report := text(lang, "storage_report", summary.String())
			if user == s.Owner {
				_, e = s.sendChatMessage(ctx, b, user, &bot.SendMessageParams{
					ChatID: user, Text: report,
					ReplyMarkup: &models.InlineKeyboardMarkup{InlineKeyboard: [][]models.InlineKeyboardButton{{
						{Text: text(lang, "clear_all"), CallbackData: "clean_all"},
					}}},
				})
				return e
			}
			answer(report)
		case "/clean_all":
			if user != s.Owner || arg != "" || (callback && !hasCallback(m, "clean_all")) {
				return errUnauthorized
			}
			plan, e := s.previewStageClear(ctx, user)
			if e != nil {
				return e
			}
			if plan.Tasks == 0 {
				answer(text(lang, "clear_empty", plan.Skipped))
				return nil
			}
			_, e = s.sendChatMessage(ctx, b, user, &bot.SendMessageParams{
				ChatID: user, Text: text(lang, "clear_preview", plan.Tasks, plan.Files, formatBytes(plan.Bytes), plan.Skipped),
				ReplyMarkup: &models.InlineKeyboardMarkup{InlineKeyboard: [][]models.InlineKeyboardButton{{
					{Text: text(lang, "clear_yes"), CallbackData: "clear_yes " + plan.Token},
					{Text: text(lang, "button_cancel"), CallbackData: "clear_no " + plan.Token},
				}}},
			})
			return e
		case "/clear_yes", "/clear_no":
			if !callback || user != s.Owner || !hasCallback(m, u.CallbackQuery.Data) {
				return errUnauthorized
			}
			ok := cmd == "/clear_yes"
			result, e := s.finishStageClear(ctx, user, arg, ok)
			if e != nil && !errors.Is(e, errConflict) {
				return e
			}
			notice = text(lang, "clear_abort")
			if e != nil {
				notice = text(lang, "clear_expired")
			} else if ok {
				notice = text(lang, "ok_clean", result.Tasks, result.Files, formatBytes(result.Bytes)) + text(lang, "clear_skip", result.Skipped)
			}
			if e = s.editArchiveMessage(ctx, archivePrompt{chat: user, msg: m.ID}, notice, emptyKeyboard()); e != nil {
				answer(notice)
			}
		case "/archive_all":
			if callback || arg != "" {
				return fail(CodeInvalid, invalid)
			}
			result, e := s.archiveAll(ctx, user)
			if e != nil {
				return e
			}
			if result.Tasks == 0 {
				answer(text(lang, "archive_all_empty"))
				return nil
			}
			answer(text(lang, "archive_all_done", result.Tasks, result.Files, result.Targets))
		case "/storage_page", "/storage_preview_page":
			if !callback || user != s.Owner {
				return errUnauthorized
			}
			args := strings.Fields(arg)
			preview := cmd == "/storage_preview_page"
			var request string
			if preview {
				if len(args) != 1 {
					return invalid
				}
			} else {
				if len(args) != 2 {
					return invalid
				}
				request = args[0]
			}
			page, e := strconv.Atoi(args[len(args)-1])
			if e != nil {
				return invalid
			}
			if e = s.archivePage(ctx, m, request, page, preview); e != nil {
				return e
			}
			notice = text(lang, "archive_page_updated")
		case "/storage_confirm", "/storage_decline", "/storage_cancel", "/storage_undo":
			if !callback || user != s.Owner {
				return errUnauthorized
			}
			archiveRequest = arg
			if cmd == "/storage_confirm" {
				notice = text(lang, "ok_store_confirm")
			} else if cmd == "/storage_undo" {
				notice = text(lang, "archive_undo_done")
			} else if cmd == "/storage_cancel" {
				notice = text(lang, "archive_cancel_notice")
			} else {
				notice = text(lang, "ok_store_decline")
			}
			return s.decideArchiveCallback(ctx, b, m, cmd[1:], arg)
		case "/flush":
			if _, e := s.q.Exec("UPDATE jobs SET due=0,updated=unixepoch() WHERE state='WAITING_FOR_VOLUME'"); e != nil {
				return e
			}
			answer(text(lang, "flush_done"))
		case "/node":
			if user != s.Owner {
				return fail(CodeUnauthorized, errUnauthorized)
			}
			if s.api == nil || s.http == nil {
				return fail(CodeInternal, errors.New("proxy unavailable"))
			}
			if arg == "" {
				v, e := s.nodes(ctx)
				if e != nil {
					return e
				}
				answer(v)
				return nil
			}
			s.offline()
			if e := s.api.Switch(ctx, arg); e != nil {
				return e
			}
			s.http.CloseIdleConnections()
			// Re-validate immediately instead of waiting for the next monitor
			// tick; the monitor still retries if the core is still applying.
			if e := s.health(ctx); e != nil {
				answer(text(lang, "node_switched"))
				return nil
			}
			s.online.Store(true)
			answer(text(lang, "node_verified"))
		case "/confirm", "/pause", "/resume", "/cancel", "/retry", "/archive", "/refuse":
			action := map[string]TaskAction{
				"/confirm": ActionConfirm,
				"/pause":   ActionPause,
				"/resume":  ActionResume,
				"/cancel":  ActionCancel,
				"/retry":   ActionRetry,
				"/archive": ActionArchive,
				"/refuse":  ActionRefuse,
			}[cmd]
			if arg == "" {
				return fail(CodeInvalid, invalid)
			}
			if e := checkTaskCard(arg); e != nil {
				return e
			}
			t, e := s.Control(ctx, user, arg, action)
			if e != nil {
				return e
			}
			notice = okText(lang, action, t.ID)
		case "/clean":
			ids := strings.Fields(arg)
			if len(ids) == 0 || callback && len(ids) != 1 {
				return fail(CodeInvalid, invalid)
			}
			if callback {
				if e := checkTaskCard(ids[0]); e != nil {
					return e
				}
			}
			res, e := s.Clean(ctx, user, ids)
			if e != nil {
				return e
			}
			notice = text(lang, "ok_clean", res.Tasks, res.Files, formatBytes(res.Bytes))
		case "/album", "/history":
			src, e := ParseSource(arg, cmd == "/history")
			if e != nil {
				return e
			}
			src.Album = cmd == "/album"
			return s.submit(ctx, user, src, !src.Album, lang)
		default:
			sources, e := ParseLinks(textInput)
			if e != nil {
				return e
			}
			for _, src := range sources {
				if e := s.submit(ctx, user, src, false, lang); e != nil {
					return e
				}
			}
		}
		return nil
	}
	err := run()
	if callback && archiveRequest != "" && err == nil {
		select {
		case s.storageChanged <- struct{}{}:
		default:
		}
	}
	if callback {
		txt := notice
		alert := false
		if err != nil {
			txt = errorText(lang, err)
			if archiveRequest != "" && (ErrorCodeOf(err) == CodeInvalid || ErrorCodeOf(err) == CodeConflict) {
				txt = text(lang, "prompt_closed")
			}
			alert = true
		}
		if txt == "" {
			txt = "—"
		}
		r := []rune(txt)
		_, _ = b.AnswerCallbackQuery(ctx, &bot.AnswerCallbackQueryParams{
			CallbackQueryID: u.CallbackQuery.ID,
			Text:            string(r[:min(len(r), 190)]),
			ShowAlert:       alert,
		})
		// Acknowledge the interaction first. Cleanup is best effort and must
		// not turn a committed decision into a failed operation.
		if archiveRequest != "" {
			confirmed := err == nil && strings.HasPrefix(textInput, "/storage_confirm ")
			ended := err == nil && (strings.HasPrefix(textInput, "/storage_cancel ") || strings.HasPrefix(textInput, "/storage_undo "))
			if confirmed || ended || strings.HasPrefix(textInput, "/storage_undo ") {
				// The callback is already acknowledged; show the replacement
				// progress before removing individual cards. The prompt loop
				// retries any failed delivery/cleanup independently.
				s.refreshArchiveRuns(ctx)
			}
			s.cleanArchivePrompts(ctx, archiveRequest)
			if confirmed || ended {
				s.cleanGroupedArchiveCards(ctx)
			}
		}
		if staleTaskCard && m.ID > 0 && hasCallback(m, u.CallbackQuery.Data) {
			nctx, cancel := context.WithTimeout(ctx, 4*time.Second)
			_, _ = b.EditMessageReplyMarkup(nctx, &bot.EditMessageReplyMarkupParams{
				ChatID: user, MessageID: m.ID, ReplyMarkup: emptyKeyboard(),
			})
			cancel()
		} else if taskCard != "" && ErrorCodeOf(err) == CodeConflict {
			s.notify(ctx, job{ID: taskCard})
		}
		return
	}
	if err != nil {
		answer(errorText(lang, err))
		return
	}
	if notice != "" {
		answer(notice)
	}
}

// Never forward the full profile object (including network addresses) to Telegram.
func (s *service) nodes(ctx context.Context) (string, error) {
	raw, e := s.api.Nodes(ctx)
	if e != nil {
		return "", e
	}
	var list []struct {
		IndexID, Remarks string
		IsCurrent        bool
	}
	if e = json.Unmarshal([]byte(raw), &list); e != nil {
		return "", e
	}
	var out strings.Builder
	for _, node := range list {
		if node.IsCurrent {
			out.WriteString("* ")
		}
		fmt.Fprintf(&out, "%s %s\n", node.IndexID, strings.Join(strings.Fields(node.Remarks), " "))
	}
	return out.String(), nil
}
