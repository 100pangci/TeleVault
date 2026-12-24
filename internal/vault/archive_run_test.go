package vault

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
)

func TestArchiveRunConsolidatesApprovedCardsAndCompletesOnce(t *testing.T) {
	s, client, q, rec := newBotService(t)
	target, st, first := archivePromptFixture(t, s)
	other := addArchiveFixtureJob(t, s, "second", target.Name, "second.mp4")
	outside := addArchiveFixtureJob(t, s, "outside", "elsewhere", "unrelated.mp4")
	otherUser := addArchiveFixtureJob(t, s, "other-user", target.Name, "other.mp4")
	for i, id := range []string{first[0].Task, other.ID, outside.ID, otherUser.ID} {
		_, e := q.Exec(`UPDATE jobs SET msg=? WHERE id=?`, 1+i, id)
		must(t, e)
	}
	_, e := q.Exec(`UPDATE jobs SET user=? WHERE id=?`, s.Owner+1, otherUser.ID)
	must(t, e)
	st.Free = 1000
	b, e := s.pending(target.Name)
	must(t, e)
	_ = s.authorize(t.Context(), target, *st, b)
	c, e := s.request(target.Name)
	must(t, e)
	// Never remove individual cards while confirmation is merely pending.
	s.cleanGroupedArchiveCards(t.Context())
	if len(rec.deleted) != 0 {
		t.Fatal(rec.deleted)
	}
	s.handle(t.Context(), client, archiveCallback(client, c.ID, "storage_confirm", 11, s.Owner))
	if len(rec.sent) != 2 || !strings.Contains(rec.sent[1], "0%") || !strings.Contains(rec.sent[1], "0 / 3") || strings.Contains(rec.markup[1], "storage_confirm") {
		t.Fatal(rec.sent, rec.markup)
	}
	if !reflect.DeepEqual(rec.deleted, []int{11, 1, 2}) {
		t.Fatal("incorrect consolidated scope", rec.deleted)
	}
	for _, id := range []string{first[0].Task, other.ID} {
		j, e := q.get(id)
		must(t, e)
		if j.Msg != 0 || !s.groupedArchiveTask(j) {
			t.Fatal(j)
		}
		s.notify(t.Context(), j)
	}
	for _, id := range []string{outside.ID, otherUser.ID} {
		j, e := q.get(id)
		must(t, e)
		if j.Msg == 0 || s.groupedArchiveTask(j) {
			t.Fatal("unrelated card removed", j)
		}
	}
	// Real copy progress is credited only to the matching pending file.
	p := &archiveProgress{Target: target.Name, Task: first[0].Task, Name: first[0].Name, SHA: first[0].SHA256, Size: 10}
	p.copied.Store(5)
	s.progress.Store(p)
	s.refreshArchiveRuns(t.Context())
	if !strings.Contains(rec.lastEdited(), "16%") || !strings.Contains(rec.lastEdited(), first[0].Name) {
		t.Fatal(rec.edited)
	}
	// Another ordinary chat message pushes the progress to a new bottom card.
	_, e = s.sendChatMessage(t.Context(), client, s.Owner, &bot.SendMessageParams{ChatID: s.Owner, Text: "new job"})
	must(t, e)
	s.refreshArchiveRuns(t.Context())
	s.cleanArchivePrompts(t.Context(), "")
	active, e := s.archiveHandle(archiveRunPrefix + c.ID)
	must(t, e)
	if active.msg != 14 || !reflect.DeepEqual(rec.deleted, []int{11, 1, 2, 12}) {
		t.Fatal(active, rec.deleted)
	}
	// A receipt is committed before the task transition. Even with every file
	// verified, do not report completion while one task is still archiving.
	s.progress.Store(nil)
	_, e = q.Exec(`UPDATE files SET receipt='verified' WHERE job IN (SELECT job FROM archive_run_files WHERE run=?)`, c.ID)
	must(t, e)
	_, e = q.Exec(`UPDATE jobs SET state='COMPLETED' WHERE id IN (SELECT job FROM archive_run_files WHERE run=?) AND id<>?`, c.ID, other.ID)
	must(t, e)
	_, e = q.Exec(`UPDATE jobs SET state='ARCHIVING' WHERE id=?`, other.ID)
	must(t, e)
	s.archiveEditNotBefore[active.msg] = time.Now().Add(-time.Second)
	s.refreshArchiveRuns(t.Context())
	if strings.Contains(rec.lastEdited(), "100%") || strings.Contains(rec.lastEdited(), "全部归档任务已完成") {
		t.Fatal(rec.lastEdited())
	}
	_, e = q.Exec(`UPDATE jobs SET state='COMPLETED' WHERE id=?`, other.ID)
	must(t, e)
	_, e = q.Exec(`DELETE FROM archive_requests WHERE target=?`, target.Name)
	must(t, e)
	s.refreshArchiveRuns(t.Context())
	if !strings.Contains(rec.lastEdited(), "全部归档任务已完成") || !strings.Contains(rec.lastEdited(), "100%") {
		t.Fatal(rec.edited)
	}
	if _, e = s.archiveHandle(archiveRunPrefix + c.ID); !errors.Is(e, sql.ErrNoRows) {
		t.Fatal(e)
	}
	// Completed progress is retained as a message, never resent or deleted.
	nSent, nEdited := len(rec.sent), len(rec.edited)
	restarted := &service{Config: s.Config, q: q, bot: client, probeTarget: s.probeTarget}
	restarted.refreshArchiveRuns(t.Context())
	restarted.cleanArchivePrompts(t.Context(), "")
	restarted.cleanGroupedArchiveCards(t.Context())
	if len(rec.sent) != nSent || len(rec.edited) != nEdited || len(rec.deleted) != 4 {
		t.Fatal(rec.sent, rec.edited, rec.deleted)
	}
}

