package vault

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-telegram/bot"
	"golang.org/x/sys/unix"
	"televault/internal/storage"
)

// Run under unshare in a private, disposable user and mount namespace.
func TestDetachDuringCopy(t *testing.T) {
	if os.Getenv("TV_TEST_DETACH") != "1" {
		t.Skip("requires an isolated user namespace")
	}
	dir, stage, data := t.TempDir(), t.TempDir(), t.TempDir()
	target := storage.Target{Name: "media", Path: dir, Strategy: "mount_auto", FSType: "tmpfs"}
	if st, e := storage.Probe(target); e != nil || st.Ready {
		t.Fatalf("underlying directory accepted: %+v %v", st, e)
	}
	must(t, unix.Mount("tmpfs", dir, "tmpfs", unix.MS_NOSUID|unix.MS_NODEV, "size=16m"))
	mounted := true
	defer func() {
		if mounted {
			_ = unix.Unmount(dir, unix.MNT_DETACH)
		}
	}()
	st, e := storage.Probe(target)
	must(t, e)
	if !st.Ready {
		t.Fatal(st)
	}
	target.Device = st.Device
	id := "0123456789abcdef0123456789abcdef"
	must(t, os.Mkdir(filepath.Join(stage, id), 0700))
	src := filepath.Join(stage, id, "media.dat")
	must(t, os.WriteFile(src, make([]byte, 4<<20), 0600))
	f, e := digest(src)
	must(t, e)
	r := storage.Request{Task: id, Backend: target.Name, Name: f.Name, SHA256: f.SHA, Size: f.Size}
	receipt, e := storage.ArchiveProgress(t.Context(), stage, data, target, st.Identity, r, func(n int64) {
		if mounted && n > 0 {
			must(t, unix.Unmount(dir, unix.MNT_DETACH))
			mounted = false
		}
	})
	if mounted || e == nil || receipt != "" {
		t.Fatalf("unexpected result after detach: %q %v", receipt, e)
	}
	files, e := os.ReadDir(dir)
	must(t, e)
	if len(files) != 0 {
		t.Fatal("wrote into underlying directory")
	}
	got, e := digest(src)
	must(t, e)
	if got != f {
		t.Fatal("lost staging")
	}
}

