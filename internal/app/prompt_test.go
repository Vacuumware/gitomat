package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vacuumware/gitomat/internal/runner"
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
