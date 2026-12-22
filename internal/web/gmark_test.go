package web_test

import (
	"strings"
	"testing"

	"github.com/vacuumware/gitomat/internal/web"
)

func TestGmarkScript(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	plain := f.handler
	gmark := web.Handler(f.st, f.getenv, web.Options{
		Listen: []string{"127.0.0.1:8787"}, AllowedOrigin: publicOrigin,
		GmarkScriptURL: "https://dev.tailnet.ts.net:8443/gmark.js?v=1&t=2",
	})
	const script = `<script src="https://dev.tailnet.ts.net:8443/gmark.js?v=1&amp;t=2"></script>` + "\n"
	const wantCSP = csp + "; script-src https://dev.tailnet.ts.net:8443; connect-src https://dev.tailnet.ts.net:8443"

	for _, target := range []string{"/", "/projects/demo/tickets/ticket-001", "/projects/demo/workflows", "/projects/nope"} {
		f.handler = plain
		without := f.get(target)
		if got := without.Header().Get("Content-Security-Policy"); got != csp {
			t.Errorf("GET %s without gmark: CSP = %q", target, got)
		}
		if strings.Contains(without.Body.String(), "<script") {
			t.Errorf("GET %s without gmark has a script", target)
		}
		f.handler = gmark
		with := f.get(target)
		if got := with.Header().Get("Content-Security-Policy"); got != wantCSP {
			t.Errorf("GET %s with gmark: CSP = %q", target, got)
		}
		if with.Code != without.Code {
			t.Errorf("GET %s: status %d with gmark, %d without", target, with.Code, without.Code)
		}
		want := strings.Replace(without.Body.String(), "</main>\n</body>", "</main>\n"+script+"</body>", 1)
		if body := with.Body.String(); body != want || strings.Count(body, "<script") != 1 {
			t.Errorf("GET %s with gmark:\n%s\nwant:\n%s", target, body, want)
		}
	}
}

func TestGmarkScriptDefaultPort(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.handler = web.Handler(f.st, f.getenv, web.Options{GmarkScriptURL: "http://Dev.Example:80/gmark.js"})
	want := csp + "; script-src http://dev.example; connect-src http://dev.example"
	if got := f.get("/").Header().Get("Content-Security-Policy"); got != want {
		t.Errorf("CSP = %q, want %q", got, want)
	}
}
