package vault

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
)

func exportMsg(id int, file string, size int64, date int, text string, out, noforward, photo bool) string {
	photoJSON := "null"
	if photo {
		photoJSON = `[{}]`
	}
	return fmt.Sprintf(`{"id":%d,"file":%q,"date":%d,"text":%q,"raw":{"Out":%t,"Noforwards":%t,"Media":{"Document":{"Size":%d},"Photo":%s}}}`,
		id, file, date, text, out, noforward, size, photoJSON)
}

func exportMessages(t *testing.T, botID int64, msgs ...string) exported {
	t.Helper()
	body := fmt.Sprintf(`{"id":%d,"messages":[%s]}`, botID, strings.Join(msgs, ","))
	var x exported
	must(t, json.Unmarshal([]byte(body), &x))
	return x
}

func TestTaskStoreLifecycle(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "tasks.db")
	stage := filepath.Join(dir, "stage")
	must(t, os.Mkdir(stage, 0700))
	q, e := openDB(dbPath)
	must(t, e)
	must(t, q.Close())
	store, e := OpenTaskStore(dbPath, stage, "media")
	must(t, e)
	defer store.Close()

	src, e := parse("https://t.me/channel/42", false)
	must(t, e)
	task, e := store.Submit(t.Context(), 7, src, false)
	must(t, e)
	if task.State != StateQueued || task.User != 7 || task.Backend != "media" || task.Percent != -1 {
		t.Fatal(task)
	}
	dup, e := store.Submit(t.Context(), 7, src, false)
	must(t, e)
	if dup.ID != task.ID {
		t.Fatal("dedup")
	}
	list, e := store.List(t.Context(), TaskFilter{User: 7})
	must(t, e)
	if len(list) != 1 || list[0].ID != task.ID {
		t.Fatal(list)
	}
	if _, e = store.Get(t.Context(), 8, task.ID); ErrorCodeOf(e) != CodeNotFound {
		t.Fatal(e)
	}
	if _, e = store.Get(t.Context(), 0, task.ID); e != nil {
		t.Fatal(e)
	}
	paused, e := store.Control(t.Context(), 7, task.ID, ActionPause)
	must(t, e)
	if paused.State != StatePaused {
		t.Fatal(paused.State)
	}
	if _, e = store.Control(t.Context(), 7, task.ID, ActionPause); ErrorCodeOf(e) != CodeConflict {
		t.Fatal(e)
	}
	resumed, e := store.Control(t.Context(), 7, task.ID, ActionResume)
	must(t, e)
	if resumed.State != StateQueued {
		t.Fatal(resumed.State)
	}
	cancelled, e := store.Control(t.Context(), 7, task.ID, ActionCancel)
	must(t, e)
	if cancelled.State != StateCancelled {
		t.Fatal(cancelled.State)
	}

	taskDir := filepath.Join(stage, task.ID)
	must(t, os.MkdirAll(taskDir, 0700))
	must(t, os.WriteFile(filepath.Join(taskDir, "one.bin"), []byte("abc"), 0600))
	must(t, os.WriteFile(filepath.Join(dir, task.ID+".json"), []byte("{}"), 0600))
	if _, e = store.Clean(t.Context(), 7, []string{task.ID}); ErrorCodeOf(e) != CodeConflict {
		t.Fatalf("cross-process cancel grace: %v", e)
	}
	_, e = store.q.Exec(`UPDATE jobs SET cancelled_at=unixepoch()-20 WHERE id=?`, task.ID)
	must(t, e)
	must(t, store.q.reserveClean(t.Context(), task.ID))
	if _, e = store.Control(t.Context(), 7, task.ID, ActionRetry); ErrorCodeOf(e) != CodeConflict {
		t.Fatalf("retry raced with clean: %v", e)
	}
	if _, e = store.Clean(t.Context(), 7, []string{task.ID}); ErrorCodeOf(e) != CodeConflict {
		t.Fatalf("duplicate clean reservation: %v", e)
	}
	store.q.releaseClean(t.Context(), task.ID)
	res, e := store.Clean(t.Context(), 7, []string{task.ID})
	must(t, e)
	if res.Tasks != 1 || res.Files != 1 || res.Bytes != 3 {
		t.Fatal(res)
	}
	if _, e = os.Stat(taskDir); !os.IsNotExist(e) {
		t.Fatal("staging remains")
	}
	if _, e = os.Stat(filepath.Join(dir, task.ID+".json")); !os.IsNotExist(e) {
		t.Fatal("manifest remains")
	}
	got, e := store.Get(t.Context(), 7, task.ID)
	must(t, e)
	if !got.Cleaned || got.Bytes != 0 {
		t.Fatal(got)
	}
	res, e = store.Clean(t.Context(), 7, []string{task.ID})
	must(t, e)
	if res.Tasks != 1 || res.Files != 0 || res.Bytes != 0 {
		t.Fatal(res)
	}
	retried, e := store.Control(t.Context(), 7, task.ID, ActionRetry)
	must(t, e)
	if retried.State != StateQueued || retried.Cleaned {
		t.Fatal(retried)
	}
	if _, e = store.Control(t.Context(), 7, task.ID, ActionArchive); ErrorCodeOf(e) != CodeConflict {
		t.Fatal(e)
	}
	_, e = store.q.Exec(`UPDATE jobs SET state='STAGED',due=unixepoch()+3600 WHERE id=?`, task.ID)
	must(t, e)
	arch, e := store.Control(t.Context(), 7, task.ID, ActionArchive)
	must(t, e)
	if arch.State != StateStaged {
		t.Fatal(arch.State)
	}
	claimed, e := store.q.claim(true)
	must(t, e)
	if claimed.ID != task.ID || claimed.State != StateArchiving {
		t.Fatal(claimed)
	}
	_, e = store.q.Exec(`UPDATE jobs SET state='FAILED' WHERE id=?`, task.ID)
	must(t, e)
	failed, e := store.List(t.Context(), TaskFilter{User: 7, States: []State{StateFailed}})
	must(t, e)
	if len(failed) != 1 {
		t.Fatal(failed)
	}
	all, e := store.List(t.Context(), TaskFilter{User: 0, Limit: 5})
	must(t, e)
	if len(all) != 1 {
		t.Fatal(all)
	}
	if _, e = store.List(t.Context(), TaskFilter{User: 7, States: []State{"BOGUS"}}); ErrorCodeOf(e) != CodeInvalid {
		t.Fatal(e)
	}
}

