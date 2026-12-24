package vault

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	_ "modernc.org/sqlite"
	"net/url"
	"path/filepath"
	"strings"
	"time"
)

type queue struct{ *sql.DB }

// job is the internal persisted representation. Task is its public view.
type job struct {
	ID, Backend        string
	State              State
	User, Bytes, Total int64
	Speed              int64
	Msg, Attempts      int
	Error              ErrorCode
	Cleaned, Cleaning  bool
	CancelledAt        int64
	CleaningAt         int64
	Created, Updated   int64
	Source             Source
}

type file struct {
	Name, SHA string
	Size      int64
}

type taskCounts struct {
	Files, Archived, Cleaned int
	CanRefuse                bool
}

const appID = 1414941780
const schemaVersion = 3

const columns = "id,state,backend,user,bytes,total,msg,attempts,source,error,speed,cleaned,created,updated,cancelled_at,cleaning_at"
const taskColumns = columns + `,
 (SELECT COUNT(*) FROM files WHERE job=jobs.id),
 (SELECT COUNT(*) FROM files WHERE job=jobs.id AND receipt IS NOT NULL),
 (SELECT COUNT(*) FROM files WHERE job=jobs.id AND cleaned<>0),` + canRefuseArchive

func scan(r interface{ Scan(...any) error }) (job, error) {
	var j job
	var b []byte
	var state, code string
	var cleaned int
	e := r.Scan(&j.ID, &state, &j.Backend, &j.User, &j.Bytes, &j.Total, &j.Msg, &j.Attempts, &b, &code, &j.Speed, &cleaned, &j.Created, &j.Updated, &j.CancelledAt, &j.CleaningAt)
	if e == nil {
		j.State = State(state)
		j.Error = ErrorCode(code)
		j.Cleaned = cleaned == 1
		j.Cleaning = cleaned == 2
		e = json.Unmarshal(b, &j.Source)
	}
	return j, e
}

func scanTaskRow(r interface{ Scan(...any) error }) (job, taskCounts, error) {
	var j job
	var c taskCounts
	var b []byte
	var state, code string
	var cleaned int
	e := r.Scan(&j.ID, &state, &j.Backend, &j.User, &j.Bytes, &j.Total, &j.Msg, &j.Attempts, &b, &code, &j.Speed, &cleaned, &j.Created, &j.Updated, &j.CancelledAt, &j.CleaningAt, &c.Files, &c.Archived, &c.Cleaned, &c.CanRefuse)
	if e == nil {
		j.State = State(state)
		j.Error = ErrorCode(code)
		j.Cleaned = cleaned == 1
		j.Cleaning = cleaned == 2
		e = json.Unmarshal(b, &j.Source)
	}
	return j, c, e
}

const schemaSQL = `
CREATE TABLE IF NOT EXISTS jobs(id TEXT PRIMARY KEY,seq INTEGER NOT NULL,user INTEGER NOT NULL,backend TEXT NOT NULL,source BLOB NOT NULL,key TEXT NOT NULL,msg INTEGER DEFAULT 0,state TEXT CHECK(state IN ('CONFIRM','QUEUED','RESOLVING','DOWNLOADING','RETRY_WAIT','PAUSED','FAILED','CANCELLED','STAGED','WAITING_FOR_VOLUME','ARCHIVING','COMPLETED')) NOT NULL,attempts INTEGER DEFAULT 0,due INTEGER DEFAULT 0,bytes INTEGER DEFAULT 0,total INTEGER DEFAULT 0,error TEXT NOT NULL DEFAULT '',speed INTEGER NOT NULL DEFAULT 0,cleaned INTEGER NOT NULL DEFAULT 0,created INTEGER NOT NULL DEFAULT 0,updated INTEGER NOT NULL DEFAULT 0,cancelled_at INTEGER NOT NULL DEFAULT 0,cleaning_at INTEGER NOT NULL DEFAULT 0) STRICT;
CREATE UNIQUE INDEX IF NOT EXISTS dedup ON jobs(key) WHERE state NOT IN ('CANCELLED','FAILED');
CREATE INDEX IF NOT EXISTS pending ON jobs(state,due);
CREATE INDEX IF NOT EXISTS user_seq ON jobs(user,seq DESC);
CREATE TABLE IF NOT EXISTS files(job TEXT REFERENCES jobs(id),name TEXT,sha TEXT NOT NULL,size INTEGER NOT NULL,receipt TEXT,cleaned INTEGER DEFAULT 0,PRIMARY KEY(job,name)) STRICT;
CREATE TABLE IF NOT EXISTS prefs(user INTEGER PRIMARY KEY,lang TEXT NOT NULL) STRICT;
CREATE TABLE IF NOT EXISTS meta(key TEXT PRIMARY KEY,value TEXT NOT NULL) STRICT;`

