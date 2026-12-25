package web_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/vacuumware/gitomat/internal/app"
	"github.com/vacuumware/gitomat/internal/gittest"
	"github.com/vacuumware/gitomat/internal/runner"
	"github.com/vacuumware/gitomat/internal/runstate"
	"github.com/vacuumware/gitomat/internal/store"
	"github.com/vacuumware/gitomat/internal/web"
)

const (
	origin       = "http://127.0.0.1:8787"
	publicOrigin = "https://gitomat.example"
	firstRun     = "ticket-001-run-001"
	firstRunPath = "/projects/demo/runs/" + firstRun
	csp          = "default-src 'none'; img-src 'self'; style-src 'self'; form-action 'self'; frame-ancestors 'none'"
	png          = "\x89PNG\r\n\x1a\n"

	workflow = `---
schema_version: 2
name: default
steps:
  - {name: implement, change: {runner: codex}}
  - {name: test, check: [{run: ["true"]}]}
  - {name: review, check: [{runner: claude}]}
---

## implement
Implement it.

## review
Review it.
`
	verdict = `{"verdict":"pass","summary":"Looks fine.","findings":[{"severity":"nit","file":"feature.txt","line":1,"message":"Odd <wording>."}]}`
)

// fixture serves a state directory with the project "demo" and one waiting run.
type fixture struct {
	t       *testing.T
	st      *store.Store
	getenv  func(string) string
	repo    string
	handler http.Handler
}

func newFixture(t *testing.T) *fixture { return workflowFixture(t, workflow) }
func workflowFixture(t *testing.T, workflow string) *fixture {
	t.Helper()
	ctx, home := context.Background(), t.TempDir()
	getenv := func(k string) string {
		if k == "HOME" {
			return home
		}
		return ""
	}
	f := &fixture{t: t, st: store.New(filepath.Join(t.TempDir(), "state"), getenv), getenv: getenv}
	f.repo = gittest.NewRepo(t, "demo", "main")
	f.commit(".gitomat/workflows/default.md", workflow)
	if _, err := app.Init(ctx, f.st, getenv, app.InitRequest{Path: f.repo}); err != nil {
		t.Fatal(err)
	}
	if _, err := app.TicketNew(ctx, f.st, getenv, app.TicketNewRequest{
		Project: "demo", Title: "Add <feature>", Body: "The ticket body.", Actor: "alice"}); err != nil {
		t.Fatal(err)
	}
	if _, err := app.RunNew(ctx, f.st, getenv, "demo/ticket-001", "alice"); err != nil {
		t.Fatal(err)
	}
	f.handler = web.Handler(f.st, getenv, web.Options{Listen: []string{"127.0.0.1:8787"}, AllowedOrigin: publicOrigin})
	return f
}

// commit moves the target branch by one commit that writes name.
func (f *fixture) commit(name, content string) {
	f.t.Helper()
	gittest.WriteFile(f.t, f.repo, name, content)
	gittest.Git(f.t, f.repo, "add", name)
	gittest.Git(f.t, f.repo, "commit", "--quiet", "-m", "change "+name)
}

// startDaemon executes runs with implement as the writing agent and a
// reviewer that always passes. It runs until the test ends or stop is called.
func (f *fixture) startDaemon(implement func(runner.Request) error) (stop func()) {
	f.t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	d, err := app.StartDaemon(ctx, f.st, f.getenv, app.DaemonOptions{
		PollInterval: 10 * time.Millisecond,
		Runners: map[string]runner.Runner{
			"codex": runner.Fake{Label: "codex", Fn: func(_ context.Context, req runner.Request) (runner.Result, error) {
				return runner.Result{}, implement(req)
			}},
			"claude": runner.Fake{Label: "claude", Fn: func(context.Context, runner.Request) (runner.Result, error) {
				return runner.Result{FinalMessage: verdict}, nil
			}},
		},
	})
	if err != nil {
		cancel()
		f.t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		d.Run(ctx)
	}()
	stop = sync.OnceFunc(func() {
		cancel()
		<-done
		d.Close()
	})
	f.t.Cleanup(stop)
	return stop
}

// holdDaemonLock holds the daemon lock until the test ends, so that the status
// sees a live daemon without running one: without it the lamp is red.
func (f *fixture) holdDaemonLock() {
	f.t.Helper()
	lock, err := store.TryLock(f.st.DaemonLockPath())
	if err != nil {
		f.t.Fatal(err)
	}
	f.t.Cleanup(func() { lock.Release() })
}

