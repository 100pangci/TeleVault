package vault

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"github.com/go-telegram/bot"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"televault/internal/proxy"
	"televault/internal/storage"
	"time"
)

type service struct {
	plans                stagePlans
	eventsLog            *eventStore
	storageChanged       chan<- struct{}
	archiveMu            sync.RWMutex      // exclude target edits during decisions and writes
	promptMu             sync.Mutex        // serialize archive prompt delivery, handoff and cleanup
	archivePreviewText   map[string]string // guarded by promptMu
	archiveRunText       map[string]string // guarded by promptMu
	archiveRunSendAfter  time.Time         // guarded by promptMu
	archiveEditNotBefore map[int]time.Time // guarded by promptMu
	messageMu            sync.Mutex        // serialize task-card edits
	progress             atomic.Pointer[archiveProgress]
	probeTarget          func(storage.Target) (storage.Status, error)
	Config
	q        queue
	api      *proxy.Client
	http     *http.Client
	bot      *bot.Bot
	username string
	online   atomic.Bool
	mu       sync.Mutex
	current  string
	stop     context.CancelFunc
}

func (s *service) interrupt(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stop != nil && (id == "" || id == s.current) {
		s.stop()
	}
}
func (s *service) offline() { s.online.Store(false); s.interrupt(""); s.http.CloseIdleConnections() }
func (s *service) health(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	// Check verifies the selected profile, routing rules and a SOCKS5 CONNECT
	// to Telegram, so the bot cannot silently use a direct or alternate route.
	if e := s.api.Check(ctx, s.Socks); e != nil {
		return e
	}
	s.http.CloseIdleConnections()
	return probe(ctx, s.http)
}
func (s *service) monitor(ctx context.Context) {
	for ctx.Err() == nil {
		if s.health(ctx) != nil {
			if s.online.Load() {
				s.eventsLog.emit("proxy_offline", "")
			} else {
				s.eventsLog.limited("proxy_offline", "")
			}
			s.offline()
		} else {
			if !s.online.Swap(true) {
				s.eventsLog.emit("proxy_online", "")
			}
		}
		wait(ctx, 15*time.Second)
	}
}
func wait(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}
func usage(dir string) (int64, error) {
	var n int64
	e := filepath.WalkDir(dir, func(path string, d fs.DirEntry, e error) error {
		if e != nil {
			return e
		}
		if d.IsDir() {
			return nil
		}
		if !d.Type().IsRegular() {
			return invalid
		}
		info, e := d.Info()
		if e == nil {
			n += info.Size()
		}
		return e
	})
	return n, e
}

var capacity = errors.New("staging quota")

func (c Config) room(need int64) bool {
	n, e := usage(c.Stage)
	if e != nil {
		return false
	}
	avail, e := free(c.Stage)
	return e == nil && n < c.MaxBytes && avail > c.ReserveBytes && need <= c.MaxBytes-n && need <= avail-c.ReserveBytes
}
func digest(path string) (file, error) {
	f, e := os.OpenFile(path, os.O_RDWR, 0)
	if e != nil {
		return file{}, e
	}
	defer f.Close()
	h := sha256.New()
	n, e := io.Copy(h, f)
	if e != nil {
		return file{}, e
	}
	if e = f.Sync(); e != nil {
		return file{}, e
	}
	return file{filepath.Base(path), hex.EncodeToString(h.Sum(nil)), n}, nil
}
func (s *service) process(ctx context.Context, j job) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if !s.room(0) {
		return capacity
	}
	p, e := s.resolve(ctx, j)
	if e != nil {
		return e
	}
	var total int64
	unknown := false
	for _, it := range p.Messages {
		if it.Size < 0 {
			return invalid
		}
		if it.Size > s.MaxBytes || it.Size > s.MaxBytes-total {
			return errTooLarge
		}
		unknown = unknown || it.Size == 0
		total += it.Size
	}
	dir := filepath.Join(s.Stage, j.ID)
	if e = os.MkdirAll(dir, 0700); e != nil {
		return e
	}
	n, e := usage(dir)
	if e != nil {
		return e
	}
	if !s.room(max(0, total-n)) {
		return capacity
	}
	if unknown {
		total = 0
	}
	if e = changed(s.q.Exec(`UPDATE jobs SET state='DOWNLOADING',total=?,bytes=?,speed=0,error='',updated=unixepoch() WHERE id=? AND state='RESOLVING'`, total, n, j.ID)); e != nil {
		return e
	}
	run, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- s.download(run, j, p) }()
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	prev := n
	lastSample := time.Now()
	lastNotify := time.Now()
