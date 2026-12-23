package workflow

import (
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vacuumware/gitomat/internal/verdict"
)

const validV2 = `---
schema_version: 2
name: demo
max_rounds: 3
steps:
  - name: implement
    change:
      runner: claude
      model: opus
      timeout: 30m
  - name: test
    check:
      - run: [go, test, ""]
        timeout: 10m
    on_reject: implement
  - name: review
    check:
      - id: review-claude
        runner: claude
      - id: review-codex
        runner: codex
        timeout: 5m
    on_reject: implement
---
preamble

## review-codex
inspect

## implement
build
### notes
help

## review-claude
look
`

const commandOnlyV2 = `---
schema_version: 2
name: demo
steps:
  - name: test
    check:
      - run: [go, test]
---`

func TestParse(t *testing.T) {
	want := Workflow{SchemaVersion: 2, Name: "demo", MaxRounds: 3, Steps: []Step{
		{Name: "implement", Change: &Change{Runner: "claude", Model: "opus", Timeout: 30 * time.Minute, Prompt: "build\n### notes\nhelp"}},
		{Name: "test", OnReject: "implement", Check: []Evaluator{{ID: "test", Run: []string{"go", "test", ""}, Timeout: 10 * time.Minute}}},
		{Name: "review", OnReject: "implement", Check: []Evaluator{
			{ID: "review-claude", Runner: "claude", Prompt: "look"},
			{ID: "review-codex", Runner: "codex", Timeout: 5 * time.Minute, Prompt: "inspect"},
		}},
	}}
	for _, input := range []string{validV2, strings.ReplaceAll(validV2, "\n", "\r\n")} {
		w, err := Parse("dir/demo.md", []byte(input))
		if err != nil || !reflect.DeepEqual(w, want) || !w.HasChange() {
			t.Fatalf("%+v %v", w, err)
		}
	}
	for _, input := range []string{commandOnlyV2, commandOnlyV2 + "\n", commandOnlyV2 + "\nnotes\n"} {
		w, err := Parse("demo.md", []byte(input))
		if err != nil || w.MaxRounds != 1 || w.HasChange() {
			t.Errorf("%+v %v", w, err)
		}
	}
}

func TestParseAccepts(t *testing.T) {
	for _, c := range [][2]string{
		{"max_rounds: 3", "max_rounds: 1"},
		{"id: review-claude", "id: review"},
		{"- run:", "- id: unit\n        run:"},
	} {
		input := strings.ReplaceAll(validV2, c[0], c[1])
		if c[1] == "id: review" {
			input = strings.Replace(input, "## review-claude", "## review", 1)
		}
		if _, err := Parse("demo.md", []byte(input)); err != nil {
			t.Errorf("%q => %q: %v", c[0], c[1], err)
		}
	}
}

