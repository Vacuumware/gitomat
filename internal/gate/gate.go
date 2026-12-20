package gate

import (
	"regexp"
	"strings"

	"github.com/vacuumware/gitomat/internal/runstate"
)

const (
	Approve = "approve"
	Revise  = "revise"
	Update  = "update"
	Stop    = "stop"
)

var prefix = regexp.MustCompile("^[0-9a-f]{7,40}$")

type Request struct {
	Action, SHA, Comment   string
	ArchivedSHA, BranchSHA string
	WorkflowChanged        bool
}

type Decision struct {
	Code       string
	Idempotent bool
}

func Check(s runstate.State, r Request) Decision {
	reject := func(code string) Decision { return Decision{Code: code} }
	repeat := Decision{Idempotent: true}
	switch r.Action {
	case Approve, Revise, Update:
		if !prefix.MatchString(r.SHA) {
			return reject("usage_error")
		}
	case Stop:
	default:
		return reject("usage_error")
	}
	matches := strings.HasPrefix(s.CandidateSHA, r.SHA)
	switch s.Status {
	case "":
		return reject("not_found")
	case runstate.Cancelled:
		if s.SupersededBy != "" || s.Reason == runstate.Superseded {
			return reject("superseded")
		}
		if r.Action == Stop {
			return repeat
		}
		return reject("stopped")
	case runstate.Merged:
		if r.Action == Stop {
			return reject("invalid_state")
		}
		if r.Action == Approve && matches {
			return repeat
		}
		return reject("gate_decided")
	case runstate.Queued, runstate.Running:
		if r.Action == Stop {
			return Decision{}
		}
		if r.Action == Approve {
			return reject("invalid_state")
		}
		return reject("ticket_busy")
	case runstate.WaitingGate:
		if r.Action == Stop {
			return Decision{}
		}
	default:
		return reject("invalid_state")
	}
	if !matches {
		return reject("stale_sha")
	}
	if s.CandidateSHA != r.ArchivedSHA {
		return reject("ref_mismatch")
	}
	switch r.Action {
	case Approve:
		if s.Stale(r.BranchSHA) {
			return reject("stale_branch")
		}
	case Revise:
		if strings.TrimSpace(r.Comment) == "" {
			return reject("comment_required")
		}
	case Update:
		if !s.Stale(r.BranchSHA) {
			return reject("not_stale")
		}
		if r.WorkflowChanged {
			return reject("workflow_changed")
		}
	}
	return Decision{}
}
