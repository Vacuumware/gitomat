package web_test

import (
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/vacuumware/gitomat/internal/app"
	"github.com/vacuumware/gitomat/internal/gittest"
)

const filesRoot = "/projects/demo/files"

func projectFilesPath(file string) string {
	return filesRoot + "?path=" + url.QueryEscape(file)
}

// filesFixture commits folders, files, a symlink, and a submodule to the
// target branch of demo, and returns the short SHA of its tip.
func filesFixture(t *testing.T) (*fixture, string) {
	t.Helper()
	f := newFixture(t)
	f.commit("specs/0003-web-ui/spec.md", "# Web UI\n\n<script>alert(1)</script>\n")
	f.commit("specs/0003-web-ui/notes.txt", "one\ntwo\n")
	f.commit("a & b+c.txt", "x\n")
	f.commit("binary.bin", "a\x00b")
	f.commit("big.txt", strings.Repeat("x", 1<<20+1))
	f.commit("empty.md", "")
	if err := os.Symlink("specs", filepath.Join(f.repo, "link")); err != nil {
		t.Fatal(err)
	}
	gittest.Git(t, f.repo, "add", "link")
	gittest.Git(t, f.repo, "update-index", "--add", "--cacheinfo", "160000,"+gittest.Git(t, f.repo, "rev-parse", "main")+",sub")
	gittest.Git(t, f.repo, "commit", "--quiet", "-m", "link and submodule")
	// A file in the checkout that is not committed is never listed.
	gittest.WriteFile(t, f.repo, "draft.txt", "draft\n")
	return f, short(gittest.Git(t, f.repo, "rev-parse", "main"))
}

func pathCrumbs(body string) []string {
	return all(`<nav class="gm-crumbs gm-crumbs--wrap" aria-label="Path">(.*?)</nav>`, body)
}

func TestFilesTab(t *testing.T) {
	t.Parallel()
	f, _ := filesFixture(t)
	other := gittest.NewRepo(t, "other", "main")
	cliData[app.InitResult](f, "init", other)
	const current = ` aria-current="page"`

	// Only a project page has the Files tab, and it is not current there.
	wantEqual(t, "/ tabs", all(`<a class="gm-tab"[^>]*>(.*?)</a>`, f.page("/")), []string{"Open (1)", "Closed (0)"})
	wantMissing(t, f.page("/"), "/files")
	for _, target := range []string{"/projects/demo", "/projects/demo?state=closed"} {
		body := f.page(target)
		wantEqual(t, target+" tabs", all(`<a class="gm-tab"[^>]*>(.*?)</a>`, body), []string{"Open (1)", "Closed (0)", "Files"})
		wantContains(t, body, `<a class="gm-tab" href="`+filesRoot+`">Files</a>`)
		wantMissing(t, body, `aria-label="Path"`)
	}

	for _, c := range []struct {
		target string
		status int
	}{
		{filesRoot, http.StatusOK}, {projectFilesPath(""), http.StatusOK}, {projectFilesPath("specs"), http.StatusOK},
		{projectFilesPath("specs/0003-web-ui/spec.md"), http.StatusOK},
		{projectFilesPath("missing"), http.StatusNotFound}, {projectFilesPath("../x"), http.StatusBadRequest},
	} {
		target := c.target
		body := f.pageWithStatus(target, c.status)
		wantContains(t, body,
			`<a class="gm-tab" href="`+filesRoot+`"`+current+`>Files</a>`,
			`<a class="gm-tab" href="/projects/demo">Open (1)</a>`,
			`<a class="gm-tab" href="/projects/demo?state=closed">Closed (0)</a>`,
			// The switcher leads to the Files tab of each project, and back to /.
			`<a class="gm-switcher__row" href="/">`,
			`<a class="gm-switcher__row" href="/projects/demo/files"`+current+`>`,
			`<a class="gm-switcher__row" href="/projects/other/files">`,
			`<nav class="gm-crumbs" aria-label="Breadcrumb"><ol class="gm-crumbs__list"><li class="gm-crumbs__item"><span aria-current="page">demo</span></li></ol></nav>`)
		if switcher, tabs, path := strings.Index(body, `<details class="gm-switcher">`), strings.Index(body, `<nav class="gm-tabs"`), strings.Index(body, `aria-label="Path"`); switcher < 0 || switcher > tabs || tabs > path {
			t.Errorf("GET %s does not have the switcher, tabs, and path breadcrumb in that order", target)
		}
	}

	// The other project's Files tab reads its own branch.
	wantEqual(t, "other root", all(`<li class="gm-entry">(.*?)</li>`, f.page("/projects/other/files")), []string{"README.md"})
}

