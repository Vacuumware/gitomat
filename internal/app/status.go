package app

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/vacuumware/gitomat/internal/gitx"
	"github.com/vacuumware/gitomat/internal/ids"
	"github.com/vacuumware/gitomat/internal/runstate"
	"github.com/vacuumware/gitomat/internal/store"
	"github.com/vacuumware/gitomat/internal/verdict"
)

// The status functions are read-only: they take no locks and repair nothing.

// RunSummary is the state of a run as listed per project. Reason and Message
// say why a run failed or was cancelled. UpdatedAt is the last change of its
// status or stage. WorktreePath is set while the worktree exists.
type RunSummary struct {
	Project         string    `json:"project"`
	TicketID        string    `json:"ticket_id"`
	RunID           string    `json:"run_id"`
	ParentRunID     string    `json:"parent_run_id,omitempty"`
	ParentKind      string    `json:"parent_kind,omitempty"`
	State           string    `json:"state"`
	Reason          string    `json:"reason,omitempty"`
	Message         string    `json:"message,omitempty"`
	SupersededBy    string    `json:"superseded_by,omitempty"`
	Step            string    `json:"step,omitempty"`
	Workflow        string    `json:"workflow"`
	QueuedAt        time.Time `json:"queued_at"`
	UpdatedAt       time.Time `json:"updated_at"`
	BaseSHA         string    `json:"base_sha"`
	HeadSHA         string    `json:"head_sha"`
	MergedSHA       string    `json:"merged_sha,omitempty"`
	Stale           bool      `json:"stale"`
	WorktreePresent bool      `json:"worktree_present"`
	WorktreePath    string    `json:"worktree_path,omitempty"`
}

// Handle is the short display form of the run's qualified ID.
func (s RunSummary) Handle() string { return runHandle(s.Project, s.RunID) }

// Label is the state as shown to people. It tells a run replaced by a child
// from one that somebody stopped, which are both cancelled.
func (s RunSummary) Label() string {
	if s.State == runstate.Cancelled && s.Reason == runstate.Superseded {
		return runstate.Superseded
	}
	return s.State
}

// Lineage says which run of the same ticket this one continues and why, such as
// "← 002 (revise)". It is "" for a run without a parent.
func (s RunSummary) Lineage() string {
	if s.ParentRunID == "" {
		return ""
	}
	text := "← " + ids.RunNumber(s.ParentRunID)
	if s.ParentKind != "" {
		text += " (" + s.ParentKind + ")"
	}
	return text
}

// Replacement names the run that superseded this one, such as "→ 003", or is "".
func (s RunSummary) Replacement() string {
	if s.SupersededBy == "" {
		return ""
	}
	return "→ " + ids.RunNumber(s.SupersededBy)
}

// CurrentStep is the step the run is working on, or "" unless it is executing.
func (s RunSummary) CurrentStep() string {
	if (runstate.State{Status: s.State}).Executing() {
		return s.Step
	}
	return ""
}

// ProjectStatus is one project of `gm status`. Problems lists what could not
// be read, such as a corrupt run log, so one broken run or repo does not hide
// everything else.
type ProjectStatus struct {
	Project         string        `json:"project"`
	RepoPath        string        `json:"repo_path"`
	Branch          string        `json:"branch"`
	BranchSHA       string        `json:"branch_sha"`
	Workflows       []WorkflowRef `json:"workflows"`
	FailedWorktrees int           `json:"failed_worktrees"`
	Runs            []RunSummary  `json:"runs"`
	Problems        []string      `json:"problems,omitempty"`
}

// StatusResult is the payload of `gm status [<project>]`.
type StatusResult struct {
	Projects []ProjectStatus `json:"projects"`
	Overall  Overall         `json:"overall"`
	Daemon   DaemonStatus    `json:"daemon"`
}

// DaemonStatus says whether a gm up holds daemon.lock and whether it is
// draining. ExecutingRuns counts the working and validating runs of every
// registered project while it drains, whatever the projects in scope, and is
// 0 otherwise.
type DaemonStatus struct {
	Running       bool `json:"running"`
	Draining      bool `json:"draining"`
	ExecutingRuns int  `json:"executing_runs"`
}

