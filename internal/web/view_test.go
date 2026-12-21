package web

import (
	"fmt"
	"slices"
	"testing"

	"github.com/vacuumware/gitomat/internal/app"
	"github.com/vacuumware/gitomat/internal/runstate"
)

func TestDashboardGroups(t *testing.T) {
	var runs []app.RunSummary
	for _, state := range []string{runstate.Queued, runstate.Failed, runstate.Running, runstate.Landing, runstate.WaitingGate} {
		runs = append(runs, app.RunSummary{RunID: state, State: state})
	}
	for i := range maxRecentFinished {
		runs = append(runs, app.RunSummary{RunID: fmt.Sprint(i), State: runstate.Merged})
	}
	views := newDashboard(app.StatusResult{Projects: []app.ProjectStatus{{Project: "demo", Runs: runs}, {Project: "empty"}}})
	if len(views) != 2 || len(views[1].Groups) != 0 {
		t.Fatalf("views = %+v", views)
	}
	var first []string
	for _, g := range views[0].Groups {
		first = append(first, g.Runs[0].RunID)
	}
	if !slices.Equal(first, []string{runstate.WaitingGate, runstate.Landing, runstate.Running, runstate.Queued, runstate.Failed}) {
		t.Fatalf("groups start with %v", first)
	}
	if n := len(views[0].Groups[4].Runs); n != maxRecentFinished {
		t.Fatalf("%d finished runs listed", n)
	}
}

func TestOriginOf(t *testing.T) {
	for raw, want := range map[string]string{
		"http://127.0.0.1:8787":            "http://127.0.0.1:8787",
		"http://127.0.0.1:80":              "http://127.0.0.1",
		"https://Gitomat.Example:443/path": "https://gitomat.example",
		"https://gitomat.example:80":       "https://gitomat.example:80",
		"http://[::1]:8787/":               "http://[::1]:8787",
		"":                                 "",
		"null":                             "",
		"ftp://127.0.0.1":                  "",
		"//127.0.0.1:8787":                 "",
	} {
		if got := originOf(raw); got != want {
			t.Errorf("originOf(%q) = %q, want %q", raw, got, want)
		}
	}
}
