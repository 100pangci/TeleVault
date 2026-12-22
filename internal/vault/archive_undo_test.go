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
	start := time.Now()
	report, err := admin.storageAction(ctx, "storage_confirm", input{ID: req.ID})
	must(t, err)
	if len(report.Requests) != 1 || report.Requests[0].UndoUntilMS <= report.ServerNowMS {
		t.Fatal("missing active undo window", report)
	}
	until := report.Requests[0].UndoUntilMS
	if until < start.Add(5*time.Second).UnixMilli() || until > time.Now().Add(5*time.Second).UnixMilli()+1 {
		t.Fatal("incorrect deadline", until)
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
	if after.UndoUntilMS != until {
		t.Fatal("restart changed grant deadline", after)
	}
	if _, err = reopened.claim(true); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("restart or bulk request bypassed undo", err)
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
