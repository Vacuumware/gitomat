package cli

import (
	"bytes"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/vacuumware/gitomat/internal/gittest"
	"github.com/vacuumware/gitomat/internal/store"
)

// touchReader records whether anything tried to read stdin.
type touchReader struct {
	r    io.Reader
	read bool
}

func (t *touchReader) Read(p []byte) (int, error) {
	t.read = true
	return t.r.Read(p)
}

func (h *harness) runStdin(stdin io.Reader, args ...string) result {
	var stdout, stderr bytes.Buffer
	code := Main(args, stdin, &stdout, &stderr, func(k string) (string, bool) {
		v, ok := h.env[k]
		return v, ok
	})
	return result{code, stdout.String(), stderr.String()}
}

// newTicketHarness registers a checkout as "demo" with default.md and
// feature.md committed on main.
func newTicketHarness(t *testing.T) *harness {
	t.Helper()
	h := newHarness(t)
	repo := gittest.NewRepo(t, "demo", "main")
	if r := h.run("init", repo, "--json"); r.code != 0 {
		t.Fatalf("init: %s %s", r.stdout, r.stderr)
	}
	gittest.WriteFile(t, repo, ".gitomat/workflows/feature.md", store.StarterWorkflow)
	gittest.Git(t, repo, "add", ".gitomat")
	gittest.Git(t, repo, "commit", "--quiet", "-m", "Add gitomat workflows")
	return h
}

func (r result) data(t *testing.T) map[string]any {
	t.Helper()
	m := r.envelope(t)
	if m["ok"] != true {
		t.Fatalf("expected ok=true (exit %d): %s", r.code, r.stdout)
	}
	return m["data"].(map[string]any)
}

func TestTicketNewBodyAndStdinRules(t *testing.T) {
	h := newTicketHarness(t)

	// Inline --body is used and stdin is never read, even when piped.
	stdin := &touchReader{r: strings.NewReader("piped text")}
	r := h.runStdin(stdin, "ticket", "new", "demo", "--title", "Inline", "--body", "inline body", "--actor", "op", "--json")
	if d := r.data(t); d["body"] != "inline body" || d["ticket_id"] != "ticket-001" {
		t.Fatalf("inline: %s", r.stdout)
	}
	if stdin.read {
		t.Fatal("--body <text> read stdin")
	}

	// --body - reads stdin until EOF.
	r = h.runStdin(strings.NewReader("from stdin\nline 2\n"), "ticket", "new", "demo", "--title", "Stdin", "--body", "-", "--actor", "op", "--json")
	if d := r.data(t); d["body"] != "from stdin\nline 2\n" {
		t.Fatalf("stdin: %s", r.stdout)
	}

	// Omitted --body gives an empty body and never reads stdin.
	stdin = &touchReader{r: strings.NewReader("piped text")}
	r = h.runStdin(stdin, "ticket", "new", "demo", "--title", "Empty", "--actor", "op", "--json")
	if d := r.data(t); d["body"] != "" {
		t.Fatalf("empty: %s", r.stdout)
	}
	if stdin.read {
		t.Fatal("omitted --body read stdin")
	}

	// --body=- form and an inline body that looks like a flag.
	r = h.runStdin(strings.NewReader("eq form"), "ticket", "new", "demo", "--title", "Eq", "--body=-", "--actor", "op", "--json")
	if d := r.data(t); d["body"] != "eq form" {
		t.Fatalf("--body=-: %s", r.stdout)
	}
	r = h.run("ticket", "new", "demo", "--title", "Dash", "--body", "--not-a-flag", "--actor", "op", "--json")
	if d := r.data(t); d["body"] != "--not-a-flag" {
		t.Fatalf("flag-like body: %s", r.stdout)
	}

	r = h.run("ticket", "show", "demo/ticket-002", "--json")
	if d := r.data(t); d["body"] != "from stdin\nline 2\n" || d["title"] != "Stdin" {
		t.Fatalf("show: %s", r.stdout)
	}
}

