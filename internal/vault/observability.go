package vault

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math/big"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

// Statistics count committed file rows, not transferred bytes. Receipts are
// persisted only after verification, and cleanup never deletes these rows.
// Decimal strings preserve exact quantities beyond SQLite SUM/int64 and JS.
type usageTotals struct {
	DownloadBytes, DownloadFiles, ArchiveBytes, ArchiveFiles string
}

func (q queue) totals() (usageTotals, error) {
	rows, err := q.Query("SELECT size, receipt IS NOT NULL FROM files")
	if err != nil {
		return usageTotals{}, err
	}
	defer rows.Close()
	var downloaded, archived, count, archiveCount big.Int
	one := big.NewInt(1)
	for rows.Next() {
		var size int64
		var receipt bool
		if err := rows.Scan(&size, &receipt); err != nil {
			return usageTotals{}, err
		}
		if size < 0 {
			return usageTotals{}, errors.New("invalid file size")
		}
		downloaded.Add(&downloaded, big.NewInt(size))
		count.Add(&count, one)
		if receipt {
			archived.Add(&archived, big.NewInt(size))
			archiveCount.Add(&archiveCount, one)
		}
	}
	if err := rows.Err(); err != nil {
		return usageTotals{}, err
	}
	return usageTotals{downloaded.String(), count.String(), archived.String(), archiveCount.String()}, nil
}

type totalsCache struct {
	value usageTotals
	until time.Time
	err   error
}

func (m *management) totals() (usageTotals, error) {
	if m.s.q.DB == nil {
		return usageTotals{}, errors.New("database")
	}
	if time.Now().After(m.totalsCache.until) {
		m.totalsCache.value, m.totalsCache.err = m.s.q.totals()
		m.totalsCache.until = time.Now().Add(30 * time.Second)
	}
	return m.totalsCache.value, m.totalsCache.err
}

// This channel deliberately does NOT accept arbitrary slog records, strings
// from external processes, or errors. Values are from a closed event catalog.
type eventSpec struct{ Module, Level, Message string }

var eventCatalog = map[string]eventSpec{
	"service_start":       {"system", "INFO", "Management service started"},
	"service_stop":        {"system", "INFO", "Management service stopped"},
	"scheduler_start":     {"system", "INFO", "Scheduler enabled"},
	"scheduler_stop":      {"system", "INFO", "Scheduler stopped"},
	"database_error":      {"system", "ERROR", "Task database unavailable"},
	"config_save":         {"system", "INFO", "Configuration saved"},
	"config_rollback":     {"system", "INFO", "Configuration restored"},
	"config_error":        {"system", "WARN", "Configuration operation failed"},
	"proxy_online":        {"proxy", "INFO", "Verified proxy connection"},
	"proxy_offline":       {"proxy", "WARN", "Proxy connection unavailable"},
	"proxy_switch":        {"proxy", "INFO", "Proxy node switched"},
	"proxy_test":          {"proxy", "INFO", "Proxy connection test passed"},
	"proxy_subscribe":     {"proxy", "INFO", "Subscription imported"},
	"proxy_refresh":       {"proxy", "INFO", "Subscription refreshed"},
	"proxy_schedule":      {"proxy", "INFO", "Automatic subscription schedule verified"},
	"proxy_error":         {"proxy", "WARN", "Proxy operation failed"},
	"login_start":         {"telegram", "INFO", "Account sign-in started"},
	"login_complete":      {"telegram", "INFO", "Account sign-in completed"},
	"login_cancel":        {"telegram", "INFO", "Account sign-in cancelled"},
	"login_error":         {"telegram", "WARN", "Account sign-in failed"},
	"login_logout":        {"telegram", "INFO", "Local account signed out"},
	"bot_ready":           {"telegram", "INFO", "Bot connected"},
	"bot_error":           {"telegram", "WARN", "Bot connection unavailable"},
	"notification_error":  {"telegram", "WARN", "Task notification failed"},
	"task_received":       {"download", "INFO", "Download task received"},
	"download_start":      {"download", "INFO", "Download started"},
	"download_complete":   {"download", "INFO", "Validated download staged"},
	"download_retry":      {"download", "WARN", "Download waiting for retry"},
	"download_error":      {"download", "ERROR", "Download failed"},
	"download_pause":      {"download", "INFO", "Download paused"},
	"download_resume":     {"download", "INFO", "Download resumed"},
	"download_cancel":     {"download", "INFO", "Download cancelled"},
	"storage_ready":       {"storage", "INFO", "Storage target ready"},
	"storage_unavailable": {"storage", "WARN", "Storage target unavailable"},
	"storage_device":      {"storage", "WARN", "Storage device does not match"},
	"storage_filesystem":  {"storage", "WARN", "Storage filesystem does not match"},
	"storage_unmounted":   {"storage", "WARN", "Storage mount not verified"},
	"proxy_auto_refresh":  {"proxy", "INFO", "Subscription update observed"},
	"storage_space":       {"storage", "WARN", "Storage target has insufficient space"},
	"storage_save":        {"storage", "INFO", "Storage targets saved"},
	"archive_request":     {"archive", "INFO", "Archive confirmation requested"},
	"archive_confirm":     {"archive", "INFO", "Archive request approved"},
	"archive_refuse":      {"archive", "INFO", "Task excluded from archiving. Staged files retained."},
	"archive_decline":     {"archive", "INFO", "Archive deferred"},
	"archive_timeout":     {"archive", "WARN", "Undo button delivery timed out. Approval revoked and staging retained."},
	"archive_cancel":      {"archive", "INFO", "Archive cancelled; staging retained"},
	"archive_retry":       {"archive", "INFO", "Archive confirmation reopened"},
	"archive_all":         {"archive", "INFO", "Bulk archive requested"},
	"archive_start":       {"archive", "INFO", "Archive started"},
	"archive_complete":    {"archive", "INFO", "Archive completed"},
	"archive_wait":        {"archive", "INFO", "Archive waiting for confirmation"},
	"archive_error":       {"archive", "WARN", "Archive waiting for storage"},
	"archive_receipt":     {"archive", "INFO", "Verified archive receipt persisted"},
}

