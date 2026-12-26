package app

import (
	"context"
	"path"
	"slices"
	"strings"

	"github.com/vacuumware/gitomat/internal/gitx"
	"github.com/vacuumware/gitomat/internal/ids"
	"github.com/vacuumware/gitomat/internal/store"
)

// Kinds of tree entries.
const (
	KindFolder    = "folder"
	KindFile      = "file"
	KindSymlink   = "symlink"
	KindSubmodule = "submodule"
)

const (
	// MaxFileSize is the largest file that is read to be shown.
	MaxFileSize = 1 << 20
	// binaryProbe is how many leading bytes Git checks for a NUL byte to call
	// a file binary.
	binaryProbe = 8000
)

// TreeEntry is one entry of a folder listing.
type TreeEntry struct {
	Name string `json:"name"`
	Path string `json:"path"`
	Kind string `json:"kind"` // folder | file | symlink | submodule
}

// FileContent is one file or folder read from a commit.
type FileContent struct {
	Project  string      `json:"project"`
	RunID    string      `json:"run_id,omitempty"`
	Branch   string      `json:"branch,omitempty"`
	Commit   string      `json:"commit"`
	Path     string      `json:"path"`
	Kind     string      `json:"kind"`              // folder | file
	Entries  []TreeEntry `json:"entries,omitempty"` // folder only
	Size     int64       `json:"size,omitempty"`
	Binary   bool        `json:"binary,omitempty"`
	TooLarge bool        `json:"too_large,omitempty"`
	Markdown bool        `json:"markdown,omitempty"`
	Text     string      `json:"text,omitempty"` // file only, empty if binary or too large
}

// Empty reports whether the content is a file of zero bytes.
func (c FileContent) Empty() bool { return c.Kind == KindFile && c.Size == 0 }

// Lines splits the text of the file into lines.
func (c FileContent) Lines() []string { return SplitLines(c.Text) }

// ProjectFile reads the file or folder at path p from the tip of the
// project's target branch.
func ProjectFile(ctx context.Context, st *store.Store, getenv func(string) string, project, p string) (FileContent, error) {
	if !ids.ValidProject(project) {
		return FileContent{}, Errorf(CodeUsage, "invalid project name %q", project)
	}
	if !ValidPath(p) {
		return FileContent{}, invalidPath(p)
	}
	proj, repo, err := projectRepo(st, getenv, project)
	if err != nil {
		return FileContent{}, err
	}
	// A target branch that cannot be read is a server fault, not a missing file.
	tip, err := branchTip(ctx, repo, project, proj)
	if err != nil {
		return FileContent{}, Errorf(CodeIO, "%v", err)
	}
	c, err := readPath(ctx, repo, tip, p)
	if err != nil {
		return FileContent{}, err
	}
	c.Project, c.Branch = project, proj.Branch
	return c, nil
}

// RunFile reads the file at path p from the run's head_sha. Folders,
// symlinks, and submodules are not files, and a run without a head_sha has
// none.
func RunFile(ctx context.Context, st *store.Store, getenv func(string) string, ref, p string) (FileContent, error) {
	r, err := openRun(runCacheOf(ctx), st, ref)
	if err != nil {
		return FileContent{}, err
	}
	if !ValidPath(p) {
		return FileContent{}, invalidPath(p)
	}
	if r.state.HeadSHA == "" {
		return FileContent{}, Errorf(CodeNotFound, "run %s has no head_sha", r.handle())
	}
	_, repo, err := projectRepo(st, getenv, r.project)
	if err != nil {
		return FileContent{}, err
	}
	c, err := readPath(ctx, repo, r.state.HeadSHA, p)
	if err != nil {
		return FileContent{}, err
	}
	if c.Kind != KindFile {
		return FileContent{}, Errorf(CodeNotFound, "%q is not a file at %s of run %s", p, shortCommit(c.Commit), r.handle())
	}
	c.Project, c.RunID = r.project, r.id
	return c, nil
}

func invalidPath(p string) error {
	return Errorf(CodeUsage, "invalid path %q", p)
}

func shortCommit(sha string) string { return sha[:min(7, len(sha))] }

