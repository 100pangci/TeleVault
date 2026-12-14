package vault

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode/utf16"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
	"televault/internal/storage"
)

func addArchiveFixtureJob(t *testing.T, s *service, peer, target, name string) job {
	t.Helper()
	j, e := s.q.add(s.Owner, target, Source{Peer: peer}, false)
	must(t, e)
	_, e = s.q.Exec(`UPDATE jobs SET state='DOWNLOADING' WHERE id=?`, j.ID)
	must(t, e)
	must(t, s.q.stage(j, []file{{Name: name, SHA: strings.Repeat("b", 64), Size: 10}}))
	return j
}

func TestArchivePreviewAggregatesAndPromotes(t *testing.T) {
	s, client, q, rec := newBotService(t)
	target, st, _ := archivePromptFixture(t, s)
	st.Ready = false
	s.refreshArchivePreviews(t.Context())
	s.refreshArchivePreviews(t.Context())
	if len(rec.sent) != 1 || !strings.Contains(rec.sent[0], "1. a") || strings.Contains(rec.markup[0], "storage_confirm") {
		t.Fatal(rec.sent, rec.markup)
	}
	addArchiveFixtureJob(t, s, "second", target.Name, "second-video.mp4")
	s.refreshArchivePreviews(t.Context())
	if len(rec.sent) != 1 || len(rec.edited) != 1 || rec.editedIDs[0] != 11 || !strings.Contains(rec.edited[0], "second-video.mp4") || !strings.Contains(rec.edited[0], "2 files") {
		t.Fatal(rec.sent, rec.edited)
	}
	// Exercise the persistent handle after reopening the database, without any
	// cached message contents. It must not resend a second preview.
	var path string
	must(t, q.QueryRow(`SELECT file FROM pragma_database_list WHERE name='main'`).Scan(&path))
	must(t, q.Close())
	reopened, e := openDB(path)
	must(t, e)
	defer reopened.Close()
	restarted := &service{Config: s.Config, q: reopened, bot: client, probeTarget: s.probeTarget}
	restarted.online.Store(true)
	restarted.refreshArchivePreviews(t.Context())
	if len(rec.sent) != 1 {
		t.Fatal("preview was duplicated after restart")
	}
	st.Ready = true
	b, e := restarted.pending(target.Name)
	must(t, e)
	if e = restarted.authorize(t.Context(), target, *st, b); !errors.Is(e, errAwaitingConfirmation) {
		t.Fatal(e)
	}
	c, e := restarted.request(target.Name)
	must(t, e)
	var msg int
	must(t, reopened.QueryRow(`SELECT msg FROM archive_prompt_messages WHERE request=?`, c.ID).Scan(&msg))
	if msg != 11 || len(rec.sent) != 1 || !strings.Contains(rec.lastEdited(), "second-video.mp4") || !strings.Contains(rec.editedMarkup[len(rec.editedMarkup)-1], "storage_confirm "+c.ID) {
		t.Fatal(msg, rec.sent, rec.edited)
	}
	restarted.refreshArchivePreviews(t.Context())
	restarted.cleanArchivePrompts(t.Context(), "")
	if len(rec.deleted) != 0 {
		t.Fatal("promoted preview was retired")
	}
	restarted.handle(t.Context(), client, archiveCallback(client, c.ID, "storage_confirm", msg, s.Owner))
	c, e = restarted.request(target.Name)
	must(t, e)
	if c.State != "approved" || len(rec.deleted) != 1 || rec.deleted[0] != msg {
		t.Fatal(c, rec.deleted)
	}
}

func TestArchivePromptHandoffRecoversAfterRestart(t *testing.T) {
	s, client, q, rec := newBotService(t)
	target, st, b := archivePromptFixture(t, s)
	_ = s.authorize(t.Context(), target, *st, b)
	old, e := s.request(target.Name)
	must(t, e)
	addArchiveFixtureJob(t, s, "more", target.Name, "later.mp4")
	b, e = s.pending(target.Name)
	must(t, e)
	// Simulate shutdown immediately after the atomic handoff, before editing.
	next := confirmation{ID: "new-request", Target: target.Name, State: "pending", identity: st.Identity, manifest: b.hash()}
	must(t, s.replaceArchiveRequest(t.Context(), old, next))
	restarted := &service{Config: s.Config, q: q, bot: client, probeTarget: s.probeTarget}
	restarted.online.Store(true)
	restarted.cleanArchivePrompts(t.Context(), "")
	if len(rec.deleted) != 0 {
		t.Fatal("pending reused message deleted")
	}
	if e = restarted.authorize(t.Context(), target, *st, b); !errors.Is(e, errAwaitingConfirmation) {
		t.Fatal(e)
	}
	if len(rec.sent) != 1 || len(rec.edited) != 1 || rec.editedIDs[0] != 11 || !strings.Contains(rec.editedMarkup[0], next.ID) {
		t.Fatal(rec.sent, rec.edited)
	}
	restarted.handle(t.Context(), client, archiveCallback(client, old.ID, "storage_confirm", 11, s.Owner))
	c, e := restarted.request(target.Name)
	must(t, e)
	if c.ID != next.ID || c.State != "pending" || len(rec.deleted) != 0 {
		t.Fatal(c, rec.deleted)
	}
}

