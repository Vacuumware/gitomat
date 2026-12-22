package cli

import (
	"fmt"
	"strings"

	"github.com/vacuumware/gitomat/internal/version"
)

func runVersion(*invocation) (output, error) {
	info := version.Get()
	return output{data: info, text: versionText(info)}, nil
}

func versionText(info version.Info) string {
	var b strings.Builder
	fmt.Fprintf(&b, "gm %s\n", info.Version)
	if info.Commit != "" {
		dirty := ""
		if info.Dirty != nil && *info.Dirty {
			dirty = " (dirty)"
		}
		fmt.Fprintf(&b, "commit:      %s%s\n", info.Commit, dirty)
	}
	if info.CommitTime != "" {
		fmt.Fprintf(&b, "commit time: %s\n", info.CommitTime)
	}
	if info.GoVersion != "" {
		fmt.Fprintf(&b, "go:          %s\n", info.GoVersion)
	}
	return b.String()
}
