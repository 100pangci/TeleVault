package vault

import (
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
	"televault/internal/storage"
)

func TestArchiveConfirmationCycle(t *testing.T) {
	ctx := t.Context()
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/sendMessage") {
			t.Errorf("unexpected %s", r.URL.Path)
		}
		msg, keys := r.FormValue("text"), r.FormValue("reply_markup")
		if !strings.Contains(msg, "/archive/disk") || !strings.Contains(keys, "storage_confirm ") || !strings.Contains(keys, "storage_decline ") {
			t.Errorf("incomplete prompt %q %q", msg, keys)
		}
		calls.Add(1)
		fmt.Fprint(w, `{"ok":true,"result":{"message_id":17}}`)
	}))
	defer server.Close()
	client, e := bot.New("123456:test", bot.WithSkipGetMe(), bot.WithServerURL(server.URL))
	must(t, e)
	db := filepath.Join(t.TempDir(), "tasks.db")
	st := storage.Status{}
	openService := func() *service {
		q, e := openDB(db)
		must(t, e)
		s := &service{Config: Config{Owner: 9, Backend: "media"}, q: q, bot: client, probeTarget: func(storage.Target) (storage.Status, error) { return st, nil }}
		s.online.Store(true)
		return s
	}
	s := openService()
	defer func() { s.q.Close() }()
	target := storage.Target{Name: "media", Path: "/archive/disk", Strategy: "mount_confirm", MinFree: 20, Device: "8:1", FSType: "ext4"}
	must(t, s.saveTargets([]storage.Target{target}))
	j, e := s.q.add(9, "media", Source{Peer: "example"}, false)
	must(t, e)
	_, e = s.q.Exec(`UPDATE jobs SET state='DOWNLOADING' WHERE id=?`, j.ID)
	must(t, e)
	must(t, s.q.stage(j, []file{{Name: "a", SHA: strings.Repeat("a", 64), Size: 10}, {Name: "b", SHA: strings.Repeat("b", 64), Size: 5}}))
	b, e := s.pending("media")
	must(t, e)
	attempt := func(want int32, wantErr error) {
		t.Helper()
		if e := s.commitFile(ctx, b[0]); !errors.Is(e, wantErr) {
			t.Fatalf("archive result = %v, want %v", e, wantErr)
		}
		if calls.Load() != want {
			t.Fatalf("got %d prompts, want %d", calls.Load(), want)
		}
	}
	attempt(0, errStorage)
	st = storage.Status{Ready: true, Identity: "cycle1", Free: 34}
	attempt(0, errStorage)
	st.Free = 35
	attempt(1, errAwaitingConfirmation)
	attempt(1, errAwaitingConfirmation)
	v, e := s.storageView()
	must(t, e)
	if len(v.Requests) != 1 || v.Requests[0].Count != 2 || v.Requests[0].Bytes != 15 {
		t.Fatal(v)
	}
	id := v.Requests[0].ID
	must(t, s.q.Close())
	s = openService()
	attempt(1, errAwaitingConfirmation)
	must(t, s.decide(ctx, "storage_decline", id))
	attempt(1, errArchiveDeclined)
	if s.decide(ctx, "storage_confirm", id) == nil {
		t.Fatal("decline replayed")
	}
	must(t, s.q.Close())
	s = openService()
	attempt(1, errArchiveDeclined)
	must(t, s.decide(ctx, "storage_retry", id))
	attempt(2, errAwaitingConfirmation)
	c, e := s.request("media")
	must(t, e)
	st.Identity = "cycle2"
	if s.decide(ctx, "storage_confirm", c.ID) == nil {
		t.Fatal("stale mount approved")
	}
	attempt(3, errAwaitingConfirmation)
	c, e = s.request("media")
	must(t, e)
	st.Free = 34
	if s.decide(ctx, "storage_confirm", c.ID) == nil {
		t.Fatal("insufficient space approved")
	}
	st.Free = 35
	attempt(4, errAwaitingConfirmation)
	c, e = s.request("media")
	must(t, e)
	_, e = s.q.Exec(`UPDATE files SET sha=? WHERE name='b'`, strings.Repeat("c", 64))
	must(t, e)
	if s.decide(ctx, "storage_confirm", c.ID) == nil {
		t.Fatal("changed manifest approved")
	}
	attempt(5, errAwaitingConfirmation)
	c, e = s.request("media")
	must(t, e)
	must(t, s.decide(ctx, "storage_confirm", c.ID))
	b, e = s.pending("media")
	must(t, e)
	must(t, s.authorize(ctx, target, st, b))
	// Even if an older kernel recycles the mount ID, observing the gap must
	// permanently invalidate the previous approval.
	st.Ready, st.Identity = false, "underlying"
	attempt(5, errStorage)
	st.Ready, st.Identity = true, "cycle2"
	attempt(6, errAwaitingConfirmation)
	c, e = s.request("media")
	must(t, e)
	must(t, s.decide(ctx, "storage_decline", c.ID))
	st.Identity = "cycle4"
	attempt(7, errAwaitingConfirmation)
	target.MinFree++
	must(t, s.saveTargets([]storage.Target{target}))
	if _, e = s.request("media"); !errors.Is(e, sql.ErrNoRows) {
		t.Fatal("config change kept grant")
	}
}

