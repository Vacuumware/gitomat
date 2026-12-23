package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vacuumware/gitomat/internal/runstate"
	"github.com/vacuumware/gitomat/internal/store"
)

const (
	queued   = `{"seq":1,"ts":"2026-12-01T10:00:00Z","event":"run_queued","project":"demo","ticket_id":"ticket-003","run_id":"ticket-003-run-001","base_sha":"a","head_sha":"a","detail":{"workflow":"default"}}`
	changed  = `{"seq":2,"ts":"2026-12-01T10:00:01Z","event":"change_started","project":"demo","ticket_id":"ticket-003","run_id":"ticket-003-run-001","commit_sha":"a","step":"implement","round":1}`
	finished = `{"seq":3,"ts":"2026-12-01T10:00:02Z","event":"change_finished","project":"demo","ticket_id":"ticket-003","run_id":"ticket-003-run-001","head_sha":"b","step":"implement","round":1}`
	started  = `{"seq":4,"ts":"2026-12-01T10:00:03Z","event":"evaluator_started","project":"demo","ticket_id":"ticket-003","run_id":"ticket-003-run-001","commit_sha":"b","step":"test","round":1,"detail":{"evaluator":"test"}}`
	verdict  = `{"seq":5,"ts":"2026-12-01T10:00:04Z","event":"evaluator_finished","project":"demo","ticket_id":"ticket-003","run_id":"ticket-003-run-001","commit_sha":"b","step":"test","round":1,"detail":{"evaluator":"test","outcome":"pass","summary":"the outcome was accepted"}}`
	decided  = `{"seq":6,"ts":"2026-12-01T10:00:05Z","event":"decision","project":"demo","ticket_id":"ticket-003","run_id":"ticket-003-run-001","commit_sha":"b","step":"test","round":1,"detail":{"outcome":"accepted","rule":"all_accepted"}}`
	errored  = `{"seq":2,"ts":"2026-12-01T10:00:01Z","event":"run_ended","project":"demo","ticket_id":"ticket-004","run_id":"ticket-004-run-001","reason":"interrupted","detail":{"outcome":"errored"}}`
	legacy   = `{"seq":1,"ts":"2025-12-01T10:00:00Z","event":"run_queued","project":"demo","ticket_id":"ticket-001","run_id":"ticket-001-run-001"}` + "\n" +
		`{"seq":2,"ts":"2025-12-01T10:00:01Z","event":"run_started","project":"demo","ticket_id":"ticket-001","run_id":"ticket-001-run-001"}` + "\n"
)

// gm is the project whose v0.1 runs are removed by default; other is a second
// project that reuses one of those run IDs for a v0.1 run.
const (
	gm    = "gitomat"
	other = "other"
)

