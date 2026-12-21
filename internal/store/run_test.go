package store

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestRunPaths(t *testing.T) {
	s := New("/state", env())
	run := "/state/projects/demo/runs/ticket-001-run-002"
	for got, want := range map[string]string{
		s.RunDir("demo", "ticket-001-run-002"):               run,
		s.EventsPath("demo", "ticket-001-run-002"):           run + "/events.jsonl",
		s.RunLockPath("demo", "ticket-001-run-002"):          run + "/run.lock",
		s.TicketSnapshotPath("demo", "ticket-001-run-002"):   run + "/ticket.md",
		s.WorkflowSnapshotPath("demo", "ticket-001-run-002"): run + "/workflow.md",
		s.StepsDir("demo", "ticket-001-run-002"):             run + "/steps",
		s.ArtifactsDir("demo", "ticket-001-run-002"):         run + "/artifacts",
		s.WorktreePath("demo", "ticket-001-run-002"):         "/state/projects/demo/worktrees/ticket-001-run-002",
		s.BranchLockPath("demo"):                             "/state/projects/demo/branch.lock",
	} {
		if got != want {
			t.Errorf("path = %s, want %s", got, want)
		}
	}
}

func TestCreateRunDir(t *testing.T) {
	s := New(t.TempDir(), env())
	if err := s.CreateRunDir("demo", "ticket-001-run-001"); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{s.StepsDir("demo", "ticket-001-run-001"), s.ArtifactsDir("demo", "ticket-001-run-001")} {
		if fi, err := os.Stat(d); err != nil || !fi.IsDir() {
			t.Errorf("missing dir %s: %v", d, err)
		}
	}
	if err := s.CreateRunDir("demo", "ticket-001-run-001"); !errors.Is(err, ErrRunExists) {
		t.Fatalf("second create: err = %v, want ErrRunExists", err)
	}
	for _, bad := range []string{"../x", "ticket-1-run-1", "", "ticket-001-run-001/../../x"} {
		if err := s.CreateRunDir("demo", bad); err == nil {
			t.Errorf("CreateRunDir(%q) accepted", bad)
		}
	}
}

func TestOpenArtifacts(t *testing.T) {
	const runID = "ticket-001-run-001"
	s := New(t.TempDir(), env())
	if err := s.CreateRunDir("demo", runID); err != nil {
		t.Fatal(err)
	}
	dir, err := s.OpenArtifacts("demo", runID)
	if err != nil {
		t.Fatal(err)
	}
	dir.Close()

	path := s.ArtifactsDir("demo", runID)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if _, err := s.OpenArtifacts("demo", runID); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("missing directory: err = %v, want ErrNotExist", err)
	}
	for _, target := range []string{t.TempDir(), "steps"} {
		if err := os.Symlink(target, path); err != nil {
			t.Fatal(err)
		}
		if _, err := s.OpenArtifacts("demo", runID); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("symlink to %s: err = %v, want ErrNotExist", target, err)
		}
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(path, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := s.OpenArtifacts("demo", runID); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("regular file: err = %v, want ErrNotExist", err)
	}
}

func TestWorktreePresent(t *testing.T) {
	s := New(t.TempDir(), env())
	if ok, err := s.WorktreePresent("demo", "ticket-001-run-001"); err != nil || ok {
		t.Fatalf("absent: %v, %v", ok, err)
	}
	if err := os.MkdirAll(s.WorktreePath("demo", "ticket-001-run-001"), 0o755); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.WorktreePresent("demo", "ticket-001-run-001"); err != nil || !ok {
		t.Fatalf("present: %v, %v", ok, err)
	}
}

func TestRunAndBranchLocks(t *testing.T) {
	s := New(t.TempDir(), env())
	rl, err := s.LockRun("demo", "ticket-001-run-001")
	if err != nil {
		t.Fatal(err)
	}
	defer rl.Release()
	if _, err := TryLock(s.RunLockPath("demo", "ticket-001-run-001")); !errors.Is(err, ErrLocked) {
		t.Fatalf("run.lock not held: %v", err)
	}
	bl, err := s.LockBranch("demo")
	if err != nil {
		t.Fatal(err)
	}
	defer bl.Release()
	if _, err := TryLock(filepath.Join(s.ProjectDir("demo"), "branch.lock")); !errors.Is(err, ErrLocked) {
		t.Fatalf("branch.lock not held: %v", err)
	}
}
