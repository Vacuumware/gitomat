package app

import (
	"context"
	"errors"
	"os"
	"slices"

	"github.com/vacuumware/gitomat/internal/gate"
	"github.com/vacuumware/gitomat/internal/gitx"
	"github.com/vacuumware/gitomat/internal/ids"
	"github.com/vacuumware/gitomat/internal/runstate"
	"github.com/vacuumware/gitomat/internal/store"
	"github.com/vacuumware/gitomat/internal/workflow"
)

// run is a run loaded from its event log. queued is its run_queued event.
type run struct {
	st      *store.Store
	project string
	id      string
	events  []runstate.Event
	state   runstate.State
}

func (r *run) queued() runstate.Event { return r.events[0] }
func (r *run) ticketID() string       { return store.TicketOfRun(r.id) }
func (r *run) handle() string         { return runHandle(r.project, r.id) }

func runHandle(project, runID string) string {
	return ids.Ref{Project: project, ID: runID}.Handle()
}

// loadRun replays a run's log. It returns nil for a run directory without a
// run_queued event, which every reader ignores.
func loadRun(st *store.Store, project, runID string) (*run, error) {
	events, err := st.ReadEvents(project, runID)
	if err != nil {
		return nil, runLogError(err)
	}
	if len(events) == 0 {
		return nil, nil
	}
	state, err := st.ReplayEvents(project, runID, events)
	if err != nil {
		return nil, runLogError(err)
	}
	return &run{st: st, project: project, id: runID, events: events, state: state}, nil
}

// append writes one event for the run, advances its state, and notifies the
// operator if the status changed. The caller holds the run's run.lock.
func (r *run) append(e runstate.Event) error {
	e.Project, e.TicketID, e.RunID = r.project, r.ticketID(), r.id
	e, state, err := r.st.AppendEvent(r.project, r.id, e)
	if err != nil {
		return runLogError(err)
	}
	changed := state.Status != r.state.Status
	r.events, r.state = append(r.events, e), state
	if changed {
		r.notify(e)
	}
	return nil
}

// frozenTicket reads the ticket snapshot the run was queued with.
func (r *run) frozenTicket() (store.Ticket, error) {
	path := r.st.TicketSnapshotPath(r.project, r.id)
	data, err := os.ReadFile(path)
	if err != nil {
		return store.Ticket{}, Errorf(CodeIO, "%v", err)
	}
	// The snapshot is always named ticket.md, but tickets are validated
	// against a file name that carries their ID.
	ticket, err := store.DecodeTicket(r.ticketID()+".md", data)
	if err != nil {
		return store.Ticket{}, Errorf(CodeValidation, "%s: %v", path, err)
	}
	return ticket, nil
}

func runLogError(err error) error {
	if errors.Is(err, store.ErrCorruptLog) {
		return Errorf(CodeCorruptLog, "%v", err)
	}
	return Errorf(CodeIO, "%v", err)
}

// activeRun returns the run occupying the ticket, if any.
func activeRun(runs []*run) *run {
	for _, r := range runs {
		if r.state.Busy() {
			return r
		}
	}
	return nil
}

func activeRunError(code string, ticket ids.Ref, active *run) error {
	return &Error{
		Code:    code,
		Message: ticket.Handle() + " has an active run " + active.handle() + " (" + active.state.Status + ")",
		Detail:  map[string]any{"run_id": active.id, "state": active.state.Status},
	}
}

// lockTicket acquires project.lock, reconciles the project, and returns the
// ticket's runs. A run of this ticket that cannot be read or repaired is an
// error; problems of unrelated tickets are left to the daemon, which reports
// them. A landing that stays pending is a valid state, not an error.
func lockTicket(ctx context.Context, st *store.Store, getenv func(string) string, ticket ids.Ref) (*store.Lock, []*run, error) {
	l, err := st.LockProject(ticket.Project)
	if err != nil {
		return nil, nil, Errorf(CodeIO, "%v", err)
	}
	all, problems := reconcile(ctx, st, getenv, ticket.Project, cliReconcile(st))
	for _, p := range problems {
		if !hasCode(p.err, CodeLandPending) && (p.runID == "" || store.TicketOfRun(p.runID) == ticket.ID) {
			l.Release()
			return nil, nil, p.err
		}
	}
	var runs []*run
	for _, r := range all {
		if r.ticketID() == ticket.ID {
			runs = append(runs, r)
		}
	}
	return l, runs, nil
}

// RunNewResult is the payload of `gm run new`.
type RunNewResult struct {
	Project  string `json:"project"`
	TicketID string `json:"ticket_id"`
	RunID    string `json:"run_id"`
	State    string `json:"state"`
}

