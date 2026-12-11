package etcd_test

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
// adding or removing one is a decision in a review and never a side effect. A
// provider that can restart the program says so with RestartTrigger and asks for it
// with the WithRestartOnChange of its own package, and in no other way.
func TestTheExportedNamesAreTheOnesListed(t *testing.T) {
	want := []string{
		"Config",
		"Config.Format",
		"Config.GoString",
		"Config.MarshalText",
		"Config.String",
		"DefaultEndpoint",
		"DefaultTimeout",
		"Dial",
		"DialOption",
		"MaxCheckKeys",
		"MaxEndpoints",
		"MaxFields",
		"MaxPrefixBytes",
		"MaxTimeout",
		"MaxTotalBytes",
		"MaxValueBytes",
		"MinTimeout",
		"New",
		"Option",
		"OptionFunc",
		"Options",
		"Provider",
		"Provider.Check",
		"Provider.Close",
		"Provider.Describe",
		"Provider.RemoteLayer",
		"Provider.RestartTrigger",
		"Provider.Unmarshal",
		"WithClient",
		"WithConfig",
		"WithDialOptions",
		"WithEndpoints",
		"WithLogger",
		"WithLogin",
		"WithPlaintext",
		"WithRestartOnChange",
		"WithSlogLogger",
		"WithTLS",
		"WithTLSFiles",
		"WithTimeout",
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