// fixture writes a state directory with two v0.2 runs that use old names, a
// listed v0.2 run, three v0.1 runs in gm, a v0.1 run in other with the same
// ID as a gm one, and a notify.on with an old name.
func fixture(t *testing.T) *store.Store {
	t.Helper()
	st := store.New(t.TempDir(), func(string) string { return "" })
	write := func(path, content string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(st.EventsPath(gm, "ticket-003-run-001"), strings.Join([]string{queued, changed, finished, started, verdict, decided}, "\n")+"\n")
	write(st.TicketSnapshotPath(gm, "ticket-003-run-001"), "accepted stays in prose\n")
	write(st.EventsPath(gm, "ticket-004-run-001"), strings.Replace(queued, "ticket-003", "ticket-004", -1)+"\n"+errored+"\n")
	write(st.EventsPath(gm, "ticket-001-run-001"), legacy)
	write(st.EventsPath(gm, "ticket-002-run-001"), legacy)
	write(st.EventsPath(gm, "ticket-009-run-001"), legacy)
	write(st.EventsPath(gm, "ticket-014-run-001"), strings.Replace(queued, "ticket-003", "ticket-014", -1)+"\n")
	write(filepath.Join(st.WorktreesDir(gm), "ticket-002-run-001", "a.txt"), "kept\n")
	write(filepath.Join(st.TicketsDir(gm), "ticket-003.md"), "---\ntitle: accepted\n---\n")
	write(st.EventsPath(other, "ticket-001-run-001"), legacy)
	write(st.ConfigPath(), "notify:\n  command: [x]\n  on: [accepted, merged]\n")
	return st
}

func TestDryRunChangesNothing(t *testing.T) {
	st := fixture(t)
	before := snapshot(t, st.Root)
	var out strings.Builder
	remove := "gitomat/ticket-001-run-001,gitomat/ticket-002-run-001,gitomat/ticket-014-run-001,gitomat/ticket-017-run-001"
	if err := cli([]string{"-state", st.Root, "-remove", remove}, &out, noEnv); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"remove v0.1 run gitomat/ticket-001-run-001\n",
		"rename 1 outcome(s) in " + st.EventsPath(gm, "ticket-003-run-001") + "\n",
		"rename 1 outcome(s) in " + st.EventsPath(gm, "ticket-004-run-001") + "\n",
		"keep gitomat/ticket-002-run-001: v0.1, but its worktree still exists\n",
		"keep gitomat/ticket-014-run-001: listed, but its log is not v0.1\n",
		"keep gitomat/ticket-009-run-001: v0.1 but not listed; it shows as unreadable\n",
		"keep other/ticket-001-run-001: v0.1 but not listed; it shows as unreadable\n",
		"listed run gitomat/ticket-017-run-001 not found\n",
		`notify.on has "accepted", now "passed"`,
		"dry run: nothing changed",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, out.String())
		}
	}
	if after := snapshot(t, st.Root); !mapsEqual(before, after) {
		t.Error("a dry run changed the state directory")
	}
	if matches, _ := filepath.Glob(st.Root + ".backup-*"); len(matches) != 0 {
		t.Errorf("a dry run made a backup: %v", matches)
	}
}

func TestApply(t *testing.T) {
	st := fixture(t)
	before := snapshot(t, st.Root)
	var out strings.Builder
	if err := cli([]string{"-state", st.Root, "-apply"}, &out, noEnv); err != nil {
		t.Fatal(err)
	}

	matches, _ := filepath.Glob(st.Root + ".backup-*")
	if len(matches) != 1 || !strings.Contains(out.String(), "backup "+matches[0]+"\n") {
		t.Fatalf("backups %v, output:\n%s", matches, out.String())
	}
	if backup := snapshot(t, matches[0]); !mapsEqual(before, backup) {
		t.Error("the backup differs from the state directory before the migration")
	}

	if _, err := os.Stat(st.RunDir(gm, "ticket-001-run-001")); !os.IsNotExist(err) {
		t.Errorf("v0.1 run gitomat/ticket-001-run-001 is still there: %v", err)
	}
	for _, r := range []run{{gm, "ticket-002-run-001"}, {gm, "ticket-009-run-001"}, {other, "ticket-001-run-001"}} {
		if got := read(t, st.EventsPath(r.project, r.id)); got != legacy {
			t.Errorf("%s changed:\n%s", r, got)
		}
	}

	wantLog := strings.Join([]string{queued, changed, finished, started, verdict, strings.Replace(decided, `"outcome":"accepted"`, `"outcome":"passed"`, 1)}, "\n") + "\n"
	if got := read(t, st.EventsPath(gm, "ticket-003-run-001")); got != wantLog {
		t.Errorf("rewritten log:\n%s\nwant:\n%s", got, wantLog)
	}
	for id, want := range map[string]string{"ticket-003-run-001": runstate.Passed, "ticket-004-run-001": runstate.Error} {
		events, err := st.ReadEvents(gm, id)
		if err != nil {
			t.Fatal(err)
		}
		if s, err := runstate.Replay(events); err != nil || s.Status != want {
			t.Errorf("%s replays to %q, %v; want %q", id, s.Status, err, want)
		}
	}

	for _, path := range []string{
		st.TicketSnapshotPath(gm, "ticket-003-run-001"),
		filepath.Join(st.TicketsDir(gm), "ticket-003.md"),
		st.ConfigPath(),
	} {
		rel, _ := filepath.Rel(st.Root, path)
		if got := read(t, path); got != before[rel] {
			t.Errorf("%s changed to %q", rel, got)
		}
	}

	// A second run finds nothing left to do.
	out.Reset()
	if err := cli([]string{"-state", st.Root}, &out, noEnv); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "remove ") || strings.Contains(out.String(), "rename ") {
		t.Errorf("second run plans more changes:\n%s", out.String())
	}
}

