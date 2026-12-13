package vault

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
	"slices"
	"strings"
	"televault/internal/storage"
	"time"
)

const help = `TeleVault · 发送消息链接，每行一个，最多 10 条。主账号可直接转发文件。
/album 消息链接
/history 群组或话题链接 起始ID 结束ID [mp4,jpg]
日期也可用 YYYY-MM-DD（UTC）
/queue /status /storage /flush /node
/pause /resume /cancel 后接任务 ID`

func buttons(j job) *models.InlineKeyboardMarkup {
	var keys []models.InlineKeyboardButton
	add := func(label, action string) {
		keys = append(keys, models.InlineKeyboardButton{Text: label, CallbackData: action + " " + j.ID})
	}
	switch j.State {
	case "CONFIRM":
		add("确认范围", "confirm")
	case "PAUSED":
		add("恢复", "resume")
	case "QUEUED", "RESOLVING", "DOWNLOADING", "RETRY_WAIT":
		add("暂停", "pause")
	}
	if len(keys) == 0 {
		return nil
	}
	add("取消", "cancel")
	return &models.InlineKeyboardMarkup{InlineKeyboard: [][]models.InlineKeyboardButton{keys}}
}
func summary(j job, speed int64) string {
	text := fmt.Sprintf("%s\n%s · %.2f MiB", j.ID, j.State, float64(j.Bytes)/(1<<20))
	if j.Total > 0 {
		text += fmt.Sprintf(" / %.2f MiB", float64(j.Total)/(1<<20))
	}
	if speed > 0 {
		text += fmt.Sprintf(" · %.2f MiB/s", float64(speed)/(1<<20))
		if j.Total > j.Bytes {
			text += fmt.Sprintf(" · ETA %ds", (j.Total-j.Bytes)/speed)
		}
	}
	if j.State == "CONFIRM" {
		a := j.Source
		text += fmt.Sprintf("\n%s topic=%d %s %d–%d %s", a.Peer, a.Topic, a.Mode, a.First, a.Last, a.Extensions)
	}
	return text
}
func (s *service) notify(ctx context.Context, j job, speed int64) {
	j, e := s.q.get(j.ID)
	if e != nil || j.Msg == 0 || !slices.Contains(s.Users, j.User) {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	_, _ = s.bot.EditMessageText(ctx, &bot.EditMessageTextParams{ChatID: j.User, MessageID: j.Msg, Text: summary(j, speed), ReplyMarkup: buttons(j)})
}
func (s *service) submit(ctx context.Context, user int64, src Source, confirm bool) error {
	j, e := s.q.add(user, s.Backend, src, confirm)
	if e != nil {
		return e
	}
	m, e := s.bot.SendMessage(ctx, &bot.SendMessageParams{ChatID: user, Text: summary(j, 0), ReplyMarkup: buttons(j)})
	if e != nil {
		return e
	}
	_, e = s.q.Exec(`UPDATE jobs SET msg=? WHERE id=?`, m.ID, j.ID)
	if current, err := s.q.get(j.ID); err == nil && current.State != j.State {
		s.notify(ctx, current, 0)
	}
	return e
}
func (s *service) forward(m *models.Message) (Source, error) {
	if m.From == nil || m.From.ID != s.Owner || m.HasProtectedContent || m.Date <= 0 {
		return Source{}, invalid
	}
	f := &Forward{BotID: s.bot.ID(), Date: m.Date, Update: m.ID, Caption: m.Caption}
	switch {
	case m.Document != nil:
		f.Name = m.Document.FileName
		f.Size = m.Document.FileSize
	case m.Video != nil:
		f.Name = m.Video.FileName
		f.Size = m.Video.FileSize
	case len(m.Photo) > 0:
		f.Photo = true
	case m.Audio != nil:
		f.Name = m.Audio.FileName
		f.Size = m.Audio.FileSize
	default:
		return Source{}, invalid
	}
	return Source{Peer: s.username, Mode: "time", First: m.Date - 1, Last: m.Date + 1, Forward: f}, nil
}
func (c Config) allows(user, chat int64) bool {
	return user > 0 && user == chat && slices.Contains(c.Users, user)
}
func (s *service) handle(ctx context.Context, b *bot.Bot, u *models.Update) {
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	m := u.Message
	var user int64
	var text string
	if cb := u.CallbackQuery; cb != nil {
		m = cb.Message.Message
		user = cb.From.ID
		if m == nil || !s.allows(user, m.Chat.ID) || m.From == nil || m.From.ID != b.ID() {
			return
		}
		text = "/" + cb.Data
		_, _ = b.AnswerCallbackQuery(ctx, &bot.AnswerCallbackQueryParams{CallbackQueryID: cb.ID})
	} else {
		if m == nil || m.From == nil || !s.allows(m.From.ID, m.Chat.ID) {
			return
		}
		user = m.From.ID
		text = strings.TrimSpace(m.Text)
	}
	answer := func(txt string) {
		if txt == "" {
			txt = "—"
		}
		r := []rune(txt)
		_, _ = b.SendMessage(ctx, &bot.SendMessageParams{ChatID: user, Text: string(r[:min(len(r), 3500)])})
	}
	run := func() error {
		if text == "" {
			src, e := s.forward(m)
			if e != nil {
				return e
			}
			return s.submit(ctx, user, src, false)
		}
		cmd, arg, _ := strings.Cut(text, " ")
		arg = strings.TrimSpace(arg)
		switch cmd {
		case "/help", "/start", "/settings":
			answer(help)
		case "/queue":
			v, e := s.q.pending(user)
			if e != nil {
				return e
			}
			answer(v)
		case "/status":
			n, e := usage(s.Stage)
			if e != nil {
				return e
			}
			node, err := s.api.Current(ctx)
			if err != nil {
				node = "?"
			}
			answer(fmt.Sprintf("tdl %s · proxy=%t · %s\nstaging %.2f / %.2f GiB", supported, s.online.Load(), node, float64(n)/(1<<30), float64(s.MaxBytes)/(1<<30)))
		case "/storage":
			v, e := storage.Call(ctx, s.Socket, storage.Request{Backend: s.Backend})
			if e != nil {
				return e
			}
			answer(v)
		case "/flush":
			_, e := s.q.Exec("UPDATE jobs SET due=0 WHERE state='WAITING_FOR_VOLUME'")
			if e != nil {
				return e
			}
			answer("已触发归档检查")
		case "/node":
			if user != s.Owner {
				return invalid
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
			answer("节点已切换，等待代理检查")
		case "/confirm", "/pause", "/resume", "/cancel":
			if e := s.q.control(user, arg, cmd[1:]); e != nil {
				return e
			}
			if cmd == "/pause" || cmd == "/cancel" {
				s.interrupt(arg)
			}
			s.notify(ctx, job{ID: arg}, 0)
		case "/album", "/history":
			src, e := parse(arg, cmd == "/history")
			if e != nil {
				return e
			}
			src.Album = cmd == "/album"
			return s.submit(ctx, user, src, !src.Album)
		default:
			links := strings.Fields(text)
			if len(links) > 10 {
				return invalid
			}
			var sources []Source
			for _, l := range links {
				src, e := parse(l, false)
				if e != nil {
					return e
				}
				sources = append(sources, src)
			}
			for _, src := range sources {
				if e := s.submit(ctx, user, src, false); e != nil {
					return e
				}
			}
		}
		return nil
	}
	if run() != nil {
		answer("无法执行。请检查权限、参数、代理或存储状态。/help")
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
