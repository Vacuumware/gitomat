package ids

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// pureDirs are the domain-core packages (relative to internal/) that must stay
// free of I/O adapters. Packages that do not exist yet are skipped.
var pureDirs = []string{"ids", "workflow", "verdict", "runstate", "gate", "protect"}

var forbiddenImports = []string{"net/http", "flag", "os/exec"}

func TestPurePackagesHaveNoForbiddenImports(t *testing.T) {
	checked := 0
	for _, dir := range pureDirs {
		path := filepath.Join("..", dir)
		if _, err := os.Stat(path); os.IsNotExist(err) {
			continue
		}
		files, err := filepath.Glob(filepath.Join(path, "*.go"))
		if err != nil {
			t.Fatal(err)
		}
		for _, file := range files {
			if strings.HasSuffix(file, "_test.go") {
				continue
			}
			f, err := parser.ParseFile(token.NewFileSet(), file, nil, parser.ImportsOnly)
			if err != nil {
				t.Fatal(err)
			}
			for _, imp := range f.Imports {
				p, _ := strconv.Unquote(imp.Path.Value)
				for _, bad := range forbiddenImports {
					if p == bad || strings.HasPrefix(p, bad+"/") {
						t.Errorf("%s imports forbidden package %q", file, p)
					}
				}
			}
			checked++
		}
	}
	if checked == 0 {
		t.Fatal("no pure package files were checked")
	}
}
