package web_test

import (
	"regexp"
	"strings"
	"testing"

	"github.com/vacuumware/gitomat/internal/app"
	"github.com/vacuumware/gitomat/internal/gittest"
)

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
// ticket show --json, across two projects: one flat Open list on /, and every
// milestone of a project expanded on its page.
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
	if data, _ := f.cli("ticket", "list"); strings.Contains(string(data), "current_milestone") {
		t.Fatalf("ticket list --json names a current milestone:\n%s", data)
	}

	home := f.page("/")
	wantEqual(t, "/ groups", groupSummaries(home), nil)
	wantEqual(t, "/ headings", all(`<h2 class="sb-card__title">(.*?)</h2>`, home), []string{"Open"})
	wantEqual(t, "/projects/demo groups", groupSummaries(f.page("/projects/demo")),
		[]string{"v0.3 (1) open", "v0.4 (1) open", "v0.10 (1) open", "v1.2 (1) open", "No milestone (1) open"})
	wantEqual(t, "/projects/other groups", groupSummaries(f.page("/projects/other")),
		[]string{"v0.3 (1) open", "v1.2 (1) open"})

	for _, ticket := range []string{"ticket-001", "ticket-002", "ticket-005"} {
		f.checkTicketPage(ticket)
	}
	wantContains(t, f.page("/projects/demo/tickets/ticket-001"), `<dt>Milestone</dt><dd>v0.3</dd>`)
	wantMissing(t, f.page("/projects/demo/tickets/ticket-001"), "(current)")
	wantContains(t, f.page("/projects/demo/tickets/ticket-002"), `<dt>Milestone</dt><dd>v0.4</dd>`)
	wantMissing(t, f.page("/projects/demo/tickets/ticket-005"), "<dt>Milestone</dt>")

	for _, target := range []string{"/", "/projects/demo", "/projects/demo?state=closed", "/projects/demo/tickets/ticket-001"} {
		body := f.page(target)
		if strings.Contains(body, "<script") || regexp.MustCompile(`(?i)\son[a-z]+=|javascript:`).MatchString(body) {
			t.Errorf("GET %s has JavaScript", target)
		}
	}
}