// writeFeature implements the ticket, or the revision if one is requested.
func writeFeature(req runner.Request) error {
	content := "hello <world>\n"
	if strings.Contains(req.Prompt, "Say goodbye") {
		content += "goodbye\n"
	}
	return os.WriteFile(filepath.Join(req.Worktree, "feature.txt"), []byte(content), 0o644)
}

func (f *fixture) status(runID string) app.RunDetail {
	f.t.Helper()
	d, err := app.RunStatus(context.Background(), f.st, f.getenv, "demo/"+runID)
	if err != nil {
		f.t.Fatal(err)
	}
	return d
}

func (f *fixture) waitFor(runID, state string) app.RunDetail {
	f.t.Helper()
	var d app.RunDetail
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if d = f.status(runID); d.State == state {
			return d
		}
	}
	f.t.Fatalf("%s is %s (%s), want %s", runID, d.State, d.Message, state)
	return d
}

func (f *fixture) events(runID string) []runstate.Event {
	f.t.Helper()
	log, err := app.RunLog(f.st, "demo/"+runID)
	if err != nil {
		f.t.Fatal(err)
	}
	return log.Events
}

func (f *fixture) do(req *http.Request) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	f.handler.ServeHTTP(rec, req)
	return rec
}

func (f *fixture) get(target string) *httptest.ResponseRecorder {
	return f.do(httptest.NewRequest(http.MethodGet, target, nil))
}

// activeAttribute matches a tag with an event handler, an inline style, or a
// meta refresh.
var activeAttribute = regexp.MustCompile(`<[^>]*\s(on[a-z]+|style|http-equiv)\s*=[^>]*>`)

// page fetches an HTML page and checks what holds for all of them.
func (f *fixture) page(target string) string {
	f.t.Helper()
	return f.pageWithStatus(target, http.StatusOK)
}

func (f *fixture) pageWithStatus(target string, status int) string {
	f.t.Helper()
	rec := f.get(target)
	body := rec.Body.String()
	if rec.Code != status || rec.Header().Get("Content-Type") != "text/html; charset=utf-8" {
		f.t.Fatalf("GET %s = %d %s\n%s", target, rec.Code, rec.Header().Get("Content-Type"), body)
	}
	if got := rec.Header().Get("Content-Security-Policy"); got != csp {
		f.t.Errorf("CSP = %q", got)
	}
	if rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		f.t.Error("nosniff is missing")
	}
	lower := strings.ToLower(body)
	for _, banned := range []string{
		"<script", "javascript:", "onclick", "onsubmit", "refresh", "data-theme", "manifest", "http://", "https://",
		"go to actions", "jump to actions", ">stop</button>",
		"needs review", "gm-pill", "<footer", "on disk", "failed worktree", "decision trace",
		"gm-frozen", "ticket as given to this run",
	} {
		if strings.Contains(lower, banned) {
			f.t.Errorf("GET %s contains %q", target, banned)
		}
	}
	if attr := activeAttribute.FindString(lower); attr != "" {
		f.t.Errorf("GET %s contains the tag %q", target, attr)
	}
	return body
}

func postRequest(target string, form url.Values) *http.Request {
	req := httptest.NewRequest(http.MethodPost, target, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", origin)
	return req
}

// post submits a form and returns where it redirects to.
func (f *fixture) post(target string, form url.Values) string {
	f.t.Helper()
	rec := f.do(postRequest(target, form))
	if rec.Code != http.StatusSeeOther {
		f.t.Fatalf("POST %s = %d %s", target, rec.Code, rec.Body)
	}
	return rec.Header().Get("Location")
}

func wantContains(t *testing.T, body string, wants ...string) {
	t.Helper()
	for _, want := range wants {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q in\n%s", want, body)
		}
	}
}