func TestFilesListing(t *testing.T) {
	t.Parallel()
	f, tip := filesFixture(t)
	head := "main @ " + tip

	root := f.page(filesRoot)
	if got := f.page(projectFilesPath("")); got != root {
		t.Error("the empty path differs from the root")
	}
	wantEqual(t, "root crumbs", pathCrumbs(root), []string{head})
	wantContains(t, root, `<nav class="gm-crumbs gm-crumbs--wrap" aria-label="Path"><ol class="gm-crumbs__list"><li class="gm-crumbs__item"><span aria-current="page">`+head+`</span></li></ol></nav>`)
	// Folders first, then the other entries, each in Git's tree order.
	wantEqual(t, "root entries", all(`<li class="gm-entry">(.*?)</li>`, root), []string{
		".gitomat/", "specs/", "README.md", "a & b+c.txt", "big.txt", "binary.bin", "empty.md", "link symlink", "sub submodule",
	})
	wantEqual(t, "root links", all(`<a class="gm-entry__row" href="([^"]*)">`, root), []string{
		projectFilesPath(".gitomat"), projectFilesPath("specs"), projectFilesPath("README.md"), projectFilesPath("a & b+c.txt"),
		projectFilesPath("big.txt"), projectFilesPath("binary.bin"), projectFilesPath("empty.md"),
	})
	wantContains(t, root, `<span class="gm-entry__row">link <span class="gm-note">symlink</span></span>`,
		`<span class="gm-entry__row">sub <span class="gm-note">submodule</span></span>`)
	wantMissing(t, root, "draft.txt", "gm-toggle", "gm-code")

	folder := f.page(projectFilesPath("specs/0003-web-ui"))
	wantEqual(t, "folder entries", all(`<li class="gm-entry">(.*?)</li>`, folder), []string{"notes.txt", "spec.md"})
	wantEqual(t, "folder crumbs", pathCrumbs(folder), []string{head + " specs 0003-web-ui"})
	if f.page(projectFilesPath("specs/0003-web-ui")+"&mode=view") != folder {
		t.Error("mode=view differs from the default mode on a folder")
	}

	spec := f.page(projectFilesPath("specs/0003-web-ui/spec.md"))
	wantContains(t, spec,
		`<nav class="gm-crumbs gm-crumbs--wrap" aria-label="Path"><ol class="gm-crumbs__list">`+
			`<li class="gm-crumbs__item"><a href="`+filesRoot+`">`+head+`</a></li>`+
			`<li class="gm-crumbs__item"><a href="`+filesRoot+`?path=specs">specs</a></li>`+
			`<li class="gm-crumbs__item"><a href="`+filesRoot+`?path=specs%2F0003-web-ui">0003-web-ui</a></li>`+
			`<li class="gm-crumbs__item"><span aria-current="page">spec.md</span></li></ol></nav>`,
		`<a class="gm-tap" href="`+filesRoot+`?path=specs%2F0003-web-ui%2Fspec.md&amp;mode=preview">Preview</a>`,
		`<a class="gm-tap" href="`+filesRoot+`?path=specs%2F0003-web-ui%2Fspec.md" aria-current="page">View</a>`,
		`<span class="gm-line">&lt;script&gt;alert(1)&lt;/script&gt;`+"\n</span>")
	wantMissing(t, spec, "gm-entry", `<h1 class="sb-headline-md">`)
	if n := len(lines(spec)); n != 3 {
		t.Errorf("spec.md has %d lines, want 3", n)
	}
	preview := f.page(projectFilesPath("specs/0003-web-ui/spec.md") + "&mode=preview")
	wantContains(t, preview, "<h1>Web UI</h1>", "&lt;script&gt;alert(1)&lt;/script&gt;")
	wantMissing(t, preview, "gm-code")

	notes := f.page(projectFilesPath("specs/0003-web-ui/notes.txt"))
	wantEqual(t, "notes lines", lines(notes), []string{"one\n", "two\n"})
	wantMissing(t, notes, "gm-toggle")
	wantContains(t, f.page(projectFilesPath("binary.bin")), "<p>Binary file (3 bytes), not shown.</p>")
	wantContains(t, f.page(projectFilesPath("big.txt")), "<p>Too large to show (1.0 MiB).</p>")
	wantContains(t, f.page(projectFilesPath("empty.md")+"&mode=preview"), "<p>This file is empty.</p>")

	// Links carry only the path, so the same link shows the new tip.
	f.commit("specs/0003-web-ui/later.md", "later\n")
	moved := f.page(projectFilesPath("specs/0003-web-ui"))
	wantEqual(t, "moved crumbs", pathCrumbs(moved), []string{"main @ " + short(gittest.Git(t, f.repo, "rev-parse", "main")) + " specs 0003-web-ui"})
	wantEqual(t, "moved entries", all(`<li class="gm-entry">(.*?)</li>`, moved), []string{"later.md", "notes.txt", "spec.md"})
}

