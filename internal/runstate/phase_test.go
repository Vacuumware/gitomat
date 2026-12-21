package runstate

import "testing"

func TestPhase(t *testing.T) {
	run := func(status string) State { return State{Status: status, BaseSHA: "a", HeadSHA: "b"} }
	unchanged := func(status string) State { return State{Status: status, BaseSHA: "a", HeadSHA: "a"} }
	legacy := func(status string) State {
		s := run(status)
		s.Legacy = true
		return s
	}
	stopped := State{Status: Cancelled, Reason: Stopped}
	superseded := State{Status: Cancelled, Reason: Superseded, SupersededBy: "ticket-001-run-002"}

	for _, c := range []struct {
		name string
		runs []State
		want string
	}{
		{"no runs", nil, NotStarted},
		{"queued", []State{unchanged(Queued)}, InProgress},
		{"changing", []State{unchanged(Changing)}, InProgress},
		{"checking", []State{run(Checking)}, InProgress},
		{"landing", []State{run(Landing)}, InProgress},
		{"accepted with changes", []State{run(Accepted)}, NeedsYou},
		{"accepted without changes", []State{unchanged(Accepted)}, Closed},
		{"unchecked with changes", []State{run(Unchecked)}, NeedsYou},
		{"unchecked without changes", []State{unchanged(Unchecked)}, Closed},
		{"rejected", []State{run(Rejected)}, NeedsYou},
		{"rejected without changes", []State{unchanged(Rejected)}, NeedsYou},
		{"errored", []State{run(Errored)}, NeedsYou},
		{"merged", []State{run(Merged)}, Closed},
		{"only stopped", []State{stopped}, Closed},
		{"superseded with a busy child", []State{superseded, run(Changing)}, InProgress},
		{"superseded with an open child", []State{superseded, run(Accepted)}, NeedsYou},
		{"errored next to merged", []State{run(Errored), run(Merged)}, NeedsYou},
		{"errored then stopped next to merged", []State{stopped, run(Merged)}, Closed},
		{"new run after a merge", []State{run(Merged), unchanged(Queued)}, InProgress},
		{"busy wins over open", []State{run(Rejected), run(Checking)}, InProgress},
		{"unreadable", []State{{}}, NeedsYou},
		{"unreadable next to merged", []State{run(Merged), {}}, NeedsYou},
		{"unreadable next to busy", []State{{}, run(Checking)}, InProgress},
		{"v0.1 failed", []State{legacy(Failed)}, Closed},
		{"v0.1 waiting_gate", []State{legacy(WaitingGate)}, Closed},
		{"v0.1 running", []State{legacy(Running)}, Closed},
		{"v0.1 next to open", []State{legacy(WaitingGate), run(Errored)}, NeedsYou},
	} {
		if got := Phase(c.runs); got != c.want {
			t.Errorf("%s: %s, want %s", c.name, got, c.want)
		}
	}
}
