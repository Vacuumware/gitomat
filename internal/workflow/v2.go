package workflow

import (
	"errors"
	"fmt"
	"io"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/vacuumware/gitomat/internal/ids"
	"github.com/vacuumware/gitomat/internal/protect"
	"go.yaml.in/yaml/v3"
)

// Workflow is a validated schema_version 2 workflow.
type Workflow struct {
	SchemaVersion int `yaml:"schema_version"`
	Name          string
	// MaxRounds is 1 when no check sets on_reject.
	MaxRounds int `yaml:"max_rounds"`
	// AllowProtectedPaths holds normalized paths that this workflow's runs may
	// change although the project protects them. It never includes .gitomat.
	AllowProtectedPaths []string `yaml:"allow_protected_paths"`
	Steps               []Step
}

// Step has exactly one of Change and Check.
type Step struct {
	Name     string
	Change   *Change
	Check    []Evaluator
	OnReject string `yaml:"on_reject"`
}

// Change is an agent invocation that may publish a new candidate commit.
type Change struct {
	Runner  string
	Model   string
	Timeout time.Duration
	Prompt  string `yaml:"-"`
}

// Evaluator judges the candidate with exactly one of an agent (Runner) and a
// command (Run).
type Evaluator struct {
	ID      string
	Runner  string
	Model   string
	Run     []string
	Timeout time.Duration
	Prompt  string `yaml:"-"`
}

// HasChange reports whether any step can publish commits.
func (w Workflow) HasChange() bool {
	return slices.ContainsFunc(w.Steps, func(s Step) bool { return s.Change != nil })
}

// Parse parses and validates a schema_version 2 workflow file.
func Parse(filename string, data []byte) (Workflow, error) {
	w, err := parseV2(path.Base(filename), strings.ReplaceAll(string(data), "\r\n", "\n"))
	if err != nil {
		return Workflow{}, fmt.Errorf("%s: %w", filename, err)
	}
	return w, nil
}

func parseV2(file, text string) (Workflow, error) {
	var w Workflow
	rest, ok := strings.CutPrefix(text, "---\n")
	// The appended newline lets a workflow without prompts end at the delimiter.
	header, body, end := strings.Cut(rest+"\n", "\n---\n")
	if !ok || !end {
		return w, errors.New("missing frontmatter delimiters")
	}
	if err := decodeV2(header, &w); err != nil {
		return w, err
	}
	if w.SchemaVersion != 2 {
		return w, errors.New("schema_version must be 2")
	}
	if !ids.ValidWorkflow(w.Name) || file != w.Name+".md" {
		return w, fmt.Errorf("invalid or mismatched name %q", w.Name)
	}
	for i, p := range w.AllowProtectedPaths {
		n, err := protect.NormalizeAllowed(p)
		if err != nil {
			return w, fmt.Errorf("allow_protected_paths[%d]: %w", i, err)
		}
		w.AllowProtectedPaths[i] = n
	}
	if err := w.validateSteps(); err != nil {
		return w, err
	}
	if err := w.validateRounds(); err != nil {
		return w, err
	}
	return w, w.attachPrompts(body)
}

func decodeV2(header string, w *Workflow) error {
	var doc yaml.Node
	if err := yaml.Unmarshal([]byte(header), &doc); err != nil {
		return err
	}
	if len(doc.Content) != 1 {
		return errors.New("empty frontmatter")
	}
	if err := checkMapping("workflow", doc.Content[0]); err != nil {
		return err
	}
	d := yaml.NewDecoder(strings.NewReader(header))
	d.KnownFields(true)
	if err := d.Decode(w); err != nil {
		return err
	}
	if d.Decode(&yaml.Node{}) != io.EOF {
		return errors.New("expected one YAML document")
	}
	return nil
}

// checkMapping and checkField enforce what struct decoding cannot see: YAML
// coerces scalars (including float to int), and an explicitly empty or zero
// value is indistinguishable from an omitted one once decoded.
func checkMapping(field string, n *yaml.Node) error {
	if err := checkKind(field, n, yaml.MappingNode, "!!map"); err != nil {
		return err
	}
	for i := 0; i < len(n.Content); i += 2 {
		key := n.Content[i]
		if err := checkKind(field+" field name", key, yaml.ScalarNode, "!!str"); err != nil {
			return err
		}
		if err := checkField(key.Value, n.Content[i+1]); err != nil {
			return err
		}
	}
	return nil
}

func checkField(field string, n *yaml.Node) error {
	switch field {
	case "change":
		return checkMapping(field, n)
	case "steps", "check", "run", "allow_protected_paths":
		return checkList(field, n)
	case "schema_version", "max_rounds":
		if err := checkKind(field, n, yaml.ScalarNode, "!!int"); err != nil {
			return err
		}
		var v int
		if err := n.Decode(&v); err != nil {
			return err
		}
		if v < 1 {
			return fmt.Errorf("%s must be at least 1", field)
		}
		return nil
	}
	if err := checkKind(field, n, yaml.ScalarNode, "!!str"); err != nil {
		return err
	}
	if strings.TrimSpace(n.Value) == "" {
		return fmt.Errorf("%s must not be empty", field)
	}
	if field == "timeout" {
		if d, err := time.ParseDuration(n.Value); err != nil || d <= 0 {
			return fmt.Errorf("timeout %q must be a positive duration", n.Value)
		}
	}
	return nil
}