func TestArchiveRunDeliveryFailureAndOldTaskCardFallback(t *testing.T) {
	s, client, q, rec := newBotService(t)
	target, st, b := archivePromptFixture(t, s)
	_, e := q.Exec(`UPDATE jobs SET msg=3 WHERE id=?`, b[0].Task)
	must(t, e)
	_ = s.authorize(t.Context(), target, *st, b)
	c, e := s.request(target.Name)
	must(t, e)
	rec.sendError = `{"ok":false,"error_code":500,"description":"temporary failure"}`
	s.handle(t.Context(), client, archiveCallback(client, c.ID, "storage_confirm", 11, s.Owner))
	j, e := q.get(b[0].Task)
	must(t, e)
	if j.Msg != 3 || !reflect.DeepEqual(rec.deleted, []int{11}) {
		t.Fatal("task card removed without progress", j, rec.deleted)
	}
	// Retry through a new service (persisted approved scope); deleting old
	// cards may fail at Telegram's age limit but their buttons must disappear.
	waiting, err := s.request(target.Name)
	must(t, err)
	if waiting.State != awaitingTelegram || waiting.UndoUntilMS != 0 {
		t.Fatal("failed send started undo", waiting)
	}
	if _, err = q.claim(true); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("undelivered approval was scheduled", err)
	}
	rec.sendError = ""
	rec.deleteError = `{"ok":false,"error_code":400,"description":"Bad Request: message can't be deleted for everyone"}`
	restarted := &service{Config: s.Config, q: q, bot: client, probeTarget: s.probeTarget}
	retryAt := time.Now()
	restarted.refreshArchiveRuns(t.Context())
	delivered, err := restarted.request(target.Name)
	must(t, err)
	if delivered.State != "approved" || delivered.UndoUntilMS < retryAt.Add(5*time.Second).UnixMilli() {
		t.Fatal("successful retry did not start a full window", delivered)
	}
	restarted.cleanGroupedArchiveCards(t.Context())
	j, e = q.get(j.ID)
	must(t, e)
	if j.Msg != 0 || !strings.Contains(rec.lastEdited(), "此任务已合并") || rec.editedMarkup[len(rec.editedMarkup)-1] != `{"inline_keyboard":[]}` {
		t.Fatal(j, rec.edited, rec.editedMarkup)
	}
	// A stale individual card cannot trigger a new archive action.
	m := &models.Message{ID: 3, From: &models.User{ID: client.ID()}, Chat: models.Chat{ID: s.Owner, Type: models.ChatTypePrivate}, ReplyMarkup: buttons(job{ID: j.ID, State: StateStaged}, LangHans, s.Owner)}
	restarted.handle(t.Context(), client, &models.Update{CallbackQuery: &models.CallbackQuery{ID: "old", From: models.User{ID: s.Owner}, Data: "archive " + j.ID, Message: models.MaybeInaccessibleMessage{Type: models.MaybeInaccessibleMessageTypeMessage, Message: m}}})
	if strings.Contains(rec.answered[len(rec.answered)-1], "已触发归档") {
		t.Fatal(rec.answered)
	}
}