const migrateV1SQL = `
ALTER TABLE jobs ADD COLUMN error TEXT NOT NULL DEFAULT '';
ALTER TABLE jobs ADD COLUMN speed INTEGER NOT NULL DEFAULT 0;
ALTER TABLE jobs ADD COLUMN cleaned INTEGER NOT NULL DEFAULT 0;
ALTER TABLE jobs ADD COLUMN created INTEGER NOT NULL DEFAULT 0;
ALTER TABLE jobs ADD COLUMN updated INTEGER NOT NULL DEFAULT 0;
ALTER TABLE jobs ADD COLUMN cancelled_at INTEGER NOT NULL DEFAULT 0;
ALTER TABLE jobs ADD COLUMN cleaning_at INTEGER NOT NULL DEFAULT 0;
UPDATE jobs SET created=seq/1000000000,updated=seq/1000000000 WHERE created=0;
CREATE INDEX IF NOT EXISTS user_seq ON jobs(user,seq DESC);
CREATE TABLE IF NOT EXISTS prefs(user INTEGER PRIMARY KEY,lang TEXT NOT NULL) STRICT;
CREATE TABLE IF NOT EXISTS meta(key TEXT PRIMARY KEY,value TEXT NOT NULL) STRICT;`

const migrateV2SQL = `
ALTER TABLE jobs ADD COLUMN cancelled_at INTEGER NOT NULL DEFAULT 0;
ALTER TABLE jobs ADD COLUMN cleaning_at INTEGER NOT NULL DEFAULT 0;`

func openDB(path string) (queue, error) { return open(path, true) }

// openStoreDB opens the same database without requeueing work owned by a
// running bot process. It is safe for a read/write management frontend.
func openStoreDB(path string) (queue, error) { return open(path, false) }

func open(path string, recoverJobs bool) (queue, error) {
	p := filepath.ToSlash(path)
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	u := url.URL{Scheme: "file", Path: p}
	db, e := sql.Open("sqlite", u.String()+"?_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)&_pragma=synchronous(FULL)")
	q := queue{db}
	if e != nil {
		return q, e
	}
	db.SetMaxOpenConns(1)
	var id, ver, count int
	e = db.QueryRow(`SELECT (SELECT application_id FROM pragma_application_id),(SELECT user_version FROM pragma_user_version),count(*) FROM sqlite_schema`).Scan(&id, &ver, &count)
	if e != nil || !(id == 0 && ver == 0 && count == 0 || id == appID && (ver == 1 || ver == 2 || ver == schemaVersion)) {
		db.Close()
		return q, errors.New("unrecognized queue database")
	}
	var mode string
	if db.QueryRow("PRAGMA journal_mode=WAL").Scan(&mode) != nil || mode != "wal" {
		db.Close()
		return q, errors.New("WAL unavailable")
	}
	tx, e := db.Begin()
	if e != nil {
		db.Close()
		return q, e
	}
	defer tx.Rollback()
	switch {
	case id == 0 && ver == 0 && count == 0:
		if _, e = tx.Exec(schemaSQL); e != nil {
			db.Close()
			return q, e
		}
		if _, e = tx.Exec(fmt.Sprintf("PRAGMA application_id=%d;PRAGMA user_version=%d;", appID, schemaVersion)); e != nil {
			db.Close()
			return q, e
		}
	case ver == 1:
		if _, e = tx.Exec(migrateV1SQL); e != nil {
			db.Close()
			return q, e
		}
		if _, e = tx.Exec(fmt.Sprintf("PRAGMA user_version=%d;", schemaVersion)); e != nil {
			db.Close()
			return q, e
		}
	case ver == 2:
		if _, e = tx.Exec(migrateV2SQL); e != nil {
			db.Close()
			return q, e
		}
		if _, e = tx.Exec(fmt.Sprintf("PRAGMA user_version=%d;", schemaVersion)); e != nil {
			db.Close()
			return q, e
		}
	default:
		// Idempotent: ensures indexes and auxiliary tables exist.
		if _, e = tx.Exec(schemaSQL); e != nil {
			db.Close()
			return q, e
		}
	}
	if e = initArchive(tx, id == 0); e != nil {
		db.Close()
		return q, e
	}
	if recoverJobs {
		if _, e = tx.Exec(`UPDATE jobs SET state='QUEUED',speed=0,updated=unixepoch() WHERE state IN ('RESOLVING','DOWNLOADING');
 UPDATE jobs SET state='WAITING_FOR_VOLUME',due=0,speed=0,updated=unixepoch() WHERE state='ARCHIVING';
 UPDATE jobs SET cleaned=0,cleaning_at=0,updated=unixepoch() WHERE cleaned=2 AND cleaning_at<unixepoch()-60;`); e != nil {
			db.Close()
			return q, e
		}
	}
	if e = tx.Commit(); e != nil {
		db.Close()
		return q, e
	}
	return q, nil
}

