package gitx_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/vacuumware/gitomat/internal/gittest"
	"github.com/vacuumware/gitomat/internal/gitx"
	"github.com/vacuumware/gitomat/internal/protect"
)

// gitHonoringReplace runs git in dir with gm's isolated environment minus
// GIT_NO_REPLACE_OBJECTS, i.e. the way Git sees the repository by default.
func gitHonoringReplace(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = slices.DeleteFunc(gitx.Env(os.Environ()), func(kv string) bool {
		return strings.HasPrefix(kv, "GIT_NO_REPLACE_OBJECTS=")
	})
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

func TestReplaceRefsCannotAlterDiffProtectionOrLanding(t *testing.T) {
	repo, base := protectedRepo(t)

	gittest.Git(t, repo, "switch", "--quiet", "--detach", base)
	gittest.WriteFile(t, repo, "VISION.md", "weakened\n")
	decoy := commitAll(t, repo)

	gittest.Git(t, repo, "switch", "--quiet", "--detach", base)
	gittest.WriteFile(t, repo, "src/main.go", "package main // real\n")
	head := commitAll(t, repo)
	headTree := gittest.Git(t, repo, "rev-parse", head+"^{tree}")
	gittest.Git(t, repo, "switch", "--quiet", "main")

	gittest.Git(t, repo, "update-ref", "refs/replace/"+head, decoy)
	if got := gitHonoringReplace(t, repo, "rev-parse", head+"^{tree}"); got == headTree {
		t.Fatal("replacement ref not honoured by default Git; test setup is ineffective")
	}

	changes, err := gitx.DiffChanges(ctx, repo, base, head)
	if err != nil {
		t.Fatal(err)
	}
	if len(changes) != 1 || changes[0].Path != "src/main.go" {
		t.Fatalf("DiffChanges = %+v, want only src/main.go", changes)
	}

	rules, err := protect.New([]string{"VISION.md"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	protected, err := gitx.ProtectedChanges(ctx, repo, base, head, rules)
	if err != nil {
		t.Fatal(err)
	}
	if len(protected) != 0 {
		t.Fatalf("ProtectedChanges = %v, want none", protected)
	}

	squash, err := gitx.SquashCommit(ctx, repo, head, base, "gm land")
	if err != nil {
		t.Fatal(err)
	}
	if got := gittest.Git(t, repo, "rev-parse", squash+"^{tree}"); got != headTree {
		t.Fatalf("squash tree = %s, want true head tree %s", got, headTree)
	}

	if err := gitx.LandBranch(ctx, repo, "main", squash, base, "gm land"); err != nil {
		t.Fatal(err)
	}
	if tip := gittest.Git(t, repo, "rev-parse", "main"); tip != squash {
		t.Fatalf("main = %s, want %s", tip, squash)
	}
	for name, want := range map[string]string{"VISION.md": "vision\n", "src/main.go": "package main // real\n"} {
		if data, err := os.ReadFile(filepath.Join(repo, name)); err != nil || string(data) != want {
			t.Fatalf("%s = %q, %v; want %q", name, data, err, want)
		}
	}
}
