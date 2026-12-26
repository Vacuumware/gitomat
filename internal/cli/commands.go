package cli

import (
	"fmt"
	"strings"
)

// command describes one leaf command such as "init" or "run approve".
type command struct {
	name     string
	synopsis string
	flags    flagSpec
	minArgs  int
	maxArgs  int
	// mutating commands are refused inside worker runs (GM_WORKER_RUN).
	mutating bool
	run      func(*invocation) (output, error)
}

// groups lists the subcommands of top-level commands that have them.
var groups = map[string][]string{
	"ticket":   {"new", "list", "show", "edit", "delete"},
	"workflow": {"list", "show", "explain"},
	"run":      {"new", "merge", "resume", "revise", "update", "approve", "stop"},
}

// topLevel is the order commands appear in usage output.
var topLevel = []string{"init", "ticket", "status", "workflow", "run", "up", "version"}

var commands = map[string]*command{
	"init": {
		synopsis: "gm init [<path>] [--name <project>] [--branch <name>]",
		flags:    flagSpec{"name": true, "branch": true},
		maxArgs:  1, mutating: true, run: runInit,
	},
	"ticket new": {
		synopsis: "gm ticket new <project> --title <text> [--body <md> | --body -] [--workflow <name>] [--milestone <m>] [--actor <name>]",
		flags:    flagSpec{"title": true, "body": true, "workflow": true, "milestone": true, "actor": true},
		minArgs:  1, maxArgs: 1, mutating: true, run: runTicketNew,
	},
	"ticket list": {
		synopsis: "gm ticket list [<project>] [--milestone <m>]",
		flags:    flagSpec{"milestone": true},
		maxArgs:  1, run: runTicketList,
	},
	"ticket show": {
		synopsis: "gm ticket show <project>/<ticket-id>",
		minArgs:  1, maxArgs: 1, run: runTicketShow,
	},
	"ticket edit": {
		synopsis: "gm ticket edit <project>/<ticket-id> --milestone <m> [--actor <name>]",
		flags:    flagSpec{"milestone": true, "actor": true},
		minArgs:  1, maxArgs: 1, mutating: true, run: runTicketEdit,
	},
	"ticket delete": {
		synopsis: "gm ticket delete <project>/<ticket-id>",
		minArgs:  1, maxArgs: 1, mutating: true, run: runTicketDelete,
	},
	"status": {
		synopsis: "gm status [<project>] [--all]\n       gm status <project>/<run-id> [--diff | --log]",
		flags:    flagSpec{"all": false, "diff": false, "log": false},
		maxArgs:  1, run: runStatus,
	},
	"run new": {
		synopsis: "gm run new <project>/<ticket-id> [--actor <name>]",
		flags:    flagSpec{"actor": true},
		minArgs:  1, maxArgs: 1, mutating: true, run: runRunNew,
	},
	"run revise": {
		synopsis: "gm run revise <project>/<run-id> --sha <sha> [--comment <text> | --comment -] [--actor <name>]",
		flags:    flagSpec{"sha": true, "comment": true, "actor": true},
		minArgs:  1, maxArgs: 1, mutating: true, run: runRunRevise,
	},
	"run update": {
		synopsis: "gm run update <project>/<run-id> --sha <sha> [--actor <name>]",
		flags:    flagSpec{"sha": true, "actor": true},
		minArgs:  1, maxArgs: 1, mutating: true, run: runRunUpdate,
	},
	"workflow list": {
		synopsis: "gm workflow list <project>",
		minArgs:  1, maxArgs: 1, run: runWorkflowList,
	},
	"workflow show": {
		synopsis: "gm workflow show <project> <workflow>\n       gm workflow show <project>/<run-id>",
		minArgs:  1, maxArgs: 2, run: runWorkflowShow,
	},
	"workflow explain": {
		synopsis: "gm workflow explain <project> <workflow>",
		minArgs:  2, maxArgs: 2, run: runWorkflowExplain,
	},
	"run resume": {
		synopsis: "gm run resume <project>/<run-id> [--actor <name>]",
		flags:    flagSpec{"actor": true},
		minArgs:  1, maxArgs: 1, mutating: true, run: runRunResume,
	},
	"run merge": {
		synopsis: "gm run merge <project>/<run-id> --sha <sha> [--actor <name>]",
		flags:    flagSpec{"sha": true, "actor": true},
		minArgs:  1, maxArgs: 1, mutating: true, run: runRunMerge,
	},
	"run approve": {
		synopsis: "gm run approve <project>/<run-id> --sha <sha> [--actor <name>]",
		flags:    flagSpec{"sha": true, "actor": true},
		minArgs:  1, maxArgs: 1, mutating: true, run: runRunMerge,
	},
	"run stop": {
		synopsis: "gm run stop <project>/<run-id> [--actor <name>]",
		flags:    flagSpec{"actor": true},
		minArgs:  1, maxArgs: 1, mutating: true, run: runRunStop,
	},
	"up": {
		synopsis: "gm up [--listen <addr>]",
		flags:    flagSpec{"listen": true},
		mutating: true, run: runUp,
	},
	"version": {
		synopsis: "gm version\n       gm --version",
		run:      runVersion,
	},
}

func init() {
	for name, c := range commands {
		c.name = name
	}
}

// relocatedActions are run actions that some users may type at the top level.
var relocatedActions = map[string]bool{"approve": true, "revise": true, "update": true, "stop": true}

func topUsage() string {
	var b strings.Builder
	b.WriteString("gm — Gitomat software factory\n\nUsage:\n")
	for _, name := range topLevel {
		if subs, ok := groups[name]; ok {
			for _, sub := range subs {
				fmt.Fprintf(&b, "  %s\n", indentSynopsis(commands[name+" "+sub].synopsis))
			}
			continue
		}
		fmt.Fprintf(&b, "  %s\n", indentSynopsis(commands[name].synopsis))
	}
	b.WriteString("\nGlobal flags:\n  --json      print one JSON object on stdout\n  -h, --help  show help\n  --version   show version (before any command)\n")
	return b.String()
}

func groupUsage(group string) string {
	var b strings.Builder
	b.WriteString("Usage:\n")
	for _, sub := range groups[group] {
		fmt.Fprintf(&b, "  %s\n", indentSynopsis(commands[group+" "+sub].synopsis))
	}
	return b.String()
}

func commandUsage(c *command) string {
	return "Usage:\n  " + indentSynopsis(c.synopsis) + "\n"
}

func indentSynopsis(s string) string {
	return strings.ReplaceAll(s, "\n       ", "\n  ")
}
