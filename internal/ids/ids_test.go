package ids

import (
	"strings"
	"testing"
)

func TestValidators(t *testing.T) {
	cases := []struct {
		name  string
		valid func(string) bool
		good  []string
		bad   []string
	}{
		{"project", ValidProject,
			[]string{"gitomat", "a", "demo.git", "my_proj-2", "0abc", strings.Repeat("a", 64)},
			[]string{"", "Gitomat", ".hidden", "-x", "_x", "a/b", "a b", strings.Repeat("a", 65)}},
		{"workflow", ValidWorkflow,
			[]string{"default", "feature-2", "0x"},
			[]string{"", "Default", "a_b", "a.b", "-a", strings.Repeat("a", 65)}},
		{"ticket", ValidTicket,
			[]string{"ticket-001", "ticket-1000"},
			[]string{"ticket-01", "ticket-1", "Ticket-001", "ticket-001-run-001", "ticket-abc"}},
		{"run", ValidRun,
			[]string{"ticket-001-run-001", "ticket-1234-run-0002"},
			[]string{"ticket-001", "ticket-001-run-01", "ticket-01-run-001", "ticket-001-run-001x"}},
		{"step", ValidStep,
			[]string{"implement", "a", "run_tests", "re-view2"},
			[]string{"", "Implement", "1st", "-x", "a.b"}},
		{"actor", ValidActor,
			[]string{"assistant", "Web", "a.b_c-1", strings.Repeat("x", 64)},
			[]string{"", "a b", "a/b", strings.Repeat("x", 65)}},
	}
	for _, c := range cases {
		for _, s := range c.good {
			if !c.valid(s) {
				t.Errorf("%s: %q should be valid", c.name, s)
			}
		}
		for _, s := range c.bad {
			if c.valid(s) {
				t.Errorf("%s: %q should be invalid", c.name, s)
			}
		}
	}
}

func TestParseRefs(t *testing.T) {
	r, err := ParseTicketRef("gitomat/ticket-001")
	if err != nil || r != (Ref{"gitomat", "ticket-001"}) {
		t.Fatalf("ParseTicketRef = %+v, %v", r, err)
	}
	if r.String() != "gitomat/ticket-001" {
		t.Errorf("String() = %q", r.String())
	}
	r, err = ParseRunRef("demo/ticket-001-run-002")
	if err != nil || r != (Ref{"demo", "ticket-001-run-002"}) {
		t.Fatalf("ParseRunRef = %+v, %v", r, err)
	}

	for _, s := range []string{"ticket-001", "/ticket-001", "Demo/ticket-001", "demo/ticket-1", "demo/ticket-001/x", "demo/ticket-001-run-001"} {
		if _, err := ParseTicketRef(s); err == nil {
			t.Errorf("ParseTicketRef(%q) should fail", s)
		}
	}
	for _, s := range []string{"ticket-001-run-001", "demo/ticket-001", "demo/"} {
		if _, err := ParseRunRef(s); err == nil {
			t.Errorf("ParseRunRef(%q) should fail", s)
		}
	}
}

func TestValidBranch(t *testing.T) {
	for _, s := range []string{"main", "release/v1.2", "feature/a-b_c", "x@y"} {
		if !ValidBranch(s) {
			t.Errorf("%q should be valid", s)
		}
	}
	for _, s := range []string{"", "@", "HEAD", "-main", "/main", "main/", "main.", "a..b", "a//b",
		"a@{1}", "a b", "a~1", "a^", "a:b", "a?", "a*", "a[b", `a\b`, ".hidden", "a/.b", "x.lock", "a/b.lock", "a\x01"} {
		if ValidBranch(s) {
			t.Errorf("%q should be invalid", s)
		}
	}
}