func TestArchiveRunRequiresExplicitApprovalForNewFiles(t *testing.T) {
	s, client, q, rec := newBotService(t)
	target, st, b := archivePromptFixture(t, s)
	_ = s.authorize(t.Context(), target, *st, b)
	c, e := s.request(target.Name)
	must(t, e)
	s.handle(t.Context(), client, archiveCallback(client, c.ID, "storage_confirm", 11, s.Owner))
	later := addArchiveFixtureJob(t, s, "later", target.Name, "later.mp4")
	_, e = q.Exec(`UPDATE jobs SET msg=3 WHERE id=?`, later.ID)
	must(t, e)
	st.Free = 1000
	b, e = s.pending(target.Name)
	must(t, e)
	_ = s.authorize(t.Context(), target, *st, b)
	newReq, e := s.request(target.Name)
	must(t, e)
	if newReq.State != "pending" || newReq.ID == c.ID {
		t.Fatal(newReq)
	}
	v, e := s.archiveRunStats(t.Context(), archiveRun{id: c.ID, target: target.Name})
	must(t, e)
	if v.files != 1 || s.groupedArchiveTask(later) {
		t.Fatal(v, later)
	}
	s.cleanGroupedArchiveCards(t.Context())
	j, e := q.get(later.ID)
	must(t, e)
	if j.Msg != 3 {
		t.Fatal("unapproved card removed", j)
	}
	p, e := s.archiveHandle(newReq.ID)
	must(t, e)
	rec.editError = `{"ok":false,"error_code":500,"description":"temporary failure"}`
	s.handle(t.Context(), client, archiveCallback(client, newReq.ID, "storage_confirm", p.msg, s.Owner))
	j, e = q.get(later.ID)
	must(t, e)
	if j.Msg != 3 {
		t.Fatal("newly approved task removed before updated summary", j)
	}
	waiting, e := s.request(target.Name)
	must(t, e)
	if waiting.State != awaitingTelegram || waiting.UndoUntilMS != 0 {
		t.Fatal("failed card edit started undo", waiting)
	}
	rec.editError = ""
	active, e := s.archiveHandle(archiveRunPrefix + c.ID)
	must(t, e)
	s.archiveEditNotBefore[active.msg] = time.Now().Add(-time.Second)
	retryAt := time.Now()
	s.refreshArchiveRuns(t.Context())
	updated, e := s.request(target.Name)
	must(t, e)
	if updated.ID != newReq.ID || updated.UndoUntilMS < retryAt.Add(5*time.Second).UnixMilli() {
		t.Fatal("successful edit did not arm the new grant", updated)
	}
	s.cleanGroupedArchiveCards(t.Context())
	v, e = s.archiveRunStats(t.Context(), archiveRun{id: c.ID, target: target.Name})
	must(t, e)
	j, e = q.get(later.ID)
	must(t, e)
	if v.files != 2 || j.Msg != 0 || !s.groupedArchiveTask(j) {
		t.Fatal(v, j, rec.sent, rec.edited)
	}
	var n int
	must(t, q.QueryRow(`SELECT count(*) FROM archive_runs WHERE finished=0`).Scan(&n))
	if n != 1 {
		t.Fatal(n)
	}
}