// readPath reads the file or folder at the valid path p from commit. Each
// parent is looked up in the listing of its own parent and must be a folder,
// so a path under a file, symlink, or submodule is not found rather than a
// Git error.
func readPath(ctx context.Context, repo, commit, p string) (FileContent, error) {
	c := FileContent{Commit: commit, Path: p}
	entry := gitx.TreeEntry{Type: "tree"}
	dir := ""
	if p != "" {
		for seg := range strings.SplitSeq(p, "/") {
			if entryKind(entry) != KindFolder {
				return FileContent{}, notInCommit(p, commit)
			}
			entries, err := gitx.ListTree(ctx, repo, commit, dir)
			if err != nil {
				return FileContent{}, Errorf(CodeIO, "%v", err)
			}
			i := slices.IndexFunc(entries, func(e gitx.TreeEntry) bool { return e.Name == seg })
			if i < 0 {
				return FileContent{}, notInCommit(p, commit)
			}
			entry, dir = entries[i], path.Join(dir, seg)
		}
	}
	switch c.Kind = entryKind(entry); c.Kind {
	case KindFolder:
		entries, err := gitx.ListTree(ctx, repo, commit, p)
		if err != nil {
			return FileContent{}, Errorf(CodeIO, "%v", err)
		}
		c.Entries = treeEntries(p, entries)
	case KindFile:
		c.Size, c.Markdown = entry.Size, IsMarkdownPath(p)
		if c.TooLarge = c.Size > MaxFileSize; c.TooLarge {
			return c, nil
		}
		data, err := gitx.Blob(ctx, repo, entry.SHA)
		if err != nil {
			return FileContent{}, Errorf(CodeIO, "%v", err)
		}
		if c.Binary = IsBinary(data); !c.Binary {
			c.Text = TextOf(data)
		}
	default:
		return FileContent{}, notInCommit(p, commit)
	}
	return c, nil
}

func notInCommit(p, commit string) error {
	return Errorf(CodeNotFound, "no file or folder %q at %s", p, shortCommit(commit))
}

// entryKind classifies a Git tree entry by its type and mode.
func entryKind(e gitx.TreeEntry) string {
	switch {
	case e.Type == "tree":
		return KindFolder
	case e.Type == "commit":
		return KindSubmodule
	case e.Mode == "120000":
		return KindSymlink
	default:
		return KindFile
	}
}

// treeEntries converts the listing of folder dir into entries in display
// order.
func treeEntries(dir string, entries []gitx.TreeEntry) []TreeEntry {
	res := make([]TreeEntry, 0, len(entries))
	for _, e := range entries {
		res = append(res, TreeEntry{Name: e.Name, Path: path.Join(dir, e.Name), Kind: entryKind(e)})
	}
	return SortEntries(res)
}

// ValidPath reports whether p is a repository-relative path: "" for the root,
// or non-empty segments separated by "/" with no "." or ".." segment and no
// NUL byte.
func ValidPath(p string) bool {
	if p == "" {
		return true
	}
	if strings.ContainsRune(p, 0) {
		return false
	}
	for seg := range strings.SplitSeq(p, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return false
		}
	}
	return true
}

// IsMarkdownPath reports whether the file at p is Markdown.
func IsMarkdownPath(p string) bool { return strings.HasSuffix(p, ".md") }

// IsBinary applies Git's rule: a file with a NUL byte in its first 8000 bytes
// is binary.
func IsBinary(data string) bool {
	return strings.ContainsRune(data[:min(binaryProbe, len(data))], 0)
}

// TextOf returns data as valid UTF-8 for display: invalid bytes, and NUL bytes
// past the binary probe, become U+FFFD.
func TextOf(data string) string {
	return strings.ReplaceAll(strings.ToValidUTF8(data, "\uFFFD"), "\x00", "\uFFFD")
}

// SortEntries orders folders first and keeps Git's tree order within each
// group.
func SortEntries(entries []TreeEntry) []TreeEntry {
	slices.SortStableFunc(entries, func(a, b TreeEntry) int {
		return boolRank(a.Kind != KindFolder) - boolRank(b.Kind != KindFolder)
	})
	return entries
}

func boolRank(b bool) int {
	if b {
		return 1
	}
	return 0
}

// SplitLines splits text into its lines without their terminators. A final
// newline ends the last line rather than starting an empty one.
func SplitLines(text string) []string {
	if text == "" {
		return nil
	}
	return strings.Split(strings.TrimSuffix(text, "\n"), "\n")
}
