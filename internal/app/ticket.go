package app

import (
	"context"
	"errors"
	"path"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/vacuumware/gitomat/internal/gitx"
	"github.com/vacuumware/gitomat/internal/ids"
	"github.com/vacuumware/gitomat/internal/store"
)

// Ticket is the shared read model of a ticket for the CLI and web adapters
// (spec §6.1). Deleted appears in JSON only for soft-deleted tickets.
type Ticket struct {
	Project   string    `json:"project"`
	TicketID  string    `json:"ticket_id"`
	Title     string    `json:"title"`
	Workflow  string    `json:"workflow"`
	CreatedAt time.Time `json:"created_at"`
	CreatedBy string    `json:"created_by"`
	Body      string    `json:"body"`
	Deleted   bool      `json:"deleted,omitempty"`
}

func ticketView(project string, t store.Ticket) Ticket {
	return Ticket{
		Project: project, TicketID: t.ID, Title: t.Title, Workflow: t.Workflow,
		CreatedAt: t.CreatedAt.UTC(), CreatedBy: t.CreatedBy, Body: t.Body, Deleted: t.Deleted,
	}
}

// TicketNewRequest creates a ticket. Empty Workflow means the project's
// default_workflow.
type TicketNewRequest struct {
	Project  string
	Title    string
	Body     string
	Workflow string
	Actor    string
}

// TicketNew validates the request, checks that the workflow is committed on
// the project's target branch, and writes the next ticket under project.lock.
// It touches no Git refs or worktrees.
func TicketNew(ctx context.Context, st *store.Store, getenv func(string) string, req TicketNewRequest) (Ticket, error) {
	if !ids.ValidActor(req.Actor) {
		return Ticket{}, actorRequired(req.Actor)
	}
	title := strings.TrimSpace(req.Title)
	if title == "" {
		return Ticket{}, Errorf(CodeValidation, "ticket title must not be empty")
	}
	if strings.IndexFunc(title, unicode.IsControl) >= 0 {
		return Ticket{}, Errorf(CodeValidation, "ticket title must be a single line without control characters")
	}
	if !ids.ValidProject(req.Project) {
		return Ticket{}, Errorf(CodeUsage, "invalid project name %q", req.Project)
	}
	project, err := lookupProject(st, req.Project)
	if err != nil {
		return Ticket{}, err
	}
	workflow := req.Workflow
	if workflow == "" {
		workflow = project.Workflow()
	}
	if !ids.ValidWorkflow(workflow) {
		return Ticket{}, Errorf(CodeValidation, "invalid workflow name %q: must match ^[a-z0-9][a-z0-9-]{0,63}$", workflow)
	}
	if err := requireWorkflow(ctx, getenv, req.Project, project, workflow); err != nil {
		return Ticket{}, err
	}

	l, err := st.LockProject(req.Project)
	if err != nil {
		return Ticket{}, Errorf(CodeIO, "%v", err)
	}
	// A new ticket depends on no run, so repairs that fail are left to the daemon.
	reconcile(ctx, st, getenv, req.Project, cliReconcile(st))
	l.Release()

	t, err := st.CreateTicket(req.Project, store.Ticket{
		Title:     title,
		Workflow:  workflow,
		CreatedAt: time.Now().UTC().Truncate(time.Second),
		CreatedBy: req.Actor,
		Body:      req.Body,
	})
	if err != nil {
		return Ticket{}, ticketStoreError(err)
	}
	return ticketView(req.Project, t), nil
}

// requireWorkflow checks that .gitomat/workflows/<name>.md exists in the tree
// of the project's target branch, because runs read workflows from base_sha.
func requireWorkflow(ctx context.Context, getenv func(string) string, name string, p store.Project, workflow string) error {
	repo, err := store.ExpandHome(p.RepoPath, getenv)
	if err != nil {
		return Errorf(CodeIO, "%v", err)
	}
	sha, err := gitx.BranchSHA(ctx, repo, p.Branch)
	if errors.Is(err, gitx.ErrBranchNotFound) {
		return Errorf(CodeNotFound, "branch %q of project %s does not exist in %s", p.Branch, name, repo)
	}
	if err != nil {
		return Errorf(CodeIO, "%v", err)
	}
	files, err := gitx.WorkflowFiles(ctx, repo, sha)
	if err != nil {
		return Errorf(CodeIO, "list workflows: %v", err)
	}
	valid := make([]string, 0, len(files))
	for _, f := range files {
		n := strings.TrimSuffix(path.Base(f), ".md")
		if n == workflow {
			return nil
		}
		if ids.ValidWorkflow(n) {
			valid = append(valid, n)
		}
	}
	sort.Strings(valid)
	listed := strings.Join(valid, ", ")
	if listed == "" {
		listed = "none; commit " + store.WorkflowsDir + "/<name>.md on " + p.Branch
	}
	return &Error{
		Code:    CodeNotFound,
		Message: "workflow " + workflow + " not found on branch " + p.Branch + " of project " + name + " (valid: " + listed + ")",
		Detail:  map[string]any{"workflows": valid},
	}
}

