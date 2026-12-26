package web_test

import (
	"bytes"
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/vacuumware/gitomat/internal/cli"
)

// gmJSONStatus returns what gm --json status prints on stdout for the state
// directory of the fixture.
func (f *fixture) gmJSONStatus() string {
	f.t.Helper()
	env := map[string]string{"GM_STATE_DIR": f.st.Root, "HOME": f.getenv("HOME")}
	var stdout, stderr bytes.Buffer
	cli.Main([]string{"--json", "status"}, strings.NewReader(""), &stdout, &stderr, func(k string) (string, bool) {
		v, ok := env[k]
		return v, ok
	})
	return stdout.String()
}

// overallOf returns the overall object of a status envelope, or nil if there
// is none.
func overallOf(t *testing.T, envelope string) map[string]any {
	t.Helper()
	var env struct {
		Data struct {
			Overall map[string]any `json:"overall"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(envelope), &env); err != nil {
		t.Fatal(err)
	}
	return env.Data.Overall
}

func TestStatusJSON(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	rec := f.get("/status.json")
	want := f.gmJSONStatus()
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "application/json" {
		t.Fatalf("GET /status.json = %d %s", rec.Code, rec.Header().Get("Content-Type"))
	}
	if !strings.HasPrefix(want, `{"ok":true,"data":{"projects":[{"project":"demo"`) || !strings.Contains(want, "ticket-001-run-001") {
		t.Fatalf("gm --json status = %s", want)
	}
	if got := rec.Body.String(); got != want {
		t.Errorf("body differs from gm --json status\n got %s\nwant %s", got, want)
	}
	got, wantOverall := overallOf(t, rec.Body.String()), overallOf(t, want)
	if got == nil || !reflect.DeepEqual(got, wantOverall) {
		t.Errorf("overall = %v, want %v", got, wantOverall)
	}
	if keys := slices.Sorted(maps.Keys(got)); !slices.Equal(keys, []string{"error", "needs_attention", "running"}) {
		t.Errorf("overall keys = %v", keys)
	}
	for header, value := range map[string]string{
		"Cache-Control": "no-store", "X-Content-Type-Options": "nosniff", "Content-Security-Policy": csp,
	} {
		if got := rec.Header().Get(header); got != value {
			t.Errorf("%s = %q, want %q", header, got, value)
		}
	}

	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodDelete} {
		req := httptest.NewRequest(method, "/status.json", nil)
		req.Header.Set("Origin", origin)
		if rec := f.do(req); rec.Code != http.StatusMethodNotAllowed {
			t.Errorf("%s /status.json = %d", method, rec.Code)
		}
	}
}

// brandOf returns the brand link of a page's header.
func brandOf(t *testing.T, body string) string {
	t.Helper()
	start := strings.Index(body, `<a class="sb-navbar__brand gm-brand" href="/">`)
	end := strings.Index(body, "</header>")
	if start < 0 || end < start {
		t.Fatalf("no brand link in\n%s", body)
	}
	return body[start:end]
}

// TestHeaderLamp checks that the header lamp follows the overall status of
// gm --json status as the page loads.
func TestHeaderLamp(t *testing.T) {
	t.Parallel()
	const (
		blue  = `fill="#2c63e6"`
		green = `fill="#2fbf5a"`
		red   = `fill="#d94040"`
		ring  = `class="gm-lamp__ring"`
		sheen = `class="gm-lamp__sheen"`
	)
	check := func(f *fixture, target string, status int, wantOverall map[string]any, want, banned []string) {
		t.Helper()
		if got := overallOf(t, f.gmJSONStatus()); wantOverall != nil && !reflect.DeepEqual(got, wantOverall) {
			t.Fatalf("overall = %v, want %v", got, wantOverall)
		}
		brand := brandOf(t, f.pageWithStatus(target, status))
		if !strings.HasSuffix(brand, "</svg>Gitomat</a>") {
			t.Errorf("GET %s: the lamp does not stand right before the name: %s", target, brand)
		}
		wantContains(t, brand, want...)
		for _, b := range banned {
			if strings.Contains(brand, b) {
				t.Errorf("GET %s: brand has %s: %s", target, b, brand)
			}
		}
	}

	f := newFixture(t)
	// Without a live daemon the status is an error, and red outranks green.
	check(f, "/", http.StatusOK, map[string]any{"running": true, "needs_attention": false, "error": true},
		[]string{red}, []string{blue, green, ring, sheen})

	f.holdDaemonLock()
	check(f, "/", http.StatusOK, map[string]any{"running": true, "needs_attention": false, "error": false},
		[]string{green, sheen}, []string{blue, red, ring})

	f.post(firstRunPath+"/stop", nil)
	check(f, firstRunPath, http.StatusOK, map[string]any{"running": false, "needs_attention": false, "error": false},
		[]string{blue}, []string{green, red, ring, sheen})

	if err := os.WriteFile(f.st.ConfigPath(), []byte("projects: [\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	check(f, "/", http.StatusInternalServerError, nil, []string{red, ring}, []string{blue, green, sheen})
}

func TestStatusJSONError(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	if err := os.WriteFile(f.st.ConfigPath(), []byte("projects: [\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	rec := f.get("/status.json")
	want := f.gmJSONStatus()
	if !strings.HasPrefix(want, `{"ok":false,"error":{"code":`) {
		t.Fatalf("gm --json status = %s", want)
	}
	if rec.Code != http.StatusInternalServerError || rec.Header().Get("Content-Type") != "application/json" {
		t.Errorf("GET /status.json = %d %s", rec.Code, rec.Header().Get("Content-Type"))
	}
	if got := rec.Body.String(); got != want {
		t.Errorf("body differs from gm --json status\n got %s\nwant %s", got, want)
	}
}
