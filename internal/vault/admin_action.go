package vault

import (
	"context"
	"errors"
	"github.com/go-telegram/bot"
	"net/http"
	"os"
	"reflect"
	"strings"
	"televault/internal/storage"
	"time"
)

type input struct {
	Value, ID, State string
	Offset           int
	Settings         settings
	Targets          []storage.Target
	Log              logQuery
}

func (m *management) action(w http.ResponseWriter, r *http.Request) {
	var in input
	if !decode(w, r, &in) {
		return
	}
	if r.URL.Path == "/api/logs" || r.URL.Path == "/api/logs/export" {
		v, e := m.eventsLog.query(in.Log, r.URL.Path == "/api/logs/export")
		if e != nil {
			http.Error(w, "invalid", 400)
			return
		}
		reply(w, v)
		return
	}
	if !m.mu.TryLock() {
		http.Error(w, "busy", 409)
		return
	}
	defer m.mu.Unlock()
	if m.ctx.Err() != nil {
		http.Error(w, "busy", 503)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	op := strings.TrimPrefix(r.URL.Path, "/api/")
	v, code := m.dispatch(ctx, op, in)
	if code != "" {
		switch {
		case op == "save" || op == "rollback":
			m.eventsLog.emit("config_error", "")
		case strings.HasPrefix(op, "proxy/"):
			m.eventsLog.limited("proxy_error", "")
		case strings.HasPrefix(op, "telegram/"):
			m.eventsLog.limited("login_error", "")
		}
		m.info["Error"] = code
		http.Error(w, code, 400)
		return
	}
	switch op {
	case "save":
		m.eventsLog.emit("config_save", "")
	case "rollback":
		m.eventsLog.emit("config_rollback", "")
	case "start":
		m.eventsLog.emit("scheduler_start", "")
	case "stop":
		m.eventsLog.emit("scheduler_stop", "")
	case "proxy/switch":
		m.eventsLog.emit("proxy_switch", "")
	case "proxy/test":
		m.eventsLog.emit("proxy_test", "")
	case "proxy/subscribe":
		m.eventsLog.emit("proxy_subscribe", "")
	case "proxy/refresh":
		m.eventsLog.emit("proxy_refresh", "")
	case "storage_save":
		m.eventsLog.emit("storage_save", "")
	}
	reply(w, v)
}
func (m *management) dispatch(ctx context.Context, op string, in input) (any, string) {
	var v any
	var e error
	group, method, _ := strings.Cut(op, "/")
	switch group {
	case "config":
		return m.view(), ""
	case "totals":
		v, e := m.totals()
		if e != nil {
			return nil, "database"
		}
		return v, ""
	case "snapshot":
		return m.snapshot(), ""
	case "save", "rollback":
		if m.loginFlow.active() {
			return nil, "busy"
		}
		old := m.state.Current
		if e = m.save(in.Settings, group == "rollback"); e != nil {
			switch e.Error() {
			case "conflict", "stage_busy":
				return nil, e.Error()
			}
			return nil, "invalid"
		}
		// Advancing the wizard alone must not interrupt active downloads.
		old.Revision, old.Step = m.state.Current.Revision, m.state.Current.Step
		if !reflect.DeepEqual(old, m.state.Current) {
			m.rebuild()
		}
		return m.view(), ""
	case "stop":
		state := m.state
		state.Enabled = false
		if m.persist(state) != nil {
			return nil, "save"
		}
		m.stop()
		return m.view(), ""
	case "check", "start":
		checks, ok := m.check(ctx)
		if group == "check" {
			return checks, ""
		}
		if !ok {
			return nil, "incomplete"
		}
		state := m.state
		state.Enabled = true
		state.Current.Step = 10
		if m.persist(state) != nil {
			return nil, "save"
		}
		m.rebuild()
		return m.view(), ""
	case "tasks":
		v, e = m.taskAction(ctx, method, in)
		if e != nil {
			return nil, string(ErrorCodeOf(e))
		}
	case "bot":
		v, e = m.botTest(ctx)
	case "telegram":
		v, e = m.telegram(ctx, method, in)
	case "proxy":
		v, e = m.proxyAction(ctx, method, in)
	case "storage_undo_ready":
		if m.s.q.DB == nil {
			return nil, "storage"
		}
		until, err := m.s.startArchiveUndo(ctx, in.ID, awaitingWeb)
		if err != nil {
			return nil, "storage"
		}
		// Keep the response independent of mount probes so undo remains
		// immediately accessible while the five-second window is running.
		m.storageRevision++
		now := time.Now().UnixMilli()
		if report, ok := m.info["Storage"].(storageReport); ok {
			for i := range report.Requests {
				if c := &report.Requests[i]; c.ID == in.ID && c.State == "approved" {
					c.UndoPending, c.UndoUntilMS = "", until
				}
			}
			report.ServerNowMS = now
			m.info["Storage"] = report
		}
		return map[string]int64{"UndoUntilMS": until, "ServerNowMS": now}, ""
	case "storage", "storage_save", "storage_confirm", "storage_decline", "storage_retry", "storage_cancel", "storage_undo":
		v, e = m.s.storageAction(ctx, group, in)
		if e != nil {
			return nil, "storage"
		}
		m.storageRevision++
		m.info["Storage"] = v
	default:
		return nil, "invalid"
	}
	if e != nil {
		return nil, group
	}
	return v, ""
}
func (m *management) storageStatus() bool {
	report, e := m.s.storageView()
	m.info["Storage"] = report
	if e == nil {
		for _, t := range report.Targets {
			if t.Name == m.s.Backend {
				return t.Strategy != "direct" || report.Status[t.Name].Ready
			}
		}
	}
	return false
}

func (m *management) botTest(ctx context.Context) (any, error) {
	_, token := m.secrets(m.state.Current)
	if token == "" || m.proxyCheck(ctx) != nil {
		return nil, errors.New("bot")
	}
	b, e := bot.New(token, bot.WithSkipGetMe(), bot.WithHTTPClient(20*time.Second, m.s.http))
	if e != nil {
		return nil, e
	}
	me, e := b.GetMe(ctx)
	if e != nil {
		return nil, e
	}
	return map[string]any{"Username": me.Username, "ID": me.ID}, nil
}
func (m *management) check(ctx context.Context) (map[string]bool, bool) {
	s := m.s
	checks := map[string]bool{"database": s.q.DB != nil, "storage": m.storageStatus()}
	v, e := s.Version(ctx)
	m.info["TDL"] = v
	checks["tdl"] = e == nil
	checks["proxy"] = m.proxyCheck(ctx) == nil
	_, e = m.botTest(ctx)
	checks["bot"] = e == nil
	checks["telegram"] = false
	if l := m.loginFlow.manager; l != nil && !m.loginFlow.active() {
		status, e := l.Status()
		checks["telegram"] = e == nil && status.State == "logged_in" && status.Account.ID == s.Owner && s.Owner > 0
	}
	checks["stage"] = false
	if os.MkdirAll(s.Stage, 0700) == nil {
		if f, e := os.CreateTemp(s.Stage, ".check-"); e == nil {
			f.Close()
			os.Remove(f.Name())
			avail, e := free(s.Stage)
			n, err := usage(s.Stage)
			checks["stage"] = e == nil && err == nil && avail > s.ReserveBytes && n < s.MaxBytes
		}
	}
	for _, ok := range checks {
		if !ok {
			return checks, false
		}
	}
	return checks, true
}
