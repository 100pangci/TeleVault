package vault

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestLifetimeTotals(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tasks.db")
	q, e := openDB(path)
	must(t, e)
	assert := func(want usageTotals) {
		t.Helper()
		got, e := q.totals()
		must(t, e)
		if got != want {
			t.Fatalf("got %+v want %+v", got, want)
		}
	}
	assert(usageTotals{"0", "0", "0", "0"})
	add := func(id string, state State) job {
		j, e := q.add(1, "media", Source{Peer: id}, false)
		must(t, e)
		_, e = q.Exec("UPDATE jobs SET state=? WHERE id=?", state, j.ID)
		must(t, e)
		return j
	}
	// No files are recorded for failed or paused downloads.
	add("failed", StateFailed)
	add("paused", StatePaused)
	assert(usageTotals{"0", "0", "0", "0"})
	j := add("multi", StateDownloading)
	fs := []file{{"a", "a", 9223372036854775807}, {"b", "b", 1}}
	// Individual size is int64; the cumulative total may exceed it.
	// Use independent completed tasks to avoid unrealistic per-job overflow.
	must(t, q.stage(j, fs[:1]))
	k := add("single", StateDownloading)
	must(t, q.stage(k, fs[1:]))
	l := add("three", StateDownloading)
	must(t, q.stage(l, []file{{"c", "c", 1}, {"d", "d", 2}}))
	assert(usageTotals{"9223372036854775811", "4", "0", "0"})
	if e = q.stage(j, fs[:1]); e == nil {
		t.Fatal("duplicate staged file accepted")
	}
	_, e = q.Exec("UPDATE jobs SET state='WAITING_FOR_VOLUME',error='declined' WHERE id=?", j.ID)
	must(t, e)
	assert(usageTotals{"9223372036854775811", "4", "0", "0"})
	_, e = q.Exec("UPDATE files SET receipt='verified',cleaned=1 WHERE job=?", j.ID)
	must(t, e)
	assert(usageTotals{"9223372036854775811", "4", "9223372036854775807", "1"})
	must(t, q.Close())
	q, e = openDB(path)
	must(t, e)
	assert(usageTotals{"9223372036854775811", "4", "9223372036854775807", "1"})
	must(t, q.Close())
	if _, e = q.totals(); e == nil {
		t.Fatal("closed database reported successful totals")
	}
}
func TestEventStoreRotationAndFilters(t *testing.T) {
	data := t.TempDir()
	s := newEventStore(data)
	s.limit = 1200
	var wg sync.WaitGroup
	for i := range 4 {
		wg.Go(func() {
			for range 30 {
				s.emit("download_complete", fmt.Sprintf("%032x", i))
				if _, e := s.query(logQuery{Limit: 2}, false); e != nil {
					t.Error(e)
				}
			}
		})
	}
	wg.Wait()
	for i := range eventFileCount {
		info, e := os.Stat(s.path(i))
		must(t, e)
		if info.Size() > s.limit {
			t.Fatal("log size limit", info.Size())
		}
	}
	entries, e := os.ReadDir(s.dir)
	must(t, e)
	if len(entries) != eventFileCount {
		t.Fatal("rotation", len(entries))
	}
	latest, e := s.query(logQuery{Limit: 3}, false)
	must(t, e)
	if len(latest.Entries) != 3 || !latest.More {
		t.Fatal(latest)
	}
	older, e := s.query(logQuery{Before: latest.Entries[0].ID, Limit: 3}, false)
	must(t, e)
	if len(older.Entries) != 3 || older.Entries[2].ID >= latest.Entries[0].ID {
		t.Fatal(older)
	}
	s.emit("config_save", "secret-token")
	s.emit("unknown-event", "secret-token")
	s.limited("bot_error", "")
	s.limited("bot_error", "")
	next, e := s.query(logQuery{After: latest.Cursor, Limit: 1}, false)
	must(t, e)
	if len(next.Entries) != 1 || !next.More || next.Entries[0].Event != "config_save" {
		t.Fatal(next)
	}
	next, e = s.query(logQuery{After: next.Cursor}, false)
	must(t, e)
	if len(next.Entries) != 1 || next.Entries[0].Event != "bot_error" {
		t.Fatal(next)
	}
	filtered, e := s.query(logQuery{Module: "telegram", Level: "WARN", Search: "unavailable"}, true)
	must(t, e)
	if len(filtered.Entries) != 1 {
		t.Fatal(filtered)
	}
	filtered, e = s.query(logQuery{Since: time.Now().Add(time.Hour).Format(time.RFC3339)}, false)
	must(t, e)
	if len(filtered.Entries) != 0 {
		t.Fatal(filtered)
	}
	for _, q := range []logQuery{{Level: "DEBUG"}, {Module: "../"}, {Module: "system|proxy"}, {Limit: 201}, {Before: 1, After: 1}, {Since: "invalid"}} {
		if _, e = s.query(q, false); e == nil {
			t.Fatal(q)
		}
	}
	// Recover intact records after a partially written line, and only permit
	// catalog messages even if a segment was externally tampered with.
	f, e := os.OpenFile(s.path(0), os.O_APPEND|os.O_WRONLY, 0600)
	must(t, e)
	_, e = f.WriteString(`{"Timestamp":"partial`)
	must(t, e)
	must(t, f.Close())
	s = newEventStore(data)
	s.limit = 1200
	s.emit("service_start", "")
	result, e := s.query(logQuery{Search: "management service"}, true)
	must(t, e)
	if len(result.Entries) != 1 {
		t.Fatal(result)
	}
	out, e := s.query(logQuery{}, true)
	must(t, e)
	b, e := json.Marshal(out)
	must(t, e)
	if strings.Contains(string(b), "secret-token") || strings.Contains(string(b), "unknown-event") {
		t.Fatal("secret or unknown event exposed")
	}
}

func TestEventStoreReadRevalidatesCatalog(t *testing.T) {
	data := t.TempDir()
	s := newEventStore(data)
	raw := systemEvent{ID: 1, Timestamp: time.Now(), Event: "config_save", Level: "<script>", Module: "secret", Message: "<img src=x onerror=alert(1)>", TaskID: "secret-token"}
	b, e := json.Marshal(raw)
	must(t, e)
	must(t, os.WriteFile(s.path(0), append(b, '\n'), 0600))
	s = newEventStore(data)
	p, e := s.query(logQuery{}, true)
	must(t, e)
	if len(p.Entries) != 1 || p.Entries[0].Message != "Configuration saved" || p.Entries[0].TaskID != "" || p.Entries[0].Module != "system" || p.Entries[0].Level != "INFO" {
		t.Fatal(p)
	}
}
