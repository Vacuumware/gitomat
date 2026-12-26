package app

import (
	"context"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vacuumware/gitomat/internal/runstate"
	"github.com/vacuumware/gitomat/internal/store"
)

func TestCompareMilestones(t *testing.T) {
	ordered := []string{"", "1", "2", "10", "Sprint 2", "Sprint 10", "v0.03", "v0.3", "v0.10", "v1", "v1.0", "v1.0-rc.1", "v1.0.1", "v2", "va"}
	for i, a := range ordered {
		for j, b := range ordered {
			got := CompareMilestones(a, b)
			want := 0
			if i < j {
				want = -1
			} else if i > j {
				want = 1
			}
			if got != want {
				t.Errorf("CompareMilestones(%q, %q) = %d, want %d", a, b, got, want)
			}
		}
	}
	shuffled := slices.Clone(ordered)
	slices.Reverse(shuffled)
	slices.SortFunc(shuffled, CompareMilestones)
	if !slices.Equal(shuffled, ordered) {
		t.Fatalf("sorted = %q", shuffled)
	}
}

var groupsBase = time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)

// openTicket is a listed ticket for OpenGroups tests. age is minutes before
// groupsBase, so a lower age was updated more recently.
func openTicket(project, id, phase, milestone string, age int) TicketDetail {
	return TicketDetail{
		Ticket:    Ticket{Project: project, TicketID: id, Title: id, Milestone: milestone},
		Phase:     phase,
		UpdatedAt: groupsBase.Add(-time.Duration(age) * time.Minute),
	}
}

func executing(t TicketDetail) TicketDetail {
	run := t.TicketID + "-run-001"
	t.Runs = []RunSummary{{RunID: run, State: runstate.Working}}
	t.OpenRuns = []string{run}
	return t
}

// groupsOf writes groups as "kind[milestones]: project/ticket ..." lines.
func groupsOf(groups []TicketGroup) []string {
	var out []string
	for _, g := range groups {
		line := g.Kind
		if len(g.Milestones) > 0 {
			line += "[" + strings.Join(g.Milestones, ", ") + "]"
		}
		line += ":"
		for _, t := range g.Tickets {
			line += " " + t.Project + "/" + strings.TrimPrefix(t.TicketID, "ticket-")
		}
		out = append(out, line)
	}
	return out
}

func TestClosedTickets(t *testing.T) {
	list := TicketListResult{Tickets: []TicketDetail{
		openTicket("a", "ticket-001", runstate.Closed, "", 5),
		openTicket("a", "ticket-002", runstate.NotStarted, "", 0),
		openTicket("b", "ticket-001", runstate.Closed, "v1", 1),
		openTicket("a", "ticket-999", runstate.Closed, "", 1),
		openTicket("a", "ticket-1000", runstate.Closed, "", 1),
		openTicket("a", "ticket-003", runstate.NeedsYou, "", 0),
	}}
	var got []string
	for _, t := range ClosedTickets(list) {
		got = append(got, t.Project+"/"+strings.TrimPrefix(t.TicketID, "ticket-"))
	}
	if want := []string{"a/1000", "a/999", "b/001", "a/001"}; !slices.Equal(got, want) {
		t.Errorf("ClosedTickets = %q, want %q", got, want)
	}
}