func TestFilesErrors(t *testing.T) {
	t.Parallel()
	f, tip := filesFixture(t)
	const notice = `class="gm-notice gm-notice--error" role="alert"`

	for _, file := range []string{"missing", "specs/missing.md", "link", "sub", "link/0003-web-ui", "big.txt/x", "sub/x"} {
		body := f.pageWithStatus(projectFilesPath(file), http.StatusNotFound)
		wantContains(t, body, notice, `<span aria-current="page">`+filepath.Base(file)+`</span>`)
		wantMissing(t, body, "gm-entry", "gm-code")
		wantEqual(t, file+" crumbs", pathCrumbs(body), []string{"main @ " + tip + " " + strings.ReplaceAll(file, "/", " ")})
	}
	for _, target := range []string{
		filesRoot + "?mode=preview", projectFilesPath("specs") + "&mode=preview", projectFilesPath("a & b+c.txt") + "&mode=preview",
	} {
		wantContains(t, f.pageWithStatus(target, http.StatusNotFound), notice, "has no preview")
	}
	for _, file := range []string{"../README.md", "specs/../README.md", "./README.md", "/README.md", "specs/", "specs//x", "a\x00b"} {
		body := f.pageWithStatus(projectFilesPath(file), http.StatusBadRequest)
		wantContains(t, body, notice, "invalid path")
		// An invalid path only leads back to the root.
		wantContains(t, body, `<nav class="gm-crumbs gm-crumbs--wrap" aria-label="Path"><ol class="gm-crumbs__list"><li class="gm-crumbs__item"><a href="`+filesRoot+`">main @ `+tip+`</a></li></ol></nav>`)
	}
	for _, mode := range []string{"", "raw", "Preview"} {
		body := f.pageWithStatus(projectFilesPath("README.md")+"&mode="+mode, http.StatusBadRequest)
		wantContains(t, body, notice, "invalid mode", "must be view or preview")
		wantMissing(t, body, "gm-code", "gm-md")
	}

	wantContains(t, f.pageWithStatus("/projects/Demo/files", http.StatusBadRequest), notice, "invalid project name &#34;Demo&#34;")
	wantContains(t, f.pageWithStatus("/projects/nope/files", http.StatusNotFound), notice)

	// A path deeper than the breadcrumb bound gets one item for the whole
	// path, so the page stays linear in the length of the request.
	deep := strings.Repeat("a/", 64) + "a"
	body := f.pageWithStatus(projectFilesPath(deep), http.StatusNotFound)
	wantContains(t, body, notice, `<li class="gm-crumbs__item"><a href="`+filesRoot+`">main @ `+tip+`</a></li><li class="gm-crumbs__item"><span aria-current="page">`+deep+`</span></li></ol></nav>`)
	huge := strings.Repeat("a/", 20000) + "a"
	if body := f.pageWithStatus(projectFilesPath(huge), http.StatusNotFound); len(body) > 4*len(huge)+64<<10 {
		t.Errorf("a %d-byte path renders a %d-byte page", len(huge), len(body))
	}
	// A path at the bound keeps one item per segment after the root.
	shallow := pathCrumbs(f.pageWithStatus(projectFilesPath(strings.Repeat("a/", 63)+"a"), http.StatusNotFound))
	if got, want := strings.Fields(shallow[0]), 3+64; len(got) != want {
		t.Errorf("a path of 64 segments has %d crumb words, want %d", len(got), want)
	}

	// A path that exists keeps a link to every ancestor folder at any depth.
	f.commit(deep, "deep\n")
	found := f.page(projectFilesPath(deep))
	wantMissing(t, found, notice)
	nav := regexp.MustCompile(`(?s)<nav class="gm-crumbs gm-crumbs--wrap" aria-label="Path">.*?</nav>`).FindString(found)
	var crumbs []string
	for _, m := range regexp.MustCompile(`<li class="gm-crumbs__item">(.*?)</li>`).FindAllStringSubmatch(nav, -1) {
		crumbs = append(crumbs, m[1])
	}
	if want := 1 + 65; len(crumbs) != want {
		t.Fatalf("a found path of 65 segments has %d crumbs, want %d", len(crumbs), want)
	}
	for i := 1; i <= 64; i++ {
		if link := `<a href="` + filesRoot + `?path=` + url.QueryEscape(deep[:2*i-1]) + `">a</a>`; crumbs[i] != link {
			t.Fatalf("crumb of folder %d = %q, want %q", i, crumbs[i], link)
		}
	}
	if last := crumbs[len(crumbs)-1]; last != `<span aria-current="page">a</span>` {
		t.Errorf("last crumb = %q, want the plain current name", last)
	}
	wantEqual(t, "deep folder entries", all(`<li class="gm-entry">(.*?)</li>`, f.page(projectFilesPath(deep[:2*64-1]))), []string{"a"})

	// A target branch that cannot be read is a server fault.
	gittest.Git(t, f.repo, "update-ref", "-d", "refs/heads/main")
	wantContains(t, f.pageWithStatus(filesRoot, http.StatusInternalServerError), notice)
}

func TestFilesEmptyBranch(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	other := gittest.NewRepo(t, "other", "main")
	gittest.Git(t, other, "rm", "--quiet", "README.md")
	gittest.Git(t, other, "commit", "--quiet", "-m", "empty")
	cliData[app.InitResult](f, "init", other)
	body := f.page("/projects/other/files")
	wantContains(t, body, "<p>This branch has no files.</p>")
	wantMissing(t, body, "gm-entry")
}
