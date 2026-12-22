package vault

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
)

func TestPrivateBotSubmission(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/sendMessage") {
			t.Errorf("unexpected bot method %s", r.URL.Path)
		}
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"ok":true,"result":{"message_id":17,"date":123,"chat":{"id":9,"type":"private"},"text":"ok"}}`)
	}))
	defer server.Close()
	b, e := bot.New("123456:test", bot.WithSkipGetMe(), bot.WithServerURL(server.URL))
	must(t, e)
	q, e := openDB(filepath.Join(t.TempDir(), "db"))
	must(t, e)
	defer q.Close()
	s := &service{Config: Config{Users: []int64{9}, Backend: "media", Owner: 9}, bot: b, q: q}
	m := &models.Message{From: &models.User{ID: 99}, Chat: models.Chat{ID: 99}, Text: "https://t.me/channel/788"}
	u := &models.Update{Message: m}
	s.handle(t.Context(), b, u)
	m.From.ID = 9
	s.handle(t.Context(), b, u)
	if calls.Load() != 0 {
		t.Fatal("answered non-private or unauthorized sender")
	}
	m.Chat.ID = 9
	s.handle(t.Context(), b, u)
	s.handle(t.Context(), b, u)
	j, e := q.claim(false)
	must(t, e)
	if j.User != 9 || j.Msg != 17 || j.Source.Peer != "channel" || j.Source.First != 788 || calls.Load() != 2 {
		t.Fatal(j)
	}
	if _, err := q.claim(false); err == nil {
		t.Fatal("duplicate created")
	}
}

func TestAlbumSelection(t *testing.T) {
	s, e := parse("https://t.me/channel/2", false)
	must(t, e)
	s.Album = true
	var x exported
	must(t, json.Unmarshal([]byte(`{"id":555,"messages":[{"id":1,"file":"1.jpg","raw":{"GroupedID":3}},{"id":2,"file":"2.jpg","raw":{"GroupedID":3}},{"id":3,"file":"x.jpg","raw":{"GroupedID":4}}]}`), &x))
	p, e := s.selectMedia(x)
	must(t, e)
	if len(p.Messages) != 2 {
		t.Fatal(p)
	}
}
func TestSettings(t *testing.T) {
	root := filepath.ToSlash(t.TempDir())
	text := fmt.Sprintf(`Owner=7
Users=[7]
Data="%[1]s/data"
Stage="%[1]s/stage"
TDL="%[1]s/tdl"
Socket="ignored-legacy-setting"
BotSecret="%[1]s/one"
APISecret="%[1]s/two"
Backend="media"
Namespace="vault"
Socks="socks5://proxy:10808"
WebAPI="http://proxy:5080"
Limit=2
Threads=4
MaxBytes=1024`, root)
	path := filepath.Join(root, "app.toml")
	for _, pathName := range []string{"data", "stage", "tdl", "one", "two"} {
		full := root + "/" + pathName
		text = strings.ReplaceAll(text, `"`+full+`"`, `'`+filepath.FromSlash(full)+`'`)
	}
	must(t, os.WriteFile(path, []byte(text), 0600))
	_, e := Load(path)
	must(t, e)
	for _, bad := range []string{strings.Replace(text, "Users=[7]", "Users=[]", 1), strings.Replace(text, "socks5://proxy:10808", "", 1), strings.Replace(text, "vault", "../outside", 1), text + "\nUnknown=true"} {
		must(t, os.WriteFile(path, []byte(bad), 0600))
		if _, e = Load(path); e == nil {
			t.Error("invalid configuration accepted")
		}
	}
}

func TestBotDuplicateTaskKeepsCanonicalCard(t *testing.T) {
	s, b, q, rec := newBotService(t)
	m := &models.Message{From: &models.User{ID: 9, LanguageCode: "en"},
		Chat: models.Chat{ID: 9, Type: models.ChatTypePrivate}, ID: 1, Date: 1, Text: "https://t.me/channel/7"}
	s.handle(t.Context(), b, &models.Update{Message: m})
	s.handle(t.Context(), b, &models.Update{Message: m})
	var id string
	var msg int
	must(t, q.QueryRow(`SELECT id,msg FROM jobs`).Scan(&id, &msg))
	if msg != 11 {
		t.Fatalf("canonical card overwritten: %d", msg)
	}
	rec.mu.Lock()
	if len(rec.sent) != 2 || !strings.Contains(rec.sent[1], "Task already exists") ||
		!strings.Contains(rec.markup[0], "pause ") || rec.markup[1] != "" {
		t.Errorf("unexpected duplicate response: %v %v", rec.sent, rec.markup)
	}
	rec.mu.Unlock()
	callback := func(messageID int) {
		data := "pause " + id
		cb := &models.CallbackQuery{ID: "cb", From: *m.From, Data: data,
			Message: models.MaybeInaccessibleMessage{Type: models.MaybeInaccessibleMessageTypeMessage,
				Message: &models.Message{ID: messageID, From: &models.User{ID: b.ID()}, Chat: m.Chat,
					ReplyMarkup: &models.InlineKeyboardMarkup{InlineKeyboard: [][]models.InlineKeyboardButton{{{Text: "Pause", CallbackData: data}}}}}}}
		s.handle(t.Context(), b, &models.Update{CallbackQuery: cb})
	}
	// A stale card from an older release cannot operate on the task.
	callback(99)
	j, e := q.get(id)
	must(t, e)
	if j.State != StateQueued {
		t.Fatal(j.State)
	}
	rec.mu.Lock()
	if len(rec.editedIDs) != 1 || rec.editedIDs[0] != 99 || rec.editedMarkup[0] != `{"inline_keyboard":[]}` {
		t.Errorf("stale keyboard not removed: %v %v", rec.editedIDs, rec.editedMarkup)
	}
	rec.mu.Unlock()
	callback(msg)
	j, e = q.get(id)
	must(t, e)
	if j.State != StatePaused {
		t.Fatal(j.State)
	}
	_, e = q.Exec(`UPDATE jobs SET state='COMPLETED' WHERE id=?`, id)
	must(t, e)
	s.notify(t.Context(), j)
	rec.mu.Lock()
	defer rec.mu.Unlock()
	last := len(rec.editedIDs) - 1
	if rec.editedIDs[last] != msg || rec.editedMarkup[last] != `{"inline_keyboard":[]}` || !strings.Contains(rec.edited[last], "Completed") {
		t.Fatalf("completed card retained controls: %v %v %v", rec.editedIDs, rec.editedMarkup, rec.edited)
	}
	if buttons(job{ID: id, State: StateCancelled, Cleaning: true}, LangEN, 9) != nil {
		t.Fatal("cleanup-in-progress card offers an illegal retry")
	}
}
