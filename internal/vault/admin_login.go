package vault

import (
	"context"
	"errors"
	"sync"
)

// A prompt gets its own unbuffered channel. An input cannot be replayed into
// a later prompt; neither answers nor child process output enter snapshots.
type loginController struct {
	eventsLog *eventStore
	mu        sync.Mutex
	cancel    context.CancelFunc
	done      chan struct{}
	prompt    string
	answer    chan string
	qr        []byte
	failed    bool
	manager   *LoginManager
}

func (l *loginController) close() {
	if l.cancel != nil {
		l.cancel()
		<-l.done
		l.cancel = nil
	}
	l.manager = nil
	l.failed = false
}
func (l *loginController) active() bool {
	if l.cancel == nil {
		return false
	}
	select {
	case <-l.done:
		return false
	default:
		return true
	}
}
func (l *loginController) status() map[string]any {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := map[string]any{"Pending": l.active(), "Prompt": l.prompt, "QR": l.qr, "Failed": l.failed}
	if l.manager != nil && !l.active() {
		if s, e := l.manager.Status(); e == nil {
			out["State"] = s.State
			out["Account"] = s.Account
		}
	}
	return out
}
func (l *loginController) start(ctx context.Context, mode string) {
	ctx, l.cancel = context.WithCancel(ctx)
	l.done = make(chan struct{})
	l.failed = false
	l.eventsLog.emit("login_start", "")
	opts := LoginOptions{Mode: LoginMode(mode), Relogin: true}
	opts.QR = func(ctx context.Context, q QRCode) error {
		l.mu.Lock()
		defer l.mu.Unlock()
		l.qr = q.PNG
		return ctx.Err()
	}
	opts.Input = func(ctx context.Context, p LoginPrompt) (string, error) {
		ch := make(chan string)
		l.mu.Lock()
		l.prompt = string(p)
		l.answer = ch
		l.qr = nil
		l.mu.Unlock()
		defer func() { l.mu.Lock(); l.prompt = ""; l.answer = nil; l.mu.Unlock() }()
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case v := <-ch:
			return v, nil
		}
	}
	go func() {
		defer close(l.done)
		_, e := l.manager.Login(ctx, opts)
		l.mu.Lock()
		defer l.mu.Unlock()
		l.qr = nil
		l.failed = e != nil && ctx.Err() == nil
		if ctx.Err() != nil {
			l.eventsLog.emit("login_cancel", "")
		} else if e != nil {
			l.eventsLog.emit("login_error", "")
		} else {
			l.eventsLog.emit("login_complete", "")
		}
	}()
}
func (m *management) telegram(ctx context.Context, op string, in input) (any, error) {
	l := &m.loginFlow
	if l.manager == nil {
		return nil, invalid
	}
	switch op {
	case "input":
		l.mu.Lock()
		defer l.mu.Unlock()
		if in.ID != l.prompt || l.answer == nil {
			return nil, invalid
		}
		select {
		case l.answer <- in.Value:
			return true, nil
		default:
			return nil, invalid
		}
	case "cancel":
		if l.active() {
			l.cancel()
			<-l.done
		}
		return true, nil
	case "status":
		return l.status(), nil
	}
	if l.active() {
		return nil, errors.New("busy")
	}
	if op != "logout" && op != "code" && op != "qr" {
		return nil, invalid
	}
	if op != "logout" {
		if m.proxyCheck(ctx) != nil {
			return nil, invalid
		}
		if _, e := m.s.Version(ctx); e != nil {
			return nil, e
		}
	}
	if m.state.Enabled {
		v := m.state
		v.Enabled = false
		if e := m.persist(v); e != nil {
			return nil, e
		}
		m.stop()
	}
	if op == "logout" {
		e := l.manager.Logout(ctx)
		if e == nil {
			l.eventsLog.emit("login_logout", "")
		}
		return true, e
	}
	l.start(m.ctx, op)
	return true, nil
}
