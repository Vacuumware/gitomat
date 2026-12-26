// Package web serves the phone webpage (spec §7): server-rendered HTML without
// JavaScript over the same app functions the CLI uses.
package web

import (
	"bytes"
	"context"
	"crypto/sha256"
	"embed"
	"errors"
	"fmt"
	"html/template"
	"io"
	"log"
	"net/http"
	"net/url"
	"strings"

	"github.com/vacuumware/gitomat/internal/app"
	"github.com/vacuumware/gitomat/internal/gate"
	"github.com/vacuumware/gitomat/internal/ids"
	"github.com/vacuumware/gitomat/internal/store"
)

const (
	actor       = "web"
	maxPostBody = 1 << 20
	shaLength   = 40

	contentSecurityPolicy = "default-src 'none'; img-src 'self'; style-src 'self'; form-action 'self'; frame-ancestors 'none'"
)

var (
	//go:embed s-bahn.css
	sbahnCSS []byte
	//go:embed gm.css
	gmCSS []byte
	//go:embed templates/*.html
	templateFS embed.FS

	stylesheet = bytes.Join([][]byte{sbahnCSS, gmCSS}, []byte("\n"))

	// stylesheetPath changes with the content of the stylesheet, so browsers
	// may cache what it serves forever.
	stylesheetPath = fmt.Sprintf("/static/style-%.8x.css", sha256.Sum256(stylesheet))

	templates = parseTemplates("")
)

// pageTemplates holds one parse of the page templates for each look of the
// header's status lamp, so a page picks its lamp without per-request clones.
type pageTemplates map[app.Overall]*template.Template

// parseTemplates parses the page templates. A non-empty gmarkScriptURL makes
// every page load that script.
func parseTemplates(gmarkScriptURL string) pageTemplates {
	sets := pageTemplates{}
	for _, running := range []bool{false, true} {
		for _, attention := range []bool{false, true} {
			for _, failure := range []bool{false, true} {
				overall := app.Overall{Running: running, NeedsAttention: attention, Error: failure}
				page := template.FuncMap{
					"gmarkScriptURL": func() string { return gmarkScriptURL },
					"overall":        func() app.Overall { return overall },
				}
				sets[overall] = template.Must(template.New("").Funcs(templateFuncs).Funcs(page).ParseFS(templateFS, "templates/*.html"))
			}
		}
	}
	return sets
}

// policy returns the Content-Security-Policy of the pages. With a gmark script
// the policy also allows that script and its requests to its own origin.
func policy(gmarkScriptURL string) string {
	if gmarkScriptURL == "" {
		return contentSecurityPolicy
	}
	origin := originOf(gmarkScriptURL)
	return contentSecurityPolicy + "; script-src " + origin + "; connect-src " + origin
}

// Options configures Handler. Listen holds the host:port addresses the server
// is reached at and AllowedOrigin the optional public origin; POST requests
// from any other origin are refused. Wake, if set, is called after an action
// so the daemon notices it at once. Log receives errors whose details the page
// does not show. GmarkScriptURL, if set, is a validated gmark_script_url that
// every page loads. RunCache, if set, serves the runs that did not change
// since an earlier read, typically the cache the daemon also uses; otherwise
// the handler keeps its own.
type Options struct {
	Listen         []string
	AllowedOrigin  string
	GmarkScriptURL string
	Wake           func()
	Log            io.Writer
	RunCache       *app.RunCache
}

type server struct {
	st        *store.Store
	getenv    func(string) string
	origins   map[string]bool
	templates pageTemplates
	wake      func()
	log       *log.Logger
}