func TestRefusals(t *testing.T) {
	st := fixture(t)
	worker := func(k string) string {
		if k == "GM_WORKER_RUN" {
			return "x"
		}
		return ""
	}
	if err := cli([]string{"-state", st.Root, "-apply"}, &strings.Builder{}, worker); err == nil || !strings.Contains(err.Error(), "GM_WORKER_RUN") {
		t.Errorf("inside a worker: %v", err)
	}

	lock, err := store.TryLock(st.DaemonLockPath())
	if err != nil {
		t.Fatal(err)
	}
	err = cli([]string{"-state", st.Root, "-apply"}, &strings.Builder{}, noEnv)
	lock.Release()
	if err == nil || !strings.Contains(err.Error(), "gm up is running") {
		t.Errorf("with gm up running: %v", err)
	}
	if matches, _ := filepath.Glob(st.Root + ".backup-*"); len(matches) != 0 {
		t.Errorf("a refused run made a backup: %v", matches)
	}
}

func TestRemoveNeedsProject(t *testing.T) {
	st := fixture(t)
	before := snapshot(t, st.Root)
	err := cli([]string{"-state", st.Root, "-apply", "-remove", "ticket-001-run-001"}, &strings.Builder{}, noEnv)
	if err == nil || !strings.Contains(err.Error(), "not project/run") {
		t.Errorf("a bare run ID was accepted: %v", err)
	}
	if after := snapshot(t, st.Root); !mapsEqual(before, after) {
		t.Error("a refused run changed the state directory")
	}
	if matches, _ := filepath.Glob(st.Root + ".backup-*"); len(matches) != 0 {
		t.Errorf("a refused run made a backup: %v", matches)
	}
}

func TestRemoveRefusesUnauthorizedRuns(t *testing.T) {
	for _, remove := range []string{
		"other/ticket-001-run-001",
		"gitomat/ticket-009-run-001",
		"gitomat/ticket-001-run-001,other/ticket-001-run-001",
	} {
		st := fixture(t)
		before := snapshot(t, st.Root)
		err := cli([]string{"-state", st.Root, "-apply", "-remove", remove}, &strings.Builder{}, noEnv)
		if err == nil || !strings.Contains(err.Error(), "not one of the known v0.1 runs") {
			t.Errorf("-remove %s was accepted: %v", remove, err)
		}
		if after := snapshot(t, st.Root); !mapsEqual(before, after) {
			t.Errorf("-remove %s changed the state directory", remove)
		}
		if matches, _ := filepath.Glob(st.Root + ".backup-*"); len(matches) != 0 {
			t.Errorf("-remove %s made a backup: %v", remove, matches)
		}
	}
}

// TestRefusesSymlinkedHistory covers history reached through a symlink below
// the state root, which the backup would hold only as a link.
func TestRefusesSymlinkedHistory(t *testing.T) {
	moveAndLink := func(t *testing.T, path string) {
		t.Helper()
		target := filepath.Join(t.TempDir(), "real")
		if err := os.Rename(path, target); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, path); err != nil {
			t.Fatal(err)
		}
	}
	for name, link := range map[string]func(st *store.Store) string{
		"projects dir": func(st *store.Store) string { return filepath.Join(st.Root, "projects") },
		"project dir":  func(st *store.Store) string { return filepath.Join(st.Root, "projects", gm) },
		"runs dir":     func(st *store.Store) string { return st.RunsDir(gm) },
		"run dir":      func(st *store.Store) string { return st.RunDir(gm, "ticket-001-run-001") },
		"events file":  func(st *store.Store) string { return st.EventsPath(gm, "ticket-003-run-001") },
	} {
		t.Run(name, func(t *testing.T) {
			st := fixture(t)
			path := link(st)
			moveAndLink(t, path)
			target, err := filepath.EvalSymlinks(path)
			if err != nil {
				t.Fatal(err)
			}
			before := snapshot(t, target)
			err = cli([]string{"-state", st.Root, "-apply"}, &strings.Builder{}, noEnv)
			if err == nil || !strings.Contains(err.Error(), "symlink "+path) {
				t.Errorf("history through a symlinked %s was migrated: %v", name, err)
			}
			if after := snapshot(t, target); !mapsEqual(before, after) {
				t.Errorf("history behind the symlinked %s changed", name)
			}
			if matches, _ := filepath.Glob(st.Root + ".backup-*"); len(matches) != 0 {
				t.Errorf("a refused run made a backup: %v", matches)
			}
		})
	}
}

