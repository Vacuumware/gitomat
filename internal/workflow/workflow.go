package workflow

import (
	"fmt"
	"io"
	"iter"
	"path"
	"strings"
	"time"

	"github.com/vacuumware/gitomat/internal/ids"
	"go.yaml.in/yaml/v3"
)

type Workflow struct {
	SchemaVersion int `yaml:"schema_version"`
	Name          string
	MaxRounds     int `yaml:"max_rounds"`
	Steps         []Step
	LastWritable  int `yaml:"-"`
}

type Step struct {
	ID       string
	Type     string
	Runner   string
	Model    string
	Readonly bool
	// IncludePriorFindings gives a readonly review step the verdict of its
	// previous attempt in the same run.
	IncludePriorFindings bool `yaml:"include_prior_findings,omitempty"`
	Cmd                  []string
	Timeout              time.Duration
	OnFail               string `yaml:"on_fail"`
	Prompt               string `yaml:"-"`
}

func Parse(filename string, data []byte) (Workflow, error) {
	var w Workflow
	if err := w.parse(path.Base(filename), strings.ReplaceAll(string(data), "\r\n", "\n")); err != nil {
		return Workflow{}, fmt.Errorf("%s: %w", filename, err)
	}
	return w, nil
}

func (w *Workflow) parse(file, text string) error {
	rest, ok := strings.CutPrefix(text, "---\n")
	header, body, end := strings.Cut(rest, "\n---\n")
	if !ok || !end {
		return fmt.Errorf("missing frontmatter delimiters")
	}
	var doc yaml.Node
	if err := yaml.Unmarshal([]byte(header), &doc); err != nil {
		return err
	}
	if len(doc.Content) != 1 {
		return fmt.Errorf("empty frontmatter")
	}
	if err := checkTypes(doc.Content[0], "workflow", "!!map"); err != nil {
		return err
	}
	d := yaml.NewDecoder(strings.NewReader(header))
	d.KnownFields(true)
	if err := d.Decode(w); err != nil {
		return err
	}
	if d.Decode(&yaml.Node{}) != io.EOF {
		return fmt.Errorf("expected one YAML document")
	}
	if w.SchemaVersion != 1 {
		return fmt.Errorf("schema_version must be 1")
	}
	if !ids.ValidWorkflow(w.Name) || file != w.Name+".md" {
		return fmt.Errorf("invalid or mismatched name %q", w.Name)
	}
	if w.MaxRounds < 1 {
		return fmt.Errorf("max_rounds must be positive")
	}
	if len(w.Steps) == 0 {
		return fmt.Errorf("steps required")
	}
	var steps *yaml.Node
	for k, v := range fields(doc.Content[0]) {
		if k == "steps" {
			steps = v
		}
	}
	seen := map[string]bool{}
	writable := map[string]bool{}
	agents := map[string]*Step{}
	w.LastWritable = -1
	exec, review := -1, -1
	for i := range w.Steps {
		s := &w.Steps[i]
		if !ids.ValidStep(s.ID) || seen[s.ID] {
			return fmt.Errorf("steps[%d].id invalid or duplicate %q", i, s.ID)
		}
		seen[s.ID] = true
		if err := s.validate(steps.Content[i], writable); err != nil {
			return fmt.Errorf("steps[%d] %s: %w", i, s.ID, err)
		}
		switch s.Type {
		case "agent":
			agents[s.ID] = s
			if s.Readonly {
				review = i
			} else {
				w.LastWritable = i
				writable[s.ID] = true
			}
		case "exec":
			exec = i
		case "gate":
			if i != len(w.Steps)-1 {
				return fmt.Errorf("steps[%d]: gate must be last", i)
			}
		default:
			return fmt.Errorf("steps[%d].type invalid", i)
		}
	}
	if w.Steps[len(w.Steps)-1].Type != "gate" {
		return fmt.Errorf("steps require final gate")
	}
	if w.LastWritable < 0 || exec < w.LastWritable || review < w.LastWritable {
		return fmt.Errorf("steps require writable agent followed by exec and readonly review")
	}
	return prompts(body, agents, w.Steps)
}

