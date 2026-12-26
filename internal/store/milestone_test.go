package store

import (
	"errors"
	"strings"
	"testing"
)

func TestCheckMilestone(t *testing.T) {
	for _, m := range []string{"v0.3", "v1.0-rc.1", "Sprint 3", "2027 Q1 launch", "x", strings.Repeat("é", 64)} {
		if err := CheckMilestone(m); err != nil {
			t.Errorf("CheckMilestone(%q) = %v, want nil", m, err)
		}
	}
	for name, m := range map[string]string{
		"empty":         "",
		"65 characters": strings.Repeat("a", 65),
		"leading space": " v0.3",
		"trailing tab":  "v0.3\t",
		"newline":       "v0\n3",
		"carriage":      "v0.3\r",
		"nul":           "v0\x003",
		"escape":        "v\x1b[1m",
		"del":           "v0.3\x7f",
		"c1 control":    "v0.3\u0085x",
		"invalid utf-8": "v0.\xff",
		"only spaces":   "   ",
		"leading nbsp":  "\u00a0v0.3",
	} {
		if err := CheckMilestone(m); err == nil {
			t.Errorf("%s: CheckMilestone(%q) = nil, want error", name, m)
		}
	}
}

func TestTicketMilestoneRoundTrip(t *testing.T) {
	in := sampleTicket("Body.\n")
	in.Milestone = "Sprint 3"
	data, err := EncodeTicket(in)
	if err != nil {
		t.Fatal(err)
	}
	want := "---\nid: ticket-001\ntitle: Add gm version flag\nworkflow: default\n" +
		"created_at: 2026-12-20T16:00:00Z\ncreated_by: assistant\nmilestone: Sprint 3\n---\n\nBody.\n"
	if string(data) != want {
		t.Fatalf("encoded:\n%s\nwant:\n%s", data, want)
	}
	out, err := DecodeTicket("/x/ticket-001.md", data)
	if err != nil {
		t.Fatal(err)
	}
	if out != in {
		t.Fatalf("round trip:\n got %+v\nwant %+v", out, in)
	}

	in.Deleted = true
	data, err = EncodeTicket(in)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(string(data), "created_by: assistant\nmilestone: Sprint 3\ndeleted: true\n---\n\nBody.\n") {
		t.Fatalf("deleted ticket with milestone:\n%s", data)
	}
}

// A ticket file written before milestones existed is read and re-encoded
// byte for byte the same.
func TestTicketWithoutMilestoneUnchanged(t *testing.T) {
	const file = "---\nid: ticket-001\ntitle: T\nworkflow: default\ncreated_at: 2026-12-20T16:00:00Z\ncreated_by: me\ndeleted: true\n---\n\nBody.\n"
	tk, err := DecodeTicket("/x/ticket-001.md", []byte(file))
	if err != nil {
		t.Fatal(err)
	}
	if tk.Milestone != "" {
		t.Fatalf("milestone = %q, want empty", tk.Milestone)
	}
	data, err := EncodeTicket(tk)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != file {
		t.Fatalf("re-encoded:\n%s\nwant:\n%s", data, file)
	}
}

func TestDecodeTicketRejectsInvalidMilestone(t *testing.T) {
	const ok = "---\nid: ticket-001\ntitle: T\nworkflow: default\ncreated_at: 2026-12-20T16:00:00Z\ncreated_by: me\n"
	for name, line := range map[string]string{
		"empty":         "milestone: \"\"\n",
		"null":          "milestone:\n",
		"tilde":         "milestone: ~\n",
		"leading space": "milestone: \" v0.3\"\n",
		"newline":       "milestone: \"v0\\n3\"\n",
		"too long":      "milestone: " + strings.Repeat("a", 65) + "\n",
		"list":          "milestone: [v0.3]\n",
		"number":        "milestone: 3\n",
	} {
		_, err := DecodeTicket("/x/ticket-001.md", []byte(ok+line+"---\n"))
		var tErr *TicketError
		if !errors.As(err, &tErr) {
			t.Errorf("%s: got %v, want TicketError", name, err)
		}
	}
	if _, err := EncodeTicket(Ticket{ID: "ticket-001", Title: "T", Workflow: "default", CreatedAt: created, CreatedBy: "me", Milestone: "v0.3\n"}); err == nil {
		t.Error("EncodeTicket accepted an invalid milestone")
	}
}

func TestConfigCurrentMilestone(t *testing.T) {
	const project = "schema_version: 1\nprojects:\n  demo:\n    repo_path: /r\n    branch: main\n"
	c, err := DecodeConfig([]byte(project + "    current_milestone: v0.3\n"))
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Validate(env()); err != nil {
		t.Fatal(err)
	}
	if got := c.Projects["demo"].CurrentMilestone; got != "v0.3" {
		t.Fatalf("current_milestone = %q", got)
	}
	data, err := EncodeConfig(c)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "current_milestone: v0.3\n") {
		t.Fatalf("encoded config lacks current_milestone:\n%s", data)
	}

	c, err = DecodeConfig([]byte(project))
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Validate(env()); err != nil {
		t.Fatal(err)
	}
	if got := c.Projects["demo"].CurrentMilestone; got != "" {
		t.Fatalf("absent current_milestone = %q", got)
	}
	if data, _ := EncodeConfig(c); strings.Contains(string(data), "current_milestone") {
		t.Fatalf("absent current_milestone is encoded:\n%s", data)
	}

	for name, line := range map[string]string{
		"empty": "    current_milestone: \"\"\n",
		"null":  "    current_milestone:\n",
		"int":   "    current_milestone: 3\n",
	} {
		_, err := DecodeConfig([]byte(project + line))
		var cErr *ConfigError
		if !errors.As(err, &cErr) || !strings.Contains(err.Error(), "current_milestone") {
			t.Errorf("%s: got %v, want a current_milestone ConfigError", name, err)
		}
	}
	for name, line := range map[string]string{
		"trailing space": "    current_milestone: \"v0.3 \"\n",
		"control":        "    current_milestone: \"v0\\t3\"\n",
		"too long":       "    current_milestone: " + strings.Repeat("a", 65) + "\n",
	} {
		c, err := DecodeConfig([]byte(project + line))
		if err != nil {
			t.Errorf("%s: unexpected decode error %v", name, err)
			continue
		}
		err = c.Validate(env())
		var cErr *ConfigError
		if !errors.As(err, &cErr) || !strings.Contains(err.Error(), "current_milestone") {
			t.Errorf("%s: got %v, want a current_milestone ConfigError", name, err)
		}
	}
}
