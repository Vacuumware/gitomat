package web_test

import (
	"regexp"
	"strings"
	"testing"

	"github.com/vacuumware/gitomat/internal/app"
	"github.com/vacuumware/gitomat/internal/gittest"
	"github.com/vacuumware/gitomat/internal/store"
)

// setCurrentMilestone edits current_milestone of project in config.yaml, as
// the operator does by hand.
func (f *fixture) setCurrentMilestone(project, milestone string) {
	f.t.Helper()
	if err := f.st.UpdateConfig(func(c *store.Config) error {
		p := c.Projects[project]
		p.CurrentMilestone = milestone
		c.Projects[project] = p
		return nil
	}); err != nil {
		f.t.Fatal(err)
	}
}

// groupSummaries returns the visible summary of each milestone group of a page
// and whether it starts unfolded.
func groupSummaries(body string) []string {
	var found []string
	for _, m := range regexp.MustCompile(`(?s)<details class="gm-group"( open)?>\s*<summary[^>]*>(.*?)</summary>`).FindAllStringSubmatch(body, -1) {
		found = append(found, visible(m[2])+m[1])
	}
	return found
}

// TestMilestoneParity compares the milestone groups of the Open tab and the
// milestones of ticket rows and ticket pages with gm ticket list --json and gm
// ticket show --json, across two projects with different current milestones.
func TestMilestoneParity(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	other := gittest.NewRepo(t, "other", "main")
	gittest.WriteFile(t, other, ".gitomat/workflows/default.md", workflow)
	gittest.Git(t, other, "add", ".")
	gittest.Git(t, other, "commit", "--quiet", "-m", "add workflow")
	cliData[app.InitResult](f, "init", other)
	cliData[app.TicketEditResult](f, "ticket", "edit", "demo/001", "--milestone", "v0.3", "--actor", "alice")
	for _, c := range []struct{ project, title, milestone string }{
		{"demo", "Next", "v0.4"},
		{"demo", "Much later", "v0.10"},
		{"demo", "Elsewhere current", "v1.2"},
		{"demo", "Unplanned", ""},
		{"other", "Other now", "v1.2"},
		{"other", "Other later", "v0.3"},
	} {
		cliData[app.Ticket](f, "ticket", "new", c.project, "--title", c.title, "--milestone", c.milestone, "--actor", "alice")
	}

	f.checkTicketLists()
	wantEqual(t, "/ groups without current milestones", groupSummaries(f.page("/")),
		[]string{"Later · v0.3 (2)", "Later · v0.4 (1)", "Later · v0.10 (1)", "Later · v1.2 (2)", "No milestone (1)"})

	f.setCurrentMilestone("demo", "v0.3")
	f.checkTicketLists()
	wantEqual(t, "/projects/other groups", groupSummaries(f.page("/projects/other")),
		[]string{"Later · v0.3 (1)", "Later · v1.2 (1)"})

	f.setCurrentMilestone("other", "v1.2")
	list := f.checkTicketLists()
	if len(list.Projects) != 2 || list.Projects[0].CurrentMilestone != "v0.3" || list.Projects[1].CurrentMilestone != "v1.2" {
		t.Fatalf("projects = %+v", list.Projects)
	}
	wantEqual(t, "/ groups", groupSummaries(f.page("/")),
		[]string{"Now · v0.3, v1.2 (2) open", "Later · v0.3 (1)", "Later · v0.4 (1)", "Later · v0.10 (1)", "Later · v1.2 (1)", "No milestone (1)"})
	wantEqual(t, "/projects/demo groups", groupSummaries(f.page("/projects/demo")),
		[]string{"Now · v0.3 (1) open", "Later · v0.4 (1)", "Later · v0.10 (1)", "Later · v1.2 (1)", "No milestone (1)"})

	for _, ticket := range []string{"ticket-001", "ticket-002", "ticket-005"} {
		f.checkTicketPage(ticket)
	}
	wantContains(t, f.page("/projects/demo/tickets/ticket-001"), `<dt>Milestone</dt><dd>v0.3 <span class="gm-note">(current)</span></dd>`)
	wantContains(t, f.page("/projects/demo/tickets/ticket-002"), `<dt>Milestone</dt><dd>v0.4</dd>`)
	wantMissing(t, f.page("/projects/demo/tickets/ticket-005"), "<dt>Milestone</dt>")

	for _, target := range []string{"/", "/projects/demo", "/projects/demo?state=closed", "/projects/demo/tickets/ticket-001"} {
		body := f.page(target)
		if strings.Contains(body, "<script") || regexp.MustCompile(`(?i)\son[a-z]+=|javascript:`).MatchString(body) {
			t.Errorf("GET %s has JavaScript", target)
		}
	}
}