func (q queue) add(user int64, backend string, s Source, confirm bool) (job, error) {
	b, e := json.Marshal(s)
	if e != nil {
		return job{}, e
	}
	key := fmt.Sprintf("%d:%s:%x", user, backend, sha256.Sum256(s.keyJSON()))
	var buf [16]byte
	_, _ = rand.Read(buf[:])
	state := StateQueued
	if confirm {
		state = StateConfirm
	}
	now := time.Now().Unix()
	_, e = q.Exec(`INSERT INTO jobs(id,seq,user,backend,source,key,state,created,updated)VALUES(?,?,?,?,?,?,?,?,?) ON CONFLICT DO NOTHING`, hex.EncodeToString(buf[:]), time.Now().UnixNano(), user, backend, b, key, string(state), now, now)
	if e != nil {
		return job{}, e
	}
	if backend != "" {
		_, _ = q.Exec(`INSERT INTO meta(key,value)VALUES('backend',?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, backend)
	}
	return scan(q.QueryRow(`SELECT `+columns+` FROM jobs WHERE key=? AND state NOT IN ('CANCELLED','FAILED')`, key))
}

func (q queue) get(id string) (job, error) {
	return scan(q.QueryRow(`SELECT `+columns+` FROM jobs WHERE id=?`, id))
}

// getOwned loads a task. user==0 is the operator view; otherwise ownership is
// enforced and a mismatch is reported as not found.
func (q queue) getOwned(ctx context.Context, user int64, id string) (job, error) {
	if user < 0 {
		return job{}, fail(CodeInvalid, invalid)
	}
	if !ident.MatchString(id) {
		return job{}, fail(CodeNotFound, sql.ErrNoRows)
	}
	query := `SELECT ` + columns + ` FROM jobs WHERE id=?`
	args := []any{id}
	if user > 0 {
		query += ` AND user=?`
		args = append(args, user)
	}
	j, e := scan(q.QueryRowContext(ctx, query, args...))
	if errors.Is(e, sql.ErrNoRows) {
		return job{}, fail(CodeNotFound, sql.ErrNoRows)
	}
	return j, e
}

func (q queue) claim(archive bool) (job, error) {
	query := `UPDATE jobs SET state='RESOLVING',error='',speed=0,updated=unixepoch() WHERE id=(SELECT id FROM jobs WHERE state IN ('QUEUED','RETRY_WAIT') AND due<=unixepoch() ORDER BY seq LIMIT 1)`
	var args []any
	if archive {
		// Keep the last reason until completion so unchanged retries do not edit the same Bot message.
		query = `UPDATE jobs SET state='ARCHIVING',speed=0,updated=unixepoch() WHERE id=(SELECT id FROM jobs WHERE state IN ('STAGED','WAITING_FOR_VOLUME') AND due<=unixepoch() AND error<>'archive_refused' AND NOT EXISTS(SELECT 1 FROM archive_holds WHERE job=jobs.id)
			AND NOT EXISTS(SELECT 1 FROM archive_requests WHERE target=jobs.backend AND
				(state IN ('awaiting_web','awaiting_telegram') OR (state='approved' AND write_after_ms>?)))
			ORDER BY due,seq LIMIT 1)`
		args = []any{time.Now().UnixMilli()}
	}
	return scan(q.QueryRow(query+" RETURNING "+columns, args...))
}

func (q queue) controlTask(ctx context.Context, user int64, id string, action TaskAction) (job, error) {
	if user < 0 {
		return job{}, fail(CodeInvalid, invalid)
	}
	if _, e := q.getOwned(ctx, user, id); e != nil {
		return job{}, e
	}
	var r sql.Result
	var e error
	switch action {
	case ActionConfirm:
		r, e = q.ExecContext(ctx, `UPDATE jobs SET state='QUEUED',error='',cleaned=0,speed=0,cancelled_at=0,updated=unixepoch() WHERE id=? AND state='CONFIRM'`, id)
	case ActionPause:
		r, e = q.ExecContext(ctx, `UPDATE jobs SET state='PAUSED',speed=0,updated=unixepoch() WHERE id=? AND state IN ('QUEUED','RESOLVING','DOWNLOADING','RETRY_WAIT')`, id)
	case ActionResume:
		r, e = q.ExecContext(ctx, `UPDATE jobs SET state='QUEUED',due=0,error='',cleaned=0,speed=0,cancelled_at=0,updated=unixepoch() WHERE id=? AND state='PAUSED'`, id)
	case ActionCancel:
		r, e = q.ExecContext(ctx, `UPDATE jobs SET state='CANCELLED',speed=0,cancelled_at=unixepoch(),updated=unixepoch() WHERE id=? AND state IN ('QUEUED','PAUSED','RETRY_WAIT','CONFIRM','RESOLVING','DOWNLOADING')`, id)
	case ActionRetry:
		r, e = q.ExecContext(ctx, `UPDATE jobs SET state='QUEUED',attempts=0,due=0,error='',cleaned=0,speed=0,cancelled_at=0,updated=unixepoch()
 WHERE id=? AND state IN ('FAILED','CANCELLED') AND cleaned<>2
 AND NOT EXISTS(SELECT 1 FROM files WHERE job=jobs.id)
 AND NOT EXISTS(SELECT 1 FROM jobs AS other WHERE other.key=jobs.key AND other.id<>jobs.id AND other.state NOT IN ('FAILED','CANCELLED'))`, id)
	case ActionRefuse:
		if user != 0 {
			return job{}, fail(CodeUnauthorized, errUnauthorized)
		}
		if e = q.refuseArchive(ctx, id); e != nil {
			return job{}, e
		}
		return q.getOwned(ctx, user, id)
	case ActionArchive:
		r, e = q.ExecContext(ctx, `UPDATE jobs SET due=0,updated=unixepoch(),
			error=CASE WHEN error='archive_refused' THEN '' ELSE error END
			WHERE id=? AND state IN ('STAGED','WAITING_FOR_VOLUME') AND (error<>'archive_refused' OR ?=0)
			AND NOT EXISTS(SELECT 1 FROM archive_holds WHERE job=jobs.id)`, id, user)
	default:
		return job{}, fail(CodeInvalid, invalid)
	}
	if e != nil {
		return job{}, e
	}
	if n, err := r.RowsAffected(); err != nil {
		return job{}, err
	} else if n != 1 {
		return job{}, fail(CodeConflict, errConflict)
	}
	return q.getOwned(ctx, user, id)
}

// control is kept for existing callers and tests.
func (q queue) control(user int64, id, action string) error {
	_, e := q.controlTask(context.Background(), user, id, TaskAction(action))
	return e
}

func changed(r sql.Result, e error) error {
	if e != nil {
		return e
	}
	n, e := r.RowsAffected()
	if e != nil || n != 1 {
		return fail(CodeConflict, errConflict)
	}
	return nil
}

func (q queue) stage(j job, files []file) error {
	if len(files) == 0 {
		return invalid
	}
	tx, e := q.Begin()
	if e != nil {
		return e
	}
	defer tx.Rollback()
	var size int64
	for _, f := range files {
		if _, e = tx.Exec(`INSERT INTO files(job,name,sha,size)VALUES(?,?,?,?)`, j.ID, f.Name, f.SHA, f.Size); e != nil {
			return e
		}
		size += f.Size
	}
	if e = changed(tx.Exec(`UPDATE jobs SET state='STAGED',bytes=?,total=?,due=0,error='',speed=0,updated=unixepoch() WHERE id=? AND state='DOWNLOADING'`, size, size, j.ID)); e != nil {
		return e
	}
	return tx.Commit()
}

func (q queue) list(ctx context.Context, f TaskFilter) ([]job, []taskCounts, error) {
	var where []string
	var args []any
	if f.User > 0 {
		where = append(where, "user=?")
		args = append(args, f.User)
	}
	if f.HideHeld {
		where = append(where, "NOT EXISTS(SELECT 1 FROM archive_holds WHERE job=jobs.id)")
	}
	if len(f.States) > 0 {
		ph := make([]string, len(f.States))
		for i, s := range f.States {
			ph[i] = "?"
			args = append(args, string(s))
		}
		where = append(where, "state IN ("+strings.Join(ph, ",")+")")
	}
	limit := f.Limit
	if limit <= 0 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}
	offset := f.Offset
	if offset < 0 {
		offset = 0
	}
	query := `SELECT ` + taskColumns + ` FROM jobs`
	if len(where) > 0 {
		query += ` WHERE ` + strings.Join(where, " AND ")
	}
	query += ` ORDER BY seq DESC LIMIT ? OFFSET ?`
	args = append(args, limit, offset)
	rows, e := q.QueryContext(ctx, query, args...)
	if e != nil {
		return nil, nil, e
	}
	defer rows.Close()
	var jobs []job
	var counts []taskCounts
	for rows.Next() {
		j, c, e := scanTaskRow(rows)
		if e != nil {
			return nil, nil, e
		}
		jobs = append(jobs, j)
		counts = append(counts, c)
	}
	return jobs, counts, rows.Err()
}

func (q queue) files(ctx context.Context, id string) ([]TaskFile, error) {
	rows, e := q.QueryContext(ctx, `SELECT name,sha,size,receipt IS NOT NULL,cleaned FROM files WHERE job=? ORDER BY name`, id)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	var out []TaskFile
	for rows.Next() {
		var f TaskFile
		var archived, cleaned int
		if e = rows.Scan(&f.Name, &f.SHA256, &f.Size, &archived, &cleaned); e != nil {
			return nil, e
		}
		f.Archived = archived != 0
		f.Cleaned = cleaned != 0
		out = append(out, f)
	}
	return out, rows.Err()
}

func (q queue) cleanable(ctx context.Context, user int64, id string) (job, error) {
	j, e := q.getOwned(ctx, user, id)
	if e != nil {
		return job{}, e
	}
	if j.State != StateFailed && j.State != StateCancelled || j.Cleaning {
		return job{}, fail(CodeConflict, errConflict)
	}
	return j, nil
}

func (q queue) reserveClean(ctx context.Context, id string) error {
	r, e := q.ExecContext(ctx, `UPDATE jobs SET cleaned=2,cleaning_at=unixepoch(),updated=unixepoch() WHERE id=? AND state IN ('FAILED','CANCELLED') AND cleaned<>2`, id)
	if e != nil {
		return e
	}
	if n, err := r.RowsAffected(); err != nil {
		return err
	} else if n != 1 {
		return fail(CodeConflict, errConflict)
	}
	return nil
}

func (q queue) releaseClean(ctx context.Context, id string) {
	_, _ = q.ExecContext(ctx, `UPDATE jobs SET cleaned=0,cleaning_at=0,updated=unixepoch() WHERE id=? AND cleaned=2`, id)
}

func (q queue) markCleaned(ctx context.Context, id string) error {
	r, e := q.ExecContext(ctx, `UPDATE jobs SET cleaned=1,cleaning_at=0,bytes=0,speed=0,updated=unixepoch() WHERE id=? AND state IN ('FAILED','CANCELLED') AND cleaned=2`, id)
	if e != nil {
		return e
	}
	if n, err := r.RowsAffected(); err != nil {
		return err
	} else if n != 1 {
		return fail(CodeConflict, errConflict)
	}
	return nil
}

func (q queue) stateOf(ctx context.Context, id string) (State, error) {
	var state string
	e := q.QueryRowContext(ctx, `SELECT state FROM jobs WHERE id=?`, id).Scan(&state)
	return State(state), e
}

func (q queue) prefLang(ctx context.Context, user int64) (Lang, bool) {
	var s string
	if q.QueryRowContext(ctx, `SELECT lang FROM prefs WHERE user=?`, user).Scan(&s) != nil {
		return LangEN, false
	}
	l, ok := ParseLanguage(s)
	return l, ok
}

func (q queue) setLang(ctx context.Context, user int64, l Lang) error {
	_, e := q.ExecContext(ctx, `INSERT INTO prefs(user,lang)VALUES(?,?) ON CONFLICT(user) DO UPDATE SET lang=excluded.lang`, user, string(l))
	return e
}

func (q queue) rememberLang(ctx context.Context, user int64, l Lang) error {
	_, e := q.ExecContext(ctx, `INSERT INTO prefs(user,lang)VALUES(?,?) ON CONFLICT(user) DO NOTHING`, user, string(l))
	return e
}

func (q queue) meta(ctx context.Context, key string) (string, bool) {
	var v string
	if q.QueryRowContext(ctx, `SELECT value FROM meta WHERE key=?`, key).Scan(&v) != nil {
		return "", false
	}
	return v, true
}
