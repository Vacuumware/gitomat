package gate

import (
	"strings"
	"testing"

	"github.com/vacuumware/gitomat/internal/runstate"
)

const head = "abcdef0123456789abcdef0123456789abcdef01"

// eligibleV2 returns a request that satisfies every precondition of action.
func eligibleV2(action string) Request {
	r := Request{Action: action, SHA: head[:7], Comment: "fix", ArchivedSHA: head, BranchSHA: "base", HasChange: true}
	switch action {
	case Update:
		r.BranchSHA = "latest"
	case Resume, Stop:
		r.SHA = ""
	}
	return r
}

func TestEligibilityV2(t *testing.T) {
	actions := []string{Merge, Approve, Revise, Update, Resume, Stop}
	for _, c := range []struct {
		status, child string
		codes         [6]string
	}{
		{"", "", [6]string{"not_found", "not_found", "not_found", "not_found", "not_found", "not_found"}},
		{"waiting", "", [6]string{"invalid_state", "invalid_state", "ticket_busy", "ticket_busy", "ticket_busy", ""}},
		{"working", "", [6]string{"invalid_state", "invalid_state", "ticket_busy", "ticket_busy", "ticket_busy", ""}},
		{"validating", "", [6]string{"invalid_state", "invalid_state", "ticket_busy", "ticket_busy", "ticket_busy", ""}},
		{"passed", "", [6]string{"", "", "", "", "invalid_state", ""}},
		{"unvalidated", "", [6]string{"", "", "", "", "invalid_state", ""}},
		{"failed", "", [6]string{"invalid_state", "invalid_state", "", "invalid_state", "invalid_state", ""}},
		{"error", "", [6]string{"invalid_state", "invalid_state", "", "invalid_state", "", ""}},
		{"merging", "", [6]string{"invalid_state", "invalid_state", "invalid_state", "invalid_state", "invalid_state", "invalid_state"}},
		{"merged", "", [6]string{"repeat", "repeat", "gate_decided", "gate_decided", "gate_decided", "invalid_state"}},
		{"cancelled", "", [6]string{"stopped", "stopped", "stopped", "stopped", "stopped", "repeat"}},
		{"cancelled", "child", [6]string{"superseded", "superseded", "superseded", "superseded", "superseded", "repeat"}},
	} {
		s := runstate.State{Status: c.status, SupersededBy: c.child, BaseSHA: "base", HeadSHA: head}
		for i, a := range actions {
			want := Decision{Code: c.codes[i]}
			if want.Code == "repeat" {
				want = Decision{Idempotent: true}
			}
			if got := Check(s, eligibleV2(a)); got != want {
				t.Errorf("%s %s %s: %+v, want %+v", a, c.status, c.child, got, want)
			}
		}
	}
}

func TestPreconditionsV2(t *testing.T) {
	for _, c := range []struct {
		name, status, action string
		edit                 func(*runstate.State, *Request)
		want                 string
	}{
		{"merge without commits", "passed", Merge, func(s *runstate.State, r *Request) { s.BaseSHA, r.BranchSHA = head, head }, "no_changes"},
		{"merge other sha", "passed", Merge, func(_ *runstate.State, r *Request) { r.SHA = "1234567" }, "stale_sha"},
		{"merge onto moved branch", "unvalidated", Merge, func(_ *runstate.State, r *Request) { r.BranchSHA = "latest" }, "stale_branch"},
		{"merge moved ref", "passed", Merge, func(_ *runstate.State, r *Request) { r.ArchivedSHA = "other" }, "ref_mismatch"},
		{"dirty merge", "passed", Merge, func(_ *runstate.State, r *Request) { r.RepoDirty = true }, "dirty_repo"},
		{"dirty approve", "unvalidated", Approve, func(_ *runstate.State, r *Request) { r.RepoDirty = true }, "dirty_repo"},
		{"merge with busy sibling", "passed", Merge, func(_ *runstate.State, r *Request) { r.TicketBusy = true }, ""},
		{"merge other sha again", "merged", Merge, func(_ *runstate.State, r *Request) { r.SHA = "1234567" }, "gate_decided"},
		{"revise with busy sibling", "failed", Revise, func(_ *runstate.State, r *Request) { r.TicketBusy = true }, "ticket_busy"},
		{"revise other sha", "failed", Revise, func(_ *runstate.State, r *Request) { r.SHA = "1234567" }, "stale_sha"},
		{"revise review-only", "failed", Revise, func(_ *runstate.State, r *Request) { r.HasChange = false }, "no_change_step"},
		{"revise without comment", "failed", Revise, func(_ *runstate.State, r *Request) { r.Comment = " \t" }, "comment_required"},
		{"revise without commits", "error", Revise, func(s *runstate.State, _ *Request) { s.BaseSHA = head }, ""},
		{"update with busy sibling", "passed", Update, func(_ *runstate.State, r *Request) { r.TicketBusy = true }, "ticket_busy"},
		{"update other sha", "passed", Update, func(_ *runstate.State, r *Request) { r.SHA = "1234567" }, "stale_sha"},
		{"update without commits", "passed", Update, func(s *runstate.State, _ *Request) { s.BaseSHA = head }, "no_changes"},
		{"update current branch", "passed", Update, func(_ *runstate.State, r *Request) { r.BranchSHA = "base" }, "not_stale"},
		{"update changed workflow", "unvalidated", Update, func(_ *runstate.State, r *Request) { r.WorkflowChanged = true }, "workflow_changed"},
		{"resume with busy sibling", "error", Resume, func(_ *runstate.State, r *Request) { r.TicketBusy = true }, "ticket_busy"},
		{"resume invalid workflow", "error", Resume, func(s *runstate.State, _ *Request) { s.Reason = runstate.WorkflowInvalid }, "invalid_state"},
		{"resume interrupted", "error", Resume, func(s *runstate.State, _ *Request) { s.Reason = runstate.Interrupted }, ""},
		{"unknown action", "passed", "land", func(*runstate.State, *Request) {}, "usage_error"},
	} {
		s := runstate.State{Status: c.status, BaseSHA: "base", HeadSHA: head}
		r := eligibleV2(c.action)
		c.edit(&s, &r)
		if got := Check(s, r); got != (Decision{Code: c.want}) {
			t.Errorf("%s: %+v, want %q", c.name, got, c.want)
		}
	}
	s := runstate.State{Status: runstate.Passed, BaseSHA: "base", HeadSHA: head}
	for _, a := range []string{Merge, Approve, Revise, Update} {
		for _, sha := range []string{"", head[:6], head + "a", strings.ToUpper(head), "abcdefg"} {
			r := eligibleV2(a)
			r.SHA = sha
			if got := Check(s, r); got.Code != "usage_error" {
				t.Errorf("%s %q: %+v", a, sha, got)
			}
		}
	}
}
