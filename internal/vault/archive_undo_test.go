package vault

import (
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestWebApprovalUndoPersistsAndProtectsPreclaimedJob(t *testing.T) {
	ctx := t.Context()
	s, _, q, _ := newBotService(t)
	target, st, b := archivePromptFixture(t, s)
	job, err := q.claim(true)
	must(t, err)
	_ = s.authorize(ctx, target, *st, b)
	req, err := s.request(target.Name)
	must(t, err)

	var path string
	must(t, q.QueryRow(`SELECT file FROM pragma_database_list WHERE name='main'`).Scan(&path))
	adminDB, err := openStoreDB(path)
	must(t, err)
	defer adminDB.Close()
	admin := &service{Config: s.Config, q: adminDB, probeTarget: s.probeTarget}
	report, err := admin.storageAction(ctx, "storage_confirm", input{ID: req.ID})
	must(t, err)
	if len(report.Requests) != 1 || report.Requests[0].UndoPending != "web" || report.Requests[0].UndoUntilMS != 0 {
		t.Fatal("started before the WebUI rendered", report)
	}
	waiting, err := s.request(target.Name)
	must(t, err)
	if waiting.State != awaitingWeb || waiting.UndoUntilMS != 0 {
		t.Fatal("approval armed without either button", waiting)
	}
	if !errors.Is(s.archive(ctx, job), errArchiveGrace) || s.progress.Load() != nil {
		t.Fatal("preclaimed job entered storage")
	}
	s.archiveJob(ctx, job)
	_, err = s.archiveAll(ctx, s.Owner)
	must(t, err)
	other := addArchiveFixtureJob(t, s, "unrelated", "other", "other.mp4")
	got, err := q.claim(true)
	must(t, err)
	if got.ID != other.ID {
		t.Fatal("another target was blocked", got)
	}
	_, err = q.Exec(`UPDATE files SET receipt='verified' WHERE job=?`, other.ID)
	must(t, err)
	must(t, s.archive(ctx, got))
	must(t, q.Close())
	reopened, err := openDB(path)
	must(t, err)
	defer reopened.Close()
	s.q = reopened
	after, err := s.request(target.Name)
	must(t, err)
	if after.State != awaitingWeb || after.UndoUntilMS != 0 {
		t.Fatal("restart started the window", after)
	}
	if _, err = reopened.claim(true); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("restart or bulk request bypassed delivery", err)
	}
	start := time.Now()
	until, err := admin.startArchiveUndo(ctx, req.ID)
	must(t, err)
	if until < start.Add(5*time.Second).UnixMilli() || until > time.Now().Add(5*time.Second).UnixMilli()+1 {
		t.Fatal("incorrect deadline", until)
	}
	if _, err = reopened.claim(true); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("claim bypassed the countdown", err)
	}
	again, err := s.startArchiveUndo(ctx, req.ID)
	must(t, err)
	if again != until {
		t.Fatal("duplicate acknowledgement moved the deadline", again, until)
	}
	later := addArchiveFixtureJob(t, s, "later", target.Name, "later.mp4")
	report, err = admin.storageAction(ctx, "storage_undo", input{ID: req.ID})
	must(t, err)
	if len(report.Requests) != 1 || report.Requests[0].State != "cancelled" || report.Requests[0].Count != 1 {
		t.Fatal("undo affected another download", report)
	}
	got, err = reopened.claim(true)
	must(t, err)
	if got.ID != later.ID {
		t.Fatal("new download blocked", got)
	}
	if !errors.Is(s.decide(ctx, "storage_undo", req.ID), errConflict) {
		t.Fatal("undo replay succeeded")
	}
}

