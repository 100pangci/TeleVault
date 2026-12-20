package vault

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"televault/internal/storage"
	"time"
)

func initArchive(tx *sql.Tx, fresh bool) error {
	_, err := tx.Exec(`CREATE TABLE IF NOT EXISTS archive_requests(target TEXT PRIMARY KEY,id TEXT UNIQUE NOT NULL,identity TEXT NOT NULL,manifest TEXT NOT NULL,state TEXT NOT NULL,notified INTEGER NOT NULL DEFAULT 0) STRICT;
-- Keep message handles independently of the request so replacement,
-- completion, target changes and restarts cannot strand interactive prompts.
CREATE TABLE IF NOT EXISTS archive_prompt_messages(request TEXT NOT NULL,bot INTEGER NOT NULL,chat INTEGER NOT NULL,msg INTEGER NOT NULL,due INTEGER NOT NULL DEFAULT 0,PRIMARY KEY(bot,chat,msg)) STRICT;
-- Keep the approved file identities after the shrinking authorization is gone.
CREATE TABLE IF NOT EXISTS archive_runs(id TEXT PRIMARY KEY,target TEXT NOT NULL,delivered INTEGER NOT NULL DEFAULT 0,finished INTEGER NOT NULL DEFAULT 0) STRICT;
CREATE UNIQUE INDEX IF NOT EXISTS archive_active_run ON archive_runs(target) WHERE finished=0;
CREATE TABLE IF NOT EXISTS archive_run_files(run TEXT NOT NULL REFERENCES archive_runs(id),job TEXT NOT NULL,name TEXT NOT NULL,sha TEXT NOT NULL,size INTEGER NOT NULL,cleanup_due INTEGER NOT NULL DEFAULT 0,PRIMARY KEY(run,job,name,sha,size)) STRICT;
CREATE INDEX IF NOT EXISTS archive_run_job ON archive_run_files(job);`)
	// Never redirect legacy queued work to a guessed destination.
	if err == nil && fresh {
		_, err = tx.Exec(`INSERT INTO meta(key,value) VALUES('archive_targets','[{"Name":"media","Path":"/archive","Strategy":"direct"}]')`)
	}
	return err
}

func (s *service) targets() ([]storage.Target, error) {
	ts := []storage.Target{}
	if s.q.DB == nil {
		return ts, errStorage
	}
	var data string
	err := s.q.QueryRow(`SELECT value FROM meta WHERE key='archive_targets'`).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return ts, nil
	}
	if err != nil || json.Unmarshal([]byte(data), &ts) != nil {
		return nil, errStorage
	}
	for _, t := range ts {
		if storage.Validate(t) != nil {
			return nil, errStorage
		}
	}
	return ts, nil
}
func (s *service) target(name string) (storage.Target, error) {
	ts, e := s.targets()
	if e == nil {
		for _, t := range ts {
			if t.Name == name {
				return t, nil
			}
		}
	}
	return storage.Target{}, errStorage
}
func (s *service) saveTargets(ts []storage.Target) error {
	if !s.archiveMu.TryLock() {
		return errStorage
	}
	defer s.archiveMu.Unlock()
	if len(ts) == 0 || len(ts) > 64 {
		return invalid
	}
	seen := map[string]bool{}
	for _, t := range ts {
		if !ident.MatchString(t.Name) || seen[t.Name] || storage.Validate(t) != nil {
			return invalid
		}
		seen[t.Name] = true
	}
	old, e := s.targets()
	if e != nil {
		return e
	}
	tx, e := s.q.Begin()
	if e != nil {
		return e
	}
	defer tx.Rollback()
	for _, t := range old {
		if !slices.Contains(ts, t) {
			if _, e = tx.Exec(`DELETE FROM archive_requests WHERE target=? AND state<>'cancelled'`, t.Name); e != nil {
				return e
			}
		}
	}
	data, e := json.Marshal(ts)
	if e != nil {
		return e
	}
	if _, e = tx.Exec(`INSERT OR REPLACE INTO meta(key,value) VALUES('archive_targets',?)`, string(data)); e != nil {
		return e
	}
	if _, e = tx.Exec(`UPDATE jobs SET due=0 WHERE state='WAITING_FOR_VOLUME'`); e != nil {
		return e
	}
	return tx.Commit()
}
func (s *service) probe(t storage.Target) storage.Status {
	fn := s.probeTarget
	if fn == nil {
		fn = storage.Probe
	}
	st, e := fn(t)
	if e != nil || st.Identity == "" {
		st.Ready = false
	}
	return st
}

