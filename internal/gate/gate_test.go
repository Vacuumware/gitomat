package gate

import (
	"strings"
	"testing"

	"github.com/vacuumware/gitomat/internal/runstate"
)

const head = "abcdef0123456789abcdef0123456789abcdef01"

func TestEligibility(t *testing.T) {
	for _, c := range []struct {
		status, child string
		codes         [4]string
	}{
		{"", "", [4]string{"not_found", "not_found", "not_found", "not_found"}},
		{"queued", "", [4]string{"invalid_state", "ticket_busy", "ticket_busy", ""}},
		{"running", "", [4]string{"invalid_state", "ticket_busy", "ticket_busy", ""}},
		{"waiting_gate", "", [4]string{}},
		{"landing", "", [4]string{"invalid_state", "invalid_state", "invalid_state", "invalid_state"}},
		{"failed", "", [4]string{"invalid_state", "invalid_state", "invalid_state", "invalid_state"}},
		{"cancelled", "", [4]string{"stopped", "stopped", "stopped", "repeat"}},
		{"cancelled", "child", [4]string{"superseded", "superseded", "superseded", "superseded"}},
		{"merged", "", [4]string{"repeat", "gate_decided", "gate_decided", "invalid_state"}},
	} {
		s := runstate.State{Status: c.status, SupersededBy: c.child, CandidateSHA: head, BaseSHA: "base", MergedSHA: "different"}
		for i, a := range []string{Approve, Revise, Update, Stop} {
			r := Request{Action: a, SHA: head[:7], Comment: "fix", ArchivedSHA: head, BranchSHA: "base"}
			if a == Update {
				r.BranchSHA = "latest"
			}
			if a == Stop {
				r.SHA = ""
			}
			want := Decision{Code: c.codes[i]}
			if want.Code == "repeat" {
				want = Decision{Idempotent: true}
			}
			if got := Check(s, r); got != want {
				t.Error(c, a, got)
			}
		}
	}
}

func TestGuards(t *testing.T) {
	s := runstate.State{Status: runstate.WaitingGate, CandidateSHA: head, BaseSHA: "base"}
	for _, a := range []string{Approve, Revise, Update} {
		r := Request{Action: a, Comment: "ok", ArchivedSHA: head, BranchSHA: "base"}
		if a == Update {
			r.BranchSHA = "new"
		}
		for n := 7; n <= 40; n++ {
			r.SHA = head[:n]
			if got := Check(s, r); got != (Decision{}) {
				t.Error(a, n, got)
			}
		}
		for _, sha := range []string{"", head[:6], head + "a", strings.ToUpper(head), "abcdefg", "abcdef0 "} {
			r.SHA = sha
			if Check(s, r).Code != "usage_error" {
				t.Error(a, sha)
			}
		}
		r.SHA = "123abcd"
		if Check(s, r).Code != "stale_sha" {
			t.Error(a)
		}
	}
	for r, want := range map[Request]string{
		{Action: Approve}: "ref_mismatch", {Action: Approve, ArchivedSHA: head, BranchSHA: "new"}: "stale_branch",
		{Action: Revise, ArchivedSHA: head, Comment: " \t"}:                          "comment_required",
		{Action: Update, ArchivedSHA: head, BranchSHA: "base"}:                       "not_stale",
		{Action: Update, ArchivedSHA: head, BranchSHA: "new", WorkflowChanged: true}: "workflow_changed",
	} {
		r.SHA = head
		if got := Check(s, r); got.Code != want {
			t.Error(r, got)
		}
	}
	s.Status = runstate.Merged
	if Check(s, Request{Action: Approve, SHA: "0123456"}).Code != "gate_decided" {
		t.Error("wrong candidate")
	}
}
