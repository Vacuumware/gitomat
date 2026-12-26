package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vacuumware/gitomat/internal/app"
	"github.com/vacuumware/gitomat/internal/gittest"
	"github.com/vacuumware/gitomat/internal/store"
	"github.com/vacuumware/gitomat/internal/version"
)

type result struct {
	code           int
	stdout, stderr string
}

func (r result) envelope(t *testing.T) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(r.stdout), &m); err != nil {
		t.Fatalf("stdout is not one JSON object: %v\n%s", err, r.stdout)
	}
	return m
}

func (r result) errorCode(t *testing.T) string {
	t.Helper()
	m := r.envelope(t)
	if m["ok"] != false {
		t.Fatalf("expected ok=false: %s", r.stdout)
	}
	return m["error"].(map[string]any)["code"].(string)
}

type harness struct {
	t     *testing.T
	env   map[string]string
	state string
}

func newHarness(t *testing.T) *harness {
	state := filepath.Join(t.TempDir(), "state")
	return &harness{t: t, state: state, env: map[string]string{"GM_STATE_DIR": state, "HOME": t.TempDir()}}
}

func (h *harness) run(args ...string) result {
	var stdout, stderr bytes.Buffer
	code := Main(args, strings.NewReader(""), &stdout, &stderr, func(k string) (string, bool) {
		v, ok := h.env[k]
		return v, ok
	})
	return result{code, stdout.String(), stderr.String()}
}

func TestInitJSONRegistersRepo(t *testing.T) {
	h := newHarness(t)
	repo := gittest.NewRepo(t, "demo", "main")
	sha := gittest.Git(t, repo, "rev-parse", "HEAD")

	r := h.run("init", repo, "--json")
	if r.code != 0 {
		t.Fatalf("exit %d\nstdout %s\nstderr %s", r.code, r.stdout, r.stderr)
	}
	m := r.envelope(t)
	data := m["data"].(map[string]any)
	if m["ok"] != true || data["project"] != "demo" || data["branch"] != "main" ||
		data["branch_sha"] != sha || data["workflow_scaffolded"] != true || data["repo_path"] == "" {
		t.Fatalf("payload = %s", r.stdout)
	}
	if len(data) != 5 {
		t.Fatalf("init payload must have exactly 5 keys: %s", r.stdout)
	}
	if !strings.Contains(r.stderr, "Set the test step's run command") ||
		!strings.Contains(r.stderr, `git add .gitomat && git commit -m "Add gitomat workflow"`) {
		t.Fatalf("missing commit hint on stderr: %q", r.stderr)
	}

	c, err := store.New(h.state, func(string) string { return "" }).LoadConfig()
	if err != nil || c.Projects["demo"].Branch != "main" {
		t.Fatalf("config = %+v, %v", c, err)
	}
	if gittest.Git(t, repo, "rev-parse", "HEAD") != sha {
		t.Fatal("init committed")
	}
}

func TestInitPlainAndInterspersedFlags(t *testing.T) {
	h := newHarness(t)
	repo := gittest.NewRepo(t, "demo", "main")
	gittest.Git(t, repo, "branch", "release")

	r := h.run("init", "--name", "rel", repo, "--branch=release")
	if r.code != 0 {
		t.Fatalf("exit %d: %s", r.code, r.stderr)
	}
	for _, want := range []string{"project    rel\n", "repo_path  ", "branch     release ("} {
		if !strings.Contains(r.stdout, want) {
			t.Errorf("plain output missing %q:\n%s", want, r.stdout)
		}
	}
	if strings.Contains(r.stdout, "{") {
		t.Fatalf("plain output must not be JSON: %s", r.stdout)
	}

	// Global --json before the command word also works.
	r = h.run("--json", "init", repo, "--name", "demo")
	if r.code != 0 || r.envelope(t)["ok"] != true {
		t.Fatalf("exit %d: %s", r.code, r.stdout)
	}
}

