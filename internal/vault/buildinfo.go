package vault

import (
	"runtime"
	"runtime/debug"
)

// Populated by the linked CLI before starting the HTTP server. The values
// describe the executable itself, not the user's configuration or host.
var BuildVersion = "dev"
var BuildRevision string

type buildInfo struct {
	Version, Revision, Go, Platform string
	Modified                        bool
}

func currentBuild() buildInfo {
	b := buildInfo{Version: BuildVersion, Revision: BuildRevision, Go: runtime.Version(), Platform: runtime.GOOS + "/" + runtime.GOARCH}
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, setting := range info.Settings {
			switch setting.Key {
			case "vcs.revision":
				if b.Revision == "" {
					b.Revision = setting.Value
				}
			case "vcs.modified":
				b.Modified = setting.Value == "true"
			}
		}
	}
	return b
}
