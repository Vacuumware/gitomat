package cli

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/vacuumware/gitomat/internal/store"
)

func TestTicketNewMilestoneCLI(t *testing.T) {
	h := newTicketHarness(t)
	h.env["GM_ACTOR"] = "op"

	d := h.run("ticket", "new", "demo", "--title", "With", "--milestone", "Sprint 3", "--json").data(t)
	if d["milestone"] != "Sprint 3" {
		t.Fatalf("with milestone: %v", d)
	}
	d = h.run("ticket", "new", "demo", "--title", "Eq", "--milestone=v0.3", "--json").data(t)
	if d["milestone"] != "v0.3" {
		t.Fatalf("--milestone=: %v", d)
	}
	for _, args := range [][]string{{}, {"--milestone", ""}, {"--milestone="}} {
		r := h.run(append([]string{"ticket", "new", "demo", "--title", "Without", "--json"}, args...)...)
		if _, ok := r.data(t)["milestone"]; ok {
			t.Fatalf("%v: milestone in payload: %s", args, r.stdout)
		}
	}
	data, err := os.ReadFile(h.store().TicketPath("demo", "ticket-003"))
	if err != nil || strings.Contains(string(data), "milestone") {
		t.Fatalf("ticket without milestone: %s %v", data, err)
	}

	for _, m := range []string{" v0.3", "v0\n3", strings.Repeat("a", 65)} {
		r := h.run("ticket", "new", "demo", "--title", "Bad", "--milestone", m, "--json")
		if r.code != 1 || r.errorCode(t) != "validation_error" {
			t.Errorf("milestone %q: exit %d %s", m, r.code, r.stdout)
		}
	}
	if ids, _ := h.store().ListTicketIDs("demo"); len(ids) != 5 {
		t.Fatalf("invalid milestones created tickets: %v", ids)
	}
}

func TestTicketEditCLI(t *testing.T) {
	h := newTicketHarness(t)
	h.run("ticket", "new", "demo", "--title", "Edit me", "--body", "Body.\n", "--actor", "op")
	path := h.store().TicketPath("demo", "ticket-001")
	original, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	r := h.run("ticket", "edit", "demo/001", "--milestone", "v0.3", "--actor", "hc")
	if r.code != 0 || r.stdout != "milestone demo/001 v0.3\n" {
		t.Fatalf("set: exit %d %q %q", r.code, r.stdout, r.stderr)
	}
	want := strings.Replace(string(original), "created_by: op\n", "created_by: op\nmilestone: v0.3\n", 1)
	if data, _ := os.ReadFile(path); string(data) != want {
		t.Fatalf("file after set:\n%s\nwant:\n%s", data, want)
	}

	h.env["GM_ACTOR"] = "hc"
	d := h.run("ticket", "edit", "demo/ticket-001", "--milestone=Sprint 4", "--json").data(t)
	if d["project"] != "demo" || d["ticket_id"] != "ticket-001" || d["milestone"] != "Sprint 4" || d["idempotent"] != false || len(d) != 4 {
		t.Fatalf("change: %v", d)
	}

	before, _ := os.Stat(path)
	time.Sleep(10 * time.Millisecond)
	d = h.run("ticket", "edit", "demo/001", "--milestone", "Sprint 4", "--json").data(t)
	if d["idempotent"] != true {
		t.Fatalf("repeat: %v", d)
	}
	if after, _ := os.Stat(path); !after.ModTime().Equal(before.ModTime()) {
		t.Fatal("idempotent edit rewrote the file")
	}

	r = h.run("ticket", "edit", "demo/001", "--milestone", "")
	if r.code != 0 || r.stdout != "milestone demo/001 cleared\n" {
		t.Fatalf("clear: exit %d %q %q", r.code, r.stdout, r.stderr)
	}
	if data, _ := os.ReadFile(path); string(data) != string(original) {
		t.Fatalf("file after clear:\n%s\nwant:\n%s", data, original)
	}
	d = h.run("ticket", "edit", "demo/001", "--milestone=", "--json").data(t)
	if d["milestone"] != "" || d["idempotent"] != true {
		t.Fatalf("repeat clear: %v", d)
	}
}

