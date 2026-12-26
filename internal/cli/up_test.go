package cli

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/vacuumware/gitomat/internal/app"
	"github.com/vacuumware/gitomat/internal/store"
)

// TestHelperUp is not a test of its own: the drain tests run the test binary
// with GM_TEST_HELPER_UP=1 so that gm up gets signals as its own process.
func TestHelperUp(t *testing.T) {
	if os.Getenv("GM_TEST_HELPER_UP") != "1" {
		t.Skip("runs only as the gm up subprocess of the drain tests")
	}
	os.Exit(Main([]string{"up", "--listen", "127.0.0.1:0", "--json"}, strings.NewReader(""), os.Stdout, os.Stderr, os.LookupEnv))
}

// lockedBuffer collects the stderr of a subprocess while tests read it.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

type upProcess struct {
	cmd       *exec.Cmd
	ready     upResult
	readyLine chan string
	stderr    *lockedBuffer
	exited    chan struct{}
}

// startUpProcess runs gm up in a subprocess like launchUpProcess and waits
// until it is ready.
func (h *harness) startUpProcess(bin string) *upProcess {
	h.t.Helper()
	p := h.launchUpProcess(bin)
	p.awaitReady(h.t)
	return p
}

// launchUpProcess runs gm up in a subprocess with the harness environment and
// bin, if set, first on PATH, without waiting for it to be ready. The GM_
// variables of the test's own environment are left out, so a test run inside
// a gm worker still works.
func (h *harness) launchUpProcess(bin string) *upProcess {
	h.t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestHelperUp$")
	env := []string{"GM_TEST_HELPER_UP=1"}
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "GM_") && !strings.HasPrefix(kv, "PATH=") && !strings.HasPrefix(kv, "HOME=") {
			env = append(env, kv)
		}
	}
	path := os.Getenv("PATH")
	if bin != "" {
		path = bin + ":" + path
	}
	env = append(env, "PATH="+path)
	for k, v := range h.env {
		env = append(env, k+"="+v)
	}
	cmd.Env = env
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		h.t.Fatal(err)
	}
	p := &upProcess{cmd: cmd, readyLine: make(chan string, 1), stderr: &lockedBuffer{}, exited: make(chan struct{})}
	cmd.Stderr = p.stderr
	if err := cmd.Start(); err != nil {
		h.t.Fatal(err)
	}
	go func() {
		out := bufio.NewReader(stdout)
		line, _ := out.ReadString('\n')
		p.readyLine <- line
		io.Copy(io.Discard, out)
		cmd.Wait()
		close(p.exited)
	}()
	h.t.Cleanup(func() {
		cmd.Process.Kill()
		<-p.exited
	})
	return p
}

// awaitReady waits for the readiness line of gm up.
func (p *upProcess) awaitReady(t *testing.T) {
	t.Helper()
	var line string
	select {
	case line = <-p.readyLine:
	case <-time.After(30 * time.Second):
		t.Fatalf("gm up never got ready; stderr %q", p.stderr.String())
	}
	var envelope struct {
		OK   bool
		Data upResult
	}
	if err := json.Unmarshal([]byte(line), &envelope); err != nil || !envelope.OK {
		t.Fatalf("ready = %q (%v), stderr %q", line, err, p.stderr.String())
	}
	p.ready = envelope.Data
}

func (p *upProcess) signal(t *testing.T, sig syscall.Signal) {
	t.Helper()
	if err := p.cmd.Process.Signal(sig); err != nil {
		t.Fatal(err)
	}
}

func (p *upProcess) running() bool {
	select {
	case <-p.exited:
		return false
	default:
		return true
	}
}

// wait waits for gm up to exit and returns its exit code.
func (p *upProcess) wait(t *testing.T) int {
	t.Helper()
	select {
	case <-p.exited:
		return p.cmd.ProcessState.ExitCode()
	case <-time.After(30 * time.Second):
		t.Fatalf("gm up did not exit; stderr %q", p.stderr.String())
		return -1
	}
}