func TestPhoneLoop(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	base := gittest.Git(t, f.repo, "rev-parse", "main")
	f.startDaemon(writeFeature)
	head := f.waitFor(firstRun, runstate.Passed).HeadSHA

	wantContains(t, f.page("/"), "Needs you", `href="`+firstRunPath+`"`)

	body := f.page(firstRunPath)
	wantContains(t, body,
		"Add &lt;feature&gt;", `href="`+firstTicketPath+`">demo/001</a>`, base[:7]+" → "+head[:7],
		"review", "Looks fine.", "feature.txt:1", "Odd &lt;wording&gt;.",
		`<span class="gm-diff__add">&#43;hello &lt;world&gt;`,
		`<textarea class="sb-input__control gm-comment" name="comment"`)
	if n := strings.Count(body, "<form"); n != 3 {
		t.Errorf("%d forms, want 3", n)
	}
	for _, action := range []string{"merge", "revise", "stop"} {
		wantContains(t, body, `<form method="post" action="`+firstRunPath+"/"+action+`">`)
	}
	if n := strings.Count(body, `<input type="hidden" name="sha" value="`+head+`">`); n != 2 {
		t.Errorf("%d hidden full SHAs, want 2", n)
	}
	wantMissing(t, body, "The ticket body.", "Target branch moved")

	rec := f.get(firstRunPath + "/diff.patch")
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "text/plain; charset=utf-8" ||
		!strings.Contains(rec.Body.String(), "+hello <world>\n") {
		t.Fatalf("diff.patch = %d %s", rec.Code, rec.Body)
	}
	wantContains(t, f.page("/projects/demo/tickets/ticket-001"), "Add &lt;feature&gt;", "The ticket body.")

	const childRun = "ticket-001-run-002"
	childPath := "/projects/demo/runs/" + childRun
	if loc := f.post(firstRunPath+"/revise", url.Values{"sha": {head}, "comment": {"Say goodbye.\r\nThanks."}}); loc != childPath {
		t.Fatalf("revise redirects to %s", loc)
	}
	queued := f.events(childRun)[0]
	if queued.Actor != "web" || queued.ParentRunID != firstRun || queued.Detail["comment"] != "Say goodbye.\nThanks." {
		t.Fatalf("run_queued = %+v", queued)
	}
	wantContains(t, f.page(firstRunPath), "Superseded by", childPath)

	head = f.waitFor(childRun, runstate.Passed).HeadSHA
	if loc := f.post(childPath+"/approve", url.Values{"sha": {head}}); loc != childPath {
		t.Fatalf("approve redirects to %s", loc)
	}
	if gittest.Git(t, f.repo, "rev-parse", "main^") != base ||
		gittest.Git(t, f.repo, "rev-parse", "main^{tree}") != gittest.Git(t, f.repo, "rev-parse", head+"^{tree}") {
		t.Fatal("main is not one squash commit of the candidate on the base")
	}
	events := f.events(childRun)
	if e := events[len(events)-2]; e.Event != runstate.LandRequested || e.Actor != "web" || e.CommitSHA != head {
		t.Fatalf("land_requested = %+v", e)
	}
	if body := f.page(childPath); strings.Contains(body, "<form") || !strings.Contains(body, "Merged as") {
		t.Errorf("merged run page:\n%s", body)
	}

	loc := f.post(childPath+"/revise", url.Values{"sha": {head}, "comment": {"More."}})
	if loc != childPath+"?err="+app.CodeGateDecided {
		t.Fatalf("revise after approve redirects to %s", loc)
	}
	wantContains(t, f.page(loc), "This run was already approved.")
}