type systemEvent struct {
	ID                            uint64
	Timestamp                     time.Time
	Level, Module, Event, Message string
	TaskID                        string `json:",omitempty"`
}

var taskIDPattern = regexp.MustCompile(`^[a-f0-9]{32}$`)

const eventFileLimit int64 = 2 * 1024 * 1024
const eventFileCount = 5

type eventStore struct {
	mu    sync.Mutex
	dir   string
	limit int64
	next  uint64
	// Maximum ID per segment allows incremental readers to skip unchanged files.
	high     [eventFileCount]uint64
	lastWarn time.Time
	recent   map[string]time.Time
}

func (s *eventStore) path(i int) string {
	return filepath.Join(s.dir, fmt.Sprintf("events-%d.jsonl", i))
}
func newEventStore(data string) *eventStore {
	s := &eventStore{dir: filepath.Join(data, "logs"), limit: eventFileLimit, recent: make(map[string]time.Time)}
	if err := os.MkdirAll(s.dir, 0700); err != nil {
		s.warn()
		return s
	}
	for i := 0; i < eventFileCount; i++ {
		_ = s.scan(i, func(e systemEvent) { s.high[i] = max(s.high[i], e.ID); s.next = max(s.next, e.ID) })
	}
	return s
}
func (s *eventStore) warn() {
	if time.Since(s.lastWarn) > time.Minute {
		s.lastWarn = time.Now()
		slog.Warn("WebUI event log unavailable")
	}
}