// daemonStatus reads the daemon's liveness and drain marker. While a daemon
// lives, every executing run on disk is one of its executing runs, because
// its startup reconciliation ended any left over from an earlier process.
func daemonStatus(c *RunCache, st *store.Store) DaemonStatus {
	var s DaemonStatus
	// Without its lock file no daemon has ever run here; checking first keeps
	// TryLock from creating the state directory.
	if _, err := os.Stat(st.DaemonLockPath()); err != nil {
		return s
	}
	if s.Running = daemonAlive(st); !s.Running {
		return s
	}
	if _, err := os.Stat(st.DaemonDrainPath()); err != nil {
		return s
	}
	s.Draining = true
	s.ExecutingRuns = executingRuns(c, st)
	return s
}

// executingRuns counts the working and validating runs of every registered
// project. What cannot be read is not counted; Status reports it as a
// problem of its project.
func executingRuns(c *RunCache, st *store.Store) int {
	names, err := projectNames(st, "")
	if err != nil {
		return 0
	}
	n := 0
	for _, name := range names {
		runIDs, err := st.ListRunIDs(name)
		if err != nil {
			continue
		}
		for _, id := range runIDs {
			if r, err := c.load(st, name, id); err == nil && r != nil && r.state.Executing() {
				n++
			}
		}
	}
	return n
}

// Overall sums up every run of the projects in scope, including finished runs
// that the listing leaves out, together with their problems and the daemon
// state, so a status lamp needs no rules of its own. Error marks a system or
// runner fault; only runs set NeedsAttention.
type Overall struct {
	Running        bool `json:"running"`
	NeedsAttention bool `json:"needs_attention"`
	Error          bool `json:"error"`
}

// add folds one run into o. A run that could not be read is in an unknown
// state, so it needs attention and is an error.
func (o *Overall) add(r runView) {
	if r.err != nil {
		o.NeedsAttention = true
		o.Error = true
		return
	}
	busy := lampBusy(r.summary.State)
	o.Running = o.Running || busy
	o.NeedsAttention = o.NeedsAttention || (!busy && !lampSettled(r.summary))
	o.Error = o.Error || r.summary.State == runstate.Error
}

// addFaults marks o as an error if a project has problems or no daemon runs.
// A draining daemon still runs.
func (o *Overall) addFaults(projects []ProjectStatus, d DaemonStatus) {
	o.Error = o.Error || !d.Running || slices.ContainsFunc(projects, func(p ProjectStatus) bool { return len(p.Problems) > 0 })
}

// addProject folds every run of a loaded project into o, and its branch if it
// cannot be read. Of the problems ProjectStatus lists, this leaves out only a
// failure to list the workflows of a readable branch tip, which takes a
// broken repo, so the lamp needs no git ls-tree.
func (o *Overall) addProject(p projectView) {
	for _, r := range p.runs {
		o.add(r)
	}
	o.Error = o.Error || p.branchErr != nil
}

// unreadable is the Overall of something that could not be read at all.
var unreadable = Overall{NeedsAttention: true, Error: true}

// lampBusy and lampSettled are the status lamp rules. They judge a run by its
// listed fields, so a client reading those fields comes to the same result.
func lampBusy(state string) bool {
	switch state {
	case runstate.Waiting, runstate.Working, runstate.Validating, runstate.Merging:
		return true
	}
	return false
}

// A run is settled when nobody has to decide anything about it: it is merged,
// cancelled, or superseded, or it passed without changes and is not stale. A
// failed run needs attention until somebody revises or cancels it, and a run in
// state error until somebody resumes, revises, or cancels it.
func lampSettled(s RunSummary) bool {
	switch s.State {
	case runstate.Merged, runstate.Cancelled, runstate.Superseded:
		return true
	case runstate.Passed, runstate.Unvalidated:
		return s.HeadSHA == s.BaseSHA && !s.Stale
	}
	return false
}

// Status reports one project, or every registered project in name order when
// project is empty, with its active runs, newest first. all includes finished
// runs; Overall covers every run either way.
func Status(ctx context.Context, st *store.Store, getenv func(string) string, project string, all bool) (StatusResult, error) {
	names, err := projectNames(st, project)
	if err != nil {
		return StatusResult{}, err
	}
	if project == "" {
		runCacheOf(ctx).retainProjects(names)
	}
	res := StatusResult{Projects: []ProjectStatus{}}
	for _, name := range names {
		p, err := projectStatus(ctx, st, getenv, name, all, &res.Overall)
		if err != nil {
			return StatusResult{}, err
		}
		res.Projects = append(res.Projects, p)
	}
	res.Daemon = daemonStatus(runCacheOf(ctx), st)
	res.Overall.addFaults(res.Projects, res.Daemon)
	return res, nil
}

