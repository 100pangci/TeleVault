package vault

import (
	"database/sql"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
	"televault/internal/storage"
)

func archivePromptFixture(t *testing.T, s *service) (storage.Target, *storage.Status, batch) {
	t.Helper()
	target := storage.Target{Name: "media", Path: "/archive/disk", Strategy: "mount_confirm", Device: "8:1", FSType: "ext4"}
	status := &storage.Status{Ready: true, Identity: "mount", Free: 100}
	s.probeTarget = func(storage.Target) (storage.Status, error) { return *status, nil }
	s.online.Store(true)
	must(t, s.saveTargets([]storage.Target{target}))
	j, e := s.q.add(s.Owner, target.Name, Source{Peer: "example"}, false)
	must(t, e)
	_, e = s.q.Exec(`UPDATE jobs SET state='DOWNLOADING' WHERE id=?`, j.ID)
	must(t, e)
	must(t, s.q.stage(j, []file{{Name: "a", SHA: strings.Repeat("a", 64), Size: 10}}))
	b, e := s.pending(target.Name)
	must(t, e)
	return target, status, b
}

func archiveCallback(b *bot.Bot, request, op string, msg int, user int64) *models.Update {
	m := &models.Message{ID: msg, Date: 1, From: &models.User{ID: b.ID()},
		Chat: models.Chat{ID: user, Type: models.ChatTypePrivate},
		ReplyMarkup: &models.InlineKeyboardMarkup{InlineKeyboard: [][]models.InlineKeyboardButton{{
			{Text: "Write", CallbackData: "storage_confirm " + request},
			{Text: "Later", CallbackData: "storage_decline " + request},
		}}},
	}
	return &models.Update{CallbackQuery: &models.CallbackQuery{ID: "cb", From: models.User{ID: user, LanguageCode: "zh-hans"},
		Data: op + " " + request, Message: models.MaybeInaccessibleMessage{Type: models.MaybeInaccessibleMessageTypeMessage, Message: m}}}
}

func TestArchivePromptDecisionDeletesMessage(t *testing.T) {
	for _, op := range []string{"storage_confirm", "storage_decline"} {
		t.Run(op, func(t *testing.T) {
			s, client, q, rec := newBotService(t)
			target, status, pending := archivePromptFixture(t, s)
			if !errors.Is(s.authorize(t.Context(), target, *status, pending), errAwaitingConfirmation) {
				t.Fatal("unapproved archive")
			}
			c, e := s.request(target.Name)
			must(t, e)
			var msg int
			must(t, q.QueryRow(`SELECT msg FROM archive_prompt_messages WHERE request=?`, c.ID).Scan(&msg))
			if msg != 11 {
				t.Fatal(msg)
			}
			// A sweep must leave a live confirmation intact.
			s.cleanArchivePrompts(t.Context(), "")
			// A non-owner must not settle or delete the owner's prompt.
			s.Users = append(s.Users, 10)
			s.handle(t.Context(), client, archiveCallback(client, c.ID, op, msg, 10))
			still, e := s.request(target.Name)
			must(t, e)
			if still.State != "pending" {
				t.Fatal(still.State)
			}
			rec.mu.Lock()
			if len(rec.deleted) != 0 {
				t.Error("active prompt deleted")
			}
			rec.mu.Unlock()
			s.handle(t.Context(), client, archiveCallback(client, c.ID, op, msg, s.Owner))
			now, e := s.request(target.Name)
			must(t, e)
			want, notice := "approved", "已确认归档。"
			if op == "storage_decline" {
				want, notice = "declined", "已暂缓归档。"
			}
			if now.State != want {
				t.Fatal(now.State)
			}
			rec.mu.Lock()
			defer rec.mu.Unlock()
			if !reflect.DeepEqual(rec.deleted, []int{msg}) || !reflect.DeepEqual(rec.deleteChats, []int64{s.Owner}) {
				t.Fatalf("wrong message deleted: %v %v", rec.deleted, rec.deleteChats)
			}
			wantMethods := []string{"answerCallbackQuery", "deleteMessage"}
			if op == "storage_confirm" {
				wantMethods = []string{"answerCallbackQuery", "sendMessage", "deleteMessage"}
				if len(rec.sent) != 2 || !strings.Contains(rec.sent[1], "0%") || strings.Contains(rec.markup[1], "storage_confirm") {
					t.Fatal("missing aggregate progress", rec.sent, rec.markup)
				}
			}
			if got := rec.methods[len(rec.methods)-len(wantMethods):]; !reflect.DeepEqual(got, wantMethods) {
				t.Fatalf("callback not answered before cleanup: %v", got)
			}
			if rec.answered[len(rec.answered)-1] != notice {
				t.Fatalf("notice %v", rec.answered)
			}
			if err := q.QueryRow(`SELECT msg FROM archive_prompt_messages WHERE request=?`, c.ID).Scan(&msg); !errors.Is(err, sql.ErrNoRows) {
				t.Fatal("deleted prompt still tracked", err)
			}
		})
	}
}

