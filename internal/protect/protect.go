package protect

import (
	"fmt"
	"path"
	"strings"
)

func Normalize(p string) (string, error) {
	for strings.HasPrefix(p, "./") {
		p = p[2:]
	}
	if path.IsAbs(p) || path.Clean(p) == "." || strings.ContainsRune(p, 0) {
		return "", fmt.Errorf("invalid relative path %q", p)
	}
	for _, part := range strings.Split(p, "/") {
		if part == ".." {
			return "", fmt.Errorf("path %q must not contain ..", p)
		}
	}
	clean := path.Clean(p)
	if strings.HasSuffix(p, "/") {
		clean += "/"
	}
	return clean, nil
}

type Rules struct{ roots []string }

func New(paths []string) (Rules, error) {
	r := Rules{roots: []string{".gitomat"}}
	for _, p := range paths {
		n, err := Normalize(p)
		if err != nil {
			return Rules{}, err
		}
		r.roots = append(r.roots, strings.TrimSuffix(n, "/"))
	}
	return r, nil
}

// Match takes a repository-relative Git path.
func (r Rules) Match(name string) bool {
	name = path.Clean(name)
	for _, root := range r.roots {
		if name == root || strings.HasPrefix(name, root+"/") {
			return true
		}
	}
	return false
}

// Covers reports whether name matches a rule or is a directory containing a
// protected path, so a symlink to it exposes protected files. The empty name
// is the repository root.
func (r Rules) Covers(name string) bool {
	if name == "" || name == "." {
		return true
	}
	name = path.Clean(name)
	for _, root := range r.roots {
		if strings.HasPrefix(root, name+"/") {
			return true
		}
	}
	return r.Match(name)
}