func TestTicketEditErrorsCLI(t *testing.T) {
	h := newTicketHarness(t)
	for _, title := range []string{"one", "deleted", "invalid"} {
		h.run("ticket", "new", "demo", "--title", title, "--actor", "op")
	}
	h.run("ticket", "delete", "demo/002")
	invalid := h.store().TicketPath("demo", "ticket-003")
	if err := os.WriteFile(invalid, []byte("not a ticket"), 0o644); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name string
		args []string
		exit int
		code string
	}{
		{"missing --milestone", []string{"demo/001", "--actor", "hc"}, 1, "usage_error"},
		{"--title refused", []string{"demo/001", "--title", "x", "--milestone", "v0.3", "--actor", "hc"}, 1, "usage_error"},
		{"--no-milestone refused", []string{"demo/001", "--no-milestone", "--actor", "hc"}, 1, "usage_error"},
		{"missing ref", []string{"--milestone", "v0.3", "--actor", "hc"}, 1, "usage_error"},
		{"missing actor", []string{"demo/001", "--milestone", "v0.3"}, 1, "actor_required"},
		{"empty actor", []string{"demo/001", "--milestone", "v0.3", "--actor="}, 1, "actor_required"},
		{"invalid milestone", []string{"demo/001", "--milestone", "v0.3 ", "--actor", "hc"}, 1, "validation_error"},
		{"unknown ticket", []string{"demo/009", "--milestone", "v0.3", "--actor", "hc"}, 1, "not_found"},
		{"unknown project", []string{"nope/001", "--milestone", "v0.3", "--actor", "hc"}, 1, "not_found"},
		{"deleted ticket", []string{"demo/002", "--milestone", "v0.3", "--actor", "hc"}, 2, "ticket_deleted"},
		{"invalid ticket file", []string{"demo/003", "--milestone", "v0.3", "--actor", "hc"}, 1, "validation_error"},
	}
	for _, c := range cases {
		r := h.run(append(append([]string{"ticket", "edit"}, c.args...), "--json")...)
		if r.code != c.exit || r.errorCode(t) != c.code {
			t.Errorf("%s: exit %d %s, want %d %s", c.name, r.code, r.stdout, c.exit, c.code)
		}
	}
	if data, _ := os.ReadFile(invalid); string(data) != "not a ticket" {
		t.Fatalf("invalid ticket file rewritten: %q", data)
	}
	if strings.Contains(h.run("ticket", "show", "demo/001").stdout, "milestone") {
		t.Fatal("failed edits set a milestone")
	}
}