func projectStatus(ctx context.Context, st *store.Store, getenv func(string) string, name string, all bool, overall *Overall) (ProjectStatus, error) {
	p, err := loadProject(ctx, st, getenv, name, "")
	if err != nil {
		return ProjectStatus{}, err
	}
	return projectStatusOf(ctx, name, p, all, overall), nil
}

// projectStatusOf reports a loaded project and folds its runs into overall.
func projectStatusOf(ctx context.Context, name string, p projectView, all bool, overall *Overall) ProjectStatus {
	res := ProjectStatus{
		Project: name, RepoPath: p.repo, Branch: p.branch, BranchSHA: p.branchSHA,
		Workflows: []WorkflowRef{}, FailedWorktrees: p.failedWorktrees(), Runs: []RunSummary{},
	}
	problem := func(err error) { res.Problems = append(res.Problems, err.Error()) }

	if p.branchErr != nil {
		problem(p.branchErr)
	} else if refs, err := listWorkflows(ctx, p.repo, p.branchSHA); err != nil {
		problem(err)
	} else {
		res.Workflows = refs
	}
	for _, r := range p.runs {
		overall.add(r)
		if r.err != nil {
			problem(r.err)
		} else if all || !r.state.Final() {
			res.Runs = append(res.Runs, r.summary)
		}
	}
	slices.SortStableFunc(res.Runs, func(a, b RunSummary) int { return b.QueuedAt.Compare(a.QueuedAt) })
	return res
}

// projectView is what the status and ticket reads share: a project's target
// branch and its runs in ascending order. branchSHA is "" if branchErr is set.
type projectView struct {
	repo, branch, branchSHA string
	currentMilestone        string
	branchErr               error
	runs                    []runView
}

// runView is a run as far as it could be read. If err is set, there is no
// summary, and state is the zero State unless the log itself was readable.
// run is nil if the log could not be read.
type runView struct {
	id        string
	state     runstate.State
	updatedAt time.Time
	summary   RunSummary
	err       error
	run       *run
}

// loadProject reads a project with the runs of one ticket, or with all its runs
// if ticketID is empty.
func loadProject(ctx context.Context, st *store.Store, getenv func(string) string, name, ticketID string) (projectView, error) {
	p, repo, err := projectRepo(st, getenv, name)
	if err != nil {
		return projectView{}, err
	}
	v := projectView{repo: repo, branch: p.Branch, currentMilestone: p.CurrentMilestone}
	v.branchSHA, v.branchErr = branchTip(ctx, repo, name, p)

	runIDs, err := st.ListRunIDs(name)
	if err != nil {
		return projectView{}, Errorf(CodeIO, "%v", err)
	}
	cache := runCacheOf(ctx)
	if ticketID == "" {
		cache.retainRuns(name, runIDs)
	}
	for _, id := range runIDs {
		if ticketID != "" && store.TicketOfRun(id) != ticketID {
			continue
		}
		r, err := cache.load(st, name, id)
		if err != nil {
			v.runs = append(v.runs, runView{id: id, err: err})
			continue
		}
		if r == nil {
			continue
		}
		view := runView{id: id, state: r.state, updatedAt: r.events[len(r.events)-1].TS, run: r}
		view.summary, view.err = summarize(r, v.branchSHA)
		v.runs = append(v.runs, view)
	}
	return v, nil
}

func (p projectView) failedWorktrees() int {
	n := 0
	for _, r := range p.runs {
		if s := r.summary; s.State == runstate.Error && s.WorktreePresent {
			n++
		}
	}
	return n
}

