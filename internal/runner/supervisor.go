package runner

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	// waitDelay bounds how long Wait waits for I/O held open by orphaned
	// grandchildren after the direct child exited.
	waitDelay        = 5 * time.Second
	defaultKillGrace = 10 * time.Second
	versionTimeout   = 10 * time.Second
)

// runProcess runs argv in the worktree as the leader of a new process group,
// streaming stdout and stderr to the request's files. On timeout or ctx
// cancellation the whole group gets SIGTERM, then SIGKILL after the kill
// grace; group members still alive after the leader exits are killed the
// same way, so no grandchild outlives its step. A nil stdin reads /dev/null.
func runProcess(ctx context.Context, argv []string, stdin io.Reader, req Request) (Result, error) {
	started := sync.OnceFunc(func() {
		if req.OnStart != nil {
			req.OnStart()
		}
	})
	defer started()
	if len(argv) == 0 || argv[0] == "" {
		return Result{ExitCode: -1}, errors.New("no command to run")
	}

	stdout, err := os.Create(req.StdoutPath)
	if err != nil {
		return Result{ExitCode: -1}, err
	}
	defer stdout.Close()
	stderr, err := os.Create(req.StderrPath)
	if err != nil {
		return Result{ExitCode: -1}, err
	}
	defer stderr.Close()

	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Dir = req.Worktree
	cmd.Env = append(os.Environ(), req.Env...)
	cmd.Stdin = stdin
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.WaitDelay = waitDelay

	begin := time.Now()
	err = cmd.Start()
	started()
	if err != nil {
		return Result{ExitCode: -1}, err
	}
	pgid := cmd.Process.Pid
	grace := req.KillGrace
	if grace <= 0 {
		grace = defaultKillGrace
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()

	var timeout <-chan time.Time
	if req.Timeout > 0 {
		timer := time.NewTimer(req.Timeout)
		defer timer.Stop()
		timeout = timer.C
	}
	var res Result
	var waitErr, cause error
	select {
	case waitErr = <-done:
	case <-timeout:
		res.TimedOut = true
		waitErr = terminate(pgid, grace, done)
	case <-ctx.Done():
		cause = ctx.Err()
		waitErr = terminate(pgid, grace, done)
	}
	killGroup(pgid, grace)

	res.Duration = time.Since(begin)
	res.ExitCode = cmd.ProcessState.ExitCode()
	if cause != nil {
		return res, cause
	}
	var exitErr *exec.ExitError
	if waitErr != nil && !errors.As(waitErr, &exitErr) && !errors.Is(waitErr, exec.ErrWaitDelay) {
		return res, waitErr
	}
	return res, nil
}

// terminate signals the group and waits for the leader to exit.
func terminate(pgid int, grace time.Duration, done <-chan error) error {
	syscall.Kill(-pgid, syscall.SIGTERM)
	select {
	case err := <-done:
		return err
	case <-time.After(grace):
	}
	syscall.Kill(-pgid, syscall.SIGKILL)
	return <-done
}

// killGroup terminates any process left in the group after its leader exited.
func killGroup(pgid int, grace time.Duration) {
	if !groupAlive(pgid) {
		return
	}
	syscall.Kill(-pgid, syscall.SIGTERM)
	for deadline := time.Now().Add(grace); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if !groupAlive(pgid) {
			return
		}
	}
	syscall.Kill(-pgid, syscall.SIGKILL)
}

func groupAlive(pgid int) bool {
	return syscall.Kill(-pgid, 0) == nil
}

// versionOf returns the first line of "<bin> --version".
func versionOf(ctx context.Context, bin string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, versionTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, bin, "--version").Output()
	if err != nil {
		return "", err
	}
	line, _, _ := strings.Cut(strings.TrimSpace(string(out)), "\n")
	return line, nil
}

// Exec runs a command evaluator's run argv directly, never via a shell.
type Exec struct {
	Argv []string
}

func (Exec) Name() string                            { return "exec" }
func (Exec) Version(context.Context) (string, error) { return "", nil }
func (e Exec) Run(ctx context.Context, req Request) (Result, error) {
	return runProcess(ctx, e.Argv, nil, req)
}
