package vault

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// LoginManager owns the account state and serializes tdl login/logout
// operations for one Config data directory. It never exposes the raw tdl
// terminal, the Telegram session bytes, phone numbers, login codes or 2FA
// passwords.
type LoginManager struct {
	cfg          Config
	timeout      time.Duration
	dataLock     bool
	start        loginStarter
	checkVersion func(context.Context, Config) error

	opMu    sync.Mutex
	stateMu sync.Mutex
	pending bool
	mode    LoginMode
}

// LoginMode selects the tdl authentication flow.
type LoginMode string

const (
	LoginModeQR   LoginMode = "qr"
	LoginModeCode LoginMode = "code"
)

// LoginState is the locally observable account state.
type LoginState string

const (
	// LoginStateLoggedOut means no session and no verified account record.
	LoginStateLoggedOut LoginState = "logged_out"
	// LoginStateLoggedIn means a session exists and a successful login was
	// recorded by this manager.
	LoginStateLoggedIn LoginState = "logged_in"
	// LoginStatePending means a login/logout operation is in progress.
	LoginStatePending LoginState = "pending"
	// LoginStateUnverified means a session file exists but there is no
	// successful login record (for example a session created by an older
	// CLI). Identity is unknown until a re-login succeeds.
	LoginStateUnverified LoginState = "unverified"
)

// Account is the Telegram account identity reported by tdl after login.
type Account struct {
	ID       int64
	Username string
}

// LoginStatus is a snapshot of the local login state. Session is only a file
// presence hint; it is not a proof that Telegram still accepts the session.
type LoginStatus struct {
	State   LoginState
	Account Account
	Since   time.Time
	Mode    LoginMode
	Session bool
}

// LoginPrompt identifies a value tdl is waiting for.
type LoginPrompt string

const (
	PromptPhone    LoginPrompt = "phone"
	PromptCode     LoginPrompt = "code"
	PromptPassword LoginPrompt = "password"
)

// QRCode is a rendered login QR code. PNG is ready to be sent as a photo.
// Index increases on every refreshed token so callers can edit one message.
type QRCode struct {
	PNG   []byte
	Size  int
	Index int
}

// LoginOptions configures one login attempt.
type LoginOptions struct {
	Mode    LoginMode
	Phone   string
	Relogin bool
	Timeout time.Duration
	QR      func(context.Context, QRCode) error
	Input   func(context.Context, LoginPrompt) (string, error)
}

var (
	ErrLoginBusy           = errors.New("vault: another login operation is in progress")
	ErrAlreadyLoggedIn     = errors.New("vault: Telegram account is already logged in")
	ErrDataLocked          = errors.New("vault: data directory is locked by another process")
	ErrLoginTimeout        = errors.New("vault: login timed out")
	ErrLoginFailed         = errors.New("vault: tdl login failed")
	ErrUnsupportedTDL      = errors.New("vault: unsupported tdl version")
	ErrInputRequired       = errors.New("vault: login input handler required")
	ErrInputFailed         = errors.New("vault: login input handler failed")
	ErrQRRequired          = errors.New("vault: QR handler required")
	ErrQRFailed            = errors.New("vault: QR handler failed")
	ErrInvalidInput        = errors.New("vault: invalid login input")
	ErrUnsupportedMode     = errors.New("vault: unsupported login mode")
	ErrInvalidConfig       = errors.New("vault: invalid login configuration")
	ErrUnsupportedPlatform = errors.New("vault: login requires Linux PTY")
)

const defaultLoginTimeout = 5 * time.Minute

// LoginOption customizes a LoginManager.
type LoginOption func(*LoginManager)

// WithLoginTimeout sets the default timeout for a login attempt. Values <= 0
// are ignored.
func WithLoginTimeout(d time.Duration) LoginOption {
	return func(m *LoginManager) {
		if d > 0 {
			m.timeout = d
		}
	}
}

