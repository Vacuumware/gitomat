// Package runner executes agent harnesses and exec commands as supervised
// child processes in a run's worktree (spec §5). Runner is the only interface:
// claude and codex adapt external agent CLIs, Exec runs a workflow command,
// and Fake does a step's work in-process for tests.
package runner

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// Runner executes one step. Each Run is a fresh session.
type Runner interface {
	Name() string
	Version(ctx context.Context) (string, error)
	Run(ctx context.Context, req Request) (Result, error)
}

// Request describes one step execution. Stdout and stderr are streamed to
// StdoutPath and StderrPath; LastMsgPath receives the agent's final message.
// OutputSchemaPath holds the verdict JSON schema for read-only review steps.
// Env is appended to the inherited environment.
type Request struct {
	Worktree, Prompt, Model, ArtifactsDir string
	StdoutPath, StderrPath, LastMsgPath   string
	OutputSchemaPath                      string
	// RunArtifactsDir is the run's artifacts root, which holds the files of
	// every step in the run, unlike ArtifactsDir, which may be the step's own
	// folder.
	RunArtifactsDir string
	ReadOnly        bool
	Timeout         time.Duration
	// KillGrace is how long a process group gets between SIGTERM and SIGKILL.
	KillGrace time.Duration
	Env       []string
	// OnStart, if set, is called exactly once, right after the child process
	// was started or failed to start. The scheduler uses it to release its
	// locks only once a stop can no longer race the launch.
	OnStart func()
}

// Result is the outcome of a step that ran. Run returns ctx.Err() as its
// error when ctx was cancelled (a stop); a timeout is reported via TimedOut.
type Result struct {
	ExitCode     int
	FinalMessage string
	TimedOut     bool
	Duration     time.Duration
}

// ErrHarness matches a HarnessError.
var ErrHarness = errors.New("harness reported failure")

// HarnessError means the harness reported a failure: a non-zero exit, an
// error result, or missing or unparsable output.
type HarnessError struct{ Msg string }

func (e *HarnessError) Error() string        { return e.Msg }
func (e *HarnessError) Is(target error) bool { return target == ErrHarness }

func harnessErrorf(format string, args ...any) error {
	return &HarnessError{Msg: fmt.Sprintf(format, args...)}
}
