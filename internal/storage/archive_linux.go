//go:build linux

package storage

import (
	"context"
	"errors"
	"fmt"
	"math"
	"path"
	"time"

	"golang.org/x/sys/unix"
)

// Archive copies the staged file <stage>/<Task>/<Name> to
// <Target.Path>/<Task>/<Name>, verifies the digest, commits without
// overwriting, and persists a receipt below <data>/receipts. The identity must
// be the Status.Identity returned by a Probe of the same target; a changed
// mount or directory aborts the archive.
func Archive(ctx context.Context, stage, data string, t Target, identity string, r Request) (string, error) {
	return ArchiveProgress(ctx, stage, data, t, identity, r, nil)
}

// ArchiveProgress behaves like Archive and additionally reports the cumulative
// number of copied bytes after each successful write. The callback is called
// synchronously from the copy goroutine and may be nil.
func ArchiveProgress(ctx context.Context, stage, data string, t Target, identity string, r Request, progress func(int64)) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if err := validateTargetShape(t); err != nil {
		return "", err
	}
	if r.Backend != t.Name || (t.Strategy != StrategyDirect && (t.Device == "" || t.FSType == "")) {
		return "", errors.New("storage: missing or mismatched target baseline")
	}
	if err := r.Validate(); err != nil {
		return "", fmt.Errorf("storage: invalid request: %w", err)
	}
	if err := validateAbsolutePath(stage); err != nil {
		return "", fmt.Errorf("storage: invalid staging directory: %w", err)
	}
	if err := validateAbsolutePath(data); err != nil {
		return "", fmt.Errorf("storage: invalid data directory: %w", err)
	}
	if identity == "" {
		return "", errors.New("storage: target identity is required")
	}

	// A durable receipt may short-circuit the copy, but only after the target
	// and the already-committed file are revalidated below.
	replayFD, replayPresent, err := openReceiptDirectory(data, false)
	if err != nil {
		return "", err
	}
	if replayPresent {
		defer unix.Close(replayFD)
		value, raw, present, err := loadReceiptAt(replayFD, t.Path, r)
		if err != nil {
			return "", err
		}
		if present {
			if !receiptMatches(value, r) {
				return "", errors.New("storage: receipt belongs to a different request")
			}
			// Replay is only safe while the target still matches the probed
			// mount and the archived file still matches its digest. Otherwise
			// the caller must not delete staging.
			if err := replayReceipt(ctx, t, identity, r, value); err != nil {
				return "", err
			}
			return string(raw), nil
		}
	}

	stageFD, err := openAbsoluteDirectory(stage)
	if err != nil {
		return "", fmt.Errorf("storage: open staging directory: %w", err)
	}
	defer unix.Close(stageFD)
	source, _, err := openStagedFile(stageFD, r)
	if err != nil {
		return "", fmt.Errorf("storage: %w", err)
	}
	defer source.Close()

	inspection, err := inspectTarget(t)
	if err != nil {
		return "", err
	}
	if inspection.evidence == nil {
		reason := inspection.reason
		if reason == "" {
			reason = "target is not ready"
		}
		return "", fmt.Errorf("storage: %s", reason)
	}
	evidence := inspection.evidence
	defer unix.Close(evidence.fd)
	if inspection.status.Identity != identity {
		return "", errors.New("storage: target identity changed since probe")
	}

	required, err := requiredSpace(r.Size, t.MinFree)
	if err != nil {
		return "", err
	}
	if uint64(inspection.status.Free) < required {
		return "", errors.New("storage: insufficient free space")
	}

	taskFD, err := openChildDirectory(evidence.fd, r.Task, true, true)
	if err != nil {
		return "", fmt.Errorf("storage: open task directory: %w", err)
	}
	defer unix.Close(taskFD)
	var taskInfo unix.Stat_t
	if err := unix.Fstat(taskFD, &taskInfo); err != nil {
		return "", fmt.Errorf("storage: stat task directory: %w", err)
	}
	if taskInfo.Mode&unix.S_IFMT != unix.S_IFDIR {
		return "", errors.New("storage: task destination is not a directory")
	}
	if taskMount, ok := statMountID(taskFD); !ok || taskMount != evidence.mountID {
		return "", errors.New("storage: cannot verify task directory mount")
	}
	free, _, readOnly, err := statFilesystem(taskFD)
	if err != nil {
		return "", err
	}
	if readOnly {
		return "", errors.New("storage: destination filesystem is read-only")
	}
	if uint64(free) < required {
		return "", errors.New("storage: insufficient free space")
	}

	temporary, err := copyToTemp(ctx, source, taskFD, r, progress, func() error {
		if err := ctx.Err(); err != nil {
			return err
		}
		current, err := inspectTarget(t)
		if err != nil {
			return err
		}
		if current.evidence != nil {
			_ = unix.Close(current.evidence.fd)
		}
		if current.status.Identity != identity {
			return errors.New("storage: target changed during archive")
		}
		if !current.status.Ready {
			if current.status.Free < t.MinFree {
				return errors.New("storage: insufficient free space during archive")
			}
			return errors.New("storage: target became unavailable during archive")
		}
		if current.status.Free < t.MinFree {
			return errors.New("storage: insufficient free space during archive")
		}
		return directoryUnchanged(evidence.fd, r.Task, taskInfo)
	})
	if err != nil {
		return "", err
	}
	defer func() { _ = unix.Unlinkat(taskFD, temporary, 0) }()
	if _, err := verifyFileAt(ctx, taskFD, temporary, r.Size, r.SHA256); err != nil {
		return "", fmt.Errorf("storage: verify temporary file: %w", err)
	}

	// Re-check the target after the copy and prove that the task directory is
	// still reachable through the pinned target handle.
	again, err := inspectTarget(t)
	if err != nil {
		return "", err
	}
	if again.evidence != nil {
		_ = unix.Close(again.evidence.fd)
	}
	if again.evidence == nil || again.status.Identity != identity ||
		again.status.Identity != inspection.status.Identity {
		return "", errors.New("storage: target changed during archive")
	}
	if uint64(again.status.Free) < uint64(t.MinFree) {
		return "", errors.New("storage: insufficient free space before commit")
	}
	if err := directoryUnchanged(evidence.fd, r.Task, taskInfo); err != nil {
		return "", fmt.Errorf("storage: %w", err)
	}

	err = commitTemporary(taskFD, temporary, taskFD, r.Name)
	if errors.Is(err, unix.EEXIST) {
		// A previous attempt may have committed just before a crash.
		_ = unix.Unlinkat(taskFD, temporary, 0)
	} else if err != nil {
		return "", fmt.Errorf("storage: commit archive: %w", err)
	}
	if err = syncDirectory(taskFD); err != nil {
		return "", fmt.Errorf("storage: synchronize destination: %w", err)
	}
	finalInfo, err := verifyFileAt(ctx, taskFD, r.Name, r.Size, r.SHA256)
	if err != nil {
		return "", fmt.Errorf("storage: verify committed file: %w", err)
	}

	// The final target check happens after commit so a receipt is only
	// persisted while the path still names the verified mount.
	last, err := inspectTarget(t)
	if err != nil {
		return "", err
	}
	if last.evidence != nil {
		_ = unix.Close(last.evidence.fd)
	}
	if last.evidence == nil || last.status.Identity != identity {
		return "", errors.New("storage: target changed during commit")
	}
	if err := directoryUnchanged(evidence.fd, r.Task, taskInfo); err != nil {
		return "", fmt.Errorf("storage: %w", err)
	}

	mount := receiptMount{Point: t.Path}
	if evidence.hasEntry {
		mount = receiptMount{
			ID:     evidence.entry.ID,
			Point:  t.Path,
			Source: evidence.entry.Source,
			FSType: evidence.entry.FSType,
		}
	} else if inspection.status.FSType != "" {
		mount.FSType = inspection.status.FSType
	}
	value := receipt{
		Version:     receiptVersion,
		Task:        r.Task,
		Backend:     r.Backend,
		Name:        r.Name,
		SHA256:      r.SHA256,
		Size:        r.Size,
		Mount:       mount,
		Destination: path.Join(t.Path, r.Task, r.Name),
		Committed:   modificationTime(finalInfo).Format(time.RFC3339Nano),
	}
	raw, err := marshalReceipt(value)
	if err != nil {
		return "", fmt.Errorf("storage: build receipt: %w", err)
	}
	receiptFD, present, err := openReceiptDirectory(data, true)
	if err != nil {
		return "", err
	}
	if !present {
		return "", errors.New("storage: receipt directory is unavailable")
	}
	defer unix.Close(receiptFD)
	return storeReceipt(receiptFD, t.Path, r, raw)
}

