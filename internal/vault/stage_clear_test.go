package vault

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/go-telegram/bot/models"
)

func TestCancelledRunRetiresLateTaskCards(t *testing.T) {
	ctx := t.Context()
	s, client, q, rec := newBotService(t)
	target, st, first := archivePromptFixture(t, s)
	ids := []string{first[0].Task}
	for i := 1; i < 6; i++ {
		name := fmt.Sprintf("job%d", i)
		ids = append(ids, addArchiveFixtureJob(t, s, name, target.Name, name).ID)
	}
	b, err := s.pending(target.Name)
	must(t, err)
	_ = s.authorize(ctx, target, *st, b)
	c, err := s.request(target.Name)
	must(t, err)
	must(t, s.decide(ctx, "storage_confirm", c.ID))
	s.refreshArchiveRuns(ctx)
	for i, id := range ids {
		_, err = q.Exec(`UPDATE jobs SET msg=?,state='ARCHIVING' WHERE id=?`, i+1, id)
		must(t, err)
		if i < 4 {
			_, err = q.Exec(`UPDATE files SET receipt='done' WHERE job=?`, id)
			must(t, err)
			_, err = q.Exec(`UPDATE jobs SET state='COMPLETED' WHERE id=?`, id)
			must(t, err)
		}
	}
	_, err = q.Exec(`UPDATE jobs SET state='WAITING_FOR_VOLUME',error='declined' WHERE id=?`, ids[5])
	must(t, err)
	other := addArchiveFixtureJob(t, s, "new", target.Name, "new")
	_, err = q.Exec(`UPDATE jobs SET msg=7 WHERE id=?`, other.ID)
	must(t, err)
	must(t, s.decide(ctx, "storage_cancel", c.ID))
	s.refreshArchiveRuns(ctx)
	if got := rec.lastEdited(); !strings.Contains(got, "4 / 6") || strings.Contains(got, "%") || strings.Contains(got, "/archive_all") {
		t.Fatal(got)
	}
	restarted := &service{Config: s.Config, q: q, bot: client}
	n := len(rec.edited)
	restarted.notify(ctx, job{ID: ids[5]})
	if len(rec.edited) != n {
		t.Fatal("late worker resurrected a cancelled card")
	}
	restarted.handle(ctx, client, archiveCallback(client, ids[5], "archive", 6, s.Owner))
	j, err := q.get(ids[5])
	must(t, err)
	if j.Error != CodeArchiveHeld || buttons(j, LangEN, s.Owner) != nil {
		t.Fatal("old button reactivated the job", j)
	}
	restarted.cleanGroupedArchiveCards(ctx)
	if !reflect.DeepEqual(rec.deleted, []int{1, 2, 3, 4, 5, 6}) {
		t.Fatal(rec.deleted)
	}
	list, err := restarted.List(ctx, TaskFilter{HideHeld: true})
	must(t, err)
	if len(list) != 5 || list[0].ID != other.ID {
		t.Fatal("unexpected queue", list)
	}
	_, err = restarted.Control(ctx, s.Owner, ids[5], ActionArchive)
	must(t, err)
	if restarted.groupedArchiveTask(j) {
		t.Fatal("restored task is still hidden")
	}
}

func stageTestFile(t *testing.T, s *service, id, name string) string {
	t.Helper()
	dir := filepath.Join(s.Stage, id)
	must(t, os.MkdirAll(dir, 0700))
	path := filepath.Join(dir, name)
	must(t, os.WriteFile(path, []byte("0123456789"), 0600))
	return path
}