func TestArchiveAllWakesOnlyEligibleAndNeverApproves(t *testing.T) {
	s, client, q, rec := newBotService(t)
	target, st, b := archivePromptFixture(t, s)
	_ = s.authorize(t.Context(), target, *st, b)
	c, e := s.request(target.Name)
	must(t, e)
	must(t, s.decide(t.Context(), "storage_decline", c.ID))
	another := addArchiveFixtureJob(t, s, "another", "other", "second.mp4")
	queued, e := q.add(s.Owner, "other", Source{Peer: "queued"}, false)
	must(t, e)
	_, e = q.Exec(`UPDATE jobs SET due=unixepoch()+500 WHERE id IN (?,?,?)`, b[0].Task, another.ID, queued.ID)
	must(t, e)
	if _, e = s.archiveAll(t.Context(), s.Owner+1); !errors.Is(e, errUnauthorized) {
		t.Fatal(e)
	}
	still, e := s.request(target.Name)
	must(t, e)
	if still.State != "declined" {
		t.Fatal(still)
	}
	out, e := s.archiveAll(t.Context(), s.Owner)
	must(t, e)
	if out.Tasks != 2 || out.Files != 2 || out.Targets != 2 {
		t.Fatal(out)
	}
	for _, id := range []string{b[0].Task, another.ID} {
		var due int64
		var state State
		must(t, q.QueryRow(`SELECT due,state FROM jobs WHERE id=?`, id).Scan(&due, &state))
		if due != 0 || state != StateStaged {
			t.Fatal(id, due, state)
		}
	}
	var due int64
	must(t, q.QueryRow(`SELECT due FROM jobs WHERE id=?`, queued.ID).Scan(&due))
	if due == 0 {
		t.Fatal("active download altered")
	}
	if _, e = s.request(target.Name); !errors.Is(e, sql.ErrNoRows) {
		t.Fatal("decline not reopened")
	}
	_ = s.authorize(t.Context(), target, *st, b)
	fresh, e := s.request(target.Name)
	must(t, e)
	if fresh.State != "pending" || fresh.ID == c.ID {
		t.Fatal(fresh)
	}
	// /start describes the feature in all languages and the actual command
	// reports counts rather than falsely reporting a completed archive.
	for _, lang := range []Lang{LangHans, LangHant, LangEN} {
		must(t, q.setLang(t.Context(), s.Owner, lang))
		update := func(cmd string) {
			s.handle(t.Context(), client, &models.Update{Message: &models.Message{ID: 99, Text: cmd, From: &models.User{ID: s.Owner}, Chat: models.Chat{ID: s.Owner, Type: models.ChatTypePrivate}}})
		}
		update("/start")
		if !strings.Contains(rec.lastSent(), "/archive_all") {
			t.Fatal(rec.lastSent())
		}
		update("/archive_all")
		if rec.lastSent() != text(lang, "archive_all_done", 2, 2, 2) {
			t.Fatal(rec.lastSent())
		}
		fresh, e = s.request(target.Name)
		must(t, e)
		if fresh.State != "pending" {
			t.Fatal(fresh)
		}
	}
}

