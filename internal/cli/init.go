package cli

import (
	"fmt"

	"github.com/vacuumware/gitomat/internal/app"
	"github.com/vacuumware/gitomat/internal/store"
)

func runInit(inv *invocation) (output, error) {
	st, err := store.Open(inv.getenv)
	if err != nil {
		return output{}, app.Errorf(app.CodeIO, "resolve state directory: %v", err)
	}
	req := app.InitRequest{}
	if len(inv.args.positional) == 1 {
		req.Path = inv.args.positional[0]
	}
	if name, ok := inv.args.value("name"); ok {
		if name == "" {
			return output{}, usageErrorf("gm init: --name must not be empty")
		}
		req.Name = name
	}
	if branch, ok := inv.args.value("branch"); ok {
		if branch == "" {
			return output{}, usageErrorf("gm init: --branch must not be empty")
		}
		req.Branch = branch
	}

	res, err := app.Init(inv.ctx, st, inv.getenv, req)
	if err != nil {
		return output{}, err
	}
	text := fmt.Sprintf("project    %s\nrepo_path  %s\nbranch     %s (%s)\n", res.Project, res.RepoPath, res.Branch, short(res.BranchSHA))
	return output{data: res, text: text, hint: initHint(res)}, nil
}

func initHint(res app.InitResult) string {
	switch {
	case res.WorkflowScaffolded:
		return fmt.Sprintf("wrote %s/default.md (not committed). Commit it on %s before the first gm run new:\n"+
			"  git add .gitomat && git commit -m \"Add gitomat workflow\"\n", store.WorkflowsDir, res.Branch)
	case res.HasWorkflows:
		return ""
	case res.Bare:
		return fmt.Sprintf("%s has no workflows on %s. From a checkout of this repository, add %s/default.md, "+
			"commit it on %s, and push it here before the first gm run new.\n", res.RepoPath, res.Branch, store.WorkflowsDir, res.Branch)
	default:
		return fmt.Sprintf("no workflows are committed on %s. Commit %s/<name>.md on %s before the first gm run new.\n",
			res.Branch, store.WorkflowsDir, res.Branch)
	}
}

func short(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}
