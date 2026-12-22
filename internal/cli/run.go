package cli

import (
	"fmt"
	"strings"

	"github.com/vacuumware/gitomat/internal/app"
	"github.com/vacuumware/gitomat/internal/ids"
)

func runRunNew(inv *invocation) (output, error) {
	actor, err := resolveActor(inv)
	if err != nil {
		return output{}, err
	}
	st, err := openStore(inv)
	if err != nil {
		return output{}, err
	}
	res, err := app.RunNew(inv.ctx, st, inv.getenv, inv.args.positional[0], actor)
	if err != nil {
		return output{}, err
	}
	return output{data: res, text: "queued " + handle(res.Project, res.RunID) + "\n"}, nil
}

// handle returns the short display form of a stored ticket or run ID.
func handle(project, id string) string {
	return ids.Ref{Project: project, ID: id}.Handle()
}

// typedRunHandle returns the handle of a run argument that a use-case has
// already accepted, whichever form was typed.
func typedRunHandle(ref string) string {
	r, err := ids.ParseRunRef(ref)
	if err != nil {
		return ref
	}
	return r.Handle()
}

// actionRequest parses the arguments shared by the gate actions.
func actionRequest(inv *invocation) (app.ActionRequest, error) {
	sha, ok := inv.args.value("sha")
	if !ok {
		return app.ActionRequest{}, usageErrorf("--sha <sha> is required")
	}
	actor, err := resolveActor(inv)
	if err != nil {
		return app.ActionRequest{}, err
	}
	return app.ActionRequest{Run: inv.args.positional[0], SHA: sha, Actor: actor}, nil
}

func runRunMerge(inv *invocation) (output, error) {
	req, err := actionRequest(inv)
	if err != nil {
		return output{}, err
	}
	st, err := openStore(inv)
	if err != nil {
		return output{}, err
	}
	res, err := app.RunMerge(inv.ctx, st, inv.getenv, req)
	if err != nil {
		return output{}, err
	}
	text := fmt.Sprintf("merged %s as %s", typedRunHandle(req.Run), short(res.MergedSHA))
	if res.Idempotent {
		text += " (already merged)"
	}
	return output{data: res, text: text + "\n"}, nil
}

func runRunRevise(inv *invocation) (output, error) {
	req, err := actionRequest(inv)
	if err != nil {
		return output{}, err
	}
	st, err := openStore(inv)
	if err != nil {
		return output{}, err
	}
	if req.Comment, err = readTextFlag(inv, "comment"); err != nil {
		return output{}, err
	}
	res, err := app.RunRevise(inv.ctx, st, inv.getenv, req)
	return childOutput(res, err)
}

func runRunUpdate(inv *invocation) (output, error) {
	req, err := actionRequest(inv)
	if err != nil {
		return output{}, err
	}
	st, err := openStore(inv)
	if err != nil {
		return output{}, err
	}
	res, err := app.RunUpdate(inv.ctx, st, inv.getenv, req)
	return childOutput(res, err)
}

func childOutput(res app.RunChildResult, err error) (output, error) {
	if err != nil {
		return output{}, err
	}
	return output{data: res, text: "queued " + handle(res.Project, res.RunID) + "\n"}, nil
}

func runRunStop(inv *invocation) (output, error) {
	actor, err := resolveActor(inv)
	if err != nil {
		return output{}, err
	}
	st, err := openStore(inv)
	if err != nil {
		return output{}, err
	}
	ref := inv.args.positional[0]
	res, err := app.RunStop(inv.ctx, st, inv.getenv, ref, actor)
	if err != nil {
		return output{}, err
	}
	text := "stopped " + typedRunHandle(ref)
	if res.Idempotent {
		text += " (already stopped)"
	}
	return output{data: res, text: text + "\n"}, nil
}

func runRunResume(inv *invocation) (output, error) {
	actor, err := resolveActor(inv)
	if err != nil {
		return output{}, err
	}
	st, err := openStore(inv)
	if err != nil {
		return output{}, err
	}
	ref := inv.args.positional[0]
	res, err := app.RunResume(inv.ctx, st, inv.getenv, ref, actor)
	if err != nil {
		return output{}, err
	}
	return output{data: res, text: "resumed " + typedRunHandle(ref) + "\n"}, nil
}

func runWorkflowExplain(inv *invocation) (output, error) {
	st, err := openStore(inv)
	if err != nil {
		return output{}, err
	}
	args := inv.args.positional
	plan, err := app.ExplainWorkflow(inv.ctx, st, args[0], args[1])
	if err != nil {
		return output{}, err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s  max_rounds=%d", plan.Name, plan.MaxRounds)
	if len(plan.AllowProtectedPaths) > 0 {
		fmt.Fprintf(&b, "  allow_protected_paths=%s", strings.Join(plan.AllowProtectedPaths, ","))
	}
	b.WriteByte('\n')
	for _, step := range plan.Steps {
		fmt.Fprintf(&b, "%s  %s", step.Name, step.Kind)
		if step.OnReject != "" {
			fmt.Fprintf(&b, "  on_reject=%s", step.OnReject)
		}
		b.WriteByte('\n')
		for _, v := range step.Invocations {
			fmt.Fprintf(&b, "  %s  timeout=%s", v.ID, v.Timeout)
			if len(v.Run) > 0 {
				fmt.Fprintf(&b, "  run=%q\n", v.Run)
			} else {
				model := v.Model
				if model == "" {
					model = "(runner default)"
				}
				fmt.Fprintf(&b, "  runner=%s  model=%s\n", v.Runner, oneLine(model))
			}
		}
	}
	b.WriteString("Decision rules\n")
	for _, r := range plan.Rules {
		fmt.Fprintf(&b, "  %s  %s → %s\n", r.Rule, r.When, r.Then)
	}
	return output{data: plan, text: b.String()}, nil
}