func TestStaleRunAndUpdateConflict(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.startDaemon(writeFeature)
	head := f.waitFor(firstRun, runstate.Passed).HeadSHA
	form := url.Values{"sha": {head}}
	const (
		mergeForm  = `/merge">`
		updateForm = `/update">`
	)

	if body := f.page(firstRunPath); !strings.Contains(body, mergeForm) || strings.Contains(body, updateForm) {
		t.Errorf("fresh run must offer approve but not update:\n%s", body)
	}
	if loc := f.post(firstRunPath+"/update", form); loc != firstRunPath+"?err="+app.CodeNotStale {
		t.Fatalf("update redirects to %s", loc)
	}

	f.commit("feature.txt", "conflicting\n")
	loc := f.post(firstRunPath+"/approve", form)
	if loc != firstRunPath+"?err="+app.CodeStaleBranch {
		t.Fatalf("approve redirects to %s", loc)
	}
	body := f.page(loc)
	wantContains(t, body, "Target branch moved since this run started. Tap Update &amp; re-check to rebase and re-check.",
		updateForm, "Use Update &amp; re-check.")
	if strings.Contains(body, mergeForm) || strings.Contains(body, "Update conflict") {
		t.Errorf("stale run must offer update and have no conflict yet:\n%s", body)
	}

	if loc = f.post(firstRunPath+"/update", form); loc != firstRunPath+"?err="+app.CodeMergeConflict {
		t.Fatalf("update redirects to %s", loc)
	}
	body = f.page(firstRunPath)
	wantContains(t, body, "Update conflict", `<li class="sb-mono">feature.txt</li>`, "refs/gm/runs/"+firstRun,
		"Cancel this run and start a new one on the latest branch.")
	if strings.Index(body, ">Update conflict</h2>") > strings.Index(body, ">Actions</h2>") {
		t.Error("the update conflict is not shown above the actions")
	}

	gittest.Git(t, f.repo, "rm", "--quiet", "feature.txt")
	gittest.Git(t, f.repo, "commit", "--quiet", "-m", "resolve")
	if loc = f.post(firstRunPath+"/update", form); loc != "/projects/demo/runs/ticket-001-run-002" {
		t.Fatalf("clean update redirects to %s", loc)
	}
	if queued := f.events("ticket-001-run-002")[0]; queued.Actor != "web" || queued.ParentKind != "update" {
		t.Fatalf("run_queued = %+v", queued)
	}
}

func TestInterruptedRunExplainsItself(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	lock, err := f.st.LockRun("demo", firstRun)
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = f.st.AppendEvent("demo", firstRun, runstate.Event{
		Event: runstate.ChangeStarted, Project: "demo", TicketID: "ticket-001", RunID: firstRun,
		Step: "implement", Round: 1, CommitSHA: f.status(firstRun).HeadSHA,
	})
	lock.Release()
	if err != nil {
		t.Fatal(err)
	}
	// Starting the daemon marks the run that its predecessor left executing.
	f.startDaemon(writeFeature)
	f.waitFor(firstRun, runstate.Error)
	wantContains(t, f.page(firstRunPath), "Interrupted when the gm service restarted. Tap Resume to pick up where it left off.",
		`action="`+firstRunPath+`/resume"`)
}

func TestFailedRunExplainsItself(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	stop := f.startDaemon(func(req runner.Request) error { return errors.New("usage limit in " + req.Worktree) })
	f.waitFor(firstRun, runstate.Error)
	wt := f.st.WorktreePath("demo", firstRun)
	body := f.page(firstRunPath)
	wantContains(t, body, "A step could not finish because of an error. Tap Resume to try again, or Comment &amp; revise to",
		"usage limit in (worktree)", "runner_error", `action="`+firstRunPath+`/resume"`)
	wantMissing(t, body, wt, "worktree remove")
	if d := f.status(firstRun); !strings.Contains(d.Message, wt) || !strings.Contains(d.WorktreeCleanup, wt) {
		t.Errorf("the run detail of the CLI lacks the worktree path: %+v", d)
	}
	wantContains(t, f.page("/"), "Needs you", `<span class="sb-badge sb-badge--error">error</span>`)
	stop()
	if loc := f.post(firstRunPath+"/resume", url.Values{}); loc != firstRunPath {
		t.Fatal(loc)
	}
	f.startDaemon(writeFeature)
	f.waitFor(firstRun, runstate.Passed)
	f.checkRunPage(firstRun)
}

func TestQueuedRunOffersOnlyCancel(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	body := f.page(firstRunPath)
	wantContains(t, body, `<button class="sb-btn sb-btn--block gm-btn sb-btn--danger" type="submit">Cancel</button>`)
	if strings.Count(body, "<form") != 1 || !strings.Contains(body, firstRunPath+"/stop") {
		t.Errorf("waiting run page:\n%s", body)
	}
	if loc := f.post(firstRunPath+"/stop", nil); loc != firstRunPath {
		t.Fatalf("stop redirects to %s", loc)
	}
	events := f.events(firstRun)
	if e := events[len(events)-1]; e.Event != runstate.RunStopped || e.Actor != "web" {
		t.Fatalf("run_stopped = %+v", e)
	}
	wantContains(t, f.page("/"), "No open tickets.", "Closed (1)")
	wantContains(t, f.page("/?state=closed"), `href="`+firstRunPath+`"`, "cancelled")
}

