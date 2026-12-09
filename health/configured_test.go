package health_test

import (
	"fmt"

	"go.krak3n.dev/foundation"
	"go.krak3n.dev/foundation/config"
)

// configured wraps a root function so that it chooses its providers first, as a
// program does with f.Config().
func configured(fn foundation.Func, setup func(*foundation.Config)) foundation.Func {
	return func(f *foundation.F) {
		setup(f.Config())

		fn(f)
	}
}

// providers is what a test gives a helper to be the program's providers. The root
// function sets them with f.Config(), so they are not an option of Run.
type providers []config.Provider

func withProviders(p ...config.Provider) providers { return p }

// runWith runs fn as the root function of a program with what the test gave:
// options of Run, and providers. With no providers the program reads nothing but
// the command line, so a test does not depend on the real environment.
func runWith(name string, fn foundation.Func, extras ...any) {
	var (
		opts []foundation.Option
		set  providers
	)

	for _, e := range extras {
		switch v := e.(type) {
		case providers:
			set = append(set, v...)
		case foundation.Option:
			opts = append(opts, v)
		case []foundation.Option:
			opts = append(opts, v...)
		default:
			panic(fmt.Sprintf("runWith: unexpected %T", e))
		}
	}

	foundation.Run(name, configured(fn, func(c *foundation.Config) { c.Set(set...) }), opts...)
}