// Handler returns the webpage of the state directory st.
func Handler(st *store.Store, getenv func(string) string, opts Options) http.Handler {
	s := &server{st: st, getenv: getenv, origins: map[string]bool{}, templates: templates, wake: opts.Wake}
	if opts.GmarkScriptURL != "" {
		s.templates = parseTemplates(opts.GmarkScriptURL)
	}
	csp := policy(opts.GmarkScriptURL)
	for _, addr := range opts.Listen {
		s.origins[originOf("http://"+addr)] = true
	}
	s.origins[originOf(opts.AllowedOrigin)] = true
	delete(s.origins, "")
	if s.wake == nil {
		s.wake = func() {}
	}
	if opts.Log == nil {
		opts.Log = io.Discard
	}
	s.log = log.New(opts.Log, "gm: web: ", 0)
	if opts.RunCache == nil {
		opts.RunCache = app.NewRunCache()
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", s.allTickets)
	mux.HandleFunc("GET /status.json", s.statusJSON)
	mux.HandleFunc("GET "+stylesheetPath, serveStylesheet)
	mux.Handle("GET /static/style.css", http.RedirectHandler(stylesheetPath, http.StatusFound))
	mux.HandleFunc("GET /projects/{project}", s.projectTickets)
	mux.HandleFunc("GET /projects/{project}/files", s.projectFilesPage)
	mux.HandleFunc("GET /projects/{project}/runs/{run}", s.withRun(s.runPage))
	mux.HandleFunc("GET /projects/{project}/runs/{run}/diff.patch", s.withRun(s.diffPatch))
	mux.HandleFunc("GET /projects/{project}/runs/{run}/files", s.withRun(s.runFilePage))
	mux.HandleFunc("GET /projects/{project}/runs/{run}/preview", s.withRun(s.previewRedirect))
	mux.HandleFunc("GET /projects/{project}/runs/{run}/artifacts/{file}", s.withRun(s.artifact))
	mux.HandleFunc("GET /projects/{project}/runs/{run}/workflow", s.withRun(s.runWorkflowPage))
	mux.HandleFunc("GET /projects/{project}/tickets/{ticket}", s.ticketPage)
	mux.HandleFunc("GET /projects/{project}/workflows", s.workflowList)
	mux.HandleFunc("GET /projects/{project}/workflows/{workflow}", s.workflowPage)
	for name, act := range map[string]actionFunc{
		gate.Merge: s.merge, gate.Resume: s.resume,
		gate.Approve: s.merge, gate.Revise: s.revise, gate.Update: s.update, gate.Stop: s.stop,
	} {
		mux.HandleFunc("POST /projects/{project}/runs/{run}/"+name, s.withRun(s.action(act)))
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", csp)
		w.Header().Set("X-Content-Type-Options", "nosniff")
		mux.ServeHTTP(w, r.WithContext(app.WithRunCache(r.Context(), opts.RunCache)))
	})
}

func serveStylesheet(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	writeText(w, r, http.StatusOK, "text/css; charset=utf-8", stylesheet)
}

// withRun validates the project and run IDs of the route.
func (s *server) withRun(next func(http.ResponseWriter, *http.Request, ids.Ref)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ref := ids.Ref{Project: r.PathValue("project"), ID: r.PathValue("run")}
		if !ids.ValidProject(ref.Project) || !ids.ValidRun(ref.ID) {
			http.Error(w, "invalid project or run ID", http.StatusBadRequest)
			return
		}
		next(w, r, ref)
	}
}

func (s *server) allTickets(w http.ResponseWriter, r *http.Request) {
	s.ticketList(w, r, "")
}

func (s *server) projectTickets(w http.ResponseWriter, r *http.Request) {
	project := r.PathValue("project")
	if !ids.ValidProject(project) {
		http.Error(w, "invalid project name", http.StatusBadRequest)
		return
	}
	s.ticketList(w, r, project)
}

// ticketList shows the open or closed tickets of one project, or of all
// projects if project is empty.
func (s *server) ticketList(w http.ResponseWriter, r *http.Request, project string) {
	tab := openTab
	if q := r.URL.Query(); q.Has("state") {
		tab = q.Get("state")
	}
	if tab != openTab && tab != closedTab {
		http.Error(w, "invalid state: must be open or closed", http.StatusBadRequest)
		return
	}
	b, err := app.TicketBoard(r.Context(), s.st, s.getenv, project)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.renderWith(w, r, b.Overall, http.StatusOK, "dashboard.html", newTicketListPage(b.Projects, project, tab, b.Tickets))
}

func (s *server) runPage(w http.ResponseWriter, r *http.Request, ref ids.Ref) {
	detail, err := app.RunStatus(r.Context(), s.st, s.getenv, ref.String())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	hideWorktree(&detail, s.st.WorktreePath(ref.Project, ref.ID))
	page := newRunPage(detail, r.URL.Query().Get("err"))
	// The rest of the page stays useful when the repo can no longer be diffed.
	if diff, err := app.RunDiff(r.Context(), s.st, s.getenv, ref.String()); err != nil {
		s.log.Printf("diff %s: %v", ref, err)
	} else {
		page.setDiff(diff)
	}
	s.render(w, r, http.StatusOK, "run.html", page)
}

