package web

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/vacuumware/gitomat/internal/app"
	"github.com/vacuumware/gitomat/internal/runstate"
)

func TestDashboardGroups(t *testing.T) {
	var runs []app.RunSummary
	for _, state := range []string{runstate.Queued, runstate.Failed, runstate.Running, runstate.Landing, runstate.WaitingGate} {
		runs = append(runs, app.RunSummary{RunID: state, State: state})
	}
	runs = append(runs, app.RunSummary{RunID: runstate.Accepted, State: runstate.Accepted, HeadSHA: "new"})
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
	if !slices.Equal(first, []string{runstate.Accepted, runstate.Landing, runstate.Running, runstate.Queued, runstate.Failed}) {
		t.Fatalf("groups start with %v", first)
	}
	if ready := views[0].Groups[0]; len(ready.Runs) != 1 {
		t.Fatalf("ready to merge = %+v, want no legacy waiting_gate run", ready.Runs)
	}
	if n := len(views[0].Groups[4].Runs); n != maxRecentFinished {
		t.Fatalf("%d finished runs listed", n)
	}
}

func TestErrorMessages(t *testing.T) {
	for code, want := range map[string]string{
		app.CodeTicketBusy: "Another run is active on this ticket.",
		"no_changes":       "no candidate changes",
		"no_change_step":   "no change step",
		"<unknown>":        "The action failed.",
	} {
		if got := errorMessage(code); !strings.Contains(got, want) {
			t.Errorf("errorMessage(%q) = %q, want it to contain %q", code, got, want)
		}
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

func TestDashboardV2(t *testing.T) {
	runs := []app.RunSummary{{State: "accepted", HeadSHA: "new"}, {State: "unchecked", HeadSHA: "new"}, {State: "changing"}, {State: "checking"}, {State: "accepted"}, {State: "rejected"}, {State: "errored"}, {State: "cancelled"}}
	groups := newDashboard(app.StatusResult{Projects: []app.ProjectStatus{{Runs: runs}}})[0].Groups
	if len(groups) != 3 || groups[0].Title != "Ready to merge" || len(groups[0].Runs) != 2 || len(groups[1].Runs) != 2 || len(groups[2].Runs) != 4 {
		t.Fatal(groups)
	}
}
