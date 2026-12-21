package runstate

// Ticket phases. A ticket in any phase but Closed is open.
const (
	InProgress = "in_progress"
	NeedsYou   = "needs_you"
	NotStarted = "not_started"
	Closed     = "closed"
)

// Settled reports whether nothing is left to do on the run: it ended for good,
// it has nothing to merge, or it is view-only history.
func (s State) Settled() bool {
	if s.Legacy {
		return true
	}
	switch s.Status {
	case Merged, Cancelled:
		return true
	case Accepted, Unchecked:
		return s.HeadSHA == s.BaseSHA
	}
	return false
}

// Phase derives the phase of a ticket from the states of all its runs. The zero
// State stands for a run whose log cannot be read: it is neither busy nor
// settled, so it keeps the ticket open.
func Phase(runs []State) string {
	if len(runs) == 0 {
		return NotStarted
	}
	phase := Closed
	for _, s := range runs {
		if s.Busy() {
			return InProgress
		}
		if !s.Settled() {
			phase = NeedsYou
		}
	}
	return phase
}
