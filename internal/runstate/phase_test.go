package runstate

import "testing"

func TestPhase(t *testing.T) {
	run := func(status string) State { return State{Status: status, BaseSHA: "a", HeadSHA: "b"} }
	unchanged := func(status string) State { return State{Status: status, BaseSHA: "a", HeadSHA: "a"} }
	stopped := State{Status: Cancelled, Reason: Stopped}
	superseded := State{Status: Cancelled, Reason: Superseded, SupersededBy: "ticket-001-run-002"}

	for _, c := range []struct {
		name string
		runs []State
		want string
	}{
		{"no runs", nil, NotStarted},
		{"waiting", []State{unchanged(Waiting)}, InProgress},
		{"working", []State{unchanged(Working)}, InProgress},
		{"validating", []State{run(Validating)}, InProgress},
		{"merging", []State{run(Merging)}, InProgress},
		{"passed with changes", []State{run(Passed)}, NeedsYou},
		{"passed without changes", []State{unchanged(Passed)}, Closed},
		{"unvalidated with changes", []State{run(Unvalidated)}, NeedsYou},
		{"unvalidated without changes", []State{unchanged(Unvalidated)}, Closed},
		{"failed", []State{run(Failed)}, NeedsYou},
		{"failed without changes", []State{unchanged(Failed)}, NeedsYou},
		{"error", []State{run(Error)}, NeedsYou},
		{"merged", []State{run(Merged)}, Closed},
		{"only stopped", []State{stopped}, Closed},
		{"superseded with a busy child", []State{superseded, run(Working)}, InProgress},
		{"superseded with an open child", []State{superseded, run(Passed)}, NeedsYou},
		{"error next to merged", []State{run(Error), run(Merged)}, NeedsYou},
		{"error then stopped next to merged", []State{stopped, run(Merged)}, Closed},
		{"new run after a merge", []State{run(Merged), unchanged(Waiting)}, InProgress},
		{"busy wins over open", []State{run(Failed), run(Validating)}, InProgress},
		{"unreadable", []State{{}}, NeedsYou},
		{"unreadable next to merged", []State{run(Merged), {}}, NeedsYou},
		{"unreadable next to busy", []State{{}, run(Validating)}, InProgress},
	} {
		if got := Phase(c.runs); got != c.want {
			t.Errorf("%s: %s, want %s", c.name, got, c.want)
		}
	}
}