func (h *harness) store() *store.Store {
	return store.New(h.state, func(k string) string { return h.env[k] })
}

// wantDaemonGone checks that gm up left neither its drain marker nor its lock.
func (h *harness) wantDaemonGone() {
	h.t.Helper()
	st := h.store()
	if _, err := os.Stat(st.DaemonDrainPath()); !errors.Is(err, os.ErrNotExist) {
		h.t.Errorf("drain marker after exit: %v", err)
	}
	l, err := store.TryLock(st.DaemonLockPath())
	if err != nil {
		h.t.Fatalf("daemon.lock after exit: %v", err)
	}
	l.Release()
}

const (
	drainHint      = "drain requested; press Ctrl-C or send SIGTERM again to force-stop\n"
	forceStopNote  = "force-stop requested\n"
	drainedExiting = "drained; exiting\n"
)

// waitStderr waits until gm up has written s to stderr.
func (p *upProcess) waitStderr(t *testing.T, s string) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); !strings.Contains(p.stderr.String(), s); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("stderr never showed %q: %q", s, p.stderr.String())
		}
	}
}

func TestUpDrainsOnFirstSignal(t *testing.T) {
	for _, sig := range []syscall.Signal{syscall.SIGTERM, syscall.SIGINT} {
		t.Run(sig.String(), func(t *testing.T) {
			h := newRunHarness(t)
			p := h.startUpProcess("")
			p.signal(t, sig)
			if code := p.wait(t); code != 0 {
				t.Fatalf("exit %d; stderr %q", code, p.stderr.String())
			}
			stderr := p.stderr.String()
			hint := strings.Index(stderr, drainHint)
			if hint < 0 || strings.Index(stderr, "draining: 0 executing runs\n") < hint ||
				strings.Count(stderr, "draining: ") != 1 || strings.Contains(stderr, forceStopNote) ||
				!strings.HasSuffix(stderr, drainedExiting) {
				t.Fatalf("stderr = %q", stderr)
			}
			h.wantDaemonGone()
		})
	}
}

func TestUpForceStopsOnSecondSignal(t *testing.T) {
	h := newRunHarness(t)
	pidFile := filepath.Join(t.TempDir(), "step.pid")
	p := h.startUpProcess(harnessBin(t, "echo $$ > '"+pidFile+"'; sleep 600", passingReview))
	const runID = "ticket-001-run-001"
	h.run("run", "new", "demo/ticket-001")
	h.waitRun(runID, "working")
	var pid int
	for deadline := time.Now().Add(10 * time.Second); pid == 0; time.Sleep(20 * time.Millisecond) {
		data, _ := os.ReadFile(pidFile)
		pid, _ = strconv.Atoi(strings.TrimSpace(string(data)))
		if pid == 0 && time.Now().After(deadline) {
			t.Fatal("the step never started")
		}
	}

	p.signal(t, syscall.SIGINT)
	p.waitStderr(t, drainHint)
	// Longer than one poll (1s): the drain waits for the executing run.
	time.Sleep(1500 * time.Millisecond)
	if !p.running() {
		t.Fatalf("gm up exited while a run was executing; stderr %q", p.stderr.String())
	}
	st := h.store()
	if _, err := store.TryLock(st.DaemonLockPath()); !errors.Is(err, store.ErrLocked) {
		t.Fatalf("daemon.lock while draining: %v", err)
	}

	p.signal(t, syscall.SIGTERM)
	if code := p.wait(t); code != 0 {
		t.Fatalf("exit %d; stderr %q", code, p.stderr.String())
	}
	if stderr := p.stderr.String(); !strings.Contains(stderr, forceStopNote) || strings.Contains(stderr, drainedExiting) {
		t.Fatalf("stderr = %q", stderr)
	}
	h.wantDaemonGone()
	for deadline := time.Now().Add(10 * time.Second); syscall.Kill(pid, 0) == nil; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("step process %d still running after the force-stop", pid)
		}
	}

	d, err := app.StartDaemon(t.Context(), st, func(k string) string { return h.env[k] }, app.DaemonOptions{})
	if err != nil {
		t.Fatal(err)
	}
	d.Close()
	if r := h.run("status", "demo/"+runID, "--json").data(t); r["state"] != "error" || r["reason"] != "interrupted" {
		t.Fatalf("run after restart = %v", r)
	}
}

