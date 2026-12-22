package cli

import (
	"fmt"
	"strings"
	"text/tabwriter"

	"github.com/vacuumware/gitomat/internal/app"
)

func runWorkflowList(inv *invocation) (output, error) {
	st, err := openStore(inv)
	if err != nil {
		return output{}, err
	}
	res, err := app.WorkflowList(inv.ctx, st, inv.getenv, inv.args.positional[0])
	if err != nil {
		return output{}, err
	}
	if len(res.Workflows) == 0 {
		return output{data: res, text: "(no workflows on " + res.Branch + ")\n"}, nil
	}
	var b strings.Builder
	tw := tabwriter.NewWriter(&b, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "NAME\tPATH")
	for _, w := range res.Workflows {
		fmt.Fprintf(tw, "%s\t%s\n", w.Name, w.Path)
	}
	tw.Flush()
	return output{data: res, text: b.String()}, nil
}

// runWorkflowShow prints a workflow file verbatim: the one on the target
// branch for <project> <workflow>, or the one a run was frozen with for
// <project>/<run-id>.
func runWorkflowShow(inv *invocation) (output, error) {
	args := inv.args.positional
	isRun := len(args) == 1
	if isRun != strings.Contains(args[0], "/") {
		return output{}, usageErrorf("gm workflow show: expected <project> <workflow> or <project>/<run-id>")
	}
	st, err := openStore(inv)
	if err != nil {
		return output{}, err
	}
	var res app.WorkflowDefinition
	if isRun {
		res, err = app.RunWorkflow(st, inv.getenv, args[0])
	} else {
		res, err = app.WorkflowShow(inv.ctx, st, inv.getenv, args[0], args[1])
	}
	if err != nil {
		return output{}, err
	}
	out := output{data: res, text: res.Text}
	if res.Problem != "" {
		out.hint = "gm: this workflow is invalid: " + res.Problem + "\n"
	}
	return out, nil
}