func TestTicketNewPayloadAndPlainText(t *testing.T) {
	h := newTicketHarness(t)
	r := h.run("ticket", "new", "demo", "--title", "Add version flag", "--actor", "assistant", "--json")
	d := r.data(t)
	want := []string{"project", "ticket_id", "title", "workflow", "created_at", "created_by", "body"}
	if len(d) != len(want) {
		t.Fatalf("payload keys: %s", r.stdout)
	}
	for _, k := range want {
		if _, ok := d[k]; !ok {
			t.Fatalf("payload missing %q: %s", k, r.stdout)
		}
	}
	if d["project"] != "demo" || d["workflow"] != "default" || d["created_by"] != "assistant" {
		t.Fatalf("payload: %s", r.stdout)
	}
	if ts, _ := d["created_at"].(string); !strings.HasSuffix(ts, "Z") || len(ts) != len("2026-12-20T16:00:00Z") {
		t.Fatalf("created_at = %v", d["created_at"])
	}

	// Interspersed flags before the positional argument, plain output.
	r = h.run("ticket", "new", "--actor", "op", "--title", "Second", "--workflow", "feature", "demo")
	if r.code != 0 || r.stdout != "created demo/002\n" {
		t.Fatalf("plain: exit %d stdout %q stderr %q", r.code, r.stdout, r.stderr)
	}
}

func TestTicketNewWorkflowSelection(t *testing.T) {
	h := newTicketHarness(t)
	r := h.run("ticket", "new", "demo", "--title", "T", "--workflow", "nope", "--actor", "op", "--json")
	if r.code != 1 || r.errorCode(t) != "not_found" || !strings.Contains(r.stdout, "default, feature") {
		t.Fatalf("unknown workflow: exit %d %s", r.code, r.stdout)
	}
	r = h.run("ticket", "new", "demo", "--title", "T", "--workflow", "nope", "--actor", "op")
	if r.code != 1 || !strings.Contains(r.stderr, "valid: default, feature") {
		t.Fatalf("unknown workflow plain: exit %d %q", r.code, r.stderr)
	}
	r = h.run("ticket", "new", "demo", "--title", "T", "--workflow", "feature", "--actor", "op", "--json")
	if d := r.data(t); d["workflow"] != "feature" {
		t.Fatalf("explicit workflow: %s", r.stdout)
	}
	r = h.run("ticket", "new", "demo", "--title", "T", "--workflow=", "--actor", "op", "--json")
	if r.code != 1 || r.errorCode(t) != "usage_error" {
		t.Fatalf("empty workflow: exit %d %s", r.code, r.stdout)
	}
}

func TestTicketNewValidation(t *testing.T) {
	h := newTicketHarness(t)
	stdin := &touchReader{r: strings.NewReader("x")}
	cases := []struct {
		args []string
		code string
		exit int
	}{
		{[]string{"ticket", "new", "demo", "--actor", "op"}, "usage_error", 1},
		{[]string{"ticket", "new", "demo", "--title", "--actor", "op"}, "usage_error", 1},
		{[]string{"ticket", "new", "--title", "T", "--actor", "op"}, "usage_error", 1},
		{[]string{"ticket", "new", "demo", "extra", "--title", "T", "--actor", "op"}, "usage_error", 1},
		{[]string{"ticket", "new", "demo/ticket-001", "--title", "T", "--actor", "op"}, "usage_error", 1},
		{[]string{"ticket", "new", "demo", "--title", " ", "--actor", "op"}, "validation_error", 1},
		{[]string{"ticket", "new", "nope", "--title", "T", "--actor", "op"}, "not_found", 1},
		{[]string{"ticket", "new", "demo", "--title", "T", "--body", "-"}, "actor_required", 1},
	}
	for _, c := range cases {
		r := h.runStdin(stdin, append(c.args, "--json")...)
		if r.code != c.exit || r.errorCode(t) != c.code {
			t.Errorf("%v: exit %d %s, want %s", c.args, r.code, r.stdout, c.code)
		}
	}
	if stdin.read {
		t.Fatal("a failed ticket new read stdin")
	}
	if r := h.run("ticket", "list", "demo", "--json"); len(r.data(t)["tickets"].([]any)) != 0 {
		t.Fatalf("failed requests created tickets: %s", r.stdout)
	}
}

