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

// NormalizeAllowed normalizes a path that a workflow exempts from protection.
// .gitomat holds the workflows themselves, so no workflow may exempt any part
// of it.
func NormalizeAllowed(p string) (string, error) {
	n, err := Normalize(p)
	if err != nil {
		return "", err
	}
	if under(strings.TrimSuffix(n, "/"), []string{".gitomat"}) {
		return "", fmt.Errorf("path %q must not be under .gitomat", p)
	}
	return n, nil
}

// Rules protect .gitomat and the configured paths, except paths under an
// allowed one.
type Rules struct{ roots, allowed []string }

// New returns rules protecting .gitomat and paths minus allow. Every path
// matches itself and everything below it.
func New(paths, allow []string) (Rules, error) {
	var r Rules
	for _, p := range allow {
		n, err := NormalizeAllowed(p)
		if err != nil {
			return Rules{}, err
		}
		r.allowed = append(r.allowed, strings.TrimSuffix(n, "/"))
	}
	roots := []string{".gitomat"}
	for _, p := range paths {
		n, err := Normalize(p)
		if err != nil {
			return Rules{}, err
		}
		roots = append(roots, strings.TrimSuffix(n, "/"))
	}
	for _, root := range roots {
		if !under(root, r.allowed) {
			r.roots = append(r.roots, root)
		}
	}
	return r, nil
}

func under(name string, prefixes []string) bool {
	for _, p := range prefixes {
		if name == p || strings.HasPrefix(name, p+"/") {
			return true
		}
	}
	return false
}

// Match takes a repository-relative Git path.
func (r Rules) Match(name string) bool {
	name = path.Clean(name)
	return under(name, r.roots) && !under(name, r.allowed)
}

// Covers reports whether name matches a rule or is a directory containing a
// protected path, so a symlink to it exposes protected files. The empty name
// is the repository root. A directory holding a protected root is covered even
// when parts of that root are allowed.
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