func TestTelegramUndoOnlyCurrentGrantAndOwner(t *testing.T) {
	ctx := t.Context()
	s, client, q, rec := newBotService(t)
	target, st, b := archivePromptFixture(t, s)
	_ = s.authorize(ctx, target, *st, b)
	req, err := s.request(target.Name)
	must(t, err)
	s.handle(ctx, client, archiveCallback(client, req.ID, "storage_confirm", 11, s.Owner))
	p, err := s.archiveHandle(archiveRunPrefix + req.ID)
	must(t, err)
	s.Users = append(s.Users, 10)
	s.handle(ctx, client, archiveCallback(client, req.ID, "storage_undo", p.msg, 10))
	s.handle(ctx, client, archiveCallback(client, req.ID, "storage_undo", 11, s.Owner))
	current, err := s.request(target.Name)
	must(t, err)
	if current.State != "approved" {
		t.Fatal("invalid callback revoked approval")
	}
	s.handle(ctx, client, archiveCallback(client, req.ID, "storage_undo", p.msg, s.Owner))
	if !strings.Contains(rec.lastEdited(), "归档已取消") {
		t.Fatal("missing final card", rec.lastEdited())
	}
	if _, err = q.claim(true); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("undone job was scheduled", err)
	}
}

func TestArchiveUndoRejectsReplacedAndExpiredGrants(t *testing.T) {
	ctx := t.Context()
	s, _, q, _ := newBotService(t)
	target, st, b := archivePromptFixture(t, s)
	_ = s.authorize(ctx, target, *st, b)
	old, err := s.request(target.Name)
	must(t, err)
	must(t, s.decide(ctx, "storage_confirm", old.ID))
	addArchiveFixtureJob(t, s, "new", target.Name, "new.mp4")
	b, err = s.pending(target.Name)
	must(t, err)
	_ = s.authorize(ctx, target, *st, b)
	next, err := s.request(target.Name)
	must(t, err)
	if next.ID == old.ID || next.UndoUntilMS != 0 {
		t.Fatal("pending request inherited an approval", next)
	}
	must(t, s.decide(ctx, "storage_confirm", next.ID))
	if !errors.Is(s.holdArchiveRun(ctx, old.ID, old.ID, true), errConflict) {
		t.Fatal("old timeout revoked a replacement grant")
	}
	if _, err = s.startArchiveUndo(ctx, old.ID); !errors.Is(err, errConflict) {
		t.Fatal("stale acknowledgement started a replacement grant", err)
	}
	_, err = s.startArchiveUndo(ctx, next.ID)
	must(t, err)
	if !errors.Is(s.decide(ctx, "storage_undo", old.ID), errConflict) {
		t.Fatal("old approval revoked a newer grant on the same card")
	}
	_, err = q.Exec(`UPDATE archive_requests SET write_after_ms=1 WHERE id=?`, next.ID)
	must(t, err)
	if !errors.Is(s.decide(ctx, "storage_undo", next.ID), errConflict) {
		t.Fatal("expired undo accepted")
	}
	_, err = q.claim(true)
	must(t, err)
	must(t, s.decide(ctx, "storage_cancel", old.ID))
}

func TestUndoBeforeWebButtonAcknowledgement(t *testing.T) {
	ctx := t.Context()
	s, _, q, _ := newBotService(t)
	target, st, b := archivePromptFixture(t, s)
	_ = s.authorize(ctx, target, *st, b)
	c, err := s.request(target.Name)
	must(t, err)
	must(t, s.decide(ctx, "storage_confirm", c.ID))
	must(t, s.decide(ctx, "storage_undo", c.ID))
	if _, err = s.startArchiveUndo(ctx, c.ID); !errors.Is(err, errConflict) {
		t.Fatal("late render acknowledgement rearmed an undone grant", err)
	}
	if _, err = q.claim(true); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("undone job was scheduled", err)
	}
}

func TestClosedWebApprovalFallsBackToTelegram(t *testing.T) {
	ctx := t.Context()
	s, _, _, rec := newBotService(t)
	target, st, b := archivePromptFixture(t, s)
	_ = s.authorize(ctx, target, *st, b)
	c, err := s.request(target.Name)
	must(t, err)
	_, err = s.storageAction(ctx, "storage_confirm", input{ID: c.ID})
	must(t, err)
	// The browser disappears without sending storage_undo_ready.
	start := time.Now()
	s.refreshArchiveRuns(ctx)
	delivered, err := s.request(target.Name)
	must(t, err)
	if !strings.Contains(rec.lastMarkup(), "storage_undo "+c.ID) || delivered.UndoUntilMS < start.Add(5*time.Second).UnixMilli() {
		t.Fatal("Telegram did not deliver a full undo window", delivered, rec.lastMarkup())
	}
	if !errors.Is(s.holdArchiveRun(ctx, c.ID, c.ID, true), errConflict) {
		t.Fatal("timeout revoked a delivered grant")
	}
	until, err := s.startArchiveUndo(ctx, c.ID)
	must(t, err)
	if until != delivered.UndoUntilMS {
		t.Fatal("late WebUI render extended the window")
	}
}

