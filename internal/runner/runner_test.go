package runner

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

func newRequest(t *testing.T) Request {
	t.Helper()
	dir := t.TempDir()
	wt := filepath.Join(dir, "wt")
	if err := os.Mkdir(wt, 0o755); err != nil {
		t.Fatal(err)
	}
	return Request{
		Worktree:     wt,
		ArtifactsDir: dir,
		StdoutPath:   filepath.Join(dir, "step.stdout"),
		StderrPath:   filepath.Join(dir, "step.stderr"),
		LastMsgPath:  filepath.Join(dir, "step.last.txt"),
		Timeout:      time.Minute,
		KillGrace:    2 * time.Second,
		Env:          []string{"GM_WORKER_RUN=1", "GM_RUN_ID=ticket-001-run-001"},
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// writeScript writes an executable shell script and returns its path.
func writeScript(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "fake")
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"+body), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

// waitDead waits until the process with pid no longer exists.
func waitDead(t *testing.T, pid int) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if err := syscall.Kill(pid, 0); errors.Is(err, syscall.ESRCH) {
			return
		}
	}
	syscall.Kill(pid, syscall.SIGKILL)
	t.Fatalf("process %d is still alive", pid)
}

// waitPID waits for a PID file written by a test script.
func waitPID(t *testing.T, path string) int {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		data, err := os.ReadFile(path)
		if err == nil && strings.HasSuffix(string(data), "\n") {
			pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
			if err != nil {
				t.Fatal(err)
			}
			return pid
		}
	}
	t.Fatalf("no pid file %s", path)
	return 0
}

func TestExecStreamsOutputAndEnv(t *testing.T) {
	req := newRequest(t)
	var starts atomic.Int32
	req.OnStart = func() { starts.Add(1) }
	res, err := Exec{Argv: []string{"sh", "-c", `echo "out $GM_RUN_ID $GM_WORKER_RUN"; pwd; echo err >&2; exit 3`}}.Run(context.Background(), req)
	if err != nil || res.ExitCode != 3 || res.TimedOut || res.Duration <= 0 {
		t.Fatalf("res = %+v, %v", res, err)
	}
	if out := readFile(t, req.StdoutPath); out != "out ticket-001-run-001 1\n"+req.Worktree+"\n" {
		t.Fatalf("stdout = %q", out)
	}
	if readFile(t, req.StderrPath) != "err\n" {
		t.Fatal("stderr not captured")
	}
	if starts.Load() != 1 {
		t.Fatalf("OnStart called %d times", starts.Load())
	}
}

func TestExecStartFailureCallsOnStart(t *testing.T) {
	req := newRequest(t)
	var starts atomic.Int32
	req.OnStart = func() { starts.Add(1) }
	_, err := Exec{Argv: []string{filepath.Join(t.TempDir(), "missing")}}.Run(context.Background(), req)
	if err == nil || starts.Load() != 1 {
		t.Fatalf("err = %v, starts = %d", err, starts.Load())
	}
	if _, err := (Exec{}).Run(context.Background(), req); err == nil || starts.Load() != 2 {
		t.Fatalf("empty argv: err = %v, starts = %d", err, starts.Load())
	}
}

func TestStopKillsGrandchildren(t *testing.T) {
	req := newRequest(t)
	pidFile := filepath.Join(req.ArtifactsDir, "grandchild.pid")
	ctx, cancel := context.WithCancel(context.Background())
	type outcome struct {
		res Result
		err error
	}
	done := make(chan outcome, 1)
	go func() {
		res, err := Exec{Argv: []string{"sh", "-c", `sleep 300 & echo $! > "$0"; wait`, pidFile}}.Run(ctx, req)
		done <- outcome{res, err}
	}()
	pid := waitPID(t, pidFile)
	cancel()
	o := <-done
	if !errors.Is(o.err, context.Canceled) || o.res.TimedOut {
		t.Fatalf("res = %+v, err = %v", o.res, o.err)
	}
	waitDead(t, pid)
}

func TestTimeoutKillsProcessGroup(t *testing.T) {
	req := newRequest(t)
	req.Timeout = 300 * time.Millisecond
	pidFile := filepath.Join(req.ArtifactsDir, "grandchild.pid")
	res, err := Exec{Argv: []string{"sh", "-c", `sleep 300 & echo $! > "$0"; wait`, pidFile}}.Run(context.Background(), req)
	if err != nil || !res.TimedOut {
		t.Fatalf("res = %+v, %v", res, err)
	}
	waitDead(t, waitPID(t, pidFile))
}

func TestLeftoverGroupMembersKilledAfterExit(t *testing.T) {
	req := newRequest(t)
	pidFile := filepath.Join(req.ArtifactsDir, "grandchild.pid")
	res, err := Exec{Argv: []string{"sh", "-c", `sleep 300 >/dev/null 2>&1 & echo $! > "$0"; exit 0`, pidFile}}.Run(context.Background(), req)
	if err != nil || res.ExitCode != 0 {
		t.Fatalf("res = %+v, %v", res, err)
	}
	waitDead(t, waitPID(t, pidFile))
}

