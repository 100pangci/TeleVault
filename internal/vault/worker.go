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
	if e := s.api.Health(ctx); e != nil {
		return e
	}
	s.http.CloseIdleConnections()
	return probe(ctx, s.http)
}
func (s *service) monitor(ctx context.Context) {
	for ctx.Err() == nil {
		if s.health(ctx) != nil {
			s.offline()
		} else {
			s.online.Store(true)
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
		if it.Size < 0 || it.Size > s.MaxBytes-total {
			return capacity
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
	if e = changed(s.q.Exec(`UPDATE jobs SET state='DOWNLOADING',total=? WHERE id=? AND state='RESOLVING'`, total, j.ID)); e != nil {
		return e
	}
	run, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- s.download(run, j, p) }()
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	last := time.Now()
	prev := n
loop:
	for {
		select {
		case e = <-done:
			break loop
		case <-tick.C:
			n, err := usage(dir)
			if err != nil || !s.room(0) {
				cancel()
				<-done
				return capacity
			}
			_, _ = s.q.Exec("UPDATE jobs SET bytes=? WHERE id=?", n, j.ID)
			if time.Since(last) >= 10*time.Second {
				j.Bytes = n
				j.Total = total
				s.notify(ctx, j, int64(float64(max(0, n-prev))/time.Since(last).Seconds()))
				prev = n
				last = time.Now()
			}
		}
	}
	if e != nil {
		return e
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
		if err != nil || fresh.State != "RESOLVING" || !s.online.Load() {
			cancel()
		}
		e = s.process(run, j)
		interrupted := run.Err() != nil
		cancel()
		s.mu.Lock()
		s.stop = nil
		s.current = ""
		s.mu.Unlock()
		if e != nil {
			state, attempts, delay := "RETRY_WAIT", j.Attempts+1, 10<<min(j.Attempts, 6)
			switch {
			case interrupted:
				state, attempts, delay = "QUEUED", j.Attempts, 0
			case errors.Is(e, capacity):
				attempts, delay = j.Attempts, 60
			case errors.Is(e, invalid) || attempts >= 6:
				state = "FAILED"
			}
			if _, err = s.q.Exec(`UPDATE jobs SET state=?,attempts=?,due=unixepoch()+? WHERE id=? AND state IN ('RESOLVING','DOWNLOADING')`, state, attempts, delay, j.ID); err != nil {
				slog.Error("task transition failed")
			}
		}
		s.notify(ctx, j, 0)
	}
}
func (s *service) archive(ctx context.Context, j job) error {
	for ctx.Err() == nil {
		var f file
		e := s.q.QueryRow(`SELECT name,sha,size FROM files WHERE job=? AND receipt IS NULL LIMIT 1`, j.ID).Scan(&f.Name, &f.SHA, &f.Size)
		if errors.Is(e, sql.ErrNoRows) {
			return changed(s.q.Exec(`UPDATE jobs SET state='COMPLETED' WHERE id=? AND state='ARCHIVING' AND EXISTS(SELECT 1 FROM files WHERE job=jobs.id) AND NOT EXISTS(SELECT 1 FROM files WHERE job=jobs.id AND receipt IS NULL)`, j.ID))
		}
		if e != nil {
			return e
		}
		request := storage.Request{Task: j.ID, Name: f.Name, Backend: j.Backend, Size: f.Size, SHA256: f.SHA}
		receipt, e := storage.Call(ctx, s.Socket, request)
		if e != nil || !storage.MatchesReceipt(receipt, request) {
			return errors.New("storage unavailable")
		}
		if e = changed(s.q.Exec(`UPDATE files SET receipt=? WHERE job=? AND name=? AND receipt IS NULL`, receipt, j.ID, f.Name)); e != nil {
			return e
		}
	}
	return ctx.Err()
}
func (s *service) cleanup() error {
	var id string
	var f file
	e := s.q.QueryRow(`SELECT job,name,sha,size FROM files JOIN jobs ON job=id WHERE state='COMPLETED' AND receipt IS NOT NULL AND cleaned=0 LIMIT 1`).Scan(&id, &f.Name, &f.SHA, &f.Size)
	if e != nil {
		return e
	}
	if !ident.MatchString(id) || filepath.Base(f.Name) != f.Name || !filepath.IsLocal(f.Name) {
		return invalid
	}
	path := filepath.Join(s.Stage, id, f.Name)
	got, e := digest(path)
	if e == nil {
		if got != f {
			return invalid
		}
		e = os.Remove(path)
	}
	if e != nil && !os.IsNotExist(e) {
		return e
	}
	_, e = s.q.Exec(`UPDATE files SET cleaned=1 WHERE job=? AND name=?`, id, f.Name)
	if e == nil {
		_ = os.Remove(filepath.Dir(path))
		_ = os.Remove(filepath.Join(s.Data, id+".json"))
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
			wait(ctx, 3*time.Second)
			continue
		}
		if e = s.archive(ctx, j); e != nil {
			_, _ = s.q.Exec(`UPDATE jobs SET state='WAITING_FOR_VOLUME',due=unixepoch()+60 WHERE id=? AND state='ARCHIVING'`, j.ID)
		}
		s.notify(ctx, j, 0)
	}
}
