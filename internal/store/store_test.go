package store

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestResolveRoot(t *testing.T) {
	cases := []struct {
		env  func(string) string
		want string
	}{
		{env("GM_STATE_DIR", "/s", "XDG_STATE_HOME", "/x", "HOME", "/h"), "/s"},
		{env("GM_STATE_DIR", "~/st", "HOME", "/h"), "/h/st"},
		{env("XDG_STATE_HOME", "/x", "HOME", "/h"), "/x/gitomat"},
		{env("XDG_STATE_HOME", "relative", "HOME", "/h"), "/h/.local/state/gitomat"},
		{env("HOME", "/h"), "/h/.local/state/gitomat"},
	}
	for _, c := range cases {
		got, err := ResolveRoot(c.env)
		if err != nil || got != c.want {
			t.Errorf("ResolveRoot = %q, %v; want %q", got, err, c.want)
		}
	}
	got, err := ResolveRoot(env("GM_STATE_DIR", "rel"))
	if err != nil || !filepath.IsAbs(got) {
		t.Errorf("relative GM_STATE_DIR should become absolute, got %q, %v", got, err)
	}
}

func TestExpandHome(t *testing.T) {
	e := env("HOME", "/home/u")
	for in, want := range map[string]string{"~": "/home/u", "~/r": "/home/u/r", "/abs": "/abs", "rel": "rel", "~other/x": "~other/x"} {
		if got, err := ExpandHome(in, e); err != nil || got != want {
			t.Errorf("ExpandHome(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
}

func TestPaths(t *testing.T) {
	s := New("/st", env())
	checks := map[string]string{
		s.ConfigPath():                           "/st/config.yaml",
		s.ConfigLockPath():                       "/st/config.lock",
		s.DaemonLockPath():                       "/st/locks/daemon.lock",
		s.DaemonDrainPath():                      "/st/locks/daemon.draining",
		s.ProjectLockPath("p"):                   "/st/projects/p/project.lock",
		s.BranchLockPath("p"):                    "/st/projects/p/branch.lock",
		s.TicketsDir("p"):                        "/st/projects/p/tickets",
		s.RunLockPath("p", "ticket-001-run-001"): "/st/projects/p/runs/ticket-001-run-001/run.lock",
		s.WorktreesDir("p"):                      "/st/projects/p/worktrees",
	}
	for got, want := range checks {
		if got != want {
			t.Errorf("path %q, want %q", got, want)
		}
	}
}

func TestEnsureRootWritesGitignoreOnlyIfAbsent(t *testing.T) {
	s := New(filepath.Join(t.TempDir(), "state"), env())
	if err := s.EnsureRoot(); err != nil {
		t.Fatal(err)
	}
	gi := filepath.Join(s.Root, ".gitignore")
	data, err := os.ReadFile(gi)
	if err != nil || string(data) != DefaultGitignore {
		t.Fatalf(".gitignore = %q, %v", data, err)
	}

	custom := []byte("# mine\n")
	if err := os.WriteFile(gi, custom, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := s.EnsureRoot(); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(gi); string(data) != string(custom) {
		t.Fatalf("existing .gitignore was overwritten: %q", data)
	}
}

func TestEnsureProjectDirs(t *testing.T) {
	s := New(t.TempDir(), env())
	if err := s.EnsureProjectDirs("demo"); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{s.TicketsDir("demo"), s.RunsDir("demo")} {
		if fi, err := os.Stat(d); err != nil || !fi.IsDir() {
			t.Errorf("%s not created: %v", d, err)
		}
	}
}

func TestWriteFileAtomicReplaces(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "f")
	for _, content := range []string{"one", "two"} {
		if err := WriteFileAtomic(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		if data, _ := os.ReadFile(p); string(data) != content {
			t.Fatalf("content = %q, want %q", data, content)
		}
	}
	if fi, _ := os.Stat(p); fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %v", fi.Mode())
	}
	assertNoTempFiles(t, dir)
}

func TestWriteFileExclusive(t *testing.T) {
	p := filepath.Join(t.TempDir(), "f")
	if err := WriteFileExclusive(p, []byte("a"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := WriteFileExclusive(p, []byte("b"), 0o644); !errors.Is(err, os.ErrExist) {
		t.Fatalf("err = %v, want ErrExist", err)
	}
	if data, _ := os.ReadFile(p); string(data) != "a" {
		t.Fatalf("content = %q", data)
	}
	assertNoTempFiles(t, filepath.Dir(p))
}

func TestWriteFileExclusivePublishesCompleteFile(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "f")
	data := []byte(strings.Repeat("x", 1<<20))
	if err := WriteFileExclusive(p, data, 0o600); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Size() != int64(len(data)) || fi.Mode().Perm() != 0o600 {
		t.Fatalf("size = %d, mode = %v", fi.Size(), fi.Mode())
	}
	assertNoTempFiles(t, dir)
}

func TestWriteFileExclusiveMissingDirLeavesNothing(t *testing.T) {
	p := filepath.Join(t.TempDir(), "missing", "f")
	if err := WriteFileExclusive(p, []byte("a"), 0o644); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("err = %v, want ErrNotExist", err)
	}
}

func TestTryLockAndRelease(t *testing.T) {
	p := filepath.Join(t.TempDir(), "locks", "daemon.lock")
	l, err := TryLock(p)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := TryLock(p); !errors.Is(err, ErrLocked) {
		t.Fatalf("second TryLock err = %v, want ErrLocked", err)
	}
	if err := l.Release(); err != nil {
		t.Fatal(err)
	}
	if err := l.Release(); err != nil {
		t.Fatalf("double release: %v", err)
	}
	l2, err := TryLock(p)
	if err != nil {
		t.Fatalf("TryLock after release: %v", err)
	}
	l2.Release()
}

func TestAcquireLockBlocksUntilReleased(t *testing.T) {
	p := filepath.Join(t.TempDir(), "project.lock")
	l, err := AcquireLock(p)
	if err != nil {
		t.Fatal(err)
	}
	got := make(chan *Lock)
	go func() {
		l2, err := AcquireLock(p)
		if err != nil {
			t.Error(err)
		}
		got <- l2
	}()
	select {
	case <-got:
		t.Fatal("AcquireLock returned while lock was held")
	case <-time.After(100 * time.Millisecond):
	}
	l.Release()
	select {
	case l2 := <-got:
		l2.Release()
	case <-time.After(5 * time.Second):
		t.Fatal("AcquireLock did not return after release")
	}
}

func TestScaffoldWorkflow(t *testing.T) {
	repo := t.TempDir()
	wrote, err := ScaffoldWorkflow(repo)
	if err != nil || !wrote {
		t.Fatalf("first scaffold = %v, %v", wrote, err)
	}
	p := filepath.Join(repo, ".gitomat", "workflows", "default.md")
	if data, _ := os.ReadFile(p); string(data) != StarterWorkflow {
		t.Fatal("default.md content mismatch")
	}

	os.WriteFile(p, []byte("custom"), 0o644)
	wrote, err = ScaffoldWorkflow(repo)
	if err != nil || wrote {
		t.Fatalf("second scaffold = %v, %v", wrote, err)
	}
	if data, _ := os.ReadFile(p); string(data) != "custom" {
		t.Fatal("existing workflow overwritten")
	}

	other := t.TempDir()
	os.MkdirAll(filepath.Join(other, ".gitomat", "workflows"), 0o755)
	if wrote, err := ScaffoldWorkflow(other); err != nil || wrote {
		t.Fatalf("existing empty workflows dir: %v, %v", wrote, err)
	}
	if _, err := os.Stat(filepath.Join(other, ".gitomat", "workflows", "default.md")); !os.IsNotExist(err) {
		t.Fatal("default.md must not be written when workflows dir exists")
	}
}

func TestScaffoldWorkflowRejectsSymlinkEscape(t *testing.T) {
	outside := t.TempDir()

	repo := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(repo, ".gitomat")); err != nil {
		t.Fatal(err)
	}
	if wrote, err := ScaffoldWorkflow(repo); err == nil || wrote {
		t.Fatalf("symlinked .gitomat: wrote=%v err=%v, want error", wrote, err)
	}

	repo = t.TempDir()
	if err := os.Mkdir(filepath.Join(repo, ".gitomat"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(repo, WorkflowsDir)); err != nil {
		t.Fatal(err)
	}
	if wrote, err := ScaffoldWorkflow(repo); err != nil || wrote {
		t.Fatalf("symlinked workflows/: wrote=%v err=%v, want skip", wrote, err)
	}

	if entries, _ := os.ReadDir(outside); len(entries) != 0 {
		t.Fatalf("scaffolding created files outside the checkout: %v", entries)
	}
}

func TestScaffoldWorkflowRejectsNonDirectoryParent(t *testing.T) {
	repo := t.TempDir()
	if err := os.WriteFile(filepath.Join(repo, ".gitomat"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if wrote, err := ScaffoldWorkflow(repo); err == nil || wrote {
		t.Fatalf("wrote=%v err=%v, want error", wrote, err)
	}
}
