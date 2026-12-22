// Package version reports which build of gm is running.
//
// Every go build of a Git checkout embeds the commit, commit time, and dirty
// flag automatically. Tagged releases may also set the version string:
//
//	go build -ldflags "-X github.com/vacuumware/gitomat/internal/version.override=v0.2.0" ./cmd/gm
package version

import (
	"runtime/debug"
	"strings"
)

// override is set with -ldflags -X for tagged release builds.
var override string

// Info describes the running gm binary. Fields the build did not record are
// empty; Dirty is nil when the checkout status is unknown so that it is never
// mistaken for a clean checkout.
type Info struct {
	Version    string `json:"version"`
	Commit     string `json:"commit,omitempty"`
	CommitTime string `json:"commit_time,omitempty"`
	Dirty      *bool  `json:"dirty,omitempty"`
	GoVersion  string `json:"go_version,omitempty"`
}

// Get returns the version information of the running binary.
func Get() Info {
	bi, _ := debug.ReadBuildInfo()
	return fromBuildInfo(bi, override)
}

func fromBuildInfo(bi *debug.BuildInfo, release string) Info {
	info := Info{Version: "devel"}
	if bi != nil {
		info.GoVersion = bi.GoVersion
		// go build of a local checkout reports "(devel)" or, from Go 1.24, a
		// VCS-derived pseudo-version; go install pkg@vX reports the tag.
		if v := bi.Main.Version; v != "" && v != "(devel)" {
			info.Version = v
		}
		for _, s := range bi.Settings {
			switch s.Key {
			case "vcs.revision":
				info.Commit = s.Value
			case "vcs.time":
				info.CommitTime = s.Value
			case "vcs.modified":
				dirty := s.Value == "true"
				info.Dirty = &dirty
			}
		}
	}
	if v := strings.TrimSpace(release); v != "" {
		info.Version = v
	}
	return info
}