func TestArchiveCallbackOwnerOnly(t *testing.T) {
	s, client, q, _ := newBotService(t)
	s.Users = append(s.Users, 10)
	_, err := q.Exec(`INSERT INTO archive_requests(target,id,identity,manifest,state) VALUES('media','request','mount','digest','pending')`)
	must(t, err)
	for _, user := range []int64{10, 9} {
		cb := &models.CallbackQuery{ID: "cb", From: models.User{ID: user}, Data: "storage_decline request"}
		cb.Message = models.MaybeInaccessibleMessage{Type: models.MaybeInaccessibleMessageTypeMessage, Message: &models.Message{From: &models.User{ID: client.ID()}, Chat: models.Chat{ID: user, Type: models.ChatTypePrivate}}}
		s.handle(t.Context(), client, &models.Update{CallbackQuery: cb})
		c, err := s.request("media")
		must(t, err)
		if (user == 9) != (c.State == "declined") {
			t.Fatalf("user %d: unexpected state %s", user, c.State)
		}
	}
}

func TestArchiveMigrationRequiresExplicitTarget(t *testing.T) {
	path := filepath.Join(t.TempDir(), "db")
	q, e := openDB(path)
	must(t, e)
	j, e := q.add(1, "media", Source{Peer: "example"}, false)
	must(t, e)
	_, e = q.Exec(`DROP TABLE archive_requests; DELETE FROM meta WHERE key='archive_targets'`)
	must(t, e)
	must(t, q.Close())
	q, e = openDB(path)
	must(t, e)
	defer q.Close()
	s := &service{q: q}
	_, e = q.get(j.ID)
	must(t, e)
	if _, e = s.target("media"); e == nil {
		t.Fatal("legacy job redirected")
	}
	for _, path := range []string{"/data", "/archive/../data", "/archive2"} {
		if s.saveTargets([]storage.Target{{Name: "media", Path: path, Strategy: "direct"}}) == nil {
			t.Fatal(path)
		}
	}
}

func TestArchiveWorkerWaitReasons(t *testing.T) {
	s, _, q, rec := newBotService(t)
	target, st, b := archivePromptFixture(t, s)
	id := b[0].Task
	// Stale storage error from an older release must repair itself on retry.
	_, e := q.Exec(`UPDATE jobs SET state='WAITING_FOR_VOLUME',error='storage',due=0,msg=42 WHERE id=?`, id)
	must(t, e)
	attempt := func(want ErrorCode) {
		t.Helper()
		_, e := q.Exec(`UPDATE jobs SET due=0 WHERE id=?`, id)
		must(t, e)
		j, e := q.claim(true)
		must(t, e)
		s.archiveJob(t.Context(), j)
		var state State
		var code ErrorCode
		var remaining, uncommitted int
		must(t, q.QueryRow(`SELECT state,error,due-unixepoch() FROM jobs WHERE id=?`, id).Scan(&state, &code, &remaining))
		must(t, q.QueryRow(`SELECT count(*) FROM files WHERE job=? AND receipt IS NULL`, id).Scan(&uncommitted))
		if state != StateWaitingVolume || code != want || remaining < 8 || remaining > 10 || uncommitted != 1 {
			t.Fatalf("state=%s code=%s retry=%d uncommitted=%d, want %s", state, code, remaining, uncommitted, want)
		}
	}
	attempt(CodeConfirm)
	if got := rec.lastEdited(); !strings.Contains(got, CodeConfirm.Message(LangEN)) || strings.Contains(got, CodeStorage.Message(LangEN)) {
		t.Fatal(got)
	}
	c, e := s.request(target.Name)
	must(t, e)
	if c.State != "pending" || !c.notified {
		t.Fatal(c)
	}
	attempt(CodeConfirm)
	again, e := s.request(target.Name)
	must(t, e)
	if again != c {
		t.Fatalf("repeated request: %+v", again)
	}
	must(t, s.decide(t.Context(), "storage_decline", c.ID))
	attempt(CodeDeclined)
	if got := rec.lastEdited(); !strings.Contains(got, CodeDeclined.Message(LangEN)) {
		t.Fatal(got)
	}
	attempt(CodeDeclined)
	after, e := s.request(target.Name)
	must(t, e)
	if after.ID != c.ID || after.State != "declined" || !after.notified {
		t.Fatal(after)
	}
	st.Ready = false
	attempt(CodeStorage)
	if got := rec.lastEdited(); !strings.Contains(got, CodeStorage.Message(LangEN)) {
		t.Fatal(got)
	}
	if len(rec.sent) != 1 {
		t.Fatalf("duplicate prompt: %d", len(rec.sent))
	}
}

func TestArchiveWaitTaskCards(t *testing.T) {
	for _, l := range []Lang{LangHans, LangHant, LangEN} {
		for _, code := range []ErrorCode{CodeConfirm, CodeDeclined, CodeStorage} {
			task := Task{ID: "archive-task", State: StateWaitingVolume, Error: code, Percent: -1}
			msg := code.Message(l)
			if msg == "" || msg == errorKeys[code] || msg == CodeInternal.Message(l) {
				t.Fatalf("%s/%s missing translation", l, code)
			}
			for _, card := range []string{brief(task, l), describe(task, l, false), describe(task, l, true)} {
				if !strings.Contains(card, msg) || !strings.Contains(card, taskStateLabel(l, task)) {
					t.Fatal(card)
				}
				if isArchiveWait(code) && (strings.Contains(card, CodeStorage.Message(l)) || strings.Contains(card, stateLabel(l, StateWaitingVolume))) {
					t.Fatal(card)
				}
			}
			if isArchiveWait(code) && strings.Contains(describe(task, l, false), text(l, "error")+":") {
				t.Fatal("decision presented as error")
			}
		}
	}
}
