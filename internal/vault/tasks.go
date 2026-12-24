package vault

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

// State is the persisted lifecycle state of a task.
type State string

const (
	StateConfirm       State = "CONFIRM"
	StateQueued        State = "QUEUED"
	StateResolving     State = "RESOLVING"
	StateDownloading   State = "DOWNLOADING"
	StateRetryWait     State = "RETRY_WAIT"
	StatePaused        State = "PAUSED"
	StateFailed        State = "FAILED"
	StateCancelled     State = "CANCELLED"
	StateStaged        State = "STAGED"
	StateWaitingVolume State = "WAITING_FOR_VOLUME"
	StateArchiving     State = "ARCHIVING"
	StateCompleted     State = "COMPLETED"
)

var allStates = []State{
	StateConfirm, StateQueued, StateResolving, StateDownloading, StateRetryWait,
	StatePaused, StateFailed, StateCancelled, StateStaged, StateWaitingVolume,
	StateArchiving, StateCompleted,
}

// States returns the complete set of task states for filters and UIs.
func States() []State { return slices.Clone(allStates) }

// ValidState reports whether s is a known task state.
func ValidState(s State) bool { return slices.Contains(allStates, s) }

// ParseStates parses a comma separated state filter such as "FAILED,PAUSED".
func ParseStates(raw string) ([]State, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	var out []State
	for _, part := range strings.Split(raw, ",") {
		s := State(strings.ToUpper(strings.TrimSpace(part)))
		if !ValidState(s) {
			return nil, fail(CodeInvalid, invalid)
		}
		if !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	return out, nil
}

// TaskAction is a user initiated task transition.
type TaskAction string

const (
	ActionConfirm TaskAction = "confirm"
	ActionPause   TaskAction = "pause"
	ActionResume  TaskAction = "resume"
	ActionCancel  TaskAction = "cancel"
	ActionRetry   TaskAction = "retry"
	ActionArchive TaskAction = "archive"
	ActionRefuse  TaskAction = "refuse"
)

// ErrorCode is a stable failure reason that can be localized by any frontend.
type ErrorCode string

const (
	CodeInvalid      ErrorCode = "invalid"
	CodeForward      ErrorCode = "forward"
	CodeUnauthorized ErrorCode = "unauthorized"
	CodeNotFound     ErrorCode = "not_found"
	CodeConflict     ErrorCode = "conflict"
	CodeCapacity     ErrorCode = "capacity"
	CodeTooLarge     ErrorCode = "too_large"
	CodeOffline      ErrorCode = "offline"
	CodeStorage      ErrorCode = "storage"
	CodeConfirm      ErrorCode = "confirm"
	CodeDeclined     ErrorCode = "declined"
	CodeArchiveHeld  ErrorCode = "archive_held"
	CodeRefused      ErrorCode = "archive_refused"
	CodeDownload     ErrorCode = "download"
	CodeRetryLimit   ErrorCode = "retry_limit"
	CodeCleanup      ErrorCode = "cleanup"
	CodeInternal     ErrorCode = "internal"
)

// Task is the shared, JSON friendly view of a task used by the bot and the
// management frontend. Percent is -1 when the total size is unknown.
type Task struct {
	ID            string     `json:"id"`
	State         State      `json:"state"`
	Backend       string     `json:"backend"`
	User          int64      `json:"user"`
	Bytes         int64      `json:"bytes"`
	Total         int64      `json:"total"`
	Percent       float64    `json:"percent"`
	Speed         int64      `json:"speed"`
	ETA           int64      `json:"eta"`
	Attempts      int        `json:"attempts"`
	Error         ErrorCode  `json:"error,omitempty"`
	Source        Source     `json:"source"`
	Files         []TaskFile `json:"files,omitempty"`
	FileCount     int        `json:"file_count"`
	CanRefuse     bool       `json:"can_refuse,omitempty"`
	ArchivedCount int        `json:"archived_count"`
	CleanedCount  int        `json:"cleaned_count"`
	Cleaned       bool       `json:"cleaned"`
	Cleaning      bool       `json:"cleaning"`
	Created       int64      `json:"created"`
	Updated       int64      `json:"updated"`
}

// TaskFile describes one staged or archived file.
type TaskFile struct {
	Name     string `json:"name"`
	Size     int64  `json:"size"`
	SHA256   string `json:"sha256"`
	Archived bool   `json:"archived"`
	Cleaned  bool   `json:"cleaned"`
}

// TaskFilter selects tasks. User 0 is the operator view (all users); the bot
// always passes the real user ID.
type TaskFilter struct {
	User     int64
	States   []State
	Limit    int
	Offset   int
	HideHeld bool
}

// CleanResult reports staging files removed for explicitly selected tasks.
type CleanResult struct {
	Tasks int   `json:"tasks"`
	Files int   `json:"files"`
	Bytes int64 `json:"bytes"`
}

// TaskManager is the shared persistent task interface. *service implements it
// in-process for the bot and management server; *TaskStore implements it for a
// separate frontend process sharing the same SQLite database.
type TaskManager interface {
	Submit(ctx context.Context, user int64, src Source, confirm bool) (Task, error)
	List(ctx context.Context, filter TaskFilter) ([]Task, error)
	Get(ctx context.Context, user int64, id string) (Task, error)
	Control(ctx context.Context, user int64, id string, action TaskAction) (Task, error)
	Clean(ctx context.Context, user int64, ids []string) (CleanResult, error)
}

var (
	_ TaskManager = (*service)(nil)
	_ TaskManager = (*TaskStore)(nil)
)

var (
	errTooLarge             = errors.New("file exceeds configured limit")
	errStorage              = errors.New("storage unavailable")
	errAwaitingConfirmation = errors.New("awaiting archive confirmation")
	errArchiveDeclined      = errors.New("archive declined for this mount")
	errForward              = errors.New("forwarded message could not be correlated")
	errUnauthorized         = errors.New("not allowed")
	errConflict             = errors.New("state conflict")
	errStateChanged         = errors.New("task state changed")
)

type codedError struct {
	code ErrorCode
	err  error
}

func (e *codedError) Error() string {
	if e.err == nil {
		return string(e.code)
	}
	return string(e.code) + ": " + e.err.Error()
}

func (e *codedError) Unwrap() error { return e.err }

func fail(code ErrorCode, err error) error {
	if err == nil {
		err = errors.New(string(code))
	}
	return &codedError{code: code, err: err}
}

// ErrorCodeOf extracts a stable failure reason from an error.
func ErrorCodeOf(err error) ErrorCode {
	if err == nil {
		return ""
	}
	var c *codedError
	if errors.As(err, &c) {
		return c.code
	}
	switch {
	case errors.Is(err, invalid):
		return CodeInvalid
	case errors.Is(err, capacity):
		return CodeCapacity
	case errors.Is(err, errTooLarge):
		return CodeTooLarge
	case errors.Is(err, errAwaitingConfirmation):
		return CodeConfirm
	case errors.Is(err, errArchiveDeclined):
		return CodeDeclined
	case errors.Is(err, errStorage):
		return CodeStorage
	case errors.Is(err, errForward):
		return CodeForward
	case errors.Is(err, errUnauthorized):
		return CodeUnauthorized
	case errors.Is(err, errConflict), errors.Is(err, errStateChanged):
		return CodeConflict
	case errors.Is(err, sql.ErrNoRows):
		return CodeNotFound
	default:
		return CodeInternal
	}
}

var peerPattern = regexp.MustCompile(`^(?:[a-zA-Z][a-zA-Z0-9_]{3,31}|[1-9][0-9]{0,15})$`)

func validateSource(src Source) error {
	if !peerPattern.MatchString(src.Peer) || src.Peer == "joinchat" || src.Peer == "share" {
		return fail(CodeInvalid, invalid)
	}
	if src.Topic < 0 || src.Topic >= 2147483647 || src.First < 1 || src.Last < src.First || src.Last >= 2147483647 {
		return fail(CodeInvalid, invalid)
	}
	switch src.Mode {
	case "id":
		if src.Last-src.First >= 10000 {
			return fail(CodeInvalid, invalid)
		}
	case "time":
		if src.Last-src.First > int((31*24*time.Hour)/time.Second)-1 {
			return fail(CodeInvalid, invalid)
		}
	default:
		return fail(CodeInvalid, invalid)
	}
	if src.Extensions != "" && !extensions.MatchString(src.Extensions) {
		return fail(CodeInvalid, invalid)
	}
	if src.Album && src.Forward != nil {
		return fail(CodeInvalid, invalid)
	}
	if f := src.Forward; f != nil {
		if src.Mode != "time" || f.BotID <= 0 || f.Date < 2 || f.Update <= 0 || src.First != f.Date-1 || src.Last != f.Date+1 || f.Size < 0 || len(f.Caption) > 4096 {
			return fail(CodeForward, errForward)
		}
		if !f.Photo && f.Size == 0 && f.Name == "" {
			return fail(CodeForward, errForward)
		}
		if f.Name == "." || f.Name == ".." || strings.ContainsAny(f.Name, "/\\\x00\r\n") {
			return fail(CodeForward, errForward)
		}
	}
	return nil
}

// ParseSource validates one Telegram link or history command argument.
func ParseSource(raw string, history bool) (Source, error) {
	s, e := parse(raw, history)
	if e != nil {
		return Source{}, fail(CodeInvalid, e)
	}
	return s, nil
}

// ParseLinks validates one to ten Telegram message links, one per line.
func ParseLinks(text string) ([]Source, error) {
	links := strings.Fields(text)
	if len(links) == 0 || len(links) > 10 {
		return nil, fail(CodeInvalid, invalid)
	}
	out := make([]Source, 0, len(links))
	for _, raw := range links {
		s, e := parse(raw, false)
		if e != nil {
			return nil, fail(CodeInvalid, e)
		}
		out = append(out, s)
	}
	return out, nil
}

func (s *service) Submit(ctx context.Context, user int64, src Source, confirm bool) (Task, error) {
	if s.q.DB == nil {
		return Task{}, fail(CodeInternal, errors.New("task store unavailable"))
	}
	if user <= 0 || !slices.Contains(s.Users, user) {
		return Task{}, fail(CodeUnauthorized, errUnauthorized)
	}
	if e := validateSource(src); e != nil {
		return Task{}, e
	}
	if src.Forward != nil && s.MaxBytes > 0 && src.Forward.Size > s.MaxBytes {
		return Task{}, fail(CodeTooLarge, errTooLarge)
	}
	j, e := s.q.add(user, s.Backend, src, confirm)
	if e != nil {
		return Task{}, e
	}
	if current, err := s.q.get(j.ID); err == nil {
		j = current
	}
	s.eventsLog.limited("task_received", j.ID)
	return taskFrom(j, nil, 0, 0, 0), nil
}

func (s *service) List(ctx context.Context, filter TaskFilter) ([]Task, error) {
	return listTasks(ctx, s.q, filter)
}

func (s *service) Get(ctx context.Context, user int64, id string) (Task, error) {
	return getTask(ctx, s.q, user, id)
}

func (s *service) Control(ctx context.Context, user int64, id string, action TaskAction) (Task, error) {
	if s.q.DB == nil {
		return Task{}, fail(CodeInternal, errors.New("task store unavailable"))
	}
	controlUser := user
	if (action == ActionArchive || action == ActionRefuse) && (user == s.Owner || user == 0) {
		if j, err := s.q.getOwned(ctx, user, id); err != nil {
			return Task{}, err
		} else if action == ActionArchive && j.Error == CodeArchiveHeld {
			if err = s.retryArchiveHolds(ctx, "", j.ID); err != nil {
				return Task{}, err
			}
			s.notify(ctx, j)
			return getTask(ctx, s.q, user, id)
		}
		// The bot owner must still own the task, as checked above.
		controlUser = 0
	}
	j, e := s.q.controlTask(ctx, controlUser, id, action)
	if e != nil {
		return Task{}, e
	}
	if action == ActionArchive && (user == s.Owner || user == 0) {
		if c, err := s.request(j.Backend); err == nil && c.State == "declined" {
			if err = s.decide(ctx, "storage_retry", c.ID); err != nil {
				return Task{}, err
			}
		}
	}
	switch action {
	case ActionRefuse:
		s.eventsLog.emit("archive_refuse", id)
		select {
		case s.storageChanged <- struct{}{}:
		default:
		}
	case ActionPause:
		s.eventsLog.emit("download_pause", id)
	case ActionResume, ActionRetry:
		s.eventsLog.emit("download_resume", id)
	case ActionCancel:
		s.eventsLog.emit("download_cancel", id)
	}
	if action == ActionPause || action == ActionCancel {
		s.interrupt(id)
	}
	s.notify(ctx, j)
	return getTask(ctx, s.q, user, j.ID)
}

func (s *service) Clean(ctx context.Context, user int64, ids []string) (CleanResult, error) {
	res, e := cleanTasks(ctx, s.q, s.Config.Stage, s.Config.Data, user, ids, s.waitIdle)
	for _, id := range ids {
		if ident.MatchString(id) {
			s.notify(ctx, job{ID: id})
		}
	}
	return res, e
}

func (s *service) waitIdle(ctx context.Context, j job) error {
	s.mu.Lock()
	current := s.current
	s.mu.Unlock()
	if current != j.ID {
		return nil
	}
	s.interrupt(j.ID)
	deadline := time.NewTimer(15 * time.Second)
	defer deadline.Stop()
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
	for {
		s.mu.Lock()
		current = s.current
		s.mu.Unlock()
		if current != j.ID {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline.C:
			return fail(CodeConflict, errConflict)
		case <-tick.C:
		}
	}
}

func (s *service) userLang(ctx context.Context, user int64) Lang {
	if s.q.DB != nil {
		if l, ok := s.q.prefLang(ctx, user); ok {
			return l
		}
	}
	return LangEN
}

func (s *service) resolveLang(ctx context.Context, user int64, code string) Lang {
	if s.q.DB != nil {
		if l, ok := s.q.prefLang(ctx, user); ok {
			return l
		}
		l := MatchLanguage(code)
		_ = s.q.rememberLang(ctx, user, l)
		return l
	}
	return MatchLanguage(code)
}

func listTasks(ctx context.Context, q queue, f TaskFilter) ([]Task, error) {
	if q.DB == nil {
		return nil, fail(CodeInternal, errors.New("task store unavailable"))
	}
	if f.User < 0 {
		return nil, fail(CodeInvalid, invalid)
	}
	for _, s := range f.States {
		if !ValidState(s) {
			return nil, fail(CodeInvalid, invalid)
		}
	}
	jobs, counts, e := q.list(ctx, f)
	if e != nil {
		return nil, e
	}
	out := make([]Task, len(jobs))
	for i := range jobs {
		out[i] = taskFrom(jobs[i], nil, counts[i].Files, counts[i].Archived, counts[i].Cleaned)
		out[i].CanRefuse = counts[i].CanRefuse
	}
	return out, nil
}

func getTask(ctx context.Context, q queue, user int64, id string) (Task, error) {
	if q.DB == nil {
		return Task{}, fail(CodeInternal, errors.New("task store unavailable"))
	}
	j, e := q.getOwned(ctx, user, id)
	if e != nil {
		return Task{}, e
	}
	files, e := q.files(ctx, id)
	if e != nil {
		return Task{}, e
	}
	var archived, cleaned int
	for _, f := range files {
		if f.Archived {
			archived++
		}
		if f.Cleaned {
			cleaned++
		}
	}
	task := taskFrom(j, files, len(files), archived, cleaned)
	if j.State == StateStaged || j.State == StateWaitingVolume {
		e = q.QueryRowContext(ctx, `SELECT `+canRefuseArchive+` FROM jobs WHERE id=?`, id).Scan(&task.CanRefuse)
	}
	return task, e
}

func taskFrom(j job, files []TaskFile, fileCount, archived, cleaned int) Task {
	t := Task{
		ID: j.ID, State: j.State, Backend: j.Backend, User: j.User,
		Bytes: j.Bytes, Total: j.Total, Percent: percent(j), Speed: j.Speed, ETA: eta(j),
		Attempts: j.Attempts, Error: j.Error, Source: j.Source, Files: files,
		FileCount: fileCount, ArchivedCount: archived, CleanedCount: cleaned,
		Cleaned: j.Cleaned, Cleaning: j.Cleaning, Created: j.Created, Updated: j.Updated,
	}
	if j.State != StateDownloading {
		t.Speed, t.ETA = 0, 0
	}
	return t
}

func percent(j job) float64 {
	if j.State == StateCompleted {
		return 100
	}
	if j.Total <= 0 {
		return -1
	}
	p := float64(j.Bytes) * 100 / float64(j.Total)
	if p > 100 {
		p = 100
	}
	if p < 0 {
		p = 0
	}
	return p
}

func eta(j job) int64 {
	if j.State != StateDownloading || j.Speed <= 0 || j.Total <= j.Bytes {
		return 0
	}
	return (j.Total - j.Bytes) / j.Speed
}

// TaskStore is a database backed TaskManager for a separate frontend process.
// It never performs startup recovery, so it is safe to run next to the bot.
type TaskStore struct {
	q           queue
	stage, data string
	backend     string
}

// OpenTaskStore opens the queue database for shared read/write access. The
// optional backend is used for Submit when the database has no backend meta yet.
func OpenTaskStore(dbPath, stageDir string, backend ...string) (*TaskStore, error) {
	if !filepath.IsAbs(dbPath) || filepath.Clean(dbPath) != dbPath || !filepath.IsAbs(stageDir) || filepath.Clean(stageDir) != stageDir {
		return nil, errors.New("absolute normalized paths required")
	}
	t := &TaskStore{stage: stageDir, data: filepath.Dir(dbPath)}
	if len(backend) > 0 {
		if !ident.MatchString(backend[0]) {
			return nil, errors.New("invalid backend")
		}
		t.backend = backend[0]
	}
	q, e := openStoreDB(dbPath)
	if e != nil {
		return nil, e
	}
	t.q = q
	return t, nil
}

func (t *TaskStore) Close() error {
	if t == nil || t.q.DB == nil {
		return nil
	}
	return t.q.Close()
}

func (t *TaskStore) backendName(ctx context.Context) string {
	if t.backend != "" {
		return t.backend
	}
	v, _ := t.q.meta(ctx, "backend")
	return v
}

func (t *TaskStore) Submit(ctx context.Context, user int64, src Source, confirm bool) (Task, error) {
	if t == nil || t.q.DB == nil {
		return Task{}, fail(CodeInternal, errors.New("task store unavailable"))
	}
	if user <= 0 {
		return Task{}, fail(CodeUnauthorized, errUnauthorized)
	}
	if e := validateSource(src); e != nil {
		return Task{}, e
	}
	backend := t.backendName(ctx)
	if !ident.MatchString(backend) {
		return Task{}, fail(CodeInvalid, errors.New("backend not configured"))
	}
	j, e := t.q.add(user, backend, src, confirm)
	if e != nil {
		return Task{}, e
	}
	return getTask(ctx, t.q, user, j.ID)
}

func (t *TaskStore) List(ctx context.Context, filter TaskFilter) ([]Task, error) {
	if t == nil || t.q.DB == nil {
		return nil, fail(CodeInternal, errors.New("task store unavailable"))
	}
	return listTasks(ctx, t.q, filter)
}

func (t *TaskStore) Get(ctx context.Context, user int64, id string) (Task, error) {
	if t == nil || t.q.DB == nil {
		return Task{}, fail(CodeInternal, errors.New("task store unavailable"))
	}
	return getTask(ctx, t.q, user, id)
}

func (t *TaskStore) Control(ctx context.Context, user int64, id string, action TaskAction) (Task, error) {
	if t == nil || t.q.DB == nil {
		return Task{}, fail(CodeInternal, errors.New("task store unavailable"))
	}
	j, e := t.q.controlTask(ctx, user, id, action)
	if e != nil {
		return Task{}, e
	}
	return getTask(ctx, t.q, user, j.ID)
}

func (t *TaskStore) Clean(ctx context.Context, user int64, ids []string) (CleanResult, error) {
	if t == nil || t.q.DB == nil {
		return CleanResult{}, fail(CodeInternal, errors.New("task store unavailable"))
	}
	return cleanTasks(ctx, t.q, t.stage, t.data, user, ids, t.grace)
}

// grace prevents removing a cancelled task's files while the bot process may
// still be terminating its tdl child.
func (t *TaskStore) grace(_ context.Context, j job) error {
	if j.State == StateCancelled && !j.Cleaned && time.Since(time.Unix(j.CancelledAt, 0)) < 15*time.Second {
		return fail(CodeConflict, errConflict)
	}
	return nil
}

type cleanWait func(context.Context, job) error

func cleanTasks(ctx context.Context, q queue, stage, data string, user int64, ids []string, wait cleanWait) (CleanResult, error) {
	var res CleanResult
	if q.DB == nil {
		return res, fail(CodeInternal, errors.New("task store unavailable"))
	}
	if user < 0 || len(ids) == 0 || len(ids) > 20 {
		return res, fail(CodeInvalid, invalid)
	}
	if stage == "" || !filepath.IsAbs(stage) || data == "" || !filepath.IsAbs(data) {
		return res, fail(CodeCleanup, errors.New("staging paths unavailable"))
	}
	seen := make(map[string]bool, len(ids))
	selected := make([]job, 0, len(ids))
	for _, id := range ids {
		if !ident.MatchString(id) {
			return res, fail(CodeInvalid, invalid)
		}
		if seen[id] {
			continue
		}
		seen[id] = true
		j, e := q.cleanable(ctx, user, id)
		if e != nil {
			return res, e
		}
		if wait != nil {
			if e = wait(ctx, j); e != nil {
				return res, e
			}
		}
		selected = append(selected, j)
	}
	var first error
	for _, j := range selected {
		if e := q.reserveClean(ctx, j.ID); e != nil {
			if first == nil {
				first = e
			}
			continue
		}
		files, bytes, e := removeStage(stage, data, j.ID)
		if e != nil {
			q.releaseClean(ctx, j.ID)
			if first == nil {
				first = e
			}
			continue
		}
		if e = q.markCleaned(ctx, j.ID); e != nil {
			q.releaseClean(ctx, j.ID)
			if first == nil {
				first = e
			}
			continue
		}
		res.Tasks++
		res.Files += files
		res.Bytes += bytes
	}
	if first != nil {
		return res, fail(CodeCleanup, first)
	}
	return res, nil
}

func removeStage(stage, data, id string) (int, int64, error) {
	var files int
	var bytes int64
	dir := filepath.Join(stage, id)
	info, e := os.Lstat(dir)
	switch {
	case e == nil:
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return 0, 0, errors.New("unsafe staging path")
		}
		e = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.Type().IsRegular() {
				if info, err := d.Info(); err == nil {
					files++
					bytes += info.Size()
				}
			}
			return nil
		})
		if e != nil {
			return files, bytes, e
		}
		if e = os.RemoveAll(dir); e != nil {
			return files, bytes, e
		}
	case os.IsNotExist(e):
	default:
		return 0, 0, e
	}
	var first error
	for _, suffix := range []string{".json", ".json.new", ".json.raw"} {
		if e := os.Remove(filepath.Join(data, id+suffix)); e != nil && !os.IsNotExist(e) && first == nil {
			first = e
		}
	}
	return files, bytes, first
}

func formatTime(sec int64) string {
	return time.Unix(sec, 0).UTC().Format("2006-01-02 15:04 UTC")
}

func formatBytes(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.2f GiB", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.2f MiB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KiB", float64(n)/(1<<10))
	default:
		return fmt.Sprintf("%d B", n)
	}
}

func formatDuration(sec int64) string {
	switch {
	case sec < 60:
		return fmt.Sprintf("%ds", sec)
	case sec < 3600:
		return fmt.Sprintf("%dm%02ds", sec/60, sec%60)
	default:
		return fmt.Sprintf("%dh%02dm", sec/3600, sec%3600/60)
	}
}
