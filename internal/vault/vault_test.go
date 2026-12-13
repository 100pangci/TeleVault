package vault

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

func must(t *testing.T, e error) {
	t.Helper()
	if e != nil {
		t.Fatal(e)
	}
}
func TestLinks(t *testing.T) {
	for _, raw := range []string{"https://t.me/abcd/5", "https://t.me/c/12345/5", "https://t.me/c/12345/2/5", "https://t.me/test_name/2/5"} {
		s, e := parse(raw, false)
		must(t, e)
		if s.First != 5 {
			t.Fatal(s)
		}
	}
	for _, raw := range []string{"https://t.me/abcd", "https://t.me.evil.org/foo/5", "https://t.me/abcd/5?url=file:", "https://t.me/+secret/4", "https://t.me/abcd/2147483648", "https://t.me/abcd/1 --debug"} {
		if _, e := parse(raw, false); e == nil {
			t.Fatal(raw)
		}
	}
	for _, raw := range []string{"https://t.me/abcd 2 1", "https://t.me/abcd 1 20000", "https://t.me/abcd 1 2 --debug"} {
		if _, e := parse(raw, true); e == nil {
			t.Fatal(raw)
		}
	}
	s, e := parse("https://t.me/c/12345/77 2024-01-01 2024-01-02 jpg,mp4", true)
	must(t, e)
	if s.Topic != 77 || s.Last-s.First != 172799 || !strings.Contains(strings.Join(s.exportArgs("out"), " "), "--topic 77") {
		t.Fatal(s)
	}
}
func TestAuthAndForward(t *testing.T) {
	b, e := bot.New("123456:test", bot.WithSkipGetMe())
	must(t, e)
	s := service{Config: Config{Users: []int64{8}, Owner: 8}, bot: b, username: "test_bot"}
	if s.allows(9, 9) || s.allows(8, -100) || !s.allows(8, 8) {
		t.Fatal("bad ACL")
	}
	m := &models.Message{From: &models.User{ID: 8}, Chat: models.Chat{ID: 8, Type: models.ChatTypePrivate}, ID: 111, Date: 123, Document: &models.Document{FileName: "big.mp4", FileSize: 1000000000}}
	src, e := s.forward(m)
	must(t, e)
	var x exported
	must(t, json.Unmarshal([]byte(`{"id":123456,"messages":[{"id":222,"file":"big.mp4","date":123,"raw":{"Out":true,"Media":{"Document":{"Size":1000000000}}}}]}`), &x))
	p, e := src.selectMedia(x)
	must(t, e)
	if p.Messages[0].ID != 222 {
		t.Fatal("Bot API ID reused")
	}
	x.Messages = append(x.Messages, x.Messages[0])
	if _, e = src.selectMedia(x); e == nil {
		t.Fatal("accepted ambiguous forward")
	}
	x.Messages = x.Messages[:1]
	x.Messages[0].Raw.Noforwards = true
	if _, e = src.selectMedia(x); e == nil {
		t.Fatal("protected media")
	}
}
func TestRecovery(t *testing.T) {
	path := filepath.Join(t.TempDir(), "db")
	q, e := openDB(path)
	must(t, e)
	src, _ := parse("https://t.me/abcd/8", false)
	j, e := q.add(1, "media", src, true)
	must(t, e)
	if _, e = q.claim(false); e != sql.ErrNoRows {
		t.Fatal("unconfirmed claim")
	}
	if q.control(2, j.ID, "confirm") == nil {
		t.Fatal("unauthorized")
	}
	must(t, q.control(1, j.ID, "confirm"))
	var n atomic.Int32
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if _, err := q.claim(false); err == nil {
				n.Add(1)
			}
		})
	}
	wg.Wait()
	if n.Load() != 1 {
		t.Fatal(n.Load())
	}
	must(t, q.control(1, j.ID, "pause"))
	if e = q.stage(j, []file{{"one", "sha", 1}}); e == nil {
		t.Fatal("stale completion")
	}
	must(t, q.control(1, j.ID, "resume"))
	_, e = q.claim(false)
	must(t, e)
	must(t, q.Close())
	q, e = openDB(path)
	must(t, e)
	defer q.Close()
	j2, e := q.claim(false)
	must(t, e)
	if j.ID != j2.ID {
		t.Fatal("recovery")
	}
	dup, e := q.add(1, "media", src, false)
	must(t, e)
	if dup.ID != j.ID {
		t.Fatal("dedup")
	}
	_, e = q.Exec("UPDATE jobs SET state='DOWNLOADING'")
	must(t, e)
	must(t, q.stage(j, []file{{"one", "hash", 1}}))
	_, e = q.claim(true)
	must(t, e)
	must(t, q.Close())
	q, e = openDB(path)
	must(t, e)
	defer q.Close()
	j, e = q.claim(true)
	must(t, e)
	s := service{q: q}
	if s.archive(t.Context(), j) == nil {
		t.Fatal("completed without receipt")
	}
}
func TestCleanupAfterCommit(t *testing.T) {
	dir := t.TempDir()
	q, e := openDB(filepath.Join(dir, "db"))
	must(t, e)
	defer q.Close()
	s := service{q: q, Config: Config{Stage: dir, Data: dir}}
	j, e := q.add(1, "media", Source{}, false)
	must(t, e)
	d := filepath.Join(dir, j.ID)
	must(t, os.Mkdir(d, 0700))
	p := filepath.Join(d, "test")
	must(t, os.WriteFile(p, []byte("abc"), 0600))
	f, e := digest(p)
	must(t, e)
	_, e = q.Exec("UPDATE jobs SET state='DOWNLOADING'")
	must(t, e)
	must(t, q.stage(j, []file{f}))
	j, e = q.claim(true)
	must(t, e)
	if s.cleanup() == nil {
		t.Fatal("deleted early")
	}
	_, e = q.Exec("UPDATE files SET receipt='ok'")
	must(t, e)
	must(t, s.archive(t.Context(), j))
	must(t, s.cleanup())
	if _, e = os.Stat(p); !os.IsNotExist(e) {
		t.Fatal("not cleaned")
	}
}
func TestNoDirect(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { t.Error("direct request escaped proxy") }))
	defer target.Close()
	l, e := net.Listen("tcp", "127.0.0.1:0")
	must(t, e)
	l.Close()
	c := Config{Socks: "socks5://" + l.Addr().String()}
	if _, err := c.httpClient().Get(target.URL); err == nil {
		t.Fatal("direct fallback")
	}
}
func TestOutput(t *testing.T) {
	dir := t.TempDir()
	p := plan{123, []item{{1, "a", "message", 3}}}
	for _, name := range []string{"123_1_a.tmp", "124_1_a", "123_1_a"} {
		path := filepath.Join(dir, name)
		must(t, os.WriteFile(path, []byte("abc"), 0600))
		_, e := validateFiles(dir, p)
		if (e == nil) != (name == "123_1_a") {
			t.Fatal(name, e)
		}
		must(t, os.Remove(path))
	}
}
func TestOfficialCLI(t *testing.T) {
	path := os.Getenv("TDL_TEST_BINARY")
	if path == "" {
		t.Skip("set TDL_TEST_BINARY for signed-off release binary")
	}
	c := Config{TDL: path, Data: t.TempDir(), Namespace: "compat", Threads: 2, Limit: 1, Socks: "socks5://127.0.0.1:1"}
	_, e := c.Version(t.Context())
	must(t, e)
	for _, options := range [][]string{{"dl", "--restart", "--skip-same", "--help"}, {"chat", "export", "--raw", "--with-content", "--help"}, {"login", "-T", "qr", "--help"}} {
		b, err := c.command(t.Context(), options...).CombinedOutput()
		if err != nil {
			t.Fatal(fmt.Sprint(err), string(b))
		}
	}
	b, e := c.command(t.Context(), "dl", "--restart", "--continue").CombinedOutput()
	if e == nil || !strings.Contains(string(b), "continue restart") {
		t.Fatal("incompatible resume flags")
	}
}