func TestTaskStoreCleanGuards(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "tasks.db")
	q, e := openDB(dbPath)
	must(t, e)
	must(t, q.Close())
	store, e := OpenTaskStore(dbPath, dir, "media")
	must(t, e)
	defer store.Close()
	src, e := parse("https://t.me/channel/9", false)
	must(t, e)
	task, e := store.Submit(t.Context(), 7, src, false)
	must(t, e)
	if _, e = store.Clean(t.Context(), 7, []string{task.ID}); ErrorCodeOf(e) != CodeConflict {
		t.Fatal("active task cleaned")
	}
	if _, e = store.Clean(t.Context(), 8, []string{task.ID}); ErrorCodeOf(e) != CodeNotFound {
		t.Fatal("foreign task cleaned")
	}
	if _, e = store.Clean(t.Context(), 7, nil); ErrorCodeOf(e) != CodeInvalid {
		t.Fatal("empty selection")
	}
	if _, e = store.Clean(t.Context(), 7, []string{"../escape"}); ErrorCodeOf(e) != CodeInvalid {
		t.Fatal("invalid id")
	}
	if _, e = OpenTaskStore("relative.db", dir); e == nil {
		t.Fatal("relative database path accepted")
	}
	if _, e = OpenTaskStore(dbPath, "relative"); e == nil {
		t.Fatal("relative stage path accepted")
	}
	if _, e = OpenTaskStore(dbPath, dir, "../bad"); e == nil {
		t.Fatal("invalid backend accepted")
	}
}

