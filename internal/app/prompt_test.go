package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/vacuumware/gitomat/internal/gittest"
	"github.com/vacuumware/gitomat/internal/runner"
	"github.com/vacuumware/gitomat/internal/runstate"
)

func TestExecFailureContextSharesOutputLimit(t *testing.T) {
	t.Parallel()
	const half = failureOutputLimit / 2
	for name, c := range map[string]struct {
		stdout, stderr         int
		wantStdout, wantStderr int
	}{
		"stderr only":  {0, 3 * half, 0, 2 * half},
		"stdout only":  {3 * half, 0, 2 * half, 0},
		"both long":    {3 * half, 3 * half, half, half},
		"short stdout": {100, 3 * half, 100, 2*half - 100},
		"short stderr": {3 * half, 100, 2*half - 100, 100},
		"both short":   {100, 200, 100, 200},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			s := &stepRun{req: runner.Request{
				StdoutPath: filepath.Join(dir, "stdout"), StderrPath: filepath.Join(dir, "stderr"),
			}}
			for path, data := range map[string]string{
				s.req.StdoutPath: strings.Repeat("#", c.stdout),
				s.req.StderrPath: strings.Repeat("@", c.stderr),
			} {
				if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			got := (&execution{}).execFailureContext(s)
			if out, err := strings.Count(got, "#"), strings.Count(got, "@"); out != c.wantStdout || err != c.wantStderr {
				t.Fatalf("quoted %d bytes of stdout and %d of stderr, want %d and %d", out, err, c.wantStdout, c.wantStderr)
			}
		})
	}
}

func TestTailKeepsTheEnd(t *testing.T) {
	t.Parallel()
	if got := tail("first last", 4); got != "last" {
		t.Fatalf("tail = %q", got)
	}
}

func TestReviewPromptPointsAtDiffInsteadOfEmbeddingIt(t *testing.T) {
	t.Parallel()
	const codexArgLimit = 128*1024 - 1
	f := newRunFixture(t, `---
schema_version: 2
name: default
steps:
  - name: implement
    change: {runner: codex}
  - name: review
    check:
      - {id: first, runner: codex}
      - {id: second, runner: claude}
---
## implement
Implement it.
## first
Review it.
## second
Review it too.
`)
	const marker = "embedded-diff-line"
	line := strings.Repeat(marker+" ", 10) + "\n"
	var mu sync.Mutex
	prompts := map[string]string{}
	step := func(_ context.Context, req runner.Request) (runner.Result, error) {
		if !req.ReadOnly {
			for i := range 3 {
				gittest.WriteFile(t, req.Worktree, fmt.Sprintf("big%d.txt", i), strings.Repeat(line, codexArgLimit/len(line)))
			}
			return runner.Result{}, nil
		}
		mu.Lock()
		defer mu.Unlock()
		prompts[strings.SplitN(req.Prompt, "\n", 2)[0]] = req.Prompt
		return runner.Result{FinalMessage: passVerdict}, nil
	}
	r := f.execute(map[string]runner.Runner{
		"codex":  runner.Fake{Label: "codex", Fn: step},
		"claude": runner.Fake{Label: "claude", Fn: step},
	})
	if r.state.Status != runstate.Accepted {
		t.Fatal(eventNames(r))
	}
	rangeArg := r.state.BaseSHA + ".." + r.state.HeadSHA
	if diff := f.git("diff", rangeArg); len(diff) <= codexArgLimit {
		t.Fatalf("diff is only %d bytes", len(diff))
	}
	if len(prompts) != 2 {
		t.Fatalf("got %d distinct review prompts, want one per reviewer", len(prompts))
	}
	for _, p := range prompts {
		if len(p) > codexArgLimit/8 {
			t.Errorf("review prompt is %d bytes", len(p))
		}
		if strings.Contains(p, marker) {
			t.Error("review prompt embeds the diff")
		}
		if !strings.Contains(p, "\ngit diff "+rangeArg+"\n") {
			t.Errorf("review prompt lacks the diff command:\n%s", p)
		}
		if !strings.Contains(p, "## Changed Files\n\nA\tbig0.txt\nA\tbig1.txt\nA\tbig2.txt\n") {
			t.Errorf("review prompt lacks the changed files:\n%s", p)
		}
	}
}