func TestParseClaudeOutputFixtures(t *testing.T) {
	cases := []struct {
		file, want string
		harness    bool
	}{
		{"claude_json_success.json", `{"verdict":"pass","summary":"Looks good.","findings":[]}`, false},
		{"claude_stream_success.jsonl", "Implemented the feature and added tests.", false},
		{"claude_is_error.json", "", true},
		{"claude_max_turns.jsonl", "", true},
		{"claude_no_result.jsonl", "", true},
		{"claude_usage_limit.json", "", true},
	}
	for _, c := range cases {
		f, err := os.Open(filepath.Join("testdata", c.file))
		if err != nil {
			t.Fatal(err)
		}
		got, err := ParseClaudeOutput(f)
		f.Close()
		if c.harness {
			if !errors.Is(err, ErrHarness) {
				t.Errorf("%s: err = %v, want ErrHarness", c.file, err)
			}
			continue
		}
		if err != nil || got != c.want {
			t.Errorf("%s: got %q, %v", c.file, got, err)
		}
	}
}

func TestClaudeArgs(t *testing.T) {
	ro := strings.Join(Claude{}.Args(Request{ReadOnly: true, Model: "m1"}), " ")
	if ro != "-p --tools Read,Grep,Glob --permission-mode dontAsk --strict-mcp-config --setting-sources user --no-session-persistence --output-format json --model m1" {
		t.Fatalf("read-only args = %q", ro)
	}
	rw := strings.Join(Claude{}.Args(Request{}), " ")
	if rw != "-p --output-format stream-json --verbose --permission-mode acceptEdits" {
		t.Fatalf("write args = %q", rw)
	}
	ro = strings.Join(Claude{}.Args(Request{ReadOnly: true, RunArtifactsDir: "/runs/r1/artifacts", ArtifactsDir: "/runs/r1/artifacts/e-r1-a1"}), " ")
	if ro != "-p --tools Read,Grep,Glob --permission-mode dontAsk --strict-mcp-config --setting-sources user --no-session-persistence --output-format json --add-dir /runs/r1/artifacts" {
		t.Fatalf("read-only args with run artifacts = %q", ro)
	}
	rw = strings.Join(Claude{}.Args(Request{RunArtifactsDir: "/runs/r1/artifacts", ArtifactsDir: "/runs/r1/artifacts"}), " ")
	if rw != "-p --output-format stream-json --verbose --permission-mode acceptEdits" {
		t.Fatalf("write args with run artifacts = %q", rw)
	}
}

// fakeClaude prints a captured fixture after recording its args, stdin, and
// auto memory switch.
func fakeClaude(t *testing.T, fixture string, exit int) (Claude, string) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", fixture))
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	fix := filepath.Join(dir, "fixture")
	if err := os.WriteFile(fix, data, 0o644); err != nil {
		t.Fatal(err)
	}
	rec := filepath.Join(dir, "rec")
	bin := writeScript(t, `echo "$@" > `+rec+`.args
cat > `+rec+`.stdin
echo "$CLAUDE_CODE_DISABLE_AUTO_MEMORY" > `+rec+`.memory
cat `+fix+`
exit `+strconv.Itoa(exit)+"\n")
	return Claude{Bin: bin}, rec
}

func TestClaudeRunWithCapturedOutput(t *testing.T) {
	c, rec := fakeClaude(t, "claude_json_success.json", 0)
	req := newRequest(t)
	req.ReadOnly = true
	req.Prompt = "review this diff"
	res, err := c.Run(context.Background(), req)
	if err != nil || res.FinalMessage != `{"verdict":"pass","summary":"Looks good.","findings":[]}` {
		t.Fatalf("res = %+v, %v", res, err)
	}
	if readFile(t, rec+".stdin") != "review this diff" {
		t.Fatal("prompt not passed on stdin")
	}
	if args := readFile(t, rec+".args"); !strings.Contains(args, "--tools Read,Grep,Glob --permission-mode dontAsk") {
		t.Fatalf("args = %q", args)
	}
	if readFile(t, req.LastMsgPath) != res.FinalMessage {
		t.Fatal("final message not written to last.txt")
	}
}

func TestClaudeReadOnlyDisablesAutoMemory(t *testing.T) {
	t.Setenv("CLAUDE_CODE_DISABLE_AUTO_MEMORY", "")
	for readOnly, want := range map[bool]string{true: "1\n", false: "\n"} {
		c, rec := fakeClaude(t, "claude_json_success.json", 0)
		req := newRequest(t)
		req.ReadOnly = readOnly
		if _, err := c.Run(context.Background(), req); err != nil {
			t.Fatal(err)
		}
		if got := readFile(t, rec+".memory"); got != want {
			t.Errorf("read-only %t: CLAUDE_CODE_DISABLE_AUTO_MEMORY = %q, want %q", readOnly, got, want)
		}
	}
}