// WithDataLock controls whether login/logout take the same vault.lock used by
// the service. The default is true, which prevents a login while televault is
// serving. Set it to false only when the caller already holds the lock or has
// otherwise stopped every tdl process using this data directory.
func WithDataLock(enabled bool) LoginOption {
	return func(m *LoginManager) { m.dataLock = enabled }
}

// NewLoginManager validates cfg and returns a manager for one data directory.
func NewLoginManager(cfg Config, opts ...LoginOption) (*LoginManager, error) {
	if err := validateLoginConfig(cfg); err != nil {
		return nil, err
	}
	m := &LoginManager{
		cfg:          cfg,
		timeout:      defaultLoginTimeout,
		dataLock:     true,
		start:        startLoginProcess,
		checkVersion: func(ctx context.Context, c Config) error { _, err := c.Version(ctx); return err },
	}
	for _, opt := range opts {
		if opt != nil {
			opt(m)
		}
	}
	if m.timeout <= 0 {
		m.timeout = defaultLoginTimeout
	}
	return m, nil
}

func validateLoginConfig(c Config) error {
	for _, p := range []string{c.Data, c.TDL} {
		if p == "" || !filepath.IsAbs(p) || filepath.Clean(p) != p || filepath.Dir(p) == p || strings.ContainsAny(p, "\x00\r\n") {
			return ErrInvalidConfig
		}
	}
	if !ident.MatchString(c.Namespace) {
		return ErrInvalidConfig
	}
	return nil
}

func (m *LoginManager) accountPath() string {
	return filepath.Join(m.cfg.Data, "account.json")
}

func (m *LoginManager) sessionPath() string {
	return filepath.Join(m.cfg.Data, "session", m.cfg.Namespace)
}

func (m *LoginManager) prepareData() error {
	if err := os.MkdirAll(m.cfg.Data, 0700); err != nil {
		return err
	}
	info, err := os.Stat(m.cfg.Data)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return ErrInvalidConfig
	}
	return nil
}

func (m *LoginManager) setPending(v bool, mode LoginMode) {
	m.stateMu.Lock()
	m.pending = v
	m.mode = mode
	m.stateMu.Unlock()
}

// Status reports local account state. It does not contact Telegram and never
// reads session bytes.
func (m *LoginManager) Status() (LoginStatus, error) {
	m.stateMu.Lock()
	pending, mode := m.pending, m.mode
	m.stateMu.Unlock()

	rec, err := m.readAccount()
	if err != nil {
		return LoginStatus{}, err
	}
	session, err := m.sessionPresent()
	if err != nil {
		return LoginStatus{}, err
	}

	st := LoginStatus{Session: session}
	if pending {
		st.State = LoginStatePending
		st.Mode = mode
		if rec != nil {
			st.Account = Account{ID: rec.ID, Username: rec.Username}
			st.Since = rec.At
		}
		return st, nil
	}
	switch {
	case rec != nil && session:
		st.State = LoginStateLoggedIn
		st.Account = Account{ID: rec.ID, Username: rec.Username}
		st.Since = rec.At
		st.Mode = rec.Mode
	case session:
		st.State = LoginStateUnverified
	default:
		st.State = LoginStateLoggedOut
	}
	return st, nil
}