func TestArchivePromptPagesAreBoundedAndExact(t *testing.T) {
	s, client, _, rec := newBotService(t)
	target, st, _ := archivePromptFixture(t, s)
	for i := range 34 {
		addArchiveFixtureJob(t, s, fmt.Sprintf("peer%d", i), target.Name, fmt.Sprintf("%02d-%s.mp4", i, strings.Repeat("🎬", 100)))
	}
	st.Free = 10000
	b, e := s.pending(target.Name)
	must(t, e)
	_ = s.authorize(t.Context(), target, *st, b)
	c, e := s.request(target.Name)
	must(t, e)
	c.Path, c.Free = target.Path, st.Free
	parts := archivePages(b)
	if len(parts) < 2 {
		t.Fatal("expected long manifest to paginate")
	}
	for _, lang := range []Lang{LangEN, LangHans, LangHant} {
		for i := range parts {
			msg, markup, e := archivePromptView(lang, c, b, i, false)
			must(t, e)
			if len(utf16.Encode([]rune(msg))) > 4096 {
				t.Fatal("Telegram message overflow")
			}
			for _, row := range markup.InlineKeyboard {
				for _, button := range row {
					if len(button.CallbackData) > 64 {
						t.Fatal(button.CallbackData)
					}
				}
			}
			if !strings.Contains(msg, text(lang, "archive_batch_size", len(b), formatBytes(b.size()), formatBytes(c.Free))) {
				t.Fatal(msg)
			}
		}
	}
	m := archiveCallback(client, c.ID, "storage_confirm", 11, s.Owner).CallbackQuery.Message.Message
	must(t, s.archivePage(t.Context(), m, c.ID, 1, false))
	if len(rec.sent) != 1 || rec.editedIDs[len(rec.editedIDs)-1] != 11 {
		t.Fatal("pagination sent another message")
	}
	addArchiveFixtureJob(t, s, "changed", target.Name, "new.mp4")
	if e = s.archivePage(t.Context(), m, c.ID, 0, false); !errors.Is(e, errConflict) {
		t.Fatal(e)
	}
	if e = s.decide(t.Context(), "storage_confirm", c.ID); !errors.Is(e, errStorage) {
		t.Fatal("old page authorized a new file", e)
	}
}

// A preview is non-interactive for approval and is retired when its target
// disappears; it cannot leave a permanent stale card.
func TestArchivePreviewRemovedTarget(t *testing.T) {
	s, _, _, rec := newBotService(t)
	_, st, _ := archivePromptFixture(t, s)
	st.Ready = false
	s.refreshArchivePreviews(t.Context())
	must(t, s.saveTargets([]storage.Target{{Name: "different", Path: "/archive/other", Strategy: storage.StrategyDirect}}))
	s.refreshArchivePreviews(t.Context())
	s.cleanArchivePrompts(t.Context(), "")
	if len(rec.deleted) != 1 || rec.deleted[0] != 11 {
		t.Fatal(rec.deleted)
	}
}

func TestArchivePromptBurstCoalescesNewestRevision(t *testing.T) {
	s, client, _, rec := newBotService(t)
	target, st, b := archivePromptFixture(t, s)
	st.Free = 1000
	_ = s.authorize(t.Context(), target, *st, b)
	addArchiveFixtureJob(t, s, "x2", target.Name, "second.mp4")
	b, e := s.pending(target.Name)
	must(t, e)
	_ = s.authorize(t.Context(), target, *st, b)
	if len(rec.edited) != 1 {
		t.Fatal(rec.edited)
	}
	old, e := s.request(target.Name)
	must(t, e)
	addArchiveFixtureJob(t, s, "x3", target.Name, "third.mp4")
	b, e = s.pending(target.Name)
	must(t, e)
	_ = s.authorize(t.Context(), target, *st, b)
	latest, e := s.request(target.Name)
	must(t, e)
	if latest.ID == old.ID || latest.notified || len(rec.edited) != 1 {
		t.Fatal(latest, rec.edited)
	}
	s.handle(t.Context(), client, archiveCallback(client, old.ID, "storage_confirm", 11, s.Owner))
	s.archiveEditNotBefore[11] = time.Now().Add(-time.Second)
	s.refreshArchivePreviews(t.Context())
	latest, e = s.request(target.Name)
	must(t, e)
	if latest.State != "pending" || !latest.notified || len(rec.sent) != 1 || len(rec.edited) != 2 || !strings.Contains(rec.lastEdited(), "third.mp4") || !strings.Contains(rec.editedMarkup[1], latest.ID) || len(rec.deleted) != 0 {
		t.Fatal(latest, rec.sent, rec.edited, rec.deleted)
	}
}

