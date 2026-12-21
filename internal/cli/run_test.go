package cli

import (
	"bufio"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/vacuumware/gitomat/internal/app"
	"github.com/vacuumware/gitomat/internal/gittest"
	"github.com/vacuumware/gitomat/internal/runstate"
	"github.com/vacuumware/gitomat/internal/store"
)

const cliWorkflow = `---
schema_version: 1
name: quick
max_rounds: 1
steps:
  - {id: implement, type: agent, runner: codex}
  - {id: test, type: exec, cmd: ["test", "-f", "feature.txt"]}
  - {id: review, type: agent, runner: claude, readonly: true}
  - {id: approve, type: gate}
---

## implement
Implement it.

## review
Review it.
`

func newRunHarness(t *testing.T) *harness {
	t.Helper()
	h := newHarness(t)
	h.env["GM_ACTOR"] = "alice"
	repo := gittest.NewRepo(t, "demo", "main")
	gittest.WriteFile(t, repo, ".gitomat/workflows/quick.md", cliWorkflow)
	gittest.Git(t, repo, "add", ".gitomat")
	gittest.Git(t, repo, "commit", "--quiet", "-m", "Add workflow")
	for _, args := range [][]string{{"init", repo}, {"ticket", "new", "demo", "--title", "Feature", "--workflow", "quick"}} {
		if r := h.run(args...); r.code != 0 {
			t.Fatalf("%v: %s", args, r.stderr)
		}
	}
	return h
}

func TestRunNewAndStopCLI(t *testing.T) {
	h := newRunHarness(t)
	delete(h.env, "GM_ACTOR")
	for _, args := range [][]string{{"run", "new", "demo/ticket-001"}, {"run", "stop", "demo/ticket-001-run-001"}} {
		if r := h.run(append(args, "--json")...); r.code != 1 || r.errorCode(t) != "actor_required" {
			t.Fatalf("%v: exit %d %s", args, r.code, r.stdout)
		}
	}

	d := h.run("run", "new", "--actor", "assistant", "demo/ticket-001", "--json").data(t)
	if len(d) != 4 || d["project"] != "demo" || d["ticket_id"] != "ticket-001" || d["run_id"] != "ticket-001-run-001" || d["state"] != "queued" {
		t.Fatalf("run new = %v", d)
	}
	if r := h.run("run", "new", "demo/ticket-001", "--actor", "a", "--json"); r.code != 2 || r.errorCode(t) != "ticket_busy" {
		t.Fatalf("exit %d %s", r.code, r.stdout)
	}
	if r := h.run("ticket", "delete", "demo/ticket-001", "--json"); r.code != 2 || r.errorCode(t) != "ticket_has_active_run" {
		t.Fatalf("exit %d %s", r.code, r.stdout)
	}

	stop := []string{"run", "stop", "demo/ticket-001-run-001", "--actor", "a"}
	if r := h.run(stop...); r.code != 0 || r.stdout != "stopped demo/ticket-001-run-001\n" {
		t.Fatalf("exit %d %q %s", r.code, r.stdout, r.stderr)
	}
	d = h.run(append(stop, "--json")...).data(t)
	if len(d) != 3 || d["run_id"] != "ticket-001-run-001" || d["state"] != "cancelled" || d["idempotent"] != true {
		t.Fatalf("run stop = %v", d)
	}
	if r := h.run("run", "new", "demo/ticket-001", "--actor", "a"); r.stdout != "queued demo/ticket-001-run-002\n" {
		t.Fatalf("stdout = %q %s", r.stdout, r.stderr)
	}
	if r := h.run("run", "stop", "ticket-001-run-001", "--actor", "a", "--json"); r.code != 1 || r.errorCode(t) != "usage_error" {
		t.Fatalf("exit %d %s", r.code, r.stdout)
	}
	if r := h.run("run", "stop", "demo/ticket-001-run-009", "--actor", "a", "--json"); r.code != 1 || r.errorCode(t) != "not_found" {
		t.Fatalf("exit %d %s", r.code, r.stdout)
	}

	h.run(stop[0], stop[1], "demo/ticket-001-run-002", "--actor", "a")
	h.run("ticket", "delete", "demo/ticket-001")
	if r := h.run("run", "new", "demo/ticket-001", "--actor", "a", "--json"); r.code != 2 || r.errorCode(t) != "ticket_deleted" {
		t.Fatalf("exit %d %s", r.code, r.stdout)
	}
}

func TestUpRejectsBadListenAddress(t *testing.T) {
	h := newHarness(t)
	if r := h.run("up", "--listen", "0.0.0.0:0", "--json"); r.code != 1 || r.errorCode(t) != "validation_error" {
		t.Fatalf("exit %d %s", r.code, r.stdout)
	}
	h.env["GM_LISTEN"] = "192.0.2.1:80"
	if r := h.run("up", "--json"); r.code != 1 || r.errorCode(t) != "invalid_config" {
		t.Fatalf("exit %d %s", r.code, r.stdout)
	}
}

// TestUpRunsTicketToGate drives gm up with shell scripts standing in for the
// harness CLIs on PATH.
func TestUpRunsTicketToGate(t *testing.T) {
	h := newRunHarness(t)
	bin := t.TempDir()
	for name, script := range map[string]string{
		"codex":  "echo feature > feature.txt",
		"claude": `cat >/dev/null; echo '{"type":"result","subtype":"success","is_error":false,"result":"{\"verdict\":\"pass\",\"summary\":\"Good.\",\"findings\":[]}"}'`,
	} {
		body := "#!/bin/sh\nif [ \"$1\" = --version ]; then echo " + name + " 1.0; exit; fi\n" + script + "\n"
		if err := os.WriteFile(filepath.Join(bin, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))

	pr, pw := io.Pipe()
	exit := make(chan int, 1)
	go func() {
		code := Main([]string{"up", "--listen", "127.0.0.1:0", "--json"}, strings.NewReader(""), pw, io.Discard, func(k string) (string, bool) {
			v, ok := h.env[k]
			return v, ok
		})
		pw.Close()
		exit <- code
	}()
	out := bufio.NewReader(pr)
	line, err := out.ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	var ready struct {
		OK   bool
		Data upResult
	}
	if err := json.Unmarshal([]byte(line), &ready); err != nil || !ready.OK || ready.Data.PID != os.Getpid() {
		t.Fatalf("ready = %q, %v", line, err)
	}
	resp, err := http.Get("http://" + ready.Data.Listen + "/")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if r := h.run("up", "--listen", "127.0.0.1:0", "--json"); r.code != 1 || r.errorCode(t) != app.CodeDaemonRunning {
		t.Fatalf("second gm up: exit %d %s", r.code, r.stdout)
	}

	runID := h.run("run", "new", "demo/ticket-001", "--json").data(t)["run_id"].(string)
	st := store.New(h.state, func(string) string { return "" })
	var state runstate.State
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		events, err := st.ReadEvents("demo", runID)
		if err != nil {
			t.Fatal(err)
		}
		if state, err = runstate.Replay(events); err != nil {
			t.Fatal(err)
		}
		if state.Terminal() || state.Status == runstate.WaitingGate {
			break
		}
	}
	if state.Status != runstate.WaitingGate {
		t.Errorf("state = %+v", state)
	}

	if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	rest, _ := io.ReadAll(out)
	if code := <-exit; code != 0 || len(rest) != 0 {
		t.Fatalf("exit %d, extra stdout %q", code, rest)
	}
}