func TestUpSignalsDuringStartup(t *testing.T) {
	for _, tc := range []struct {
		name    string
		signals []syscall.Signal
		drained bool
	}{
		{"one drains", []syscall.Signal{syscall.SIGTERM}, true},
		{"two force-stop", []syscall.Signal{syscall.SIGTERM, syscall.SIGINT}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newRunHarness(t)
			const runID = "ticket-001-run-001"
			h.run("run", "new", "demo/ticket-001")
			st := h.store()
			// Startup reconciliation waits for project.lock.
			project, err := st.LockProject("demo")
			if err != nil {
				t.Fatal(err)
			}
			defer project.Release()

			p := h.launchUpProcess(harnessBin(t, "echo feature > feature.txt", passingReview))
			// gm up registers its signals before it takes daemon.lock, and
			// takes daemon.lock before it reconciles.
			for deadline := time.Now().Add(10 * time.Second); !heldElsewhere(st.DaemonLockPath()); time.Sleep(20 * time.Millisecond) {
				if time.Now().After(deadline) {
					t.Fatalf("gm up never took daemon.lock; stderr %q", p.stderr.String())
				}
			}
			p.signal(t, tc.signals[0])
			p.waitStderr(t, drainHint)
			for _, sig := range tc.signals[1:] {
				p.signal(t, sig)
				p.waitStderr(t, forceStopNote)
			}
			if !p.running() {
				t.Fatalf("a signal during startup killed gm up; stderr %q", p.stderr.String())
			}

			project.Release()
			p.awaitReady(t)
			if code := p.wait(t); code != 0 {
				t.Fatalf("exit %d; stderr %q", code, p.stderr.String())
			}
			if stderr := p.stderr.String(); strings.HasSuffix(stderr, drainedExiting) != tc.drained {
				t.Fatalf("stderr = %q", stderr)
			}
			h.wantDaemonGone()
			if r := h.run("status", "demo/"+runID, "--json").data(t); r["state"] != "waiting" {
				t.Fatalf("run = %v", r)
			}
		})
	}
}

func TestCountSignals(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	forced, force := context.WithCancel(ctx)
	defer force()
	sig := make(chan os.Signal, 1)
	var log lockedBuffer
	drainRequested := make(chan struct{})
	done := make(chan struct{})
	go func() {
		countSignals(ctx, sig, &log, drainRequested, force)
		close(done)
	}()

	sig <- syscall.SIGTERM
	select {
	case <-drainRequested:
	case <-time.After(10 * time.Second):
		t.Fatal("the first signal did not request a drain")
	}
	if forced.Err() != nil {
		t.Fatal("the first signal forced a stop")
	}
	sig <- syscall.SIGINT
	select {
	case <-forced.Done():
	case <-time.After(10 * time.Second):
		t.Fatal("the second signal did not force a stop")
	}
	<-done
	if got := log.String(); got != drainHint+forceStopNote {
		t.Fatalf("log = %q", got)
	}
}

func TestForwardDrainHandlesPendingRequestBeforeReturning(t *testing.T) {
	drainRequested := make(chan struct{})
	close(drainRequested)
	calls := 0
	forwardDrain(context.Background(), drainRequested, func() { calls++ })
	if calls != 1 {
		t.Fatalf("drain called %d times before forwardDrain returned, want 1", calls)
	}
}