// summarize describes a run given the target branch tip, which is "" if it is
// unknown.
func summarize(r *run, branchSHA string) (RunSummary, error) {
	q := r.queued()
	s := RunSummary{
		Project: r.project, TicketID: r.ticketID(), RunID: r.id, ParentRunID: q.ParentRunID, ParentKind: q.ParentKind,
		State: r.state.Status, Reason: r.state.Reason, SupersededBy: r.state.SupersededBy, Step: r.state.Step,
		Workflow: detailString(q, "workflow"), QueuedAt: q.TS, UpdatedAt: r.updatedAt(),
		BaseSHA: r.state.BaseSHA, HeadSHA: r.state.HeadSHA, MergedSHA: r.state.MergedSHA,
		Stale: branchSHA != "" && r.state.Stale(branchSHA),
	}
	if r.state.Status == runstate.Error {
		s.Message = detailString(r.events[len(r.events)-1], "message")
	}
	present, err := r.st.WorktreePresent(r.project, r.id)
	if err != nil {
		return RunSummary{}, Errorf(CodeIO, "%v", err)
	}
	if present {
		s.WorktreePresent, s.WorktreePath = true, r.st.WorktreePath(r.project, r.id)
	}
	return s, nil
}

func lastEvent(r *run, name string) (runstate.Event, bool) {
	for _, e := range slices.Backward(r.events) {
		if e.Event == name {
			return e, true
		}
	}
	return runstate.Event{}, false
}

// Conflict is the latest failed Update & re-check of a run. ArchivedRef keeps
// the run's commits.
type Conflict struct {
	LatestBranchSHA string   `json:"latest_branch_sha"`
	ConflictFiles   []string `json:"conflict_files"`
	ArchivedRef     string   `json:"archived_ref"`
}

// GuardsCheck names the result of gm's own guards, such as protected paths and
// ancestry. It contains a space, so it never equals a step ID.
const GuardsCheck = "gm guards"

// Check is the latest result of the guards. Reason, Message, and Paths describe
// a failure.
type Check struct {
	Name    string   `json:"name"`
	Round   int      `json:"round,omitempty"`
	Passed  bool     `json:"passed"`
	Reason  string   `json:"reason,omitempty"`
	Message string   `json:"message,omitempty"`
	Paths   []string `json:"paths,omitempty"`
}

// EvaluatorVerdict is one recorded result of an evaluator. Runner is the agent
// that gave it, or "" for a command.
type EvaluatorVerdict struct {
	Step      string            `json:"step"`
	Round     int               `json:"round"`
	CommitSHA string            `json:"commit_sha"`
	Evaluator string            `json:"evaluator"`
	Runner    string            `json:"runner,omitempty"`
	Outcome   string            `json:"outcome"`
	Summary   string            `json:"summary"`
	Findings  []verdict.Finding `json:"findings"`
	Stale     bool              `json:"stale"`
}

// RunDetail includes the frozen ticket, the full evaluator and decision
// history, and how long each stage took. Live stages are measured up to the
// time the detail was read.
type RunDetail struct {
	Verdicts  []EvaluatorVerdict `json:"verdicts"`
	Decisions []runstate.Event   `json:"decisions"`
	Trace     []runstate.Span    `json:"trace"`
	RunSummary
	Title           string            `json:"title"`
	Body            string            `json:"body"`
	Actions         []ActionOption    `json:"actions"`
	Checks          []Check           `json:"checks"`
	Findings        []verdict.Finding `json:"findings"`
	UpdateConflict  *Conflict         `json:"update_conflict"`
	Artifacts       []string          `json:"artifacts"`
	WorktreeCleanup string            `json:"worktree_cleanup,omitempty"`
}

// EvaluatorCount counts distinct evaluators on the current commit across retries.
func (d RunDetail) EvaluatorCount() int {
	seen := map[[2]string]bool{}
	for _, v := range d.Verdicts {
		if !v.Stale {
			seen[[2]string{v.Step, v.Evaluator}] = true
		}
	}
	return len(seen)
}