func (s *server) diffPatch(w http.ResponseWriter, r *http.Request, ref ids.Ref) {
	res, err := app.RunDiff(r.Context(), s.st, s.getenv, ref.String())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	for _, f := range res.Files {
		io.WriteString(w, f.Patch)
	}
}

func (s *server) ticketPage(w http.ResponseWriter, r *http.Request) {
	ref := ids.Ref{Project: r.PathValue("project"), ID: r.PathValue("ticket")}
	if !ids.ValidProject(ref.Project) || !ids.ValidTicket(ref.ID) {
		http.Error(w, "invalid project or ticket ID", http.StatusBadRequest)
		return
	}
	t, err := app.TicketShow(r.Context(), s.st, s.getenv, ref.String())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.render(w, r, http.StatusOK, "ticket.html", ticketPage{TicketDetail: t, AllRuns: allRuns(t)})
}

func (s *server) workflowList(w http.ResponseWriter, r *http.Request) {
	project := r.PathValue("project")
	if !ids.ValidProject(project) {
		http.Error(w, "invalid project name", http.StatusBadRequest)
		return
	}
	res, err := app.WorkflowList(r.Context(), s.st, s.getenv, project)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.render(w, r, http.StatusOK, "workflows.html", res)
}

// workflowPage shows a workflow as committed on the project's target branch,
// which is what the next run of a ticket would use.
func (s *server) workflowPage(w http.ResponseWriter, r *http.Request) {
	project, name := r.PathValue("project"), r.PathValue("workflow")
	if !ids.ValidProject(project) || !ids.ValidWorkflow(name) {
		http.Error(w, "invalid project or workflow name", http.StatusBadRequest)
		return
	}
	d, err := app.WorkflowShow(r.Context(), s.st, s.getenv, project, name)
	if err != nil {
		d = app.WorkflowDefinition{Project: project, Name: name}
	}
	back := navLink{Label: "All workflows of " + project, Path: workflowsPath(project)}
	s.showWorkflow(w, r, newWorkflowPage(d, back, err))
}

// runWorkflowPage shows the workflow a run was frozen with.
func (s *server) runWorkflowPage(w http.ResponseWriter, r *http.Request, ref ids.Ref) {
	d, err := app.RunWorkflow(s.st, s.getenv, ref.String())
	if err != nil {
		d = app.WorkflowDefinition{Project: ref.Project, RunID: ref.ID}
	}
	back := navLink{Label: "Back to run " + ref.Handle(), Path: runPath(ref.Project, ref.ID)}
	s.showWorkflow(w, r, newWorkflowPage(d, back, err))
}

// showWorkflow renders a workflow page. A workflow that cannot be read is
// explained on the page itself, which keeps its way back.
func (s *server) showWorkflow(w http.ResponseWriter, r *http.Request, page workflowPage) {
	status := http.StatusOK
	if page.err != nil {
		status = s.errorStatus(page.err)
	}
	s.render(w, r, status, "workflow.html", page)
}

// actionFunc performs an operator action and returns the ID of the run to
// show next.
type actionFunc func(ctx context.Context, req app.ActionRequest, runID string) (string, error)

func (s *server) merge(ctx context.Context, req app.ActionRequest, runID string) (string, error) {
	_, err := app.RunMerge(ctx, s.st, s.getenv, req)
	return runID, err
}

func (s *server) revise(ctx context.Context, req app.ActionRequest, _ string) (string, error) {
	res, err := app.RunRevise(ctx, s.st, s.getenv, req)
	return res.RunID, err
}

func (s *server) update(ctx context.Context, req app.ActionRequest, _ string) (string, error) {
	res, err := app.RunUpdate(ctx, s.st, s.getenv, req)
	return res.RunID, err
}

func (s *server) stop(ctx context.Context, req app.ActionRequest, runID string) (string, error) {
	_, err := app.RunStop(ctx, s.st, s.getenv, req.Run, req.Actor)
	return runID, err
}

