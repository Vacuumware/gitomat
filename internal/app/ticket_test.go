package app

import (
	"context"
	"encoding/json"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vacuumware/gitomat/internal/gittest"
	"github.com/vacuumware/gitomat/internal/runstate"
	"github.com/vacuumware/gitomat/internal/store"
)

// newProject registers a checkout as "demo" with default.md and feature.md
// committed on main, plus an uncommitted draft.md.
func newProject(t *testing.T) (*store.Store, func(string) string, string) {
	t.Helper()
	st, getenv := newStore(t)
	repo := gittest.NewRepo(t, "demo", "main")
	if _, err := Init(context.Background(), st, getenv, InitRequest{Path: repo}); err != nil {
		t.Fatal(err)
	}
	gittest.WriteFile(t, repo, ".gitomat/workflows/feature.md", store.StarterWorkflow)
	gittest.Git(t, repo, "add", ".gitomat")
	gittest.Git(t, repo, "commit", "--quiet", "-m", "Add gitomat workflows")
	gittest.WriteFile(t, repo, ".gitomat/workflows/draft.md", store.StarterWorkflow)
	return st, getenv, repo
}

func TestTicketNew(t *testing.T) {
	st, getenv, _ := newProject(t)
	ctx := context.Background()
	before := time.Now().UTC().Truncate(time.Second)

	tk, err := TicketNew(ctx, st, getenv, TicketNewRequest{Project: "demo", Title: "  First  ", Body: "Do it.\n", Actor: "assistant"})
	if err != nil {
		t.Fatal(err)
	}
	if tk.Project != "demo" || tk.TicketID != "ticket-001" || tk.Title != "First" || tk.Workflow != "default" ||
		tk.CreatedBy != "assistant" || tk.Body != "Do it.\n" || tk.Deleted || tk.CreatedAt.Before(before) {
		t.Fatalf("ticket = %+v", tk)
	}
	stored, err := st.ReadTicket("demo", "ticket-001")
	if err != nil || stored.CreatedBy != "assistant" || stored.Body != "Do it.\n" || stored.Workflow != "default" {
		t.Fatalf("stored = %+v, %v", stored, err)
	}

	tk, err = TicketNew(ctx, st, getenv, TicketNewRequest{Project: "demo", Title: "Second", Workflow: "feature", Actor: "op"})
	if err != nil || tk.TicketID != "ticket-002" || tk.Workflow != "feature" || tk.Body != "" {
		t.Fatalf("ticket = %+v, %v", tk, err)
	}
}

