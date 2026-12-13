package vault

import (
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
type job struct {
	ID, State, Backend string
	User, Bytes, Total int64
	Msg, Attempts      int
	Source             Source
}
type file struct {
	Name, SHA string
	Size      int64
}

const columns = "id,state,backend,user,bytes,total,msg,attempts,source"

func scan(r interface{ Scan(...any) error }) (job, error) {
	var j job
	var b []byte
	e := r.Scan(&j.ID, &j.State, &j.Backend, &j.User, &j.Bytes, &j.Total, &j.Msg, &j.Attempts, &b)
	if e == nil {
		e = json.Unmarshal(b, &j.Source)
	}
	return j, e
}
func openDB(path string) (queue, error) {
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
	if e != nil || !(id == 0 && ver == 0 && count == 0 || id == 1414941780 && ver == 1) {
		db.Close()
		return q, errors.New("unrecognized queue database")
	}
	var mode string
	if db.QueryRow("PRAGMA journal_mode=WAL").Scan(&mode) != nil || mode != "wal" {
		db.Close()
		return q, errors.New("WAL unavailable")
	}
	_, e = db.Exec(`BEGIN IMMEDIATE;
 CREATE TABLE IF NOT EXISTS jobs(id TEXT PRIMARY KEY,seq INTEGER NOT NULL,user INTEGER NOT NULL,backend TEXT NOT NULL,source BLOB NOT NULL,key TEXT NOT NULL,msg INTEGER DEFAULT 0,state TEXT CHECK(state IN ('CONFIRM','QUEUED','RESOLVING','DOWNLOADING','RETRY_WAIT','PAUSED','FAILED','CANCELLED','STAGED','WAITING_FOR_VOLUME','ARCHIVING','COMPLETED')) NOT NULL,attempts INTEGER DEFAULT 0,due INTEGER DEFAULT 0,bytes INTEGER DEFAULT 0,total INTEGER DEFAULT 0) STRICT;
 CREATE UNIQUE INDEX IF NOT EXISTS dedup ON jobs(key) WHERE state NOT IN ('CANCELLED','FAILED');
 CREATE INDEX IF NOT EXISTS pending ON jobs(state,due);
 CREATE TABLE IF NOT EXISTS files(job TEXT REFERENCES jobs(id),name TEXT,sha TEXT NOT NULL,size INTEGER NOT NULL,receipt TEXT,cleaned INTEGER DEFAULT 0,PRIMARY KEY(job,name)) STRICT;
 PRAGMA application_id=1414941780;PRAGMA user_version=1;
 UPDATE jobs SET state='QUEUED' WHERE state IN ('RESOLVING','DOWNLOADING');
 UPDATE jobs SET state='WAITING_FOR_VOLUME',due=0 WHERE state='ARCHIVING';COMMIT;`)
	if e != nil {
		db.Close()
	}
	return q, e
}
func (q queue) add(user int64, backend string, s Source, confirm bool) (job, error) {
	b, e := json.Marshal(s)
	if e != nil {
		return job{}, e
	}
	key := fmt.Sprintf("%d:%s:%x", user, backend, sha256.Sum256(b))
	var buf [16]byte
	rand.Read(buf[:])
	state := "QUEUED"
	if confirm {
		state = "CONFIRM"
	}
	_, e = q.Exec(`INSERT INTO jobs(id,seq,user,backend,source,key,state)VALUES(?,?,?,?,?,?,?) ON CONFLICT DO NOTHING`, hex.EncodeToString(buf[:]), time.Now().UnixNano(), user, backend, b, key, state)
	if e != nil {
		return job{}, e
	}
	return scan(q.QueryRow(`SELECT `+columns+` FROM jobs WHERE key=? AND state NOT IN ('CANCELLED','FAILED')`, key))
}
func (q queue) get(id string) (job, error) {
	return scan(q.QueryRow(`SELECT `+columns+` FROM jobs WHERE id=?`, id))
}
func (q queue) claim(archive bool) (job, error) {
	query := `UPDATE jobs SET state='RESOLVING' WHERE id=(SELECT id FROM jobs WHERE state IN ('QUEUED','RETRY_WAIT') AND due<=unixepoch() ORDER BY seq LIMIT 1)`
	if archive {
		query = `UPDATE jobs SET state='ARCHIVING' WHERE id=(SELECT id FROM jobs WHERE state IN ('STAGED','WAITING_FOR_VOLUME') AND due<=unixepoch() ORDER BY due,seq LIMIT 1)`
	}
	return scan(q.QueryRow(query + " RETURNING " + columns))
}
func (q queue) control(user int64, id, action string) error {
	sqlText := map[string]string{"confirm": "state='QUEUED' WHERE state='CONFIRM'", "pause": "state='PAUSED' WHERE state IN ('QUEUED','RESOLVING','DOWNLOADING','RETRY_WAIT')", "resume": "state='QUEUED',due=0 WHERE state='PAUSED'", "cancel": "state='CANCELLED' WHERE state IN ('QUEUED','PAUSED','RETRY_WAIT','CONFIRM','RESOLVING','DOWNLOADING')"}[action]
	if sqlText == "" {
		return invalid
	}
	r, e := q.Exec(`UPDATE jobs SET `+sqlText+` AND user=? AND id=?`, user, id)
	return changed(r, e)
}
func changed(r sql.Result, e error) error {
	if e != nil {
		return e
	}
	n, e := r.RowsAffected()
	if e != nil || n != 1 {
		return errors.New("state conflict")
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
	if e = changed(tx.Exec(`UPDATE jobs SET state='STAGED',bytes=?,total=?,due=0 WHERE id=? AND state='DOWNLOADING'`, size, size, j.ID)); e != nil {
		return e
	}
	return tx.Commit()
}
func (q queue) pending(user int64) (string, error) {
	rows, e := q.Query(`SELECT id,state,bytes FROM jobs WHERE user=? ORDER BY seq DESC LIMIT 20`, user)
	if e != nil {
		return "", e
	}
	defer rows.Close()
	var b strings.Builder
	for rows.Next() {
		var id, state string
		var n int64
		if e = rows.Scan(&id, &state, &n); e != nil {
			return "", e
		}
		fmt.Fprintf(&b, "%s %s %.1f MiB\n", id, state, float64(n)/(1<<20))
	}
	return b.String(), rows.Err()
}