func TestParseRejects(t *testing.T) {
	const evaluators = `      - id: review-claude
        runner: claude
      - id: review-codex
        runner: codex
        timeout: 5m
`
	for _, c := range [][2]string{
		{"---\n", ""}, {"---\npreamble", "preamble"},
		{"schema_version: 2", "schema_version: 1"}, {"schema_version: 2", "schema_version: 2.0"}, {"schema_version: 2", "schema_version: '2'"}, {"schema_version: 2\n", ""},
		{"name: demo", "name: other"}, {"name: demo", "name: demo\nname: demo"}, {"name: demo", "name: demo\nbad: x"}, {"name: demo", "name: 3"},
		{"name: demo\n", "name: demo\n---\nname: demo\n"},
		{"max_rounds: 3\n", ""}, {"max_rounds: 3", "max_rounds: 0"}, {"max_rounds: 3", "max_rounds: 1.5"}, {"max_rounds: 3", "max_rounds: null"},
		{"name: test", "name: implement"}, {"name: test", "name: 3bad"}, {"  - name: test\n", "  - on_reject: implement\n"},

		{"    change:\n      runner: claude\n      model: opus\n      timeout: 30m\n", ""},
		{"    change:\n", "    check: [{run: [go]}]\n    change:\n"},
		{"      runner: claude\n      model", "      model"}, {"runner: claude", "runner: gemini"}, {"runner: claude", "runner: ''"},
		{"model: opus", "model: ''"}, {"model: opus", "model: null"}, {"model: opus", "model: 4"}, {"model: opus", "run: [go]"},
		{"timeout: 30m", "timeout: 0s"}, {"timeout: 30m", "timeout: -1m"}, {"timeout: 30m", "timeout: soon"}, {"timeout: 30m", "timeout: 30"},
		{"timeout: 30m", "timeout: 30m\n    on_reject: implement"},

		{evaluators, "      []\n"}, {evaluators, "      runner: claude\n"}, {evaluators, "      - review\n"},
		{`[go, test, ""]`, "[]"}, {`[go, test, ""]`, "go"}, {`[go, test, ""]`, "['', test]"}, {`[go, test, ""]`, "[' ', test]"}, {`[go, test, ""]`, "[go, 1]"},
		{"timeout: 10m", "model: opus"}, {"timeout: 10m", "runner: codex"}, {"timeout: 10m", "timeout: 0m"},
		{"- id: review-claude\n        runner: claude", "- id: review-claude"},
		{"- id: review-claude\n        runner", "- runner"}, {"id: review-claude", "id: ''"}, {"id: review-claude", "id: Bad"},
		{"id: review-claude", "id: review-codex"}, {"id: review-claude", "id: test"}, {"id: review-claude", "id: implement"},

		{"on_reject: implement", "on_reject: test"}, {"on_reject: implement", "on_reject: review"}, {"on_reject: implement", "on_reject: missing"}, {"on_reject: implement", "on_reject: ''"},

		{"inspect", " "}, {"inspect", "x\n## implement\ny"}, {"inspect", "x\n## extra\ny"}, {"inspect", "x\n## test\ny"}, {"inspect", "x\n##\ny"},
		{"## review-codex", "### review-codex"},
	} {
		input := strings.Replace(validV2, c[0], c[1], 1)
		if input == validV2 {
			t.Fatalf("%q does not occur", c[0])
		}
		if _, err := Parse("demo.md", []byte(input)); err == nil || !strings.HasPrefix(err.Error(), "demo.md: ") {
			t.Errorf("%q => %q: %v", c[0], c[1], err)
		}
	}
	for _, c := range [][2]string{
		{"steps:", "max_rounds: 1\nsteps:"}, {"steps:", "max_rounds: 0\nsteps:"},
		{"  - name: test\n    check:\n      - run: [go, test]\n", ""}, {commandOnlyV2, "---\n\n---\n"},
	} {
		if _, err := Parse("demo.md", []byte(strings.Replace(commandOnlyV2, c[0], c[1], 1))); err == nil {
			t.Errorf("accepted %q => %q", c[0], c[1])
		}
	}
	later := strings.Replace(commandOnlyV2, "name: demo", "name: demo\nmax_rounds: 2", 1)
	later = strings.TrimSuffix(later, "---") + "    on_reject: fix\n  - name: fix\n    change: {runner: codex}\n---\n## fix\nx"
	if _, err := Parse("demo.md", []byte(later)); err == nil || !strings.Contains(err.Error(), "earlier change step") {
		t.Errorf("on_reject to a later change: %v", err)
	}
	if _, err := Parse("bad_name.md", []byte(strings.Replace(validV2, "demo", "bad_name", 1))); err == nil {
		t.Error("accepted invalid name")
	}
}

func TestParseAllowProtectedPaths(t *testing.T) {
	parse := func(list string) (Workflow, error) {
		return Parse("demo.md", []byte(strings.Replace(commandOnlyV2, "steps:", "allow_protected_paths: "+list+"\nsteps:", 1)))
	}
	w, err := parse(`["./specs/", docs//public, VISION.md, .gitomat2]`)
	if want := []string{"specs/", "docs/public", "VISION.md", ".gitomat2"}; err != nil || !slices.Equal(w.AllowProtectedPaths, want) {
		t.Fatalf("%q %v", w.AllowProtectedPaths, err)
	}
	if p := w.Explain(Defaults{}); !slices.Equal(p.AllowProtectedPaths, w.AllowProtectedPaths) {
		t.Errorf("plan allow_protected_paths = %q", p.AllowProtectedPaths)
	}
	if w, err := Parse("demo.md", []byte(commandOnlyV2)); err != nil || w.AllowProtectedPaths != nil {
		t.Fatalf("%q %v", w.AllowProtectedPaths, err)
	}
	for _, list := range []string{
		"[]", "specs/", "null", "[3]", "[{a: b}]", `[""]`, "[.]", "[/specs]", "[../specs]", "[specs/../x]",
		"[.gitomat]", "[.gitomat/]", "[./.gitomat/workflows]", "[.gitomat/workflows/spec.md]", "[specs/, .gitomat]",
	} {
		if _, err := parse(list); err == nil || !strings.HasPrefix(err.Error(), "demo.md: ") {
			t.Errorf("accepted allow_protected_paths: %s (%v)", list, err)
		}
	}
}

func mustParse(t *testing.T) Workflow {
	t.Helper()
	w, err := Parse("demo.md", []byte(validV2))
	if err != nil {
		t.Fatal(err)
	}
	return w
}