func TestTicketNewUsesProjectDefaultWorkflow(t *testing.T) {
	st, getenv, _ := newProject(t)
	err := st.UpdateConfig(func(c *store.Config) error {
		p := c.Projects["demo"]
		p.DefaultWorkflow = "feature"
		c.Projects["demo"] = p
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	tk, err := TicketNew(context.Background(), st, getenv, TicketNewRequest{Project: "demo", Title: "T", Actor: "op"})
	if err != nil || tk.Workflow != "feature" {
		t.Fatalf("ticket = %+v, %v", tk, err)
	}
}

func TestTicketNewFailures(t *testing.T) {
	st, getenv, _ := newProject(t)
	ctx := context.Background()
	cases := []struct {
		name string
		req  TicketNewRequest
		code string
	}{
		{"no actor", TicketNewRequest{Project: "demo", Title: "T"}, CodeActorRequired},
		{"invalid actor", TicketNewRequest{Project: "demo", Title: "T", Actor: "a b"}, CodeActorRequired},
		{"blank title", TicketNewRequest{Project: "demo", Title: " \t", Actor: "op"}, CodeValidation},
		{"multi-line title", TicketNewRequest{Project: "demo", Title: "a\nb", Actor: "op"}, CodeValidation},
		{"unknown project", TicketNewRequest{Project: "nope", Title: "T", Actor: "op"}, CodeNotFound},
		{"invalid project", TicketNewRequest{Project: "Bad/x", Title: "T", Actor: "op"}, CodeUsage},
		{"invalid workflow name", TicketNewRequest{Project: "demo", Title: "T", Workflow: "Bad_Name", Actor: "op"}, CodeValidation},
		{"uncommitted workflow", TicketNewRequest{Project: "demo", Title: "T", Workflow: "draft", Actor: "op"}, CodeNotFound},
	}
	for _, c := range cases {
		_, err := TicketNew(ctx, st, getenv, c.req)
		if err == nil {
			t.Errorf("%s: no error", c.name)
			continue
		}
		wantCode(t, err, c.code)
	}
	if tickets, _ := st.ListTicketIDs("demo"); len(tickets) != 0 {
		t.Fatalf("failed requests wrote tickets: %+v", tickets)
	}
}

func TestTicketNewUnknownWorkflowListsValidNames(t *testing.T) {
	st, getenv, _ := newProject(t)
	_, err := TicketNew(context.Background(), st, getenv, TicketNewRequest{Project: "demo", Title: "T", Workflow: "missing", Actor: "op"})
	wantCode(t, err, CodeNotFound)
	appErr := err.(*Error)
	if !strings.Contains(appErr.Message, "default, feature") || strings.Contains(appErr.Message, "draft") {
		t.Fatalf("message = %q", appErr.Message)
	}
	names, _ := appErr.Detail["workflows"].([]string)
	if strings.Join(names, ",") != "default,feature" {
		t.Fatalf("detail = %v", appErr.Detail)
	}
}

func TestTicketNewNoProjectsRegistered(t *testing.T) {
	st, getenv := newStore(t)
	_, err := TicketNew(context.Background(), st, getenv, TicketNewRequest{Project: "demo", Title: "T", Actor: "op"})
	wantCode(t, err, CodeNotFound)
}

func TestTicketListShowDelete(t *testing.T) {
	st, getenv, _ := newProject(t)
	ctx := context.Background()
	for _, title := range []string{"one", "two", "three"} {
		if _, err := TicketNew(ctx, st, getenv, TicketNewRequest{Project: "demo", Title: title, Actor: "op"}); err != nil {
			t.Fatal(err)
		}
	}

	res, err := TicketDelete(context.Background(), st, getenv, "demo/ticket-002")
	if err != nil || res != (TicketDeleteResult{Project: "demo", TicketID: "ticket-002", Deleted: true}) {
		t.Fatalf("delete = %+v, %v", res, err)
	}
	res, err = TicketDelete(context.Background(), st, getenv, "demo/ticket-002")
	if err != nil || !res.Idempotent || !res.Deleted {
		t.Fatalf("repeat delete = %+v, %v", res, err)
	}

	list, err := TicketList(ctx, st, getenv, "demo", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(list.Tickets) != 2 || list.Tickets[0].TicketID != "ticket-001" || list.Tickets[1].TicketID != "ticket-003" {
		t.Fatalf("list = %+v", list)
	}
	all, err := TicketList(ctx, st, getenv, "", nil)
	if err != nil || len(all.Tickets) != 2 {
		t.Fatalf("list all = %+v, %v", all, err)
	}

	shown, err := TicketShow(ctx, st, getenv, "demo/ticket-002")
	if err != nil || !shown.Deleted || shown.Title != "two" {
		t.Fatalf("show = %+v, %v", shown, err)
	}

	next, err := TicketNew(ctx, st, getenv, TicketNewRequest{Project: "demo", Title: "four", Actor: "op"})
	if err != nil || next.TicketID != "ticket-004" {
		t.Fatalf("next = %+v, %v", next, err)
	}
	// Deleting the highest ticket must not let its number be reused.
	if _, err := TicketDelete(context.Background(), st, getenv, "demo/ticket-004"); err != nil {
		t.Fatal(err)
	}
	next, err = TicketNew(ctx, st, getenv, TicketNewRequest{Project: "demo", Title: "five", Actor: "op"})
	if err != nil || next.TicketID != "ticket-005" {
		t.Fatalf("next = %+v, %v", next, err)
	}
}

func TestTicketDeleteKeepsBodyAndFields(t *testing.T) {
	st, getenv, _ := newProject(t)
	orig, err := TicketNew(context.Background(), st, getenv, TicketNewRequest{Project: "demo", Title: "T", Body: "line 1\n\nline 2\n", Workflow: "feature", Actor: "op"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := TicketDelete(context.Background(), st, getenv, "demo/ticket-001"); err != nil {
		t.Fatal(err)
	}
	after, err := TicketShow(context.Background(), st, getenv, "demo/ticket-001")
	if err != nil {
		t.Fatal(err)
	}
	orig.Deleted = true
	if after.Ticket != orig {
		t.Fatalf("after delete:\n got %+v\nwant %+v", after.Ticket, orig)
	}
	data, err := os.ReadFile(st.TicketPath("demo", "ticket-001"))
	if err != nil || !strings.Contains(string(data), "\ndeleted: true\n---\n\nline 1\n\nline 2\n") {
		t.Fatalf("file = %q, %v", data, err)
	}
}

func TestTicketRefErrors(t *testing.T) {
	st, getenv, _ := newProject(t)
	if _, err := TicketNew(context.Background(), st, getenv, TicketNewRequest{Project: "demo", Title: "T", Actor: "op"}); err != nil {
		t.Fatal(err)
	}
	for ref, code := range map[string]string{
		"001":                         CodeUsage,
		"demo/01":                     CodeUsage,
		"demo/001-001":                CodeUsage,
		"demo/002":                    CodeNotFound,
		"ticket-001":                  CodeUsage,
		"demo/ticket-1":               CodeUsage,
		"demo/ticket-001-run-001":     CodeUsage,
		"Demo/ticket-001":             CodeUsage,
		"demo/":                       CodeUsage,
		"nope/ticket-001":             CodeNotFound,
		"demo/ticket-002":             CodeNotFound,
		"demo/ticket-001/../x":        CodeUsage,
		"../../etc/passwd/ticket-001": CodeUsage,
	} {
		_, err := TicketShow(context.Background(), st, getenv, ref)
		wantCode(t, err, code)
		_, err = TicketDelete(context.Background(), st, getenv, ref)
		wantCode(t, err, code)
	}
	_, err := TicketList(context.Background(), st, getenv, "nope", nil)
	wantCode(t, err, CodeNotFound)
	_, err = TicketList(context.Background(), st, getenv, "Bad!", nil)
	wantCode(t, err, CodeUsage)
}

func TestTicketListEmpty(t *testing.T) {
	st, getenv := newStore(t)
	res, err := TicketList(context.Background(), st, getenv, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if data, _ := json.Marshal(res); string(data) != `{"projects":[],"tickets":[]}` {
		t.Fatalf("list = %s", data)
	}
}

func TestTicketBoardMatchesHeadsAndList(t *testing.T) {
	t.Parallel()
	f := newRunFixture(t, workflowWithCmd(`["true"]`))
	ctx := context.Background()
	if _, err := Init(ctx, f.st, f.getenv, InitRequest{Path: gittest.NewRepo(t, "zzz", "main")}); err != nil {
		t.Fatal(err)
	}
	f.runNew("ticket-001")

	check := func(project string) {
		t.Helper()
		heads, err := ProjectHeads(ctx, f.st, f.getenv)
		if err != nil {
			t.Fatal(err)
		}
		list, listErr := TicketList(ctx, f.st, f.getenv, project, nil)
		board, err := TicketBoard(ctx, f.st, f.getenv, project)
		if listErr != nil {
			if err == nil || AsError(err).Code != AsError(listErr).Code {
				t.Fatalf("TicketBoard(%q) err = %v, want %v", project, err, listErr)
			}
			return
		}
		want := TicketBoardResult{ProjectHeadsResult: heads, Tickets: list}
		if err != nil || !reflect.DeepEqual(board, want) {
			t.Fatalf("TicketBoard(%q) = %+v, %v\nwant %+v", project, board, err, want)
		}
	}
	for _, project := range []string{"", "demo", "zzz", "missing", "Invalid!"} {
		check(project)
	}

	// A project whose runs cannot be listed fails the list of all and its
	// own, but not that of another project.
	runs := f.st.RunsDir("zzz")
	if err := os.RemoveAll(runs); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(runs, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	for _, project := range []string{"", "demo", "zzz"} {
		check(project)
	}
	if _, err := TicketBoard(ctx, f.st, f.getenv, ""); err == nil {
		t.Fatal("TicketBoard of all projects succeeded with unlistable runs")
	}
	b, err := TicketBoard(ctx, f.st, f.getenv, "demo")
	if err != nil || b.Overall != unreadable || len(b.Tickets.Tickets) != 1 {
		t.Fatalf("TicketBoard(demo) = %+v, %v", b, err)
	}
}

func (f *runFixture) ticketList() TicketListResult {
	f.t.Helper()
	res, err := TicketList(context.Background(), f.st, f.getenv, "demo", nil)
	if err != nil {
		f.t.Fatal(err)
	}
	return res
}

func (f *runFixture) ticketShow(ticketID string) TicketDetail {
	f.t.Helper()
	d, err := TicketShow(context.Background(), f.st, f.getenv, "demo/"+ticketID)
	if err != nil {
		f.t.Fatal(err)
	}
	return d
}

func TestTicketDetailFollowsItsRuns(t *testing.T) {
	t.Parallel()
	f, head := waitingFixture(t)
	check := func(phase string, runs, openRuns []string) TicketDetail {
		t.Helper()
		d := f.ticketShow("ticket-001")
		if d.Phase != phase || !slices.Equal(runIDsOf(d.Runs), runs) || !slices.Equal(d.OpenRuns, openRuns) || d.OpenRuns == nil || len(d.Problems) != 0 {
			t.Fatalf("detail = %+v, want %s with runs %v, open %v", d, phase, runs, openRuns)
		}
		var lastEvent time.Time
		for _, r := range d.Runs {
			loaded := f.load(r.RunID)
			if want := runstate.LastActivity(loaded.events).UTC(); !r.UpdatedAt.Equal(want) || r.UpdatedAt.Before(r.QueuedAt) || r.UpdatedAt.After(lastOf(loaded).TS) {
				t.Fatalf("run %s updated_at = %s, want %s", r.RunID, r.UpdatedAt, want)
			}
			if ts := lastOf(loaded).TS; ts.After(lastEvent) {
				lastEvent = ts
			}
		}
		if !d.UpdatedAt.Equal(lastEvent.UTC()) {
			t.Fatalf("ticket updated_at = %s, want last event of any run at %s", d.UpdatedAt, lastEvent)
		}
		if listed := f.ticketList().Tickets[0]; !reflect.DeepEqual(listed, d) {
			t.Fatalf("list and show differ:\n%+v\n%+v", listed, d)
		}
		return d
	}
	check(runstate.NeedsYou, []string{testRun}, []string{testRun})

	res, err := f.revise(testRun, head, "Say more.")
	if err != nil {
		t.Fatal(err)
	}
	child := res.RunID
	d := check(runstate.InProgress, []string{child, testRun}, []string{child})
	if r := d.Runs[0]; r.ParentRunID != testRun || r.ParentKind != "revise" || r.Lineage() != "← 001 (revise)" {
		t.Fatalf("child = %+v", r)
	}
	if r := d.Runs[1]; r.State != runstate.Cancelled || r.Label() != "superseded" || r.Replacement() != "→ 002" {
		t.Fatalf("parent = %+v", r)
	}

	if _, err := f.stop(child); err != nil {
		t.Fatal(err)
	}
	if d := check(runstate.Closed, []string{child, testRun}, []string{}); d.Runs[0].Label() != "cancelled" {
		t.Fatalf("stopped run = %+v", d.Runs[0])
	}
	again := f.runNew("ticket-001")
	check(runstate.InProgress, []string{again, child, testRun}, []string{again})

	fresh := f.ticketShow(f.newTicket("Fresh"))
	if fresh.Phase != runstate.NotStarted || fresh.Runs == nil || !fresh.UpdatedAt.Equal(fresh.CreatedAt) {
		t.Fatalf("fresh ticket = %+v", fresh)
	}
	list := f.ticketList()
	want := []TicketProject{{Project: "demo", Branch: "main", BranchSHA: f.git("rev-parse", "main")}}
	if !reflect.DeepEqual(list.Projects, want) {
		t.Fatalf("projects = %+v", list.Projects)
	}
}

// progressOf writes the step progress of a ticket as "<run-id> step=status ...".
func progressOf(d TicketDetail) string {
	if d.Progress == nil {
		return "none"
	}
	parts := []string{d.Progress.RunID}
	for _, s := range d.Progress.Steps {
		parts = append(parts, s.Step+"="+s.Status)
	}
	return strings.Join(parts, " ")
}

func TestTicketProgressFollowsTheLatestRun(t *testing.T) {
	t.Parallel()
	f, head := waitingFixture(t)
	check := func(ticketID, want string) {
		t.Helper()
		d := f.ticketShow(ticketID)
		if got := progressOf(d); got != want {
			t.Fatalf("progress = %s, want %s", got, want)
		}
		for _, listed := range f.ticketList().Tickets {
			if listed.TicketID == ticketID && !reflect.DeepEqual(listed.Progress, d.Progress) {
				t.Fatalf("list and show differ:\n%+v\n%+v", listed.Progress, d.Progress)
			}
		}
	}
	check("ticket-001", testRun+" implement=passed test=passed review=passed")

	res, err := f.revise(testRun, head, "Say more.")
	if err != nil {
		t.Fatal(err)
	}
	child := res.RunID
	check("ticket-001", child+" implement=waiting test=waiting review=waiting")
	if _, err := f.stop(child); err != nil {
		t.Fatal(err)
	}
	check("ticket-001", child+" implement=skipped test=skipped review=skipped")

	fresh := f.newTicket("Fresh")
	check(fresh, "none")
	corruptRun := f.runNew(fresh)
	check(fresh, corruptRun+" implement=waiting test=waiting review=waiting")
	if err := os.WriteFile(f.st.EventsPath("demo", corruptRun), []byte("not json\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	check(fresh, "none")
}

func TestDamagedTicketFilesAreProblems(t *testing.T) {
	t.Parallel()
	f, _ := waitingFixture(t)
	corrupt := f.newTicket("Corrupt log")
	corruptRun := f.runNew(corrupt)
	invalid := f.newTicket("Invalid file")
	missing := f.newTicket("Missing file")
	missingRun := f.runNew(missing)
	gone := f.newTicket("Gone")
	healthy := f.newTicket("Healthy")

	if err := os.WriteFile(f.st.EventsPath("demo", corruptRun), []byte("not json\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f.st.TicketPath("demo", invalid), []byte("not a ticket"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{missing, gone} {
		if err := os.Remove(f.st.TicketPath("demo", id)); err != nil {
			t.Fatal(err)
		}
	}
	// Without a run_queued event, a run directory does not make a ticket exist.
	if err := f.st.CreateRunDir("demo", gone+"-run-001"); err != nil {
		t.Fatal(err)
	}
	_, err := TicketShow(context.Background(), f.st, f.getenv, "demo/"+gone)
	wantCode(t, err, CodeNotFound)

	list := f.ticketList()
	want := []struct {
		id, title, phase string
		runs, openRuns   []string
		problem          string
	}{
		{"ticket-001", "Add feature", runstate.NeedsYou, []string{testRun}, []string{testRun}, ""},
		{corrupt, "Corrupt log", runstate.NeedsYou, nil, []string{corruptRun}, corruptRun},
		{invalid, invalid, runstate.NotStarted, nil, nil, invalid + ".md"},
		{missing, missing, runstate.InProgress, []string{missingRun}, []string{missingRun}, "demo/004: ticket not found"},
		{healthy, "Healthy", runstate.NotStarted, nil, nil, ""},
	}
	if len(list.Tickets) != len(want) || len(list.Projects[0].Problems) != 0 {
		t.Fatalf("list = %+v", list)
	}
	for i, w := range want {
		d := list.Tickets[i]
		if d.Project != "demo" || d.TicketID != w.id || d.Title != w.title || d.Phase != w.phase ||
			!slices.Equal(runIDsOf(d.Runs), w.runs) || !slices.Equal(d.OpenRuns, w.openRuns) {
			t.Errorf("%s = %+v", w.id, d)
		}
		if w.problem == "" && len(d.Problems) != 0 || w.problem != "" && (len(d.Problems) != 1 || !strings.Contains(d.Problems[0], w.problem)) {
			t.Errorf("%s: problems = %q", w.id, d.Problems)
		}
		if shown := f.ticketShow(w.id); !reflect.DeepEqual(shown, d) {
			t.Errorf("list and show differ:\n%+v\n%+v", d, shown)
		}
	}
	if d := list.Tickets[2]; d.Workflow != "" || d.CreatedBy != "" || d.Body != "" || !d.CreatedAt.IsZero() {
		t.Errorf("invalid ticket = %+v", d)
	}
	if d := list.Tickets[1]; !d.UpdatedAt.Equal(d.CreatedAt) {
		t.Errorf("updated_at of a ticket without readable runs = %s", d.UpdatedAt)
	}
}

func TestTicketsWithUnreadableBranch(t *testing.T) {
	t.Parallel()
	f, _ := waitingFixture(t)
	f.commitOnMain("x.txt", "x\n")
	if d := f.ticketShow("ticket-001"); !d.Runs[0].Stale {
		t.Fatalf("run = %+v, want it stale", d.Runs[0])
	}
	f.setConfig(func(c *store.Config) {
		p := c.Projects["demo"]
		p.Branch = "gone"
		c.Projects["demo"] = p
	})
	list := f.ticketList()
	if p := list.Projects[0]; p.BranchSHA != "" || len(p.Problems) != 1 || !strings.Contains(p.Problems[0], "gone") {
		t.Fatalf("project = %+v", p)
	}
	if len(list.Tickets) != 1 || len(list.Tickets[0].Runs) != 1 || list.Tickets[0].Runs[0].Stale {
		t.Fatalf("tickets = %+v", list.Tickets)
	}
	if d := f.ticketShow("ticket-001"); len(d.Problems) != 1 || !strings.Contains(d.Problems[0], "gone") || d.Runs[0].Stale {
		t.Fatalf("detail = %+v", d)
	}
}