func TestOpenGroups(t *testing.T) {
	const (
		ip = runstate.InProgress
		ns = runstate.NotStarted
		ny = runstate.NeedsYou
		cl = runstate.Closed
	)
	projects := func(currents ...string) []TicketProject {
		var ps []TicketProject
		for i := 0; i+1 < len(currents); i += 2 {
			ps = append(ps, TicketProject{Project: currents[i], CurrentMilestone: currents[i+1]})
		}
		return ps
	}
	cases := []struct {
		name     string
		projects []TicketProject
		tickets  []TicketDetail
		want     []string
	}{
		{
			name:     "empty list",
			projects: projects("a", "v0.3"),
			want:     nil,
		},
		{
			name:     "needs you first and unchanged, whatever its milestone",
			projects: projects("a", "v0.3"),
			tickets: []TicketDetail{
				openTicket("a", "ticket-001", ny, "v0.3", 30),
				openTicket("a", "ticket-002", ny, "", 10),
				openTicket("a", "ticket-003", ny, "v9", 20),
				openTicket("a", "ticket-004", ns, "v0.3", 5),
			},
			want: []string{"needs_you: a/002 a/003 a/001", "now[v0.3]: a/004"},
		},
		{
			name:     "now, later in natural order, then no milestone; closed left out",
			projects: projects("a", "v0.3"),
			tickets: []TicketDetail{
				openTicket("a", "ticket-001", ns, "", 1),
				openTicket("a", "ticket-002", ns, "v1.0", 1),
				openTicket("a", "ticket-003", ns, "v0.10", 1),
				openTicket("a", "ticket-004", ns, "v0.3", 1),
				openTicket("a", "ticket-005", ns, "v0.4", 1),
				openTicket("a", "ticket-006", cl, "v0.3", 1),
				openTicket("a", "ticket-007", cl, "", 1),
			},
			want: []string{"now[v0.3]: a/004", "later[v0.4]: a/005", "later[v0.10]: a/003", "later[v1.0]: a/002", "none: a/001"},
		},
		{
			name:     "empty now group left out",
			projects: projects("a", "v0.3"),
			tickets: []TicketDetail{
				openTicket("a", "ticket-001", ip, "v0.4", 1),
				openTicket("a", "ticket-002", ny, "v0.3", 1),
				openTicket("a", "ticket-003", cl, "v0.3", 1),
			},
			want: []string{"needs_you: a/002", "later[v0.4]: a/001"},
		},
		{
			name:     "project without current_milestone puts nothing in now",
			projects: projects("a", ""),
			tickets: []TicketDetail{
				openTicket("a", "ticket-001", ns, "v0.3", 1),
				openTicket("a", "ticket-002", ns, "", 1),
			},
			want: []string{"later[v0.3]: a/001", "none: a/002"},
		},
		{
			name:     "each project judged against its own current milestone",
			projects: projects("a", "v0.3", "b", "v1.2", "c", ""),
			tickets: []TicketDetail{
				openTicket("a", "ticket-001", ns, "v0.3", 3),
				openTicket("a", "ticket-002", ns, "v1.2", 2),
				openTicket("b", "ticket-001", ns, "v1.2", 1),
				openTicket("b", "ticket-002", ns, "v0.3", 4),
				openTicket("c", "ticket-001", ns, "v0.3", 5),
				openTicket("c", "ticket-002", ns, "", 6),
			},
			want: []string{"now[v0.3, v1.2]: b/001 a/001", "later[v0.3]: b/002 c/001", "later[v1.2]: a/002", "none: c/002"},
		},
		{
			name:     "order inside a group",
			projects: projects("a", "v0.3", "b", "v0.3"),
			tickets: []TicketDetail{
				openTicket("a", "ticket-001", ns, "v0.3", 1),
				openTicket("a", "ticket-002", ip, "v0.3", 20),
				executing(openTicket("a", "ticket-003", ip, "v0.3", 30)),
				openTicket("a", "ticket-004", ip, "v0.3", 10),
				openTicket("a", "ticket-005", ns, "v0.3", 2),
				openTicket("b", "ticket-001", ns, "v0.3", 2),
				openTicket("a", "ticket-006", ns, "v0.3", 2),
				executing(openTicket("a", "ticket-007", ip, "v0.3", 40)),
			},
			want: []string{"now[v0.3]: a/003 a/007 a/004 a/002 a/001 a/006 a/005 b/001"},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			in := slices.Clone(c.tickets)
			got := groupsOf(OpenGroups(TicketListResult{Projects: c.projects, Tickets: c.tickets}))
			if !slices.Equal(got, c.want) {
				t.Fatalf("groups:\n got %q\nwant %q", got, c.want)
			}
			if !reflect.DeepEqual(c.tickets, in) {
				t.Fatal("OpenGroups changed its input")
			}
		})
	}
}

