package vault

import (
	"context"
	"crypto/rand"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// Only idle jobs can be discarded. An approved run must first be cancelled.
// Completed jobs use the receipt and digest checks in removeCommitted.
const discardable = `jobs.cleaned=0 AND jobs.state IN
	('FAILED','CANCELLED','PAUSED','QUEUED','RETRY_WAIT','STAGED','WAITING_FOR_VOLUME')
	AND NOT EXISTS(SELECT 1 FROM archive_run_files f JOIN archive_runs r ON r.id=f.run
		WHERE f.job=jobs.id AND r.finished=0)`

type stageEntry struct {
	path string
	info fs.FileInfo
}

type stageCandidate struct {
	id, state, reason string
	updated           int64
	entries           []stageEntry
}

type stagePlan struct {
	CleanResult
	Token   string
	Skipped int
	expires time.Time
	jobs    []stageCandidate
}

// One short-lived, single-use preview per interface. No caller supplies a
// filesystem path or can expand the selection after confirmation.
type stagePlans struct {
	sync.Mutex
	web, telegram stagePlan
}

func (p *stagePlans) slot(actor int64) *stagePlan {
	if actor == 0 {
		return &p.web
	}
	return &p.telegram
}

func (s *service) stageBusy(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.progress.Load()
	return s.current == id || (p != nil && p.Task == id)
}

func openStageJob(root *os.Root, id string) (*os.Root, error) {
	if !ident.MatchString(id) {
		return nil, invalid
	}
	before, err := root.Lstat(id)
	if err != nil {
		return nil, err
	}
	if !before.IsDir() {
		return nil, invalid
	}
	dir, err := root.OpenRoot(id)
	if err != nil {
		return nil, err
	}
	info, err := dir.Stat(".")
	if err != nil || !os.SameFile(before, info) {
		dir.Close()
		return nil, invalid
	}
	return dir, nil
}

func inspectStageJob(dir *os.Root) ([]stageEntry, CleanResult, error) {
	var entries []stageEntry
	var res CleanResult
	err := fs.WalkDir(dir.FS(), ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if !info.IsDir() {
			if !info.Mode().IsRegular() {
				return invalid
			}
			res.Files++
			res.Bytes += info.Size()
		}
		entries = append(entries, stageEntry{filepath.FromSlash(path), info})
		return nil
	})
	return entries, res, err
}

func (s *service) previewStageClear(ctx context.Context, actor int64) (stagePlan, error) {
	var plan stagePlan
	if actor != 0 && (actor <= 0 || actor != s.Owner) {
		return plan, errUnauthorized
	}
	if !filepath.IsAbs(s.Stage) || !filepath.IsAbs(s.Data) {
		return plan, invalid
	}
	root, err := os.OpenRoot(s.Stage)
	if errors.Is(err, fs.ErrNotExist) {
		return plan, nil
	}
	if err != nil {
		return plan, err
	}
	defer root.Close()
	rows, err := s.q.QueryContext(ctx, `SELECT id,state,error,updated,`+discardable+` FROM jobs WHERE cleaned=0 AND state NOT IN ('CONFIRM','COMPLETED')`)
	if err != nil {
		return plan, err
	}
	defer rows.Close()
	for rows.Next() {
		var j stageCandidate
		var eligible bool
		if err = rows.Scan(&j.id, &j.state, &j.reason, &j.updated, &eligible); err != nil {
			return stagePlan{}, err
		}
		dir, e := openStageJob(root, j.id)
		if errors.Is(e, fs.ErrNotExist) {
			continue
		}
		if e != nil {
			plan.Skipped++
			continue
		}
		if !eligible || s.stageBusy(j.id) {
			dir.Close()
			plan.Skipped++
			continue
		}
		entries, size, e := inspectStageJob(dir)
		dir.Close()
		if e != nil {
			plan.Skipped++
			continue
		}
		if size.Files == 0 {
			continue
		}
		j.entries = entries
		plan.jobs = append(plan.jobs, j)
		plan.Tasks++
		plan.Files += size.Files
		plan.Bytes += size.Bytes
	}
	if err = rows.Err(); err != nil {
		return stagePlan{}, err
	}
	if plan.Tasks > 0 {
		plan.Token = rand.Text()
		plan.expires = time.Now().Add(2 * time.Minute)
	}
	s.plans.Lock()
	*s.plans.slot(actor) = plan
	s.plans.Unlock()
	return plan, nil
}

