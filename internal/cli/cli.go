// Package cli is the command-line driving adapter for gm. It parses arguments,
// calls the shared app use-cases, and renders plain text or --json output.
package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/vacuumware/gitomat/internal/app"
)

// invocation carries everything a command handler needs.
type invocation struct {
	ctx    context.Context
	args   parsedArgs
	stdin  io.Reader
	stdout io.Writer
	stderr io.Writer
	json   bool
	getenv func(string) string
}

// output is a successful command result: data is the --json payload, text the
// plain stdout rendering, and hint optional guidance printed on stderr. A
// long-running command that already wrote its result sets written.
type output struct {
	data any
	text string
	hint string

	written bool
}

// envelope is the single JSON object written to stdout with --json (spec §6.1).
type envelope struct {
	OK    bool       `json:"ok"`
	Data  any        `json:"data,omitempty"`
	Error *app.Error `json:"error,omitempty"`
}

// conflictCodes exit with status 2; every other error code exits with 1 (spec §6.2).
var conflictCodes = map[string]bool{
	"stale_branch": true, "stale_sha": true, "gate_decided": true, "superseded": true,
	"stopped": true, "invalid_state": true, "ticket_busy": true, "ticket_has_active_run": true,
	"ticket_deleted": true, "not_stale": true, "merge_conflict": true, "workflow_changed": true,
	"repo_dirty": true, "land_pending": true, app.CodeWorkerForbidden: true,
}

// Main runs gm with args (excluding the program name) and returns the exit
// code. lookupEnv has the semantics of os.LookupEnv so that the worker guard
// can tell a set-but-empty GM_WORKER_RUN from an unset one.
func Main(args []string, stdin io.Reader, stdout, stderr io.Writer, lookupEnv func(string) (string, bool)) int {
	jsonOut := wantsJSON(args)
	out, err := dispatch(&invocation{ctx: context.Background(), stdin: stdin, stdout: stdout, stderr: stderr, json: jsonOut}, args, lookupEnv)
	if err != nil {
		// stdout carries only one JSON object, so a late error goes to stderr.
		return writeError(stdout, stderr, jsonOut && !out.written, err)
	}
	if !out.written {
		writeOutput(stdout, jsonOut, out)
	}
	if out.hint != "" {
		io.WriteString(stderr, out.hint)
	}
	return 0
}

func writeOutput(stdout io.Writer, jsonOut bool, out output) {
	if jsonOut {
		writeJSON(stdout, envelope{OK: true, Data: out.data})
	} else {
		io.WriteString(stdout, out.text)
	}
}

func dispatch(inv *invocation, args []string, lookupEnv func(string) (string, bool)) (output, error) {
	cmd, rest, usage, err := resolveCommand(args)
	if err != nil {
		return output{}, err
	}
	if cmd == nil {
		return helpOutput(usage), nil
	}
	spec := flagSpec{}
	for k, v := range globalFlags {
		spec[k] = v
	}
	for k, v := range cmd.flags {
		spec[k] = v
	}
	parsed, err := parseArgs(rest, spec)
	if err != nil {
		return output{}, usageErrorf("gm %s: %v", cmd.name, err)
	}
	if parsed.bools["help"] {
		return helpOutput(commandUsage(cmd)), nil
	}
	if _, inWorker := lookupEnv("GM_WORKER_RUN"); cmd.mutating && inWorker {
		return output{}, app.Errorf(app.CodeWorkerForbidden, "gm %s is not allowed inside a worker run (GM_WORKER_RUN is set)", cmd.name)
	}
	if n := len(parsed.positional); n < cmd.minArgs || n > cmd.maxArgs {
		return output{}, usageErrorf("gm %s: wrong number of arguments\n%s", cmd.name, commandUsage(cmd))
	}
	if cmd.run == nil {
		return output{}, app.Errorf(app.CodeNotImplemented, "gm %s is not implemented yet", cmd.name)
	}
	inv.args = parsed
	inv.getenv = func(key string) string {
		v, _ := lookupEnv(key)
		return v
	}
	return cmd.run(inv)
}

// resolveCommand finds the leaf command named by args and returns it with the
// remaining arguments. Only global flags may precede the command words. When
// help is requested before a leaf command is known, it returns a nil command
// and the usage text to show.
func resolveCommand(args []string) (*command, []string, string, error) {
	var words, rest []string
	help := false
	for i, arg := range args {
		want := 1
		if len(words) > 0 {
			if _, isGroup := groups[words[0]]; isGroup {
				want = 2
			}
		}
		if len(words) == want {
			rest = append(rest, args[i:]...)
			break
		}
		switch {
		case arg == "--json":
			rest = append(rest, arg)
		case arg == "-h" || arg == "--help":
			help = true
		case strings.HasPrefix(arg, "-"):
			return nil, nil, "", usageErrorf("unknown flag %s before command", arg)
		default:
			words = append(words, arg)
		}
	}

	if len(words) == 0 {
		if help {
			return nil, nil, topUsage(), nil
		}
		return nil, nil, "", usageErrorf("missing command\n%s", topUsage())
	}
	top := words[0]
	if subs, isGroup := groups[top]; isGroup {
		if len(words) < 2 {
			if help {
				return nil, nil, groupUsage(top), nil
			}
			return nil, nil, "", usageErrorf("gm %s: missing subcommand (%s)", top, strings.Join(subs, ", "))
		}
		cmd, ok := commands[top+" "+words[1]]
		if !ok {
			return nil, nil, "", usageErrorf("gm %s: unknown subcommand %q (%s)", top, words[1], strings.Join(subs, ", "))
		}
		return cmd, withHelp(rest, help), "", nil
	}
	cmd, ok := commands[top]
	if !ok {
		if relocatedActions[top] {
			return nil, nil, "", usageErrorf("unknown command %q; did you mean \"gm run %s\"?", top, top)
		}
		return nil, nil, "", usageErrorf("unknown command %q\n%s", top, topUsage())
	}
	return cmd, withHelp(rest, help), "", nil
}

func withHelp(rest []string, help bool) []string {
	if help {
		return append(rest, "--help")
	}
	return rest
}

func helpOutput(usage string) output {
	return output{data: map[string]string{"usage": usage}, text: usage}
}

func usageErrorf(format string, args ...any) error {
	return app.Errorf(app.CodeUsage, format, args...)
}

func writeError(stdout, stderr io.Writer, jsonOut bool, err error) int {
	var appErr *app.Error
	if !errors.As(err, &appErr) {
		appErr = app.Errorf(app.CodeIO, "%v", err)
	}
	if jsonOut {
		writeJSON(stdout, envelope{Error: appErr})
	} else {
		fmt.Fprintf(stderr, "gm: %s: %s\n", appErr.Code, strings.TrimRight(appErr.Message, "\n"))
	}
	if conflictCodes[appErr.Code] {
		return 2
	}
	return 1
}

func writeJSON(w io.Writer, v any) {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	enc.Encode(v)
}