loop:
	for {
		select {
		case e = <-done:
			break loop
		case <-tick.C:
			// Cross-process pause/cancel: the management frontend may update
			// the database without access to this process's cancel function.
			if state, err := s.q.stateOf(ctx, j.ID); err == nil && state != StateDownloading {
				cancel()
				<-done
				return errStateChanged
			}
			cur, err := usage(dir)
			if err != nil || !s.room(0) {
				cancel()
				<-done
				if err != nil {
					return err
				}
				return capacity
			}
			elapsed := time.Since(lastSample).Seconds()
			var speed int64
			if elapsed > 0 && cur >= prev {
				speed = int64(float64(cur-prev) / elapsed)
			}
			_, _ = s.q.Exec(`UPDATE jobs SET bytes=?,speed=?,updated=unixepoch() WHERE id=? AND state='DOWNLOADING'`, cur, speed, j.ID)
			prev, lastSample = cur, time.Now()
			if time.Since(lastNotify) >= 10*time.Second {
				s.notify(ctx, j)
				lastNotify = time.Now()
			}
		}
	}
	if e != nil {
		return e
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	names, e := validateFiles(dir, p)
	if e != nil {
		return e
	}
	var files []file
	for _, name := range names {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		f, err := digest(filepath.Join(dir, name))
		if err != nil {
			return err
		}
		files = append(files, f)
	}
	d, e := os.Open(dir)
	if e != nil {
		return e
	}
	defer d.Close()
	if e = d.Sync(); e != nil {
		return e
	}
	return s.q.stage(j, files)
}

func failure(j job, e error, interrupted bool) (State, int, int64, ErrorCode) {
	state, attempts, delay := StateRetryWait, j.Attempts+1, int64(10<<min(j.Attempts, 6))
	code := ErrorCodeOf(e)
	switch {
	case interrupted:
		return StateQueued, j.Attempts, 0, ""
	case errors.Is(e, capacity):
		return StateRetryWait, j.Attempts, 60, CodeCapacity
	case errors.Is(e, errTooLarge):
		return StateFailed, j.Attempts, 0, CodeTooLarge
	case errors.Is(e, invalid), errors.Is(e, errForward), errors.Is(e, errUnauthorized):
		return StateFailed, j.Attempts, 0, code
	case errors.Is(e, errConflict), errors.Is(e, errStateChanged):
		return StateQueued, j.Attempts, 0, ""
	case attempts >= 6:
		return StateFailed, attempts, 0, CodeRetryLimit
	}
	if code == CodeInternal {
		code = CodeDownload
	}
	return state, attempts, delay, code
}

func (s *service) downloads(ctx context.Context) {
	for ctx.Err() == nil {
		if !s.online.Load() {
			wait(ctx, time.Second)
			continue
		}
		j, e := s.q.claim(false)
		if e != nil {
			if !errors.Is(e, sql.ErrNoRows) {
				slog.Error("queue read failed")
			}
			wait(ctx, time.Second)
			continue
		}
		run, cancel := context.WithCancel(ctx)
		s.mu.Lock()
		s.current = j.ID
		s.stop = cancel
		s.mu.Unlock()
		fresh, err := s.q.get(j.ID)
		if err != nil || fresh.State != StateResolving || !s.online.Load() {
			cancel()
		}
		s.eventsLog.limited("download_start", j.ID)
		e = s.process(run, j)
		interrupted := run.Err() != nil || errors.Is(e, errStateChanged)
		cancel()
		s.mu.Lock()
		s.stop = nil
		s.current = ""
		s.mu.Unlock()
		if e == nil {
			s.eventsLog.emit("download_complete", j.ID)
		}
		if e != nil {
			state, attempts, delay, code := failure(j, e, interrupted)
			if state == StateFailed {
				s.eventsLog.emit("download_error", j.ID)
			} else if state == StateRetryWait {
				s.eventsLog.limited("download_retry", j.ID)
			}
			if _, err = s.q.Exec(`UPDATE jobs SET state=?,attempts=?,due=unixepoch()+?,error=?,speed=0,updated=unixepoch() WHERE id=? AND state IN ('RESOLVING','DOWNLOADING')`, string(state), attempts, delay, string(code), j.ID); err != nil {
				slog.Error("task transition failed")
			}
		}
		s.notify(ctx, j)
	}
}
func (s *service) archive(ctx context.Context, j job) error {
	for ctx.Err() == nil {
		var f file
		e := s.q.QueryRow(`SELECT name,sha,size FROM files WHERE job=? AND receipt IS NULL LIMIT 1`, j.ID).Scan(&f.Name, &f.SHA, &f.Size)
		if errors.Is(e, sql.ErrNoRows) {
			return changed(s.q.Exec(`UPDATE jobs SET state='COMPLETED',error='',speed=0,updated=unixepoch() WHERE id=? AND state='ARCHIVING' AND EXISTS(SELECT 1 FROM files WHERE job=jobs.id) AND NOT EXISTS(SELECT 1 FROM files WHERE job=jobs.id AND receipt IS NULL)`, j.ID))
		}
		if e != nil {
			return e
		}
		request := storage.Request{Task: j.ID, Name: f.Name, Backend: j.Backend, Size: f.Size, SHA256: f.SHA}
		if e = s.commitFile(ctx, request); e != nil {
			return e
		}
	}
	return ctx.Err()
}