func TestInitBareRepoCLI(t *testing.T) {
	h := newHarness(t)
	bare := gittest.NewBare(t, "demo.git", "main")
	r := h.run("init", bare, "--name", "demo", "--json")
	if r.code != 0 {
		t.Fatalf("exit %d: %s %s", r.code, r.stdout, r.stderr)
	}
	if data := r.envelope(t)["data"].(map[string]any); data["workflow_scaffolded"] != false {
		t.Fatalf("payload = %s", r.stdout)
	}
	if !strings.Contains(r.stderr, "push it here") {
		t.Fatalf("missing bare-repo hint: %q", r.stderr)
	}
}

func TestInitDefaultsToCurrentDirectory(t *testing.T) {
	h := newHarness(t)
	repo := gittest.NewRepo(t, "demo", "main")
	t.Chdir(repo)
	r := h.run("init", "--json")
	if r.code != 0 || r.envelope(t)["data"].(map[string]any)["project"] != "demo" {
		t.Fatalf("exit %d: %s %s", r.code, r.stdout, r.stderr)
	}
}

func TestInitFailures(t *testing.T) {
	h := newHarness(t)
	repo := gittest.NewRepo(t, "demo", "main")

	if r := h.run("init", repo, "--json"); r.code != 0 {
		t.Fatalf("first init failed: %s", r.stdout)
	}
	r := h.run("init", repo, "--json")
	if r.code != 1 || r.errorCode(t) != "project_exists" {
		t.Fatalf("duplicate: exit %d %s", r.code, r.stdout)
	}
	if !strings.Contains(r.stdout, "--name") {
		t.Fatalf("duplicate error should suggest --name: %s", r.stdout)
	}

	detached := gittest.NewRepo(t, "other", "main")
	gittest.Git(t, detached, "checkout", "--quiet", "--detach")
	r = h.run("init", detached, "--json")
	if r.code != 1 || r.errorCode(t) != "branch_required" {
		t.Fatalf("detached: exit %d %s", r.code, r.stdout)
	}
	r = h.run("init", detached)
	if r.code != 1 || !strings.Contains(r.stderr, "--branch") || r.stdout != "" {
		t.Fatalf("detached plain: exit %d stdout %q stderr %q", r.code, r.stdout, r.stderr)
	}

	r = h.run("init", t.TempDir(), "--json")
	if r.code != 1 || r.errorCode(t) != "not_found" {
		t.Fatalf("not a repo: exit %d %s", r.code, r.stdout)
	}
	r = h.run("init", repo, "--name", "x", "--branch", "nope", "--json")
	if r.code != 1 || r.errorCode(t) != "not_found" {
		t.Fatalf("missing branch: exit %d %s", r.code, r.stdout)
	}
	r = h.run("init", repo, "--name=", "--json")
	if r.code != 1 || r.errorCode(t) != "usage_error" {
		t.Fatalf("empty name: exit %d %s", r.code, r.stdout)
	}
	for _, args := range [][]string{
		{"init", repo, "--name", "--json"},
		{"init", repo, "--branch", "--name=x", "--json"},
		{"init", repo, "--name", "-h", "--json"},
		{"init", repo, "--json", "--name"},
	} {
		r = h.run(args...)
		if r.code != 1 || r.errorCode(t) != "usage_error" || !strings.Contains(r.stdout, "requires a value") {
			t.Fatalf("%v: exit %d %s", args, r.code, r.stdout)
		}
	}
	r = h.run("init", repo, "extra", "--json")
	if r.code != 1 || r.errorCode(t) != "usage_error" {
		t.Fatalf("extra arg: exit %d %s", r.code, r.stdout)
	}
}