func TestArchivePromptEditFailureRetriesWithoutDuplicate(t *testing.T) {
	s, _, q, rec := newBotService(t)
	target, st, b := archivePromptFixture(t, s)
	st.Free = 1000
	_ = s.authorize(t.Context(), target, *st, b)
	rec.editError = `{"ok":false,"error_code":500,"description":"temporary failure"}`
	addArchiveFixtureJob(t, s, "next", target.Name, "next.mp4")
	b, e := s.pending(target.Name)
	must(t, e)
	_ = s.authorize(t.Context(), target, *st, b)
	c, e := s.request(target.Name)
	must(t, e)
	if c.notified || len(rec.sent) != 1 {
		t.Fatal("failed edit marked as delivered or duplicated")
	}
	var msg int
	must(t, q.QueryRow(`SELECT msg FROM archive_prompt_messages WHERE request=?`, c.ID).Scan(&msg))
	if msg != 11 {
		t.Fatal(msg)
	}
	rec.editError = ""
	s.refreshArchivePreviews(t.Context())
	c, e = s.request(target.Name)
	must(t, e)
	if !c.notified || len(rec.sent) != 1 || len(rec.edited) != 2 {
		t.Fatal(c, rec.sent, rec.edited)
	}
	// A user-deleted card may be recreated, but only after Telegram confirms
	// it no longer exists. The new revision must bind to the replacement.
	rec.editError = `{"ok":false,"error_code":400,"description":"Bad Request: message to edit not found"}`
	s.archiveEditNotBefore[11] = time.Now().Add(-time.Second)
	addArchiveFixtureJob(t, s, "last", target.Name, "last.mp4")
	b, e = s.pending(target.Name)
	must(t, e)
	_ = s.authorize(t.Context(), target, *st, b)
	c, e = s.request(target.Name)
	must(t, e)
	must(t, q.QueryRow(`SELECT msg FROM archive_prompt_messages WHERE request=?`, c.ID).Scan(&msg))
	if !c.notified || len(rec.sent) != 2 || msg != 12 || !strings.Contains(rec.sent[1], "last.mp4") {
		t.Fatal(c, msg, rec.sent)
	}
	var count int
	must(t, q.QueryRow(`SELECT count(*) FROM archive_prompt_messages`).Scan(&count))
	if count != 1 {
		t.Fatal("stale handle retained", count)
	}
}

// A real task notification or command reply can bury a card even while the
// manifest is unchanged. The next sweep moves it; stale callbacks cannot
// authorize the batch and periodic polling does not resend it again.
func TestArchivePromptMovesBelowNewOwnerMessage(t *testing.T) {
	s, client, q, rec := newBotService(t)
	target, st, batch := archivePromptFixture(t, s)
	_ = s.authorize(t.Context(), target, *st, batch)
	c, e := s.request(target.Name)
	must(t, e)
	s.handle(t.Context(), client, &models.Update{Message: &models.Message{
		ID: 12, Text: "/status", From: &models.User{ID: s.Owner}, Chat: models.Chat{ID: s.Owner, Type: models.ChatTypePrivate},
	}})
	// The durable watermark must also be honored immediately after restart.
	restarted := &service{Config: s.Config, q: q, bot: client, probeTarget: s.probeTarget}
	restarted.online.Store(true)
	restarted.refreshArchivePreviews(t.Context())
	h, e := restarted.archiveHandle(c.ID)
	must(t, e)
	if h.msg != 13 || len(rec.sent) != 3 || !strings.Contains(rec.lastMarkup(), "storage_confirm "+c.ID) {
		t.Fatal(h, rec.sent, rec.markup)
	}
	var retired string
	must(t, q.QueryRow(`SELECT request FROM archive_prompt_messages WHERE msg=11`).Scan(&retired))
	if retired != "closed:"+c.ID {
		t.Fatal(retired)
	}
	// Reject the same request ID on a superseded Telegram message, including
	// after the old handle has been successfully deleted from the database.
	restarted.handle(t.Context(), client, archiveCallback(client, c.ID, "storage_confirm", 11, s.Owner))
	restarted.cleanArchivePrompts(t.Context(), "")
	restarted.handle(t.Context(), client, archiveCallback(client, c.ID, "storage_decline", 11, s.Owner))
	fresh, e := restarted.request(target.Name)
	must(t, e)
	if fresh.State != "pending" || !fresh.notified || fresh.ID != c.ID || len(rec.deleted) != 1 || rec.deleted[0] != 11 {
		t.Fatal(fresh, rec.deleted)
	}
	restarted.refreshArchivePreviews(t.Context())
	restarted.refreshArchivePreviews(t.Context())
	if len(rec.sent) != 3 {
		t.Fatal("idle polling resent archive card", rec.sent)
	}
	restarted.handle(t.Context(), client, archiveCallback(client, c.ID, "storage_confirm", h.msg, s.Owner))
	fresh, e = restarted.request(target.Name)
	must(t, e)
	if fresh.State != "approved" || len(rec.deleted) != 2 || rec.deleted[1] != h.msg {
		t.Fatal(fresh, rec.deleted)
	}
}

