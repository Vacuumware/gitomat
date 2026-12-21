package gitx

import (
	"context"
	"fmt"
	"path"
	"sort"
	"strings"

	"github.com/vacuumware/gitomat/internal/protect"
)

const symlinkMode = "120000"

// maxSymlinkHops bounds symlink resolution like the kernel's ELOOP limit.
const maxSymlinkHops = 40

// Change is one entry of a raw diff. With --no-renames a rename is a delete
// plus an add, so every change has exactly one path.
type Change struct {
	Path    string
	NewMode string
	NewSHA  string
	Status  string
}

// DiffChanges lists the changes between commits base and head. Every diff
// gm uses for a check passes --no-renames, so moving a file away shows up as
// a deletion of its old path.
func DiffChanges(ctx context.Context, repo, base, head string) ([]Change, error) {
	out, err := Run(ctx, repo, "diff", "--no-ext-diff", "--no-textconv", "--no-renames",
		"--raw", "-z", "--no-abbrev", base, head, "--")
	if err != nil {
		return nil, err
	}
	fields := strings.Split(strings.TrimSuffix(out, "\x00"), "\x00")
	if len(fields) == 1 && fields[0] == "" {
		return nil, nil
	}
	if len(fields)%2 != 0 {
		return nil, fmt.Errorf("unexpected git diff --raw output")
	}
	changes := make([]Change, 0, len(fields)/2)
	for i := 0; i < len(fields); i += 2 {
		meta := strings.Fields(strings.TrimPrefix(fields[i], ":"))
		if len(meta) != 5 {
			return nil, fmt.Errorf("unexpected git diff --raw entry %q", fields[i])
		}
		changes = append(changes, Change{Path: fields[i+1], NewMode: meta[1], NewSHA: meta[3], Status: meta[4]})
	}
	return changes, nil
}

// FilePatch is the unified diff of one changed file.
type FilePatch struct {
	Path  string `json:"path"`
	Patch string `json:"patch"`
}

const patchHeader = "diff --git "

// DiffFiles returns the diff between commits base and head split by file.
// Paths come from the raw diff, which lists files in the same order, because
// patch headers quote and prefix them.
func DiffFiles(ctx context.Context, repo, base, head string) ([]FilePatch, error) {
	changes, err := DiffChanges(ctx, repo, base, head)
	if err != nil {
		return nil, err
	}
	diff, err := Diff(ctx, repo, base, head)
	if err != nil {
		return nil, err
	}
	patches := splitPatches(diff)
	files := make([]FilePatch, 0, len(changes))
	for _, c := range changes {
		// A type change (e.g. file to symlink) is a deletion plus an addition.
		n := 1
		if c.Status == "T" {
			n = 2
		}
		if len(patches) < n {
			return nil, fmt.Errorf("git diff has no patch for %s", c.Path)
		}
		files = append(files, FilePatch{Path: c.Path, Patch: strings.Join(patches[:n], "")})
		patches = patches[n:]
	}
	if len(patches) > 0 {
		return nil, fmt.Errorf("git diff has more patches than changed files")
	}
	return files, nil
}

// splitPatches cuts a unified diff before every patchHeader. Content lines
// start with " ", "+", "-", or a backslash, so only a header line can start
// with it.
func splitPatches(diff string) []string {
	var patches []string
	for diff != "" {
		end := len(diff)
		if i := strings.Index(diff, "\n"+patchHeader); i >= 0 {
			end = i + 1
		}
		patches = append(patches, diff[:end])
		diff = diff[end:]
	}
	return patches
}

// ProtectedChanges returns the sorted paths changed between base and head
// that are protected by rules, plus every added or changed symlink whose
// target, resolved within head's tree, is protected or contains a protected
// path. A symlink whose target is absolute or climbs above the repository
// root is reported too: the same tree lives in the run worktree and the
// registered checkout, so such a target can re-enter a protected path of
// either, and resolving it on the host filesystem is not reliable.
func ProtectedChanges(ctx context.Context, repo, base, head string, rules protect.Rules) ([]string, error) {
	changes, err := DiffChanges(ctx, repo, base, head)
	if err != nil {
		return nil, err
	}
	var hits []string
	var links map[string]string
	for _, c := range changes {
		if rules.Match(c.Path) {
			hits = append(hits, c.Path)
			continue
		}
		if c.NewMode != symlinkMode {
			continue
		}
		if links == nil {
			if links, err = treeSymlinks(ctx, repo, head); err != nil {
				return nil, err
			}
		}
		target, res := resolveSymlink(c.Path, links)
		if res == linkEscapes || res == linkInTree && rules.Covers(target) {
			hits = append(hits, c.Path)
		}
	}
	sort.Strings(hits)
	return hits, nil
}

// treeSymlinks maps every symlink path in the tree of rev to its target.
func treeSymlinks(ctx context.Context, repo, rev string) (map[string]string, error) {
	out, err := Run(ctx, repo, "ls-tree", "-r", "-z", "--full-tree", "--end-of-options", rev)
	if err != nil {
		return nil, err
	}
	links := map[string]string{}
	for _, entry := range strings.Split(out, "\x00") {
		meta, name, ok := strings.Cut(entry, "\t")
		if !ok {
			continue
		}
		fields := strings.Fields(meta)
		if len(fields) != 3 || fields[0] != symlinkMode {
			continue
		}
		target, err := Run(ctx, repo, "cat-file", "blob", fields[2])
		if err != nil {
			return nil, err
		}
		links[name] = target
	}
	return links, nil
}

type linkResolution int

const (
	linkInTree linkResolution = iota
	linkEscapes
	linkLoops
)

// resolveSymlink resolves the symlink at name against the repository tree,
// following symlinks in intermediate components. For linkInTree it returns
// the repository-relative target ("" for the root). Any absolute target on
// the way, or a ".." above the root, yields linkEscapes.
func resolveSymlink(name string, links map[string]string) (string, linkResolution) {
	cur := path.Dir(name)
	if cur == "." {
		cur = ""
	}
	target := links[name]
	if path.IsAbs(target) {
		return "", linkEscapes
	}
	pending := splitPath(target)
	for hops := 0; len(pending) > 0; {
		part := pending[0]
		pending = pending[1:]
		switch part {
		case "", ".":
			continue
		case "..":
			if cur == "" {
				return "", linkEscapes
			}
			if cur = path.Dir(cur); cur == "." {
				cur = ""
			}
			continue
		}
		next := path.Join(cur, part)
		nextTarget, isLink := links[next]
		if !isLink {
			cur = next
			continue
		}
		if path.IsAbs(nextTarget) {
			return "", linkEscapes
		}
		if hops++; hops > maxSymlinkHops {
			return "", linkLoops
		}
		pending = append(splitPath(nextTarget), pending...)
	}
	return cur, linkInTree
}

func splitPath(p string) []string {
	return strings.Split(p, "/")
}
