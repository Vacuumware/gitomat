package verdict

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"
)

type Verdict struct {
	Verdict  string    `json:"verdict"`
	Summary  string    `json:"summary"`
	Findings []Finding `json:"findings"`
}

type Finding struct {
	Severity string `json:"severity"`
	Message  string `json:"message"`
	File     string `json:"file,omitempty"`
	Line     int    `json:"line,omitempty"`
}

func Parse(message string) (Verdict, error) {
	var v Verdict
	message = strings.TrimSpace(message)
	if strings.HasPrefix(message, "```") {
		lines := strings.Split(message, "\n")
		first := strings.TrimSpace(lines[0])
		if len(lines) < 3 || (first != "```" && first != "```json") || strings.TrimSpace(lines[len(lines)-1]) != "```" {
			return v, fmt.Errorf("invalid verdict fence")
		}
		message = strings.Join(lines[1:len(lines)-1], "\n")
	}
	if !utf8.ValidString(message) {
		return v, fmt.Errorf("invalid UTF-8")
	}
	if err := checkKeys(json.NewDecoder(strings.NewReader(message))); err != nil {
		return v, err
	}
	d := json.NewDecoder(strings.NewReader(message))
	d.DisallowUnknownFields()
	if err := d.Decode(&v); err != nil {
		return Verdict{}, err
	}
	if (v.Verdict != "pass" && v.Verdict != "fail") || strings.TrimSpace(v.Summary) == "" || v.Findings == nil {
		return Verdict{}, fmt.Errorf("invalid verdict, summary or findings")
	}
	for i, f := range v.Findings {
		switch f.Severity {
		case "blocker":
			v.Verdict = "fail"
		case "major", "minor", "nit":
		default:
			return Verdict{}, fmt.Errorf("invalid findings[%d].severity", i)
		}
		if strings.TrimSpace(f.Message) == "" {
			return Verdict{}, fmt.Errorf("empty findings[%d].message", i)
		}
	}
	return v, nil
}

// encoding/json otherwise folds field names and accepts repeated keys.
func checkKeys(d *json.Decoder) error {
	d.UseNumber()
	if err := value(d); err != nil {
		return err
	}
	if _, err := d.Token(); err != io.EOF {
		return fmt.Errorf("trailing verdict data")
	}
	return nil
}

func value(d *json.Decoder) error {
	tok, err := d.Token()
	if err != nil {
		return err
	}
	switch tok {
	case nil:
		return fmt.Errorf("unexpected null")
	case json.Delim('{'), json.Delim('['):
		seen := map[string]bool{}
		for d.More() {
			if tok == json.Delim('{') {
				key, err := d.Token()
				if err != nil {
					return err
				}
				k, _ := key.(string)
				switch k {
				case "verdict", "findings", "summary", "message", "severity", "file", "line":
				default:
					return fmt.Errorf("unknown key %q", k)
				}
				if seen[k] {
					return fmt.Errorf("duplicate or invalid key %q", k)
				}
				seen[k] = true
			}
			if err := value(d); err != nil {
				return err
			}
		}
		_, err = d.Token()
	}
	return err
}