// Run only in the throwaway scratch image created by tests/archive-linux.sh.
func TestRealMountConfirmation(t *testing.T) {
	if os.Getenv("TV_TEST_TMPFS") != "1" {
		t.Skip("requires disposable /archive/disk tmpfs")
	}
	ctx := t.Context()
	target := storage.Target{Name: "media", Path: "/archive/disk", Strategy: "mount_confirm", FSType: "tmpfs", Device: "0:0"}
	st, e := storage.Probe(target)
	must(t, e)
	if st.FSType != "tmpfs" || st.Device == "" {
		t.Fatalf("unexpected mount: %+v", st)
	}
	target.Device = st.Device
	var sent, deleted, progressSent, progressEdited, complete, grouped atomic.Int32
	var deliveredMS atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/sendMessage"):
			body := r.FormValue("text")
			if strings.Contains(body, "Archive to ") {
				id := 16 + sent.Add(1)
				if !strings.Contains(body, "first.txt") || !strings.Contains(body, "third.txt") {
					t.Error("missing aggregated file names")
				}
				fmt.Fprintf(w, `{"ok":true,"result":{"message_id":%d}}`, id)
			} else {
				progressSent.Add(1)
				if !strings.Contains(body, "0%") || !strings.Contains(body, "0 / 3") {
					t.Error("missing initial archive progress", body)
				}
				// Simulate Telegram taking longer than the entire undo window.
				time.Sleep(5100 * time.Millisecond)
				deliveredMS.Store(time.Now().UnixMilli())
				fmt.Fprint(w, `{"ok":true,"result":{"message_id":19}}`)
			}
		case strings.HasSuffix(r.URL.Path, "/editMessageText"):
			if r.FormValue("message_id") != "19" {
				t.Error("edited wrong progress card")
			}
			progressEdited.Add(1)
			body := r.FormValue("text")
			if strings.Contains(body, "All archive tasks completed") {
				complete.Add(1)
				if !strings.Contains(body, "100%") || !strings.Contains(body, "3 / 3") || !strings.Contains(body, "2 / 2") {
					t.Error("incorrect final progress", body)
				}
			} else if !strings.Contains(body, "2 / 3") || !strings.Contains(body, "1 / 2") {
				t.Error("incorrect intermediate progress", body)
			}
			fmt.Fprint(w, `{"ok":true,"result":true}`)
		case strings.HasSuffix(r.URL.Path, "/deleteMessages"):
			if r.FormValue("chat_id") != "9" || r.FormValue("message_ids") != "[1,2]" {
				t.Error("deleted wrong task cards")
			}
			grouped.Add(1)
			fmt.Fprint(w, `{"ok":true,"result":true}`)
		case strings.HasSuffix(r.URL.Path, "/deleteMessage"):
			id := 16 + deleted.Add(1)
			if r.FormValue("chat_id") != "9" || r.FormValue("message_id") != fmt.Sprint(id) {
				t.Error("attempted to delete the wrong prompt")
			}
			fmt.Fprint(w, `{"ok":true,"result":true}`)
		default:
			t.Errorf("unexpected method %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	client, e := bot.New("123456:test", bot.WithSkipGetMe(), bot.WithServerURL(server.URL))
	must(t, e)
	data := t.TempDir()
	q, e := openDB(filepath.Join(data, "tasks.db"))
	must(t, e)
	defer q.Close()
	s := &service{Config: Config{Data: data, Stage: t.TempDir(), Owner: 9, Backend: "media"}, q: q, bot: client}
	s.online.Store(true)
	must(t, s.saveTargets([]storage.Target{target}))
	j, e := q.add(9, "media", Source{Peer: "example"}, false)
	must(t, e)
	_, e = q.Exec(`UPDATE jobs SET state='DOWNLOADING' WHERE id=?`, j.ID)
	must(t, e)
	dir := filepath.Join(s.Stage, j.ID)
	must(t, os.Mkdir(dir, 0700))
	var files []file
	for _, name := range []string{"first.txt", "second.txt"} {
		path := filepath.Join(dir, name)
		must(t, os.WriteFile(path, []byte(name), 0600))
		f, e := digest(path)
		must(t, e)
		files = append(files, f)
	}
	must(t, q.stage(j, files))
	second, e := q.add(9, "media", Source{Peer: "second"}, false)
	must(t, e)
	_, e = q.Exec(`UPDATE jobs SET state='DOWNLOADING' WHERE id=?`, second.ID)
	must(t, e)
	dir2 := filepath.Join(s.Stage, second.ID)
	must(t, os.Mkdir(dir2, 0700))
	name2 := "third.txt"
	must(t, os.WriteFile(filepath.Join(dir2, name2), []byte(name2), 0600))
	f2, e := digest(filepath.Join(dir2, name2))
	must(t, e)
	must(t, q.stage(second, []file{f2}))
	_, e = q.Exec(`UPDATE jobs SET msg=CASE WHEN id=? THEN 1 ELSE 2 END WHERE id IN (?,?)`, j.ID, j.ID, second.ID)
	must(t, e)
	j, e = q.claim(true)
	must(t, e)
	if !errors.Is(s.archive(ctx, j), errAwaitingConfirmation) || sent.Load() != 1 {
		t.Fatalf("expected one prompt, got %d", sent.Load())
	}
	if entries, err := os.ReadDir(target.Path); err != nil || len(entries) != 0 {
		t.Fatal("wrote before confirmation")
	}
	c, e := s.request(j.Backend)
	must(t, e)
	must(t, s.decide(ctx, "storage_decline", c.ID))
	for range 2 {
		if !errors.Is(s.archive(ctx, j), errArchiveDeclined) || sent.Load() != 1 {
			t.Fatal("decline not respected")
		}
	}
	if entries, err := os.ReadDir(target.Path); err != nil || len(entries) != 0 {
		t.Fatal("wrote after decline")
	}
	s.cleanArchivePrompts(ctx, "")
	if deleted.Load() != 1 {
		t.Fatal("declined prompt not removed")
	}
	must(t, s.decide(ctx, "storage_retry", c.ID))
	if !errors.Is(s.archive(ctx, j), errAwaitingConfirmation) || sent.Load() != 2 {
		t.Fatal("retry did not request confirmation")
	}
	c, e = s.request(j.Backend)
	must(t, e)
	m := archiveCallback(client, c.ID, "storage_confirm", 18, s.Owner).CallbackQuery.Message.Message
	must(t, s.decideArchiveCallback(ctx, client, m, "storage_confirm", c.ID))
	if !errors.Is(s.archive(ctx, j), errArchiveGrace) {
		t.Fatal("preclaimed job bypassed Telegram delivery")
	}
	s.refreshArchiveRuns(ctx)
	c, e = s.request(j.Backend)
	must(t, e)
	if deliveredMS.Load() == 0 || c.UndoUntilMS < deliveredMS.Load()+5000 {
		t.Fatal("Telegram latency shortened the undo window", c)
	}
	s.cleanGroupedArchiveCards(ctx)
	s.cleanArchivePrompts(ctx, "")
	if progressSent.Load() != 1 || grouped.Load() != 1 {
		t.Fatal("missing aggregate progress or task cleanup")
	}
	if deleted.Load() != 2 {
		t.Fatal("approved prompt not removed")
	}
	// The first job was claimed before confirmation. Even tiny files must
	// not reach the destination until the initial window has elapsed.
	if !errors.Is(s.archive(ctx, j), errArchiveGrace) {
		t.Fatal("pre-claimed job bypassed the undo window")
	}
	if entries, err := os.ReadDir(target.Path); err != nil || len(entries) != 0 {
		t.Fatal("wrote during the undo window", entries, err)
	}
	wait(ctx, time.Until(time.UnixMilli(c.UndoUntilMS)))
	must(t, s.archive(ctx, j))
	s.refreshArchiveRuns(ctx)
	if complete.Load() != 0 || progressEdited.Load() != 1 {
		t.Fatal("batch completed before second job")
	}
	second, e = q.claim(true)
	must(t, e)
	must(t, s.archive(ctx, second))
	s.refreshArchiveRuns(ctx)
	s.refreshArchiveRuns(ctx)
	if complete.Load() != 1 || progressSent.Load() != 1 || progressEdited.Load() != 2 {
		t.Fatal("missing single batch completion summary")
	}
	entries, e := os.ReadDir(target.Path)
	must(t, e)
	if len(entries) != 3 {
		t.Fatalf("expected exactly three flat archive files: %v", entries)
	}
	for _, entry := range entries {
		if entry.IsDir() {
			t.Fatalf("unexpected task subdirectory: %s", entry.Name())
		}
	}
	var receipt2 string
	must(t, q.QueryRow(`SELECT receipt FROM files WHERE job=? AND name=?`, second.ID, f2.Name).Scan(&receipt2))
	if !storage.MatchesReceipt(receipt2, storage.Request{Task: second.ID, Backend: second.Backend, Name: f2.Name, Size: f2.Size, SHA256: f2.SHA}) {
		t.Fatal("second task receipt mismatch")
	}
	got2, e := os.ReadFile(filepath.Join(target.Path, f2.Name))
	must(t, e)
	if string(got2) != name2 {
		t.Fatal("second file mismatched")
	}

	for _, f := range files {
		got, e := os.ReadFile(filepath.Join(target.Path, f.Name))
		must(t, e)
		if string(got) != f.Name {
			t.Fatal("archive content mismatch")
		}
		var receipt string
		must(t, q.QueryRow(`SELECT receipt FROM files WHERE job=? AND name=?`, j.ID, f.Name).Scan(&receipt))
		if !storage.MatchesReceipt(receipt, storage.Request{Task: j.ID, Backend: j.Backend, Name: f.Name, Size: f.Size, SHA256: f.SHA}) {
			t.Fatal("receipt mismatch")
		}
		must(t, s.cleanup())
	}
	must(t, s.cleanup())
	if _, e = os.Stat(dir2); !os.IsNotExist(e) {
		t.Fatal("second staging retained")
	}
	if _, e = os.Stat(dir); !os.IsNotExist(e) || sent.Load() != 2 {
		t.Fatal("cleanup or grant consumption failed")
	}
}
