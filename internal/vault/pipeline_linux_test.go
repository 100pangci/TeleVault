package vault

import (
	"context"

	"os"
	"path/filepath"
	"televault/internal/storage"
	"testing"
)

// A deterministic child process exercises command execution and recovery without an account.
// This is not a recorded Telegram response or a real-network acceptance test.
func TestPipeline(t *testing.T) {
	root := t.TempDir()
	dir := func(n string) string { p := filepath.Join(root, n); must(t, os.Mkdir(p, 0700)); return p }
	stage, data, dest := dir("stage"), dir("data"), dir("archive")
	c := Config{Data: data, Stage: stage, TDL: filepath.Join(root, "fixture"), Namespace: "test", Socks: "socks5://127.0.0.1:1", MaxBytes: 1 << 20, Limit: 1, Threads: 1}
	must(t, os.WriteFile(c.TDL, []byte(`#!/bin/sh
set -eu
[ "$1" = --ns ] && [ "$2" = test ] && [ "$5" = --proxy ] && [ "$6" = socks5://127.0.0.1:1 ] || exit 3
while [ $# -gt 0 ]; do
 case $1 in
 -o) printf '%s' '{"id":123,"messages":[{"id":9,"file":"test.txt","raw":{"Media":{"Document":{"Size":3}}}}]}' > "$2"; exit 0;;
 -d) printf abc > "$2/123_9_test.txt.tmp"; mv "$2/123_9_test.txt.tmp" "$2/123_9_test.txt"; exit 0;;
 esac
 shift
done
exit 4
`), 0700))
	ctx := context.Background()
	q, e := openDB(filepath.Join(data, "queue.db"))
	must(t, e)
	defer q.Close()
	s := &service{Config: c, q: q}
	src, e := parse("https://t.me/c/123/9", false)
	must(t, e)
	_, e = q.add(1, "media", src, false)
	must(t, e)
	j, e := q.claim(false)
	must(t, e)
	must(t, s.process(ctx, j))
	j, e = q.claim(true)
	must(t, e)
	r := storage.Request{Task: j.ID, Name: "123_9_test.txt", Backend: "media"}
	must(t, q.QueryRow("SELECT name,sha,size FROM files WHERE job=?", j.ID).Scan(&r.Name, &r.SHA256, &r.Size))
	target := storage.Target{Name: "media", Path: dest, Strategy: "direct"}
	st, e := storage.Probe(target)
	must(t, e)
	must(t, s.writeFile(ctx, target, st.Identity, r, nil))
	must(t, s.archive(ctx, j))
	must(t, s.cleanup())
	j, e = q.get(j.ID)
	must(t, e)
	if j.State != "COMPLETED" {
		t.Fatal(j.State)
	}
	var matches int
	must(t, filepath.Walk(dest, func(path string, info os.FileInfo, e error) error {
		if e == nil && info.Mode().IsRegular() {
			b, _ := os.ReadFile(path)
			if string(b) == "abc" {
				matches++
			}
		}
		return e
	}))
	if matches != 1 {
		t.Fatal("wrong destination contents")
	}
}