func TestRenameOutcomeRefusesAmbiguousLines(t *testing.T) {
	line := `{"event":"decision","detail":{"outcome":"accepted","summary":"\"outcome\":\"accepted\""}}`
	if _, err := renameOutcome(line, "accepted", "passed"); err != nil {
		t.Fatalf("escaped text inside a string is not a second outcome: %v", err)
	}
	twice := `{"event":"decision","detail":{"outcome":"accepted","x":{"outcome":"accepted"}}}`
	if _, err := renameOutcome(twice, "accepted", "passed"); err == nil {
		t.Error("a line with two outcomes was rewritten")
	}
}

func TestBackupRefusesExistingTarget(t *testing.T) {
	root := t.TempDir()
	now := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	if err := os.Mkdir(root+".backup-20261223T100000Z", 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := backUp(root, now); err == nil {
		t.Error("backup overwrote an existing directory")
	}
}

func TestBackupCopiesSymlinkedRoot(t *testing.T) {
	st := fixture(t)
	link := filepath.Join(t.TempDir(), "gitomat")
	if err := os.Symlink(st.Root, link); err != nil {
		t.Fatal(err)
	}
	before := snapshot(t, st.Root)
	backup, err := backUp(link, time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	if backup != link+".backup-20261223T100000Z" {
		t.Errorf("backup at %s, want it beside %s", backup, link)
	}
	info, err := os.Lstat(backup)
	if err != nil || !info.IsDir() {
		t.Fatalf("backup is not a real directory: %v, %v", info, err)
	}
	if got := snapshot(t, backup); !mapsEqual(before, got) {
		t.Error("the backup of a symlinked root differs from the state it points to")
	}
}

func TestApplyThroughSymlinkedRootKeepsIndependentBackup(t *testing.T) {
	st := fixture(t)
	link := filepath.Join(t.TempDir(), "gitomat")
	if err := os.Symlink(st.Root, link); err != nil {
		t.Fatal(err)
	}
	before := snapshot(t, st.Root)
	if err := cli([]string{"-state", link, "-apply"}, &strings.Builder{}, noEnv); err != nil {
		t.Fatal(err)
	}
	matches, _ := filepath.Glob(link + ".backup-*")
	if len(matches) != 1 {
		t.Fatalf("backups %v", matches)
	}
	if info, err := os.Lstat(matches[0]); err != nil || !info.IsDir() {
		t.Fatalf("backup is not a real directory: %v, %v", info, err)
	}
	if got := snapshot(t, matches[0]); !mapsEqual(before, got) {
		t.Error("the backup does not hold the state as it was before the migration")
	}
	if _, err := os.Stat(st.RunDir(gm, "ticket-001-run-001")); !os.IsNotExist(err) {
		t.Errorf("the migration did not reach the real state: %v", err)
	}
}

func TestBackupRefusesTargetInsideRoot(t *testing.T) {
	root := t.TempDir()
	link := filepath.Join(root, "self")
	if err := os.Symlink(root, link); err != nil {
		t.Fatal(err)
	}
	if _, err := backUp(link, time.Now()); err == nil || !strings.Contains(err.Error(), "inside the state directory") {
		t.Errorf("backup inside the copied tree: %v", err)
	}
}

func noEnv(string) string { return "" }

// snapshot maps the path of every file below root, relative to root, to its
// content. Lock files are left out, because taking a lock creates them.
func snapshot(t *testing.T, root string) map[string]string {
	t.Helper()
	files := map[string]string{}
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || strings.HasSuffix(path, ".lock") {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		files[rel] = read(t, path)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func mapsEqual(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if w, ok := b[k]; !ok || w != v {
			return false
		}
	}
	return true
}

func read(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}
