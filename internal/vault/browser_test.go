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

	"televault/internal/storage"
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
	refreshQR := make(chan struct{}, 1)
	qrFrames := []string{tdlQRFixture(t, 1), tdlQRFixture(t, 2)}
	manager.start = func(ctx context.Context, cfg Config, mode LoginMode) (loginProcess, error) {
		return newTestLoginProcess(ctx, func(p *testLoginProcess) error {
			if mode == LoginModeQR {
				if err := p.emit("Scan QR code with your Telegram app...\r\n" + qrFrames[0]); err != nil {
					return err
				}
				select {
				case <-ctx.Done():
					return nil
				case <-refreshQR:
					if err := p.emit(qrFrames[1]); err != nil {
						return err
					}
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
		defer close(done)
		var end [1]byte
		for {
			if _, err := os.Stdin.Read(end[:]); err != nil {
				return
			}
			if end[0] == 'r' {
				select {
				case refreshQR <- struct{}{}:
				default:
				}
			}
		}
	}()
	defer server.CloseClientConnections()
	// Close the fixture when its Playwright parent closes stdin.
	select {
	case <-time.After(60 * time.Second):
	case <-done:
	}
}

// Use the production API, database and decision logic. Only the mount probe
// is substituted so this fixture also runs outside Linux.
func TestBrowserStorageServer(t *testing.T) {
	if os.Getenv("TV_TEST_STORAGE") != "1" {
		t.Skip("Playwright fixture")
	}
	t.Setenv("TV_DATA", t.TempDir())
	m := &management{base: defaults(""), ctx: t.Context()}
	must(t, m.initAuth())
	m.base.Stage = t.TempDir()
	must(t, m.load())
	// Model an already-configured installation for daily management captures.
	m.state.Current.Step = 10
	m.eventsLog = newEventStore(m.base.Data)
	m.eventsLog.emit("service_start", "")
	for range 120 {
		m.eventsLog.emit("download_complete", "")
	}
	m.eventsLog.emit("archive_request", "")
	m.eventsLog.emit("proxy_error", "")
	m.rebuild()
	defer m.shutdown()
	s := m.s
	s.probeTarget = func(v storage.Target) (storage.Status, error) {
		return storage.Status{Identity: "cycle-" + v.Name, Ready: v.Name != "offline", Free: 9 << 30, Total: 10 << 30, Device: v.Device, FSType: v.FSType}, nil
	}
	targets := []storage.Target{
		{Name: "media", Path: "/archive/media", Strategy: "mount_confirm", Device: "8:1", FSType: "ext4"},
		{Name: "bulk", Path: "/archive/bulk", Strategy: "mount_confirm", Device: "8:2", FSType: "ext4"},
		{Name: "offline", Path: "/archive/offline", Strategy: "mount_auto", Device: "8:3", FSType: "xfs"},
	}
	must(t, s.saveTargets(targets))
	for _, item := range []struct{ name, target, state string }{{"clip.mp4", "media", "STAGED"}, {"photo.jpg", "media", "WAITING_FOR_VOLUME"}, {"album.zip", "bulk", "ARCHIVING"}, {"document.pdf", "bulk", "COMPLETED"}, {strings.Repeat("long-file-", 20) + ".mkv", "bulk", "COMPLETED"}} {
		j, e := s.q.add(9, item.target, Source{Peer: item.name}, false)
		must(t, e)
		if item.name == "clip.mp4" {
			dir := filepath.Join(s.Stage, j.ID)
			must(t, os.MkdirAll(dir, 0700))
			must(t, os.WriteFile(filepath.Join(dir, item.name), make([]byte, 1<<20), 0600))
		}
		_, e = s.q.Exec(`UPDATE jobs SET state=?,error=? WHERE id=?`, item.state, map[string]string{"photo.jpg": "confirm"}[item.name], j.ID)
		must(t, e)
		_, e = s.q.Exec(`INSERT INTO files(job,name,sha,size,receipt) VALUES(?,?,?,1048576,NULLIF(?,''))`, j.ID, item.name, strings.Repeat("a", 64), map[string]string{"COMPLETED": "done"}[item.state])
		must(t, e)
	}
	// Include a real deferred file so task-level refusal exercises the same
	// manifest and storage paths as a staged download.
	for _, item := range []struct{ peer, target, reason string }{{"declined-task", "bulk", "declined"}, {"offline-task", "offline", "storage"}} {
		j, e := s.q.add(9, item.target, Source{Peer: item.peer}, false)
		must(t, e)
		_, e = s.q.Exec(`UPDATE jobs SET state='WAITING_FOR_VOLUME',error=? WHERE id=?`, item.reason, j.ID)
		must(t, e)
		if item.reason == "declined" {
			_, e = s.q.Exec(`INSERT INTO files(job,name,sha,size) VALUES(?,?,?,1)`, j.ID, "deferred.mp4", strings.Repeat("b", 64))
			must(t, e)
		}
	}

	for i, id := range []string{"req-pending", "req-decline"} {
		v := targets[i]
		b, e := s.pending(v.Name)
		must(t, e)
		_, e = s.q.Exec(`INSERT INTO archive_requests(target,id,identity,manifest,state) VALUES(?,?,?,?,'pending')`, v.Name, id, s.probe(v).Identity, b.hash())
		must(t, e)
	}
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
	select {
	case <-time.After(60 * time.Second):
	case <-done:
	}
}
