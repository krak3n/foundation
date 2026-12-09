package foundation_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"slices"
	"strings"
	"testing"
)

// The exported names of the package are the ones listed here and no others, so
// adding or removing one is a decision in a review and never a side effect. The
// options of Run that chose providers, and the old Load, are gone: f.Config() is the one
// way to choose and read configuration.
func TestTheExportedNamesAreTheOnesListed(t *testing.T) {
	want := []string{
		"Config",
		"Config.Add",
		"Config.Load",
		"Config.Set",
		"Config.Strict",
		"DefaultDryRunTimeout",
		"DefaultTimeout",
		"F",
		"F.Cleanup",
		"F.Config",
		"F.Context",
		"F.DryRun",
		"F.Fail",
		"F.Help",
		"F.Log",
		"F.Name",
		"F.Parallel",
		"F.Path",
		"F.Probes",
		"F.Restart",
		"F.Run",
		"F.SetTimeout",
		"F.Shutdown",
		"F.Skip",
		"F.String",
		"F.Timeout",
		"F.Watch",
		"Func",
		"Option",
		"OptionFunc",
		"Options",
		"Probes",
		"RestartPolicy",
		"Run",
		"Version",
		"WithArgs",
		"WithDryRun",
		"WithDryRunTimeout",
		"WithHelpOutput",
		"WithLookupEnv",
		"WithRestartPolicy",
	}

	got := exportedNames(t)

	for _, name := range got {
		if !slices.Contains(want, name) {
			t.Errorf("%s is exported and not in the list", name)
		}
	}

	for _, name := range want {
		if !slices.Contains(got, name) {
			t.Errorf("%s is in the list and not exported", name)
		}
	}
}

// exportedNames is every exported function, type, variable and constant of the
// package, and the exported methods of its exported types, from the files that are
// not tests, sorted.
func exportedNames(t *testing.T) []string {
	t.Helper()

	fset := token.NewFileSet()

	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}

	var names []string

	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".go") || strings.HasSuffix(entry.Name(), "_test.go") {
			continue
		}

		file, err := parser.ParseFile(fset, entry.Name(), nil, 0)
		if err != nil {
			t.Fatal(err)
		}

		for _, decl := range file.Decls {
			switch d := decl.(type) {
			case *ast.FuncDecl:
				if !d.Name.IsExported() {
					continue
				}

				if d.Recv == nil {
					names = append(names, d.Name.Name)

					continue
				}

				if recv := receiverName(d.Recv.List[0].Type); ast.IsExported(recv) {
					names = append(names, recv+"."+d.Name.Name)
				}
			case *ast.GenDecl:
				for _, spec := range d.Specs {
					switch s := spec.(type) {
					case *ast.TypeSpec:
						if s.Name.IsExported() {
							names = append(names, s.Name.Name)
						}
					case *ast.ValueSpec:
						for _, n := range s.Names {
							if n.IsExported() {
								names = append(names, n.Name)
							}
						}
					}
				}
			}
		}
	}

	slices.Sort(names)

	return slices.Compact(names)
}

// receiverName is the type a method belongs to, without the star or the type
// parameters.
func receiverName(expr ast.Expr) string {
	switch e := expr.(type) {
	case *ast.StarExpr:
		return receiverName(e.X)
	case *ast.IndexExpr:
		return receiverName(e.X)
	case *ast.Ident:
		return e.Name
	}

	return ""
}