func setCurrentMilestone(t *testing.T, st *store.Store, project, milestone string) {
	t.Helper()
	err := st.UpdateConfig(func(c *store.Config) error {
		p := c.Projects[project]
		p.CurrentMilestone = milestone
		c.Projects[project] = p
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestTicketNewMilestone(t *testing.T) {
	st, getenv, _ := newProject(t)
	ctx := context.Background()
	tk, err := TicketNew(ctx, st, getenv, TicketNewRequest{Project: "demo", Title: "T", Milestone: "Sprint 3", Actor: "op"})
	if err != nil || tk.Milestone != "Sprint 3" {
		t.Fatalf("ticket = %+v, %v", tk, err)
	}
	if stored, err := st.ReadTicket("demo", tk.TicketID); err != nil || stored.Milestone != "Sprint 3" {
		t.Fatalf("stored = %+v, %v", stored, err)
	}
	tk, err = TicketNew(ctx, st, getenv, TicketNewRequest{Project: "demo", Title: "T", Actor: "op"})
	if err != nil || tk.Milestone != "" {
		t.Fatalf("ticket = %+v, %v", tk, err)
	}
	if data, _ := os.ReadFile(st.TicketPath("demo", tk.TicketID)); strings.Contains(string(data), "milestone") {
		t.Fatalf("ticket without milestone:\n%s", data)
	}

	for _, m := range []string{" v0.3", "v0\n3", strings.Repeat("a", 65)} {
		_, err := TicketNew(ctx, st, getenv, TicketNewRequest{Project: "demo", Title: "T", Milestone: m, Actor: "op"})
		wantCode(t, err, CodeValidation)
	}
	if ids, _ := st.ListTicketIDs("demo"); len(ids) != 2 {
		t.Fatalf("invalid milestones wrote tickets: %v", ids)
	}
}

func TestTicketEdit(t *testing.T) {
	st, getenv, _ := newProject(t)
	ctx := context.Background()
	tk, err := TicketNew(ctx, st, getenv, TicketNewRequest{Project: "demo", Title: "Edit me", Body: "Body.\n", Actor: "op"})
	if err != nil {
		t.Fatal(err)
	}
	path := st.TicketPath("demo", tk.TicketID)
	original, err := st.ReadTicket("demo", tk.TicketID)
	if err != nil {
		t.Fatal(err)
	}
	edit := func(milestone string, idempotent bool) {
		t.Helper()
		before, _ := os.Stat(path)
		time.Sleep(10 * time.Millisecond)
		res, err := TicketEdit(ctx, st, getenv, "demo/"+tk.TicketID, milestone, "hc")
		want := TicketEditResult{Project: "demo", TicketID: tk.TicketID, Milestone: milestone, Idempotent: idempotent}
		if err != nil || res != want {
			t.Fatalf("edit %q = %+v, %v; want %+v", milestone, res, err, want)
		}
		after, _ := os.Stat(path)
		if idempotent != after.ModTime().Equal(before.ModTime()) {
			t.Fatalf("edit %q: idempotent %v, but modification time %s -> %s", milestone, idempotent, before.ModTime(), after.ModTime())
		}
		stored, err := st.ReadTicket("demo", tk.TicketID)
		if err != nil {
			t.Fatal(err)
		}
		wantStored := original
		wantStored.Milestone = milestone
		if stored != wantStored {
			t.Fatalf("stored = %+v, want %+v", stored, wantStored)
		}
	}
	edit("", true)
	edit("v0.3", false)
	edit("v0.3", true)
	edit("Sprint 4", false)
	edit("", false)
	edit("", true)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if want, _ := store.EncodeTicket(original); string(data) != string(want) {
		t.Fatalf("cleared ticket file:\n%s\nwant:\n%s", data, want)
	}
}

func TestTicketEditFailures(t *testing.T) {
	st, getenv, _ := newProject(t)
	ctx := context.Background()
	for _, title := range []string{"one", "deleted", "invalid"} {
		if _, err := TicketNew(ctx, st, getenv, TicketNewRequest{Project: "demo", Title: title, Actor: "op"}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := TicketDelete(ctx, st, getenv, "demo/ticket-002"); err != nil {
		t.Fatal(err)
	}
	invalidPath := st.TicketPath("demo", "ticket-003")
	const invalidFile = "---\nid: ticket-003\ntitle: T\n---\n"
	if err := os.WriteFile(invalidPath, []byte(invalidFile), 0o644); err != nil {
		t.Fatal(err)
	}
	deletedBefore, _ := os.ReadFile(st.TicketPath("demo", "ticket-002"))

	cases := []struct {
		name, ref, milestone, actor, code string
	}{
		{"no actor", "demo/ticket-001", "v0.3", "", CodeActorRequired},
		{"invalid actor", "demo/ticket-001", "v0.3", "a b", CodeActorRequired},
		{"invalid milestone", "demo/ticket-001", "v0.3 ", "hc", CodeValidation},
		{"bad ref", "demo", "v0.3", "hc", CodeUsage},
		{"unknown project", "nope/ticket-001", "v0.3", "hc", CodeNotFound},
		{"unknown ticket", "demo/ticket-009", "v0.3", "hc", CodeNotFound},
		{"deleted ticket", "demo/ticket-002", "v0.3", "hc", CodeTicketDeleted},
		{"deleted ticket cleared", "demo/ticket-002", "", "hc", CodeTicketDeleted},
		{"invalid ticket file", "demo/ticket-003", "v0.3", "hc", CodeValidation},
	}
	for _, c := range cases {
		_, err := TicketEdit(ctx, st, getenv, c.ref, c.milestone, c.actor)
		if err == nil {
			t.Errorf("%s: no error", c.name)
			continue
		}
		wantCode(t, err, c.code)
	}
	if data, _ := os.ReadFile(invalidPath); string(data) != invalidFile {
		t.Fatalf("invalid ticket file rewritten:\n%s", data)
	}
	if data, _ := os.ReadFile(st.TicketPath("demo", "ticket-002")); string(data) != string(deletedBefore) {
		t.Fatalf("deleted ticket rewritten:\n%s", data)
	}
	if tk, _ := st.ReadTicket("demo", "ticket-001"); tk.Milestone != "" {
		t.Fatalf("failed edits changed ticket-001: %+v", tk)
	}
}

func TestTicketEditWhileRunBusy(t *testing.T) {
	t.Parallel()
	f := newRunFixture(t, workflowWithCmd(`["true"]`))
	run := f.runNew("ticket-001")
	snapshot := f.st.TicketSnapshotPath("demo", run)
	frozen, err := os.ReadFile(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	eventsBefore, err := os.ReadFile(f.st.EventsPath("demo", run))
	if err != nil {
		t.Fatal(err)
	}
	if d := f.ticketShow("ticket-001"); len(d.OpenRuns) != 1 {
		t.Fatalf("run is not busy: %+v", d)
	}

	res, err := TicketEdit(context.Background(), f.st, f.getenv, "demo/ticket-001", "v0.3", "hc")
	if err != nil || res.Idempotent {
		t.Fatalf("edit = %+v, %v", res, err)
	}
	if d := f.ticketShow("ticket-001"); d.Milestone != "v0.3" {
		t.Fatalf("detail = %+v", d)
	}
	if data, _ := os.ReadFile(snapshot); string(data) != string(frozen) {
		t.Fatalf("frozen ticket.md changed:\n%s", data)
	}
	if data, _ := os.ReadFile(f.st.EventsPath("demo", run)); string(data) != string(eventsBefore) {
		t.Fatal("edit appended run events")
	}
}

func TestTicketListMilestoneFilter(t *testing.T) {
	st, getenv, _ := newProject(t)
	ctx := context.Background()
	for _, m := range []string{"v0.3", "", "v0.3", "V0.3", "v0.3"} {
		if _, err := TicketNew(ctx, st, getenv, TicketNewRequest{Project: "demo", Title: "T", Milestone: m, Actor: "op"}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := TicketDelete(ctx, st, getenv, "demo/ticket-005"); err != nil {
		t.Fatal(err)
	}
	setCurrentMilestone(t, st, "demo", "v0.3")

	listed := func(project string, milestone *string) []string {
		t.Helper()
		res, err := TicketList(ctx, st, getenv, project, milestone)
		if err != nil {
			t.Fatal(err)
		}
		if len(res.Projects) != 1 || res.Projects[0].CurrentMilestone != "v0.3" {
			t.Fatalf("projects = %+v", res.Projects)
		}
		ids := []string{}
		for _, tk := range res.Tickets {
			ids = append(ids, tk.TicketID+"="+tk.Milestone)
		}
		return ids
	}
	ptr := func(s string) *string { return &s }
	cases := []struct {
		name      string
		project   string
		milestone *string
		want      []string
	}{
		{"absent", "", nil, []string{"ticket-001=v0.3", "ticket-002=", "ticket-003=v0.3", "ticket-004=V0.3"}},
		{"exact and case-sensitive", "", ptr("v0.3"), []string{"ticket-001=v0.3", "ticket-003=v0.3"}},
		{"with project", "demo", ptr("V0.3"), []string{"ticket-004=V0.3"}},
		{"empty means none", "demo", ptr(""), []string{"ticket-002="}},
		{"unknown value", "", ptr("v9"), []string{}},
	}
	for _, c := range cases {
		if got := listed(c.project, c.milestone); !slices.Equal(got, c.want) {
			t.Errorf("%s: tickets = %v, want %v", c.name, got, c.want)
		}
	}
	_, err := TicketList(ctx, st, getenv, "demo", ptr(" v0.3"))
	wantCode(t, err, CodeValidation)

	setCurrentMilestone(t, st, "demo", "")
	res, err := TicketList(ctx, st, getenv, "demo", nil)
	if err != nil || res.Projects[0].CurrentMilestone != "" {
		t.Fatalf("projects = %+v, %v", res.Projects, err)
	}
}
