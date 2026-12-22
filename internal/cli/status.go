package cli

import (
	"fmt"
	"strings"
	"text/tabwriter"
	"time"
	"unicode"

	"github.com/vacuumware/gitomat/internal/app"
	"github.com/vacuumware/gitomat/internal/runstate"
)

func runStatus(inv *invocation) (output, error) {
	target := ""
	if len(inv.args.positional) == 1 {
		target = inv.args.positional[0]
	}
	all, diff, log := inv.args.bools["all"], inv.args.bools["diff"], inv.args.bools["log"]
	isRun := strings.Contains(target, "/")
	switch {
	case diff && log:
		return output{}, usageErrorf("gm status: --diff and --log are mutually exclusive")
	case (diff || log) && !isRun:
		return output{}, usageErrorf("gm status: --diff and --log require <project>/<run-id>")
	case all && isRun:
		return output{}, usageErrorf("gm status: --all does not apply to a single run")
	}
	st, err := openStore(inv)
	if err != nil {
		return output{}, err
	}
	switch {
	case diff:
		res, err := app.RunDiff(inv.ctx, st, inv.getenv, target)
		if err != nil {
			return output{}, err
		}
		var b strings.Builder
		for _, f := range res.Files {
			b.WriteString(f.Patch)
		}
		return output{data: res, text: b.String()}, nil
	case log:
		res, err := app.RunLog(st, target)
		if err != nil {
			return output{}, err
		}
		return output{data: res, text: logText(res)}, nil
	case isRun:
		res, err := app.RunStatus(inv.ctx, st, inv.getenv, target)
		if err != nil {
			return output{}, err
		}
		return output{data: res, text: runText(res)}, nil
	}
	res, err := app.Status(inv.ctx, st, inv.getenv, target, all)
	if err != nil {
		return output{}, err
	}
	return output{data: res, text: statusText(res, target != "", all)}, nil
}

// statusText renders the project list. detailed adds what is only shown for a
// single requested project.
func statusText(res app.StatusResult, detailed, all bool) string {
	if len(res.Projects) == 0 {
		return "(no projects)\n"
	}
	var b strings.Builder
	for i, p := range res.Projects {
		if i > 0 {
			b.WriteString("\n")
		}
		names := make([]string, len(p.Workflows))
		for j, w := range p.Workflows {
			names[j] = w.Name
			if detailed {
				names[j] = w.Path
			}
		}
		fmt.Fprintf(&b, "project           %s\n", p.Project)
		if detailed {
			fmt.Fprintf(&b, "repo_path         %s\n", p.RepoPath)
		}
		fmt.Fprintf(&b, "branch            %s (%s)\n", p.Branch, orNone(short(p.BranchSHA)))
		fmt.Fprintf(&b, "workflows         %s\n", orNone(strings.Join(names, ", ")))
		fmt.Fprintf(&b, "failed_worktrees  %d\n", p.FailedWorktrees)
		for _, problem := range p.Problems {
			fmt.Fprintf(&b, "problem           %s\n", oneLine(problem))
		}
		switch {
		case len(p.Runs) > 0:
			b.WriteString(runTable(p.Runs, app.RunSummary.Handle))
		case all:
			b.WriteString("(no runs)\n")
		default:
			b.WriteString("(no active runs)\n")
		}
	}
	return b.String()
}

// runTable renders runs under the names that name gives them.
func runTable(runs []app.RunSummary, name func(app.RunSummary) string) string {
	var b strings.Builder
	w := tabwriter.NewWriter(&b, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "RUN\tSTATE\tWORKFLOW\tBASE\tHEAD\tNOTE")
	for _, r := range runs {
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\n",
			name(r), r.Label(), r.Workflow, short(r.BaseSHA), short(r.HeadSHA), orNone(runNote(r)))
	}
	w.Flush()
	return b.String()
}

// runNote puts the lineage of a run before what is notable about its state.
func runNote(r app.RunSummary) string {
	note := r.Reason
	switch {
	case r.SupersededBy != "":
		note = r.Replacement()
	case r.MergedSHA != "":
		note = "merged as " + short(r.MergedSHA)
	case r.Stale:
		note = "stale"
	case r.CurrentStep() != "":
		note = r.CurrentStep()
	}
	lineage := r.Lineage()
	if lineage != "" && note != "" {
		lineage += "; "
	}
	return lineage + note
}