func TestArchivePromptSupersededAndDetached(t *testing.T) {
	s, client, q, rec := newBotService(t)
	target, status, pending := archivePromptFixture(t, s)
	_ = s.authorize(t.Context(), target, *status, pending)
	first, e := s.request(target.Name)
	must(t, e)
	// A changed manifest creates a new request but edits the same card.
	_, e = q.Exec(`UPDATE files SET sha=? WHERE name='a'`, strings.Repeat("b", 64))
	must(t, e)
	pending, e = s.pending(target.Name)
	must(t, e)
	_ = s.authorize(t.Context(), target, *status, pending)
	second, e := s.request(target.Name)
	must(t, e)
	if first.ID == second.ID {
		t.Fatal("manifest change kept old request")
	}
	// The old callback cannot approve the new manifest or delete the reused message.
	s.handle(t.Context(), client, archiveCallback(client, first.ID, "storage_confirm", 11, s.Owner))
	current, e := s.request(target.Name)
	must(t, e)
	if current.ID != second.ID || current.State != "pending" {
		t.Fatal(current)
	}
	s.cleanArchivePrompts(t.Context(), "")
	rec.mu.Lock()
	if len(rec.deleted) != 0 || len(rec.sent) != 1 || !reflect.DeepEqual(rec.editedIDs, []int{11}) || !strings.Contains(rec.editedMarkup[0], second.ID) || strings.Contains(rec.editedMarkup[0], first.ID) {
		t.Errorf("prompt not safely reused: sent=%v edits=%v deleted=%v", rec.sent, rec.editedIDs, rec.deleted)
	}
	rec.mu.Unlock()
	status.Ready, status.Identity = false, "detached"
	if !errors.Is(s.commitFile(t.Context(), pending[0]), errStorage) {
		t.Fatal("detached mount not blocked")
	}
	s.cleanArchivePrompts(t.Context(), "")
	rec.mu.Lock()
	if !reflect.DeepEqual(rec.deleted, []int{11}) {
		t.Errorf("detach prompt not retired: %v", rec.deleted)
	}
	rec.mu.Unlock()
	status.Ready, status.Identity = true, "remounted"
	_ = s.authorize(t.Context(), target, *status, pending)
	target.MinFree++
	must(t, s.saveTargets([]storage.Target{target}))
	s.cleanArchivePrompts(t.Context(), "")
	rec.mu.Lock()
	defer rec.mu.Unlock()
	if !reflect.DeepEqual(rec.deleted, []int{11, 12}) {
		t.Fatalf("configuration change left stale prompt: %v", rec.deleted)
	}
}

func TestArchivePromptWebDecisionSurvivesRestart(t *testing.T) {
	s, client, _, rec := newBotService(t)
	target, status, pending := archivePromptFixture(t, s)
	_ = s.authorize(t.Context(), target, *status, pending)
	c, e := s.request(target.Name)
	must(t, e)
	// A WebUI decision (including when bot is stopped) commits without
	// contacting Telegram. The persisted handle is retired after restart.
	path := filepath.Join(t.TempDir(), "migration.db")
	q, e := openDB(path)
	must(t, e)
	// Construct a DB from the previous release, without message tracking.
	_, e = q.Exec(`DROP TABLE archive_prompt_messages`)
	must(t, e)
	must(t, q.Close())
	q, e = openDB(path)
	must(t, e)
	defer q.Close()
	var n int
	must(t, q.QueryRow(`SELECT count(*) FROM archive_prompt_messages`).Scan(&n))
	if n != 0 {
		t.Fatal("migration created invented handles")
	}
	s.bot = nil
	s.online.Store(false)
	_, e = s.storageAction(t.Context(), "storage_confirm", input{ID: c.ID})
	must(t, e)
	rec.mu.Lock()
	if len(rec.deleted) != 0 {
		t.Error("WebUI request blocked on Telegram")
	}
	rec.mu.Unlock()
	// Open the same production-style database using a new service instance.
	var actualPath string
	must(t, s.q.QueryRow(`SELECT file FROM pragma_database_list WHERE name='main'`).Scan(&actualPath))
	must(t, s.q.Close())
	reopened, e := openDB(actualPath)
	must(t, e)
	defer reopened.Close()
	restarted := &service{q: reopened, Config: s.Config, bot: client}
	restarted.cleanArchivePrompts(t.Context(), "")
	rec.mu.Lock()
	defer rec.mu.Unlock()
	if !reflect.DeepEqual(rec.deleted, []int{11}) {
		t.Fatal(rec.deleted)
	}
}