func TestTicketEditWhileRunBusyCLI(t *testing.T) {
	h := newRunHarness(t)
	run := h.run("run", "new", "demo/001", "--json").data(t)["run_id"].(string)
	snapshot := h.store().TicketSnapshotPath("demo", run)
	frozen, err := os.ReadFile(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	r := h.run("ticket", "edit", "demo/001", "--milestone", "v0.3")
	if r.code != 0 {
		t.Fatalf("edit while busy: exit %d %q", r.code, r.stderr)
	}
	if data, _ := os.ReadFile(snapshot); string(data) != string(frozen) {
		t.Fatalf("frozen ticket.md changed:\n%s", data)
	}
}

func TestTicketListAndShowMilestoneCLI(t *testing.T) {
	h := newTicketHarness(t)
	h.env["GM_ACTOR"] = "op"
	h.run("ticket", "new", "demo", "--title", "First", "--milestone", "v0.3")
	h.run("ticket", "new", "demo", "--title", "Second")
	h.run("ticket", "new", "demo", "--title", "Third", "--milestone", "Sprint 10")
	h.run("ticket", "new", "demo", "--title", "Gone", "--milestone", "v0.3")
	h.run("ticket", "delete", "demo/004")

	r := h.run("ticket", "list")
	want := "TICKET    PHASE        MILESTONE  WORKFLOW  CREATED_BY  TITLE\n" +
		"demo/001  not_started  v0.3       default   op          First\n" +
		"demo/002  not_started             default   op          Second\n" +
		"demo/003  not_started  Sprint 10  default   op          Third\n"
	if r.code != 0 || r.stdout != want {
		t.Fatalf("list:\n%s\nwant:\n%s", r.stdout, want)
	}

	listed := func(args ...string) []string {
		t.Helper()
		d := h.run(append([]string{"ticket", "list", "--json"}, args...)...).data(t)
		var out []string
		for _, item := range d["tickets"].([]any) {
			tk := item.(map[string]any)
			m, ok := tk["milestone"]
			if ok && m == "" {
				t.Fatalf("empty milestone in payload: %v", tk)
			}
			name, _ := m.(string)
			out = append(out, tk["ticket_id"].(string)+"="+name)
		}
		return out
	}
	cases := []struct {
		args []string
		want string
	}{
		{nil, "ticket-001=v0.3 ticket-002= ticket-003=Sprint 10"},
		{[]string{"--milestone", "v0.3"}, "ticket-001=v0.3"},
		{[]string{"demo", "--milestone=v0.3"}, "ticket-001=v0.3"},
		{[]string{"--milestone", ""}, "ticket-002="},
		{[]string{"--milestone", "V0.3"}, ""},
	}
	for _, c := range cases {
		if got := strings.Join(listed(c.args...), " "); got != c.want {
			t.Errorf("list %v = %q, want %q", c.args, got, c.want)
		}
	}
	r = h.run("ticket", "list", "--milestone", "v0.3")
	if !strings.Contains(r.stdout, "demo/001") || strings.Contains(r.stdout, "demo/002") {
		t.Fatalf("plain filtered list:\n%s", r.stdout)
	}
	r = h.run("ticket", "list", "--milestone", "v9")
	if r.code != 0 || r.stdout != "(no tickets)\n" {
		t.Fatalf("unknown milestone: exit %d %q", r.code, r.stdout)
	}
	r = h.run("ticket", "list", "--milestone", " v0.3", "--json")
	if r.code != 1 || r.errorCode(t) != "validation_error" {
		t.Fatalf("invalid milestone: exit %d %s", r.code, r.stdout)
	}

	project := h.run("ticket", "list", "--json").data(t)["projects"].([]any)[0].(map[string]any)
	if _, ok := project["current_milestone"]; ok {
		t.Fatalf("unset current_milestone in payload: %v", project)
	}
	err := h.store().UpdateConfig(func(c *store.Config) error {
		p := c.Projects["demo"]
		p.CurrentMilestone = "v0.3"
		c.Projects["demo"] = p
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	project = h.run("ticket", "list", "--milestone", "", "--json").data(t)["projects"].([]any)[0].(map[string]any)
	if project["current_milestone"] != "v0.3" {
		t.Fatalf("current_milestone: %v", project)
	}

	r = h.run("ticket", "show", "demo/001")
	if !strings.Contains(r.stdout, "phase       not_started\nmilestone   v0.3\nworkflow    default\n") {
		t.Fatalf("show with milestone:\n%s", r.stdout)
	}
	if d := h.run("ticket", "show", "demo/001", "--json").data(t); d["milestone"] != "v0.3" {
		t.Fatalf("show --json: %v", d)
	}
	r = h.run("ticket", "show", "demo/002")
	if strings.Contains(r.stdout, "milestone") {
		t.Fatalf("show without milestone:\n%s", r.stdout)
	}
	if d := h.run("ticket", "show", "demo/002", "--json").data(t); d["milestone"] != nil {
		t.Fatalf("show --json without milestone: %v", d)
	}
}