func TestStageClearScopeAndSnapshot(t *testing.T) {
	ctx := t.Context()
	s, _, q, _ := newBotService(t)
	s.Stage, s.Data = t.TempDir(), t.TempDir()
	target, st, b := archivePromptFixture(t, s)
	held := b[0].Task
	path := stageTestFile(t, s, held, "a")
	_ = s.authorize(ctx, target, *st, b)
	c, err := s.request(target.Name)
	must(t, err)
	must(t, s.decide(ctx, "storage_confirm", c.ID))
	plan, err := s.previewStageClear(ctx, 0)
	must(t, err)
	if plan.Tasks != 0 || plan.Skipped != 1 {
		t.Fatal("approved run not protected", plan)
	}
	must(t, s.decide(ctx, "storage_cancel", c.ID))
	add := func(name string) string {
		j := addArchiveFixtureJob(t, s, name, target.Name, name)
		stageTestFile(t, s, j.ID, name)
		return j.ID
	}
	changedID := add("changed")
	active := add("active")
	_, err = q.Exec(`UPDATE jobs SET state='ARCHIVING' WHERE id=?`, active)
	must(t, err)
	refused := add("refused")
	must(t, q.refuseArchive(ctx, refused))
	foreign := stageTestFile(t, s, "unknown", "keep")
	link := add("linked")
	if err = os.Symlink(foreign, filepath.Join(s.Stage, link, "symlink")); err != nil {
		t.Fatal(err)
	}
	plan, err = s.previewStageClear(ctx, 0)
	must(t, err)
	if plan.Tasks != 3 || plan.Bytes != 30 || plan.Skipped != 2 {
		t.Fatal(plan)
	}
	later := add("later")
	stageTestFile(t, s, changedID, "extra")
	if _, err = s.finishStageClear(ctx, s.Owner, plan.Token, true); !errors.Is(err, errConflict) {
		t.Fatal("cross-channel confirmation accepted", err)
	}
	res, err := s.finishStageClear(ctx, 0, plan.Token, true)
	must(t, err)
	if res.Tasks != 2 || res.Bytes != 20 || res.Skipped != 3 {
		t.Fatal(res)
	}
	if _, err = s.finishStageClear(ctx, 0, plan.Token, true); !errors.Is(err, errConflict) {
		t.Fatal("replay accepted")
	}
	for _, file := range []string{path, filepath.Join(s.Stage, refused)} {
		if _, err = os.Stat(file); !os.IsNotExist(err) {
			t.Fatal("not removed", file, err)
		}
	}
	for _, file := range []string{foreign, filepath.Join(s.Stage, changedID, "changed"), filepath.Join(s.Stage, active, "active"), filepath.Join(s.Stage, later, "later"), filepath.Join(s.Stage, link, "linked")} {
		if _, err = os.Stat(file); err != nil {
			t.Fatal(file, err)
		}
	}
	if s.retryArchiveHolds(ctx, c.ID, "") == nil || q.control(s.Owner, held, "retry") == nil {
		t.Fatal("discarded manifest reopened")
	}
	task, err := s.Get(ctx, 0, held)
	must(t, err)
	if task.State != StateCancelled || !task.Cleaned || task.CleanedCount != 1 {
		t.Fatal(task)
	}
}

func TestStageClearBotOwnerConfirmation(t *testing.T) {
	ctx := t.Context()
	s, client, _, rec := newBotService(t)
	s.Stage, s.Data = t.TempDir(), t.TempDir()
	s.Users = append(s.Users, 10)
	j := addArchiveFixtureJob(t, s, "video", "media", "video")
	path := stageTestFile(t, s, j.ID, "video")
	preview := func() string {
		m := &models.Message{From: &models.User{ID: s.Owner, LanguageCode: "zh-hans"}, Chat: models.Chat{ID: s.Owner}, Text: "/clean_all"}
		s.handle(ctx, client, &models.Update{Message: m})
		token := s.plans.telegram.Token
		if token == "" || !strings.Contains(rec.lastMarkup(), "clear_yes "+token) || !strings.Contains(rec.lastSent(), "10 B") {
			t.Fatal(rec.lastSent(), rec.lastMarkup())
		}
		return token
	}
	click := func(actor int64, op, token string) {
		u := archiveCallback(client, token, op, 11, actor)
		u.CallbackQuery.Message.Message.ReplyMarkup.InlineKeyboard[0][0].CallbackData = u.CallbackQuery.Data
		s.handle(ctx, client, u)
	}
	token := preview()
	click(10, "clear_yes", token)
	click(s.Owner, "clear_no", token)
	click(s.Owner, "clear_yes", token)
	token = preview()
	s.plans.telegram.expires = time.Now().Add(-time.Second)
	click(s.Owner, "clear_yes", token)
	if _, err := os.Stat(path); err != nil {
		t.Fatal("file removed without confirmation", err)
	}
	click(s.Owner, "clear_yes", preview())
	if _, err := os.Stat(path); !os.IsNotExist(err) || !strings.Contains(rec.lastEdited(), "已清理") {
		t.Fatal(err, rec.lastEdited())
	}
}