// RunNew queues a fresh run of a ticket: under project.lock it freezes the
// target branch tip as base, the ticket, and the workflow read from the base
// tree, creates the archived ref, and appends run_queued (spec §4.1, §6).
func RunNew(ctx context.Context, st *store.Store, getenv func(string) string, ref, actor string) (RunNewResult, error) {
	if !ids.ValidActor(actor) {
		return RunNewResult{}, actorRequired(actor)
	}
	ticketRef, err := parseTicketRef(st, ref)
	if err != nil {
		return RunNewResult{}, err
	}
	p, repo, err := projectRepo(st, getenv, ticketRef.Project)
	if err != nil {
		return RunNewResult{}, err
	}
	l, runs, err := lockTicket(ctx, st, getenv, ticketRef)
	if err != nil {
		return RunNewResult{}, err
	}
	defer l.Release()

	ticket, err := st.ReadTicket(ticketRef.Project, ticketRef.ID)
	if err != nil {
		return RunNewResult{}, ticketStoreError(err)
	}
	if ticket.Deleted {
		return RunNewResult{}, Errorf(CodeTicketDeleted, "%s is deleted", ticketRef.Handle())
	}
	if active := activeRun(runs); active != nil {
		return RunNewResult{}, activeRunError(CodeTicketBusy, ticketRef, active)
	}
	ticketData, err := os.ReadFile(st.TicketPath(ticketRef.Project, ticketRef.ID))
	if err != nil {
		return RunNewResult{}, Errorf(CodeIO, "%v", err)
	}
	base, err := branchTip(ctx, repo, ticketRef.Project, p)
	if err != nil {
		return RunNewResult{}, err
	}
	workflowPath := store.WorkflowsDir + "/" + ticket.Workflow + ".md"
	workflowData, err := gitx.ShowFile(ctx, repo, base, workflowPath)
	if errors.Is(err, gitx.ErrPathNotFound) {
		return RunNewResult{}, Errorf(CodeNotFound, "%s is not committed on branch %s", workflowPath, p.Branch)
	}
	if err != nil {
		return RunNewResult{}, Errorf(CodeIO, "%v", err)
	}
	wf, err := workflow.Parse(workflowPath, workflowData)
	if err != nil {
		return RunNewResult{}, Errorf(CodeValidation, "%v", err)
	}

	r, err := queueRun(ctx, st, repo, ticketRef, runSource{
		ticket: ticketData, workflow: workflowData,
		start: func(string) (string, error) { return base, nil },
	}, runstate.Event{
		Actor: actor, BaseSHA: base,
		Detail: map[string]any{"workflow": wf.Name},
	})
	if err != nil {
		return RunNewResult{}, err
	}
	return RunNewResult{Project: r.project, TicketID: ticketRef.ID, RunID: r.id, State: r.state.Status}, nil
}

// runSource is what a new run is created from: its frozen ticket and
// workflow, and the commit it starts at, which may depend on the run ID.
type runSource struct {
	ticket, workflow []byte
	start            func(runID string) (string, error)
}

// queueRun creates a run and appends its run_queued event, which is the
// commit point: until then every reader ignores the run directory. The caller
// holds project.lock.
func queueRun(ctx context.Context, st *store.Store, repo string, ticket ids.Ref, src runSource, queued runstate.Event) (*run, error) {
	runID, start, err := reserveRun(ctx, st, repo, ticket, src)
	if err != nil {
		return nil, Errorf(CodeIO, "create run: %v", err)
	}
	r := &run{st: st, project: ticket.Project, id: runID}
	queued.Event, queued.HeadSHA = runstate.RunQueued, start
	if err := withRunLock(r, func() error { return r.append(queued) }); err != nil {
		return nil, err
	}
	return r, nil
}

// reserveRun allocates the next run ID, writes the frozen snapshots, and
// creates the archived ref at the run's start commit, which it also returns.
// An ID whose archived ref already exists (refs outlive a lost or replaced
// state directory) stays reserved and the next one is tried. The caller holds
// project.lock.
func reserveRun(ctx context.Context, st *store.Store, repo string, ticket ids.Ref, src runSource) (runID, start string, err error) {
	for {
		if runID, err = st.NextRunID(ticket.Project, ticket.ID); err != nil {
			return "", "", err
		}
		if start, err = src.start(runID); err != nil {
			return "", "", err
		}
		if err := st.CreateRunDir(ticket.Project, runID); err != nil {
			return "", "", err
		}
		if err := store.WriteFileAtomic(st.TicketSnapshotPath(ticket.Project, runID), src.ticket, 0o644); err != nil {
			return "", "", err
		}
		if err := store.WriteFileAtomic(st.WorkflowSnapshotPath(ticket.Project, runID), src.workflow, 0o644); err != nil {
			return "", "", err
		}
		err = gitx.CreateRef(ctx, repo, gitx.ArchivedRef(runID), start, "gm queue "+runID)
		if !errors.Is(err, gitx.ErrRefExists) {
			return runID, start, err
		}
	}
}

