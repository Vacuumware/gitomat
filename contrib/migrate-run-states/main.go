// Command migrate-run-states moves a gm state directory to the shared run
// state vocabulary. It backs the directory up beside itself, removes the
// listed runs whose logs prove they are v0.1, and renames the outcomes of
// decision and run_ended events from accepted, rejected, unchecked, and
// errored to passed, failed, unvalidated, and error. Nothing else is written.
//
// Without -apply it only prints what it would do. Stop gm up first.
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/vacuumware/gitomat/internal/store"
)

// renamed maps each retired run state name to its replacement.
var renamed = map[string]string{
	"accepted":  "passed",
	"rejected":  "failed",
	"unchecked": "unvalidated",
	"errored":   "error",
}

// v01Events are the event names that only v0.1 logs contain.
var v01Events = []string{
	"run_started", "step_started", "step_finished", "step_failed", "review_verdict",
	"check_passed", "check_failed", "loop_back", "gate_waiting", "run_failed", "run_interrupted",
}

// v01Candidates are the gitomat project runs expected to be v0.1, as
// project/run pairs. Run IDs are only unique within a project, so a candidate
// names both. Only those whose log contains a v0.1 event are removed.
var v01Candidates = []string{
	"gitomat/ticket-001-run-001", "gitomat/ticket-002-run-001", "gitomat/ticket-002-run-002",
	"gitomat/ticket-011-run-001", "gitomat/ticket-014-run-001", "gitomat/ticket-015-run-001",
	"gitomat/ticket-016-run-001", "gitomat/ticket-017-run-001",
}

// run names one run directory of a project.
type run struct{ project, id string }

func (r run) String() string { return r.project + "/" + r.id }

// plan is everything a migration would change, worked out without writing.
type plan struct {
	remove   []run
	rewrites map[string][]byte // events.jsonl path → new content
	renames  map[string]int    // events.jsonl path → outcomes renamed
	notes    []string
}

func main() {
	if err := cli(os.Args[1:], os.Stdout, os.Getenv); err != nil {
		fmt.Fprintln(os.Stderr, "migrate-run-states:", err)
		os.Exit(1)
	}
}

func cli(args []string, out io.Writer, getenv func(string) string) error {
	flags := flag.NewFlagSet("migrate-run-states", flag.ContinueOnError)
	flags.SetOutput(out)
	root := flags.String("state", "", "state directory (default: as gm resolves it)")
	apply := flags.Bool("apply", false, "back up, then change the state directory")
	remove := flags.String("remove", strings.Join(v01Candidates, ","), "comma-separated project/run pairs, from the known v0.1 runs, to remove if their logs are v0.1")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if getenv("GM_WORKER_RUN") != "" {
		return errors.New("refusing to run inside a gm worker (GM_WORKER_RUN is set)")
	}
	if *root == "" {
		dir, err := store.ResolveRoot(getenv)
		if err != nil {
			return err
		}
		*root = dir
	}
	st := store.New(filepath.Clean(*root), getenv)
	if _, err := os.Stat(st.Root); err != nil {
		return err
	}

	// Holding daemon.lock keeps gm up from starting while files change.
	lock, err := store.TryLock(st.DaemonLockPath())
	if errors.Is(err, store.ErrLocked) {
		return errors.New("gm up is running; stop it first")
	}
	if err != nil {
		return err
	}
	defer lock.Release()

	candidates, err := parseRuns(*remove)
	if err != nil {
		return err
	}
	p, err := makePlan(st, candidates)
	if err != nil {
		return err
	}
	p.print(out)
	if !*apply {
		fmt.Fprintln(out, "dry run: nothing changed; run again with -apply")
		return nil
	}
	backup, err := backUp(st.Root, time.Now())
	if err != nil {
		return fmt.Errorf("backup: %w", err)
	}
	fmt.Fprintln(out, "backup", backup)
	if err := p.apply(st); err != nil {
		return err
	}
	fmt.Fprintln(out, "done")
	return nil
}

// parseRuns reads a comma-separated list of project/run pairs. Only the
// authorized v01Candidates may be named, so -remove can narrow the deletion
// but never widen it.
func parseRuns(s string) ([]run, error) {
	var runs []run
	for _, item := range strings.Split(s, ",") {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		project, id, ok := strings.Cut(item, "/")
		if !ok || project == "" || id == "" || strings.Contains(id, "/") {
			return nil, fmt.Errorf("-remove: %q is not project/run", item)
		}
		if !slices.Contains(v01Candidates, item) {
			return nil, fmt.Errorf("-remove: %q is not one of the known v0.1 runs", item)
		}
		runs = append(runs, run{project, id})
	}
	return runs, nil
}

