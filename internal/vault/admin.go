package vault

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"televault/internal/proxy"
	"time"
)

type management struct {
	mu              sync.Mutex
	ctx             context.Context
	auth            auth
	base            Config
	path            string
	stages          []string
	state           versions
	s               *service
	cancel          context.CancelFunc
	done            chan struct{}
	botName         atomic.Value
	loginFlow       loginController
	info            map[string]any
	storageRevision uint64
	storageChanged  chan struct{}
	stopDelivery    func()
	proxyRevision   uint64
	eventsLog       *eventStore
	totalsCache     totalsCache
}

func Serve(ctx context.Context, path string) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	c := defaults(path)
	if !filepath.IsAbs(c.Data) || filepath.Clean(c.Data) != c.Data {
		return errors.New("invalid TV_DATA")
	}
	if e := os.MkdirAll(c.Data, 0700); e != nil {
		return e
	}
	f, e := managementLock(c.Data)
	if e != nil {
		return errors.New("data directory locked or unavailable")
	}
	defer f.Close()
	m := &management{base: c, ctx: ctx, info: map[string]any{}}
	if e = m.initAuth(); e != nil {
		return e
	}
	if e = m.load(); e != nil {
		return e
	}
	m.eventsLog = newEventStore(c.Data)
	m.eventsLog.emit("service_start", "")
	defer m.eventsLog.emit("service_stop", "")
	m.rebuild()
	go m.observe()
	go m.observeStorage()
	defer func() { cancel(); m.mu.Lock(); defer m.mu.Unlock(); m.shutdown() }()
	addr := os.Getenv("TV_LISTEN")
	if addr == "" {
		addr = "127.0.0.1:8080"
	}
	srv := http.Server{Addr: addr, Handler: m.handler(), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 16384}
	go func() { <-ctx.Done(); srv.Close() }()
	cert, key := os.Getenv("TV_TLS_CERT"), os.Getenv("TV_TLS_KEY")
	if cert != "" || key != "" {
		e = srv.ListenAndServeTLS(cert, key)
	} else {
		e = srv.ListenAndServe()
	}
	if errors.Is(e, http.ErrServerClosed) {
		return nil
	}
	return e
}
func (m *management) stop() {
	if m.cancel != nil {
		m.cancel()
		<-m.done
		m.cancel = nil
		m.s.offline()
	}
	m.botName.Store("")
}
func (m *management) shutdown() {
	m.stop()
	m.loginFlow.close()
	if m.stopDelivery != nil {
		m.stopDelivery()
		m.stopDelivery = nil
	}
	if m.s != nil {
		m.s.http.CloseIdleConnections()
		if m.s.q.DB != nil {
			m.s.q.Close()
		}
	}
}
func (m *management) rebuild() {
	m.shutdown()
	p := m.state.Current
	c := m.config(p)
	key, token := m.secrets(p)
	if m.storageChanged == nil {
		m.storageChanged = make(chan struct{}, 1)
	}
	s := &service{Config: c, http: c.httpClient(), api: proxy.New(c.WebAPI, key), eventsLog: m.eventsLog, storageChanged: m.storageChanged}
	m.totalsCache = totalsCache{}
	m.loginFlow.eventsLog = m.eventsLog
	m.s = s
	m.info = map[string]any{}
	m.loginFlow.manager, _ = NewLoginManager(c, WithDataLock(false))
	q, e := openDB(filepath.Join(c.Data, "tasks.db"))
	if e != nil {
		m.info["Error"] = "database"
		m.eventsLog.emit("database_error", "")
		return
	}
	s.q = q
	m.stopDelivery = s.watchArchiveDeliveries(m.ctx)
	if !m.state.Enabled {
		return
	}
	if runtime.GOOS != "linux" || token == "" || key == "" || c.Owner <= 0 || os.MkdirAll(c.Stage, 0700) != nil {
		m.info["Error"] = "incomplete"
		return
	}
	if s.prepareBot(token) != nil {
		m.info["Error"] = "bot"
		return
	}
	ctx, cancel := context.WithCancel(m.ctx)
	m.cancel = cancel
	m.done = make(chan struct{})
	go func() {
		defer close(m.done)
		v, e := c.Version(ctx)
		if e == nil {
			_ = s.runBot(ctx, v, func(name string) { m.botName.Store(name) })
		}
	}()
}
func (m *management) view() map[string]any {
	p := m.state.Current
	k, t := m.secrets(p)
	p.Key = ""
	p.Token = ""
	return map[string]any{"Settings": p, "MaxBytesExact": fmt.Sprint(p.MaxBytes), "ReserveBytesExact": fmt.Sprint(p.ReserveBytes), "HasKey": k != "", "HasToken": t != "", "Stages": m.stages, "CanRollback": m.state.Previous != nil, "Enabled": m.state.Enabled, "Build": currentBuild()}
}

type archiveProgress struct {
	Target, Task, Name, SHA string
	Size                    int64
	copied                  atomic.Int64
}

func (m *management) snapshot() map[string]any {
	data := map[string]any{"Bot": m.botName.Load(), "Online": m.s.online.Load(), "Revision": m.state.Current.Revision, "Login": m.loginFlow.status()}
	if p := m.s.progress.Load(); p != nil {
		data["ArchiveProgress"] = map[string]any{"Target": p.Target, "Name": p.Name, "Size": p.Size, "Copied": p.copied.Load()}
	}
	for k, v := range m.info {
		data[k] = v
	}
	if report, ok := data["Storage"].(storageReport); ok {
		// Cached snapshots must not restart a browser's undo countdown.
		report.ServerNowMS = time.Now().UnixMilli()
		data["Storage"] = report
	}
	if m.s.q.DB != nil {
		data["Tasks"] = m.tasks()
		var running, waiting, speed int64
		if m.s.q.QueryRow(`SELECT COUNT(*) FILTER(WHERE state IN ('RESOLVING','DOWNLOADING')),COUNT(*) FILTER(WHERE state IN ('STAGED','WAITING_FOR_VOLUME') AND error NOT IN ('archive_held','archive_refused')),COALESCE(SUM(speed) FILTER(WHERE state='DOWNLOADING'),0) FROM jobs`).Scan(&running, &waiting, &speed) == nil {
			data["Running"] = running
			data["Waiting"] = waiting
			data["Speed"] = speed
		}
	}
	var n, size int64
	if filepath.WalkDir(m.s.Stage, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Type().IsRegular() {
			i, e := d.Info()
			if e != nil {
				return e
			}
			size += i.Size()
			n++
		}
		return nil
	}) == nil {
		data["Files"] = n
		data["Bytes"] = size
	}
	if v, e := free(m.s.Stage); e == nil {
		data["Free"] = v
	}
	return data
}
func (m *management) events(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("X-Accel-Buffering", "no")
	rc := http.NewResponseController(w)
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	for {
		if id, _ := m.auth.current(r); id == "" {
			return
		}
		if m.mu.TryLock() {
			b, e := json.Marshal(m.snapshot())
			m.mu.Unlock()
			if e != nil {
				return
			}
			rc.SetWriteDeadline(time.Now().Add(10 * time.Second))
			if _, e = fmt.Fprintf(w, "data: %s\n\n", b); e != nil || rc.Flush() != nil {
				return
			}
			rc.SetWriteDeadline(time.Time{})
		}
		select {
		case <-r.Context().Done():
			return
		case <-tick.C:
		}
	}
}