// action wraps an operator action in the POST checks and the redirect to the
// resulting run page.
func (s *server) action(act actionFunc) func(http.ResponseWriter, *http.Request, ids.Ref) {
	return func(w http.ResponseWriter, r *http.Request, ref ids.Ref) {
		if !s.sameOrigin(r) || !isForm(r) {
			http.Error(w, "cross-site or non-form request refused; behind a proxy, set allowed_origin to the public URL", http.StatusForbidden)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, maxPostBody)
		if err := r.ParseForm(); err != nil {
			status := http.StatusBadRequest
			var tooLarge *http.MaxBytesError
			if errors.As(err, &tooLarge) {
				status = http.StatusRequestEntityTooLarge
			}
			http.Error(w, http.StatusText(status), status)
			return
		}
		req := app.ActionRequest{
			Run: ref.String(), SHA: r.PostForm.Get("sha"), Actor: actor,
			// Browsers submit textarea line breaks as CRLF.
			Comment: strings.ReplaceAll(r.PostForm.Get("comment"), "\r\n", "\n"),
		}
		// The app functions accept the short SHAs an operator types; the forms
		// always carry the full one.
		if req.SHA != "" && len(req.SHA) != shaLength {
			redirectToRun(w, r, ref, app.CodeUsage)
			return
		}
		// A phone that disconnects must not interrupt a landing half-way.
		next, err := act(context.WithoutCancel(r.Context()), req, ref.ID)
		s.wake()
		if err != nil {
			s.log.Printf("%s: %v", r.URL.Path, err)
			redirectToRun(w, r, ref, errorCode(err))
			return
		}
		redirectToRun(w, r, ids.Ref{Project: ref.Project, ID: next}, "")
	}
}

func redirectToRun(w http.ResponseWriter, r *http.Request, ref ids.Ref, code string) {
	target := runPath(ref.Project, ref.ID)
	if code != "" {
		target += "?err=" + url.QueryEscape(code)
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
}

// render renders a page with the status lamp of all projects.
func (s *server) render(w http.ResponseWriter, r *http.Request, status int, name string, data any) {
	s.renderWith(w, r, s.overall(r.Context()), status, name, data)
}

// renderWith renders a page whose handler already knows the status lamp. It
// executes the template completely before writing, so a failure never leaves
// half a page behind.
func (s *server) renderWith(w http.ResponseWriter, r *http.Request, overall app.Overall, status int, name string, data any) {
	var buf bytes.Buffer
	if err := s.templates[overall].ExecuteTemplate(&buf, name, data); err != nil {
		s.log.Printf("render %s: %v", name, err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	writeText(w, r, status, "text/html; charset=utf-8", buf.Bytes())
}

// overall returns the status lamp of all projects as gm status reports it. A
// status that cannot be read is an error that needs attention, like a run that
// cannot be read.
func (s *server) overall(ctx context.Context) app.Overall {
	o, err := app.StatusOverall(ctx, s.st, s.getenv)
	if err != nil {
		s.log.Printf("status lamp: %v", err)
		return app.Overall{Error: true, NeedsAttention: true}
	}
	return o
}

// fail renders the error page of a read that failed.
func (s *server) fail(w http.ResponseWriter, r *http.Request, err error) {
	s.render(w, r, s.errorStatus(err), "error.html", err.Error())
}

// errorStatus returns the HTTP status of a failed read and logs any failure
// other than a missing resource or an invalid request.
func (s *server) errorStatus(err error) int {
	switch errorCode(err) {
	case app.CodeNotFound:
		return http.StatusNotFound
	case app.CodeUsage:
		return http.StatusBadRequest
	}
	s.log.Print(err)
	return http.StatusInternalServerError
}

func errorCode(err error) string {
	return app.AsError(err).Code
}

// statusJSON serves the envelope that gm --json status prints, for clients
// that poll it.
func (s *server) statusJSON(w http.ResponseWriter, r *http.Request) {
	status, env := http.StatusOK, app.Envelope{OK: true}
	res, err := app.Status(r.Context(), s.st, s.getenv, "", false)
	if err != nil {
		status, env = s.errorStatus(err), app.Envelope{Error: app.AsError(err)}
	} else {
		env.Data = res
	}
	var body bytes.Buffer
	if err := app.WriteJSON(&body, env); err != nil {
		s.log.Print(err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeText(w, r, status, "application/json", body.Bytes())
}

func (s *server) resume(ctx context.Context, req app.ActionRequest, runID string) (string, error) {
	_, err := app.RunResume(ctx, s.st, s.getenv, req.Run, req.Actor)
	return runID, err
}