type batch []storage.Request

func (b batch) hash() string { v, _ := json.Marshal(b); return fmt.Sprintf("%x", sha256.Sum256(v)) }
func (b batch) size() int64 {
	var n int64
	for _, r := range b {
		n += r.Size
	}
	return n
}
func (s *service) pending(name string) (batch, error) {
	rows, e := s.q.Query(`SELECT job,name,sha,size FROM files JOIN jobs ON job=jobs.id WHERE backend=? AND receipt IS NULL AND state IN ('STAGED','WAITING_FOR_VOLUME','ARCHIVING') ORDER BY job,name`, name)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	var b batch
	for rows.Next() {
		r := storage.Request{Backend: name}
		if e = rows.Scan(&r.Task, &r.Name, &r.SHA256, &r.Size); e != nil {
			return nil, e
		}
		if r.Size < 0 {
			return nil, invalid
		}
		b = append(b, r)
	}
	return b, rows.Err()
}

type confirmation struct {
	ID, Target, Path, State string
	RunID                   string `json:",omitempty"`
	Count                   int
	Bytes, Free             int64
	identity, manifest      string
	notified                bool
}

func (s *service) request(name string) (confirmation, error) {
	c := confirmation{Target: name}
	err := s.q.QueryRow(`SELECT id,identity,manifest,state,notified FROM archive_requests WHERE target=?`, name).Scan(&c.ID, &c.identity, &c.manifest, &c.State, &c.notified)
	return c, err
}
func enough(t storage.Target, st storage.Status, n int64) bool {
	return st.Ready && n >= 0 && st.Free >= t.MinFree && n <= st.Free-t.MinFree
}