func TestQueueMigration(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "v1.db")
	p := filepath.ToSlash(path)
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	u := url.URL{Scheme: "file", Path: p}
	db, e := sql.Open("sqlite", u.String()+"?_pragma=busy_timeout(5000)")
	must(t, e)
	_, e = db.Exec(`BEGIN IMMEDIATE;
CREATE TABLE jobs(id TEXT PRIMARY KEY,seq INTEGER NOT NULL,user INTEGER NOT NULL,backend TEXT NOT NULL,source BLOB NOT NULL,key TEXT NOT NULL,msg INTEGER DEFAULT 0,state TEXT CHECK(state IN ('CONFIRM','QUEUED','RESOLVING','DOWNLOADING','RETRY_WAIT','PAUSED','FAILED','CANCELLED','STAGED','WAITING_FOR_VOLUME','ARCHIVING','COMPLETED')) NOT NULL,attempts INTEGER DEFAULT 0,due INTEGER DEFAULT 0,bytes INTEGER DEFAULT 0,total INTEGER DEFAULT 0) STRICT;
CREATE UNIQUE INDEX dedup ON jobs(key) WHERE state NOT IN ('CANCELLED','FAILED');
CREATE INDEX pending ON jobs(state,due);
CREATE TABLE files(job TEXT REFERENCES jobs(id),name TEXT,sha TEXT NOT NULL,size INTEGER NOT NULL,receipt TEXT,cleaned INTEGER DEFAULT 0,PRIMARY KEY(job,name)) STRICT;
PRAGMA application_id=1414941780;PRAGMA user_version=1;
COMMIT;`)
	must(t, e)
	_, e = db.Exec(`INSERT INTO jobs(id,seq,user,backend,source,key,state)VALUES(?,?,?,?,?,?,?)`,
		"deadbeef", time.Now().UnixNano(), 7, "media", []byte(`{"Peer":"chan","First":1,"Last":1,"Mode":"id"}`), "k1", "QUEUED")
	must(t, e)
	_, e = db.Exec(`INSERT INTO jobs(id,seq,user,backend,source,key,state)VALUES(?,?,?,?,?,?,?)`,
		"cafebabe", time.Now().UnixNano()+1, 7, "media", []byte(`{"Peer":"chan","First":2,"Last":2,"Mode":"id"}`), "k2", "DOWNLOADING")
	must(t, e)
	must(t, db.Close())

	// A shared store must not requeue work owned by a running bot process.
	store, e := OpenTaskStore(path, dir)
	must(t, e)
	if state, err := store.q.stateOf(t.Context(), "cafebabe"); err != nil || state != StateDownloading {
		t.Fatalf("store recovered active job: %s %v", state, err)
	}
	must(t, store.Close())

	q, e := openDB(path)
	must(t, e)
	defer q.Close()
	var version int
	must(t, q.QueryRow("PRAGMA user_version").Scan(&version))
	if version != schemaVersion {
		t.Fatal(version)
	}
	j, e := q.get("deadbeef")
	must(t, e)
	if j.Source.Peer != "chan" || j.State != StateQueued || j.Created <= 0 || j.Updated <= 0 {
		t.Fatal(j)
	}
	if state, e := q.stateOf(t.Context(), "cafebabe"); e != nil || state != StateQueued {
		t.Fatalf("bot recovery: %s %v", state, e)
	}
	var errText string
	must(t, q.QueryRow(`SELECT error FROM jobs WHERE id='deadbeef'`).Scan(&errText))
	if errText != "" {
		t.Fatal(errText)
	}
	var count int
	must(t, q.QueryRow(`SELECT COUNT(*) FROM prefs`).Scan(&count))
	must(t, q.QueryRow(`SELECT COUNT(*) FROM meta`).Scan(&count))
	src, e := parse("https://t.me/channel/3", false)
	must(t, e)
	added, e := q.add(7, "media", src, false)
	must(t, e)
	if added.ID == "" || added.Created <= 0 {
		t.Fatal(added)
	}
}

func TestQueueMigrationV2(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "v2.db")
	p := filepath.ToSlash(path)
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	u := url.URL{Scheme: "file", Path: p}
	db, e := sql.Open("sqlite", u.String()+"?_pragma=busy_timeout(5000)")
	must(t, e)
	_, e = db.Exec(`BEGIN IMMEDIATE;
CREATE TABLE jobs(id TEXT PRIMARY KEY,seq INTEGER NOT NULL,user INTEGER NOT NULL,backend TEXT NOT NULL,source BLOB NOT NULL,key TEXT NOT NULL,msg INTEGER DEFAULT 0,state TEXT CHECK(state IN ('CONFIRM','QUEUED','RESOLVING','DOWNLOADING','RETRY_WAIT','PAUSED','FAILED','CANCELLED','STAGED','WAITING_FOR_VOLUME','ARCHIVING','COMPLETED')) NOT NULL,attempts INTEGER DEFAULT 0,due INTEGER DEFAULT 0,bytes INTEGER DEFAULT 0,total INTEGER DEFAULT 0,error TEXT NOT NULL DEFAULT '',speed INTEGER NOT NULL DEFAULT 0,cleaned INTEGER NOT NULL DEFAULT 0,created INTEGER NOT NULL DEFAULT 0,updated INTEGER NOT NULL DEFAULT 0) STRICT;
CREATE UNIQUE INDEX dedup ON jobs(key) WHERE state NOT IN ('CANCELLED','FAILED');
CREATE INDEX pending ON jobs(state,due);
CREATE INDEX user_seq ON jobs(user,seq DESC);
CREATE TABLE files(job TEXT REFERENCES jobs(id),name TEXT,sha TEXT NOT NULL,size INTEGER NOT NULL,receipt TEXT,cleaned INTEGER DEFAULT 0,PRIMARY KEY(job,name)) STRICT;
CREATE TABLE prefs(user INTEGER PRIMARY KEY,lang TEXT NOT NULL) STRICT;
CREATE TABLE meta(key TEXT PRIMARY KEY,value TEXT NOT NULL) STRICT;
PRAGMA application_id=1414941780;PRAGMA user_version=2;
COMMIT;`)
	must(t, e)
	must(t, db.Close())

	q, e := openDB(path)
	must(t, e)
	defer q.Close()
	var version int
	must(t, q.QueryRow("PRAGMA user_version").Scan(&version))
	if version != schemaVersion {
		t.Fatal(version)
	}
	src, e := parse("https://t.me/channel/5", false)
	must(t, e)
	j, e := q.add(7, "media", src, false)
	must(t, e)
	if j.CancelledAt != 0 || j.CleaningAt != 0 {
		t.Fatal(j)
	}
	cancelled, e := q.controlTask(t.Context(), 7, j.ID, ActionCancel)
	must(t, e)
	if cancelled.State != StateCancelled || cancelled.CancelledAt <= 0 {
		t.Fatal(cancelled)
	}
}