func TestTicketActor(t *testing.T) {
	h := newTicketHarness(t)

	r := h.run("ticket", "new", "demo", "--title", "T", "--json")
	if r.code != 1 || r.errorCode(t) != "actor_required" {
		t.Fatalf("missing actor: exit %d %s", r.code, r.stdout)
	}
	r = h.run("ticket", "new", "demo", "--title", "T")
	if r.code != 1 || r.stdout != "" || !strings.HasPrefix(r.stderr, "gm: actor_required: ") {
		t.Fatalf("missing actor plain: exit %d %q %q", r.code, r.stdout, r.stderr)
	}
	for _, bad := range []string{"--actor=", "--actor=has space", "--actor=" + strings.Repeat("a", 65)} {
		r = h.run("ticket", "new", "demo", "--title", "T", bad, "--json")
		if r.code != 1 || r.errorCode(t) != "actor_required" {
			t.Fatalf("%s: exit %d %s", bad, r.code, r.stdout)
		}
	}

	h.env["GM_ACTOR"] = "operator"
	r = h.run("ticket", "new", "demo", "--title", "T", "--json")
	if d := r.data(t); d["created_by"] != "operator" {
		t.Fatalf("GM_ACTOR: %s", r.stdout)
	}
	r = h.run("ticket", "new", "demo", "--title", "T", "--actor", "assistant", "--json")
	if d := r.data(t); d["created_by"] != "assistant" {
		t.Fatalf("--actor must win over GM_ACTOR: %s", r.stdout)
	}
	// An explicit but empty --actor does not fall back to GM_ACTOR.
	r = h.run("ticket", "new", "demo", "--title", "T", "--actor=", "--json")
	if r.code != 1 || r.errorCode(t) != "actor_required" {
		t.Fatalf("empty --actor: exit %d %s", r.code, r.stdout)
	}
	h.env["GM_ACTOR"] = "bad actor"
	r = h.run("ticket", "new", "demo", "--title", "T", "--json")
	if r.code != 1 || r.errorCode(t) != "actor_required" {
		t.Fatalf("invalid GM_ACTOR: exit %d %s", r.code, r.stdout)
	}

	r = h.run("ticket", "show", "demo/ticket-002")
	if r.code != 0 || !strings.Contains(r.stdout, "created_by  assistant\n") {
		t.Fatalf("show plain: %q", r.stdout)
	}
}

func TestTicketLifecycleJSON(t *testing.T) {
	h := newTicketHarness(t)
	h.env["GM_ACTOR"] = "op"
	for _, title := range []string{"one", "two", "three"} {
		if r := h.run("ticket", "new", "demo", "--title", title, "--json"); r.code != 0 {
			t.Fatalf("new: %s", r.stdout)
		}
	}
	// ticket delete needs no actor.
	delete(h.env, "GM_ACTOR")

	r := h.run("ticket", "delete", "demo/ticket-002", "--json")
	d := r.data(t)
	if d["project"] != "demo" || d["ticket_id"] != "ticket-002" || d["deleted"] != true || d["idempotent"] != false || len(d) != 4 {
		t.Fatalf("delete: %s", r.stdout)
	}
	r = h.run("ticket", "delete", "demo/ticket-002", "--json")
	if r.code != 0 || r.data(t)["idempotent"] != true {
		t.Fatalf("repeat delete: exit %d %s", r.code, r.stdout)
	}

	r = h.run("ticket", "list", "demo", "--json")
	tickets := r.data(t)["tickets"].([]any)
	if len(tickets) != 2 || tickets[0].(map[string]any)["ticket_id"] != "ticket-001" || tickets[1].(map[string]any)["ticket_id"] != "ticket-003" {
		t.Fatalf("list: %s", r.stdout)
	}
	for _, tk := range tickets {
		if _, ok := tk.(map[string]any)["deleted"]; ok {
			t.Fatalf("live ticket must not carry deleted: %s", r.stdout)
		}
	}
	r = h.run("ticket", "list", "--json")
	if len(r.data(t)["tickets"].([]any)) != 2 {
		t.Fatalf("list all: %s", r.stdout)
	}

	r = h.run("ticket", "show", "demo/ticket-002", "--json")
	if d := r.data(t); d["deleted"] != true || d["title"] != "two" {
		t.Fatalf("show deleted: %s", r.stdout)
	}
	r = h.run("ticket", "show", "demo/ticket-001", "--json")
	if _, ok := r.data(t)["deleted"]; ok {
		t.Fatalf("show live ticket: %s", r.stdout)
	}

	r = h.run("ticket", "new", "demo", "--title", "four", "--actor", "op", "--json")
	if r.data(t)["ticket_id"] != "ticket-004" {
		t.Fatalf("next id: %s", r.stdout)
	}
}