// makePlan reads every run log and config.yaml and works out the changes.
func makePlan(st *store.Store, candidates []run) (*plan, error) {
	p := &plan{rewrites: map[string][]byte{}, renames: map[string]int{}}
	projects, err := subdirs(filepath.Join(st.Root, "projects"))
	if err != nil {
		return nil, err
	}
	found := map[run]bool{}
	for _, project := range projects {
		ids, err := subdirs(st.RunsDir(project))
		if err != nil {
			return nil, err
		}
		for _, id := range ids {
			r := run{project, id}
			path := st.EventsPath(project, id)
			if err := refuseSymlink(path); errors.Is(err, fs.ErrNotExist) {
				continue
			} else if err != nil {
				return nil, err
			}
			data, err := os.ReadFile(path)
			if err != nil {
				return nil, err
			}
			v01, out, n, err := migrateLog(data)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", path, err)
			}
			switch {
			case v01 && slices.Contains(candidates, r):
				found[r] = true
				if _, err := os.Lstat(st.WorktreePath(project, id)); err == nil {
					p.notes = append(p.notes, fmt.Sprintf("keep %s: v0.1, but its worktree still exists", r))
					continue
				}
				p.remove = append(p.remove, r)
			case v01:
				p.notes = append(p.notes, fmt.Sprintf("keep %s: v0.1 but not listed; it shows as unreadable", r))
			case slices.Contains(candidates, r):
				found[r] = true
				p.notes = append(p.notes, fmt.Sprintf("keep %s: listed, but its log is not v0.1", r))
			}
			if !v01 && n > 0 {
				p.rewrites[path], p.renames[path] = out, n
			}
		}
	}
	for _, r := range candidates {
		if !found[r] {
			p.notes = append(p.notes, fmt.Sprintf("listed run %s not found", r))
		}
	}
	notes, err := configNotes(st.ConfigPath())
	if err != nil {
		return nil, err
	}
	p.notes = append(p.notes, notes...)
	return p, nil
}

// subdirs lists the directories in dir. The backup copies symlinks below the
// state root as links, so history reached through one would be changed
// without a copy; dir and every entry in it must therefore be real.
func subdirs(dir string) ([]string, error) {
	if err := refuseSymlink(dir); errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".") {
			continue
		}
		if e.Type()&fs.ModeSymlink != 0 {
			return nil, symlinkError(filepath.Join(dir, e.Name()))
		}
		if e.IsDir() {
			names = append(names, e.Name())
		}
	}
	return names, nil
}

// refuseSymlink returns an error if path is a symlink, and fs.ErrNotExist if
// it does not exist.
func refuseSymlink(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if info.Mode()&fs.ModeSymlink != 0 {
		return symlinkError(path)
	}
	return nil
}

func symlinkError(path string) error {
	return fmt.Errorf("refusing to migrate through symlink %s: the backup would not copy what it points to; replace it with the real directory or file first", path)
}

// migrateLog reports whether a log is v0.1 and returns it with every retired
// outcome of a decision or run_ended event renamed, and how many it renamed.
// Every other byte stays as it is.
func migrateLog(data []byte) (v01 bool, out []byte, renames int, err error) {
	lines := bytes.SplitAfter(data, []byte("\n"))
	for i, line := range lines {
		text := strings.TrimRight(string(line), "\n")
		if strings.TrimSpace(text) == "" {
			continue
		}
		var e struct {
			Event  string         `json:"event"`
			Detail map[string]any `json:"detail"`
		}
		if err := json.Unmarshal([]byte(text), &e); err != nil {
			return false, nil, 0, fmt.Errorf("line %d: %w", i+1, err)
		}
		if slices.Contains(v01Events, e.Event) {
			v01 = true
		}
		outcome, _ := e.Detail["outcome"].(string)
		name, retired := renamed[outcome]
		if !retired || (e.Event != "decision" && e.Event != "run_ended") {
			continue
		}
		fixed, err := renameOutcome(text, outcome, name)
		if err != nil {
			return false, nil, 0, fmt.Errorf("line %d: %w", i+1, err)
		}
		lines[i] = []byte(fixed + strings.TrimPrefix(string(line), text))
		renames++
	}
	return v01, bytes.Join(lines, nil), renames, nil
}

