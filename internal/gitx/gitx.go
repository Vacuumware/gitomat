// Package gitx runs gm's own Git plumbing in an isolated environment (spec §4).
// These settings apply only to commands gm runs itself, never to agent or exec
// steps, which inherit the operator's normal environment.
package gitx

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path"
	"strings"
)

// Error is a failed Git invocation.
type Error struct {
	Args     []string
	ExitCode int
	Stderr   string
}

func (e *Error) Error() string {
	msg := strings.TrimSpace(e.Stderr)
	if msg == "" {
		msg = fmt.Sprintf("exit status %d", e.ExitCode)
	}
	return fmt.Sprintf("git %s: %s", strings.Join(e.Args, " "), msg)
}

var (
	ErrNotRepo        = errors.New("not a Git repository")
	ErrDetachedHead   = errors.New("HEAD is detached")
	ErrBranchNotFound = errors.New("branch not found")
)

// isolationArgs keep user hooks and commit signing out of gm's own commands.
var isolationArgs = []string{"-c", "commit.gpgSign=false", "-c", "core.hooksPath=/dev/null"}

// Env returns base with every inherited GIT_* variable removed and gm's
// isolation and identity variables added, so stray GIT_DIR/GIT_WORK_TREE,
// user config, or repository-local refs/replace/* cannot change results.
func Env(base []string) []string {
	env := make([]string, 0, len(base)+9)
	for _, kv := range base {
		if !strings.HasPrefix(kv, "GIT_") && !strings.HasPrefix(kv, "LC_ALL=") {
			env = append(env, kv)
		}
	}
	return append(env,
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_TERMINAL_PROMPT=0",
		"GIT_NO_REPLACE_OBJECTS=1",
		"LC_ALL=C",
		"GIT_AUTHOR_NAME=gitomat",
		"GIT_AUTHOR_EMAIL=gm@localhost",
		"GIT_COMMITTER_NAME=gitomat",
		"GIT_COMMITTER_EMAIL=gm@localhost",
	)
}

// Run executes git -C dir args... in the isolated environment and returns stdout.
func Run(ctx context.Context, dir string, args ...string) (string, error) {
	stdout, _, err := runWithStderr(ctx, dir, args...)
	return stdout, err
}

// runWithStderr is Run that also returns what a successful command wrote to
// stderr.
func runWithStderr(ctx context.Context, dir string, args ...string) (string, string, error) {
	full := append(append([]string{"-C", dir}, isolationArgs...), args...)
	cmd := exec.CommandContext(ctx, "git", full...)
	cmd.Env = Env(os.Environ())
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return stdout.String(), "", &Error{Args: args, ExitCode: exitErr.ExitCode(), Stderr: stderr.String()}
		}
		return "", "", err
	}
	return stdout.String(), stderr.String(), nil
}

func exitCode(err error) int {
	var gerr *Error
	if errors.As(err, &gerr) {
		return gerr.ExitCode
	}
	return -1
}

// Repo is a discovered Git repository. Path is the top-level directory of a
// checkout or the Git directory of a bare repository.
type Repo struct {
	Path string
	Bare bool
}

// Discover finds the repository containing dir. It returns ErrNotRepo if dir
// is not inside a checkout or bare repository.
func Discover(ctx context.Context, dir string) (Repo, error) {
	out, err := Run(ctx, dir, "rev-parse", "--is-bare-repository")
	if err != nil {
		if exitCode(err) > 0 {
			return Repo{}, fmt.Errorf("%s: %w", dir, ErrNotRepo)
		}
		return Repo{}, err
	}
	if strings.TrimSpace(out) == "true" {
		gitDir, err := Run(ctx, dir, "rev-parse", "--absolute-git-dir")
		if err != nil {
			return Repo{}, err
		}
		return Repo{Path: trimNewline(gitDir), Bare: true}, nil
	}
	top, err := Run(ctx, dir, "rev-parse", "--show-toplevel")
	if err != nil {
		if exitCode(err) > 0 {
			return Repo{}, fmt.Errorf("%s is inside a Git directory, not a work tree: %w", dir, ErrNotRepo)
		}
		return Repo{}, err
	}
	return Repo{Path: trimNewline(top)}, nil
}

// trimNewline removes only the line terminator Git appends to path output;
// paths may legitimately end in whitespace.
func trimNewline(s string) string {
	return strings.TrimSuffix(s, "\n")
}

// CurrentBranch returns the short name of the branch HEAD points to, or
// ErrDetachedHead if HEAD is detached.
func CurrentBranch(ctx context.Context, repo string) (string, error) {
	out, err := Run(ctx, repo, "symbolic-ref", "--quiet", "HEAD")
	if err != nil {
		if exitCode(err) == 1 {
			return "", ErrDetachedHead
		}
		return "", err
	}
	ref := strings.TrimSpace(out)
	name, ok := strings.CutPrefix(ref, "refs/heads/")
	if !ok {
		return "", fmt.Errorf("HEAD points to %s, not a branch: %w", ref, ErrDetachedHead)
	}
	return name, nil
}

// BranchSHA returns the commit refs/heads/<branch> points to, or
// ErrBranchNotFound if the branch does not exist. The ref is looked up with
// for-each-ref because rev-parse would apply revision-name disambiguation,
// letting a tag named refs/heads/<branch> stand in for a missing branch. Its
// pattern also matches refs below refs/heads/<branch>/, so only the line of
// the exact ref counts. for-each-ref skips a ref that is unreadable or points
// to a missing object, saying so only on stderr, so such a ref is an error
// rather than a missing branch.
func BranchSHA(ctx context.Context, repo, branch string) (string, error) {
	ref := "refs/heads/" + branch
	out, stderr, err := runWithStderr(ctx, repo, "for-each-ref", "--format=%(objectname) %(objecttype) %(refname)", ref)
	if err != nil {
		return "", err
	}
	for _, line := range strings.Split(out, "\n") {
		sha, rest, _ := strings.Cut(line, " ")
		kind, name, _ := strings.Cut(rest, " ")
		if name != ref {
			continue
		}
		if kind != "commit" {
			return "", fmt.Errorf("%s does not point to a commit but to a %s", ref, kind)
		}
		return sha, nil
	}
	if msg := strings.TrimSpace(stderr); msg != "" {
		return "", fmt.Errorf("%s cannot be read: %s", ref, msg)
	}
	return "", fmt.Errorf("%s: %w", ref, ErrBranchNotFound)
}

// ListFiles returns the paths of blobs directly inside dir in the tree of rev.
func ListFiles(ctx context.Context, repo, rev, dir string) ([]string, error) {
	out, err := Run(ctx, repo, "ls-tree", "-z", "--end-of-options", rev, "--", strings.TrimSuffix(dir, "/")+"/")
	if err != nil {
		return nil, err
	}
	var files []string
	for _, entry := range strings.Split(out, "\x00") {
		meta, name, ok := strings.Cut(entry, "\t")
		if !ok {
			continue
		}
		if fields := strings.Fields(meta); len(fields) == 3 && fields[1] == "blob" {
			files = append(files, name)
		}
	}
	return files, nil
}

// WorkflowFiles returns the .gitomat/workflows/*.md paths committed in rev.
func WorkflowFiles(ctx context.Context, repo, rev string) ([]string, error) {
	files, err := ListFiles(ctx, repo, rev, ".gitomat/workflows")
	if err != nil {
		return nil, err
	}
	var md []string
	for _, f := range files {
		if path.Ext(f) == ".md" {
			md = append(md, f)
		}
	}
	return md, nil
}
