package vault

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// Keep retry IDs distinct from confirmation IDs, even on the first grant
// where the run ID is also the original confirmation ID.
const holdPrefix = "held:"

// A task refusal persists across mounts and bulk retries. An approved run
// has its own undo/cancel controls and cannot be edited one member at a time.
// Use the same predicate for the task list and the conditional write.
const canRefuseArchive = `jobs.state IN ('STAGED','WAITING_FOR_VOLUME') AND jobs.error<>'archive_refused'
	AND EXISTS(SELECT 1 FROM files WHERE job=jobs.id AND receipt IS NULL)
	AND NOT EXISTS(SELECT 1 FROM archive_run_files f JOIN archive_runs r ON r.id=f.run
		WHERE f.job=jobs.id AND r.finished=0)`

func (q queue) refuseArchive(ctx context.Context, id string) error {
	tx, err := q.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var target string
	err = tx.QueryRowContext(ctx, `UPDATE jobs SET state='WAITING_FOR_VOLUME',error='archive_refused',
		speed=0,updated=unixepoch() WHERE id=? AND `+canRefuseArchive+` RETURNING backend`, id).Scan(&target)
	if errors.Is(err, sql.ErrNoRows) {
		return fail(CodeConflict, errConflict)
	}
	if err != nil {
		return err
	}
	// Invalidate any pending approval that could still include this task
	// before releasing the writer lock. A held job was already excluded.
	// Retire a deferred mount only when its last eligible file is gone.
	if _, err = tx.ExecContext(ctx, `DELETE FROM archive_requests WHERE target=? AND (
		(state='pending' AND NOT EXISTS(SELECT 1 FROM archive_holds WHERE job=?)) OR
		(state='declined' AND NOT EXISTS(SELECT 1 FROM files JOIN jobs ON jobs.id=files.job
			WHERE jobs.backend=archive_requests.target AND `+pendingArchiveFiles+`)))`, target, id); err != nil {
		return err
	}
	// Converting a cancelled job to an explicit refusal also removes it
	// from the batch retry list.
	if _, err = tx.ExecContext(ctx, `DELETE FROM archive_holds WHERE job=?`, id); err != nil {
		return err
	}
	return tx.Commit()
}

// Only exact, unreceipted members of an approved run can be cancelled.
// Joining on the full identity also excludes a subsequently replaced file.
const remainingRunFiles = `SELECT rf.run,rf.job,rf.size FROM archive_run_files rf
	JOIN files f ON f.job=rf.job AND f.name=rf.name AND f.sha=rf.sha AND f.size=rf.size
	JOIN jobs j ON j.id=rf.job
	WHERE f.receipt IS NULL AND j.state IN ('STAGED','WAITING_FOR_VOLUME','ARCHIVING')`

// Older versions kept one cancellation per target. Only its latest cancelled
// run is still held. Earlier runs may already have been explicitly retried.
func migrateArchiveHolds(tx *sql.Tx) error {
	_, err := tx.Exec(`INSERT INTO archive_holds(job,run)
		SELECT DISTINCT m.job,m.run FROM archive_requests a
		JOIN (` + remainingRunFiles + `) m ON m.run=(
			SELECT id FROM archive_runs WHERE target=a.target AND finished IN (2,3) ORDER BY rowid DESC LIMIT 1
		) WHERE a.state='cancelled';
		UPDATE jobs SET due=0,error=CASE WHEN id IN (SELECT job FROM archive_holds) THEN 'archive_held' ELSE '' END
			WHERE state='WAITING_FOR_VOLUME' AND error='declined'
			AND backend IN (SELECT target FROM archive_requests WHERE state='cancelled');
		DELETE FROM archive_requests WHERE state='cancelled';`)
	return err
}

// One progress card can span several approvals. An undo button belongs to
// the exact approval revision, even when the card and run ID are reused.
func (s *service) approvedRun(ctx context.Context, grant string) (string, error) {
	var run string
	err := s.q.QueryRowContext(ctx, `SELECT r.id FROM archive_runs r JOIN archive_requests a ON a.target=r.target
		WHERE r.finished=0 AND a.id=? AND a.state IN ('approved','awaiting_telegram','awaiting_web')`, grant).Scan(&run)
	if errors.Is(err, sql.ErrNoRows) {
		return "", errConflict
	}
	return run, err
}

func (s *service) cancelArchiveRun(ctx context.Context, run, undoGrant string) error {
	return s.holdArchiveRun(ctx, run, undoGrant, false)
}

func (s *service) holdArchiveRun(ctx context.Context, run, undoGrant string, expiredOnly bool) error {
	tx, err := s.q.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	// Take the writer lock before inspecting receipts. A final receipt that
	// won the race must leave the worker free to mark its job completed.
	var target string
	err = tx.QueryRowContext(ctx, `UPDATE archive_runs SET finished=2 WHERE id=? AND finished=0
		AND EXISTS(`+remainingRunFiles+` AND rf.run=archive_runs.id) RETURNING target`, run).Scan(&target)
	if errors.Is(err, sql.ErrNoRows) {
		return errConflict
	}
	if err != nil {
		return err
	}
	if undoGrant != "" || expiredOnly {
		// Recheck after taking the writer lock. A stale undo must never fall
		// through to ordinary cancellation or revoke a replacement grant.
		var until, deadline int64
		var state string
		err = tx.QueryRowContext(ctx, `SELECT state,write_after_ms,delivery_by_ms FROM archive_requests WHERE target=? AND id=?
			AND state IN ('approved','awaiting_telegram','awaiting_web')`, target, undoGrant).Scan(&state, &until, &deadline)
		if errors.Is(err, sql.ErrNoRows) {
			return errConflict
		}
		if err != nil {
			return err
		}
		now := time.Now().UnixMilli()
		if expiredOnly {
			if state == "approved" || now < deadline {
				return errConflict
			}
		} else if state == "approved" && now >= until {
			return errConflict
		}
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO archive_holds(job,run)
		SELECT DISTINCT job,run FROM (`+remainingRunFiles+`) WHERE run=?`, run); err != nil {
		return err
	}
	// The current manifest may include additional, unapproved downloads.
	// Invalidate it and let the worker rebuild it from eligible jobs only.
	if _, err = tx.ExecContext(ctx, `DELETE FROM archive_requests WHERE target=? AND state IN ('pending','approved','awaiting_telegram','awaiting_web')`, target); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE jobs SET state='WAITING_FOR_VOLUME',error='archive_held',speed=0,updated=unixepoch()
		WHERE id IN (SELECT job FROM archive_holds WHERE run=?)`, run); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	if expiredOnly {
		s.eventsLog.emit("archive_timeout", "")
		select {
		case s.storageChanged <- struct{}{}:
		default:
		}
	} else {
		s.eventsLog.emit("archive_cancel", "")
	}
	return nil
}

// A retry only restores eligibility. The normal mount and manifest checks
// still apply. The caller supplies either a run ID or an owned job ID.
func (s *service) retryArchiveHolds(ctx context.Context, run, job string) error {
	if (run == "") == (job == "") {
		return invalid
	}
	tx, err := s.q.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, `UPDATE jobs SET due=0,error='',updated=unixepoch()
		WHERE id IN (SELECT job FROM archive_holds WHERE run=? OR job=?)`, run, job)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return errConflict
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM archive_holds WHERE run=? OR job=?`, run, job); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	s.eventsLog.emit("archive_retry", "")
	return nil
}