func (s *service) finishStageClear(ctx context.Context, actor int64, token string, confirm bool) (stagePlan, error) {
	var result stagePlan
	if actor != 0 && (actor <= 0 || actor != s.Owner) {
		return result, errUnauthorized
	}
	s.plans.Lock()
	slot := s.plans.slot(actor)
	if token == "" || token != slot.Token || time.Now().After(slot.expires) {
		s.plans.Unlock()
		return result, errConflict
	}
	plan := *slot
	*slot = stagePlan{}
	s.plans.Unlock()
	if !confirm {
		return result, nil
	}
	root, err := os.OpenRoot(s.Stage)
	if err != nil {
		return result, err
	}
	defer root.Close()
	result.Skipped = plan.Skipped
	for _, j := range plan.jobs {
		cleaned, e := s.discardStageJob(ctx, root, j)
		if e != nil {
			result.Skipped++
			continue
		}
		result.Tasks++
		result.Files += cleaned.Files
		result.Bytes += cleaned.Bytes
	}
	select {
	case s.storageChanged <- struct{}{}:
	default:
	}
	return result, nil
}

func sameStageEntry(a, b fs.FileInfo) bool {
	return os.SameFile(a, b) && a.Mode() == b.Mode() && a.Size() == b.Size() && a.ModTime().Equal(b.ModTime())
}

func (s *service) discardStageJob(ctx context.Context, root *os.Root, j stageCandidate) (CleanResult, error) {
	var empty CleanResult
	if ctx.Err() != nil || s.stageBusy(j.id) {
		return empty, errConflict
	}
	dir, err := openStageJob(root, j.id)
	if err != nil {
		return empty, err
	}
	defer dir.Close()
	entries, size, err := inspectStageJob(dir)
	if err != nil || len(entries) != len(j.entries) {
		return empty, errConflict
	}
	for i, entry := range entries {
		if entry.path != j.entries[i].path || !sameStageEntry(entry.info, j.entries[i].info) {
			return empty, errConflict
		}
	}
	if err = s.q.reserveDiscard(ctx, j); err != nil {
		return empty, err
	}
	// Once any file can be gone, never requeue this manifest, even on a
	// partial failure. A subsequent preview can remove the remaining files.
	finish := context.WithoutCancel(ctx)
	defer s.q.releaseClean(finish, j.id)
	for i := len(entries) - 1; i > 0; i-- {
		entry := entries[i]
		info, e := dir.Lstat(entry.path)
		if e != nil || !os.SameFile(info, entry.info) || (!info.IsDir() && !sameStageEntry(info, entry.info)) {
			return empty, errConflict
		}
		if err = dir.Remove(entry.path); err != nil {
			return empty, err
		}
	}
	if info, e := root.Lstat(j.id); e != nil || !os.SameFile(info, entries[0].info) {
		return empty, errConflict
	}
	if err = root.Remove(j.id); err != nil {
		return empty, err
	}
	for _, suffix := range []string{".json", ".json.new", ".json.raw"} {
		if err = os.Remove(filepath.Join(s.Data, j.id+suffix)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return empty, err
		}
	}
	if _, err = s.q.ExecContext(finish, `UPDATE files SET cleaned=1 WHERE job=?`, j.id); err != nil {
		return empty, err
	}
	if err = s.q.markCleaned(finish, j.id); err != nil {
		return empty, err
	}
	return size, nil
}

func (q queue) reserveDiscard(ctx context.Context, j stageCandidate) error {
	tx, err := q.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var target string
	err = tx.QueryRowContext(ctx, `UPDATE jobs SET state='CANCELLED',cleaned=2,cleaning_at=unixepoch(),
		cancelled_at=unixepoch(),updated=unixepoch(),speed=0,due=0,error=''
		WHERE id=? AND state=? AND error=? AND updated=? AND `+discardable+` RETURNING backend`,
		j.id, j.state, j.reason, j.updated).Scan(&target)
	if err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM archive_holds WHERE job=?`, j.id); err != nil {
		return err
	}
	if (j.state == "STAGED" || j.state == "WAITING_FOR_VOLUME") && j.reason != "archive_held" && j.reason != "archive_refused" {
		if _, err = tx.ExecContext(ctx, `DELETE FROM archive_requests WHERE target=? AND
			(state='pending' OR (state='declined' AND NOT EXISTS(SELECT 1 FROM files JOIN jobs ON jobs.id=files.job
				WHERE jobs.backend=archive_requests.target AND `+pendingArchiveFiles+`)))`, target); err != nil {
			return err
		}
	}
	return tx.Commit()
}
