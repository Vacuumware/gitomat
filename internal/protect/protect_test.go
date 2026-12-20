package protect

import "testing"

func TestRules(t *testing.T) {
	r, err := New([]string{"./VISION.md", "././private/"})
	if err != nil {
		t.Fatal(err)
	}
	for p, want := range map[string]bool{".gitomat": true, ".gitomat/x": true, ".gitomat2": false, "VISION.md": true, "VISION.md/foo": true, "VISION.md2": false, "private": true, "private/x": true, "./private/x": true, "x/private": false, "private2": false} {
		if r.Match(p) != want {
			t.Error(p)
		}
	}
	for _, p := range []string{"", "./", "..", "../x", "a/../b", "x/..", "/abs", ".//abs"} {
		if _, err := New([]string{p}); err == nil {
			t.Error(p)
		}
	}
}

func TestCovers(t *testing.T) {
	r, err := New([]string{"docs/VISION.md"})
	if err != nil {
		t.Fatal(err)
	}
	for p, want := range map[string]bool{"": true, ".": true, ".gitomat": true, ".gitomat/workflows": true, "docs": true, "docs/VISION.md": true, "docs/other.md": false, "doc": false, "src": false} {
		if r.Covers(p) != want {
			t.Errorf("Covers(%q) != %v", p, want)
		}
	}
}
