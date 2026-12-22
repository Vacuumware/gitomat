package web_test

import (
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/vacuumware/gitomat/internal/app"
)

func TestWorkflowLinks(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	wantContains(t, f.page("/projects/demo/tickets/ticket-001"), `<a href="/projects/demo/workflows/default">default</a>`)
	wantContains(t, f.page(firstRunPath), `<a href="`+firstRunPath+`/workflow">default</a>`)
	wantContains(t, f.page("/projects/demo"), `href="/projects/demo/workflows"`)
	if body := f.page("/"); strings.Contains(body, "/workflows") {
		t.Error("the list of all projects links to the workflows of one")
	}

	f.commit(".gitomat/workflows/review.md", strings.ReplaceAll(workflow, "name: default", "name: review"))
	list := f.page("/projects/demo/workflows")
	wantContains(t, list, `href="/projects/demo/workflows/default"`, `href="/projects/demo/workflows/review"`,
		".gitomat/workflows/review.md", `href="/projects/demo"`)
	res := cliData[app.WorkflowListResult](f, "workflow", "list", "demo")
	var links []string
	for _, w := range res.Workflows {
		links = append(links, w.Name+" "+w.Path)
	}
	wantEqual(t, "workflows", all(`<a class="gm-run" href="[^"]*">(.*?)</a>`, list), links)
}

func TestWorkflowPage(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	body := f.page("/projects/demo/workflows/default")
	wantContains(t, body, "<h1 class=\"sb-headline-md\">Workflow default</h1>",
		`href="/projects/demo/workflows">All workflows of demo</a>`,
		"max_rounds 1", "<dd>codex</dd>", "<dd>runner default</dd>", `<code class="sb-mono">true</code>`,
		"<p>Implement it.</p>", "<p>Review it.</p>", "schema_version: 2", "## implement")
	if strings.Contains(body, "invalid") {
		t.Error("a valid workflow is reported as invalid")
	}

	d := cliData[app.WorkflowDefinition](f, "workflow", "show", "demo", "default")
	if d.Text != workflow || d.Plan == nil || d.Branch != "main" || d.RunID != "" {
		t.Fatalf("gm workflow show = %+v", d)
	}
	var steps []string
	for _, s := range d.Plan.Steps {
		steps = append(steps, s.Name+" "+s.Kind)
	}
	wantEqual(t, "steps", all(`<h3 class="gm-verdict__title">(.*?)</h3>`, body), steps)
}

// TestRunWorkflowIsFrozen covers a run page showing the workflow the run was
// queued with after the branch has moved on.
func TestRunWorkflowIsFrozen(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.commit(".gitomat/workflows/default.md", strings.Replace(workflow, "Implement it.", "Implement it carefully.", 1))

	current := f.page("/projects/demo/workflows/default")
	wantContains(t, current, "Implement it carefully.")
	frozen := f.page(firstRunPath + "/workflow")
	wantContains(t, frozen, "<p>Implement it.</p>", "As frozen when run demo/001-001 was queued",
		`href="`+firstRunPath+`">Back to run demo/001-001</a>`)
	if strings.Contains(frozen, "carefully") {
		t.Error("the run shows the workflow on the branch instead of its frozen one")
	}
	if d := cliData[app.WorkflowDefinition](f, "workflow", "show", "demo/"+firstRun); d.Text != workflow || d.RunID != firstRun {
		t.Errorf("gm workflow show = %+v", d)
	}

	if err := os.Remove(f.st.WorkflowSnapshotPath("demo", firstRun)); err != nil {
		t.Fatal(err)
	}
	wantContains(t, f.pageWithStatus(firstRunPath+"/workflow", http.StatusNotFound),
		`role="alert">run demo/001-001 has no frozen workflow</p>`, "Back to run demo/001-001")
}

func TestUnreadableWorkflows(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	wantContains(t, f.pageWithStatus("/projects/demo/workflows/missing", http.StatusNotFound),
		"Workflow missing", ".gitomat/workflows/missing.md is not committed on branch main of project demo",
		`href="/projects/demo/workflows">All workflows of demo</a>`)
	if _, code := f.cli("workflow", "show", "demo", "missing"); code != app.CodeNotFound {
		t.Errorf("gm workflow show of a missing workflow = %q", code)
	}

	broken := "---\nschema_version: 2\nname: broken\nsteps: []\n---\n<script>alert(1)</script>\n"
	f.commit(".gitomat/workflows/broken.md", broken)
	body := f.page("/projects/demo/workflows/broken")
	wantContains(t, body, "This workflow is invalid, so new runs cannot use it.", "steps must not be empty",
		`<details class="sb-card gm-source" open>`, "&lt;script&gt;alert(1)&lt;/script&gt;")
	if strings.Contains(body, `<h2 class="sb-card__title">Steps</h2>`) {
		t.Error("an invalid workflow shows steps")
	}
	d := cliData[app.WorkflowDefinition](f, "workflow", "show", "demo", "broken")
	if d.Plan != nil || d.Text != broken || !strings.Contains(d.Problem, "steps must not be empty") {
		t.Errorf("gm workflow show = %+v", d)
	}
	if _, code := f.cli("workflow", "explain", "demo", "broken"); code != app.CodeValidation {
		t.Errorf("gm workflow explain of an invalid workflow = %q", code)
	}
}