// Login runs one tdl authentication flow. It is mutually exclusive with other
// Login/Logout calls on this manager. A successful login records only the
// account ID, username and mode; phone, code, password and session bytes are
// never persisted or returned.
func (m *LoginManager) Login(ctx context.Context, opts LoginOptions) (Account, error) {
	if !m.opMu.TryLock() {
		return Account{}, ErrLoginBusy
	}
	defer m.opMu.Unlock()

	if opts.Mode != LoginModeQR && opts.Mode != LoginModeCode {
		return Account{}, ErrUnsupportedMode
	}
	if opts.Mode == LoginModeQR && opts.QR == nil {
		return Account{}, ErrQRRequired
	}
	if strings.TrimSpace(m.cfg.Socks) == "" {
		return Account{}, ErrInvalidConfig
	}
	phone := ""
	if opts.Mode == LoginModeCode && opts.Phone != "" {
		var err error
		phone, err = cleanLoginInput(PromptPhone, opts.Phone)
		if err != nil {
			return Account{}, err
		}
	}

	if err := m.prepareData(); err != nil {
		return Account{}, err
	}
	if m.dataLock {
		f, err := lock(m.cfg.Data)
		if err != nil {
			return Account{}, fmt.Errorf("%w: %v", ErrDataLocked, err)
		}
		defer f.Close()
	}

	status, err := m.Status()
	if err != nil {
		return Account{}, err
	}
	if !opts.Relogin && (status.State == LoginStateLoggedIn || status.State == LoginStateUnverified) {
		return Account{}, ErrAlreadyLoggedIn
	}

	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = m.timeout
	}
	base, cancelCause := context.WithCancelCause(ctx)
	defer cancelCause(nil)
	runCtx, cancelTimeout := context.WithTimeoutCause(base, timeout, ErrLoginTimeout)
	defer cancelTimeout()
	if cause := context.Cause(runCtx); cause != nil {
		return Account{}, loginCause(ctx, cause)
	}
	m.setPending(true, opts.Mode)
	defer m.setPending(false, "")
	if m.checkVersion != nil {
		if err := m.checkVersion(runCtx, m.cfg); err != nil {
			if cause := context.Cause(runCtx); cause != nil {
				return Account{}, loginCause(ctx, cause)
			}
			return Account{}, ErrUnsupportedTDL
		}
	}

	// A fresh data root avoids tdl reusing an existing authorization or
	// requesting a terminal confirmation. Cancelled reauthentication must
	// never destroy the working account.
	candidate := &LoginManager{cfg: m.cfg}
	if status.Session {
		root, err := os.MkdirTemp(m.cfg.Data, ".login-")
		if err != nil {
			return Account{}, err
		}
		defer os.RemoveAll(root)
		candidate.cfg.Data = root
	}
	proc, err := m.start(runCtx, candidate.cfg, opts.Mode)
	if err != nil {
		if errors.Is(err, ErrUnsupportedPlatform) {
			return Account{}, err
		}
		return Account{}, ErrLoginFailed
	}
	defer proc.Close()

	wait := make(chan error, 1)
	go func() { wait <- proc.Wait() }()

	finished := make(chan struct{})
	defer close(finished)
	stopKill := context.AfterFunc(runCtx, func() {
		_ = proc.Interrupt()
		select {
		case <-finished:
		case <-time.After(2 * time.Second):
			_ = proc.Kill()
		}
	})
	defer stopKill()

	parser := newLoginParser(runCtx, opts, phone, proc.Input(), cancelCause)
	_ = pump(proc.Output(), parser)

	var waitErr error
	select {
	case waitErr = <-wait:
	case <-time.After(5 * time.Second):
		_ = proc.Kill()
		select {
		case waitErr = <-wait:
		case <-time.After(5 * time.Second):
			waitErr = errors.New("tdl did not exit")
		}
	}

	acct := parser.account()
	if waitErr == nil && acct.ID > 0 && runCtx.Err() == nil {
		present, err := candidate.sessionPresent()
		if err != nil {
			return Account{}, err
		}
		if !present {
			return Account{}, ErrLoginFailed
		}
		if status.Session {
			// Fail unverified rather than label a new session with stale identity
			// if interrupted between committing the session and its metadata.
			if err := removeRegular(m.accountPath()); err != nil {
				return Account{}, err
			}
			if err := os.Rename(candidate.sessionPath(), m.sessionPath()); err != nil {
				return Account{}, err
			}
		}
		rec := accountRecord{
			Version:  1,
			ID:       acct.ID,
			Username: acct.Username,
			Mode:     opts.Mode,
			At:       time.Now().UTC(),
		}
		if err := m.writeAccount(rec); err != nil {
			return Account{}, fmt.Errorf("vault: save login metadata: %w", err)
		}
		return acct, nil
	}

	if cause := context.Cause(runCtx); cause != nil {
		if err := loginCause(ctx, cause); err != nil {
			return Account{}, err
		}
	}
	if waitErr != nil {
		return Account{}, ErrLoginFailed
	}
	return Account{}, ErrLoginFailed
}