func TestInvalidTicketFilePage(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	if err := os.WriteFile(f.st.TicketPath("demo", "ticket-001"), []byte("not a ticket"), 0o644); err != nil {
		t.Fatal(err)
	}
	body := f.page("/projects/demo/tickets/ticket-001")
	wantContains(t, body, `<h1 class="sb-headline-md">ticket-001</h1>`, "gm-notice--error", "invalid ticket ")
	if strings.Contains(body, "Created") {
		t.Errorf("the page shows fields that could not be read:\n%s", body)
	}
}

func TestUnknownErrorCodeIsNotEchoed(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	body := f.page(firstRunPath + "?err=bogus_code")
	wantContains(t, body, "The action failed.")
	if strings.Contains(body, "bogus") {
		t.Error("the unknown code is echoed")
	}
}

func TestShortSHAIsRefused(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	if loc := f.post(firstRunPath+"/approve", url.Values{"sha": {"abcdef0"}}); loc != firstRunPath+"?err="+app.CodeUsage {
		t.Fatalf("redirect = %s", loc)
	}
}

func TestErrorPage(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	wantContains(t, f.pageWithStatus("/projects/demo/tickets/ticket-009", http.StatusNotFound), "Cannot show this page")
}

func TestPostProtection(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	stop := firstRunPath + "/stop"
	post := func(headers map[string]string) int {
		req := httptest.NewRequest(http.MethodPost, stop, nil)
		req.Host = "evil.example"
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		return f.do(req).Code
	}
	for name, headers := range map[string]map[string]string{
		"no origin or referer":  {},
		"other origin":          {"Origin": "http://evil.example"},
		"opaque origin":         {"Origin": "null"},
		"other scheme":          {"Origin": "https://127.0.0.1:8787"},
		"other port":            {"Origin": "http://127.0.0.1:8788"},
		"prefix of origin":      {"Origin": publicOrigin + ".evil.example"},
		"other referer":         {"Referer": "http://evil.example/?" + origin},
		"origin beats referer":  {"Origin": "http://evil.example", "Referer": origin + "/"},
		"JSON content type":     {"Origin": origin, "Content-Type": "application/json"},
		"plain content type":    {"Origin": origin, "Content-Type": "text/plain"},
		"missing content type":  {"Origin": origin, "Content-Type": ""},
		"multipart form upload": {"Origin": origin, "Content-Type": "multipart/form-data; boundary=x"},
	} {
		if code := post(headers); code != http.StatusForbidden {
			t.Errorf("%s: status %d, want 403", name, code)
		}
	}
	if state := f.status(firstRun).State; state != runstate.Waiting {
		t.Fatalf("a refused POST changed the run to %s", state)
	}

	oversized := url.Values{"sha": {strings.Repeat("a", 40)}, "comment": {strings.Repeat("x", 1<<20)}}
	if rec := f.do(postRequest(firstRunPath+"/revise", oversized)); rec.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("oversized body: status %d, want 413", rec.Code)
	}

	for name, headers := range map[string]map[string]string{
		"listen origin":   {"Origin": origin},
		"listen referer":  {"Referer": origin + firstRunPath + "?err=x"},
		"allowed origin":  {"Origin": publicOrigin},
		"allowed referer": {"Referer": publicOrigin + "/"},
		"charset":         {"Origin": origin, "Content-Type": "application/x-www-form-urlencoded; charset=UTF-8"},
	} {
		if code := post(headers); code != http.StatusSeeOther {
			t.Errorf("%s: status %d, want 303", name, code)
		}
	}
}

