// Package storage implements the local, host-side archive engine.
//
// A Target names one directory below /archive and the detection strategy that
// must hold before bytes are written. Probe is read-only and reports the
// current mount/device basis. Archive copies one staged file into
// <Target.Path>/<Task>/<Name>, verifies its digest, commits it without
// overwriting an existing file, and persists a receipt below the data root.
package storage

import "errors"

// ArchiveRoot is the only deployment tree that may hold archive content.
const ArchiveRoot = "/archive"

// Supported target strategies. The strategy controls how the destination is
// verified before archiving; request confirmation is an application concern.
const (
	// StrategyDirect writes to a plain directory. The deployment must still
	// map /archive onto host storage unless the path is a temporary test path.
	StrategyDirect = "direct"
	// StrategyMountAuto requires an exact mount point below /archive.
	StrategyMountAuto = "mount_auto"
	// StrategyMountConfirm requires an exact mount point below /archive. The
	// application additionally requires an operator confirmation.
	StrategyMountConfirm = "mount_confirm"
)

// ErrUnsupported reports that the archive engine is unavailable on the
// current operating system. The exported API remains buildable everywhere.
var ErrUnsupported = errors.New("storage: local archive engine requires Linux")

// Target is one configured archive destination.
//
// Path must be /archive or a safe path below it. Device is the expected
// major:minor identity ("8:1") and FSType the expected filesystem type; both
// are required for mount strategies and reported by Probe as the current
// detection basis. MinFree is extra headroom in bytes that must remain free
// after every file is committed.
type Target struct {
	Name     string `json:"Name"`
	Path     string `json:"Path"`
	Strategy string `json:"Strategy"`
	Device   string `json:"Device"`
	FSType   string `json:"FSType"`
	MinFree  int64  `json:"MinFree"`
}

// Status is a read-only probe result. Identity is an opaque digest of the
// detection basis; passing it to Archive aborts the operation if the mount or
// directory was replaced in between. Device and FSType describe the current
// basis and are not copied from the configuration.
type Status struct {
	Identity string `json:"Identity"`
	Ready    bool   `json:"Ready"`
	Free     int64  `json:"Free"`
	Total    int64  `json:"Total"`
	Device   string `json:"Device"`
	FSType   string `json:"FSType"`
}
