package app

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/vacuumware/gitomat/internal/gitx"

	"github.com/vacuumware/gitomat/internal/workflow"
)

const verdictInstructions = `Review only; do not modify any file. Your final message must be exactly one JSON object of this form and nothing else:

{"verdict": "pass", "summary": "Short overall assessment.", "findings": [{"severity": "minor", "file": "main.go", "line": 42, "message": "..."}]}

- "verdict" is "pass" or "fail". A "pass" with any "blocker" finding counts as "fail".
- "summary" must not be empty. "findings" may be [].
- "severity" is "blocker", "major", "minor", or "nit". "message" must not be empty.
- No other keys are allowed.`

func (e *execution) prompt(ctx context.Context, s workflow.Evaluator, readonly bool, artifactsDir string) (string, error) {
	var b strings.Builder
	section := func(title, body string) {
		if b.Len() > 0 {
			b.WriteString("\n\n")
		}
		if title != "" {
			b.WriteString("## " + title + "\n\n")
		}
		b.WriteString(strings.TrimRight(body, "\n"))
	}
	section("", s.Prompt)
	section("Ticket", e.ticket)
	section("Run Context", fmt.Sprintf("run_id: %s\nbase_sha: %s\nhead_sha: %s\nGM_ARTIFACTS_DIR: %s",
		e.runID, e.queued.BaseSHA, e.state.HeadSHA, artifactsDir))
	if !readonly && e.state.PendingFeedback != "" {
		section("Change Context", e.state.PendingFeedback)
	}
	if readonly {
		if err := e.reviewSections(ctx, section); err != nil {
			return "", err
		}
		section("Verdict Format", verdictInstructions)
	}
	b.WriteString("\n")
	return promptText(b.String()), nil
}

// reviewSections lists the changed files and points the reviewer at the diff
// instead of embedding it: Codex takes its prompt as one process argument,
// which Linux caps at 128 KiB, and large diffs would exceed that.
func (e *execution) reviewSections(ctx context.Context, section func(title, body string)) error {
	base, head := e.queued.BaseSHA, e.state.HeadSHA
	if base == head {
		return nil
	}
	files, err := gitx.DiffNameStatus(ctx, e.repo, base, head)
	if err != nil {
		return err
	}
	section("Changed Files", files)
	section("Reading the Change", fmt.Sprintf(
		"Your working directory is a checkout of head_sha. Read the full change with:\n\n%s\n\nRead individual files as needed.",
		fenced("git diff "+base+".."+head)))
	return nil
}

// fenced wraps text in a code fence longer than any backtick run inside it.
func fenced(text string) string {
	fence := "```"
	for strings.Contains(text, fence) {
		fence += "`"
	}
	return fence + "\n" + strings.TrimRight(text, "\n") + "\n" + fence
}

// promptText drops NUL bytes, which cannot be passed as a process argument,
// and invalid UTF-8.
func promptText(s string) string {
	return strings.ToValidUTF8(strings.ReplaceAll(s, "\x00", ""), "\uFFFD")
}

// failureOutputLimit bounds the command output quoted after a failed check.
const failureOutputLimit = 4 * 1024

func (e *execution) execFailureContext(s *stepRun) string {
	outcome := fmt.Sprintf("exit code: %d", s.res.ExitCode)
	if s.res.TimedOut {
		outcome = fmt.Sprintf("timed out after %s", s.req.Timeout)
	}
	argv, _ := json.Marshal(s.Run)
	stdout := fileTail(s.req.StdoutPath, failureOutputLimit)
	stderr := fileTail(s.req.StderrPath, failureOutputLimit)
	// Each stream is guaranteed half of the limit, so neither can crowd out
	// the other, and may use what the other leaves free.
	stderr = tail(stderr, max(failureOutputLimit/2, failureOutputLimit-len(stdout)))
	stdout = tail(stdout, failureOutputLimit-len(stderr))
	return fmt.Sprintf("failing step: %s\ncommand: %s\n%s\n\nEnd of stdout:\n%s\n\nEnd of stderr:\n%s",
		s.ID, argv, outcome, fenced(stdout), fenced(stderr))
}

// tail returns the last limit bytes of s.
func tail(s string, limit int) string {
	return s[max(0, len(s)-limit):]
}

// fileTail returns the last limit bytes of a file, or "" if it is unreadable.
func fileTail(path string, limit int64) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	if fi, err := f.Stat(); err == nil && fi.Size() > limit {
		f.Seek(-limit, io.SeekEnd)
	}
	data, _ := io.ReadAll(io.LimitReader(f, limit))
	return string(data)
}
