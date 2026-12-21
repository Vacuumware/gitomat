package gate

import (
	"strings"

	"github.com/vacuumware/gitomat/internal/runstate"
)

// Actions that only CheckV2 accepts. It treats Approve as an alias of Merge.
const (
	Merge  = "merge"
	Resume = "resume"
)

// RequestV2 is an operator action with the facts its eligibility depends on.
type RequestV2 struct {
	Action, SHA, Comment   string
	ArchivedSHA, BranchSHA string
	// WorkflowChanged reports that the target branch no longer has the
	// workflow the run was frozen with.
	WorkflowChanged bool
	// TicketBusy reports that a sibling run occupies the ticket.
	TicketBusy bool
	RepoDirty  bool
	// HasChange reports that the run's workflow has a change step.
	HasChange bool
}

// CheckV2 decides whether an action is allowed on a run.
func CheckV2(s runstate.State, r RequestV2) Decision {
	if r.Action == Approve {
		r.Action = Merge
	}
	switch r.Action {
	case Merge, Revise, Update:
		if !prefix.MatchString(r.SHA) {
			return Decision{Code: "usage_error"}
		}
	case Resume, Stop:
	default:
		return Decision{Code: "usage_error"}
	}
	switch s.Status {
	case "":
		return Decision{Code: "not_found"}
	case runstate.Cancelled:
		return checkCancelled(s, r)
	case runstate.Merged:
		return checkMerged(s, r)
	}
	if r.Action == Stop {
		if s.Final() || s.Status == runstate.Landing || s.Status == runstate.Running || s.Status == runstate.WaitingGate {
			return Decision{Code: "invalid_state"}
		}
		return Decision{}
	}
	if r.Action != Merge && (s.Status == runstate.Queued || s.Executing()) {
		return Decision{Code: "ticket_busy"}
	}
	if !eligible(s.Status, r.Action) {
		return Decision{Code: "invalid_state"}
	}
	return Decision{Code: precondition(s, r)}
}

func checkCancelled(s runstate.State, r RequestV2) Decision {
	switch {
	case r.Action == Stop:
		return Decision{Idempotent: true}
	case s.SupersededBy != "" || s.Reason == runstate.Superseded:
		return Decision{Code: "superseded"}
	}
	return Decision{Code: "stopped"}
}

func checkMerged(s runstate.State, r RequestV2) Decision {
	switch {
	case r.Action == Stop:
		return Decision{Code: "invalid_state"}
	case r.Action == Merge && strings.HasPrefix(s.HeadSHA, r.SHA):
		return Decision{Idempotent: true}
	}
	return Decision{Code: "gate_decided"}
}

func eligible(status, action string) bool {
	switch status {
	case runstate.Accepted, runstate.Unchecked:
		return action != Resume
	case runstate.Rejected:
		return action == Revise
	case runstate.Errored:
		return action == Revise || action == Resume
	}
	return false
}

// precondition returns the code of the first unmet precondition of an action
// that the run's status allows, or "".
func precondition(s runstate.State, r RequestV2) string {
	if r.Action != Merge && r.TicketBusy {
		return "ticket_busy"
	}
	if r.Action == Resume {
		if s.Reason == runstate.WorkflowInvalid {
			return "invalid_state"
		}
		return ""
	}
	if !strings.HasPrefix(s.HeadSHA, r.SHA) {
		return "stale_sha"
	}
	if r.Action == Revise {
		switch {
		case !r.HasChange:
			return "no_change_step"
		case strings.TrimSpace(r.Comment) == "":
			return "comment_required"
		}
		return ""
	}
	stale := r.BranchSHA != s.BaseSHA
	switch {
	case s.HeadSHA == s.BaseSHA:
		return "no_changes"
	case r.Action == Merge && s.HeadSHA != r.ArchivedSHA:
		return "ref_mismatch"
	case r.Action == Merge && stale:
		return "stale_branch"
	case r.Action == Merge && r.RepoDirty:
		return "dirty_repo"
	case r.Action == Update && !stale:
		return "not_stale"
	case r.Action == Update && r.WorkflowChanged:
		return "workflow_changed"
	}
	return ""
}
