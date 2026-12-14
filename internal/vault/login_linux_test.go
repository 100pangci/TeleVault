//go:build linux

package vault

import (
	"bytes"
	"context"
	"errors"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func ptyTestManager(t *testing.T, body string) (*LoginManager, Config) {
	t.Helper()
	if _, err := os.Stat("/dev/ptmx"); err != nil {
		t.Skip("no /dev/ptmx")
	}
	root := t.TempDir()
	script := filepath.Join(root, "tdl")
	if err := os.WriteFile(script, []byte("#!/bin/sh\nset -eu\n"+body), 0700); err != nil {
		t.Fatal(err)
	}
	data := filepath.Join(root, "data")
	if err := os.MkdirAll(data, 0700); err != nil {
		t.Fatal(err)
	}
	cfg := Config{
		Data:      data,
		TDL:       script,
		Namespace: "test",
		Socks:     "socks5://127.0.0.1:1080",
		Limit:     1,
		Threads:   1,
	}
	m, err := NewLoginManager(cfg, WithDataLock(false), WithLoginTimeout(20*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	m.checkVersion = nil
	return m, cfg
}

func TestLoginPTYCode(t *testing.T) {
	const phone = "+15551234567"
	const code = "12345"
	const secondFactor = "test-2fa-value"
	m, cfg := ptyTestManager(t, `
stty -echo 2>/dev/null || true
printf '? Enter your phone number: '
IFS= read -r phone
printf '\r\n? Enter Code: '
IFS= read -r code
printf '\r\n? Enter 2FA Password: '
IFS= read -r factor
[ "$phone" = '`+phone+`' ] || exit 21
[ "$code" = '`+code+`' ] || exit 22
[ "$factor" = '`+secondFactor+`' ] || exit 23
printf '\r\n'
mkdir -p "$HOME/session"
printf 'opaque test session' > "$HOME/session/test"
printf 'Login successfully! ID: 4242, Username: pty_user\r\n'
`)
	acct, err := m.Login(context.Background(), LoginOptions{
		Mode:  LoginModeCode,
		Phone: phone,
		Input: func(_ context.Context, p LoginPrompt) (string, error) {
			switch p {
			case PromptCode:
				return code, nil
			case PromptPassword:
				return secondFactor, nil
			default:
				return "", errors.New("unexpected prompt")
			}
		},
	})
	if err != nil || acct.ID != 4242 || acct.Username != "pty_user" {
		t.Fatalf("account = %+v, err = %v", acct, err)
	}
	status, err := m.Status()
	if err != nil || status.State != LoginStateLoggedIn || status.Account.ID != 4242 || !status.Session {
		t.Fatalf("status = %+v, err = %v", status, err)
	}
	if _, err := os.Stat(filepath.Join(cfg.Data, "session", cfg.Namespace)); err != nil {
		t.Fatal(err)
	}
}

func ptyQRBlock() string {
	const width = 29
	var b strings.Builder
	for y := 0; y < (width+1)/2; y++ {
		for x := 0; x < width; x++ {
			if y < 4 || y >= (width+1)/2-4 || x < 4 || x >= width-4 {
				b.WriteByte(' ')
			} else if (x+y)%2 == 0 {
				b.WriteRune('█')
			} else {
				b.WriteByte(' ')
			}
		}
		b.WriteByte('\n')
	}
	return b.String()
}

func TestLoginPTYQR(t *testing.T) {
	m, cfg := ptyTestManager(t, `
cat "$HOME/qr.txt"
mkdir -p "$HOME/session"
printf 'opaque test session' > "$HOME/session/test"
printf 'Login successfully! ID: 4242, Username: pty_user\r\n'
`)
	block := ptyQRBlock()
	refresh := block + strings.Repeat("\x1b[1A", strings.Count(block, "\n"))
	if err := os.WriteFile(filepath.Join(cfg.Data, "qr.txt"), []byte(refresh), 0600); err != nil {
		t.Fatal(err)
	}
	var codes []QRCode
	acct, err := m.Login(context.Background(), LoginOptions{
		Mode: LoginModeQR,
		QR: func(_ context.Context, q QRCode) error {
			codes = append(codes, q)
			return nil
		},
	})
	if err != nil || acct.ID != 4242 {
		t.Fatalf("account = %+v, err = %v", acct, err)
	}
	if len(codes) != 1 || codes[0].Size != 29 {
		t.Fatalf("QR codes = %+v", codes)
	}
	img, err := png.Decode(bytes.NewReader(codes[0].PNG))
	if err != nil || img.Bounds().Dx() == 0 {
		t.Fatalf("QR PNG = %v, %v", img, err)
	}
}

func TestLoginPTYTDLQRRefresh(t *testing.T) {
	m, cfg := ptyTestManager(t, `
printf 'Scan QR code with your Telegram app...\n'
cat "$HOME/qr.txt"
mkdir -p "$HOME/session"
printf 'opaque test session' > "$HOME/session/test"
printf 'Login successfully! ID: 4242, Username: pty_user\n'
`)
	if err := os.WriteFile(filepath.Join(cfg.Data, "qr.txt"), []byte(tdlQRFixture(t, 1)+tdlQRFixture(t, 2)), 0600); err != nil {
		t.Fatal(err)
	}
	var codes []QRCode
	acct, err := m.Login(context.Background(), LoginOptions{
		Mode: LoginModeQR,
		QR: func(_ context.Context, q QRCode) error {
			codes = append(codes, q)
			return nil
		},
	})
	if err != nil || acct.ID != 4242 {
		t.Fatalf("account = %+v, err = %v", acct, err)
	}
	if len(codes) != 2 || codes[0].Size != 41 || codes[1].Index != 1 || bytes.Equal(codes[0].PNG, codes[1].PNG) {
		t.Fatal("expected two distinct QR frames from the real PTY")
	}
}

func TestLoginPTYCancellation(t *testing.T) {
	m, _ := ptyTestManager(t, `
printf 'waiting\r\n'
sleep 30
`)
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(100 * time.Millisecond)
		cancel()
	}()
	start := time.Now()
	_, err := m.Login(ctx, LoginOptions{Mode: LoginModeCode, Phone: "+15551234567"})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel error = %v", err)
	}
	if elapsed := time.Since(start); elapsed > 4*time.Second {
		t.Fatalf("cancellation took %v", elapsed)
	}
}

func TestLoginDataLock(t *testing.T) {
	m, cfg := ptyTestManager(t, `
exit 0
`)
	f, err := lock(cfg.Data)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	m.dataLock = true
	spawned := false
	m.start = func(ctx context.Context, _ Config, _ LoginMode) (loginProcess, error) {
		spawned = true
		return newTestLoginProcess(ctx, func(*testLoginProcess) error { return nil }), nil
	}
	_, err = m.Login(context.Background(), LoginOptions{Mode: LoginModeQR, QR: func(context.Context, QRCode) error { return nil }})
	if !errors.Is(err, ErrDataLocked) || spawned {
		t.Fatalf("data lock error = %v, spawned = %v", err, spawned)
	}
}