func TestUsageErrors(t *testing.T) {
	h := newHarness(t)
	cases := [][]string{
		{},
		{"frobnicate"},
		{"approve", "demo/ticket-001-run-001", "--sha", "abcdef1"},
		{"revise", "demo/ticket-001-run-001"},
		{"update", "demo/ticket-001-run-001"},
		{"stop", "demo/ticket-001-run-001"},
		{"run"},
		{"ticket"},
		{"run", "frobnicate"},
		{"ticket", "frobnicate"},
		{"init", "--bogus"},
		{"init", "-x"},
		{"init", "--name"},
		{"init", "--json=yes"},
		{"init", "--name", "a", "--name", "b"},
		{"--name", "x", "init"},
		{"status", "--sha", "abc"},
		{"run", "approve", "demo/ticket-001-run-001", "--comment", "x"},
	}
	for _, args := range cases {
		r := h.run(append([]string{"--json"}, args...)...)
		if r.code != 1 {
			t.Errorf("%v: exit %d, want 1", args, r.code)
			continue
		}
		if code := r.errorCode(t); code != "usage_error" {
			t.Errorf("%v: code %s, want usage_error", args, code)
		}
		plain := h.run(args...)
		if plain.code != 1 || plain.stdout != "" || !strings.HasPrefix(plain.stderr, "gm: usage_error: ") {
			t.Errorf("%v plain: exit %d stdout %q stderr %q", args, plain.code, plain.stdout, plain.stderr)
		}
	}

	r := h.run("approve", "x")
	if !strings.Contains(r.stderr, `gm run approve`) {
		t.Errorf("top-level approve should point to gm run approve: %q", r.stderr)
	}
}

func TestHelp(t *testing.T) {
	h := newHarness(t)
	for _, args := range [][]string{{"--help"}, {"-h"}, {"run", "--help"}, {"ticket", "-h"}, {"init", "--help"}, {"-h", "run", "approve"}, {"status", "x", "-h"}} {
		r := h.run(args...)
		if r.code != 0 || !strings.Contains(r.stdout, "Usage:") {
			t.Errorf("%v: exit %d stdout %q stderr %q", args, r.code, r.stdout, r.stderr)
		}
	}
	r := h.run("--help")
	for _, want := range []string{"gm init", "gm ticket new", "gm status", "gm run approve", "gm up"} {
		if !strings.Contains(r.stdout, want) {
			t.Errorf("top-level help missing %q", want)
		}
	}
	r = h.run("run", "approve", "--help", "--json")
	if r.code != 0 || !strings.Contains(r.envelope(t)["data"].(map[string]any)["usage"].(string), "--sha") {
		t.Errorf("json help: %s", r.stdout)
	}
}

func TestWorkerGuard(t *testing.T) {
	for _, value := range []string{"1", ""} {
		t.Run("GM_WORKER_RUN="+value, func(t *testing.T) { testWorkerGuard(t, value) })
	}
}

func testWorkerGuard(t *testing.T, value string) {
	h := newHarness(t)
	h.env["GM_WORKER_RUN"] = value
	repo := gittest.NewRepo(t, "demo", "main")

	mutating := [][]string{
		{"init", repo},
		{"up"},
		{"ticket", "new", "demo", "--title", "x"},
		{"ticket", "delete", "demo/ticket-001"},
		{"ticket", "edit", "demo/ticket-001", "--milestone", "v0.3", "--actor", "op"},
		{"run", "new", "demo/ticket-001"},
		{"run", "revise", "demo/ticket-001-run-001", "--sha", "abcdef1", "--comment", "x"},
		{"run", "update", "demo/ticket-001-run-001", "--sha", "abcdef1"},
		{"run", "approve", "demo/ticket-001-run-001", "--sha", "abcdef1"},
		{"run", "stop", "demo/ticket-001-run-001"},
	}
	for _, args := range mutating {
		r := h.run(append(args, "--json")...)
		if r.code != 2 || r.errorCode(t) != "worker_forbidden" {
			t.Errorf("%v: exit %d %s", args, r.code, r.stdout)
		}
	}
	if _, err := os.Stat(h.state); !os.IsNotExist(err) {
		t.Fatal("guarded init must not create the state directory")
	}
	if _, err := os.Stat(filepath.Join(repo, ".gitomat")); !os.IsNotExist(err) {
		t.Fatal("guarded init must not scaffold")
	}

	// Read-only commands are not blocked by the guard.
	r := h.run("status", "--json")
	if r.code != 0 {
		t.Fatalf("status must not be worker-guarded: %s", r.stdout)
	}
}