// A declined cycle stays silent even when more downloads arrive. A grant,
// however, is valid only for the precise set the owner saw.
func (s *service) authorize(ctx context.Context, t storage.Target, st storage.Status, b batch) error {
	if st.Identity == "" || len(b) == 0 || !enough(t, st, b.size()) {
		return errStorage
	}
	// Serialize request replacement and prompt handoff with the sweeper and
	// pagination. The request ID still changes whenever the manifest changes.
	s.promptMu.Lock()
	defer s.promptMu.Unlock()
	c, e := s.request(t.Name)
	if e != nil && !errors.Is(e, sql.ErrNoRows) {
		return e
	}
	if c.State == "cancelled" || (c.identity == st.Identity && c.State == "declined") {
		return errArchiveDeclined
	}
	hash := b.hash()
	if c.identity != st.Identity || c.manifest != hash {
		next := confirmation{ID: rand.Text(), Target: t.Name, State: "pending", identity: st.Identity, manifest: hash}
		if e = s.replaceArchiveRequest(ctx, c, next); e != nil {
			return e
		}
		s.eventsLog.emit("archive_request", "")
		c = next
	}
	if c.State == "approved" {
		// An approval may predate the aggregate progress feature; reconstruct
		// only the remaining manifest which still matches the approved grant.
		var existing int
		if e = s.q.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM archive_runs WHERE target=? AND finished=0)`, t.Name).Scan(&existing); e != nil {
			return e
		}
		if existing == 0 {
			tx, err := s.q.BeginTx(ctx, nil)
			if err != nil {
				return err
			}
			defer tx.Rollback()
			if err = recordApprovedRun(ctx, tx, c.ID, t.Name, b); err != nil {
				return err
			}
			return tx.Commit()
		}
		return nil
	}
	if c.State != "pending" {
		return errStorage
	}
	if !c.notified && s.online.Load() && s.bot != nil && s.Owner > 0 {
		c.Path, c.Count, c.Bytes, c.Free = t.Path, len(b), b.size(), st.Free
		s.sendRequest(ctx, c, b)
	}
	return errAwaitingConfirmation
}
func (s *service) decide(ctx context.Context, op, id string) error {
	s.archiveMu.RLock()
	defer s.archiveMu.RUnlock()
	s.promptMu.Lock()
	defer s.promptMu.Unlock()
	return s.decideLocked(ctx, op, id)
}

func (s *service) decideLocked(ctx context.Context, op, id string) error {
	if op == "storage_cancel" {
		return s.cancelArchiveRun(ctx, id)
	}
	var name string
	if s.q.QueryRowContext(ctx, `SELECT target FROM archive_requests WHERE id=?`, id).Scan(&name) != nil {
		return invalid
	}
	c, e := s.request(name)
	if e != nil || c.ID != id {
		return invalid
	}
	stmt := `UPDATE archive_requests SET state='declined' WHERE id=? AND state='pending'`
	var approved batch
	switch op {
	case "storage_confirm":
		t, e := s.target(name)
		if e != nil || t.Strategy != "mount_confirm" {
			return errStorage
		}
		st := s.probe(t)
		b, e := s.pending(name)
		if e != nil {
			return e
		}
		if st.Identity != c.identity || len(b) == 0 || b.hash() != c.manifest || !enough(t, st, b.size()) {
			_, _ = s.q.Exec(`DELETE FROM archive_requests WHERE id=? AND state='pending'`, id)
			return errStorage
		}
		approved = b
		stmt = `UPDATE archive_requests SET state='approved' WHERE id=? AND state='pending'`
	case "storage_decline":
	case "storage_retry":
		stmt = `DELETE FROM archive_requests WHERE id=? AND state IN ('declined','cancelled')`
	default:
		return invalid
	}
	tx, e := s.q.BeginTx(ctx, nil)
	if e != nil {
		return e
	}
	defer tx.Rollback()
	if e = changed(tx.Exec(stmt, id)); e != nil {
		return e
	}
	if len(approved) > 0 {
		if e = recordApprovedRun(ctx, tx, c.ID, name, approved); e != nil {
			return e
		}
	}
	if _, e = tx.Exec(`UPDATE jobs SET due=0 WHERE backend=? AND state='WAITING_FOR_VOLUME'`, name); e != nil {
		return e
	}
	if e = tx.Commit(); e != nil {
		return e
	}
	switch op {
	case "storage_confirm":
		s.eventsLog.emit("archive_confirm", "")
	case "storage_decline":
		s.eventsLog.emit("archive_decline", "")
	case "storage_retry":
		s.eventsLog.emit("archive_retry", "")
	}
	return nil
}
func (s *service) commitFile(ctx context.Context, r storage.Request) error {
	s.archiveMu.RLock()
	defer s.archiveMu.RUnlock()
	t, e := s.target(r.Backend)
	if e != nil {
		return e
	}
	// A cancelled batch remains held even if the volume or target changes.
	var held bool
	if e = s.q.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM archive_requests WHERE target=? AND state='cancelled')`, t.Name).Scan(&held); e != nil {
		return e
	}
	if held {
		return errArchiveDeclined
	}
	st := s.probe(t)
	if !enough(t, st, r.Size) {
		// Invalidate on an observed detach even on kernels that recycle mount
		// IDs. A transient probe failure must not undo an explicit refusal.
		if t.Strategy == storage.StrategyMountConfirm {
			if _, e = s.q.Exec(`DELETE FROM archive_requests WHERE target=? AND identity<>? AND state<>'cancelled' AND (state<>'declined' OR ?<>'')`, t.Name, st.Identity, st.Identity); e != nil {
				return e
			}
		}
		return errStorage
	}
	var b batch
	if t.Strategy == "mount_confirm" {
		b, e = s.pending(t.Name)
		if e != nil || !slices.Contains(b, r) {
			return errStorage
		}
		if e = s.authorize(ctx, t, st, b); e != nil {
			return e
		}
	}
	return s.writeFile(ctx, t, st.Identity, r, b)
}
func (s *service) writeFile(ctx context.Context, t storage.Target, identity string, r storage.Request, b batch) error {
	// Bind the entire write to the exact approval revision. The management
	// UI can revoke it using a separate process/SQLite connection.
	var grant string
	if t.Strategy == "mount_confirm" {
		if e := s.q.QueryRowContext(ctx, `SELECT id FROM archive_requests WHERE target=? AND identity=? AND manifest=? AND state='approved'`, t.Name, identity, b.hash()).Scan(&grant); e != nil {
			if errors.Is(e, sql.ErrNoRows) {
				return errArchiveDeclined
			}
			return e
		}
		var cancel context.CancelFunc
		ctx, cancel = context.WithCancel(ctx)
		defer cancel()
		go s.watchArchiveGrant(ctx, cancel, t.Name, grant)
	}
	progress := &archiveProgress{Target: t.Name, Task: r.Task, Name: r.Name, SHA: r.SHA256, Size: r.Size}
	s.progress.Store(progress)
	defer s.progress.Store(nil)
	receipt, e := storage.ArchiveProgress(ctx, s.Stage, s.Data, t, identity, r, progress.copied.Store)
	if e != nil || !storage.MatchesReceipt(receipt, r) {
		if grant != "" && !s.archiveGrantValid(context.WithoutCancel(ctx), t.Name, grant) {
			return errArchiveDeclined
		}
		return errStorage
	}
	// SQLite serializes receipt commit vs. revocation; the guarded grant update below
	// rolls back the receipt if revocation won.
	tx, e := s.q.BeginTx(ctx, nil)
	if e != nil {
		return e
	}
	defer tx.Rollback()
	if e = changed(tx.Exec(`UPDATE files SET receipt=? WHERE job=? AND name=? AND sha=? AND size=? AND receipt IS NULL`, receipt, r.Task, r.Name, r.SHA256, r.Size)); e != nil {
		return e
	}
	// Shrink the grant in the same transaction as the file receipt. Newly
	// staged files cannot be silently included after a crash or concurrent download.
	if t.Strategy == "mount_confirm" {
		old := b.hash()
		i := slices.Index(b, r)
		if i < 0 {
			return invalid
		}
		b = slices.Delete(b, i, i+1)
		if len(b) == 0 {
			e = changed(tx.Exec(`DELETE FROM archive_requests WHERE target=? AND id=? AND identity=? AND manifest=? AND state='approved'`, t.Name, grant, identity, old))
		} else {
			e = changed(tx.Exec(`UPDATE archive_requests SET manifest=? WHERE target=? AND id=? AND identity=? AND manifest=? AND state='approved'`, b.hash(), t.Name, grant, identity, old))
		}
		if e != nil {
			return e
		}
	}
	if e = tx.Commit(); e != nil {
		return e
	}
	s.eventsLog.emit("archive_receipt", r.Task)
	return nil
}

