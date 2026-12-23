package app

import (
	"testing"

	"github.com/vacuumware/gitomat/internal/gittest"
	"github.com/vacuumware/gitomat/internal/runstate"
	"github.com/vacuumware/gitomat/internal/store"
)

func editWorkflow(header string) string {
	return "---\nschema_version: 2\nname: default\n" + header + `steps:
  - name: edit
    change: {runner: codex}
---
## edit
Edit.
`
}

func TestWorkflowAllowProtectedPaths(t *testing.T) {
	t.Parallel()
	const allowSpecs = "allow_protected_paths: [\"specs/\"]\n"
	cases := map[string]struct{ header, file, reason string }{
		"spec workflow writes specs":     {allowSpecs, "specs/0001-x/spec.md", ""},
		"spec workflow writes AGENTS.md": {allowSpecs, "AGENTS.md", runstate.ProtectedPath},
		"spec workflow writes .gitomat":  {allowSpecs, ".gitomat/workflows/default.md", runstate.ProtectedPath},
		"default workflow writes specs":  {"", "specs/0001-x/spec.md", runstate.ProtectedPath},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newRunFixture(t, editWorkflow(c.header))
			f.setConfig(func(cfg *store.Config) {
				p := cfg.Projects["demo"]
				p.ProtectedPaths = []string{"specs/", "AGENTS.md"}
				cfg.Projects["demo"] = p
			})
			r := f.execute(fakes(writes(t, c.file, "x\n"), nil))
			if c.reason != "" {
				wantFailed(t, r, c.reason)
				return
			}
			if r.state.Status != runstate.Unvalidated {
				t.Fatalf("state = %s (%s)", r.state.Status, r.state.Reason)
			}
			res, err := f.approve(testRun, r.state.HeadSHA)
			if err != nil {
				t.Fatal(err)
			}
			if got := f.git("diff", "--name-only", r.state.BaseSHA, "main"); res.State != runstate.Merged || got != c.file {
				t.Fatalf("approve = %+v, diff = %q", res, got)
			}
		})
	}
}

func TestLandAllowProtectedPaths(t *testing.T) {
	cases := map[string]struct {
		files map[string]string
		code  string
	}{
		"allowed":       {map[string]string{"specs/a.md": "x\n"}, ""},
		"still guarded": {map[string]string{"specs/a.md": "x\n", "VISION.md": "x\n"}, CodeProtectedPath},
		"workflow":      {map[string]string{".gitomat/workflows/default.md": "x\n"}, CodeProtectedPath},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			repo := gittest.NewRepo(t, "demo", "main")
			f := newLandFixture(t, repo, "main", c.files, "specs/", "VISION.md")
			f.req.AllowProtectedPaths = []string{"specs/"}
			l, err := f.land(t)
			if c.code == "" {
				if err != nil {
					t.Fatal(err)
				}
				f.assertLanded(t, l, "main")
				return
			}
			wantCode(t, err, c.code)
			if f.branchSHA(t, "main") != f.req.BaseSHA {
				t.Fatal("protected change landed")
			}
		})
	}
}
