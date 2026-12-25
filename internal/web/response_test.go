package web_test

import (
	"compress/gzip"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/vacuumware/gitomat/internal/gittest"
	"github.com/vacuumware/gitomat/internal/runstate"
)

// stylesheetPath returns the address the pages link their stylesheet at.
func (f *fixture) stylesheetPath() string {
	f.t.Helper()
	m := regexp.MustCompile(`<link rel="stylesheet" href="([^"]*)">`).FindStringSubmatch(f.page("/"))
	if m == nil {
		f.t.Fatal("the page links no stylesheet")
	}
	return m[1]
}

func TestStylesheet(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	path := f.stylesheetPath()
	rec := f.get(path)
	css := rec.Body.String()
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "text/css; charset=utf-8" {
		t.Fatalf("GET %s = %d %s", path, rec.Code, rec.Header().Get("Content-Type"))
	}
	if got := rec.Header().Get("Cache-Control"); got != "public, max-age=31536000, immutable" {
		t.Errorf("Cache-Control = %q", got)
	}
	hash := sha256.Sum256([]byte(css))
	if want := fmt.Sprintf("/static/style-%x.css", hash[:8]); path != want {
		t.Errorf("the pages link %s, want %s", path, want)
	}

	vendored, err := os.ReadFile("s-bahn.css")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(css, string(vendored)) {
		t.Error("the stylesheet does not start with the unchanged s-bahn.css")
	}
	wantContains(t, css, "MIT License", "--surface-page:", "prefers-color-scheme: dark", ".gm-diff__add", ".gm-switcher", ".gm-tab",
		".gm-nested", ".gm-lineage", ".gm-md", ".gm-badge--waiting{background:var(--blue-tint)", ".gm-round__line", ".gm-long:has(",
		".gm-crumbs__list", ".gm-switcher__counts", ".gm-code:has(> .gm-line)", "counter-increment:gm-line", ".gm-line::before{")
	wantMissing(t, css, "http://", "https://")

	brand := strings.Index(css, ".gm-brand{min-height:48px;padding-left:var(--space-2);")
	narrow := strings.Index(css, ".sb-navbar__brand{padding:var(--space-2) var(--space-4)}")
	if brand < 0 || narrow < 0 || brand < narrow {
		t.Errorf("the brand's 8px left padding must follow the s-bahn narrow brand padding (brand at %d, narrow at %d)", brand, narrow)
	}
}

func TestOtherStylesheetAddressesAreNotImmutable(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	rec := f.get("/static/style.css")
	if rec.Code != http.StatusFound || rec.Header().Get("Location") != f.stylesheetPath() {
		t.Errorf("GET style.css = %d to %q", rec.Code, rec.Header().Get("Location"))
	}
	if got := rec.Header().Get("Cache-Control"); got != "" {
		t.Errorf("Cache-Control of style.css = %q", got)
	}
	rec = f.get("/static/style-0000000000000000.css")
	if rec.Code != http.StatusNotFound || rec.Header().Get("Cache-Control") != "" {
		t.Errorf("GET of an old hash = %d, Cache-Control %q", rec.Code, rec.Header().Get("Cache-Control"))
	}
}

// getEncoded requests target with an Accept-Encoding header, unless it is empty.
func (f *fixture) getEncoded(target, acceptEncoding string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, target, nil)
	if acceptEncoding != "" {
		req.Header.Set("Accept-Encoding", acceptEncoding)
	}
	return f.do(req)
}

var clockText = regexp.MustCompile(`[^<>]* so far|(<time class="gm-ago"[^>]*>)[^<]*</time>`)

// unclocked blanks the text a page derives from the wall clock, the live span
// durations and the "ago" times, which may differ between two requests that
// straddle a second or a minute.
func unclocked(page string) string {
	return clockText.ReplaceAllString(page, "${1}")
}

func TestGzip(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	stopDaemon := f.startDaemon(writeFeature)
	f.waitFor(firstRun, runstate.Passed)
	stopDaemon()
	gittest.WriteFile(t, f.st.ArtifactsDir("demo", firstRun), "shot.png", png)

	for _, target := range []string{
		"/", firstTicketPath, firstRunPath, "/projects/demo/tickets/ticket-009", f.stylesheetPath(),
	} {
		plain := f.getEncoded(target, "")
		if got := plain.Header().Get("Content-Encoding"); got != "" {
			t.Errorf("GET %s without Accept-Encoding has Content-Encoding %q", target, got)
		}
		packed := f.getEncoded(target, "gzip, deflate, br")
		if got := packed.Header().Get("Content-Encoding"); got != "gzip" {
			t.Errorf("GET %s: Content-Encoding = %q, want gzip", target, got)
			continue
		}
		if packed.Code != plain.Code || packed.Body.Len() >= plain.Body.Len() {
			t.Errorf("GET %s: %d with %d bytes, plain %d with %d bytes", target, packed.Code, packed.Body.Len(), plain.Code, plain.Body.Len())
		}
		if got := packed.Header().Get("Content-Length"); got != "" {
			t.Errorf("GET %s: Content-Length = %q", target, got)
		}
		for _, rec := range []*httptest.ResponseRecorder{plain, packed} {
			if got := rec.Header().Get("Vary"); got != "Accept-Encoding" {
				t.Errorf("GET %s: Vary = %q", target, got)
			}
		}
		for _, name := range []string{"Content-Type", "Content-Security-Policy", "X-Content-Type-Options"} {
			if got, want := packed.Header().Get(name), plain.Header().Get(name); got == "" || got != want {
				t.Errorf("GET %s: %s = %q, want %q", target, name, got, want)
			}
		}
		zr, err := gzip.NewReader(packed.Body)
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(zr)
		if err != nil {
			t.Fatal(err)
		}
		if unclocked(string(body)) != unclocked(plain.Body.String()) {
			t.Errorf("GET %s: the decompressed body differs from the plain one", target)
		}
	}

	for _, target := range []string{firstRunPath + "/diff.patch", firstRunPath + "/artifacts/shot.png"} {
		if rec := f.getEncoded(target, "gzip"); rec.Code != http.StatusOK || rec.Header().Get("Content-Encoding") != "" {
			t.Errorf("GET %s = %d with Content-Encoding %q", target, rec.Code, rec.Header().Get("Content-Encoding"))
		}
	}
	for accept, want := range map[string]string{
		"GZIP": "gzip", "br;q=1.0, gzip;q=0.5": "gzip", "gzip ; q=1": "gzip",
		"gzip;q=0": "", "gzip; q=0.000": "", "gzip;q=x": "", "br": "", "identity": "", "x-gzipped": "",
	} {
		if got := f.getEncoded("/", accept).Header().Get("Content-Encoding"); got != want {
			t.Errorf("Accept-Encoding %q: Content-Encoding = %q, want %q", accept, got, want)
		}
	}
}