// Pin the task directory during cleanup; never follow a replaced path outside staging.
func removeCommitted(root *os.Root, id string, f file) error {
	d, err := root.Lstat(id)
	if err != nil {
		return err
	}
	if !d.IsDir() {
		return invalid
	}
	task, err := root.OpenRoot(id)
	if err != nil {
		return err
	}
	defer task.Close()
	pinned, err := task.Stat(".")
	if err != nil || !os.SameFile(d, pinned) {
		return invalid
	}
	before, err := task.Lstat(f.Name)
	if err != nil {
		return err
	}
	if !before.Mode().IsRegular() || before.Size() != f.Size {
		return invalid
	}
	in, err := task.Open(f.Name)
	if err != nil {
		return err
	}
	defer in.Close()
	info, err := in.Stat()
	if err != nil || !os.SameFile(before, info) {
		return invalid
	}
	h := sha256.New()
	n, err := io.Copy(h, in)
	if err != nil || n != f.Size || hex.EncodeToString(h.Sum(nil)) != f.SHA {
		return invalid
	}
	after, err := task.Lstat(f.Name)
	if err != nil || !os.SameFile(info, after) {
		return invalid
	}
	return task.Remove(f.Name)
}

func (s *service) cleanup() error {
	var id string
	var f file
	e := s.q.QueryRow(`SELECT files.job,files.name,files.sha,files.size FROM files JOIN jobs ON files.job=jobs.id WHERE jobs.state='COMPLETED' AND files.receipt IS NOT NULL AND files.cleaned=0 LIMIT 1`).Scan(&id, &f.Name, &f.SHA, &f.Size)
	if e != nil {
		return e
	}
	if !ident.MatchString(id) || filepath.Base(f.Name) != f.Name || !filepath.IsLocal(f.Name) {
		return invalid
	}
	root, e := os.OpenRoot(s.Stage)
	if e != nil {
		return e
	}
	defer root.Close()
	if e = removeCommitted(root, id, f); e != nil && !os.IsNotExist(e) {
		return e
	}
	_, e = s.q.Exec(`UPDATE files SET cleaned=1 WHERE job=? AND name=?`, id, f.Name)
	if e == nil {
		_ = root.Remove(id)
		_ = os.Remove(filepath.Join(s.Data, id+".json"))
		_, _ = s.q.Exec(`UPDATE jobs SET cleaned=1,updated=unixepoch() WHERE id=? AND NOT EXISTS(SELECT 1 FROM files WHERE job=? AND cleaned=0)`, id, id)
	}
	return e
}
func (s *service) archives(ctx context.Context) {
	for ctx.Err() == nil {
		if e := s.cleanup(); e == nil {
			continue
		} else if !errors.Is(e, sql.ErrNoRows) {
			slog.Warn("staged file retained")
		}
		j, e := s.q.claim(true)
		if e != nil {
			// Wake at the next grant deadline without blocking other targets.
			delay := 3 * time.Second
			var until int64
			if errors.Is(e, sql.ErrNoRows) && s.q.QueryRowContext(ctx, `SELECT COALESCE(min(write_after_ms),0) FROM archive_requests WHERE state='approved' AND write_after_ms>?`, time.Now().UnixMilli()).Scan(&until) == nil && until > 0 {
				delay = min(delay, time.Until(time.UnixMilli(until)))
			}
			wait(ctx, delay)
			continue
		}
		s.archiveJob(ctx, j)
	}
}

// Persist the archive wait reason without changing the existing task state
// or retry schedule. Notify only when the reason changes or archiving succeeds.
func (s *service) archiveJob(ctx context.Context, j job) {
	if j.Error == "" {
		s.eventsLog.limited("archive_start", j.ID)
	}
	if e := s.archive(ctx, j); e != nil && ctx.Err() == nil {
		if errors.Is(e, errArchiveGrace) {
			// The write gate caught a job already claimed when approval arrived.
			_, _ = s.q.Exec(`UPDATE jobs SET state='STAGED',due=0,error='',speed=0,updated=unixepoch() WHERE id=? AND state='ARCHIVING'`, j.ID)
			return
		}
		code := ErrorCodeOf(e)
		if code == CodeInternal || code == CodeInvalid {
			code = CodeStorage
		}
		_, _ = s.q.Exec(`UPDATE jobs SET state='WAITING_FOR_VOLUME',due=unixepoch()+10,error=?,speed=0,updated=unixepoch() WHERE id=? AND state='ARCHIVING'`, string(code), j.ID)
		if code == j.Error {
			return
		}
		if code == "confirm" || code == "declined" {
			s.eventsLog.emit("archive_wait", j.ID)
		} else {
			s.eventsLog.limited("archive_error", j.ID)
		}
	} else if e == nil {
		s.eventsLog.emit("archive_complete", j.ID)
	}
	s.notify(ctx, j)
}
