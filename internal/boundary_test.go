package internal_test

import (
	"go/parser"
	"go/token"
	"path/filepath"
	"strconv"
	"testing"
)

func TestDomainImports(t *testing.T) {
	for _, pkg := range []string{"ids", "workflow", "verdict", "protect", "gate", "runstate"} {
		files, err := filepath.Glob(pkg + "/*.go")
		if err != nil || len(files) == 0 {
			t.Fatalf("%s: %v", pkg, err)
		}
		for _, name := range files {
			f, err := parser.ParseFile(token.NewFileSet(), name, nil, parser.ImportsOnly)
			if err != nil {
				t.Fatal(err)
			}
			for _, imp := range f.Imports {
				p, err := strconv.Unquote(imp.Path.Value)
				if err != nil {
					t.Fatal(err)
				}
				switch p {
				case "flag", "os/exec", "net/http":
					t.Errorf("%s imports %s", name, p)
				}
			}
		}
	}
}
