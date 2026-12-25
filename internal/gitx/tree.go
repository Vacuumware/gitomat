package gitx

import (
	"context"
	"fmt"
	"strconv"
	"strings"
)

// TreeEntry is one entry of a Git tree. Size is the blob size in bytes; it is
// 0 for trees and submodules, for which ls-tree prints "-".
type TreeEntry struct {
	Name string
	Mode string
	Type string
	SHA  string
	Size int64
}

// ListTree lists the entries of the folder dir ("" for the root) in the tree
// of commit, in Git's tree order. dir is part of the object name
// <commit>:<dir>, not a pathspec, so "*", ":", and a leading "-" in it are
// plain characters.
func ListTree(ctx context.Context, repo, commit, dir string) ([]TreeEntry, error) {
	obj := commit + "^{tree}"
	if dir != "" {
		obj = commit + ":" + dir
	}
	out, err := Run(ctx, repo, "ls-tree", "-z", "-l", "--end-of-options", obj)
	if err != nil {
		return nil, err
	}
	return parseTree(out)
}

func parseTree(out string) ([]TreeEntry, error) {
	var entries []TreeEntry
	for _, record := range strings.Split(strings.TrimSuffix(out, "\x00"), "\x00") {
		if record == "" {
			continue
		}
		meta, name, ok := strings.Cut(record, "\t")
		fields := strings.Fields(meta)
		if !ok || len(fields) != 4 {
			return nil, fmt.Errorf("unexpected git ls-tree entry %q", record)
		}
		e := TreeEntry{Name: name, Mode: fields[0], Type: fields[1], SHA: fields[2]}
		if e.Type == "blob" {
			size, err := strconv.ParseInt(fields[3], 10, 64)
			if err != nil {
				return nil, fmt.Errorf("unexpected git ls-tree size in %q", record)
			}
			e.Size = size
		}
		entries = append(entries, e)
	}
	return entries, nil
}