func TestArchivePreviewMovesOnceAndPromotes(t *testing.T) {
	s, client, _, rec := newBotService(t)
	target, st, _ := archivePromptFixture(t, s)
	st.Ready = false
	s.refreshArchivePreviews(t.Context())
	// Other users' chat activity must not relocate the owner's card.
	_, e := s.sendChatMessage(t.Context(), client, s.Owner+1, &bot.SendMessageParams{ChatID: s.Owner + 1, Text: "other"})
	must(t, e)
	s.refreshArchivePreviews(t.Context())
	if len(rec.sent) != 2 {
		t.Fatal(rec.sent)
	}
	_, e = s.sendChatMessage(t.Context(), client, s.Owner, &bot.SendMessageParams{ChatID: s.Owner, Text: "new job"})
	must(t, e)
	addArchiveFixtureJob(t, s, "second", target.Name, "new.mp4")
	s.refreshArchivePreviews(t.Context())
	s.cleanArchivePrompts(t.Context(), "")
	s.refreshArchivePreviews(t.Context())
	p, e := s.archiveHandle(archivePreviewPrefix + target.Name)
	must(t, e)
	if p.msg != 14 || len(rec.sent) != 4 || !strings.Contains(rec.lastSent(), "new.mp4") || len(rec.deleted) != 1 || rec.deleted[0] != 11 {
		t.Fatal(p, rec.sent, rec.deleted)
	}
	// A subsequent promotion at the bottom still edits the same card.
	s.archiveEditNotBefore[p.msg] = time.Now().Add(-time.Second)
	st.Ready = true
	batch, e := s.pending(target.Name)
	must(t, e)
	_ = s.authorize(t.Context(), target, *st, batch)
	c, e := s.request(target.Name)
	must(t, e)
	active, e := s.archiveHandle(c.ID)
	must(t, e)
	if active.msg != p.msg || len(rec.sent) != 4 || !strings.Contains(rec.editedMarkup[len(rec.editedMarkup)-1], "storage_confirm "+c.ID) {
		t.Fatal(active, rec.sent, rec.edited)
	}
}

func TestArchivePromptMoveFailureKeepsOldCard(t *testing.T) {
	s, client, q, rec := newBotService(t)
	target, st, batch := archivePromptFixture(t, s)
	_ = s.authorize(t.Context(), target, *st, batch)
	c, e := s.request(target.Name)
	must(t, e)
	_, e = s.sendChatMessage(t.Context(), client, s.Owner, &bot.SendMessageParams{ChatID: s.Owner, Text: "new message"})
	must(t, e)
	rec.sendError = `{"ok":false,"error_code":500,"description":"temporary failure"}`
	s.refreshArchivePreviews(t.Context())
	s.cleanArchivePrompts(t.Context(), "")
	p, e := s.archiveHandle(c.ID)
	must(t, e)
	if p.msg != 11 || len(rec.deleted) != 0 {
		t.Fatal("failed send retired live prompt", p, rec.deleted)
	}
	rec.sendError = ""
	s.archiveEditNotBefore[11] = time.Now().Add(-time.Second)
	s.refreshArchivePreviews(t.Context())
	s.cleanArchivePrompts(t.Context(), "")
	p, e = s.archiveHandle(c.ID)
	must(t, e)
	var count int
	must(t, q.QueryRow(`SELECT count(*) FROM archive_prompt_messages`).Scan(&count))
	if p.msg <= 12 || len(rec.deleted) != 1 || rec.deleted[0] != 11 || count != 1 {
		t.Fatal(p, rec.deleted, count)
	}
}

func TestArchiveCardsDoNotLeapfrogEachOther(t *testing.T) {
	s, client, _, rec := newBotService(t)
	target, st, _ := archivePromptFixture(t, s)
	second := target
	second.Name, second.Path = "other", "/archive/other"
	must(t, s.saveTargets([]storage.Target{target, second}))
	addArchiveFixtureJob(t, s, "second", second.Name, "other.mp4")
	st.Ready = false
	s.refreshArchivePreviews(t.Context())
	s.refreshArchivePreviews(t.Context())
	if len(rec.sent) != 2 {
		t.Fatal("target cards moved without ordinary messages", rec.sent)
	}
	_, e := s.sendChatMessage(t.Context(), client, s.Owner, &bot.SendMessageParams{ChatID: s.Owner, Text: "new message"})
	must(t, e)
	s.refreshArchivePreviews(t.Context())
	s.cleanArchivePrompts(t.Context(), "")
	s.refreshArchivePreviews(t.Context())
	if len(rec.sent) != 5 || len(rec.deleted) != 2 {
		t.Fatal("target cards leapfrogged or did not move", rec.sent, rec.deleted)
	}
	for _, name := range []string{target.Name, second.Name} {
		p, e := s.archiveHandle(archivePreviewPrefix + name)
		must(t, e)
		if p.msg <= 13 {
			t.Fatal("buried target card", p)
		}
	}
}
