package vault

import (
	"database/sql"
	"errors"
	"fmt"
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
	rec.sendError = ""
	rec.deleteError = `{"ok":false,"error_code":400,"description":"Bad Request: message can't be deleted for everyone"}`
	restarted := &service{Config: s.Config, q: q, bot: client, probeTarget: s.probeTarget}
	restarted.refreshArchiveRuns(t.Context())
	restarted.cleanGroupedArchiveCards(t.Context())
	j, e = q.get(j.ID)
	must(t, e)
	if j.Msg != 0 || !strings.Contains(rec.lastEdited(), "此任务已合并") || rec.editedMarkup[len(rec.editedMarkup)-1] != `{"inline_keyboard":[]}` {
		t.Fatal(j, rec.edited, rec.editedMarkup)
	}
	// A stale individual card cannot trigger a new archive action.
	m := &models.Message{ID: 3, From: &models.User{ID: client.ID()}, Chat: models.Chat{ID: s.Owner, Type: models.ChatTypePrivate}, ReplyMarkup: buttons(job{ID: j.ID, State: StateStaged}, LangHans)}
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
	rec.editError = ""
	active, e := s.archiveHandle(archiveRunPrefix + c.ID)
	must(t, e)
	s.archiveEditNotBefore[active.msg] = time.Now().Add(-time.Second)
	s.refreshArchiveRuns(t.Context())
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