func checkList(field string, n *yaml.Node) error {
	if err := checkKind(field, n, yaml.SequenceNode, "!!seq"); err != nil {
		return err
	}
	if len(n.Content) == 0 {
		return fmt.Errorf("%s must not be empty", field)
	}
	for i, item := range n.Content {
		name := fmt.Sprintf("%s[%d]", field, i)
		var err error
		if field == "run" || field == "allow_protected_paths" {
			err = checkKind(name, item, yaml.ScalarNode, "!!str")
		} else {
			err = checkMapping(name, item)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func checkKind(field string, n *yaml.Node, kind yaml.Kind, tag string) error {
	if n.Kind != kind || n.ShortTag() != tag {
		return fmt.Errorf("%s: expected %s", field, tag)
	}
	return nil
}

// validateSteps checks every step and fills in defaulted evaluator IDs.
func (w *Workflow) validateSteps() error {
	if len(w.Steps) == 0 {
		return errors.New("steps required")
	}
	stepNames := map[string]bool{}
	for i, s := range w.Steps {
		if !ids.ValidStep(s.Name) || stepNames[s.Name] {
			return fmt.Errorf("steps[%d].name invalid or duplicate %q", i, s.Name)
		}
		stepNames[s.Name] = true
	}
	changes := map[string]bool{}
	evaluators := map[string]bool{}
	for i := range w.Steps {
		s := &w.Steps[i]
		if err := s.validate(changes); err != nil {
			return fmt.Errorf("step %s: %w", s.Name, err)
		}
		if s.Change != nil {
			changes[s.Name] = true
		}
		for _, ev := range s.Check {
			if evaluators[ev.ID] || ev.ID != s.Name && stepNames[ev.ID] {
				return fmt.Errorf("step %s: evaluator id %q is already used", s.Name, ev.ID)
			}
			evaluators[ev.ID] = true
		}
	}
	return nil
}

// validate checks one step and defaults the ID of a lone evaluator.
// earlierChanges holds the names of the change steps before it.
func (s *Step) validate(earlierChanges map[string]bool) error {
	if (s.Change == nil) == (s.Check == nil) {
		return errors.New("requires exactly one of change or check")
	}
	if s.Change != nil {
		if s.OnReject != "" {
			return errors.New("on_reject is only allowed on check steps")
		}
		return validateRunner(s.Change.Runner)
	}
	if s.OnReject != "" && !earlierChanges[s.OnReject] {
		return fmt.Errorf("on_reject %q must name an earlier change step", s.OnReject)
	}
	for i := range s.Check {
		ev := &s.Check[i]
		if ev.ID == "" && len(s.Check) == 1 {
			ev.ID = s.Name
		}
		if err := ev.validate(); err != nil {
			return fmt.Errorf("check[%d]: %w", i, err)
		}
	}
	return nil
}

func (ev Evaluator) validate() error {
	if !ids.ValidStep(ev.ID) {
		return fmt.Errorf("invalid or missing id %q", ev.ID)
	}
	if (ev.Runner == "") == (ev.Run == nil) {
		return errors.New("requires exactly one of runner or run")
	}
	if ev.Runner != "" {
		return validateRunner(ev.Runner)
	}
	if strings.TrimSpace(ev.Run[0]) == "" {
		return errors.New("run requires an executable")
	}
	if ev.Model != "" {
		return errors.New("model is not allowed with run")
	}
	return nil
}

func validateRunner(name string) error {
	if name != "claude" && name != "codex" {
		return fmt.Errorf("runner must be claude or codex, got %q", name)
	}
	return nil
}

func (w *Workflow) validateRounds() error {
	loops := slices.ContainsFunc(w.Steps, func(s Step) bool { return s.OnReject != "" })
	switch {
	case loops && w.MaxRounds == 0:
		return errors.New("max_rounds is required when a check sets on_reject")
	case !loops && w.MaxRounds != 0:
		return errors.New("max_rounds is only allowed when a check sets on_reject")
	case !loops:
		w.MaxRounds = 1
	}
	return nil
}

// attachPrompts assigns each "## <id>" section to its agent invocation.
func (w *Workflow) attachPrompts(body string) error {
	sections, err := promptSections(body)
	if err != nil {
		return err
	}
	take := func(id string, prompt *string) error {
		text, ok := sections[id]
		if !ok {
			return fmt.Errorf("missing ## %s", id)
		}
		*prompt = text
		delete(sections, id)
		return nil
	}
	for _, s := range w.Steps {
		if s.Change != nil {
			if err := take(s.Name, &s.Change.Prompt); err != nil {
				return err
			}
		}
		for i := range s.Check {
			if ev := &s.Check[i]; ev.Runner != "" {
				if err := take(ev.ID, &ev.Prompt); err != nil {
					return err
				}
			}
		}
	}
	for id := range sections {
		return fmt.Errorf("unexpected ## %s", id)
	}
	return nil
}

// promptSections splits body at its level-two headings. Text before the first
// heading is ignored.
func promptSections(body string) (map[string]string, error) {
	lines := map[string][]string{}
	id, inSection := "", false
	for _, line := range strings.Split(body, "\n") {
		h := strings.TrimSpace(line)
		if h != "##" && !strings.HasPrefix(h, "## ") && !strings.HasPrefix(h, "##\t") {
			if inSection {
				lines[id] = append(lines[id], line)
			}
			continue
		}
		id, inSection = strings.TrimSpace(h[2:]), true
		if _, ok := lines[id]; ok {
			return nil, fmt.Errorf("duplicate ## %s", id)
		}
		lines[id] = nil
	}
	sections := map[string]string{}
	for id, l := range lines {
		text := strings.TrimSpace(strings.Join(l, "\n"))
		if text == "" {
			return nil, fmt.Errorf("empty ## %s", id)
		}
		sections[id] = text
	}
	return sections, nil
}