func TestForwardDrainForwardsLaterRequest(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	drainRequested := make(chan struct{})
	called := make(chan struct{}, 2)
	forwardDrain(ctx, drainRequested, func() { called <- struct{}{} })
	select {
	case <-called:
		t.Fatal("drain called before it was requested")
	case <-time.After(50 * time.Millisecond):
	}
	close(drainRequested)
	select {
	case <-called:
	case <-time.After(10 * time.Second):
		t.Fatal("drain not called for a later request")
	}
}

// heldElsewhere reports whether another holder keeps the lock at path over
// several checks, so a holder that takes it only for a moment does not count.
func heldElsewhere(path string) bool {
	for range 10 {
		l, err := store.TryLock(path)
		if err == nil {
			l.Release()
			return false
		}
		time.Sleep(50 * time.Millisecond)
	}
	return true
}

func TestUpWebMergeOutlivesDrain(t *testing.T) {
	h := newRunHarness(t)
	dir := t.TempDir()
	events := filepath.Join(dir, "events")
	hook := filepath.Join(dir, "notify")
	if err := os.WriteFile(hook, []byte("#!/bin/sh\ncat >> '"+events+"'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(h.state, "config.yaml")
	data, err := os.ReadFile(config)
	if err != nil {
		t.Fatal(err)
	}
	data = append(data, "notify:\n  command: [\""+hook+"\"]\n  on: [merged]\n"...)
	if err := os.WriteFile(config, data, 0o644); err != nil {
		t.Fatal(err)
	}

	p := h.startUpProcess(harnessBin(t, "echo feature > feature.txt", passingReview))
	const runID = "ticket-001-run-001"
	h.run("run", "new", "demo/ticket-001")
	head, _ := h.waitRun(runID, "passed")["head_sha"].(string)

	st := h.store()
	branch, err := store.TryLock(st.BranchLockPath("demo"))
	if err != nil {
		t.Fatal(err)
	}
	defer branch.Release()

	// The merge request is sent without the last byte of its body, so it is
	// in flight at the server but has not yet taken project.lock, which the
	// poll loop needs to reach the drained state. The server answers
	// "100 Continue" only once the handler reads the body, so waiting for it
	// guarantees the connection was accepted and is active before SIGTERM;
	// a connection still in the listen backlog would be dropped by Shutdown.
	conn, err := net.Dial("tcp", p.ready.Listen)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	reader := bufio.NewReader(conn)
	body := "sha=" + head
	header := "POST /projects/demo/runs/" + runID + "/merge HTTP/1.1\r\n" +
		"Host: " + p.ready.Listen + "\r\n" +
		"Origin: http://" + p.ready.Listen + "\r\n" +
		"Content-Type: application/x-www-form-urlencoded\r\n" +
		"Content-Length: " + strconv.Itoa(len(body)) + "\r\n" +
		"Expect: 100-continue\r\n" +
		"Connection: close\r\n\r\n"
	if _, err := io.WriteString(conn, header); err != nil {
		t.Fatal(err)
	}
	cont, err := http.ReadResponse(reader, nil)
	if err != nil {
		t.Fatal(err)
	}
	cont.Body.Close()
	if cont.StatusCode != http.StatusContinue {
		t.Fatalf("merge: status %d before the body", cont.StatusCode)
	}
	if _, err := io.WriteString(conn, body[:len(body)-1]); err != nil {
		t.Fatal(err)
	}

	p.signal(t, syscall.SIGTERM)
	// The poll loop has drained and srv.Shutdown has begun once the listener
	// refuses new connections.
	deadline := time.Now().Add(10 * time.Second)
	for {
		c, err := net.Dial("tcp", p.ready.Listen)
		if err != nil {
			break
		}
		c.Close()
		if time.Now().After(deadline) {
			t.Fatalf("the HTTP server never began shutting down; stderr %q", p.stderr.String())
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !p.running() {
		t.Fatalf("gm up exited while a merge was in flight; stderr %q", p.stderr.String())
	}

	if _, err := io.WriteString(conn, body[len(body)-1:]); err != nil {
		t.Fatal(err)
	}
	// The merge holds project.lock while it waits for branch.lock.
	deadline = time.Now().Add(10 * time.Second)
	for !heldElsewhere(st.ProjectLockPath("demo")) {
		if time.Now().After(deadline) {
			t.Fatal("the merge request never took project.lock")
		}
	}
	// Longer than one poll (1s) after the drain would otherwise have exited.
	time.Sleep(2 * time.Second)
	if !p.running() {
		t.Fatalf("gm up exited while a merge was in flight; stderr %q", p.stderr.String())
	}
	if _, err := store.TryLock(st.DaemonLockPath()); !errors.Is(err, store.ErrLocked) {
		t.Fatalf("daemon.lock while a merge is in flight: %v", err)
	}

	branch.Release()
	resp, err := http.ReadResponse(reader, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("merge: status %d", resp.StatusCode)
	}
	if code := p.wait(t); code != 0 {
		t.Fatalf("exit %d; stderr %q", code, p.stderr.String())
	}
	if stderr := p.stderr.String(); !strings.HasSuffix(stderr, "drained; exiting\n") {
		t.Fatalf("stderr = %q", stderr)
	}
	h.wantDaemonGone()
	if d := h.run("status", "demo/"+runID, "--json").data(t); d["state"] != "merged" {
		t.Fatalf("run = %v", d)
	}
	notified, err := os.ReadFile(events)
	if err != nil {
		t.Fatal(err)
	}
	// The poll loop had stopped before the merge landed, so this is the
	// final pass's notification.
	if n := strings.Count(string(notified), `"state":"merged"`); n != 1 {
		t.Fatalf("merged notified %d times: %q", n, notified)
	}
}

func TestStatusTextDaemonLine(t *testing.T) {
	const tail = " (exits when 0; queued runs start after restart)\n"
	for n, want := range map[int]string{
		0: "daemon: draining, 0 executing runs" + tail,
		1: "daemon: draining, 1 executing run" + tail,
		2: "daemon: draining, 2 executing runs" + tail,
	} {
		res := app.StatusResult{Daemon: app.DaemonStatus{Running: true, Draining: true, ExecutingRuns: n}}
		if got := statusText(res, false, false); got != want+"(no projects)\n" {
			t.Errorf("%d executing: %q", n, got)
		}
	}
	for _, d := range []app.DaemonStatus{{}, {Running: true}} {
		if got := statusText(app.StatusResult{Daemon: d}, false, false); got != "(no projects)\n" {
			t.Errorf("%+v: %q", d, got)
		}
	}
}

func TestStatusReportsDrainingDaemon(t *testing.T) {
	h := newRunHarness(t)
	d, err := app.StartDaemon(t.Context(), h.store(), func(k string) string { return h.env[k] }, app.DaemonOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if r := h.run("status"); strings.Contains(r.stdout, "daemon:") {
		t.Fatalf("daemon line without a drain: %q", r.stdout)
	}
	d.Drain()
	if r := h.run("status", "demo"); !strings.HasPrefix(r.stdout, "daemon: draining, 0 executing runs (exits when 0; queued runs start after restart)\nproject ") {
		t.Fatalf("stdout = %q", r.stdout)
	}
	daemon := h.run("status", "--json").data(t)["daemon"]
	if want := map[string]any{"running": true, "draining": true, "executing_runs": 0.0}; !jsonEqual(daemon, want) {
		t.Fatalf("daemon = %v", daemon)
	}
}

func jsonEqual(a, b any) bool {
	x, err1 := json.Marshal(a)
	y, err2 := json.Marshal(b)
	return err1 == nil && err2 == nil && bytes.Equal(x, y)
}
