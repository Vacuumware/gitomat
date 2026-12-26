package app

import (
	"context"
	"errors"
	"path"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/vacuumware/gitomat/internal/gitx"
	"github.com/vacuumware/gitomat/internal/ids"
	"github.com/vacuumware/gitomat/internal/runstate"
	"github.com/vacuumware/gitomat/internal/store"
)

// Ticket is the shared read model of a ticket for the CLI and web adapters
// (spec §6.1). Milestone appears in JSON only when set, and Deleted only for
// soft-deleted tickets.
type Ticket struct {
	Project   string    `json:"project"`
	TicketID  string    `json:"ticket_id"`
	Title     string    `json:"title"`
	Workflow  string    `json:"workflow"`
	CreatedAt time.Time `json:"created_at"`
	CreatedBy string    `json:"created_by"`
	Milestone string    `json:"milestone,omitempty"`
	Body      string    `json:"body"`
	Deleted   bool      `json:"deleted,omitempty"`
}

// Handle is the short display form of the ticket's qualified ID.
func (t Ticket) Handle() string { return ids.Ref{Project: t.Project, ID: t.TicketID}.Handle() }

func ticketView(project string, t store.Ticket) Ticket {
	return Ticket{
		Project: project, TicketID: t.ID, Title: t.Title, Workflow: t.Workflow,
		CreatedAt: t.CreatedAt.UTC(), CreatedBy: t.CreatedBy, Milestone: t.Milestone, Body: t.Body, Deleted: t.Deleted,
	}
}

