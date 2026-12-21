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
