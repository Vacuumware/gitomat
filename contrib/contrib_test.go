package contrib_test

import (
	"bufio"
	"os"
	"strings"
	"testing"
)

// unitDirectives returns each key=value of a systemd unit file by section.
func unitDirectives(t *testing.T, path string) map[string]map[string][]string {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	sections := map[string]map[string][]string{}
	var section string
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		switch {
		case line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";"):
		case strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]"):
			section = strings.Trim(line, "[]")
			sections[section] = map[string][]string{}
		default:
			key, value, ok := strings.Cut(line, "=")
			if !ok || section == "" {
				t.Fatalf("%s: unexpected line %q", path, line)
			}
			sections[section][key] = append(sections[section][key], value)
		}
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	return sections
}

func TestSystemdUnit(t *testing.T) {
	unit := unitDirectives(t, "systemd/gitomat.service")
	want := map[string]map[string]string{
		"Service": {
			"Type":           "simple",
			"ExecStart":      "%h/.local/bin/gm up",
			"Environment":    "PATH=%h/.local/bin:/usr/local/bin:/usr/bin:/bin",
			"Restart":        "on-failure",
			"RestartSec":     "1",
			"KillMode":       "mixed",
			"TimeoutStopSec": "infinity",
		},
		"Install": {"WantedBy": "default.target"},
	}
	for section, keys := range want {
		for key, value := range keys {
			got := unit[section][key]
			if len(got) != 1 || got[0] != value {
				t.Errorf("[%s] %s = %q, want [%q]", section, key, got, value)
			}
		}
	}
	if got, ok := unit["Service"]["ExecReload"]; ok {
		t.Errorf("[Service] ExecReload = %q, want none", got)
	}
}

func TestReadmeCoversOperations(t *testing.T) {
	b, err := os.ReadFile("README.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{
		"loginctl enable-linger",
		"journalctl --user -u gitomat",
		"go build -o ~/.local/bin/gm.new ./cmd/gm",
		"mv ~/.local/bin/gm.new ~/.local/bin/gm",
		"systemctl --user restart gitomat",
		"systemctl --user daemon-reload",
		`kill -TERM "$(systemctl --user show -p MainPID --value gitomat)"`,
		"drain requested",
		"drained; exiting",
		"systemctl --user reset-failed gitomat",
	} {
		if !strings.Contains(string(b), s) {
			t.Errorf("README.md does not mention %q", s)
		}
	}
	for _, s := range []string{"SIGUSR1", "systemctl --user reload gitomat"} {
		if strings.Contains(string(b), s) {
			t.Errorf("README.md mentions %q", s)
		}
	}
}