func runText(r app.RunDetail) string {
	var b strings.Builder
	field := func(name, value string) {
		if value != "" {
			fmt.Fprintf(&b, "%-15s  %s\n", name, value)
		}
	}
	field("run", r.Handle())
	field("state", r.Label())
	field("reason", r.Reason)
	field("message", oneLine(r.Message))
	field("superseded_by", r.Replacement())
	field("ticket", handle(r.Project, r.TicketID))
	field("workflow", r.Workflow)
	field("step", r.Step)
	field("parent_run", r.Lineage())
	field("base_sha", short(r.BaseSHA))
	field("head_sha", short(r.HeadSHA))
	field("merged_sha", short(r.MergedSHA))
	field("stale", yesNo(r.Stale))
	field("worktree", orNone(r.WorktreePath))
	field("artifacts", oneLine(orNone(strings.Join(r.Artifacts, ", "))))
	if c := r.UpdateConflict; c != nil {
		field("update_conflict", fmt.Sprintf("with %s in %s; commits stay at %s",
			short(c.LatestBranchSHA), oneLine(strings.Join(c.ConflictFiles, ", ")), c.ArchivedRef))
	}
	for _, a := range r.Actions {
		field("action", a.Action)
	}
	for _, v := range r.Verdicts {
		mark := ""
		if v.Stale {
			mark = " (stale)"
		}
		field("evaluator", fmt.Sprintf("%s round %d %s %s%s %s", v.Step, v.Round, v.Evaluator, v.Outcome, mark, oneLine(v.Summary)))
	}
	for _, e := range r.Decisions {
		target := fmt.Sprint(e.Detail["outcome"])
		if next, ok := e.Detail["next_step"]; ok {
			target = fmt.Sprintf("%v round %v", next, e.Detail["next_round"])
		}
		field("decision", fmt.Sprintf("%s round %d %v → %s", e.Step, e.Round, e.Detail["rule"], target))
	}
	for _, sp := range r.Trace {
		field("stage", oneLine(sp.Label())+"  "+sp.DurationText())
	}
	if len(r.Findings) == 0 {
		field("findings", "none")
		return b.String()
	}
	b.WriteString("findings\n")
	for _, f := range r.Findings {
		where := ""
		if f.File != "" {
			where = f.File + ": "
			if f.Line > 0 {
				where = fmt.Sprintf("%s:%d: ", f.File, f.Line)
			}
		}
		fmt.Fprintf(&b, "  [%s] %s\n", f.Severity, oneLine(where+f.Message))
	}
	return b.String()
}

// logText renders one line per event: when, what, and the attribution and
// message fields that are set.
func logText(log app.RunLogResult) string {
	var b strings.Builder
	for _, e := range log.Events {
		fmt.Fprintf(&b, "%d %s %s", e.Seq, e.TS.UTC().Format(time.RFC3339), e.Event)
		field := func(name, value string) {
			if value != "" {
				fmt.Fprintf(&b, " %s=%s", name, value)
			}
		}
		field("step", e.Step)
		if e.Round > 0 {
			field("round", fmt.Sprint(e.Round))
		}
		field("runner", e.Runner)
		field("actor", e.Actor)
		field("reason", e.Reason)
		field("parent", e.ParentRunID)
		field("superseded_by", e.SupersededBy)
		if (e.Event == runstate.CheckPassed || e.Event == runstate.CheckFailed) && e.Step == "" {
			field("check", fmt.Sprintf("%q", app.GuardsCheck))
		}
		field("commit", short(e.CommitSHA))
		field("head", short(e.HeadSHA))
		field("merged", short(e.MergedSHA))
		if log.StaleVerdicts[e.Seq] {
			field("stale", "true")
		}
		for _, key := range []string{"next_round", "exit_code"} {
			if v, ok := e.Detail[key]; ok {
				field(key, fmt.Sprint(v))
			}
		}
		if ms, ok := detailNumber(e.Detail["duration_ms"]); ok {
			field("duration", (time.Duration(ms) * time.Millisecond).String())
		}
		field("guards", strings.Join(detailStrings(e.Detail["guards"]), ","))
		if cmd := detailStrings(e.Detail["cmd"]); len(cmd) > 0 {
			field("cmd", fmt.Sprintf("%q", oneLine(strings.Join(cmd, " "))))
		}
		for _, key := range []string{"evaluator", "rule", "next_step", "outcome", "verdict", "summary", "comment", "message"} {
			if v, ok := e.Detail[key].(string); ok && v != "" {
				field(key, fmt.Sprintf("%q", v))
			}
		}
		b.WriteString("\n")
	}
	return b.String()
}

// detailStrings and detailNumber accept a detail value both as recorded in Go
// and as decoded from the JSONL log.
func detailStrings(v any) []string {
	switch v := v.(type) {
	case []string:
		return v
	case []any:
		var res []string
		for _, s := range v {
			res = append(res, fmt.Sprint(s))
		}
		return res
	}
	return nil
}

func detailNumber(v any) (int64, bool) {
	switch v := v.(type) {
	case float64:
		return int64(v), true
	case int64:
		return v, true
	case int:
		return int64(v), true
	}
	return 0, false
}

func orNone(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func yesNo(v bool) string {
	if v {
		return "yes"
	}
	return "no"
}

// oneLine keeps agent-written text on one line and free of terminal control
// sequences.
func oneLine(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s)
	return strings.Join(strings.Fields(s), " ")
}
