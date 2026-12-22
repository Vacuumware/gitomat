package protect

import "testing"

func TestRules(t *testing.T) {
	r, err := New([]string{"./VISION.md", "././private/"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for p, want := range map[string]bool{".gitomat": true, ".gitomat/x": true, ".gitomat2": false, "VISION.md": true, "VISION.md/foo": true, "VISION.md2": false, "private": true, "private/x": true, "./private/x": true, "x/private": false, "private2": false} {
		if r.Match(p) != want {
			t.Error(p)
		}
	}
	for _, p := range []string{"", "./", "..", "../x", "a/../b", "x/..", "/abs", ".//abs"} {
		if _, err := New([]string{p}, nil); err == nil {
			t.Error(p)
		}
		if _, err := New(nil, []string{p}); err == nil {
			t.Error("allow", p)
		}
	}
}

func TestRulesAllow(t *testing.T) {
	r, err := New([]string{"AGENTS.md", "specs/", "docs", "lib/vendor"}, []string{"./specs/", "docs/public", "lib"})
	if err != nil {
		t.Fatal(err)
	}
	for p, want := range map[string]bool{
		".gitomat": true, ".gitomat/workflows/spec.md": true, "AGENTS.md": true,
		"specs": false, "specs/0001-mvp/spec.md": false, "specs2/x": false,
		"docs": true, "docs/private.md": true, "docs/public": false, "docs/public/x.md": false, "docs/publicity": true,
		"lib/vendor/x.go": false,
	} {
		if r.Match(p) != want {
			t.Errorf("Match(%q) != %v", p, want)
		}
	}
	for p, want := range map[string]bool{"": true, "docs": true, "docs/public": false, "specs": false, "lib": false} {
		if r.Covers(p) != want {
			t.Errorf("Covers(%q) != %v", p, want)
		}
	}
}

func TestNormalizeAllowed(t *testing.T) {
	for p, want := range map[string]string{"specs/": "specs/", "./specs": "specs", "a//b": "a/b", ".gitomat2": ".gitomat2"} {
		if got, err := NormalizeAllowed(p); err != nil || got != want {
			t.Errorf("NormalizeAllowed(%q) = %q, %v", p, got, err)
		}
	}
	for _, p := range []string{".gitomat", ".gitomat/", "./.gitomat", ".gitomat/workflows", ".gitomat//workflows/spec.md", "", ".", "..", "/specs", "specs/../.gitomat"} {
		if _, err := NormalizeAllowed(p); err == nil {
			t.Errorf("NormalizeAllowed(%q) accepted", p)
		}
		if _, err := New(nil, []string{p}); err == nil {
			t.Errorf("New allowed %q", p)
		}
	}
}

func TestCovers(t *testing.T) {
	r, err := New([]string{"docs/VISION.md"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for p, want := range map[string]bool{"": true, ".": true, ".gitomat": true, ".gitomat/workflows": true, "docs": true, "docs/VISION.md": true, "docs/other.md": false, "doc": false, "src": false} {
		if r.Covers(p) != want {
			t.Errorf("Covers(%q) != %v", p, want)
		}
	}
}