// RunStatus reports one run in detail.
func RunStatus(ctx context.Context, st *store.Store, getenv func(string) string, ref string) (RunDetail, error) {
	r, err := openRun(runCacheOf(ctx), st, ref)
	if err != nil {
		return RunDetail{}, err
	}
	p, repo, err := projectRepo(st, getenv, r.project)
	if err != nil {
		return RunDetail{}, err
	}
	a := &gateAction{st: st, getenv: getenv, run: r, project: p, repo: repo}
	if err := a.loadFacts(ctx, ""); err != nil {
		return RunDetail{}, err
	}
	summary, err := summarize(r, a.branchSHA)
	if err != nil {
		return RunDetail{}, err
	}
	ticket, err := r.frozenTicket()
	if err != nil {
		return RunDetail{}, err
	}
	res := RunDetail{RunSummary: summary, Title: ticket.Title, Body: ticket.Body, Trace: runstate.Trace(r.events, time.Now())}
	if res.Actions, err = a.options(ctx); err != nil {
		return RunDetail{}, err
	}
	if res.Checks, err = checks(r); err != nil {
		return RunDetail{}, err
	}
	res.Findings = []verdict.Finding{}
	for _, e := range r.events {
		switch e.Event {
		case runstate.Decision:
			res.Decisions = append(res.Decisions, e)
		case runstate.EvaluatorFinished:
			v := EvaluatorVerdict{Step: e.Step, Round: e.Round, CommitSHA: e.CommitSHA, Stale: staleVerdict(e, r.state.HeadSHA), Evaluator: detailString(e, "evaluator"), Runner: e.Runner, Outcome: detailString(e, "outcome"), Summary: detailString(e, "summary")}
			if err := decodeDetail(r, e, "findings", &v.Findings); err != nil {
				return RunDetail{}, err
			}
			res.Verdicts = append(res.Verdicts, v)
			if !v.Stale {
				res.Findings = append(res.Findings, v.Findings...)
			}
		}
	}
	if res.State == runstate.Error && res.WorktreePresent {
		res.WorktreeCleanup = "git -C " + shellQuote(repo) + " worktree remove --force " + shellQuote(res.WorktreePath)
	}
	if e, ok := lastEvent(r, runstate.UpdateConflict); ok {
		res.UpdateConflict = &Conflict{
			LatestBranchSHA: detailString(e, "latest_branch_sha"), ConflictFiles: []string{}, ArchivedRef: gitx.ArchivedRef(r.id),
		}
		if err := decodeDetail(r, e, "conflict_files", &res.UpdateConflict.ConflictFiles); err != nil {
			return RunDetail{}, err
		}
	}
	if res.Artifacts, err = artifacts(st, r); err != nil {
		return RunDetail{}, Errorf(CodeIO, "%v", err)
	}
	return res, nil
}

var shellSafe = regexp.MustCompile(`^[A-Za-z0-9/._+,:@-]+$`)

