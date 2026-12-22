package gitomat_test

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// TestLearningsDoc keeps LEARNINGS.md complete and brand-neutral: it is a
// public document, so it must not leak hostnames, tailnets, or private paths.
func TestLearningsDoc(t *testing.T) {
	data, err := os.ReadFile("LEARNINGS.md")
	if err != nil {
		t.Fatal(err)
	}
	doc := string(data)

	if !strings.HasPrefix(doc, "# ") {
		t.Error("LEARNINGS.md must start with a level-1 heading")
	}
	sections := regexp.MustCompile(`(?m)^## \d+\. `).FindAllString(doc, -1)
	if len(sections) != 8 {
		t.Errorf("LEARNINGS.md has %d numbered sections, want 8", len(sections))
	}
	for _, term := range []string{
		"prior round", "stdout", "fail closed", "`default`", "`review`", "`spec`",
		"stale_branch", "gm run update", "merge queue", "gm up", "gm status", "backlog", "zero-JS",
	} {
		if !strings.Contains(doc, term) {
			t.Errorf("LEARNINGS.md does not mention %q", term)
		}
	}
	for _, leak := range []*regexp.Regexp{
		regexp.MustCompile(`/home/|/Users/|~/`),
		regexp.MustCompile(`(?i)\.ts\.net|tailnet|tailscale`),
		regexp.MustCompile(`(?i)\b(localhost|127\.0\.0\.1)\b|https?://`),
		regexp.MustCompile(`[\w.+-]+@[\w-]+\.[\w.]+`),
	} {
		if m := leak.FindString(doc); m != "" {
			t.Errorf("LEARNINGS.md contains non-neutral text %q", m)
		}
	}
}
