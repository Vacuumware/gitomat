package store

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/vacuumware/gitomat/internal/ids"
)

// ErrRunExists is returned by CreateRunDir when the run ID is already taken.
var ErrRunExists = errors.New("run directory already exists")

const artifactsName = "artifacts"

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
	return filepath.Join(s.RunDir(project, runID), artifactsName)
}

// OpenArtifacts opens the run's artifacts directory for access confined to it.
// Agents can write there, so they may have replaced the directory itself with
// a symlink; anything but a real directory yields an error matching
// os.ErrNotExist.
func (s *Store) OpenArtifacts(project, runID string) (*os.Root, error) {
	run, err := os.OpenRoot(s.RunDir(project, runID))
	if err != nil {
		return nil, err
	}
	defer run.Close()
	entry, err := run.Lstat(artifactsName)
	if err != nil {
		return nil, err
	}
	notDir := &os.PathError{Op: "open", Path: s.ArtifactsDir(project, runID), Err: os.ErrNotExist}
	if !entry.IsDir() {
		return nil, notDir
	}
	dir, err := run.OpenRoot(artifactsName)
	if err != nil {
		return nil, err
	}
	// OpenRoot follows symlinks inside the run directory, so a directory
	// swapped after Lstat is only detectable by comparing what was opened.
	opened, err := dir.Stat(".")
	if err == nil && !os.SameFile(entry, opened) {
		err = notDir
	}
	if err != nil {
		dir.Close()
		return nil, err
	}
	return dir, nil
}

// CreateEvaluatorArtifacts creates the subdirectory name of the run's artifacts
// directory for one evaluator attempt. A change step can write to the parent,
// so any existing entry, even an empty directory or a symlink, is an error.
func (s *Store) CreateEvaluatorArtifacts(project, runID, name string) error {
	dir, err := s.OpenArtifacts(project, runID)
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Mkdir(name, 0o755)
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
			return fmt.Errorf("%s: %w", ids.Ref{Project: project, ID: runID}.Handle(), ErrRunExists)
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

// ListRunIDs returns the IDs of every run directory of a project, ordered by
// ticket number and then run number. It includes directories left without a
// run_queued event by a crash; readers must skip those.
func (s *Store) ListRunIDs(project string) ([]string, error) {
	entries, err := os.ReadDir(s.RunsDir(project))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	type numbered struct {
		id             string
		ticket, number uint64
	}
	var runs []numbered
	for _, e := range entries {
		if !e.IsDir() || !ids.ValidRun(e.Name()) {
			continue
		}
		ticket, number, err := runNumbers(e.Name())
		if err != nil {
			return nil, err
		}
		runs = append(runs, numbered{e.Name(), ticket, number})
	}
	sort.Slice(runs, func(i, j int) bool {
		if runs[i].ticket != runs[j].ticket {
			return runs[i].ticket < runs[j].ticket
		}
		return runs[i].number < runs[j].number
	})
	out := make([]string, len(runs))
	for i, r := range runs {
		out[i] = r.id
	}
	return out, nil
}

// TicketOfRun returns the ticket ID a run ID belongs to.
func TicketOfRun(runID string) string {
	ticket, _, _ := strings.Cut(runID, "-run-")
	return ticket
}

// NextRunID returns max existing run number + 1 for ticketID, counting run
// directories without events too, so IDs are never reused. Callers must hold
// project.lock and reserve the ID with CreateRunDir.
func (s *Store) NextRunID(project, ticketID string) (string, error) {
	runIDs, err := s.ListRunIDs(project)
	if err != nil {
		return "", err
	}
	var next uint64 = 1
	for _, id := range runIDs {
		if TicketOfRun(id) != ticketID {
			continue
		}
		_, n, err := runNumbers(id)
		if err != nil {
			return "", err
		}
		next = max(next, n+1)
	}
	return fmt.Sprintf("%s-run-%03d", ticketID, next), nil
}

func runNumbers(runID string) (ticket, run uint64, err error) {
	t, r, _ := strings.Cut(runID, "-run-")
	ticket, err = strconv.ParseUint(strings.TrimPrefix(t, "ticket-"), 10, 64)
	if err == nil {
		run, err = strconv.ParseUint(r, 10, 64)
	}
	if err != nil {
		return 0, 0, fmt.Errorf("run number out of range: %s", runID)
	}
	return ticket, run, nil
}