func TestSourceKeyStable(t *testing.T) {
	s := Source{Peer: "chan", Topic: 2, First: 3, Last: 4, Mode: "id", Extensions: "mp4", Album: true,
		Forward: &Forward{BotID: 5, Size: 6, Date: 7, Update: 8, Name: "n", Caption: "c", Photo: true}}
	want := `{"Peer":"chan","Topic":2,"First":3,"Last":4,"Mode":"id","Extensions":"mp4","Album":true,"Forward":{"BotID":5,"Size":6,"Date":7,"Update":8,"Name":"n","Caption":"c","Photo":true}}`
	if got := string(s.keyJSON()); got != want {
		t.Fatalf("%s", got)
	}
	if got := string((Source{Peer: "chan"}).keyJSON()); !strings.Contains(got, `"Forward":null`) {
		t.Fatal(got)
	}
}

func TestLanguages(t *testing.T) {
	cases := map[string]Lang{
		"zh-hans": LangHans, "zh-cn": LangHans, "zh": LangHans, "ZH-SG": LangHans,
		"zh-hant": LangHant, "zh-tw": LangHant, "zh-hk": LangHant,
		"en": LangEN, "en-US": LangEN, "ru": LangEN, "": LangEN,
	}
	for code, want := range cases {
		if got := MatchLanguage(code); got != want {
			t.Errorf("%q: %s", code, got)
		}
	}
	for raw, want := range map[string]Lang{"zh": LangHans, "zh_hant": LangHant, "tc": LangHant, "English": LangEN, "简体": LangHans} {
		if got, ok := ParseLanguage(raw); !ok || got != want {
			t.Errorf("%q: %s %t", raw, got, ok)
		}
	}
	if _, ok := ParseLanguage("ru"); ok {
		t.Fatal("unsupported language accepted")
	}
	base := messages[LangEN]
	for _, l := range []Lang{LangHans, LangHant, LangEN} {
		if len(messages[l]) != len(base) {
			t.Fatalf("%s has %d keys, want %d", l, len(messages[l]), len(base))
		}
		for key := range base {
			if strings.TrimSpace(text(l, key)) == "" {
				t.Fatalf("%s missing %s", l, key)
			}
		}
		for _, s := range allStates {
			if strings.TrimSpace(stateLabel(l, s)) == "" {
				t.Fatalf("%s missing state %s", l, s)
			}
		}
		for code := range errorKeys {
			if strings.TrimSpace(code.Message(l)) == "" {
				t.Fatalf("%s missing error %s", l, code)
			}
		}
	}
	task := Task{ID: "abc", State: StateFailed, Bytes: 50, Total: 100, Percent: 50,
		Error: CodeDownload, Source: Source{Peer: "chan", First: 1, Last: 2, Mode: "id"},
		FileCount: 2, ArchivedCount: 1, CleanedCount: 1, Created: 1, Updated: 2}
	for _, l := range []Lang{LangHans, LangHant, LangEN} {
		out := describe(task, l, true)
		if !strings.Contains(out, stateLabel(l, StateFailed)) || !strings.Contains(out, CodeDownload.Message(l)) {
			t.Fatal(out)
		}
	}
}