func TestArchiveRunClearsLongTaskQueueInBoundedBatches(t *testing.T) {
	s, client, q, rec := newBotService(t)
	target, st, b := archivePromptFixture(t, s)
	st.Free = 100000
	_, e := q.Exec(`UPDATE jobs SET msg=1000 WHERE id=?`, b[0].Task)
	must(t, e)
	for i := 1; i < 105; i++ {
		j := addArchiveFixtureJob(t, s, fmt.Sprintf("peer-%d", i), target.Name, fmt.Sprintf("video-%d.mp4", i))
		_, e = q.Exec(`UPDATE jobs SET msg=? WHERE id=?`, 1000+i, j.ID)
		must(t, e)
	}
	b, e = s.pending(target.Name)
	must(t, e)
	_ = s.authorize(t.Context(), target, *st, b)
	c, e := s.request(target.Name)
	must(t, e)
	s.handle(t.Context(), client, archiveCallback(client, c.ID, "storage_confirm", 11, s.Owner))
	var remaining int
	must(t, q.QueryRow(`SELECT count(*) FROM jobs WHERE msg>0`).Scan(&remaining))
	if remaining != 5 || len(rec.deleted) != 101 {
		t.Fatal(remaining, len(rec.deleted))
	}
	s.cleanGroupedArchiveCards(t.Context())
	s.cleanGroupedArchiveCards(t.Context())
	must(t, q.QueryRow(`SELECT count(*) FROM jobs WHERE msg>0`).Scan(&remaining))
	if remaining != 0 || len(rec.deleted) != 106 || len(rec.sent) != 2 {
		t.Fatal(remaining, len(rec.deleted), rec.sent)
	}
}

func TestArchiveCancellationPersistsAndRevokesWorkerGrant(t *testing.T) {
	ctx := t.Context()
	db := filepath.Join(t.TempDir(), "db")
	q, err := openDB(db)
	must(t, err)
	defer q.Close()
	worker := &service{Config: Config{Owner: 9, Backend: "media"}, q: q}
	target, st, _ := archivePromptFixture(t, worker)
	second := addArchiveFixtureJob(t, worker, "next", target.Name, "next.mp4")
	b, err := worker.pending(target.Name)
	must(t, err)
	if !errors.Is(worker.authorize(ctx, target, *st, b), errAwaitingConfirmation) {
		t.Fatal("expected confirmation")
	}
	req, err := worker.request(target.Name)
	must(t, err)
	must(t, worker.decide(ctx, "storage_confirm", req.ID))
	_, err = worker.startArchiveUndo(ctx, req.ID)
	must(t, err)
	// A receipted file must never be rolled back or have its source cleaned
	// as a result of revoking an unfinished batch.
	_, err = q.Exec(`UPDATE files SET receipt='verified' WHERE job<>?`, second.ID)
	must(t, err)
	_, err = q.Exec(`UPDATE jobs SET state='ARCHIVING' WHERE id=?`, second.ID)
	must(t, err)
	adminQ, err := openStoreDB(db)
	must(t, err)
	defer adminQ.Close()
	admin := &service{Config: worker.Config, q: adminQ, probeTarget: worker.probeTarget}

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	go worker.watchArchiveGrant(runCtx, cancel, target.Name, req.ID)
	_, err = admin.storageAction(ctx, "storage_cancel", input{ID: req.ID})
	must(t, err)
	select {
	case <-runCtx.Done():
	case <-time.After(3 * time.Second):
		t.Fatal("active copy context was not cancelled")
	}

	if _, err = worker.request(target.Name); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("cancelled grant still present", err)
	}
	if worker.decide(ctx, "storage_confirm", req.ID) == nil || worker.decide(ctx, "storage_cancel", req.ID) == nil {
		t.Fatal("stale control accepted")
	}
	j, err := q.get(second.ID)
	must(t, err)
	if j.State != StateWaitingVolume || j.Error != CodeArchiveHeld {
		t.Fatal(j)
	}
	var receipts int
	must(t, q.QueryRow(`SELECT count(*) FROM files WHERE receipt IS NOT NULL`).Scan(&receipts))
	if receipts != 1 {
		t.Fatal("verified receipt lost", receipts)
	}
	if err = worker.cleanup(); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("cancelled batch eligible for staging cleanup", err)
	}
	// Reopening the DB and remounting must preserve only the held job.
	later := addArchiveFixtureJob(t, worker, "later", target.Name, "later.mp4")
	st.Identity = "new-mount"
	restartedQ, err := openStoreDB(db)
	must(t, err)
	defer restartedQ.Close()
	restarted := &service{Config: worker.Config, q: restartedQ, probeTarget: worker.probeTarget}
	b, err = restarted.pending(target.Name)
	must(t, err)
	if len(b) != 1 || b[0].Task != later.ID {
		t.Fatal("new downloads should be eligible", b)
	}
	if !errors.Is(restarted.authorize(ctx, target, *st, b), errAwaitingConfirmation) {
		t.Fatal("new download did not ask for approval")
	}
	view, err := restarted.storageView()
	must(t, err)
	if len(view.Requests) != 2 || view.Requests[0].State != "cancelled" || view.Requests[0].Count != 1 ||
		view.Requests[1].State != "pending" || view.Requests[1].Count != 1 || view.Requests[1].RunID != "" {
		t.Fatal("cancelled and new requests not isolated", view.Requests)
	}
	held := view.Requests[0]
	must(t, restarted.decide(ctx, "storage_retry", held.ID))
	if restarted.decide(ctx, "storage_retry", held.ID) == nil {
		t.Fatal("replayed batch retry")
	}
	b, err = restarted.pending(target.Name)
	must(t, err)
	if len(b) != 2 || !errors.Is(restarted.authorize(ctx, target, *st, b), errAwaitingConfirmation) {
		t.Fatal("retry reused revoked approval", b)
	}
	fresh, err := restarted.request(target.Name)
	must(t, err)
	if fresh.ID == req.ID || fresh.ID == view.Requests[1].ID || fresh.State != "pending" {
		t.Fatal(fresh)
	}
	must(t, restarted.decide(ctx, "storage_confirm", fresh.ID))
}