// lockRun acquires project.lock, reconciles the project, and acquires the
// run.lock of the run ref names. The caller must call the returned release
// function.
func lockRun(ctx context.Context, st *store.Store, getenv func(string) string, ref string) (*run, func(), error) {
	runRef, err := parseRunRef(st, ref)
	if err != nil {
		return nil, nil, err
	}
	pl, runs, err := lockTicket(ctx, st, getenv, ids.Ref{Project: runRef.Project, ID: store.TicketOfRun(runRef.ID)})
	if err != nil {
		return nil, nil, err
	}
	i := slices.IndexFunc(runs, func(r *run) bool { return r.id == runRef.ID })
	if i < 0 {
		pl.Release()
		return nil, nil, runNotFound(runRef)
	}
	rl, err := st.LockRun(runRef.Project, runRef.ID)
	if err != nil {
		pl.Release()
		return nil, nil, Errorf(CodeIO, "%v", err)
	}
	return runs[i], func() {
		rl.Release()
		pl.Release()
	}, nil
}

// parseRunRef parses a qualified <project>/<run-id> and checks that the
// project is registered.
func parseRunRef(st *store.Store, ref string) (ids.Ref, error) {
	r, err := ids.ParseRunRef(ref)
	if err != nil {
		return ids.Ref{}, Errorf(CodeUsage, "%v", err)
	}
	if _, err := lookupProject(st, r.Project); err != nil {
		return ids.Ref{}, err
	}
	return r, nil
}

func runNotFound(ref ids.Ref) error {
	return Errorf(CodeNotFound, "run %s not found", ref.Handle())
}

// RunStopResult is the payload of `gm run stop`.
type RunStopResult struct {
	RunID      string `json:"run_id"`
	State      string `json:"state"`
	Idempotent bool   `json:"idempotent"`
}

// RunStop cancels a queued, running, or waiting run by appending run_stopped.
// The daemon notices the event, kills a running step's process group, and
// then removes the worktree.
func RunStop(ctx context.Context, st *store.Store, getenv func(string) string, ref, actor string) (RunStopResult, error) {
	if !ids.ValidActor(actor) {
		return RunStopResult{}, actorRequired(actor)
	}
	r, release, err := lockRun(ctx, st, getenv, ref)
	if err != nil {
		return RunStopResult{}, err
	}
	defer release()
	if r.legacy() {
		return RunStopResult{}, decisionError(CodeInvalidState, gate.Stop, r)
	}
	decision := gate.Check(r.state, gate.Request{Action: gate.Stop})
	if decision.Code != "" {
		return RunStopResult{}, decisionError(decision.Code, gate.Stop, r)
	}
	res := RunStopResult{RunID: r.id, State: r.state.Status, Idempotent: decision.Idempotent}
	if decision.Idempotent {
		return res, nil
	}
	mayHaveChild := r.state.Executing() && daemonAlive(st)
	if err := r.append(runstate.Event{Event: runstate.RunStopped, Actor: actor, Reason: runstate.Stopped}); err != nil {
		return RunStopResult{}, err
	}
	if !mayHaveChild {
		// The stop is already recorded; reconciliation retries a failed removal.
		_ = RemoveRunWorktree(ctx, st, getenv, r.project, r.id)
	}
	res.State = r.state.Status
	return res, nil
}

func (r *run) describeState() string {
	if child := r.state.SupersededBy; child != "" {
		return "superseded by " + runHandle(r.project, child)
	}
	return r.state.Status
}

func (r *run) legacy() bool { return r.state.Legacy }

func ExplainWorkflow(ctx context.Context, st *store.Store, project, workflowName string) (workflow.Plan, error) {
	if !ids.ValidProject(project) || !ids.ValidWorkflow(workflowName) {
		return workflow.Plan{}, Errorf(CodeUsage, "invalid project or workflow")
	}
	p, repo, err := projectRepo(st, st.Getenv, project)
	if err != nil {
		return workflow.Plan{}, err
	}
	tip, err := branchTip(ctx, repo, project, p)
	if err != nil {
		return workflow.Plan{}, err
	}
	path := store.WorkflowsDir + "/" + workflowName + ".md"
	data, err := gitx.ShowFile(ctx, repo, tip, path)
	if err != nil {
		return workflow.Plan{}, Errorf(CodeNotFound, "%v", err)
	}
	wf, err := workflow.Parse(path, data)
	if err != nil {
		return workflow.Plan{}, Errorf(CodeValidation, "%v", err)
	}
	_, settings, err := LoadSettings(st, st.Getenv)
	if err != nil {
		return workflow.Plan{}, err
	}
	return wf.Explain(defaults(settings)), nil
}
