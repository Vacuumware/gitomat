// Package gittest builds throwaway Git repositories for tests.
package gittest

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vacuumware/gitomat/internal/gitx"
)

// Git runs git in dir with the isolated environment and fails the test on error.
func Git(t testing.TB, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = gitx.Env(os.Environ())
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

// NewRepo creates a checkout in a new temp directory named name, on branch
// with one initial commit.
func NewRepo(t testing.TB, name, branch string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	Git(t, dir, "init", "--quiet", "--initial-branch="+branch)
	WriteFile(t, dir, "README.md", "hello\n")
	Git(t, dir, "add", "README.md")
	Git(t, dir, "commit", "--quiet", "-m", "initial")
	return dir
}

// NewBare creates a bare clone of a fresh checkout in a temp directory named name.
func NewBare(t testing.TB, name, branch string) string {
	t.Helper()
	src := NewRepo(t, "src", branch)
	dir := filepath.Join(t.TempDir(), name)
	Git(t, src, "clone", "--quiet", "--bare", src, dir)
	return dir
}

// WriteFile writes content to rel inside dir, creating parent directories.
func WriteFile(t testing.TB, dir, rel, content string) {
	t.Helper()
	p := filepath.Join(dir, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}