func TestParseArgs(t *testing.T) {
	spec := flagSpec{"body": true, "all": false, "json": false, "help": false}
	p, err := parseArgs([]string{"a", "--body", "-", "b", "--all", "--", "--json", "-x"}, spec)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(p.positional, ",") != "a,b,--json,-x" || p.values["body"] != "-" || !p.bools["all"] || p.bools["json"] {
		t.Fatalf("parsed = %+v", p)
	}
	p, err = parseArgs([]string{"--body=x=y", "-"}, spec)
	if err != nil || p.values["body"] != "x=y" || p.positional[0] != "-" {
		t.Fatalf("parsed = %+v, %v", p, err)
	}
	if _, err := parseArgs([]string{"--body", "--all"}, spec); err == nil || !strings.Contains(err.Error(), "requires a value") {
		t.Fatalf("value flag swallowed a recognized flag: %v", err)
	}
	p, err = parseArgs([]string{"--body", "--unknown-text"}, spec)
	if err != nil || p.values["body"] != "--unknown-text" {
		t.Fatalf("unrecognized flag-like value: %+v, %v", p, err)
	}
	if !wantsJSON([]string{"x", "--json"}) || wantsJSON([]string{"--", "--json"}) {
		t.Fatal("wantsJSON")
	}
}

func TestVersion(t *testing.T) {
	h := newHarness(t)
	for _, args := range [][]string{{"version", "--json"}, {"--version", "--json"}, {"--json", "--version"}} {
		r := h.run(args...)
		if r.code != 0 {
			t.Fatalf("%v: exit %d\nstdout %s\nstderr %s", args, r.code, r.stdout, r.stderr)
		}
		m := r.envelope(t)
		data := m["data"].(map[string]any)
		if m["ok"] != true || data["version"] == "" {
			t.Fatalf("%v: payload = %s", args, r.stdout)
		}
		if d, present := data["dirty"]; present {
			if _, ok := d.(bool); !ok {
				t.Fatalf("%v: dirty must be a bool when recorded: %s", args, r.stdout)
			}
		}
	}

	for _, args := range [][]string{{"version"}, {"--version"}} {
		r := h.run(args...)
		if r.code != 0 || !strings.HasPrefix(r.stdout, "gm ") {
			t.Fatalf("%v: exit %d stdout %q", args, r.code, r.stdout)
		}
	}

	if r := h.run("version", "extra", "--json"); r.code != 1 || r.errorCode(t) != app.CodeUsage {
		t.Fatalf("extra argument: %s", r.stdout)
	}
	if r := h.run("ticket", "--version", "--json"); r.code == 0 {
		t.Fatalf("--version after a command word must be rejected: %s", r.stdout)
	}
	if r := h.run("--help"); !strings.Contains(r.stdout, "gm version") || !strings.Contains(r.stdout, "--version") {
		t.Fatalf("top usage misses version: %s", r.stdout)
	}

	h.env["GM_WORKER_RUN"] = "x"
	if r := h.run("--version"); r.code != 0 {
		t.Fatalf("version must work inside a worker run: exit %d %s", r.code, r.stderr)
	}
}

func TestVersionText(t *testing.T) {
	yes, no := true, false
	got := versionText(version.Info{Version: "v0.2.0", Commit: "abc123", CommitTime: "2026-12-21T06:38:11Z", Dirty: &yes, GoVersion: "go1.24.0"})
	want := "gm v0.2.0\ncommit:      abc123 (dirty)\ncommit time: 2026-12-21T06:38:11Z\ngo:          go1.24.0\n"
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
	for _, dirty := range []*bool{&no, nil} {
		if got := versionText(version.Info{Version: "v0.2.0", Commit: "abc123", Dirty: dirty}); got != "gm v0.2.0\ncommit:      abc123\n" {
			t.Fatalf("dirty=%v: %q", dirty, got)
		}
	}
	if got := versionText(version.Info{Version: "devel"}); got != "gm devel\n" {
		t.Fatalf("minimal: %q", got)
	}
}
