package runner

import (
	"context"
	"errors"
	"os"
)

// maxArgPrompt keeps the prompt below Linux's per-argument limit
// (MAX_ARG_STRLEN, 128 KiB), since codex takes it as a positional argument.
const maxArgPrompt = 128*1024 - 1

// Codex runs "codex exec" with the prompt as its positional argument and
// stdin closed (/dev/null): when stdin is a pipe, codex appends its content
// to the prompt. --ephemeral keeps every step a fresh, unsaved session.
type Codex struct {
	// Bin is the executable to run; empty means "codex" on PATH.
	Bin string
}

func (c Codex) Name() string { return "codex" }

func (c Codex) bin() string {
	if c.Bin == "" {
		return "codex"
	}
	return c.Bin
}

func (c Codex) Version(ctx context.Context) (string, error) { return versionOf(ctx, c.bin()) }

// Args returns the command line for req, excluding the executable. Read-only
// steps constrain the final message with --output-schema and ignore the user's
// config.toml, so its MCP servers are not loaded; authentication still uses
// CODEX_HOME.
func (c Codex) Args(req Request) []string {
	args := []string{"exec"}
	if req.ReadOnly {
		args = append(args, "--sandbox", "read-only", "--ephemeral", "--ignore-user-config")
		if req.OutputSchemaPath != "" {
			args = append(args, "--output-schema", req.OutputSchemaPath)
		}
	} else {
		args = append(args, "--sandbox", "workspace-write", "--ephemeral")
		if req.ArtifactsDir != "" {
			args = append(args, "--add-dir", req.ArtifactsDir)
		}
	}
	if req.LastMsgPath != "" {
		args = append(args, "-o", req.LastMsgPath)
	}
	if req.Model != "" {
		args = append(args, "--model", req.Model)
	}
	return append(args, "-C", req.Worktree, req.Prompt)
}

// Run executes codex and reads FinalMessage from LastMsgPath. A non-zero exit,
// or a read-only step without a final message, is a HarnessError.
func (c Codex) Run(ctx context.Context, req Request) (Result, error) {
	if len(req.Prompt) > maxArgPrompt {
		if req.OnStart != nil {
			req.OnStart()
		}
		return Result{ExitCode: -1}, harnessErrorf("prompt is %d bytes; codex accepts at most %d", len(req.Prompt), maxArgPrompt)
	}
	argv := append([]string{c.bin()}, c.Args(req)...)
	res, err := runProcess(ctx, argv, nil, req)
	if err != nil || res.TimedOut {
		return res, err
	}
	if res.ExitCode != 0 {
		return res, harnessErrorf("codex exited with status %d", res.ExitCode)
	}
	if req.LastMsgPath == "" {
		return res, nil
	}
	msg, err := os.ReadFile(req.LastMsgPath)
	switch {
	case errors.Is(err, os.ErrNotExist) && !req.ReadOnly:
		return res, nil
	case errors.Is(err, os.ErrNotExist):
		return res, harnessErrorf("codex wrote no final message")
	case err != nil:
		return res, err
	}
	res.FinalMessage = string(msg)
	return res, nil
}