func TestArchivePromptCleanupRetryAndFallback(t *testing.T) {
	s, _, q, rec := newBotService(t)
	s.recordArchivePrompt("obsolete", s.bot.ID(), s.Owner, 71)
	s.recordArchivePrompt("other-bot", s.bot.ID()+1, s.Owner, 72)
	must(t, q.setLang(t.Context(), s.Owner, LangHant))
	rec.mu.Lock()
	rec.deleteError = `{"ok":false,"error_code":500,"description":"temporary failure"}`
	rec.mu.Unlock()
	s.cleanArchivePrompts(t.Context(), "")
	var due int64
	must(t, q.QueryRow(`SELECT due FROM archive_prompt_messages WHERE msg=71`).Scan(&due))
	if due <= 0 {
		t.Fatal("failed deletion not scheduled for retry")
	}
	s.cleanArchivePrompts(t.Context(), "")
	rec.mu.Lock()
	if !reflect.DeepEqual(rec.deleted, []int{71}) || len(rec.edited) != 0 {
		t.Errorf("immediate duplicate or unintended edit: %v %v", rec.deleted, rec.edited)
	}
	rec.deleteError = `{"ok":false,"error_code":400,"description":"Bad Request: message can't be deleted for everyone"}`
	rec.mu.Unlock()
	_, e := q.Exec(`UPDATE archive_prompt_messages SET due=0 WHERE msg=71`)
	must(t, e)
	s.cleanArchivePrompts(t.Context(), "")
	rec.mu.Lock()
	if !reflect.DeepEqual(rec.deleted, []int{71, 71}) || !reflect.DeepEqual(rec.editedIDs, []int{71}) ||
		!reflect.DeepEqual(rec.editedMarkup, []string{`{"inline_keyboard":[]}`}) ||
		!reflect.DeepEqual(rec.edited, []string{"此歸檔請求已結束。"}) {
		t.Errorf("fallback failed: %v %v %v %v", rec.deleted, rec.editedIDs, rec.editedMarkup, rec.edited)
	}
	rec.deleteError = `{"ok":false,"error_code":400,"description":"Bad Request: message to delete not found"}`
	rec.mu.Unlock()
	s.recordArchivePrompt("already-deleted", s.bot.ID(), s.Owner, 73)
	s.cleanArchivePrompts(t.Context(), "")
	var remaining int
	must(t, q.QueryRow(`SELECT count(*) FROM archive_prompt_messages`).Scan(&remaining))
	if remaining != 1 {
		t.Fatalf("expected only different bot's handle, got %d", remaining)
	}
}

func TestLegacyArchivePromptCanBeDismissed(t *testing.T) {
	s, client, q, rec := newBotService(t)
	_, e := q.Exec(`INSERT INTO archive_requests(target,id,identity,manifest,state,notified) VALUES('media','old','mount','digest','pending',1)`)
	must(t, e)
	s.handle(t.Context(), client, archiveCallback(client, "old", "storage_decline", 80, s.Owner))
	// Even a prompt whose request disappeared before this version can be
	// dismissed, but a callback fabricated from an unrelated card cannot.
	s.handle(t.Context(), client, archiveCallback(client, "expired", "storage_confirm", 81, s.Owner))
	bad := archiveCallback(client, "other", "storage_confirm", 82, s.Owner)
	bad.CallbackQuery.Message.Message.ReplyMarkup = nil
	s.handle(t.Context(), client, bad)
	rec.mu.Lock()
	defer rec.mu.Unlock()
	if !reflect.DeepEqual(rec.deleted, []int{80, 81}) {
		t.Fatal(rec.deleted)
	}
}
