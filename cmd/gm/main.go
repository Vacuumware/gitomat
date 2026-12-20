// Command gm is the Gitomat CLI and orchestrator.
package main

import (
	"os"

	"github.com/vacuumware/gitomat/internal/cli"
)

func main() {
	os.Exit(cli.Main(os.Args[1:], os.Stdin, os.Stdout, os.Stderr, os.LookupEnv))
}