func TestForwardValidation(t *testing.T) {
	b, e := bot.New("123456:test", bot.WithSkipGetMe())
	must(t, e)
	s := service{Config: Config{Owner: 8, Users: []int64{8}, MaxBytes: 1 << 20}, bot: b, username: "test_bot"}
	base := func() *models.Message {
		return &models.Message{From: &models.User{ID: 8}, Chat: models.Chat{ID: 8, Type: models.ChatTypePrivate},
			ID: 10, Date: 100, Caption: "cap", Document: &models.Document{FileName: "a.mp4", FileSize: 100}}
	}
	valid := []*models.Message{
		base(),
		{From: &models.User{ID: 8}, Chat: models.Chat{ID: 8, Type: models.ChatTypePrivate}, ID: 11, Date: 100, Video: &models.Video{FileName: "v.mp4", FileSize: 100}},
		{From: &models.User{ID: 8}, Chat: models.Chat{ID: 8, Type: models.ChatTypePrivate}, ID: 12, Date: 100, Animation: &models.Animation{FileName: "a.gif", FileSize: 100}},
		{From: &models.User{ID: 8}, Chat: models.Chat{ID: 8, Type: models.ChatTypePrivate}, ID: 13, Date: 100, Audio: &models.Audio{FileName: "a.mp3", FileSize: 100}},
		{From: &models.User{ID: 8}, Chat: models.Chat{ID: 8, Type: models.ChatTypePrivate}, ID: 14, Date: 100, Voice: &models.Voice{FileSize: 100}},
		{From: &models.User{ID: 8}, Chat: models.Chat{ID: 8, Type: models.ChatTypePrivate}, ID: 15, Date: 100, VideoNote: &models.VideoNote{FileSize: 100}},
		{From: &models.User{ID: 8}, Chat: models.Chat{ID: 8, Type: models.ChatTypePrivate}, ID: 16, Date: 100, Photo: []models.PhotoSize{{}}},
	}
	for _, m := range valid {
		if _, e := s.forward(m); e != nil {
			t.Fatalf("valid media rejected: %v", e)
		}
	}
	invalid := []*models.Message{
		nil,
		{From: &models.User{ID: 7}, Chat: models.Chat{ID: 8, Type: models.ChatTypePrivate}, ID: 1, Date: 1, Document: &models.Document{FileName: "x", FileSize: 1}},
		{From: &models.User{ID: 8}, Chat: models.Chat{ID: 7, Type: models.ChatTypePrivate}, ID: 1, Date: 1, Document: &models.Document{FileName: "x", FileSize: 1}},
		{From: &models.User{ID: 8}, Chat: models.Chat{ID: 8, Type: models.ChatTypeGroup}, ID: 1, Date: 1, Document: &models.Document{FileName: "x", FileSize: 1}},
		{From: &models.User{ID: 8}, Chat: models.Chat{ID: 8, Type: models.ChatTypePrivate}, ID: 1, Date: 1, HasProtectedContent: true, Document: &models.Document{FileName: "x", FileSize: 1}},
		{From: &models.User{ID: 8}, Chat: models.Chat{ID: 8, Type: models.ChatTypePrivate}, ID: 1, Date: 1, EditDate: 2, Document: &models.Document{FileName: "x", FileSize: 1}},
		{From: &models.User{ID: 8}, Chat: models.Chat{ID: 8, Type: models.ChatTypePrivate}, ID: 1, Date: 1, ViaBot: &models.User{ID: 3}, Document: &models.Document{FileName: "x", FileSize: 1}},
		{From: &models.User{ID: 8}, Chat: models.Chat{ID: 8, Type: models.ChatTypePrivate}, ID: 1, Date: 1, SenderChat: &models.Chat{ID: 4}, Document: &models.Document{FileName: "x", FileSize: 1}},
		{From: &models.User{ID: 8}, Chat: models.Chat{ID: 8, Type: models.ChatTypePrivate}, ID: 0, Date: 1, Document: &models.Document{FileName: "x", FileSize: 1}},
		{From: &models.User{ID: 8}, Chat: models.Chat{ID: 8, Type: models.ChatTypePrivate}, ID: 1, Date: 0, Document: &models.Document{FileName: "x", FileSize: 1}},
		{From: &models.User{ID: 8}, Chat: models.Chat{ID: 8, Type: models.ChatTypePrivate}, ID: 1, Date: 1, Text: "hello"},
		{From: &models.User{ID: 8}, Chat: models.Chat{ID: 8, Type: models.ChatTypePrivate}, ID: 1, Date: 1, Document: &models.Document{FileName: "x", FileSize: 2 << 20}},
		{From: &models.User{ID: 8}, Chat: models.Chat{ID: 8, Type: models.ChatTypePrivate}, ID: 1, Date: 1, Document: &models.Document{}},
	}
	for i, m := range invalid {
		if _, e := s.forward(m); e == nil {
			t.Fatalf("invalid media %d accepted", i)
		}
	}
	s.username = ""
	if _, e := s.forward(base()); ErrorCodeOf(e) != CodeInternal {
		t.Fatal("missing bot identity")
	}
}

