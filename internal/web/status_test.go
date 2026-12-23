package web_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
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
	if got, want := overallOf(t, rec.Body.String()), overallOf(t, want); got == nil || !reflect.DeepEqual(got, want) {
		t.Errorf("overall = %v, want %v", got, want)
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
