package foundation_test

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

// What a test gives a helper to say how the program is configured. They are not
// options of Run: the root function says them with f.Config(), so runWith sets
// them there.
type (
	// providers is what the program reads, and nothing else: Set.
	providers []config.Provider

	// added is what the program reads as well as the defaults: Add.
	added []config.Provider

	// strict turns strict mode on (on) or only names what it ignores.
	strict struct {
		on     bool
		ignore []string
	}
)

func withProviders(p ...config.Provider) providers { return p }

func withAdded(p ...config.Provider) added { return p }

func withStrict() strict { return strict{on: true} }

func withStrictIgnore(patterns ...string) strict { return strict{ignore: patterns} }

// runWith runs fn as the root function of a program with what the test gave:
// options of Run, and the providers and strict mode that the root function sets.
func runWith(name string, fn foundation.Func, extras ...any) {
	var (
		opts      []foundation.Option
		set       providers
		given     bool
		adds      added
		strictOn  bool
		ignoreAll []string
	)

	for _, e := range extras {
		switch v := e.(type) {
		case providers:
			given = true
			set = append(set, v...)
		case added:
			adds = append(adds, v...)
		case strict:
			strictOn = strictOn || v.on
			ignoreAll = append(ignoreAll, v.ignore...)
		case foundation.Option:
			opts = append(opts, v)
		case []foundation.Option:
			opts = append(opts, v...)
		case nil:
		default:
			panic(fmt.Sprintf("runWith: unexpected %T", e))
		}
	}

	if len(ignoreAll) > 0 && !strictOn {
		panic("runWith: patterns to ignore without strict mode: they would be dropped")
	}

	foundation.Run(name, configured(fn, func(c *foundation.Config) {
		if strictOn {
			c.Strict(ignoreAll...)
		}

		if given {
			c.Set(set...)
		}

		if len(adds) > 0 {
			c.Add(adds...)
		}
	}), opts...)
}