func TestForwardCorrelation(t *testing.T) {
	src := Source{Peer: "test_bot", Mode: "time", First: 99, Last: 101,
		Forward: &Forward{BotID: 123456, Date: 100, Update: 10, Name: "a.mp4", Size: 100, Caption: "cap"}}
	good := exportMsg(1, "a.mp4", 100, 100, "cap", true, false, false)
	p, e := src.selectMedia(exportMessages(t, 123456, good))
	must(t, e)
	if len(p.Messages) != 1 || p.Messages[0].ID != 1 {
		t.Fatal(p)
	}
	// Large file metadata is optional: match by name when Bot API size is absent.
	byName := src
	byName.Forward = &Forward{BotID: 123456, Date: 100, Update: 10, Name: "a.mp4", Caption: "cap"}
	if _, e = byName.selectMedia(exportMessages(t, 123456, good)); e != nil {
		t.Fatal(e)
	}
	// Or by size when the file name is absent.
	bySize := src
	bySize.Forward = &Forward{BotID: 123456, Date: 100, Update: 10, Size: 100, Caption: "cap"}
	if _, e = bySize.selectMedia(exportMessages(t, 123456, good)); e != nil {
		t.Fatal(e)
	}
	// No usable metadata must not correlate.
	none := src
	none.Forward = &Forward{BotID: 123456, Date: 100, Update: 10, Caption: "cap"}
	if _, e = none.selectMedia(exportMessages(t, 123456, good)); e == nil {
		t.Fatal("metadata-free correlation accepted")
	}
	bad := []string{
		exportMsg(1, "a.mp4", 101, 100, "cap", true, false, false),
		exportMsg(1, "a.mp4", 100, 101, "cap", true, false, false),
		exportMsg(1, "a.mp4", 100, 100, "other", true, false, false),
		exportMsg(1, "a.mp4", 100, 100, "cap", false, false, false),
		exportMsg(1, "a.mp4", 100, 100, "cap", true, true, false),
	}
	for i, msg := range bad {
		if _, e = src.selectMedia(exportMessages(t, 123456, msg)); e == nil {
			t.Fatalf("bad correlation %d accepted", i)
		}
	}
	if _, e = src.selectMedia(exportMessages(t, 999, good)); e == nil {
		t.Fatal("wrong bot id accepted")
	}
	if _, e = src.selectMedia(exportMessages(t, 123456, good, good)); e == nil {
		t.Fatal("ambiguous correlation accepted")
	}
	// A photo forward may have no exported file name.
	photoSrc := Source{Peer: "test_bot", Mode: "time", First: 99, Last: 101,
		Forward: &Forward{BotID: 123456, Date: 100, Update: 10, Caption: "cap", Photo: true}}
	photo := exportMsg(2, "", 0, 100, "cap", true, false, true)
	if _, e = photoSrc.selectMedia(exportMessages(t, 123456, photo)); e != nil {
		t.Fatal(e)
	}
	if _, e = photoSrc.selectMedia(exportMessages(t, 123456, photo, photo)); e == nil {
		t.Fatal("ambiguous photo accepted")
	}
}

type botRecorder struct {
	mu           sync.Mutex
	sent         []string
	edited       []string
	markup       []string
	methods      []string
	deleted      []int
	deleteChats  []int64
	editedIDs    []int
	editedMarkup []string
	answered     []string
	deleteError  string
	editError    string
	sendError    string
}

