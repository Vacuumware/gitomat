package web

import (
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/vacuumware/gitomat/internal/app"
)

func TestFileGuard(t *testing.T) {
	for _, c := range []struct {
		file app.FileContent
		want string
	}{
		{app.FileContent{Kind: app.KindFile, Size: 0}, "This file is empty."},
		{app.FileContent{Kind: app.KindFile, Size: 1, Binary: true}, "Binary file (1 byte), not shown."},
		{app.FileContent{Kind: app.KindFile, Size: 1023, Binary: true}, "Binary file (1023 bytes), not shown."},
		{app.FileContent{Kind: app.KindFile, Size: 1536, Binary: true}, "Binary file (1.5 KiB), not shown."},
		{app.FileContent{Kind: app.KindFile, Size: 3 << 20, TooLarge: true}, "Too large to show (3.0 MiB)."},
		{app.FileContent{Kind: app.KindFile, Size: 2, Text: "x\n"}, ""},
	} {
		if got := (filePage{File: c.file}).Guard(); got != c.want {
			t.Errorf("Guard of %+v = %q, want %q", c.file, got, c.want)
		}
	}
}

func TestPathCrumbs(t *testing.T) {
	const base = "/projects/demo/files"
	for _, c := range []struct {
		root, file string
		want       []crumb
	}{
		{"main @ abc1234", "", []crumb{{Label: "main @ abc1234"}}},
		{"main", "README.md", []crumb{{Label: "main", Path: base}, {Label: "README.md"}}},
		{"main @ abc1234", "specs/0003-web-ui/spec.md", []crumb{
			{Label: "main @ abc1234", Path: base},
			{Label: "specs", Path: base + "?path=specs"},
			{Label: "0003-web-ui", Path: base + "?path=specs%2F0003-web-ui"},
			{Label: "spec.md"},
		}},
		{"main", "a & b/c+d", []crumb{{Label: "main", Path: base}, {Label: "a & b", Path: base + "?path=a+%26+b"}, {Label: "c+d"}}},
		{"", "x", []crumb{{Label: "Files", Path: base}, {Label: "x"}}},
		{"main", "../x", []crumb{{Label: "main", Path: base}}},
		{"main", "x/", []crumb{{Label: "main", Path: base}}},
	} {
		for _, found := range []bool{true, false} {
			if got := pathCrumbs(base, c.root, c.file, found); !slices.Equal(got, c.want) {
				t.Errorf("pathCrumbs(%q, %q, %v) = %+v, want %+v", c.root, c.file, found, got, c.want)
			}
		}
	}

	// Only a path that was not found collapses beyond the bound.
	deep := strings.Repeat("a/", maxPathCrumbs) + "a"
	if got := pathCrumbs(base, "main", deep, false); len(got) != 2 || got[1] != (crumb{Label: deep}) {
		t.Errorf("unfound deep path crumbs = %+v, want the root and one item", got)
	}
	got := pathCrumbs(base, "main", deep, true)
	if len(got) != maxPathCrumbs+2 {
		t.Fatalf("found deep path has %d crumbs, want %d", len(got), maxPathCrumbs+2)
	}
	for i, c := range got[1 : len(got)-1] {
		if want := base + "?path=" + url.QueryEscape(deep[:2*i+1]); c.Label != "a" || c.Path != want {
			t.Errorf("crumb %d = %+v, want a linking to %s", i+1, c, want)
		}
	}
	if last := got[len(got)-1]; last != (crumb{Label: "a"}) {
		t.Errorf("last crumb = %+v, want plain a", last)
	}
}

func TestProjectTabs(t *testing.T) {
	labels := func(tabs []navLink) (got []string) {
		for _, tab := range tabs {
			got = append(got, tab.Label+" "+tab.Path)
			if tab.Current {
				got[len(got)-1] += " current"
			}
		}
		return got
	}
	for _, c := range []struct {
		project, tab string
		want         []string
	}{
		{"", openTab, []string{"Open (1) / current", "Closed (2) /?state=closed"}},
		{"", closedTab, []string{"Open (1) /", "Closed (2) /?state=closed current"}},
		{"demo", openTab, []string{"Open (1) /projects/demo current", "Closed (2) /projects/demo?state=closed", "Files /projects/demo/files"}},
		{"demo", filesTab, []string{"Open (1) /projects/demo", "Closed (2) /projects/demo?state=closed", "Files /projects/demo/files current"}},
	} {
		if got := labels(projectTabs(c.project, c.tab, " (1)", " (2)")); !slices.Equal(got, c.want) {
			t.Errorf("projectTabs(%q, %q) = %q, want %q", c.project, c.tab, got, c.want)
		}
	}
}

func TestFilesSwitcher(t *testing.T) {
	projects := []app.ProjectHead{{Project: "demo", Branch: "main"}, {Project: "other", Branch: "dev"}}
	_, choices := projectChoices(projects, "demo", filesTab)
	var paths []string
	for _, c := range choices {
		paths = append(paths, c.Path)
	}
	if want := []string{"/", "/projects/demo/files", "/projects/other/files"}; !slices.Equal(paths, want) {
		t.Errorf("switcher paths = %q, want %q", paths, want)
	}
}