// replayReceipt returns a durable receipt only when the target is still the
// probed mount before and after the destination file is verified. The target
// handle is pinned for the verification so a mount change cannot redirect the
// read between the two inspections.
func replayReceipt(ctx context.Context, t Target, identity string, r Request, value receipt) error {
	before, err := inspectTarget(t)
	if err != nil {
		return err
	}
	if before.evidence == nil {
		reason := before.reason
		if reason == "" {
			reason = "target is not ready"
		}
		return fmt.Errorf("storage: %s", reason)
	}
	defer unix.Close(before.evidence.fd)
	if !before.status.Ready || before.status.Identity != identity {
		return errors.New("storage: target identity changed since probe")
	}
	if err := verifyReceiptTarget(ctx, before.evidence.fd, t, r, value); err != nil {
		return err
	}
	after, err := inspectTarget(t)
	if err != nil {
		return err
	}
	if after.evidence != nil {
		_ = unix.Close(after.evidence.fd)
	}
	if after.evidence == nil || !after.status.Ready || after.status.Identity != identity {
		return errors.New("storage: target changed during receipt replay")
	}
	return nil
}

// verifyReceiptTarget binds a durable receipt to this exact destination and
// proves that the committed file still has the requested bytes. The caller
// passes a pinned target handle so the check cannot race a path replacement.
// A stale or damaged target must never let the caller clean staging.
func verifyReceiptTarget(ctx context.Context, targetFD int, t Target, r Request, value receipt) error {
	expected := path.Join(t.Path, r.Task, r.Name)
	if value.Mount.Point != t.Path || value.Destination != expected {
		return errors.New("storage: receipt belongs to another target")
	}
	taskFD, err := openChildDirectory(targetFD, r.Task, false, true)
	if err != nil {
		return fmt.Errorf("storage: receipt target is unavailable: %w", err)
	}
	defer unix.Close(taskFD)
	if _, err := verifyFileAt(ctx, taskFD, r.Name, r.Size, r.SHA256); err != nil {
		return fmt.Errorf("storage: receipt target file cannot be verified: %w", err)
	}
	return nil
}

func requiredSpace(size, minFree int64) (uint64, error) {
	if size < 0 || minFree < 0 {
		return 0, errors.New("storage: invalid space requirement")
	}
	if uint64(size) > math.MaxUint64-uint64(minFree) {
		return 0, errors.New("storage: space requirement overflow")
	}
	return uint64(size) + uint64(minFree), nil
}