// shellQuote quotes s for a POSIX shell unless it is safe as it is.
func shellQuote(s string) string {
	if shellSafe.MatchString(s) {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// checks reports the guards that failed on the run's current head. Command
// and agent evaluators report as evaluator verdicts instead.
func checks(r *run) ([]Check, error) {
	res := []Check{}
	head := ""
	for _, e := range r.events {
		if e.HeadSHA != "" && e.HeadSHA != head {
			head, res = e.HeadSHA, []Check{}
		}
		if e.Event != runstate.RunEnded || e.Reason != runstate.ProtectedPath {
			continue
		}
		c := Check{Name: GuardsCheck, Round: e.Round, Reason: e.Reason, Message: detailString(e, "message")}
		if err := decodeDetail(r, e, "paths", &c.Paths); err != nil {
			return nil, err
		}
		res = append(slices.DeleteFunc(res, func(old Check) bool { return old.Name == c.Name }), c)
	}
	return res, nil
}

// decodeDetail converts the generic JSON value of a detail field into out.
func decodeDetail(r *run, e runstate.Event, key string, out any) error {
	data, err := json.Marshal(e.Detail[key])
	if err == nil {
		err = json.Unmarshal(data, out)
	}
	if err != nil {
		return Errorf(CodeCorruptLog, "%s: seq %d: detail.%s: %v", r.handle(), e.Seq, key, err)
	}
	return nil
}

// artifacts lists the regular files directly inside the run's artifacts
// directory and inside its subdirectories, where evaluators leave theirs.
func artifacts(st *store.Store, r *run) ([]string, error) {
	names := []string{}
	dir, err := st.OpenArtifacts(r.project, r.id)
	if errors.Is(err, fs.ErrNotExist) {
		return names, nil
	}
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	entries, err := fs.ReadDir(dir.FS(), ".")
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		if e.Type().IsRegular() {
			names = append(names, e.Name())
		}
		if !e.IsDir() {
			continue
		}
		// Agents control the subdirectories, so an unreadable one is skipped
		// instead of hiding the whole run.
		files, _ := fs.ReadDir(dir.FS(), e.Name())
		for _, f := range files {
			if f.Type().IsRegular() {
				names = append(names, path.Join(e.Name(), f.Name()))
			}
		}
	}
	return names, nil
}

// RunDiffResult is the payload of `gm status <project>/<run-id> --diff`.
type RunDiffResult struct {
	Files []gitx.FilePatch `json:"files"`
}

// RunDiff returns the per-file patches of base_sha..head_sha.
func RunDiff(ctx context.Context, st *store.Store, getenv func(string) string, ref string) (RunDiffResult, error) {
	r, err := openRun(runCacheOf(ctx), st, ref)
	if err != nil {
		return RunDiffResult{}, err
	}
	_, repo, err := projectRepo(st, getenv, r.project)
	if err != nil {
		return RunDiffResult{}, err
	}
	files, err := gitx.DiffFiles(ctx, repo, r.state.BaseSHA, r.state.HeadSHA)
	if err != nil {
		return RunDiffResult{}, Errorf(CodeIO, "%v", err)
	}
	return RunDiffResult{Files: files}, nil
}

// RunLogResult is the payload of `gm status <project>/<run-id> --log`.
type RunLogResult struct {
	StaleVerdicts map[int]bool     `json:"stale_verdicts,omitempty"`
	Events        []runstate.Event `json:"events"`
}

// RunLog returns every event of the run.
func RunLog(st *store.Store, ref string) (RunLogResult, error) {
	r, err := openRun(nil, st, ref)
	if err != nil {
		return RunLogResult{}, err
	}
	res := RunLogResult{Events: r.events, StaleVerdicts: map[int]bool{}}
	for _, e := range r.events {
		if staleVerdict(e, r.state.HeadSHA) {
			res.StaleVerdicts[e.Seq] = true
		}
	}
	return res, nil
}

func staleVerdict(e runstate.Event, head string) bool {
	return e.Event == runstate.EvaluatorFinished && e.CommitSHA != head
}

// openRun loads the run named by a qualified <project>/<run-id>, through c
// unless it is nil.
func openRun(c *RunCache, st *store.Store, ref string) (*run, error) {
	runRef, err := parseRunRef(st, ref)
	if err != nil {
		return nil, err
	}
	r, err := c.load(st, runRef.Project, runRef.ID)
	if err != nil {
		return nil, err
	}
	if r == nil {
		return nil, runNotFound(runRef)
	}
	return r, nil
}

// ProjectHead is a registered project with the tip of its target branch, the
// Overall of `gm status <project>`, and the number of its non-deleted tickets
// that are open and closed. BranchSHA is "" if the branch cannot be read.
// Counted is false if the tickets cannot be read. If `gm status <project>`
// itself fails, for example because the runs cannot be listed, Overall is an
// error that needs attention.
type ProjectHead struct {
	Project, Branch, BranchSHA string
	Overall                    Overall
	Open, Closed               int
	Counted                    bool
}

// ProjectHeadsResult is every registered project in name order with the
// Overall of `gm status` for all of them, which is an error that needs
// attention if one of them cannot be loaded, as `gm status` then fails.
type ProjectHeadsResult struct {
	Projects []ProjectHead
	Overall  Overall
}

// ProjectHeads returns every registered project in name order.
func ProjectHeads(ctx context.Context, st *store.Store, getenv func(string) string) (ProjectHeadsResult, error) {
	b, err := loadBoard(ctx, st, getenv)
	if err != nil {
		return ProjectHeadsResult{}, err
	}
	return b.heads(), nil
}

// TicketBoardResult is ProjectHeads together with the TicketList of one
// project, or of every project if the project is "".
type TicketBoardResult struct {
	ProjectHeadsResult
	Tickets TicketListResult
}

// TicketBoard returns what ProjectHeads and TicketList return, loading each
// project only once for both.
func TicketBoard(ctx context.Context, st *store.Store, getenv func(string) string, project string) (TicketBoardResult, error) {
	b, err := loadBoard(ctx, st, getenv)
	if err != nil {
		return TicketBoardResult{}, err
	}
	scope, err := projectNames(st, project)
	if err != nil {
		return TicketBoardResult{}, err
	}
	res := TicketBoardResult{
		ProjectHeadsResult: b.heads(),
		Tickets:            TicketListResult{Projects: []TicketProject{}, Tickets: []TicketDetail{}},
	}
	for _, p := range b.projects {
		if !slices.Contains(scope, p.name) {
			continue
		}
		if p.err != nil {
			return TicketBoardResult{}, p.err
		}
		if p.ticketsErr != nil {
			return TicketBoardResult{}, p.ticketsErr
		}
		res.Tickets.Projects = append(res.Tickets.Projects, ticketProject(p.name, p.view))
		res.Tickets.Tickets = append(res.Tickets.Tickets, p.tickets...)
	}
	return res, nil
}

// StatusOverall returns the Overall of `gm status` for all projects, without
// listing their workflows.
func StatusOverall(ctx context.Context, st *store.Store, getenv func(string) string) (Overall, error) {
	names, err := projectNames(st, "")
	if err != nil {
		return Overall{}, err
	}
	cache := runCacheOf(ctx)
	cache.retainProjects(names)
	var o Overall
	for _, name := range names {
		v, err := loadProject(ctx, st, getenv, name, "")
		if err != nil {
			return Overall{}, err
		}
		o.addProject(v)
	}
	o.addFaults(nil, daemonStatus(cache, st))
	return o, nil
}

// board is every registered project loaded once, with its tickets. err is
// the error of loading a project, and ticketsErr that of loading its tickets,
// so one broken repo, run, or ticket does not hide the other projects.
type board struct {
	projects []boardProject
	daemon   DaemonStatus
}

type boardProject struct {
	name, branch string
	view         projectView
	err          error
	tickets      []TicketDetail
	ticketsErr   error
}

func loadBoard(ctx context.Context, st *store.Store, getenv func(string) string) (board, error) {
	names, err := projectNames(st, "")
	if err != nil {
		return board{}, err
	}
	cache := runCacheOf(ctx)
	cache.retainProjects(names)
	b := board{daemon: daemonStatus(cache, st)}
	for _, name := range names {
		p, _, err := projectRepo(st, getenv, name)
		if err != nil {
			return board{}, err
		}
		bp := boardProject{name: name, branch: p.Branch}
		if bp.view, bp.err = loadProject(ctx, st, getenv, name, ""); bp.err == nil {
			bp.tickets, bp.ticketsErr = loadTickets(st, name, bp.view.runs)
		}
		b.projects = append(b.projects, bp)
	}
	return b, nil
}

func (b board) heads() ProjectHeadsResult {
	var res ProjectHeadsResult
	loaded := true
	for _, p := range b.projects {
		head := ProjectHead{Project: p.name, Branch: p.branch}
		if p.err != nil {
			head.Overall, loaded = unreadable, false
			res.Projects = append(res.Projects, head)
			continue
		}
		head.BranchSHA = p.view.branchSHA
		head.Overall.addProject(p.view)
		head.Overall.addFaults(nil, b.daemon)
		res.Overall.addProject(p.view)
		if p.ticketsErr == nil {
			head.Counted = true
			for _, t := range p.tickets {
				if t.Phase == runstate.Closed {
					head.Closed++
				} else {
					head.Open++
				}
			}
		}
		res.Projects = append(res.Projects, head)
	}
	res.Overall.addFaults(nil, b.daemon)
	if !loaded {
		res.Overall = unreadable
	}
	return res
}

// projectNames returns project if it is registered, or the names of every
// registered project in order when it is empty.
func projectNames(st *store.Store, project string) ([]string, error) {
	if project != "" {
		if !ids.ValidProject(project) {
			return nil, Errorf(CodeUsage, "invalid project name %q", project)
		}
		if _, err := lookupProject(st, project); err != nil {
			return nil, err
		}
		return []string{project}, nil
	}
	c, err := st.LoadConfig()
	if errors.Is(err, store.ErrNoConfig) {
		return nil, nil
	}
	if err != nil {
		return nil, configError(err)
	}
	var names []string
	for name := range c.Projects {
		names = append(names, name)
	}
	slices.SortFunc(names, strings.Compare)
	return names, nil
}