func TestArchiveRunCancelCallbackOnlyCurrentOwnerCard(t *testing.T) {
	s, client, _, rec := newBotService(t)
	target, st, b := archivePromptFixture(t, s)
	_ = s.authorize(t.Context(), target, *st, b)
	c, err := s.request(target.Name)
	must(t, err)
	s.handle(t.Context(), client, archiveCallback(client, c.ID, "storage_confirm", 11, s.Owner))
	p, err := s.archiveHandle(archiveRunPrefix + c.ID)
	must(t, err)
	if !strings.Contains(rec.lastMarkup(), "storage_undo "+c.ID) || !strings.Contains(rec.lastSent(), "秒后开始归档") {
		t.Fatal("approved run has no undo control", rec.lastSent(), rec.lastMarkup())
	}
	_, err = s.q.Exec(`UPDATE archive_requests SET write_after_ms=1 WHERE id=?`, c.ID)
	must(t, err)
	s.refreshArchiveRuns(t.Context())
	if !strings.Contains(rec.editedMarkup[len(rec.editedMarkup)-1], "storage_cancel "+c.ID) {
		t.Fatal("expired undo did not switch to cancellation")
	}
	s.Users = append(s.Users, 10)
	s.handle(t.Context(), client, archiveCallback(client, c.ID, "storage_cancel", p.msg, 10))
	s.handle(t.Context(), client, archiveCallback(client, c.ID, "storage_cancel", 11, s.Owner))
	still, err := s.request(target.Name)
	must(t, err)
	if still.State != "approved" {
		t.Fatal("invalid callback revoked approval")
	}
	s.handle(t.Context(), client, archiveCallback(client, c.ID, "storage_cancel", p.msg, s.Owner))
	if _, err = s.request(target.Name); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("grant not revoked", err)
	}
	if !strings.Contains(rec.lastEdited(), "归档已取消") || rec.editedMarkup[len(rec.editedMarkup)-1] != `{"inline_keyboard":[]}` {
		t.Fatal(rec.edited, rec.editedMarkup)
	}
	if _, err = s.archiveHandle(archiveRunPrefix + c.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("cancelled card remained interactive", err)
	}
}

