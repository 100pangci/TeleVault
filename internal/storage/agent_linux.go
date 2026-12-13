//go:build linux

package storage

import (
	"context"
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"sync"

	"golang.org/x/sys/unix"
)

type taskLock struct {
	mutex sync.Mutex
	refs  int
}

// Agent executes host-only archive work. It never reads application
// credentials and only touches the configured staging, state and backend
// directories.
type Agent struct {
	configMu   sync.RWMutex
	config     *Config
	configPath string
	allowed    []AllowedTarget
	applyMu    sync.Mutex
	stagingFD  int
	receiptsFD int
	closeOnce  sync.Once
	locksMu    sync.Mutex
	locks      map[string]*taskLock
}

// OpenAgent validates the fixed directory handles and prepares private receipt
// storage. Backend mounts are deliberately checked per request, not at startup.
func OpenAgent(config *Config) (*Agent, error) {
	if config == nil {
		return nil, errors.New("storage: nil config")
	}
	if err := config.Validate(); err != nil {
		return nil, fmt.Errorf("storage: %w", err)
	}
	stagingFD, err := openDirectory(config.Staging, false, dirTrusted)
	if err != nil {
		return nil, fmt.Errorf("storage: open staging: %w", err)
	}
	stateFD, err := openDirectory(config.StateDir, true, dirPrivate)
	if err != nil {
		unix.Close(stagingFD)
		return nil, fmt.Errorf("storage: open state directory: %w", err)
	}
	receiptsFD, err := openDirectory(path.Join(config.StateDir, "receipts"), true, dirPrivate)
	unix.Close(stateFD)
	if err != nil {
		unix.Close(stagingFD)
		return nil, fmt.Errorf("storage: open receipt directory: %w", err)
	}
	return &Agent{
		config:     config,
		allowed:    allowedTargetsFromConfig(config),
		stagingFD:  stagingFD,
		receiptsFD: receiptsFD,
		locks:      make(map[string]*taskLock),
	}, nil
}

// OpenAgentFile loads a host configuration and remembers its path so that
// policy updates can atomically replace it and the running agent can reload.
// The startup backend destinations become the allowlist for all later policy
// changes; adding a new destination requires editing the host file and
// restarting the service.
func OpenAgentFile(filename string) (*Agent, error) {
	if !filepath.IsAbs(filename) || filepath.Clean(filename) != filename {
		return nil, errors.New("storage: config path must be a normalized absolute path")
	}
	config, err := LoadConfig(filename)
	if err != nil {
		return nil, err
	}
	agent, err := OpenAgent(config)
	if err != nil {
		return nil, err
	}
	agent.configPath = filename
	return agent, nil
}

func (a *Agent) currentConfig() *Config {
	a.configMu.RLock()
	defer a.configMu.RUnlock()
	return a.config
}

func (a *Agent) setConfig(config *Config) {
	a.configMu.Lock()
	a.config = config
	a.configMu.Unlock()
}

// Close releases the pinned directory handles. It is safe to call more than
// once.
func (a *Agent) Close() error {
	var err error
	a.closeOnce.Do(func() {
		if a.receiptsFD >= 0 {
			err = errors.Join(err, unix.Close(a.receiptsFD))
			a.receiptsFD = -1
		}
		if a.stagingFD >= 0 {
			err = errors.Join(err, unix.Close(a.stagingFD))
			a.stagingFD = -1
		}
	})
	return err
}

func (a *Agent) lockTask(task string) func() {
	a.locksMu.Lock()
	entry := a.locks[task]
	if entry == nil {
		entry = &taskLock{}
		a.locks[task] = entry
	}
	entry.refs++
	a.locksMu.Unlock()

	entry.mutex.Lock()
	return func() {
		entry.mutex.Unlock()
		a.locksMu.Lock()
		entry.refs--
		if entry.refs == 0 {
			delete(a.locks, task)
		}
		a.locksMu.Unlock()
	}
}

// Handle implements handler. Requests are validated again here so that the
// agent is safe even when used without the socket server.
func (a *Agent) Handle(ctx context.Context, request Request) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := request.Validate(); err != nil {
		return "", coded(codeInvalid, err)
	}
	config := a.currentConfig()
	if !request.archive() {
		return a.status(ctx, config, request)
	}
	unlock := a.lockTask(request.Task)
	defer unlock()

	if value, data, present, err := a.loadReceipt(request); err != nil {
		return "", coded(codeInternal, err)
	} else if present {
		if !receiptMatches(value, request) {
			return "", coded(codeConflict, errors.New("receipt belongs to a different request"))
		}
		return string(data), nil
	}

	backend, present := config.backend(request.Backend)
	if !present {
		return "", coded(codeUnknown, errors.New("unknown backend"))
	}
	return a.archive(ctx, config, backend, request)
}