func fields(n *yaml.Node) iter.Seq2[string, *yaml.Node] {
	return func(yield func(string, *yaml.Node) bool) {
		for i := 0; i < len(n.Content); i += 2 {
			if !yield(n.Content[i].Value, n.Content[i+1]) {
				return
			}
		}
	}
}

// Check tags before decoding because YAML permits scalar coercion, including float to int.
func checkTypes(n *yaml.Node, field, tag string) error {
	if n.ShortTag() != tag || n.Kind == yaml.AliasNode {
		return fmt.Errorf("%s: expected %s", field, tag)
	}
	switch tag {
	case "!!map":
		if n.Kind != yaml.MappingNode {
			return fmt.Errorf("%s: expected mapping", field)
		}
		for i := 0; i < len(n.Content); i += 2 {
			key, v := n.Content[i], n.Content[i+1]
			if key.Kind != yaml.ScalarNode || key.ShortTag() != "!!str" {
				return fmt.Errorf("%s: expected string field name", field)
			}
			k := key.Value
			want := "!!str"
			switch k {
			case "timeout":
				if _, err := time.ParseDuration(v.Value); err != nil {
					return fmt.Errorf("timeout: %w", err)
				}
			case "schema_version", "max_rounds":
				want = "!!int"
			case "readonly", "include_prior_findings":
				want = "!!bool"
			case "steps", "cmd":
				want = "!!seq"
			}
			if err := checkTypes(v, k, want); err != nil {
				return err
			}
		}
	case "!!seq":
		if n.Kind != yaml.SequenceNode {
			return fmt.Errorf("%s: expected list", field)
		}
		want := "!!str"
		if field == "steps" {
			want = "!!map"
		}
		for _, v := range n.Content {
			if err := checkTypes(v, field, want); err != nil {
				return err
			}
		}
	default:
		if n.Kind != yaml.ScalarNode {
			return fmt.Errorf("%s: expected scalar", field)
		}
	}
	return nil
}

func (s Step) validate(n *yaml.Node, writable map[string]bool) error {
	for k := range fields(n) {
		switch k {
		case "id", "type":
			continue
		case "model", "runner", "readonly":
			if s.Type == "agent" {
				continue
			}
		case "include_prior_findings":
			if s.Type == "agent" && s.Readonly {
				continue
			}
		case "cmd":
			if s.Type == "exec" {
				continue
			}
		case "timeout":
			if s.Type != "gate" && s.Timeout > 0 {
				continue
			}
		case "on_fail":
			if (s.Type == "exec" || s.Readonly) && writable[s.OnFail] {
				continue
			}
		}
		return fmt.Errorf("invalid %s for %s", k, s.Type)
	}
	if s.Type == "exec" && (len(s.Cmd) == 0 || s.Cmd[0] == "") {
		return fmt.Errorf("cmd requires executable")
	}
	return nil
}

func prompts(body string, agents map[string]*Step, steps []Step) error {
	var current *Step
	var lines []string
	finish := func() error {
		if current != nil {
			current.Prompt = strings.TrimSpace(strings.Join(lines, "\n"))
			if current.Prompt == "" {
				return fmt.Errorf("empty ## %s", current.ID)
			}
		}
		return nil
	}
	for _, line := range strings.Split(body, "\n") {
		h := strings.TrimSpace(line)
		if h != "##" && !strings.HasPrefix(h, "## ") && !strings.HasPrefix(h, "##\t") {
			lines = append(lines, line)
			continue
		}
		if err := finish(); err != nil {
			return err
		}
		id := strings.TrimSpace(h[2:])
		current = agents[id]
		if current == nil {
			return fmt.Errorf("unexpected or duplicate ## %s", id)
		}
		delete(agents, id)
		lines = nil
	}
	if err := finish(); err != nil {
		return err
	}
	for _, s := range steps {
		if agents[s.ID] != nil {
			return fmt.Errorf("missing ## %s", s.ID)
		}
	}
	return nil
}
