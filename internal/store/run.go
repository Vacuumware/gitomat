package store

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/vacuumware/gitomat/internal/ids"
)

// ErrRunExists is returned by CreateRunDir when the run ID is already taken.
var ErrRunExists = errors.New("run directory already exists")

func (s *Store) EventsPath(project, runID string) string {
	return filepath.Join(s.RunDir(project, runID), "events.jsonl")
}
func (s *Store) TicketSnapshotPath(project, runID string) string {
	return filepath.Join(s.RunDir(project, runID), "ticket.md")
}
func (s *Store) WorkflowSnapshotPath(project, runID string) string {
	return filepath.Join(s.RunDir(project, runID), "workflow.md")
}
func (s *Store) StepsDir(project, runID string) string {
	return filepath.Join(s.RunDir(project, runID), "steps")
}
func (s *Store) ArtifactsDir(project, runID string) string {
	return filepath.Join(s.RunDir(project, runID), "artifacts")
}

// WorktreePath is where the run's detached-HEAD worktree of the registered
// repo lives.
func (s *Store) WorktreePath(project, runID string) string {
	return filepath.Join(s.WorktreesDir(project), runID)
}

// WorktreePresent reports whether the run's worktree directory exists.
func (s *Store) WorktreePresent(project, runID string) (bool, error) {
	_, err := os.Lstat(s.WorktreePath(project, runID))
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

// LockRun acquires the run's run.lock. Callers must already hold project.lock.
func (s *Store) LockRun(project, runID string) (*Lock, error) {
	return AcquireLock(s.RunLockPath(project, runID))
}

// LockBranch acquires the project's branch.lock, which serializes landing.
// Callers must already hold project.lock and the landing run's run.lock.
func (s *Store) LockBranch(project string) (*Lock, error) {
	return AcquireLock(s.BranchLockPath(project))
}

// CreateRunDir reserves runID by creating runs/<run-id>/ exclusively, then
// creates its steps/ and artifacts/ subdirectories. It returns an error
// matching ErrRunExists if the directory already exists, so IDs are never
// reused even when a previous creation crashed half-way.
func (s *Store) CreateRunDir(project, runID string) error {
	if !ids.ValidRun(runID) {
		return fmt.Errorf("invalid run id %q", runID)
	}
	if err := os.MkdirAll(s.RunsDir(project), 0o755); err != nil {
		return err
	}
	dir := s.RunDir(project, runID)
	if err := os.Mkdir(dir, 0o755); err != nil {
		if errors.Is(err, os.ErrExist) {
			return fmt.Errorf("%s/%s: %w", project, runID, ErrRunExists)
		}
		return err
	}
	for _, sub := range []string{s.StepsDir(project, runID), s.ArtifactsDir(project, runID)} {
		if err := os.Mkdir(sub, 0o755); err != nil {
			return err
		}
	}
	return syncDir(s.RunsDir(project))
}