func TestResolve(t *testing.T) {
	w := mustParse(t)
	type settings struct {
		model   string
		timeout time.Duration
	}
	for _, c := range []struct {
		d    Defaults
		want [4]settings
	}{
		{Defaults{}, [4]settings{{"opus", 30 * time.Minute}, {"", 10 * time.Minute}, {"", 15 * time.Minute}, {"", 5 * time.Minute}}},
		{Defaults{Runner: "claude", Model: "sonnet", StepTimeout: time.Hour}, [4]settings{{"opus", 30 * time.Minute}, {"", 10 * time.Minute}, {"sonnet", time.Hour}, {"", 5 * time.Minute}}},
		{Defaults{Runner: "codex", Model: "gpt"}, [4]settings{{"opus", 30 * time.Minute}, {"", 10 * time.Minute}, {"", 15 * time.Minute}, {"gpt", 5 * time.Minute}}},
		{Defaults{Model: "gpt"}, [4]settings{{"opus", 30 * time.Minute}, {"", 10 * time.Minute}, {"", 15 * time.Minute}, {"", 5 * time.Minute}}},
	} {
		r := w.Resolve(c.d)
		change, reviews := r.Steps[0].Change, r.Steps[2].Check
		got := [4]settings{{change.Model, change.Timeout}}
		for i, ev := range append(slices.Clone(r.Steps[1].Check), reviews...) {
			got[i+1] = settings{ev.Model, ev.Timeout}
		}
		if got != c.want {
			t.Errorf("%+v: %+v", c.d, got)
		}
	}
	if !reflect.DeepEqual(w, mustParse(t)) {
		t.Error("Resolve changed its receiver")
	}
}

func TestExplain(t *testing.T) {
	p := mustParse(t).Explain(Defaults{Runner: "codex", Model: "gpt"})
	want := []PlanStep{
		{Name: "implement", Kind: "change", Invocations: []PlanInvocation{{ID: "implement", Runner: "claude", Model: "opus", Timeout: "30m0s", Prompt: "build\n### notes\nhelp"}}},
		{Name: "test", Kind: "check", OnReject: "implement", Invocations: []PlanInvocation{{ID: "test", Run: []string{"go", "test", ""}, Timeout: "10m0s"}}},
		{Name: "review", Kind: "check", OnReject: "implement", Invocations: []PlanInvocation{
			{ID: "review-claude", Runner: "claude", Timeout: "15m0s", Prompt: "look"}, {ID: "review-codex", Runner: "codex", Model: "gpt", Timeout: "5m0s", Prompt: "inspect"},
		}},
	}
	if p.Name != "demo" || p.MaxRounds != 3 || !reflect.DeepEqual(p.Steps, want) {
		t.Errorf("%+v", p)
	}
	var rules []string
	for _, r := range p.Rules {
		rules = append(rules, r.Rule)
	}
	if !slices.Equal(rules, []string{RuleAnyError, RuleAllAccepted, RuleNoOnReject, RuleBudgetExhausted, RuleLoopBack}) {
		t.Error(rules)
	}
}

func TestDecideCheck(t *testing.T) {
	wf := mustParse(t)
	noLoop := mustParse(t)
	noLoop.Steps[2].OnReject = ""
	report := func(id, outcome string) EvalOutcome {
		return EvalOutcome{Evaluator: id, Outcome: outcome, Summary: "s", Findings: []verdict.Finding{{Severity: "nit", Message: "m"}}}
	}
	reviews := func(claude, codex string) []EvalOutcome {
		return []EvalOutcome{report("review-claude", claude), report("review-codex", codex)}
	}
	anyError := CheckDecision{Rule: RuleAnyError, Outcome: RunError}
	for name, c := range map[string]struct {
		wf          Workflow
		step, round int
		outcomes    []EvalOutcome
		want        CheckDecision
	}{
		"error beats pass":    {wf, 2, 1, reviews(Pass, Error), anyError},
		"error beats fail":    {wf, 2, 3, reviews(Fail, Error), anyError},
		"unknown outcome":     {wf, 2, 1, reviews(Pass, ""), anyError},
		"missing evaluator":   {wf, 2, 1, reviews(Pass, Pass)[:1], anyError},
		"repeated evaluator":  {wf, 2, 1, []EvalOutcome{report("review-codex", Pass), report("review-codex", Pass)}, anyError},
		"no outcomes":         {wf, 2, 1, nil, anyError},
		"advance":             {wf, 1, 2, []EvalOutcome{report("test", Pass)}, CheckDecision{Rule: RuleAllAccepted, NextStep: 2, NextRound: 2, AcceptedSHA: "sha"}},
		"accept last step":    {wf, 2, 3, reviews(Pass, Pass), CheckDecision{Rule: RuleAllAccepted, Outcome: RunPassed, AcceptedSHA: "sha"}},
		"no on_reject":        {noLoop, 2, 3, reviews(Pass, Fail), CheckDecision{Rule: RuleNoOnReject, Outcome: RunFailed}},
		"budget exhausted":    {wf, 2, 3, reviews(Fail, Pass), CheckDecision{Rule: RuleBudgetExhausted, Outcome: RunFailed}},
		"loop with all notes": {wf, 2, 2, reviews(Fail, Pass), CheckDecision{Rule: RuleLoopBack, NextStep: 0, NextRound: 3, Feedback: reviews(Fail, Pass)}},
	} {
		if got := DecideCheck(c.wf, c.step, c.round, "sha", c.outcomes); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %+v, want %+v", name, got, c.want)
		}
	}
}

func TestEndOutcome(t *testing.T) {
	for _, c := range [][3]string{{"a", "a", "passed"}, {"b", "a", "unvalidated"}, {"a", "", "unvalidated"}, {"", "", "unvalidated"}} {
		if got := EndOutcome(c[0], c[1]); got != c[2] {
			t.Error(c, got)
		}
	}
}
