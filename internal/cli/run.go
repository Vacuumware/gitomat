package cli

import (
	"fmt"

	"github.com/vacuumware/gitomat/internal/app"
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
	return output{data: res, text: fmt.Sprintf("queued %s/%s\n", res.Project, res.RunID)}, nil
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

func runRunApprove(inv *invocation) (output, error) {
	req, err := actionRequest(inv)
	if err != nil {
		return output{}, err
	}
	st, err := openStore(inv)
	if err != nil {
		return output{}, err
	}
	res, err := app.RunApprove(inv.ctx, st, inv.getenv, req)
	if err != nil {
		return output{}, err
	}
	text := fmt.Sprintf("merged %s as %s", req.Run, short(res.MergedSHA))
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
	return output{data: res, text: fmt.Sprintf("queued %s/%s\n", res.Project, res.RunID)}, nil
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
	text := fmt.Sprintf("stopped %s\n", ref)
	if res.Idempotent {
		text = fmt.Sprintf("stopped %s (already stopped)\n", ref)
	}
	return output{data: res, text: text}, nil
}