func TestWebRenderCanRescueFailedTelegramDelivery(t *testing.T) {
	ctx := t.Context()
	s, client, _, rec := newBotService(t)
	target, st, b := archivePromptFixture(t, s)
	_ = s.authorize(ctx, target, *st, b)
	c, err := s.request(target.Name)
	must(t, err)
	rec.sendError = `{"ok":false,"error_code":500,"description":"temporary failure"}`
	s.handle(ctx, client, archiveCallback(client, c.ID, "storage_confirm", 11, s.Owner))
	view, err := s.storageView()
	must(t, err)
	if len(view.Requests) != 1 || view.Requests[0].UndoPending != "telegram" {
		t.Fatal("missing fallback button", view)
	}
	start := time.Now()
	until, err := s.startArchiveUndo(ctx, c.ID)
	must(t, err)
	if until < start.Add(5*time.Second).UnixMilli() {
		t.Fatal("WebUI did not start a full window")
	}
	// A Telegram retry may be holding the prompt lock throughout the window.
	s.promptMu.Lock()
	result := make(chan error, 1)
	go func() { result <- s.decide(ctx, "storage_undo", c.ID) }()
	select {
	case err = <-result:
		s.promptMu.Unlock()
		must(t, err)
	case <-time.After(2 * time.Second):
		s.promptMu.Unlock()
		t.Fatal("WebUI undo blocked behind Telegram")
	}
}

func TestArchiveDeliveryTimeoutSurvivesRestartAndReleasesTarget(t *testing.T) {
	ctx := t.Context()
	s, _, q, _ := newBotService(t)
	target, st, b := archivePromptFixture(t, s)
	_ = s.authorize(ctx, target, *st, b)
	c, err := s.request(target.Name)
	must(t, err)
	start := time.Now()
	must(t, s.decide(ctx, "storage_confirm", c.ID))
	var deadline int64
	must(t, q.QueryRow(`SELECT delivery_by_ms FROM archive_requests WHERE id=?`, c.ID).Scan(&deadline))
	if deadline < start.Add(30*time.Second).UnixMilli() || deadline > time.Now().Add(30*time.Second).UnixMilli() {
		t.Fatal("incorrect delivery deadline", deadline)
	}
	must(t, s.expireArchiveDeliveries(ctx))
	later := addArchiveFixtureJob(t, s, "later", target.Name, "later.mp4")
	_, err = q.Exec(`UPDATE archive_requests SET delivery_by_ms=1 WHERE id=?`, c.ID)
	must(t, err)
	var path string
	must(t, q.QueryRow(`SELECT file FROM pragma_database_list WHERE name='main'`).Scan(&path))
	must(t, q.Close())
	db, err := openDB(path)
	must(t, err)
	defer db.Close()
	changed := make(chan struct{}, 1)
	restarted := &service{q: db, storageChanged: changed}
	if _, err = restarted.startArchiveUndo(ctx, c.ID); !errors.Is(err, errConflict) {
		t.Fatal("late acknowledgement won before timeout sweep", err)
	}
	stop := restarted.watchArchiveDeliveries(ctx)
	defer stop()
	select {
	case <-changed:
	case <-time.After(3 * time.Second):
		t.Fatal("offline restart did not revoke approval")
	}
	if _, err = restarted.request(target.Name); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("expired grant survived", err)
	}
	var held string
	must(t, db.QueryRow(`SELECT job FROM archive_holds WHERE run=?`, c.ID).Scan(&held))
	if held != b[0].Task {
		t.Fatal("wrong job held", held)
	}
	got, err := db.claim(true)
	must(t, err)
	if got.ID != later.ID {
		t.Fatal("new download blocked by timeout", got)
	}
	must(t, restarted.retryArchiveHolds(ctx, c.ID, ""))
	got, err = db.claim(true)
	must(t, err)
	if got.ID != held {
		t.Fatal("staged job could not be retried", got)
	}
}
