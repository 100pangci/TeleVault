package vault

import (
	"bytes"
	"context"
	"embed"
	"errors"
	"fmt"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type testLoginProcess struct {
	reader  *io.PipeReader
	writer  *io.PipeWriter
	answers chan string
	done    chan error
	once    sync.Once
	mu      sync.Mutex
	input   strings.Builder
}

func newTestLoginProcess(ctx context.Context, script func(*testLoginProcess) error) *testLoginProcess {
	r, w := io.Pipe()
	p := &testLoginProcess{reader: r, writer: w, answers: make(chan string, 8), done: make(chan error, 1)}
	go func() {
		err := script(p)
		p.finish(err)
	}()
	go func() {
		<-ctx.Done()
		p.Interrupt()
	}()
	return p
}

func (p *testLoginProcess) Output() io.Reader { return p.reader }
func (p *testLoginProcess) Input() io.Writer  { return p }
func (p *testLoginProcess) Wait() error       { return <-p.done }
func (p *testLoginProcess) Interrupt() error  { p.finish(nil); return nil }
func (p *testLoginProcess) Kill() error       { p.finish(nil); return nil }
func (p *testLoginProcess) Close() error {
	_ = p.reader.Close()
	return p.writer.Close()
}
func (p *testLoginProcess) finish(err error) {
	p.once.Do(func() {
		_ = p.writer.Close()
		p.done <- err
	})
}
func (p *testLoginProcess) Write(b []byte) (int, error) {
	p.mu.Lock()
	p.input.Write(b)
	p.mu.Unlock()
	if bytes.Contains(b, []byte("\x1b[")) {
		return len(b), nil
	}
	for _, line := range strings.Split(string(b), "\n") {
		if line != "" {
			p.answers <- line
		}
	}
	return len(b), nil
}
func (p *testLoginProcess) emit(s string) error {
	_, err := io.WriteString(p.writer, s)
	return err
}
func (p *testLoginProcess) answer() (string, error) {
	select {
	case answer := <-p.answers:
		return answer, nil
	case <-time.After(3 * time.Second):
		return "", errors.New("test login prompt timed out")
	}
}

func newTestLoginManager(t *testing.T) (*LoginManager, string) {
	t.Helper()
	root := t.TempDir()
	cfg := Config{
		Data:      filepath.Join(root, "data"),
		TDL:       filepath.Join(root, "tdl"),
		Namespace: "test-account",
		Socks:     "socks5://127.0.0.1:1080",
	}
	m, err := NewLoginManager(cfg, WithDataLock(false))
	if err != nil {
		t.Fatal(err)
	}
	m.checkVersion = func(context.Context, Config) error { return nil }
	return m, root
}

func prepareFakeSession(t *testing.T, cfg Config) {
	t.Helper()
	dir := filepath.Join(cfg.Data, "session")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, cfg.Namespace), []byte("opaque test session"), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestLoginManagerAcceptsUnconfiguredOwnerAndReportsStatus(t *testing.T) {
	m, _ := newTestLoginManager(t)
	status, err := m.Status()
	if err != nil {
		t.Fatal(err)
	}
	if status.State != LoginStateLoggedOut || status.Session {
		t.Fatalf("initial status = %+v", status)
	}
	prepareFakeSession(t, m.cfg)
	status, err = m.Status()
	if err != nil {
		t.Fatal(err)
	}
	if status.State != LoginStateUnverified || !status.Session {
		t.Fatalf("status without verified account = %+v", status)
	}
}

func TestLoginCodePromptsAndStoresOnlyAccountIdentity(t *testing.T) {
	m, _ := newTestLoginManager(t)
	const phone = "+15551234567"
	const code = "042911"
	const twoFactor = "private-two-factor-value"
	m.start = func(ctx context.Context, cfg Config, mode LoginMode) (loginProcess, error) {
		if mode != LoginModeCode {
			t.Fatalf("mode = %q", mode)
		}
		prepareFakeSession(t, cfg)
		return newTestLoginProcess(ctx, func(p *testLoginProcess) error {
			if err := p.emit("Enter your phone number:"); err != nil {
				return err
			}
			if got, err := p.answer(); err != nil || got != phone {
				return fmt.Errorf("phone prompt got %q: %v", got, err)
			}
			if err := p.emit("\r\nEnter Code:"); err != nil {
				return err
			}
			if got, err := p.answer(); err != nil || got != code {
				return fmt.Errorf("code prompt got %q: %v", got, err)
			}
			if err := p.emit("\r\nEnter 2FA Password:"); err != nil {
				return err
			}
			if got, err := p.answer(); err != nil || got != twoFactor {
				return fmt.Errorf("twoFactor prompt got %q: %v", got, err)
			}
			return p.emit("\r\nLogin successfully! ID: 123456789, Username: vault_test\r\n")
		}), nil
	}
	var prompts []LoginPrompt
	acct, err := m.Login(context.Background(), LoginOptions{
		Mode:  LoginModeCode,
		Phone: phone,
		Input: func(_ context.Context, prompt LoginPrompt) (string, error) {
			prompts = append(prompts, prompt)
			switch prompt {
			case PromptCode:
				return code, nil
			case PromptPassword:
				return twoFactor, nil
			default:
				return "", errors.New("unexpected prompt")
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if acct.ID != 123456789 || acct.Username != "vault_test" {
		t.Fatalf("account = %+v", acct)
	}
	if len(prompts) != 2 || prompts[0] != PromptCode || prompts[1] != PromptPassword {
		t.Fatalf("prompts = %v", prompts)
	}
	status, err := m.Status()
	if err != nil {
		t.Fatal(err)
	}
	if status.State != LoginStateLoggedIn || status.Account != acct || status.Mode != LoginModeCode || !status.Session {
		t.Fatalf("login status = %+v", status)
	}
	metadata, err := os.ReadFile(m.accountPath())
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{phone, code, twoFactor} {
		if bytes.Contains(metadata, []byte(secret)) {
			t.Fatalf("account metadata contains private login input %q", secret)
		}
	}
	if _, err := m.Login(context.Background(), LoginOptions{Mode: LoginModeQR, QR: func(context.Context, QRCode) error { return nil }}); !errors.Is(err, ErrAlreadyLoggedIn) {
		t.Fatalf("second login error = %v", err)
	}
}

func TestLoginErrorDoesNotReturnInputCallbackError(t *testing.T) {
	m, _ := newTestLoginManager(t)
	m.start = func(ctx context.Context, _ Config, _ LoginMode) (loginProcess, error) {
		return newTestLoginProcess(ctx, func(p *testLoginProcess) error {
			return p.emit("Enter Code:")
		}), nil
	}
	const secret = "never-print-this-code"
	_, err := m.Login(context.Background(), LoginOptions{
		Mode:  LoginModeCode,
		Phone: "+15551234567",
		Input: func(context.Context, LoginPrompt) (string, error) { return "", errors.New(secret) },
	})
	if !errors.Is(err, ErrInputFailed) || strings.Contains(err.Error(), secret) {
		t.Fatalf("unsafe input callback error: %v", err)
	}
}

func TestLoginMutualExclusionAndCancellation(t *testing.T) {
	m, _ := newTestLoginManager(t)
	m.start = func(ctx context.Context, _ Config, _ LoginMode) (loginProcess, error) {
		return newTestLoginProcess(ctx, func(p *testLoginProcess) error {
			if err := p.emit("waiting"); err != nil {
				return err
			}
			<-ctx.Done()
			return nil
		}), nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := m.Login(ctx, LoginOptions{Mode: LoginModeCode, Phone: "+15551234567"})
		done <- err
	}()
	deadline := time.Now().Add(time.Second)
	for {
		status, err := m.Status()
		if err != nil {
			t.Fatal(err)
		}
		if status.State == LoginStatePending {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("login did not become pending")
		}
		time.Sleep(time.Millisecond)
	}
	if _, err := m.Login(context.Background(), LoginOptions{Mode: LoginModeCode, Phone: "+15551234567"}); !errors.Is(err, ErrLoginBusy) {
		t.Fatalf("concurrent login error = %v", err)
	}
	if err := m.Logout(context.Background()); !errors.Is(err, ErrLoginBusy) {
		t.Fatalf("logout during login error = %v", err)
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("canceled login error = %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("login process did not stop after cancellation")
	}
}

func TestLoginTimeout(t *testing.T) {
	m, _ := newTestLoginManager(t)
	m.start = func(ctx context.Context, _ Config, _ LoginMode) (loginProcess, error) {
		return newTestLoginProcess(ctx, func(p *testLoginProcess) error {
			if err := p.emit("waiting"); err != nil {
				return err
			}
			<-ctx.Done()
			return nil
		}), nil
	}
	_, err := m.Login(context.Background(), LoginOptions{Mode: LoginModeCode, Phone: "+15551234567", Timeout: 30 * time.Millisecond})
	if !errors.Is(err, ErrLoginTimeout) {
		t.Fatalf("timeout error = %v", err)
	}
}

func TestLoginParserQRAndTerminalQueries(t *testing.T) {
	var got []QRCode
	var terminalInput bytes.Buffer
	ctx, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)
	p := newLoginParser(ctx, LoginOptions{Mode: LoginModeQR, QR: func(_ context.Context, q QRCode) error { got = append(got, q); return nil }}, "", &terminalInput, cancel)
	const width = 29
	var out strings.Builder
	for y := 0; y < (width+1)/2; y++ {
		for x := 0; x < width; x++ {
			if y < 4 || y >= (width+1)/2-4 || x < 4 || x >= width-4 {
				out.WriteByte(' ')
			} else if (x+y)%2 == 0 {
				out.WriteRune('█')
			} else {
				out.WriteByte(' ')
			}
		}
		out.WriteByte('\n')
	}
	out.WriteString("\x1b[19A")
	out.WriteString("\x1b[6n")
	p.feed([]byte(out.String()))
	if len(got) != 1 || got[0].Index != 0 || got[0].Size != width {
		t.Fatalf("QR callbacks = %+v", got)
	}
	img, err := png.Decode(bytes.NewReader(got[0].PNG))
	if err != nil || img.Bounds().Dx() == 0 || img.Bounds().Dy() != img.Bounds().Dx() {
		t.Fatalf("invalid rendered QR PNG: image=%v err=%v", img, err)
	}
	if terminalInput.String() != "\x1b[1;1R" {
		t.Fatalf("DSR response = %q", terminalInput.String())
	}
}

// Exact terminal/bitmap pairs generated using tdl v0.20.4's pinned
// go-qrcode revision (da1b6568686e), Medium recovery, ToSmallString(false).
// The payloads are deterministic fake tg://login URLs, not live tokens.
//
//go:embed testdata/tdl-qr-*.txt
var tdlQRFixtures embed.FS

func tdlQRFixture(t *testing.T, index int) string {
	t.Helper()
	raw, err := tdlQRFixtures.ReadFile(fmt.Sprintf("testdata/tdl-qr-%d.terminal.txt", index))
	if err != nil {
		t.Fatal(err)
	}
	return string(raw) + strings.Repeat("\x1b[1A", bytes.Count(raw, []byte("\n")))
}

func TestLoginParserTDLQRBitmapAndRefresh(t *testing.T) {
	ctx, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)
	var got []QRCode
	p := newLoginParser(ctx, LoginOptions{Mode: LoginModeQR, QR: func(_ context.Context, q QRCode) error {
		got = append(got, q)
		return nil
	}}, "", &bytes.Buffer{}, cancel)
	feed := func(s string) {
		// Split UTF-8 block characters and ANSI control sequences at arbitrary
		// PTY read boundaries.
		for i := 0; i < len(s); i++ {
			p.feed([]byte{s[i]})
		}
	}
	feed("\x1b[34mScan QR code with your Telegram app...\x1b[0m\r\n")
	first := tdlQRFixture(t, 1)
	feed(strings.ReplaceAll(first, "\n", "\r\n"))
	feed(first) // duplicate frame must not deliver another QR
	feed(strings.Repeat(strings.Repeat("█", 41)+"\n", 21) + "\x1b[1A")
	feed(tdlQRFixture(t, 2))
	if len(got) != 2 || ctx.Err() != nil {
		t.Fatalf("QR refresh callbacks = %d, login error = %v", len(got), context.Cause(ctx))
	}
	for i, code := range got {
		raw, err := tdlQRFixtures.ReadFile(fmt.Sprintf("testdata/tdl-qr-%d.bitmap.txt", i+1))
		if err != nil {
			t.Fatal(err)
		}
		rows := strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n")
		width := len(rows)
		img, err := png.Decode(bytes.NewReader(code.PNG))
		if err != nil {
			t.Fatal(err)
		}
		if code.Index != i || code.Size != width || img.Bounds().Dx() != width*8 || img.Bounds().Dy() != width*8 {
			t.Fatalf("unexpected QR dimensions/index: %d, %d, %v", code.Index, code.Size, img.Bounds())
		}
		// Assert each module against the original upstream bitmap, including
		// the quiet zone and the odd final row. An inverted PNG cannot pass.
		for y, row := range rows {
			for x, want := range row {
				r, g, b, a := img.At(x*8+4, y*8+4).RGBA()
				expected := uint32(65535)
				if want == '#' {
					expected = 0
				}
				if r != expected || g != expected || b != expected || a != 65535 {
					t.Fatalf("QR %d module (%d,%d) differs from upstream bitmap", i, x, y)
				}
			}
		}
	}
}

func TestLogoutIsIdempotentAndRemovesOnlyLocalState(t *testing.T) {
	m, _ := newTestLoginManager(t)
	prepareFakeSession(t, m.cfg)
	if err := m.writeAccount(accountRecord{Version: 1, ID: 4, Username: "test", Mode: LoginModeQR, At: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	if err := m.Logout(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := m.Logout(context.Background()); err != nil {
		t.Fatal(err)
	}
	status, err := m.Status()
	if err != nil {
		t.Fatal(err)
	}
	if status.State != LoginStateLoggedOut || status.Session {
		t.Fatalf("logout status = %+v", status)
	}
	if _, err := os.Stat(m.accountPath()); !os.IsNotExist(err) {
		t.Fatalf("account metadata remains: %v", err)
	}
}

func TestLoginVersionFailureDoesNotSpawn(t *testing.T) {
	m, _ := newTestLoginManager(t)
	spawned := false
	m.start = func(ctx context.Context, _ Config, _ LoginMode) (loginProcess, error) {
		spawned = true
		return newTestLoginProcess(ctx, func(*testLoginProcess) error { return nil }), nil
	}
	m.checkVersion = func(context.Context, Config) error { return errors.New("unsupported") }
	_, err := m.Login(context.Background(), LoginOptions{Mode: LoginModeQR, QR: func(context.Context, QRCode) error { return nil }})
	if !errors.Is(err, ErrUnsupportedTDL) || spawned {
		t.Fatalf("version failure = %v, spawned = %v", err, spawned)
	}
	status, err := m.Status()
	if err != nil || status.State != LoginStateLoggedOut {
		t.Fatalf("status after version failure = %+v, %v", status, err)
	}
}

func TestLoginStartFailure(t *testing.T) {
	m, _ := newTestLoginManager(t)
	m.start = func(context.Context, Config, LoginMode) (loginProcess, error) { return nil, ErrUnsupportedPlatform }
	if _, err := m.Login(context.Background(), LoginOptions{Mode: LoginModeQR, QR: func(context.Context, QRCode) error { return nil }}); !errors.Is(err, ErrUnsupportedPlatform) {
		t.Fatalf("unsupported platform error = %v", err)
	}
	m.start = func(context.Context, Config, LoginMode) (loginProcess, error) { return nil, errors.New("start failed") }
	if _, err := m.Login(context.Background(), LoginOptions{Mode: LoginModeQR, QR: func(context.Context, QRCode) error { return nil }}); !errors.Is(err, ErrLoginFailed) {
		t.Fatalf("start failure error = %v", err)
	}
}

func TestLoginMissingInputHandler(t *testing.T) {
	m, _ := newTestLoginManager(t)
	m.start = func(ctx context.Context, _ Config, _ LoginMode) (loginProcess, error) {
		return newTestLoginProcess(ctx, func(p *testLoginProcess) error {
			if err := p.emit("Enter Code:"); err != nil {
				return err
			}
			<-ctx.Done()
			return nil
		}), nil
	}
	_, err := m.Login(context.Background(), LoginOptions{Mode: LoginModeCode, Phone: "+15551234567"})
	if !errors.Is(err, ErrInputRequired) {
		t.Fatalf("missing input handler error = %v", err)
	}
}

func TestCleanLoginInput(t *testing.T) {
	for _, tc := range []struct {
		prompt LoginPrompt
		value  string
		valid  bool
	}{
		{PromptPhone, "+1 (555) 123-4567", true},
		{PromptPhone, "+15551234567\n--debug", false},
		{PromptCode, "000123", true},
		{PromptCode, "123456 --debug", false},
		{PromptPassword, "my private twoFactor", true},
		{PromptPassword, "line\nbreak", false},
	} {
		_, err := cleanLoginInput(tc.prompt, tc.value)
		if (err == nil) != tc.valid {
			t.Errorf("cleanLoginInput(%q, %q) error = %v", tc.prompt, tc.value, err)
		}
	}
}

func TestReloginRetainsSessionUntilSuccess(t *testing.T) {
	m, _ := newTestLoginManager(t)
	prepareFakeSession(t, m.cfg)
	m.start = func(ctx context.Context, cfg Config, mode LoginMode) (loginProcess, error) {
		if cfg.Data == m.cfg.Data {
			t.Fatal("existing account was exposed to a replacement login")
		}
		prepareFakeSession(t, cfg)
		must(t, os.WriteFile(filepath.Join(cfg.Data, "session", cfg.Namespace), []byte("replacement"), 0600))
		return nil, ErrLoginFailed
	}
	_, err := m.Login(t.Context(), LoginOptions{Mode: LoginModeCode, Relogin: true})
	if !errors.Is(err, ErrLoginFailed) {
		t.Fatal(err)
	}
	data, err := os.ReadFile(m.sessionPath())
	must(t, err)
	if string(data) != "opaque test session" {
		t.Fatal("failed relogin replaced the existing session")
	}
}
