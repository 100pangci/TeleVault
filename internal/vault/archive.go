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
	"time"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
	"televault/internal/storage"
)

func initArchive(tx *sql.Tx, fresh bool) error {
	_, err := tx.Exec(`CREATE TABLE IF NOT EXISTS archive_requests(target TEXT PRIMARY KEY,id TEXT UNIQUE NOT NULL,identity TEXT NOT NULL,manifest TEXT NOT NULL,state TEXT NOT NULL,notified INTEGER NOT NULL DEFAULT 0) STRICT;
-- Keep message handles independently of the request so replacement,
-- completion, target changes and restarts cannot strand interactive prompts.
CREATE TABLE IF NOT EXISTS archive_prompt_messages(request TEXT NOT NULL,bot INTEGER NOT NULL,chat INTEGER NOT NULL,msg INTEGER NOT NULL,due INTEGER NOT NULL DEFAULT 0,PRIMARY KEY(bot,chat,msg)) STRICT;`)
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
			if _, e = tx.Exec(`DELETE FROM archive_requests WHERE target=?`, t.Name); e != nil {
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
	c, e := s.request(t.Name)
	if e != nil && !errors.Is(e, sql.ErrNoRows) {
		return e
	}
	if st.Identity == "" || len(b) == 0 || !enough(t, st, b.size()) {
		return errStorage
	}
	if c.identity == st.Identity && c.State == "declined" {
		return errArchiveDeclined
	}
	hash := b.hash()
	if c.identity != st.Identity || c.manifest != hash {
		c = confirmation{ID: rand.Text(), Target: t.Name, State: "pending"}
		if _, e = s.q.Exec(`INSERT OR REPLACE INTO archive_requests(target,id,identity,manifest,state) VALUES(?,?,?,?,'pending')`, t.Name, c.ID, st.Identity, hash); e != nil {
			return e
		}
	}
	if c.State == "approved" {
		return nil
	}
	if !c.notified && s.online.Load() && s.bot != nil && s.Owner > 0 {
		c.Path, c.Count, c.Bytes, c.Free = t.Path, len(b), b.size(), st.Free
		s.sendRequest(ctx, c)
	}
	return errAwaitingConfirmation
}
func (s *service) sendRequest(ctx context.Context, c confirmation) {
	msg, yes, no := "Archive to %s?\n%d files · %s · %s free", "Write now", "Not now"
	switch s.userLang(ctx, s.Owner) {
	case LangHans:
		msg, yes, no = "归档到 %s？\n%d 个文件 · 共 %s · 可用 %s", "确认写入", "暂不写入"
	case LangHant:
		msg, yes, no = "歸檔到 %s？\n%d 個檔案 · 共 %s · 可用 %s", "確認寫入", "暫不寫入"
	}
	keys := []models.InlineKeyboardButton{{Text: yes, CallbackData: "storage_confirm " + c.ID}, {Text: no, CallbackData: "storage_decline " + c.ID}}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	// Reserve the notification before external I/O. A crash cannot replay it.
	if changed(s.q.Exec(`UPDATE archive_requests SET notified=1 WHERE id=? AND notified=0 AND state='pending'`, c.ID)) != nil {
		return
	}
	m, e := s.bot.SendMessage(ctx, &bot.SendMessageParams{ChatID: s.Owner, Text: fmt.Sprintf(msg, c.Path, c.Count, formatBytes(c.Bytes), formatBytes(c.Free)), ReplyMarkup: &models.InlineKeyboardMarkup{InlineKeyboard: [][]models.InlineKeyboardButton{keys}}})
	if e != nil {
		_, _ = s.q.Exec(`UPDATE archive_requests SET notified=0 WHERE id=?`, c.ID)
		return
	}
	if m != nil && m.ID > 0 {
		s.recordArchivePrompt(c.ID, s.bot.ID(), s.Owner, m.ID)
	}
}
func (s *service) decide(ctx context.Context, op, id string) error {
	s.archiveMu.RLock()
	defer s.archiveMu.RUnlock()
	var name string
	if s.q.QueryRowContext(ctx, `SELECT target FROM archive_requests WHERE id=?`, id).Scan(&name) != nil {
		return invalid
	}
	c, e := s.request(name)
	if e != nil || c.ID != id {
		return invalid
	}
	stmt := `UPDATE archive_requests SET state='declined' WHERE id=? AND state='pending'`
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
		stmt = `UPDATE archive_requests SET state='approved' WHERE id=? AND state='pending'`
	case "storage_decline":
	case "storage_retry":
		stmt = `DELETE FROM archive_requests WHERE id=? AND state='declined'`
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
	if _, e = tx.Exec(`UPDATE jobs SET due=0 WHERE backend=? AND state='WAITING_FOR_VOLUME'`, name); e != nil {
		return e
	}
	return tx.Commit()
}
func (s *service) commitFile(ctx context.Context, r storage.Request) error {
	s.archiveMu.RLock()
	defer s.archiveMu.RUnlock()
	t, e := s.target(r.Backend)
	if e != nil {
		return e
	}
	st := s.probe(t)
	if !enough(t, st, r.Size) {
		// Invalidate on an observed detach even on kernels that recycle mount
		// IDs. A transient probe failure must not undo an explicit refusal.
		if t.Strategy == storage.StrategyMountConfirm {
			if _, e = s.q.Exec(`DELETE FROM archive_requests WHERE target=? AND identity<>? AND (state<>'declined' OR ?<>'')`, t.Name, st.Identity, st.Identity); e != nil {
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
	progress := &archiveProgress{Target: t.Name, Name: r.Name, Size: r.Size}
	s.progress.Store(progress)
	defer s.progress.Store(nil)
	receipt, e := storage.ArchiveProgress(ctx, s.Stage, s.Data, t, identity, r, progress.copied.Store)
	if e != nil || !storage.MatchesReceipt(receipt, r) {
		return errStorage
	}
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
			e = changed(tx.Exec(`DELETE FROM archive_requests WHERE target=? AND identity=? AND manifest=? AND state='approved'`, t.Name, identity, old))
		} else {
			e = changed(tx.Exec(`UPDATE archive_requests SET manifest=? WHERE target=? AND identity=? AND manifest=? AND state='approved'`, b.hash(), t.Name, identity, old))
		}
		if e != nil {
			return e
		}
	}
	return tx.Commit()
}