func (a *Agent) status(ctx context.Context, config *Config, request Request) (string, error) {
	if request.Task == "" {
		if request.Backend == "" {
			return statusReady, nil
		}
		backend, present := config.backend(request.Backend)
		if !present {
			return "", coded(codeUnknown, errors.New("unknown backend"))
		}
		return a.backendStatus(ctx, config, backend), nil
	}
	receipts, err := a.loadTaskReceipts(request.Task)
	if err != nil {
		return "", coded(codeInternal, err)
	}
	for _, value := range receipts {
		if request.Backend == "" || request.Backend == value.Backend {
			return statusArchived, nil
		}
	}
	return statusUnknown, nil
}

func (a *Agent) archive(ctx context.Context, config *Config, backend *Backend, request Request) (string, error) {
	source, err := openSource(a.stagingFD, request)
	if err != nil {
		return "", coded(codeSource, err)
	}
	defer source.file.Close()

	required, err := requiredSpace(request.Size, backend.ReserveBytes)
	if err != nil {
		return "", coded(codeInvalid, err)
	}
	prepared, err := a.observeTarget(ctx, config, backend, required, true, nil)
	if err != nil {
		return "", coded(codeUnavailable, err)
	}
	defer unix.Close(prepared.destFD)

	temporary, err := copyToTemp(ctx, source, prepared.destFD, request)
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		var failure *codedError
		if errors.As(err, &failure) {
			return "", err
		}
		return "", coded(codeUnavailable, err)
	}
	defer func() { _ = unix.Unlinkat(prepared.destFD, temporary, 0) }()

	// Verify the destination bytes rather than trusting only the source-side stream hash.
	written, err := verifyFinal(ctx, prepared.destFD, temporary, request)
	if err != nil {
		return "", coded(codeUnavailable, err)
	}
	// Prepare and commit each obtain fresh mount information and rescan the
	// volume directory. A changed newest volume or remount aborts the commit.
	committed, err := a.observeTarget(ctx, config, backend, uint64(backend.ReserveBytes), false, prepared)
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", coded(codeUnavailable, err)
	}
	defer unix.Close(committed.destFD)
	if prepared.destDevice != committed.destDevice || prepared.destInode != committed.destInode {
		return "", coded(codeUnavailable, errors.New("destination changed during archive"))
	}

	err = commitTemporary(prepared.destFD, temporary, committed.destFD, request.Name)
	existing := errors.Is(err, unix.EEXIST)
	if err != nil && !existing {
		return "", coded(codeUnavailable, fmt.Errorf("commit archive: %w", err))
	}

	var info unix.Stat_t
	if existing {
		info, err = verifyFinal(ctx, committed.destFD, request.Name, request)
		if err != nil {
			return "", coded(codeConflict, err)
		}
		_ = unix.Unlinkat(prepared.destFD, temporary, 0)
	} else {
		if err := syncDirectory(committed.destFD); err != nil {
			return "", coded(codeUnavailable, fmt.Errorf("synchronize destination: %w", err))
		}
		info, err = fileInfoAt(committed.destFD, request.Name)
		if err != nil {
			return "", coded(codeUnavailable, err)
		}
		if info.Size != request.Size || info.Dev != written.Dev || info.Ino != written.Ino {
			return "", coded(codeUnavailable, errors.New("committed file size mismatch"))
		}
	}

	if existing {
		if err := syncDirectory(committed.destFD); err != nil {
			return "", coded(codeUnavailable, err)
		}
	}
	data, err := marshalReceipt(buildReceipt(backend, request, committed, info))
	if err != nil {
		return "", coded(codeInternal, err)
	}
	stored, err := a.storeReceipt(request, data)
	if err != nil {
		return "", coded(codeInternal, err)
	}
	return stored, nil
}

// Config exposes the immutable policy snapshot used by this agent. A policy
// update swaps the pointer; the returned value stays valid for its holder.
func (a *Agent) Config() *Config { return a.currentConfig() }

// Status returns a live, read-only view of every configured backend.
func (a *Agent) Status(ctx context.Context) (*StatusReport, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	return InspectConfig(ctx, a.currentConfig())
}

// GetPolicy returns the current editable policy and the destinations that the
// host configuration authorized at startup.
func (a *Agent) GetPolicy(ctx context.Context) (*PolicyView, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	return policyViewFromConfig(a.currentConfig(), a.allowed), nil
}

// Ping reports whether the pinned staging and receipt handles still refer to
// directories. It is used by callers that need to verify a live agent without
// touching any backend.
func (a *Agent) Ping() error {
	for _, fd := range []int{a.stagingFD, a.receiptsFD} {
		var info unix.Stat_t
		if fd < 0 {
			return errors.New("storage: agent closed")
		}
		if err := unix.Fstat(fd, &info); err != nil {
			return err
		}
		if info.Mode&unix.S_IFMT != unix.S_IFDIR {
			return errors.New("storage: pinned handle is not a directory")
		}
	}
	return nil
}