func (r *botRecorder) handler(t *testing.T) http.HandlerFunc {
	t.Helper()
	return func(w http.ResponseWriter, req *http.Request) {
		r.mu.Lock()
		r.methods = append(r.methods, filepath.Base(req.URL.Path))
		r.mu.Unlock()
		switch {
		case strings.HasSuffix(req.URL.Path, "/sendMessage"):
			if e := req.ParseMultipartForm(1 << 20); e != nil {
				t.Errorf("sendMessage form: %v", e)
			}
			chatID, _ := strconv.ParseInt(req.FormValue("chat_id"), 10, 64)
			text := req.FormValue("text")
			r.mu.Lock()
			r.sent = append(r.sent, text)
			r.markup = append(r.markup, req.FormValue("reply_markup"))
			id := len(r.sent) + 10
			body := r.sendError
			r.mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			if body != "" {
				fmt.Fprint(w, body)
				return
			}
			fmt.Fprintf(w, `{"ok":true,"result":{"message_id":%d,"date":1,"chat":{"id":%d,"type":"private"},"text":"ok"}}`, id, chatID)
		case strings.HasSuffix(req.URL.Path, "/editMessageText"), strings.HasSuffix(req.URL.Path, "/editMessageReplyMarkup"):
			if e := req.ParseMultipartForm(1 << 20); e != nil {
				t.Errorf("editMessageText form: %v", e)
			}
			text := req.FormValue("text")
			r.mu.Lock()
			r.edited = append(r.edited, text)
			id, _ := strconv.Atoi(req.FormValue("message_id"))
			r.editedIDs = append(r.editedIDs, id)
			r.editedMarkup = append(r.editedMarkup, req.FormValue("reply_markup"))
			body := r.editError
			r.mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			if body == "" {
				body = `{"ok":true,"result":true}`
			}
			fmt.Fprint(w, body)
		case strings.HasSuffix(req.URL.Path, "/deleteMessages"):
			if e := req.ParseMultipartForm(1 << 20); e != nil {
				t.Errorf("deleteMessages form: %v", e)
			}
			var ids []int
			if e := json.Unmarshal([]byte(req.FormValue("message_ids")), &ids); e != nil {
				t.Errorf("deleteMessages ids: %v", e)
			}
			chatID, _ := strconv.ParseInt(req.FormValue("chat_id"), 10, 64)
			r.mu.Lock()
			for _, id := range ids {
				r.deleted = append(r.deleted, id)
				r.deleteChats = append(r.deleteChats, chatID)
			}
			body := r.deleteError
			r.mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			if body == "" {
				body = `{"ok":true,"result":true}`
			}
			fmt.Fprint(w, body)
		case strings.HasSuffix(req.URL.Path, "/deleteMessage"):
			if e := req.ParseMultipartForm(1 << 20); e != nil {
				t.Errorf("deleteMessage form: %v", e)
			}
			id, _ := strconv.Atoi(req.FormValue("message_id"))
			chatID, _ := strconv.ParseInt(req.FormValue("chat_id"), 10, 64)
			r.mu.Lock()
			r.deleted = append(r.deleted, id)
			r.deleteChats = append(r.deleteChats, chatID)
			body := r.deleteError
			r.mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			if body == "" {
				body = `{"ok":true,"result":true}`
			}
			fmt.Fprint(w, body)
		case strings.HasSuffix(req.URL.Path, "/answerCallbackQuery"):
			if e := req.ParseMultipartForm(1 << 20); e != nil {
				t.Errorf("answerCallbackQuery form: %v", e)
			}
			r.mu.Lock()
			r.answered = append(r.answered, req.FormValue("text"))
			r.mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"ok":true,"result":true}`)
		default:
			t.Errorf("unexpected bot method %s", req.URL.Path)
			http.NotFound(w, req)
		}
	}
}

func (r *botRecorder) lastSent() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.sent) == 0 {
		return ""
	}
	return r.sent[len(r.sent)-1]
}

func (r *botRecorder) lastMarkup() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.markup) == 0 {
		return ""
	}
	return r.markup[len(r.markup)-1]
}

func (r *botRecorder) lastEdited() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.edited) == 0 {
		return ""
	}
	return r.edited[len(r.edited)-1]
}

func newBotService(t *testing.T) (*service, *bot.Bot, queue, *botRecorder) {
	t.Helper()
	rec := &botRecorder{}
	server := httptest.NewServer(rec.handler(t))
	t.Cleanup(server.Close)
	b, e := bot.New("123456:test", bot.WithSkipGetMe(), bot.WithServerURL(server.URL))
	must(t, e)
	q, e := openDB(filepath.Join(t.TempDir(), "db"))
	must(t, e)
	t.Cleanup(func() { _ = q.Close() })
	s := &service{Config: Config{Users: []int64{9}, Owner: 9, Backend: "media", MaxBytes: 1 << 20}, bot: b, q: q}
	return s, b, q, rec
}

func TestBotTrilingual(t *testing.T) {
	s, b, _, rec := newBotService(t)
	update := func(text, langCode string) {
		m := &models.Message{From: &models.User{ID: 9, LanguageCode: langCode},
			Chat: models.Chat{ID: 9, Type: models.ChatTypePrivate}, ID: 1, Date: 1, Text: text}
		s.handle(t.Context(), b, &models.Update{Message: m})
	}
	update("https://t.me/channel/5", "zh-hans")
	if got := rec.lastSent(); !strings.Contains(got, "排队中") {
		t.Fatalf("simplified: %s", got)
	}
	if got := rec.lastMarkup(); !strings.Contains(got, "暂停") || !strings.Contains(got, "取消") {
		t.Fatalf("simplified buttons: %s", got)
	}
	update("/language zh-hant", "zh-hans")
	if got := rec.lastSent(); !strings.Contains(got, "繁體中文") {
		t.Fatalf("language switch: %s", got)
	}
	update("/tasks", "zh-hans")
	if got := rec.lastSent(); !strings.Contains(got, "排隊中") {
		t.Fatalf("traditional list: %s", got)
	}
	update("not a link", "zh-hans")
	if got := rec.lastSent(); !strings.Contains(got, "無法執行") {
		t.Fatalf("traditional error: %s", got)
	}
	update("/language en", "zh-hant")
	if got := rec.lastSent(); !strings.Contains(got, "English") {
		t.Fatalf("english switch: %s", got)
	}
	update("https://t.me/channel/6", "en")
	if got := rec.lastSent(); !strings.Contains(got, "Queued") {
		t.Fatalf("english: %s", got)
	}
	update("/tasks FAILED", "en")
	if got := rec.lastSent(); !strings.Contains(got, "No tasks") {
		t.Fatalf("filter: %s", got)
	}
}

func TestBotCallbackControl(t *testing.T) {
	s, b, q, rec := newBotService(t)
	m := &models.Message{From: &models.User{ID: 9, LanguageCode: "en"},
		Chat: models.Chat{ID: 9, Type: models.ChatTypePrivate}, ID: 1, Date: 1, Text: "https://t.me/channel/7"}
	s.handle(t.Context(), b, &models.Update{Message: m})
	var id string
	must(t, q.QueryRow(`SELECT id FROM jobs`).Scan(&id))
	cb := &models.CallbackQuery{ID: "cb1", From: models.User{ID: 9, LanguageCode: "en"}, Data: "pause " + id}
	cb.Message = models.MaybeInaccessibleMessage{Type: models.MaybeInaccessibleMessageTypeMessage,
		Message: &models.Message{From: &models.User{ID: b.ID()}, Chat: models.Chat{ID: 9, Type: models.ChatTypePrivate}, ID: 11, Date: 1}}
	s.handle(t.Context(), b, &models.Update{CallbackQuery: cb})
	var state string
	must(t, q.QueryRow(`SELECT state FROM jobs WHERE id=?`, id).Scan(&state))
	if state != string(StatePaused) {
		t.Fatal(state)
	}
	if got := rec.lastEdited(); !strings.Contains(got, "Paused") {
		t.Fatalf("edit: %s", got)
	}
}

func TestFailureClassification(t *testing.T) {
	if state, attempts, delay, code := failure(job{}, capacity, false); state != StateRetryWait || attempts != 0 || delay != 60 || code != CodeCapacity {
		t.Fatal(state, attempts, delay, code)
	}
	if state, _, _, code := failure(job{}, errTooLarge, false); state != StateFailed || code != CodeTooLarge {
		t.Fatal(state, code)
	}
	if state, _, _, code := failure(job{}, invalid, false); state != StateFailed || code != CodeInvalid {
		t.Fatal(state, code)
	}
	if state, _, _, code := failure(job{Attempts: 5}, errors.New("boom"), false); state != StateFailed || code != CodeRetryLimit {
		t.Fatal(state, code)
	}
	if state, attempts, delay, code := failure(job{Attempts: 2}, errors.New("boom"), false); state != StateRetryWait || attempts != 3 || delay != 40 || code != CodeDownload {
		t.Fatal(state, attempts, delay, code)
	}
	if state, attempts, _, code := failure(job{Attempts: 4}, context.Canceled, true); state != StateQueued || attempts != 4 || code != "" {
		t.Fatal(state, attempts, code)
	}
	if state, _, _, code := failure(job{}, errStateChanged, false); state != StateQueued || code != "" {
		t.Fatal(state, code)
	}
	for _, c := range []struct {
		err  error
		code ErrorCode
	}{
		{invalid, CodeInvalid}, {capacity, CodeCapacity}, {errTooLarge, CodeTooLarge},
		{errStorage, CodeStorage}, {errAwaitingConfirmation, CodeConfirm}, {errArchiveDeclined, CodeDeclined}, {errForward, CodeForward}, {errUnauthorized, CodeUnauthorized},
		{errConflict, CodeConflict}, {sql.ErrNoRows, CodeNotFound}, {errors.New("x"), CodeInternal},
		{fail(CodeDownload, errors.New("x")), CodeDownload},
	} {
		if got := ErrorCodeOf(c.err); got != c.code {
			t.Fatalf("%v: %s", c.err, got)
		}
	}
}

func TestProgressView(t *testing.T) {
	j := job{ID: "a", State: StateDownloading, Bytes: 50, Total: 100, Speed: 10}
	task := taskFrom(j, nil, 0, 0, 0)
	if task.Percent != 50 || task.ETA != 5 || task.Speed != 10 {
		t.Fatal(task)
	}
	done := taskFrom(job{State: StateCompleted, Bytes: 50, Total: 100, Speed: 10}, nil, 0, 0, 0)
	if done.Percent != 100 || done.Speed != 0 || done.ETA != 0 {
		t.Fatal(done)
	}
	unknown := taskFrom(job{State: StateDownloading, Bytes: 50}, nil, 0, 0, 0)
	if unknown.Percent != -1 {
		t.Fatal(unknown)
	}
	paused := taskFrom(job{State: StatePaused, Bytes: 50, Total: 100, Speed: 10}, nil, 0, 0, 0)
	if paused.Speed != 0 {
		t.Fatal(paused)
	}
	if got := describe(task, LangEN, false); !strings.Contains(got, "50.0%") || !strings.Contains(got, "ETA 5s") {
		t.Fatal(got)
	}
}
