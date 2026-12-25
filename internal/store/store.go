// Package store owns Gitomat's plain-text state directory: path layout,
// config.yaml, flock-based locks, and atomic file writes (spec §2.1–§2.3, §3.4).
package store

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// DefaultGitignore keeps machine-local files out of the state directory when
// the operator versions it with Git.
const DefaultGitignore = "locks/\n*.lock\nworktrees/\n"

// Store is a handle on a resolved state directory.
type Store struct {
	Root   string
	getenv func(string) string
}

// New returns a Store rooted at root. getenv supplies environment overrides
// (GM_LISTEN, GM_ALLOWED_ORIGIN) used when validating config.yaml.
func New(root string, getenv func(string) string) *Store {
	return &Store{Root: root, getenv: getenv}
}

// Getenv uses the same environment as config validation.
func (s *Store) Getenv(key string) string { return s.getenv(key) }

// Open resolves the state directory from the environment and returns a Store.
func Open(getenv func(string) string) (*Store, error) {
	root, err := ResolveRoot(getenv)
	if err != nil {
		return nil, err
	}
	return New(root, getenv), nil
}

// ResolveRoot returns $GM_STATE_DIR, else $XDG_STATE_HOME/gitomat, else
// ~/.local/state/gitomat, as an absolute path.
func ResolveRoot(getenv func(string) string) (string, error) {
	if dir := getenv("GM_STATE_DIR"); dir != "" {
		dir, err := ExpandHome(dir, getenv)
		if err != nil {
			return "", err
		}
		return filepath.Abs(dir)
	}
	// The XDG spec requires absolute paths; relative values are ignored.
	if xdg := getenv("XDG_STATE_HOME"); filepath.IsAbs(xdg) {
		return filepath.Join(xdg, "gitomat"), nil
	}
	home, err := homeDir(getenv)
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".local", "state", "gitomat"), nil
}

// ExpandHome replaces a leading "~/" (or a bare "~") with the home directory.
func ExpandHome(path string, getenv func(string) string) (string, error) {
	if path != "~" && !strings.HasPrefix(path, "~/") {
		return path, nil
	}
	home, err := homeDir(getenv)
	if err != nil {
		return "", err
	}
	return filepath.Join(home, strings.TrimPrefix(path, "~")), nil
}

func homeDir(getenv func(string) string) (string, error) {
	if home := getenv("HOME"); home != "" {
		return home, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("cannot determine home directory: %w", err)
	}
	return home, nil
}

func (s *Store) ConfigPath() string     { return filepath.Join(s.Root, "config.yaml") }
func (s *Store) ConfigLockPath() string { return filepath.Join(s.Root, "config.lock") }
func (s *Store) DaemonLockPath() string { return filepath.Join(s.Root, "locks", "daemon.lock") }

// DaemonDrainPath is the marker that exists while the gm up holding
// daemon.lock is draining. Without a live daemon it means nothing.
func (s *Store) DaemonDrainPath() string {
	return filepath.Join(s.Root, "locks", "daemon.draining")
}

func (s *Store) ProjectDir(project string) string {
	return filepath.Join(s.Root, "projects", project)
}
func (s *Store) ProjectLockPath(project string) string {
	return filepath.Join(s.ProjectDir(project), "project.lock")
}
func (s *Store) BranchLockPath(project string) string {
	return filepath.Join(s.ProjectDir(project), "branch.lock")
}
func (s *Store) TicketsDir(project string) string {
	return filepath.Join(s.ProjectDir(project), "tickets")
}
func (s *Store) RunsDir(project string) string {
	return filepath.Join(s.ProjectDir(project), "runs")
}
func (s *Store) RunDir(project, runID string) string {
	return filepath.Join(s.RunsDir(project), runID)
}
func (s *Store) RunLockPath(project, runID string) string {
	return filepath.Join(s.RunDir(project, runID), "run.lock")
}
func (s *Store) WorktreesDir(project string) string {
	return filepath.Join(s.ProjectDir(project), "worktrees")
}

// EnsureRoot creates the state directory and writes the default .gitignore if
// none exists. An existing .gitignore is never overwritten.
func (s *Store) EnsureRoot() error {
	if err := os.MkdirAll(s.Root, 0o755); err != nil {
		return err
	}
	err := WriteFileExclusive(filepath.Join(s.Root, ".gitignore"), []byte(DefaultGitignore), 0o644)
	if errors.Is(err, os.ErrExist) {
		return nil
	}
	return err
}

// EnsureProjectDirs creates the empty tickets/ and runs/ directories of a project.
func (s *Store) EnsureProjectDirs(project string) error {
	for _, dir := range []string{s.TicketsDir(project), s.RunsDir(project)} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	return nil
}
