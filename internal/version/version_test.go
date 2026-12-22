package version

import (
	"encoding/json"
	"reflect"
	"runtime/debug"
	"testing"
)

func vcsSettings(modified string) []debug.BuildSetting {
	s := []debug.BuildSetting{
		{Key: "-compiler", Value: "gc"},
		{Key: "vcs", Value: "git"},
		{Key: "vcs.revision", Value: "a4730c174f6f05d724919b1b9b41c3c891135984"},
		{Key: "vcs.time", Value: "2026-12-21T06:38:11Z"},
	}
	if modified != "" {
		s = append(s, debug.BuildSetting{Key: "vcs.modified", Value: modified})
	}
	return s
}

func TestFromBuildInfo(t *testing.T) {
	yes, no := true, false
	tests := []struct {
		name     string
		bi       *debug.BuildInfo
		override string
		want     Info
	}{
		{
			name: "no build info",
			want: Info{Version: "devel"},
		},
		{
			name: "local build without vcs",
			bi:   &debug.BuildInfo{GoVersion: "go1.24.0", Main: debug.Module{Version: "(devel)"}},
			want: Info{Version: "devel", GoVersion: "go1.24.0"},
		},
		{
			name: "local build from dirty checkout",
			bi: &debug.BuildInfo{GoVersion: "go1.24.0", Settings: vcsSettings("true"),
				Main: debug.Module{Version: "v0.0.0-20261221063811-a4730c174f6f+dirty"}},
			want: Info{
				Version:    "v0.0.0-20261221063811-a4730c174f6f+dirty",
				Commit:     "a4730c174f6f05d724919b1b9b41c3c891135984",
				CommitTime: "2026-12-21T06:38:11Z",
				Dirty:      &yes,
				GoVersion:  "go1.24.0",
			},
		},
		{
			name: "local build from clean checkout",
			bi:   &debug.BuildInfo{GoVersion: "go1.24.0", Settings: vcsSettings("false"), Main: debug.Module{Version: "(devel)"}},
			want: Info{
				Version:    "devel",
				Commit:     "a4730c174f6f05d724919b1b9b41c3c891135984",
				CommitTime: "2026-12-21T06:38:11Z",
				Dirty:      &no,
				GoVersion:  "go1.24.0",
			},
		},
		{
			name:     "ldflags override wins",
			bi:       &debug.BuildInfo{GoVersion: "go1.24.0", Settings: vcsSettings(""), Main: debug.Module{Version: "(devel)"}},
			override: "v0.2.0",
			want: Info{
				Version:    "v0.2.0",
				Commit:     "a4730c174f6f05d724919b1b9b41c3c891135984",
				CommitTime: "2026-12-21T06:38:11Z",
				GoVersion:  "go1.24.0",
			},
		},
		{
			name: "go install at tag",
			bi:   &debug.BuildInfo{GoVersion: "go1.24.0", Main: debug.Module{Version: "v0.2.0"}},
			want: Info{Version: "v0.2.0", GoVersion: "go1.24.0"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := fromBuildInfo(tt.bi, tt.override); !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("got %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestInfoJSONDirty(t *testing.T) {
	tests := []struct {
		name     string
		modified string
		want     any
	}{
		{"unknown status is omitted", "", nil},
		{"clean checkout", "false", false},
		{"dirty checkout", "true", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			info := fromBuildInfo(&debug.BuildInfo{Settings: vcsSettings(tt.modified)}, "")
			b, err := json.Marshal(info)
			if err != nil {
				t.Fatal(err)
			}
			var m map[string]any
			if err := json.Unmarshal(b, &m); err != nil {
				t.Fatal(err)
			}
			got, present := m["dirty"]
			if present != (tt.want != nil) || got != tt.want {
				t.Fatalf("dirty = %v (present %v), want %v: %s", got, present, tt.want, b)
			}
		})
	}
}