func TestTicketLifecyclePlain(t *testing.T) {
	h := newTicketHarness(t)
	h.env["GM_ACTOR"] = "op"

	r := h.run("ticket", "list")
	if r.code != 0 || r.stdout != "(no tickets)\n" {
		t.Fatalf("empty list: %q", r.stdout)
	}
	h.run("ticket", "new", "demo", "--title", "First ticket", "--body", "Details here.")
	h.run("ticket", "new", "demo", "--title", "Second", "--workflow", "feature")

	r = h.run("ticket", "list", "demo")
	want := "TICKET    PHASE        MILESTONE  WORKFLOW  CREATED_BY  TITLE\n" +
		"demo/001  not_started             default   op          First ticket\n" +
		"demo/002  not_started             feature   op          Second\n"
	if r.code != 0 || r.stdout != want {
		t.Fatalf("list:\n%s\nwant:\n%s", r.stdout, want)
	}

	r = h.run("ticket", "show", "demo/ticket-001")
	for _, line := range []string{"ticket      demo/001\n", "title       First ticket\n", "phase       not_started\n", "workflow    default\n", "created_by  op\n", "\n(no runs)\n\nDetails here.\n"} {
		if !strings.Contains(r.stdout, line) {
			t.Errorf("show missing %q:\n%s", line, r.stdout)
		}
	}
	if short := h.run("ticket", "show", "demo/001"); short != r {
		t.Errorf("the handle shows\n%s\nwant\n%s", short.stdout, r.stdout)
	}
	if strings.Contains(r.stdout, "[deleted]") {
		t.Fatalf("live ticket marked deleted:\n%s", r.stdout)
	}

	r = h.run("ticket", "delete", "demo/ticket-001")
	if r.code != 0 || r.stdout != "deleted demo/001\n" {
		t.Fatalf("delete: %q", r.stdout)
	}
	r = h.run("ticket", "delete", "demo/001")
	if r.code != 0 || r.stdout != "deleted demo/001 (already deleted)\n" {
		t.Fatalf("repeat delete: %q", r.stdout)
	}
	r = h.run("ticket", "show", "demo/ticket-001")
	if !strings.HasPrefix(r.stdout, "ticket      demo/001 [deleted]\n") {
		t.Fatalf("show deleted:\n%s", r.stdout)
	}
	r = h.run("ticket", "list")
	if strings.Contains(r.stdout, "demo/001") || !strings.Contains(r.stdout, "demo/002") {
		t.Fatalf("list after delete:\n%s", r.stdout)
	}
}

func TestInvalidTicketFileCLI(t *testing.T) {
	h := newTicketHarness(t)
	h.env["GM_ACTOR"] = "op"
	h.run("ticket", "new", "demo", "--title", "Broken")
	h.run("ticket", "new", "demo", "--title", "Fine")
	path := store.New(h.state, func(string) string { return "" }).TicketPath("demo", "ticket-001")
	if err := os.WriteFile(path, []byte("not a ticket"), 0o644); err != nil {
		t.Fatal(err)
	}

	r := h.run("ticket", "list")
	want := "TICKET    PHASE        MILESTONE  WORKFLOW  CREATED_BY  TITLE\n" +
		"demo/001  not_started             -         -           ticket-001\n" +
		"demo/002  not_started             default   op          Fine\n" +
		"problem     invalid ticket " + path + ": "
	if r.code != 0 || !strings.HasPrefix(r.stdout, want) {
		t.Fatalf("list: exit %d\n%s\nwant:\n%s", r.code, r.stdout, want)
	}
	r = h.run("ticket", "show", "demo/001")
	if r.code != 0 || !strings.Contains(r.stdout, "title       ticket-001\n") || !strings.Contains(r.stdout, "created_at  -\n") ||
		!strings.Contains(r.stdout, "problem     invalid ticket "+path) {
		t.Fatalf("show: exit %d\n%s", r.code, r.stdout)
	}
	d := h.run("ticket", "show", "demo/001", "--json").data(t)
	if d["ticket_id"] != "ticket-001" || len(d["problems"].([]any)) != 1 {
		t.Fatalf("show --json = %v", d)
	}
}

