package vault

import (
	"database/sql"
	"errors"
	"strings"
	"testing"
)

func TestTaskRefusalSurvivesBulkRetryAndRestart(t *testing.T) {
	ctx := t.Context()
	s, _, q, _ := newBotService(t)
	target, st, b := archivePromptFixture(t, s)
	id := b[0].Task
	_ = s.authorize(ctx, target, *st, b)
	old, err := s.request(target.Name)
	must(t, err)
	task, err := s.Control(ctx, 0, id, ActionRefuse)
	must(t, err)
	if task.CanRefuse || task.Error != CodeRefused || len(task.Files) != 1 || task.Files[0].Archived || task.Files[0].Cleaned {
		t.Fatal(task)
	}
	if s.decide(ctx, "storage_confirm", old.ID) == nil {
		t.Fatal("stale approval included a refused task")
	}
	if err = s.commitFile(ctx, b[0]); !errors.Is(err, errArchiveDeclined) {
		t.Fatal("refused file reached storage", err)
	}
	later := addArchiveFixtureJob(t, s, "later", target.Name, "later.mp4")
	result, err := s.archiveAll(ctx, 0)
	must(t, err)
	if result.Tasks != 1 || result.Files != 1 || result.Targets != 1 {
		t.Fatal(result)
	}
	var path string
	must(t, q.QueryRow(`SELECT file FROM pragma_database_list WHERE name='main'`).Scan(&path))
	must(t, q.Close())
	s.q, err = openDB(path)
	must(t, err)
	defer s.q.Close()
	pending, err := s.pending(target.Name)
	must(t, err)
	if len(pending) != 1 || pending[0].Task != later.ID {
		t.Fatal(pending)
	}
	got, err := s.q.claim(true)
	must(t, err)
	if got.ID != later.ID {
		t.Fatal(got)
	}
	if _, err = s.q.claim(true); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("refused task was scheduled", err)
	}
	task, err = s.Control(ctx, 0, id, ActionArchive)
	must(t, err)
	if !task.CanRefuse || task.Error != "" {
		t.Fatal(task)
	}
	got, err = s.q.claim(true)
	must(t, err)
	if got.ID != id {
		t.Fatal(got)
	}
}

func TestTaskRefusalRespectsGrantAndBatchUndo(t *testing.T) {
	ctx := t.Context()
	s, _, q, _ := newBotService(t)
	target, st, b := archivePromptFixture(t, s)
	id := b[0].Task
	_ = s.authorize(ctx, target, *st, b)
	grant, err := s.request(target.Name)
	must(t, err)
	must(t, s.decide(ctx, "storage_confirm", grant.ID))
	task, err := s.Get(ctx, 0, id)
	must(t, err)
	if task.CanRefuse {
		t.Fatal("active grant offered a task refusal")
	}
	if _, err = s.Control(ctx, 0, id, ActionRefuse); ErrorCodeOf(err) != CodeConflict {
		t.Fatal("refused an approved member", err)
	}
	must(t, s.decide(ctx, "storage_undo", grant.ID))
	_, err = s.Control(ctx, 0, id, ActionRefuse)
	must(t, err)
	_, err = s.archiveAll(ctx, 0)
	must(t, err)
	if _, err = q.claim(true); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("bulk retry released a refused member", err)
	}
}

func TestOwnerTaskRefusalButtonAndPermissions(t *testing.T) {
	ctx := t.Context()
	s, client, q, rec := newBotService(t)
	target, _, b := archivePromptFixture(t, s)
	id := b[0].Task
	_, err := q.Exec(`UPDATE jobs SET state='WAITING_FOR_VOLUME',error='declined',msg=7 WHERE id=?`, id)
	must(t, err)
	j, err := q.get(id)
	must(t, err)
	s.notify(ctx, j)
	if !strings.Contains(rec.editedMarkup[0], "refuse "+id) {
		t.Fatal(rec.editedMarkup)
	}
	s.handle(ctx, client, archiveCallback(client, id, "refuse", 7, s.Owner))
	task, err := s.Get(ctx, s.Owner, id)
	must(t, err)
	if task.Error != CodeRefused || !strings.Contains(rec.lastEdited(), "已拒绝归档") {
		t.Fatal(task, rec.lastEdited())
	}
	s.handle(ctx, client, archiveCallback(client, id, "archive", 7, s.Owner))
	task, err = s.Get(ctx, s.Owner, id)
	must(t, err)
	if task.Error != "" || !task.CanRefuse {
		t.Fatal(task)
	}
	other := addArchiveFixtureJob(t, s, "other", target.Name, "other.mp4")
	_, err = q.Exec(`UPDATE jobs SET user=10 WHERE id=?`, other.ID)
	must(t, err)
	if _, err = s.Control(ctx, 10, other.ID, ActionRefuse); ErrorCodeOf(err) != CodeUnauthorized {
		t.Fatal("non-owner refused archiving", err)
	}
	if _, err = s.Control(ctx, s.Owner, other.ID, ActionRefuse); ErrorCodeOf(err) != CodeNotFound {
		t.Fatal("bot changed another user's task", err)
	}
	_, err = s.Control(ctx, 0, other.ID, ActionRefuse)
	must(t, err)
	if _, err = s.Control(ctx, 10, other.ID, ActionArchive); ErrorCodeOf(err) != CodeConflict {
		t.Fatal("non-owner released an administrator refusal", err)
	}
}
