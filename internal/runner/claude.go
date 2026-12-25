package runner

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
)

// Claude runs the claude CLI in print mode with the prompt on stdin.
//
// Read-only evaluators pass --tools "Read,Grep,Glob", which leaves no other
// built-in tool (--allowedTools only pre-approves tools), with --permission-mode
// dontAsk so nothing waits for approval. The prompt therefore carries the diff
// and changed files. --tools does not cover MCP tools, so --strict-mcp-config
// without any --mcp-config drops the operator's MCP servers. --setting-sources
// user skips the project and local settings, hooks, and CLAUDE.md, which the
// candidate under review controls; the operator's own user settings still
// apply. Auto memory is disabled so no earlier session influences a verdict.
// dontAsk confines the read tools to the worktree, so --add-dir names the
// run's artifacts root, where earlier steps such as screenshot checks saved
// their files; it widens only where the read tools may look.
// The worktree is reset after each evaluator, whatever it did.
// An evaluator's schema file is passed inline with --json-schema, which takes
// the schema itself rather than a path; claude then returns the validated
// object as structured_output.
type Claude struct {
	// Bin is the executable to run; empty means "claude" on PATH.
	Bin string
}

func (c Claude) Name() string { return "claude" }

func (c Claude) bin() string {
	if c.Bin == "" {
		return "claude"
	}
	return c.Bin
}

func (c Claude) Version(ctx context.Context) (string, error) { return versionOf(ctx, c.bin()) }

// Args returns the command line for req, excluding the executable. It reads
// req.OutputSchemaPath for read-only requests.
func (c Claude) Args(req Request) ([]string, error) {
	var args []string
	if req.ReadOnly {
		args = []string{"-p", "--tools", "Read,Grep,Glob", "--permission-mode", "dontAsk",
			"--strict-mcp-config", "--setting-sources", "user",
			"--no-session-persistence", "--output-format", "json"}
		if req.RunArtifactsDir != "" {
			args = append(args, "--add-dir", req.RunArtifactsDir)
		}
		if req.OutputSchemaPath != "" {
			schema, err := readSchema(req.OutputSchemaPath)
			if err != nil {
				return nil, err
			}
			args = append(args, "--json-schema", schema)
		}
	} else {
		args = []string{"-p", "--output-format", "stream-json", "--verbose", "--permission-mode", "acceptEdits"}
	}
	if req.Model != "" {
		args = append(args, "--model", req.Model)
	}
	return args, nil
}

// readSchema returns the JSON schema at path compacted to a single line.
func readSchema(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	var buf bytes.Buffer
	if err := json.Compact(&buf, data); err != nil {
		return "", fmt.Errorf("output schema %s: %w", path, err)
	}
	return buf.String(), nil
}

// Run executes claude and sets FinalMessage to the final message of its
// last result event (see ParseClaudeOutput). A non-zero exit, a missing
// result event, is_error: true, or a subtype other than "success" is a
// HarnessError, even when the message looks like a verdict, and so is an
// unreadable or invalid output schema, refused before launch. Stdout is parsed
// for a non-zero exit too: claude reports failures such as usage limits there
// and leaves stderr empty.
func (c Claude) Run(ctx context.Context, req Request) (Result, error) {
	if req.ReadOnly {
		req.Env = append(slices.Clip(req.Env), "CLAUDE_CODE_DISABLE_AUTO_MEMORY=1")
	}
	args, err := c.Args(req)
	if err != nil {
		if req.OnStart != nil {
			req.OnStart()
		}
		return Result{ExitCode: -1}, harnessErrorf("%v", err)
	}
	argv := append([]string{c.bin()}, args...)
	res, err := runProcess(ctx, argv, strings.NewReader(req.Prompt), req)
	if err != nil || res.TimedOut {
		return res, err
	}
	f, err := os.Open(req.StdoutPath)
	if err != nil {
		return res, err
	}
	defer f.Close()
	msg, parseErr := ParseClaudeOutput(f)
	if parseErr == nil && req.LastMsgPath != "" {
		if err := os.WriteFile(req.LastMsgPath, []byte(msg), 0o644); err != nil {
			return res, err
		}
	}
	if res.ExitCode != 0 {
		var reported *claudeResultError
		if errors.As(parseErr, &reported) {
			return res, harnessErrorf("claude exited with status %d: %s", res.ExitCode, reported.Msg)
		}
		return res, harnessErrorf("claude exited with status %d", res.ExitCode)
	}
	if parseErr != nil {
		return res, parseErr
	}
	res.FinalMessage = msg
	return res, nil
}

type claudeResult struct {
	Type    string `json:"type"`
	Subtype string `json:"subtype"`
	IsError bool   `json:"is_error"`
	Result  string `json:"result"`
	// StructuredOutput is the schema-validated object of a --json-schema call.
	StructuredOutput json.RawMessage `json:"structured_output"`
	// The API error fields only feed messages, so any JSON type is accepted.
	APIError       any `json:"api_error"`
	APIErrorStatus any `json:"api_error_status"`
}

// isResult also accepts an untyped object that carries a result subtype.
func (r claudeResult) isResult() bool {
	return r.Type == "result" || r.Type == "" && r.Subtype != ""
}

// describe returns the human-readable error detail of an error result.
func (r claudeResult) describe() string {
	var api []string
	if r.APIError != nil {
		api = append(api, fmt.Sprint(r.APIError))
	}
	if r.APIErrorStatus != nil {
		api = append(api, fmt.Sprintf("status %v", r.APIErrorStatus))
	}
	msg := truncate(strings.TrimSpace(r.Result), maxErrorText)
	if msg == "" {
		msg = fmt.Sprintf("error result (subtype %q)", r.Subtype)
	}
	if len(api) > 0 {
		msg += " (" + strings.Join(api, ", ") + ")"
	}
	return msg
}

// maxErrorText bounds the result text copied into an error message.
const maxErrorText = 1000

func truncate(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	return strings.ToValidUTF8(s[:limit], "") + "…"
}

// claudeResultError is a failure claude itself reported in a result event.
type claudeResultError struct{ HarnessError }

// ParseClaudeOutput returns the final message of the last "result" event in
// claude's --output-format json (one object) or stream-json (one event per
// line) output: its structured_output JSON when present and not null, else
// its result text. The structured output is returned verbatim so the verdict
// package still validates it strictly. An error result is reported as a
// harness error that carries claude's own message.
func ParseClaudeOutput(r io.Reader) (string, error) {
	br := bufio.NewReader(r)
	var last *claudeResult
	for {
		line, err := br.ReadBytes('\n')
		if line = bytes.TrimSpace(line); len(line) > 0 {
			var ev claudeResult
			if json.Unmarshal(line, &ev) == nil && ev.isResult() {
				last = &ev
			}
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return "", err
		}
	}
	switch {
	case last == nil:
		return "", harnessErrorf("claude output has no result event")
	case last.IsError || last.Subtype != "success":
		return "", &claudeResultError{HarnessError{Msg: "claude reported a failure: " + last.describe()}}
	}
	if out := bytes.TrimSpace(last.StructuredOutput); len(out) > 0 && !bytes.Equal(out, []byte("null")) {
		return string(out), nil
	}
	return last.Result, nil
}