func TestTicketRefErrorsCLI(t *testing.T) {
	h := newTicketHarness(t)
	h.run("ticket", "new", "demo", "--title", "T", "--actor", "op")
	cases := []struct {
		ref, code string
	}{
		{"001", "usage_error"},
		{"demo/01", "usage_error"},
		{"demo/001-001", "usage_error"},
		{"demo/999", "not_found"},
		{"ticket-001", "usage_error"},
		{"demo/ticket-1", "usage_error"},
		{"demo/TICKET-001", "usage_error"},
		{"demo/ticket-001-run-001", "usage_error"},
		{"/ticket-001", "usage_error"},
		{"nope/ticket-001", "not_found"},
		{"demo/ticket-999", "not_found"},
	}
	for _, c := range cases {
		for _, sub := range []string{"show", "delete"} {
			r := h.run("ticket", sub, c.ref, "--json")
			if r.code != 1 || r.errorCode(t) != c.code {
				t.Errorf("ticket %s %s: exit %d %s, want %s", sub, c.ref, r.code, r.stdout, c.code)
			}
		}
	}
	r := h.run("ticket", "list", "nope", "--json")
	if r.code != 1 || r.errorCode(t) != "not_found" {
		t.Fatalf("list unknown project: exit %d %s", r.code, r.stdout)
	}
	r = h.run("ticket", "list", "demo/ticket-001", "--json")
	if r.code != 1 || r.errorCode(t) != "usage_error" {
		t.Fatalf("list with ticket ref: exit %d %s", r.code, r.stdout)
	}
	for _, args := range [][]string{{"ticket", "show"}, {"ticket", "delete"}, {"ticket", "show", "demo/ticket-001", "extra"}, {"ticket", "delete", "demo/ticket-001", "--actor", "op"}} {
		r = h.run(append(args, "--json")...)
		if r.code != 1 || r.errorCode(t) != "usage_error" {
			t.Errorf("%v: exit %d %s", args, r.code, r.stdout)
		}
	}
}

func TestTicketWorkerGuard(t *testing.T) {
	h := newTicketHarness(t)
	h.run("ticket", "new", "demo", "--title", "T", "--actor", "op")
	h.env["GM_WORKER_RUN"] = "1"

	r := h.run("ticket", "new", "demo", "--title", "T2", "--actor", "op", "--json")
	if r.code != 2 || r.errorCode(t) != "worker_forbidden" {
		t.Fatalf("new: exit %d %s", r.code, r.stdout)
	}
	r = h.run("ticket", "delete", "demo/ticket-001", "--json")
	if r.code != 2 || r.errorCode(t) != "worker_forbidden" {
		t.Fatalf("delete: exit %d %s", r.code, r.stdout)
	}
	r = h.run("ticket", "edit", "demo/ticket-001", "--milestone", "v0.3", "--actor", "op", "--json")
	if r.code != 2 || r.errorCode(t) != "worker_forbidden" {
		t.Fatalf("edit: exit %d %s", r.code, r.stdout)
	}
	// Read-only ticket commands still work inside a worker.
	r = h.run("ticket", "list", "demo", "--json")
	if tickets := r.data(t)["tickets"].([]any); len(tickets) != 1 {
		t.Fatalf("list: %s", r.stdout)
	}
	r = h.run("ticket", "show", "demo/ticket-001", "--json")
	if _, deleted := r.data(t)["deleted"]; deleted {
		t.Fatalf("guarded delete must not have deleted the ticket: %s", r.stdout)
	}
	if _, edited := r.data(t)["milestone"]; edited {
		t.Fatalf("guarded edit must not have set a milestone: %s", r.stdout)
	}
}