// Revalidate the allowlist on reads too, including after interrupted writes.
func (s *eventStore) scan(i int, visit func(systemEvent)) error {
	info, err := os.Lstat(s.path(i))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() > s.limit {
		return errors.New("invalid log segment")
	}
	f, err := os.Open(s.path(i))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	info, err = f.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() > s.limit {
		return errors.New("invalid log segment")
	}
	r := bufio.NewScanner(f)
	r.Buffer(make([]byte, 4096), 4096)
	for r.Scan() {
		var e systemEvent
		if json.Unmarshal(r.Bytes(), &e) != nil || e.ID == 0 || e.Timestamp.IsZero() {
			continue
		}
		spec, ok := eventCatalog[e.Event]
		if !ok {
			continue
		}
		e.Level, e.Module, e.Message = spec.Level, spec.Module, spec.Message
		if !taskIDPattern.MatchString(e.TaskID) {
			e.TaskID = ""
		}
		visit(e)
	}
	return r.Err()
}
func (s *eventStore) emit(code, task string)    { s.write(code, task, false) }
func (s *eventStore) limited(code, task string) { s.write(code, task, true) }
func (s *eventStore) write(code, task string, limited bool) {
	if s == nil {
		return
	}
	spec, ok := eventCatalog[code]
	if !ok {
		return
	}
	if !taskIDPattern.MatchString(task) {
		task = ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now().UTC()
	if limited {
		key := code + ":" + task
		if now.Sub(s.recent[key]) < time.Minute {
			return
		}
		// Bounded cardinality, even under a long-running busy scheduler.
		if len(s.recent) >= 1024 {
			clear(s.recent)
		}
		s.recent[key] = now
	}
	s.next++
	e := systemEvent{s.next, now, spec.Level, spec.Module, code, spec.Message, task}
	b, err := json.Marshal(e)
	if err != nil {
		return
	}
	b = append(b, '\n')
	if int64(len(b))+1 > s.limit {
		return
	}
	if err = s.append(b); err != nil {
		s.warn()
		return
	}
	s.high[0] = s.next
}
func (s *eventStore) append(b []byte) error {
	info, err := os.Lstat(s.path(0))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if info != nil && !info.Mode().IsRegular() {
		return errors.New("invalid log segment")
	}
	if info != nil && info.Size()+int64(len(b))+1 > s.limit {
		for i := eventFileCount - 1; i > 0; i-- {
			// Remove destination first for portability (also handles absent source).
			if err = os.Remove(s.path(i)); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
			s.high[i] = 0
			if err = os.Rename(s.path(i-1), s.path(i)); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
			s.high[i] = s.high[i-1]
			s.high[i-1] = 0
		}
		info = nil
	}
	f, err := os.OpenFile(s.path(0), os.O_CREATE|os.O_RDWR|os.O_APPEND, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	// A crash may leave an incomplete final line. Separate it from the next
	// record, rather than letting it corrupt that record as well.
	if info != nil && info.Size() > 0 {
		var last [1]byte
		if _, err = f.ReadAt(last[:], info.Size()-1); err != nil {
			return err
		}
		if last[0] != '\n' {
			if _, err = f.WriteString("\n"); err != nil {
				return err
			}
		}
	}
	if _, err = f.Write(b); err != nil {
		return err
	}
	return f.Sync()
}

type logQuery struct {
	Level, Module, Search string
	Since, Until          string
	Before, After         uint64
	Limit                 int
}
type logPage struct {
	Entries []systemEvent
	Cursor  uint64
	More    bool
}

func (s *eventStore) query(q logQuery, export bool) (logPage, error) {
	p := logPage{Entries: []systemEvent{}}
	if s == nil {
		return p, errors.New("logs unavailable")
	}
	if q.Limit < 0 || q.Limit > 200 || (q.Before != 0 && q.After != 0) || len(q.Search) > 256 {
		return p, invalid
	}
	if q.Level != "" && q.Level != "INFO" && q.Level != "WARN" && q.Level != "ERROR" {
		return p, invalid
	}
	switch q.Module {
	case "", "system", "proxy", "telegram", "download", "storage", "archive":
	default:
		return p, invalid
	}
	var since, until time.Time
	var err error
	if q.Since != "" {
		since, err = time.Parse(time.RFC3339, q.Since)
		if err != nil {
			return p, invalid
		}
	}
	if q.Until != "" {
		until, err = time.Parse(time.RFC3339, q.Until)
		if err != nil {
			return p, invalid
		}
	}
	if !since.IsZero() && !until.IsZero() && since.After(until) {
		return p, invalid
	}
	if q.Limit == 0 {
		q.Limit = 100
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	p.Cursor = s.next
	if q.After > s.next {
		q.After = 0
	}
	if _, err = os.Stat(s.dir); err != nil {
		return p, err
	}
	needle := strings.ToLower(q.Search)
	for i := eventFileCount - 1; i >= 0; i-- {
		if q.After != 0 && s.high[i] <= q.After {
			continue
		}
		if err = s.scan(i, func(e systemEvent) {
			if (q.Before != 0 && e.ID >= q.Before) || (q.After != 0 && e.ID <= q.After) || (q.Level != "" && e.Level != q.Level) || (q.Module != "" && e.Module != q.Module) || (!since.IsZero() && e.Timestamp.Before(since)) || (!until.IsZero() && e.Timestamp.After(until)) || !strings.Contains(strings.ToLower(e.Message+" "+e.Event+" "+e.TaskID), needle) {
				return
			}
			if export {
				p.Entries = append(p.Entries, e)
				return
			}
			if len(p.Entries) == q.Limit {
				p.More = true
				if q.After != 0 {
					return
				} // incremental pages return oldest unseen first
				copy(p.Entries, p.Entries[1:])
				p.Entries[len(p.Entries)-1] = e
			} else {
				p.Entries = append(p.Entries, e)
			}
		}); err != nil {
			return p, err
		}
	}
	if q.After != 0 && p.More && len(p.Entries) > 0 {
		p.Cursor = p.Entries[len(p.Entries)-1].ID
	}
	return p, nil
}