// renameOutcome replaces the one "outcome":"<old>" in line and checks that
// the result differs from line only in detail.outcome.
func renameOutcome(line, old, name string) (string, error) {
	from, to := `"outcome":"`+old+`"`, `"outcome":"`+name+`"`
	if strings.Count(line, from) != 1 {
		return "", fmt.Errorf("expected exactly one %s", from)
	}
	fixed := strings.Replace(line, from, to, 1)
	var before, after map[string]any
	if err := json.Unmarshal([]byte(line), &before); err != nil {
		return "", err
	}
	if err := json.Unmarshal([]byte(fixed), &after); err != nil {
		return "", err
	}
	detail, _ := before["detail"].(map[string]any)
	if detail == nil {
		return "", errors.New("no detail object")
	}
	detail["outcome"] = name
	if !reflect.DeepEqual(before, after) {
		return "", fmt.Errorf("renaming %s would change more than detail.outcome", old)
	}
	return fixed, nil
}

// configNotes reports retired names in notify.on. config.yaml is not state
// history, so it is left for the operator to edit.
func configNotes(path string) ([]string, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var cfg struct {
		Notify struct {
			On []string `yaml:"on"`
		} `yaml:"notify"`
	}
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	var notes []string
	for _, state := range cfg.Notify.On {
		if name, ok := renamed[state]; ok {
			notes = append(notes, fmt.Sprintf("edit %s yourself: notify.on has %q, now %q", path, state, name))
		}
	}
	return notes, nil
}

func (p *plan) print(out io.Writer) {
	for _, r := range p.remove {
		fmt.Fprintln(out, "remove v0.1 run", r)
	}
	paths := make([]string, 0, len(p.rewrites))
	for path := range p.rewrites {
		paths = append(paths, path)
	}
	slices.Sort(paths)
	for _, path := range paths {
		fmt.Fprintf(out, "rename %d outcome(s) in %s\n", p.renames[path], path)
	}
	for _, note := range p.notes {
		fmt.Fprintln(out, note)
	}
}

func (p *plan) apply(st *store.Store) error {
	for path, data := range p.rewrites {
		info, err := os.Stat(path)
		if err != nil {
			return err
		}
		if err := store.WriteFileAtomic(path, data, info.Mode().Perm()); err != nil {
			return err
		}
	}
	for _, r := range p.remove {
		if err := os.RemoveAll(st.RunDir(r.project, r.id)); err != nil {
			return err
		}
	}
	return nil
}

// backUp copies root to a new timestamped directory beside it and returns
// its path. root itself is resolved first, because WalkDir does not follow a
// symlinked root and the backup must hold the real state. Symlinks below root
// are copied as links, so worktree metadata is not followed.
func backUp(root string, now time.Time) (string, error) {
	src, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", err
	}
	if info, err := os.Stat(src); err != nil {
		return "", err
	} else if !info.IsDir() {
		return "", fmt.Errorf("%s is not a directory", root)
	}
	dst := root + ".backup-" + now.UTC().Format("20060102T150405Z")
	if _, err := os.Lstat(dst); err == nil {
		return "", fmt.Errorf("%s already exists", dst)
	}
	parent, err := filepath.EvalSymlinks(filepath.Dir(dst))
	if err != nil {
		return "", err
	}
	if rel, err := filepath.Rel(src, parent); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("backup %s would be inside the state directory %s", dst, src)
	}
	err = filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		info, err := d.Info()
		if err != nil {
			return err
		}
		switch mode := info.Mode(); {
		case mode.IsDir():
			return os.MkdirAll(target, mode.Perm()|0o700)
		case mode&fs.ModeSymlink != 0:
			link, err := os.Readlink(path)
			if err != nil {
				return err
			}
			return os.Symlink(link, target)
		case mode.IsRegular():
			return copyFile(path, target, mode.Perm())
		default:
			return fmt.Errorf("%s: cannot copy %s", path, mode.Type())
		}
	})
	if err != nil {
		return "", err
	}
	return dst, nil
}

func copyFile(src, dst string, perm fs.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	if err := out.Sync(); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}