// TicketNewRequest creates a ticket. Empty Workflow means the project's
// default_workflow, and empty Milestone means none.
type TicketNewRequest struct {
	Project   string
	Title     string
	Body      string
	Workflow  string
	Milestone string
	Actor     string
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
	if req.Milestone != "" {
		if err := store.CheckMilestone(req.Milestone); err != nil {
			return Ticket{}, Errorf(CodeValidation, "%v", err)
		}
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
		Milestone: req.Milestone,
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
	sha, err := branchTip(ctx, repo, name, p)
	if err != nil {
		return err
	}
	refs, err := listWorkflows(ctx, repo, sha)
	if err != nil {
		return err
	}
	valid := make([]string, 0, len(refs))
	for _, w := range refs {
		if w.Name == workflow {
			return nil
		}
		valid = append(valid, w.Name)
	}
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

// WorkflowRef names a workflow file committed in a project's repo.
type WorkflowRef struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

// listWorkflows returns the validly named workflows in the tree of rev,
// sorted by name.
func listWorkflows(ctx context.Context, repo, rev string) ([]WorkflowRef, error) {
	files, err := gitx.WorkflowFiles(ctx, repo, rev)
	if err != nil {
		return nil, Errorf(CodeIO, "list workflows: %v", err)
	}
	refs := []WorkflowRef{}
	for _, f := range files {
		if name := strings.TrimSuffix(path.Base(f), ".md"); ids.ValidWorkflow(name) {
			refs = append(refs, WorkflowRef{Name: name, Path: f})
		}
	}
	sort.Slice(refs, func(i, j int) bool { return refs[i].Name < refs[j].Name })
	return refs, nil
}

// TicketDetail is a ticket with everything derived from its runs, highest run
// number first. UpdatedAt is the last event of any readable run, or else when
// the ticket was created. OpenRuns lists the runs that keep the ticket open,
// including unreadable ones, which have no RunSummary. Progress is the step
// progress of the latest run, or nil if there is no run or the latest one
// cannot be read. Problems lists what could not be read. CurrentMilestone is
// the current_milestone of the ticket's project; only TicketShow sets it, for
// the ticket page, and it is not part of the JSON.
type TicketDetail struct {
	Ticket
	Phase            string       `json:"phase"`
	UpdatedAt        time.Time    `json:"updated_at"`
	Runs             []RunSummary `json:"runs"`
	OpenRuns         []string     `json:"open_runs"`
	Progress         *RunProgress `json:"progress,omitempty"`
	Problems         []string     `json:"problems,omitempty"`
	CurrentMilestone string       `json:"-"`
}

// RunProgress is where each step of a run stands, in workflow order.
type RunProgress struct {
	RunID string                  `json:"run_id"`
	Steps []runstate.StepProgress `json:"steps"`
}

// progress derives the step progress of the run from its events and the steps
// of its frozen workflow. Without a valid snapshot the steps come from the
// events alone. The result is the caller's own copy.
func (r *run) progress() *RunProgress {
	d := r.derivedFields()
	d.progressOnce.Do(func() {
		var steps []string
		if wf, _ := r.st.FrozenWorkflow(r.project, r.id, r.events); wf != nil {
			for _, s := range wf.Steps {
				steps = append(steps, s.Name)
			}
		}
		d.progress = RunProgress{RunID: r.id, Steps: runstate.Progress(r.events, steps)}
	})
	return &RunProgress{RunID: d.progress.RunID, Steps: slices.Clone(d.progress.Steps)}
}

// loadTicket builds a ticket from its file and its runs, given in ascending
// order. A ticket file that cannot be read is a problem of the ticket, whose ID
// then serves as its title. Without a file and runs, the ticket does not exist.
func loadTicket(st *store.Store, ref ids.Ref, runs []runView) (TicketDetail, error) {
	d := TicketDetail{Runs: []RunSummary{}, OpenRuns: []string{}}
	t, err := st.ReadTicket(ref.Project, ref.ID)
	switch {
	case err == nil:
		d.Ticket = ticketView(ref.Project, t)
	case errors.Is(err, store.ErrTicketNotFound) && len(runs) == 0:
		return TicketDetail{}, ticketStoreError(err)
	default:
		d.Ticket = Ticket{Project: ref.Project, TicketID: ref.ID, Title: ref.ID}
		d.Problems = append(d.Problems, err.Error())
	}

	var states []runstate.State
	var latest time.Time
	for _, r := range slices.Backward(runs) {
		states = append(states, r.state)
		if !r.state.Settled() {
			d.OpenRuns = append(d.OpenRuns, r.id)
		}
		if r.updatedAt.After(latest) {
			latest = r.updatedAt
		}
		if r.err != nil {
			d.Problems = append(d.Problems, r.err.Error())
		} else {
			d.Runs = append(d.Runs, r.summary)
		}
	}
	if len(runs) > 0 {
		if newest := runs[len(runs)-1]; newest.err == nil && newest.run != nil {
			d.Progress = newest.run.progress()
		}
	}
	d.Phase = runstate.Phase(states)
	d.UpdatedAt = d.CreatedAt
	if !latest.IsZero() {
		d.UpdatedAt = latest.UTC()
	}
	return d, nil
}

// TicketProject is a project whose tickets are listed. FailedWorktrees counts
// all its runs, including those of deleted tickets.
type TicketProject struct {
	Project          string   `json:"project"`
	Branch           string   `json:"branch"`
	BranchSHA        string   `json:"branch_sha"`
	CurrentMilestone string   `json:"current_milestone,omitempty"`
	FailedWorktrees  int      `json:"failed_worktrees"`
	Problems         []string `json:"problems,omitempty"`
}

// TicketListResult is the payload of `gm ticket list`.
type TicketListResult struct {
	Projects []TicketProject `json:"projects"`
	Tickets  []TicketDetail  `json:"tickets"`
}

// TicketList returns the non-deleted tickets of one project, or of every
// registered project in name order when project is empty. A non-nil milestone
// keeps only the tickets with exactly that milestone, or those without one if
// it is empty; it filters tickets only, never projects or their problems.
func TicketList(ctx context.Context, st *store.Store, getenv func(string) string, project string, milestone *string) (TicketListResult, error) {
	if milestone != nil && *milestone != "" {
		if err := store.CheckMilestone(*milestone); err != nil {
			return TicketListResult{}, Errorf(CodeValidation, "%v", err)
		}
	}
	names, err := projectNames(st, project)
	if err != nil {
		return TicketListResult{}, err
	}
	res := TicketListResult{Projects: []TicketProject{}, Tickets: []TicketDetail{}}
	for _, name := range names {
		v, err := loadProject(ctx, st, getenv, name, "")
		if err != nil {
			return TicketListResult{}, err
		}
		res.Projects = append(res.Projects, ticketProject(name, v))
		tickets, err := loadTickets(st, name, v.runs)
		if err != nil {
			return TicketListResult{}, err
		}
		for _, t := range tickets {
			if milestone == nil || t.Milestone == *milestone {
				res.Tickets = append(res.Tickets, t)
			}
		}
	}
	return res, nil
}

func ticketProject(name string, v projectView) TicketProject {
	p := TicketProject{
		Project: name, Branch: v.branch, BranchSHA: v.branchSHA,
		CurrentMilestone: v.currentMilestone, FailedWorktrees: v.failedWorktrees(),
	}
	if v.branchErr != nil {
		p.Problems = append(p.Problems, v.branchErr.Error())
	}
	return p
}

// loadTickets returns the non-deleted tickets of a project in ascending order,
// including those that are only known from their runs.
func loadTickets(st *store.Store, project string, runs []runView) ([]TicketDetail, error) {
	ticketIDs, err := st.ListTicketIDs(project)
	if err != nil {
		return nil, Errorf(CodeIO, "%v", err)
	}
	byTicket := map[string][]runView{}
	for _, r := range runs {
		id := store.TicketOfRun(r.id)
		byTicket[id] = append(byTicket[id], r)
		ticketIDs = append(ticketIDs, id)
	}
	slices.SortFunc(ticketIDs, ids.CompareTickets)

	var tickets []TicketDetail
	for _, id := range slices.Compact(ticketIDs) {
		t, err := loadTicket(st, ids.Ref{Project: project, ID: id}, byTicket[id])
		if hasCode(err, CodeNotFound) {
			// The file was removed after it was listed.
			continue
		}
		if err != nil {
			return nil, err
		}
		if !t.Deleted {
			tickets = append(tickets, t)
		}
	}
	return tickets, nil
}

// TicketShow returns one ticket, including a soft-deleted one.
func TicketShow(ctx context.Context, st *store.Store, getenv func(string) string, ref string) (TicketDetail, error) {
	r, err := parseTicketRef(st, ref)
	if err != nil {
		return TicketDetail{}, err
	}
	v, err := loadProject(ctx, st, getenv, r.Project, r.ID)
	if err != nil {
		return TicketDetail{}, err
	}
	t, err := loadTicket(st, r, v.runs)
	if err != nil {
		return TicketDetail{}, err
	}
	t.CurrentMilestone = v.currentMilestone
	if v.branchErr != nil {
		t.Problems = append(t.Problems, v.branchErr.Error())
	}
	return t, nil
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

// TicketEditResult is the payload of `gm ticket edit`. Milestone is "" when
// the ticket has none.
type TicketEditResult struct {
	Project    string `json:"project"`
	TicketID   string `json:"ticket_id"`
	Milestone  string `json:"milestone"`
	Idempotent bool   `json:"idempotent"`
}

// TicketEdit sets a ticket's milestone, or clears it when milestone is empty,
// by rewriting its frontmatter atomically under project.lock. Runs freeze a
// copy of the ticket when queued, so busy runs neither block an edit nor see
// it. Setting the milestone the ticket already has succeeds as idempotent
// without writing. It touches no Git refs, worktrees, or runs.
func TicketEdit(ctx context.Context, st *store.Store, getenv func(string) string, ref, milestone, actor string) (TicketEditResult, error) {
	if !ids.ValidActor(actor) {
		return TicketEditResult{}, actorRequired(actor)
	}
	if milestone != "" {
		if err := store.CheckMilestone(milestone); err != nil {
			return TicketEditResult{}, Errorf(CodeValidation, "%v", err)
		}
	}
	r, err := parseTicketRef(st, ref)
	if err != nil {
		return TicketEditResult{}, err
	}
	l, err := st.LockProject(r.Project)
	if err != nil {
		return TicketEditResult{}, Errorf(CodeIO, "%v", err)
	}
	defer l.Release()

	t, err := st.ReadTicket(r.Project, r.ID)
	if err != nil {
		return TicketEditResult{}, ticketStoreError(err)
	}
	if t.Deleted {
		return TicketEditResult{}, Errorf(CodeTicketDeleted, "%s is deleted", r.Handle())
	}
	res := TicketEditResult{Project: r.Project, TicketID: r.ID, Milestone: milestone, Idempotent: t.Milestone == milestone}
	if res.Idempotent {
		return res, nil
	}
	t.Milestone = milestone
	if err := st.WriteTicket(r.Project, t); err != nil {
		return TicketEditResult{}, Errorf(CodeIO, "write ticket: %v", err)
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