func TestArchiveCancellationOnlyHoldsApprovedJobs(t *testing.T) {
	ctx := t.Context()
	s, _, q, _ := newBotService(t)
	target, st, first := archivePromptFixture(t, s)
	second := addArchiveFixtureJob(t, s, "second", target.Name, "second.mp4")
	b, err := s.pending(target.Name)
	must(t, err)
	_ = s.authorize(ctx, target, *st, b)
	req, err := s.request(target.Name)
	must(t, err)
	must(t, s.decide(ctx, "storage_confirm", req.ID))

	// A new manifest may already have replaced the grant before cancellation.
	before := addArchiveFixtureJob(t, s, "before", target.Name, "before.mp4")
	b, err = s.pending(target.Name)
	must(t, err)
	_ = s.authorize(ctx, target, *st, b)
	next, err := s.request(target.Name)
	must(t, err)
	must(t, s.decide(ctx, "storage_cancel", req.ID))
	if s.decide(ctx, "storage_confirm", next.ID) == nil {
		t.Fatal("stale mixed manifest was accepted")
	}
	after := addArchiveFixtureJob(t, s, "after", target.Name, "after.mp4")
	for _, want := range []string{before.ID, after.ID} {
		got, err := q.claim(true)
		must(t, err)
		if got.ID != want {
			t.Fatalf("claimed %s, want %s", got.ID, want)
		}
	}
	if _, err = q.claim(true); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("claimed cancelled job", err)
	}
	if _, err = s.Control(ctx, s.Owner, second.ID, ActionArchive); err != nil {
		t.Fatal(err)
	}
	got, err := q.claim(true)
	must(t, err)
	if got.ID != second.ID {
		t.Fatal("single retry released another task", got)
	}
	if _, err = q.claim(true); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("sibling hold lost", err)
	}
	fresh := addArchiveFixtureJob(t, s, "fresh", target.Name, "fresh.mp4")
	result, err := s.archiveAll(ctx, s.Owner)
	must(t, err)
	got, err = q.claim(true)
	must(t, err)
	if got.ID != fresh.ID || result.Tasks != 1 || result.Files != 1 {
		t.Fatal("bulk request must only include eligible jobs", got, result)
	}
	if _, err = q.claim(true); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("bulk request revived a cancelled job", err)
	}
	must(t, s.decide(ctx, "storage_retry", holdPrefix+req.ID))
	got, err = q.claim(true)
	must(t, err)
	if got.ID != first[0].Task {
		t.Fatal("explicit batch retry failed", got)
	}
}

func TestArchiveCancellationAfterLastReceipt(t *testing.T) {
	ctx := t.Context()
	s, _, q, _ := newBotService(t)
	target, st, b := archivePromptFixture(t, s)
	_ = s.authorize(ctx, target, *st, b)
	req, err := s.request(target.Name)
	must(t, err)
	must(t, s.decide(ctx, "storage_confirm", req.ID))
	_, err = s.startArchiveUndo(ctx, req.ID)
	must(t, err)
	_, err = q.Exec(`UPDATE archive_requests SET write_after_ms=1 WHERE id=?`, req.ID)
	must(t, err)
	j, err := q.claim(true)
	must(t, err)
	_, err = q.Exec(`UPDATE files SET receipt='verified'; DELETE FROM archive_requests`)
	must(t, err)
	if !errors.Is(s.decide(ctx, "storage_cancel", req.ID), errConflict) {
		t.Fatal("accepted cancellation after final receipt")
	}
	must(t, s.archive(ctx, j))
	got, err := q.get(j.ID)
	must(t, err)
	if got.State != StateCompleted {
		t.Fatal(got)
	}
}

func TestLegacyArchiveHoldMigration(t *testing.T) {
	ctx := t.Context()
	s, _, q, _ := newBotService(t)
	target, st, b := archivePromptFixture(t, s)
	_ = s.authorize(ctx, target, *st, b)
	req, err := s.request(target.Name)
	must(t, err)
	must(t, s.decide(ctx, "storage_confirm", req.ID))
	later := addArchiveFixtureJob(t, s, "later", target.Name, "later.mp4")
	_, err = q.Exec(`UPDATE archive_runs SET finished=3;
		UPDATE archive_requests SET state='cancelled',id='legacy',manifest='',identity='';
		UPDATE jobs SET state='WAITING_FOR_VOLUME',error='declined'; DROP TABLE archive_holds`)
	must(t, err)
	tx, err := q.Begin()
	must(t, err)
	defer tx.Rollback()
	must(t, initArchive(tx, false))
	must(t, initArchive(tx, false))
	must(t, tx.Commit())
	got, err := q.claim(true)
	must(t, err)
	if got.ID != later.ID {
		t.Fatal("migration held an unrelated job", got)
	}
	if _, err = q.claim(true); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("migration released the original batch", err)
	}
}