func TestRouting(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	for _, c := range []struct {
		target string
		want   int
	}{
		{"/projects/Demo/runs/" + firstRun, http.StatusBadRequest},
		{"/projects/demo/runs/run-001", http.StatusBadRequest},
		{"/projects/demo/runs/ticket-1-run-1", http.StatusBadRequest},
		{"/projects/demo/runs/..%2F" + firstRun, http.StatusBadRequest},
		{"/projects/demo/runs/run-001/diff.patch", http.StatusBadRequest},
		{"/projects/demo/runs/run-001/artifacts/x.png", http.StatusBadRequest},
		{"/projects/demo/runs/run-001/preview?path=README.md", http.StatusBadRequest},
		{"/projects/demo/runs/ticket-001-run-009/preview?path=README.md", http.StatusNotFound},
		{firstRunPath + "/preview", http.StatusFound},
		{firstRunPath + "/files?path=", http.StatusNotFound},
		{firstRunPath + "/files?path=README.md", http.StatusOK},
		{firstRunPath + "/files?path=README.md&mode=view", http.StatusOK},
		{firstRunPath + "/files?path=README.md&mode=preview", http.StatusOK},
		{firstRunPath + "/files?path=README.md&mode=raw", http.StatusBadRequest},
		{firstRunPath + "/files?path=README.md&mode=", http.StatusBadRequest},
		{firstRunPath + "/files?path=../README.md", http.StatusBadRequest},
		{"/projects/demo/runs/run-001/files?path=README.md", http.StatusBadRequest},
		{"/projects/Demo/runs/" + firstRun + "/files?path=README.md", http.StatusBadRequest},
		{"/projects/demo/runs/ticket-001-run-009/files?path=README.md", http.StatusNotFound},
		{"/projects/other/runs/" + firstRun + "/files?path=README.md", http.StatusNotFound},
		{"/projects/demo/tickets/ticket-1", http.StatusBadRequest},
		{"/projects/De%20mo/tickets/ticket-001", http.StatusBadRequest},
		{"/projects/demo/runs/ticket-001-run-009", http.StatusNotFound},
		{"/projects/demo/runs/ticket-001-run-009/diff.patch", http.StatusNotFound},
		{"/projects/other/runs/" + firstRun, http.StatusNotFound},
		{"/projects/demo/tickets/ticket-009", http.StatusNotFound},
		{"/", http.StatusOK},
		{"/?state=open", http.StatusOK},
		{"/?state=closed", http.StatusOK},
		{"/?state=", http.StatusBadRequest},
		{"/?state=Open", http.StatusBadRequest},
		{"/projects/demo", http.StatusOK},
		{"/projects/demo?state=closed", http.StatusOK},
		{"/projects/demo?state=all", http.StatusBadRequest},
		{"/projects/Demo", http.StatusBadRequest},
		{"/projects/other", http.StatusNotFound},
		{"/projects/demo/tickets", http.StatusNotFound},
		{"/projects/demo/tickets/001", http.StatusBadRequest},
		{"/projects/demo/runs/001-001", http.StatusBadRequest},
		{"/projects/demo/workflows", http.StatusOK},
		{"/projects/Demo/workflows", http.StatusBadRequest},
		{"/projects/other/workflows", http.StatusNotFound},
		{"/projects/demo/workflows/default", http.StatusOK},
		{"/projects/demo/workflows/Default", http.StatusBadRequest},
		{"/projects/demo/workflows/missing", http.StatusNotFound},
		{"/projects/other/workflows/default", http.StatusNotFound},
		{firstRunPath + "/workflow", http.StatusOK},
		{"/projects/demo/runs/run-001/workflow", http.StatusBadRequest},
		{"/projects/demo/runs/ticket-001-run-009/workflow", http.StatusNotFound},
		{"/manifest.json", http.StatusNotFound},
		{"/static/s-bahn.css", http.StatusNotFound},
		{firstRunPath + "/approve", http.StatusMethodNotAllowed},
	} {
		if rec := f.get(c.target); rec.Code != c.want {
			t.Errorf("GET %s = %d, want %d", c.target, rec.Code, c.want)
		}
	}
	for _, target := range []string{
		"/", "/projects/demo", "/projects/demo/tickets", "/projects/demo/tickets/ticket-001",
		"/projects/demo/tickets/ticket-001/runs", "/projects/demo/runs", firstRunPath,
	} {
		rec := f.do(postRequest(target, url.Values{"title": {"New"}}))
		if rec.Code != http.StatusNotFound && rec.Code != http.StatusMethodNotAllowed {
			t.Errorf("POST %s = %d, want no route that creates tickets or runs", target, rec.Code)
		}
	}
	for _, action := range []string{"approve", "revise", "update", "stop"} {
		if rec := f.do(postRequest("/projects/demo/runs/run-1/"+action, nil)); rec.Code != http.StatusBadRequest {
			t.Errorf("POST %s with an invalid run ID = %d", action, rec.Code)
		}
	}
}