// TicketListResult is the payload of `gm ticket list`.
type TicketListResult struct {
	Tickets []Ticket `json:"tickets"`
}

// TicketList returns the non-deleted tickets of one project, or of every
// registered project in name order when project is empty.
func TicketList(st *store.Store, project string) (TicketListResult, error) {
	var names []string
	if project != "" {
		if !ids.ValidProject(project) {
			return TicketListResult{}, Errorf(CodeUsage, "invalid project name %q", project)
		}
		if _, err := lookupProject(st, project); err != nil {
			return TicketListResult{}, err
		}
		names = []string{project}
	} else {
		c, err := st.LoadConfig()
		if err != nil && !errors.Is(err, store.ErrNoConfig) {
			return TicketListResult{}, configError(err)
		}
		if c != nil {
			for name := range c.Projects {
				names = append(names, name)
			}
		}
		sort.Strings(names)
	}

	res := TicketListResult{Tickets: []Ticket{}}
	for _, name := range names {
		tickets, err := st.ListTickets(name)
		if err != nil {
			return TicketListResult{}, ticketStoreError(err)
		}
		for _, t := range tickets {
			if !t.Deleted {
				res.Tickets = append(res.Tickets, ticketView(name, t))
			}
		}
	}
	return res, nil
}

// TicketShow returns one ticket, including a soft-deleted one.
func TicketShow(st *store.Store, ref string) (Ticket, error) {
	r, err := parseTicketRef(st, ref)
	if err != nil {
		return Ticket{}, err
	}
	t, err := st.ReadTicket(r.Project, r.ID)
	if err != nil {
		return Ticket{}, ticketStoreError(err)
	}
	return ticketView(r.Project, t), nil
}

// TicketDeleteResult is the payload of `gm ticket delete`.
type TicketDeleteResult struct {
	Project    string `json:"project"`
	TicketID   string `json:"ticket_id"`
	Deleted    bool   `json:"deleted"`
	Idempotent bool   `json:"idempotent"`
}

// TicketDelete soft-deletes a ticket by writing deleted: true into its
// frontmatter under project.lock, refusing while a run of it is active. The file stays on disk so IDs are never
// reused. Deleting an already deleted ticket succeeds as idempotent. It
// touches no Git refs or worktrees.
func TicketDelete(ctx context.Context, st *store.Store, getenv func(string) string, ref string) (TicketDeleteResult, error) {
	r, err := parseTicketRef(st, ref)
	if err != nil {
		return TicketDeleteResult{}, err
	}
	l, runs, err := lockTicket(ctx, st, getenv, r)
	if err != nil {
		return TicketDeleteResult{}, err
	}
	defer l.Release()

	t, err := st.ReadTicket(r.Project, r.ID)
	if err != nil {
		return TicketDeleteResult{}, ticketStoreError(err)
	}
	res := TicketDeleteResult{Project: r.Project, TicketID: r.ID, Deleted: true, Idempotent: t.Deleted}
	if t.Deleted {
		return res, nil
	}
	if active := activeRun(runs); active != nil {
		return TicketDeleteResult{}, activeRunError(CodeTicketHasActiveRun, r, active)
	}
	t.Deleted = true
	if err := st.WriteTicket(r.Project, t); err != nil {
		return TicketDeleteResult{}, Errorf(CodeIO, "write ticket: %v", err)
	}
	return res, nil
}

// parseTicketRef parses a qualified <project>/<ticket-id> and checks that the
// project is registered.
func parseTicketRef(st *store.Store, ref string) (ids.Ref, error) {
	r, err := ids.ParseTicketRef(ref)
	if err != nil {
		return ids.Ref{}, Errorf(CodeUsage, "%v", err)
	}
	if _, err := lookupProject(st, r.Project); err != nil {
		return ids.Ref{}, err
	}
	return r, nil
}

// lookupProject returns a registered project or a not_found error.
func lookupProject(st *store.Store, name string) (store.Project, error) {
	c, err := st.LoadConfig()
	if errors.Is(err, store.ErrNoConfig) {
		return store.Project{}, Errorf(CodeNotFound, "project %q is not registered (no projects yet; run gm init)", name)
	}
	if err != nil {
		return store.Project{}, configError(err)
	}
	p, ok := c.Projects[name]
	if !ok {
		return store.Project{}, Errorf(CodeNotFound, "project %q is not registered", name)
	}
	return p, nil
}

func actorRequired(actor string) error {
	if actor == "" {
		return Errorf(CodeActorRequired, "an actor is required: pass --actor <name> or set GM_ACTOR")
	}
	return Errorf(CodeActorRequired, "invalid actor %q: must match ^[A-Za-z0-9._-]{1,64}$", actor)
}

func ticketStoreError(err error) error {
	if errors.Is(err, store.ErrTicketNotFound) {
		return Errorf(CodeNotFound, "%v", err)
	}
	var tErr *store.TicketError
	if errors.As(err, &tErr) {
		return Errorf(CodeValidation, "%v", tErr)
	}
	return Errorf(CodeIO, "%v", err)
}
