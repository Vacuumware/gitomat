package app

import (
	"cmp"
	"slices"
	"strings"

	"github.com/vacuumware/gitomat/internal/ids"
	"github.com/vacuumware/gitomat/internal/runstate"
)

// CompareMilestones orders milestone names naturally: runs of ASCII digits
// compare as numbers and other runs byte by byte, then the whole names byte by
// byte break ties, so v0.3 < v0.10 < v1 < v1.0.
func CompareMilestones(a, b string) int {
	ra, rb := a, b
	for ra != "" && rb != "" {
		var pa, pb string
		pa, ra = nextRun(ra)
		pb, rb = nextRun(rb)
		if c := compareRuns(pa, pb); c != 0 {
			return c
		}
	}
	return cmp.Or(cmp.Compare(len(ra), len(rb)), strings.Compare(a, b))
}

func isDigit(c byte) bool { return '0' <= c && c <= '9' }

// nextRun splits s after its leading run of digits or of other bytes.
func nextRun(s string) (run, rest string) {
	digits := isDigit(s[0])
	i := 1
	for i < len(s) && isDigit(s[i]) == digits {
		i++
	}
	return s[:i], s[i:]
}

func compareRuns(a, b string) int {
	if !isDigit(a[0]) || !isDigit(b[0]) {
		return strings.Compare(a, b)
	}
	a, b = strings.TrimLeft(a, "0"), strings.TrimLeft(b, "0")
	return cmp.Or(cmp.Compare(len(a), len(b)), strings.Compare(a, b))
}

// Kinds of the groups of the Open tab.
const (
	GroupNeedsYou = "needs_you"
	GroupNow      = "now"
	GroupLater    = "later"
	GroupNone     = "none"
)

// TicketGroup is one group of the Open tab. Milestones are the milestone names
// in its heading, in natural order: every milestone of a Now group, the one of
// a Later group, and none for Needs you and No milestone.
type TicketGroup struct {
	Kind       string         `json:"kind"`
	Milestones []string       `json:"milestones,omitempty"`
	Tickets    []TicketDetail `json:"tickets"`
}

// Executing reports whether one of the ticket's open runs is working through
// its steps. Only an in_progress ticket can have such a run.
func (t TicketDetail) Executing() bool {
	for _, r := range t.Runs {
		if slices.Contains(t.OpenRuns, r.RunID) && (runstate.State{Status: r.State}).Executing() {
			return true
		}
	}
	return false
}

// compareListed orders tickets within a group of the Open or Closed tab:
// in_progress before not_started, executing tickets first, then the most
// recently updated, then by project and descending ticket ID.
func compareListed(a, b TicketDetail) int {
	return cmp.Or(
		openPhaseRank(a.Phase)-openPhaseRank(b.Phase),
		executingRank(a)-executingRank(b),
		b.UpdatedAt.Compare(a.UpdatedAt),
		strings.Compare(a.Project, b.Project),
		ids.CompareTickets(b.TicketID, a.TicketID),
	)
}

func openPhaseRank(phase string) int {
	if phase == runstate.InProgress {
		return 0
	}
	return 1
}

func executingRank(t TicketDetail) int {
	if t.Executing() {
		return 0
	}
	return 1
}

// OpenGroups arranges the open tickets of a list for the Open tab: Needs you
// first, then Now (tickets whose milestone is their own project's
// current_milestone), one Later group per other milestone in natural order,
// and No milestone last. Closed tickets and empty groups are left out.
func OpenGroups(list TicketListResult) []TicketGroup {
	current := map[string]string{}
	for _, p := range list.Projects {
		current[p.Project] = p.CurrentMilestone
	}
	var needsYou, now, none []TicketDetail
	later := map[string][]TicketDetail{}
	for _, t := range list.Tickets {
		switch {
		case t.Phase == runstate.NeedsYou:
			needsYou = append(needsYou, t)
		case t.Phase != runstate.InProgress && t.Phase != runstate.NotStarted:
		case t.Milestone == "":
			none = append(none, t)
		case t.Milestone == current[t.Project]:
			now = append(now, t)
		default:
			later[t.Milestone] = append(later[t.Milestone], t)
		}
	}

	var groups []TicketGroup
	add := func(kind string, milestones []string, tickets []TicketDetail) {
		if len(tickets) > 0 {
			slices.SortStableFunc(tickets, compareListed)
			groups = append(groups, TicketGroup{Kind: kind, Milestones: milestones, Tickets: tickets})
		}
	}
	add(GroupNeedsYou, nil, needsYou)
	var nowMilestones []string
	for _, t := range now {
		nowMilestones = append(nowMilestones, t.Milestone)
	}
	slices.SortFunc(nowMilestones, CompareMilestones)
	add(GroupNow, slices.Compact(nowMilestones), now)
	laterMilestones := make([]string, 0, len(later))
	for m := range later {
		laterMilestones = append(laterMilestones, m)
	}
	slices.SortFunc(laterMilestones, CompareMilestones)
	for _, m := range laterMilestones {
		add(GroupLater, []string{m}, later[m])
	}
	add(GroupNone, nil, none)
	return groups
}

// ClosedTickets returns the closed tickets of a list for the Closed tab, the
// most recently updated first.
func ClosedTickets(list TicketListResult) []TicketDetail {
	var closed []TicketDetail
	for _, t := range list.Tickets {
		if t.Phase == runstate.Closed {
			closed = append(closed, t)
		}
	}
	slices.SortStableFunc(closed, compareListed)
	return closed
}
