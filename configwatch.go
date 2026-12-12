package foundation

import (
	"errors"
	"reflect"

	"go.krak3n.dev/foundation/config"
	"go.krak3n.dev/foundation/internal/nilcheck"
)

// asksToRestart says whether the provider asked to have the program restart on
// change, which it does by having a trigger to give or by failing to say.
func asksToRestart(p config.Provider, path []string) bool {
	if nilcheck.Is(p) {
		return false
	}

	t, err := restartTrigger(p, path)

	return t != nil || err != nil
}

// refuseUnwatched fails when a provider that asked to restart the program is given
// to Load without being part of the program's configuration, as nothing would
// watch it and the program would believe it reloads.
func (f *F) refuseUnwatched(providers []config.Provider) {
	for _, p := range providers {
		if !asksToRestart(p, f.root.Path()) || inStack(f.root.sharedProviders(false), p) {
			continue
		}

		f.Fail(errors.New("a provider that asked to restart the program when its files change is not part of the configuration of the program, so nothing would watch it: give it to f.Config().Add"))
	}
}

// inStack says whether p is one of the providers, by identity. A provider that
// can't be compared, which includes one whose fields hold something that can't be
// (comparing would panic), is not found.
func inStack(stack []config.Provider, p config.Provider) bool {
	if !reflect.ValueOf(p).Comparable() {
		return false
	}

	for _, q := range stack {
		if q != nil && reflect.TypeOf(q) == reflect.TypeOf(p) && reflect.ValueOf(q).Comparable() && q == p {
			return true
		}
	}

	return false
}
