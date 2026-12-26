package health_test

import (
	"go/ast"
	"go/parser"
	"go/types"
	"slices"
	"testing"
)

// An exported function type that names one of the package's unexported types is no
// use to anyone: no other package can write a function for it.
func TestExportedFunctionTypesCanBeWrittenElsewhere(t *testing.T) {
	for _, file := range parseSources(t) {
		ast.Inspect(file, func(n ast.Node) bool {
			spec, ok := n.(*ast.TypeSpec)
			if !ok || !spec.Name.IsExported() {
				return true
			}

			if fn, ok := spec.Type.(*ast.FuncType); ok {
				for _, name := range unexportedTypes(fn) {
					t.Errorf("%s names %s, which only this package can", spec.Name, name)
				}
			}

			return true
		})
	}
}

// The test above is only as good as what it looks for.
func TestUnexportedTypesAreFoundAnywhereInAFunctionType(t *testing.T) {
	t.Parallel()

	for src, want := range map[string][]string{
		"func(config)":                                      {"config"},
		"func(c *config)":                                   {"config"},
		"func(...*config)":                                  {"config"},
		"func([]config, map[key]string)":                    {"config", "key"},
		"func() (c config, err error)":                      {"config"},
		"func(func(*config) error)":                         {"config"},
		"func(chan struct{ field config })":                 {"config"},
		"func(Generic[config])":                             {"config"},
		"func(cfg *Config, n int) (s string, err error)":    nil,
		"func(ctx context.Context, r []monitor.Result) any": nil,
	} {
		expr, err := parser.ParseExpr(src)
		if err != nil {
			t.Fatalf("%s: %v", src, err)
		}

		if got := unexportedTypes(expr); !slices.Equal(got, want) {
			t.Errorf("%s: got %v, want %v", src, got, want)
		}
	}
}

// unexportedTypes are the types of this package's own that the type expr names and
// that no other package can.
func unexportedTypes(expr ast.Expr) []string {
	var names []string

	ast.Inspect(expr, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.Field:
			// Its type, and not the name of the parameter.
			names = append(names, unexportedTypes(n.Type)...)

			return false
		case *ast.SelectorExpr:
			// A type of another package.
			return false
		case *ast.Ident:
			// A lower case name that is not a builtin type is the package's own.
			if !n.IsExported() && types.Universe.Lookup(n.Name) == nil {
				names = append(names, n.Name)
			}
		}

		return true
	})

	return names
}
