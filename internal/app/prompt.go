package app

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/vacuumware/gitomat/internal/gitx"
	"github.com/vacuumware/gitomat/internal/verdict"
	"github.com/vacuumware/gitomat/internal/workflow"
)

const verdictInstructions = `Review only; do not modify any file. Your final message must be exactly one JSON object of this form and nothing else:

{"verdict": "pass", "summary": "Short overall assessment.", "findings": [{"severity": "minor", "file": "main.go", "line": 42, "message": "..."}]}

- "verdict" is "pass" or "fail". A "pass" with any "blocker" finding counts as "fail".
- "summary" must not be empty. "findings" may be [].
- "severity" is "blocker", "major", "minor", or "nit". "message" must not be empty.
- No other keys are allowed.`

// prompt builds the envelope of an agent step in the fixed order of spec §5.2.
func (e *execution) prompt(ctx context.Context, s workflow.Step, artifactsDir string) (string, error) {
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
		e.runID, e.queued.BaseSHA, e.head, artifactsDir))
	if comment := detailString(e.queued, "comment"); comment != "" {
		section("Revision Comment", fmt.Sprintf("From %s:\n\n%s\n\nLimit your changes to the requested revision.", e.queued.Actor, comment))
	}
	if e.failureContext != "" && !s.Readonly {
		section("Prior Failure Context", e.failureContext)
	}
	if s.Readonly {
		if prior, ok := e.priorReviews[s.ID]; ok && s.IncludePriorFindings {
			section("Prior Review Findings", priorReviewFindings(s.ID, prior))
		}
		if err := e.reviewSections(ctx, section); err != nil {
			return "", err
		}
		section("Verdict Format", verdictInstructions)
	}
	b.WriteString("\n")
	return promptText(b.String()), nil
}

// reviewSections adds the changes under review: the full diff, plus what
// changed since the parent run for a revision or an update.
func (e *execution) reviewSections(ctx context.Context, section func(title, body string)) error {
	base := e.queued.BaseSHA
	files, err := gitx.DiffNameStatus(ctx, e.repo, base, e.head)
	if err != nil {
		return err
	}
	section("Changed Files", files)
	diff, err := gitx.Diff(ctx, e.repo, base, e.head)
	if err != nil {
		return err
	}
	section("Full Diff (base_sha..head_sha)", fenced(diff))

	switch e.queued.ParentKind {
	case "revise":
		// A revision starts at its parent's head.
		diff, err := gitx.Diff(ctx, e.repo, e.queued.HeadSHA, e.head)
		if err != nil {
			return err
		}
		section("Changes Since the Parent Run", fenced(diff))
	case "update":
		parent, err := loadRun(e.d.st, e.project, e.queued.ParentRunID)
		if err != nil {
			return err
		}
		if parent == nil {
			return fmt.Errorf("parent run %s not found", e.queued.ParentRunID)
		}
		log, err := gitx.LogOneline(ctx, e.repo, parent.queued().BaseSHA, base)
		if err != nil {
			return err
		}
		section("Target Branch Changes Merged by This Update", log)
	}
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
	argv, _ := json.Marshal(s.Cmd)
	stdout := fileTail(s.req.StdoutPath, failureOutputLimit)
	stderr := fileTail(s.req.StderrPath, failureOutputLimit)
	// Each stream is guaranteed half of the limit, so neither can crowd out
	// the other, and may use what the other leaves free.
	stderr = tail(stderr, max(failureOutputLimit/2, failureOutputLimit-len(stdout)))
	stdout = tail(stdout, failureOutputLimit-len(stderr))
	return fmt.Sprintf("failing step: %s\ncommand: %s\n%s\n\nEnd of stdout:\n%s\n\nEnd of stderr:\n%s",
		s.ID, argv, outcome, fenced(stdout), fenced(stderr))
}

func priorReviewFindings(stepID string, prior priorReview) string {
	findings, _ := json.MarshalIndent(prior.verdict.Findings, "", "  ")
	return fmt.Sprintf("review step: %s\nround: %d\nverdict: %s\nsummary: %s\nfindings:\n%s",
		stepID, prior.round, prior.verdict.Verdict, prior.verdict.Summary, findings)
}

func reviewFailureContext(stepID string, v verdict.Verdict) string {
	findings, _ := json.MarshalIndent(v.Findings, "", "  ")
	return fmt.Sprintf("failing step: %s\nsummary: %s\nfindings:\n%s", stepID, v.Summary, findings)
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