// A cancellation is a durable target hold, not a download cancellation. It
// invalidates every remaining authorization for this active run and retains
// its staged files, including files that already have verified receipts.
func (s *service) cancelArchiveRun(ctx context.Context, run string) error {
	tx, err := s.q.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var target string
	// Acquire the SQLite writer lock before inspecting/changing the grant,
	// so a competing receipt transaction cannot invalidate a read snapshot.
	if err = tx.QueryRowContext(ctx, `UPDATE archive_runs SET finished=2 WHERE id=? AND finished=0
		AND EXISTS(SELECT 1 FROM archive_run_files f JOIN jobs j ON j.id=f.job WHERE f.run=archive_runs.id AND j.state<>'COMPLETED')
		RETURNING target`, run).Scan(&target); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return errConflict
		}
		return err
	}
	// Fresh ID prevents an old confirmation/retry button from reusing the hold.
	if _, err = tx.ExecContext(ctx, `INSERT INTO archive_requests(target,id,identity,manifest,state)
		VALUES(?,?, '', '', 'cancelled') ON CONFLICT(target) DO UPDATE SET
		id=excluded.id,identity='',manifest='',state='cancelled',notified=0`, target, rand.Text()); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE jobs SET state='WAITING_FOR_VOLUME',error='declined',speed=0,updated=unixepoch()
		WHERE backend=? AND state IN ('STAGED','WAITING_FOR_VOLUME','ARCHIVING')`, target); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	s.eventsLog.emit("archive_cancel", "")
	return nil
}

func (s *service) archiveGrantValid(ctx context.Context, target, grant string) bool {
	var valid bool
	return s.q.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM archive_requests WHERE target=? AND id=? AND state='approved')`, target, grant).Scan(&valid) == nil && valid
}

func (s *service) watchArchiveGrant(ctx context.Context, cancel context.CancelFunc, target, grant string) {
	tick := time.NewTicker(250 * time.Millisecond)
	defer tick.Stop()
	for {
		if !s.archiveGrantValid(ctx, target, grant) {
			cancel()
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}
