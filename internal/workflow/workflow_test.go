package workflow

import (
	"strings"
	"testing"
	"time"
)

const valid = `---
schema_version: 1
name: demo
max_rounds: 2
steps:
 - {id: write, type: agent, runner: codex, timeout: 1m}
 - {id: test, type: exec, cmd: [go, test], on_fail: write}
 - {id: review, type: agent, readonly: true, on_fail: write}
 - {id: approve, type: gate}
---
## review
inspect
## write
build
### notes
help`

func TestParse(t *testing.T) {
	for _, input := range []string{valid, strings.ReplaceAll(valid, "\n", "\r\n")} {
		w, err := Parse("dir/demo.md", []byte(input))
		if err != nil {
			t.Fatal(err)
		}
		if w.LastWritable != 0 || w.Steps[0].Timeout != time.Minute || w.Steps[0].Prompt != "build\n### notes\nhelp" || w.Steps[2].Prompt != "inspect" || w.MaxRounds != 2 {
			t.Fatal(w)
		}
	}
	for _, c := range [][2]string{
		{"---\n", ""}, {"schema_version: 1", "schema_version: 1.0"}, {"name: demo", "name: other"}, {"max_rounds: 2", ""}, {"max_rounds: 2", "max_rounds: 0"}, {"max_rounds: 2", "max_rounds: 1.5"}, {"max_rounds: 2", "max_rounds: '2'"}, {"steps:", "bad: true\nsteps:"},
		{"runner: codex", "bad: x"}, {"runner: codex", "runner: 3"}, {"timeout: 1m", "timeout: bad"}, {"timeout: 1m", "timeout: null"}, {"readonly: true", "readonly: yes"}, {"readonly: true", "readonly: 'true'"}, {"cmd: [go, test]", "cmd: go"}, {"[go, test]", "[go, 1]"}, {"[go, test]", "[]"}, {"cmd: [go, test], ", ""}, {"type: exec", "type: exec, readonly: false"}, {"runner: codex", "cmd: []"}, {"type: gate", "type: gate, model: ''"},
		{"id: test", "id: 3bad"}, {"id: test", "id: write"}, {"type: gate", "type: exec, cmd: [go]"}, {"type: gate}", "type: gate}\n - {id: g, type: gate}"}, {"type: gate}", "type: gate}\n - {id: x, type: exec, cmd: [go]}"},
		{"runner: codex", "on_fail: write"}, {"on_fail: write", "on_fail: review"}, {"on_fail: write", "on_fail: test"}, {"on_fail: write", "on_fail: missing"}, {"true, on_fail: write", "true, on_fail: test"}, {"true, on_fail: write", "false"}, {" - {id: test, type: exec, cmd: [go, test], on_fail: write}", ""},
		{"## review", "### review"}, {"inspect", " "}, {"inspect", "## extra"}, {"inspect", "## test\nx"}, {"inspect", "## approve\nx"}, {"inspect", "ok\n## review\nx"},
	} {
		input := strings.Replace(valid, c[0], c[1], 1)
		if _, err := Parse("demo.md", []byte(input)); err == nil || !strings.Contains(err.Error(), "demo.md") {
			t.Errorf("%q => %q: %v", c[0], c[1], err)
		}
	}
	if _, err := Parse("bad_name.md", []byte(strings.Replace(valid, "demo", "bad_name", 1))); err == nil {
		t.Error("accepted invalid name")
	}
}

func TestLastWritable(t *testing.T) {
	const edit = " - {id: edit, type: agent}\n"
	for _, tc := range []struct {
		before string
		valid  bool
	}{
		{"test", true}, {"review", false}, {"approve", false},
	} {
		marker := " - {id: " + tc.before
		input := strings.Replace(valid, marker, edit+marker, 1) + "\n## edit\nrevise"
		w, err := Parse("demo.md", []byte(input))
		if (err == nil) != tc.valid {
			t.Errorf("before %s: %v", tc.before, err)
		}
		if err == nil && (w.Steps[w.LastWritable].ID != "edit" || w.Steps[w.LastWritable+1].ID != "test") {
			t.Error(w)
		}
	}
	input := strings.ReplaceAll(valid, ", on_fail: write", "")
	input = strings.Replace(input, "runner: codex", "readonly: true", 1)
	if _, err := Parse("demo.md", []byte(input)); err == nil {
		t.Error("accepted workflow without writable agent")
	}
}

func TestIncludePriorFindings(t *testing.T) {
	for _, c := range []struct {
		old, new string
		want     bool
	}{
		{"readonly: true", "readonly: true, include_prior_findings: true", true},
		{"readonly: true", "readonly: true, include_prior_findings: false", false},
	} {
		w, err := Parse("demo.md", []byte(strings.Replace(valid, c.old, c.new, 1)))
		if err != nil || w.Steps[2].IncludePriorFindings != c.want {
			t.Errorf("%q: %v", c.new, err)
		}
	}
	if w, err := Parse("demo.md", []byte(valid)); err != nil || w.Steps[2].IncludePriorFindings {
		t.Errorf("default must be false: %v", err)
	}
	for _, c := range [][2]string{
		{"runner: codex", "runner: codex, include_prior_findings: true"},
		{"runner: codex", "runner: codex, include_prior_findings: false"},
		{"cmd: [go, test]", "cmd: [go, test], include_prior_findings: true"},
		{"type: gate}", "type: gate, include_prior_findings: true}"},
		{"readonly: true", "readonly: true, include_prior_findings: yes"},
		{"readonly: true", "readonly: true, include_prior_findings: 'true'"},
	} {
		if _, err := Parse("demo.md", []byte(strings.Replace(valid, c[0], c[1], 1))); err == nil || !strings.Contains(err.Error(), "demo.md") {
			t.Errorf("%q => %q: %v", c[0], c[1], err)
		}
	}
}
