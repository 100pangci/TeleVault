//go:build linux

package storage

import (
	"context"
	"errors"
	"fmt"
	"math"
	"path"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/sys/unix"
)

// Archive copies the staged file <stage>/<Task>/<Name> to
// <Target.Path>/<Name>, verifies the digest, commits without overwriting
// (adding a task-specific suffix if needed), and persists a receipt below
// <data>/receipts. The identity must be the Status.Identity returned by a
// Probe of the same target; a changed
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

	// The verified directory handle is the destination itself. Task IDs only
	// isolate staging files and receipts, not the final archive layout.
	targetFD := evidence.fd
	checkTarget := func() error {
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
		if current.status.Free < t.MinFree {
			return errors.New("storage: insufficient free space during archive")
		}
		if !current.status.Ready || current.evidence == nil {
			return errors.New("storage: target became unavailable during archive")
		}
		return nil
	}
	temporary, err := copyToTemp(ctx, source, targetFD, r, progress, checkTarget)
	if err != nil {
		return "", err
	}
	defer func() { _ = unix.Unlinkat(targetFD, temporary, 0) }()
	if _, err := verifyFileAt(ctx, targetFD, temporary, r.Size, r.SHA256); err != nil {
		return "", fmt.Errorf("storage: verify temporary file: %w", err)
	}

	// A no-replace commit makes collisions safe even with other writers.
	// Verify every reused file and remember the actual name in the receipt.
	finalName, err := commitArchiveFile(ctx, targetFD, temporary, r, checkTarget)
	if err != nil {
		return "", err
	}
	if err := syncDirectory(targetFD); err != nil {
		return "", fmt.Errorf("storage: synchronize destination: %w", err)
	}
	finalInfo, err := verifyFileAt(ctx, targetFD, finalName, r.Size, r.SHA256)
	if err != nil {
		return "", fmt.Errorf("storage: verify committed file: %w", err)
	}
	if err := checkTarget(); err != nil {
		return "", err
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
		Destination: path.Join(t.Path, finalName),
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
	if value.Mount.Point != t.Path {
		return errors.New("storage: receipt belongs to another target")
	}
	// Existing receipts from the nested layout must remain replayable after
	// upgrading. Never move or delete already archived files implicitly.
	if value.Destination == path.Join(t.Path, r.Task, r.Name) {
		taskFD, err := openChildDirectory(targetFD, r.Task, false, true)
		if err != nil {
			return fmt.Errorf("storage: receipt target is unavailable: %w", err)
		}
		defer unix.Close(taskFD)
		var info unix.Stat_t
		if err := unix.Fstat(taskFD, &info); err != nil {
			return err
		}
		if _, err := verifyFileAt(ctx, taskFD, r.Name, r.Size, r.SHA256); err != nil {
			return fmt.Errorf("storage: receipt target file cannot be verified: %w", err)
		}
		return directoryUnchanged(targetFD, r.Task, info)
	}

	name := path.Base(value.Destination)
	if value.Destination != path.Join(t.Path, name) || !archiveNameMatches(r, name) {
		return errors.New("storage: receipt belongs to another target")
	}
	if _, err := verifyFileAt(ctx, targetFD, name, r.Size, r.SHA256); err != nil {
		return fmt.Errorf("storage: receipt target file cannot be verified: %w", err)
	}
	return nil
}

const archiveNameAttempts = 100

// archiveName tries the original filename first. The stable suffix makes a
// retry after commit but before receipt persistence recover the same file.
// Keep the extension and ensure the result fits in a Linux filename even
// when the original name uses the full 255 bytes or multibyte runes.
func archiveName(r Request, attempt int) string {
	if attempt == 0 {
		return r.Name
	}
	ext := path.Ext(r.Name)
	if ext == r.Name {
		ext = ""
	}
	stem := strings.TrimSuffix(r.Name, ext)
	suffix := " (" + r.Task + ")"
	if attempt > 1 {
		suffix = fmt.Sprintf(" (%s-%d)", r.Task, attempt)
	}
	// Unusually long extensions are truncated only when necessary.
	ext = truncateFilename(ext, 255-len(suffix)-1)
	stem = truncateFilename(stem, 255-len(suffix)-len(ext))
	return stem + suffix + ext
}

func truncateFilename(name string, maxBytes int) string {
	for len(name) > maxBytes {
		_, size := utf8.DecodeLastRuneInString(name)
		name = name[:len(name)-size]
	}
	return name
}

func archiveNameMatches(r Request, name string) bool {
	for i := 0; i < archiveNameAttempts; i++ {
		if archiveName(r, i) == name {
			return true
		}
	}
	return false
}

func commitArchiveFile(ctx context.Context, fd int, temporary string, r Request, checkTarget func() error) (string, error) {
	for i := 0; i < archiveNameAttempts; i++ {
		if err := checkTarget(); err != nil {
			return "", err
		}
		name := archiveName(r, i)
		err := commitTemporary(fd, temporary, fd, name)
		if err == nil {
			return name, nil
		}
		if !errors.Is(err, unix.EEXIST) {
			return "", fmt.Errorf("storage: commit archive: %w", err)
		}
		_, verifyErr := verifyFileAt(ctx, fd, name, r.Size, r.SHA256)
		if verifyErr == nil {
			// The identical file may be from an earlier interrupted attempt.
			if err := unix.Unlinkat(fd, temporary, 0); err != nil {
				return "", fmt.Errorf("storage: remove temporary file: %w", err)
			}
			return name, nil
		}
		if !errors.Is(verifyErr, errArchiveFileConflict) {
			return "", fmt.Errorf("storage: verify existing file: %w", verifyErr)
		}
		// A regular file with different bytes owns this name. Leave it intact
		// and try the next deterministic candidate with the same temporary file.
	}
	return "", errors.New("storage: too many conflicting archive filenames")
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