func TestArtifacts(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	dir := f.st.ArtifactsDir("demo", firstRun)
	const maxSize = 10 << 20
	for name, content := range map[string]string{
		"shot.png":       png,
		"UPPER.PNG":      png,
		"a b#1.png":      png,
		"photo.jpg":      "\xff\xd8\xff\xe0",
		"photo.jpeg":     "\xff\xd8\xff\xe0",
		"anim.gif":       "GIF89a",
		"pic.webp":       "RIFF\x00\x00\x00\x00WEBPVP8 ",
		"limit.png":      png + strings.Repeat("x", maxSize-len(png)),
		"big.png":        png + strings.Repeat("x", maxSize-len(png)+1),
		"page.html":      "<html>",
		"vector.svg":     "<svg/>",
		"notes.txt":      "notes",
		"html.png":       "<html><script>alert(1)</script>",
		"png.jpg":        png,
		"empty.png":      "",
		"../outside.png": png,
	} {
		gittest.WriteFile(t, dir, name, content)
	}
	for link, target := range map[string]string{"link.png": "../outside.png", "up": ".."} {
		if err := os.Symlink(target, filepath.Join(dir, link)); err != nil {
			t.Fatal(err)
		}
	}
	if err := syscall.Mkfifo(filepath.Join(dir, "pipe.png"), 0o644); err != nil {
		t.Fatal(err)
	}

	for name, want := range map[string]string{
		"shot.png": "image/png", "UPPER.PNG": "image/png", "a%20b%231.png": "image/png", "limit.png": "image/png",
		"photo.jpg": "image/jpeg", "photo.jpeg": "image/jpeg", "anim.gif": "image/gif", "pic.webp": "image/webp",
	} {
		rec := f.get(firstRunPath + "/artifacts/" + name)
		if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != want || rec.Header().Get("X-Content-Type-Options") != "nosniff" {
			t.Errorf("GET %s = %d %v", name, rec.Code, rec.Header())
		}
	}
	for name, want := range map[string]int{
		"page.html":          http.StatusUnsupportedMediaType,
		"vector.svg":         http.StatusUnsupportedMediaType,
		"notes.txt":          http.StatusUnsupportedMediaType,
		"html.png":           http.StatusUnsupportedMediaType,
		"png.jpg":            http.StatusUnsupportedMediaType,
		"empty.png":          http.StatusUnsupportedMediaType,
		"big.png":            http.StatusRequestEntityTooLarge,
		"missing.png":        http.StatusNotFound,
		"..%2Foutside.png":   http.StatusNotFound,
		"link.png":           http.StatusNotFound,
		"up%2Foutside.png":   http.StatusNotFound,
		"pipe.png":           http.StatusNotFound,
		"%2Fetc%2Fshot.png":  http.StatusNotFound,
		"..%2Fevents.jsonl":  http.StatusUnsupportedMediaType,
		"..%2F..%2Fnope.png": http.StatusNotFound,
	} {
		if rec := f.get(firstRunPath + "/artifacts/" + name); rec.Code != want {
			t.Errorf("GET %s = %d, want %d", name, rec.Code, want)
		}
	}

	body := f.page(firstRunPath)
	wantContains(t, body, `src="`+firstRunPath+`/artifacts/shot.png"`, `src="`+firstRunPath+`/artifacts/a%20b%231.png"`, "notes.txt")
	if strings.Contains(body, "artifacts/notes.txt") || strings.Contains(body, "link.png") {
		t.Error("the run page links an artifact that is not served")
	}
}

func TestReplacedArtifactsDir(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	dir := f.st.ArtifactsDir("demo", firstRun)
	outside := t.TempDir()
	gittest.WriteFile(t, outside, "secret.png", png)
	gittest.WriteFile(t, f.st.StepsDir("demo", firstRun), "secret.png", png)
	for _, target := range []string{outside, "steps"} {
		if err := os.RemoveAll(dir); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, dir); err != nil {
			t.Fatal(err)
		}
		if rec := f.get(firstRunPath + "/artifacts/secret.png"); rec.Code != http.StatusNotFound {
			t.Errorf("artifacts -> %s: GET secret.png = %d, want 404", target, rec.Code)
		}
		if strings.Contains(f.page(firstRunPath), "secret.png") {
			t.Errorf("artifacts -> %s: the run page lists a file outside the artifacts directory", target)
		}
	}
}