func TestClaudeRunFailuresAreHarnessErrors(t *testing.T) {
	for _, c := range []struct {
		fixture string
		exit    int
	}{
		{"claude_is_error.json", 0},
		{"claude_max_turns.jsonl", 0},
		{"claude_json_success.json", 1},
	} {
		cl, _ := fakeClaude(t, c.fixture, c.exit)
		req := newRequest(t)
		req.ReadOnly = true
		res, err := cl.Run(context.Background(), req)
		if !errors.Is(err, ErrHarness) || res.FinalMessage != "" {
			t.Errorf("%s exit %d: res = %+v, err = %v", c.fixture, c.exit, res, err)
		}
	}
}

func TestClaudeUsageLimitMessage(t *testing.T) {
	cl, _ := fakeClaude(t, "claude_usage_limit.json", 1)
	req := newRequest(t)
	req.ReadOnly = true
	res, err := cl.Run(context.Background(), req)
	if !errors.Is(err, ErrHarness) || res.ExitCode != 1 || res.FinalMessage != "" {
		t.Fatalf("res = %+v, err = %v", res, err)
	}
	for _, want := range []string{"status 1", "You've hit your 5-hour limit · resets 2:40am (UTC)", "usage_limit_reached", "429"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not contain %q", err, want)
		}
	}
}

func TestCodexArgs(t *testing.T) {
	req := Request{Worktree: "/wt", Prompt: "do it", LastMsgPath: "/s/last.txt", ArtifactsDir: "/a", Model: "m"}
	if got := strings.Join(Codex{}.Args(req), " "); got != "exec --sandbox workspace-write --ephemeral --add-dir /a -o /s/last.txt --model m -C /wt do it" {
		t.Fatalf("write args = %q", got)
	}
	req.ReadOnly, req.OutputSchemaPath, req.Model = true, "/s/schema.json", ""
	if got := strings.Join(Codex{}.Args(req), " "); got != "exec --sandbox read-only --ephemeral --ignore-user-config --output-schema /s/schema.json -o /s/last.txt -C /wt do it" {
		t.Fatalf("read-only args = %q", got)
	}
}

// fakeCodexScript writes msg to the -o file after recording args and stdin.
const fakeCodexScript = `rec="$FAKE_REC"
printf '%s\n' "$@" > "$rec.args"
cat > "$rec.stdin"
while [ $# -gt 0 ]; do
  if [ "$1" = "-o" ]; then out="$2"; fi
  shift
done
if [ -n "$FAKE_MSG" ]; then printf '%s' "$FAKE_MSG" > "$out"; fi
exit "${FAKE_EXIT:-0}"
`

func TestCodexRunReadsLastMessage(t *testing.T) {
	bin := writeScript(t, fakeCodexScript)
	rec := filepath.Join(t.TempDir(), "rec")
	req := newRequest(t)
	req.ReadOnly = true
	req.Prompt = "review"
	req.Env = append(req.Env, "FAKE_REC="+rec, `FAKE_MSG={"verdict":"fail","summary":"s","findings":[]}`)
	res, err := Codex{Bin: bin}.Run(context.Background(), req)
	if err != nil || res.FinalMessage != `{"verdict":"fail","summary":"s","findings":[]}` {
		t.Fatalf("res = %+v, %v", res, err)
	}
	if readFile(t, rec+".stdin") != "" {
		t.Fatal("stdin must be closed (/dev/null)")
	}
	args := strings.Split(strings.TrimSpace(readFile(t, rec+".args")), "\n")
	if args[len(args)-1] != "review" || args[len(args)-2] != req.Worktree || args[len(args)-3] != "-C" {
		t.Fatalf("args = %q", args)
	}

	req.Env = append(req.Env, "FAKE_MSG=", "FAKE_REC="+rec)
	os.Remove(req.LastMsgPath)
	if _, err := (Codex{Bin: bin}).Run(context.Background(), req); !errors.Is(err, ErrHarness) {
		t.Fatalf("missing final message: err = %v", err)
	}
	req.ReadOnly = false
	if _, err := (Codex{Bin: bin}).Run(context.Background(), req); err != nil {
		t.Fatalf("writable step without final message: %v", err)
	}
	req.Env = append(req.Env, "FAKE_EXIT=2")
	if _, err := (Codex{Bin: bin}).Run(context.Background(), req); !errors.Is(err, ErrHarness) {
		t.Fatalf("non-zero exit: err = %v", err)
	}
}

func TestCodexRejectsOversizedPrompt(t *testing.T) {
	req := newRequest(t)
	req.Prompt = strings.Repeat("x", maxArgPrompt+1)
	called := false
	req.OnStart = func() { called = true }
	if _, err := (Codex{Bin: "/nonexistent"}).Run(context.Background(), req); !errors.Is(err, ErrHarness) || !called {
		t.Fatalf("err = %v, OnStart called = %v", err, called)
	}
}

func TestFakeTimeout(t *testing.T) {
	req := newRequest(t)
	req.Timeout = 20 * time.Millisecond
	res, err := Fake{Label: "codex", Fn: func(ctx context.Context, _ Request) (Result, error) {
		<-ctx.Done()
		return Result{}, ctx.Err()
	}}.Run(context.Background(), req)
	if err != nil || !res.TimedOut {
		t.Fatalf("res = %+v, %v", res, err)
	}
}
