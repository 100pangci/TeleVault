package vault

import (
	"context"
	"errors"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestBrowserPromptServer is run only by Playwright's test binary. It serves
// the production handler with a login already in progress, substituting only
// the tdl process so the browser tests never need a real Telegram account.
func TestBrowserPromptServer(t *testing.T) {
	mode := os.Getenv("TV_TEST_PROMPT")
	if mode != "code" && mode != "qr" {
		t.Skip("Playwright fixture")
	}
	t.Setenv("TV_DATA", t.TempDir())
	m := &management{base: defaults(""), ctx: t.Context()}
	must(t, m.initAuth())
	must(t, m.load())
	m.state.Current.Step = 4
	m.rebuild()
	defer m.shutdown()
	manager := m.loginFlow.manager
	manager.checkVersion = nil
	manager.start = func(ctx context.Context, cfg Config, mode LoginMode) (loginProcess, error) {
		return newTestLoginProcess(ctx, func(p *testLoginProcess) error {
			if mode == LoginModeQR {
				white := strings.Repeat(" ", 29) + "\n"
				if err := p.emit(white + strings.Repeat(strings.Repeat("█", 29)+"\n", 13) + white + "\x1b[15A"); err != nil {
					return err
				}
				<-ctx.Done()
				return nil
			}
			for _, prompt := range []string{"Enter your phone number:", "Enter Code:", "Enter 2FA Password:"} {
				if err := p.emit("\r\n" + prompt); err != nil {
					return err
				}
				select {
				case <-ctx.Done():
					return ctx.Err()
				case answer := <-p.answers:
					if answer == "" {
						return errors.New("empty answer")
					}
				}
			}
			if err := os.MkdirAll(filepath.Dir(manager.sessionPath()), 0700); err != nil {
				return err
			}
			if err := os.WriteFile(manager.sessionPath(), []byte("test"), 0600); err != nil {
				return err
			}
			return p.emit("\r\nLogin successfully! ID: 4242, Username: browser_test\r\n")
		}), nil
	}
	m.loginFlow.start(m.ctx, mode)
	server := httptest.NewServer(m.handler())
	defer server.Close()
	fmt.Println(server.URL)
	done := make(chan struct{})
	go func() {
		var end [1]byte
		_, _ = os.Stdin.Read(end[:])
		close(done)
	}()
	defer server.CloseClientConnections()
	// Close the fixture when its Playwright parent closes stdin.
	select {
	case <-time.After(60 * time.Second):
	case <-done:
	}
}
