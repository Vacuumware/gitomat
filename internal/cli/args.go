package cli

import (
	"fmt"
	"strings"
)

// flagSpec maps a long flag name to whether it takes a value.
type flagSpec map[string]bool

// globalFlags are accepted by every command and before the command word.
var globalFlags = flagSpec{"json": false, "help": false}

// parsedArgs holds positional arguments and flags parsed from a command line.
type parsedArgs struct {
	positional []string
	values     map[string]string
	bools      map[string]bool
}

func (p parsedArgs) value(name string) (string, bool) {
	v, ok := p.values[name]
	return v, ok
}

// parseArgs parses flags interspersed with positional arguments, unlike
// flag.FlagSet, which stops at the first positional argument. Value flags
// accept "--name value" and "--name=value"; "-" is a positional value (stdin)
// and "--" ends flag parsing. "-h" is the only short flag.
func parseArgs(args []string, spec flagSpec) (parsedArgs, error) {
	p := parsedArgs{values: map[string]string{}, bools: map[string]bool{}}
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--":
			p.positional = append(p.positional, args[i+1:]...)
			return p, nil
		case arg == "-" || !strings.HasPrefix(arg, "-"):
			p.positional = append(p.positional, arg)
		case arg == "-h":
			p.bools["help"] = true
		case strings.HasPrefix(arg, "--"):
			name, val, hasVal := strings.Cut(arg[2:], "=")
			takesValue, known := spec[name]
			if !known {
				return p, fmt.Errorf("unknown flag --%s", name)
			}
			if !takesValue {
				if hasVal {
					return p, fmt.Errorf("flag --%s does not take a value", name)
				}
				p.bools[name] = true
				continue
			}
			if !hasVal {
				if i+1 >= len(args) || isRecognizedFlag(args[i+1], spec) {
					return p, fmt.Errorf("flag --%s requires a value", name)
				}
				i++
				val = args[i]
			}
			if _, dup := p.values[name]; dup {
				return p, fmt.Errorf("flag --%s given more than once", name)
			}
			p.values[name] = val
		default:
			return p, fmt.Errorf("unknown flag %s", arg)
		}
	}
	return p, nil
}

// isRecognizedFlag reports whether arg is a flag parseArgs would accept, so a
// value flag followed directly by one (gm init --name --json) is reported as
// missing its value instead of silently swallowing the next flag.
func isRecognizedFlag(arg string, spec flagSpec) bool {
	if arg == "-h" || arg == "--" {
		return true
	}
	name, ok := strings.CutPrefix(arg, "--")
	if !ok {
		return false
	}
	name, _, _ = strings.Cut(name, "=")
	_, known := spec[name]
	return known
}

// wantsJSON reports whether --json appears before any "--" terminator, so
// errors found while parsing can still be rendered as JSON.
func wantsJSON(args []string) bool {
	for _, a := range args {
		if a == "--" {
			return false
		}
		if a == "--json" {
			return true
		}
	}
	return false
}
