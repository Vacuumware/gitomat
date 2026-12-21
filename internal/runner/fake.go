package runner

import (
	"context"
	"errors"
	"os"
)

// Fake is an in-process Runner: Fn does the step's work directly, e.g. by
// editing files in req.Worktree or returning a verdict as FinalMessage. It
// lets tests drive whole workflows without spawning any harness.
type Fake struct {
	Label string
	Fn    func(ctx context.Context, req Request) (Result, error)
}

func (f Fake) Name() string                            { return f.Label }
func (f Fake) Version(context.Context) (string, error) { return "fake", nil }

// Run calls Fn under the request's timeout; a Fn that returns once the
// timeout expired yields TimedOut.
func (f Fake) Run(ctx context.Context, req Request) (Result, error) {
	if req.OnStart != nil {
		req.OnStart()
	}
	if req.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeoutCause(ctx, req.Timeout, errTimeout)
		defer cancel()
	}
	res, err := f.Fn(ctx, req)
	if errors.Is(context.Cause(ctx), errTimeout) {
		return Result{ExitCode: -1, TimedOut: true}, nil
	}
	if ctx.Err() != nil {
		return res, ctx.Err()
	}
	if req.LastMsgPath != "" && res.FinalMessage != "" {
		if werr := os.WriteFile(req.LastMsgPath, []byte(res.FinalMessage), 0o644); werr != nil && err == nil {
			err = werr
		}
	}
	return res, err
}

var errTimeout = errors.New("step timeout")