func loginCause(parent context.Context, cause error) error {
	if cause == nil {
		return nil
	}
	if errors.Is(cause, ErrLoginTimeout) {
		return ErrLoginTimeout
	}
	if err := parent.Err(); err != nil {
		return err
	}
	return cause
}

// Logout removes the local tdl session and the recorded account identity. It
// is idempotent and mutually exclusive with Login. tdl v0.20.4 has no
// server-side logout command, so the Telegram authorization itself must be
// terminated from another signed-in device.
func (m *LoginManager) Logout(ctx context.Context) error {
	if !m.opMu.TryLock() {
		return ErrLoginBusy
	}
	defer m.opMu.Unlock()

	if err := ctx.Err(); err != nil {
		return err
	}
	if err := m.prepareData(); err != nil {
		return err
	}
	if m.dataLock {
		f, err := lock(m.cfg.Data)
		if err != nil {
			return fmt.Errorf("%w: %v", ErrDataLocked, err)
		}
		defer f.Close()
	}
	m.setPending(true, "")
	defer m.setPending(false, "")
	if err := removeRegular(m.accountPath()); err != nil {
		return err
	}
	if err := removeRegular(m.sessionPath()); err != nil {
		return err
	}
	return nil
}

func (m *LoginManager) sessionPresent() (bool, error) {
	info, err := os.Lstat(m.sessionPath())
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !info.Mode().IsRegular() {
		return false, fmt.Errorf("%w: session path is not a regular file", ErrInvalidConfig)
	}
	return info.Size() > 0, nil
}

type accountRecord struct {
	Version  int       `json:"version"`
	ID       int64     `json:"id"`
	Username string    `json:"username"`
	Mode     LoginMode `json:"mode"`
	At       time.Time `json:"at"`
}

func (m *LoginManager) readAccount() (*accountRecord, error) {
	path := m.accountPath()
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: account metadata is not a regular file", ErrInvalidConfig)
	}
	if info.Size() <= 0 || info.Size() > 8192 {
		return nil, nil
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var rec accountRecord
	if json.Unmarshal(b, &rec) != nil || rec.Version != 1 || rec.ID <= 0 {
		return nil, nil
	}
	rec.Username = cleanUsername(rec.Username)
	if rec.Mode != LoginModeQR && rec.Mode != LoginModeCode {
		rec.Mode = ""
	}
	if rec.At.IsZero() {
		rec.At = info.ModTime().UTC()
	}
	return &rec, nil
}

func (m *LoginManager) writeAccount(rec accountRecord) error {
	if err := m.prepareData(); err != nil {
		return err
	}
	b, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	b = append(b, '\n')
	f, err := os.CreateTemp(m.cfg.Data, ".account-*.tmp")
	if err != nil {
		return err
	}
	name := f.Name()
	defer os.Remove(name)
	if err := f.Chmod(0600); err != nil {
		f.Close()
		return err
	}
	if _, err := f.Write(b); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(name, m.accountPath())
}

func removeRegular(path string) error {
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%w: refusing to remove non-regular file", ErrInvalidConfig)
	}
	return os.Remove(path)
}

func cleanUsername(s string) string {
	s = strings.TrimSpace(s)
	var b strings.Builder
	n := 0
	for _, r := range s {
		if n >= 64 {
			break
		}
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) {
			continue
		}
		b.WriteRune(r)
		n++
	}
	return b.String()
}
