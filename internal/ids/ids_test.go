package ids

import (
	"slices"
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

func TestHandles(t *testing.T) {
	for _, c := range []struct {
		ref    Ref
		handle string
		parse  func(string) (Ref, error)
	}{
		{Ref{"gitomat", "ticket-020"}, "gitomat/020", ParseTicketRef},
		{Ref{"gitomat", "ticket-1000"}, "gitomat/1000", ParseTicketRef},
		{Ref{"gitomat", "ticket-0020"}, "gitomat/0020", ParseTicketRef},
		{Ref{"app-020", "ticket-001"}, "app-020/001", ParseTicketRef},
		{Ref{"gitomat", "ticket-020-run-003"}, "gitomat/020-003", ParseRunRef},
		{Ref{"my.app-2", "ticket-1234-run-0002"}, "my.app-2/1234-0002", ParseRunRef},
		{Ref{"ticket-001-run-001", "ticket-002-run-003"}, "ticket-001-run-001/002-003", ParseRunRef},
	} {
		if got := c.ref.Handle(); got != c.handle {
			t.Errorf("%s: handle %q, want %q", c.ref, got, c.handle)
		}
		for _, input := range []string{c.handle, c.ref.String()} {
			if got, err := c.parse(input); err != nil || got != c.ref {
				t.Errorf("parse %q = %+v, %v", input, got, err)
			}
		}
	}
	for _, s := range []string{"020", "gitomat/20", "gitomat/020-003", "gitomat/020 ", "gitomat/020\n", "gitomat/+20", "gitomat/٠٢٠", "/020", "gitomat/x/020"} {
		if _, err := ParseTicketRef(s); err == nil {
			t.Errorf("ParseTicketRef(%q) should fail", s)
		}
	}
	for _, s := range []string{"020-003", "gitomat/020", "gitomat/020-3", "gitomat/20-003", "gitomat/020-003-001", "gitomat/020-run-003", "gitomat/ticket-020-003"} {
		if _, err := ParseRunRef(s); err == nil {
			t.Errorf("ParseRunRef(%q) should fail", s)
		}
	}
	if got := RunNumber("ticket-020-run-0003"); got != "0003" {
		t.Errorf("RunNumber = %q", got)
	}
	if got := TicketNumber("ticket-0020"); got != "0020" {
		t.Errorf("TicketNumber = %q", got)
	}
}

func TestCompareRuns(t *testing.T) {
	want := []string{"ticket-020-run-001", "ticket-020-run-0002", "ticket-020-run-002", "ticket-020-run-999", "ticket-020-run-1000"}
	got := slices.Clone(want)
	slices.Reverse(got)
	slices.SortFunc(got, CompareRuns)
	if !slices.Equal(got, want) {
		t.Errorf("sorted = %v", got)
	}
}

func TestCompareTickets(t *testing.T) {
	want := []string{"ticket-000", "ticket-0001", "ticket-001", "ticket-002", "ticket-999", "ticket-1000", "ticket-99999999999999999999999"}
	got := slices.Clone(want)
	slices.Reverse(got)
	slices.SortFunc(got, CompareTickets)
	if !slices.Equal(got, want) {
		t.Errorf("sorted = %v", got)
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
