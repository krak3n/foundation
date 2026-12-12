package config_test

import (
	"testing"

	"go.krak3n.dev/foundation/config"
)

// A program that wants to restart when a file changes says so on the provider that
// reads it, in code, with an option that every file provider takes. Nothing in an
// environment or a document can ask for it, and without it a provider is never
// watched: the zero value is off.
func TestWithRestartOnChange(t *testing.T) {
	tests := map[string]struct {
		opts []config.FileOption
		want config.FileSettings
	}{
		"not asked for":      {nil, config.FileSettings{}},
		"asked for":          {[]config.FileOption{config.WithRestartOnChange()}, config.FileSettings{RestartOnChange: true}},
		"twice":              {[]config.FileOption{config.WithRestartOnChange(), config.WithRestartOnChange()}, config.FileSettings{RestartOnChange: true}},
		"beside the others":  {[]config.FileOption{config.WithRequired(), config.WithRestartOnChange(), config.WithoutPermissionCheck()}, config.FileSettings{Required: true, RestartOnChange: true, NoPermissionCheck: true}},
		"the other way":      {[]config.FileOption{config.WithoutPermissionCheck(), config.WithRestartOnChange()}, config.FileSettings{RestartOnChange: true, NoPermissionCheck: true}},
		"inside a slice":     {[]config.FileOption{config.FileOptions{config.WithRestartOnChange()}}, config.FileSettings{RestartOnChange: true}},
		"a nil beside it":    {[]config.FileOption{nil, config.WithRestartOnChange()}, config.FileSettings{RestartOnChange: true}},
		"others without it":  {[]config.FileOption{config.WithRequired(), config.WithoutPermissionCheck()}, config.FileSettings{Required: true, NoPermissionCheck: true}},
		"a slice, no option": {[]config.FileOption{config.FileOptions{}}, config.FileSettings{}},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			if got := config.ResolveFile(tt.opts...); got != tt.want {
				t.Fatalf("ResolveFile = %+v, want %+v", got, tt.want)
			}
		})
	}
}

// Asking for a restart on change turns nothing else off: the permission check is
// still on and a missing file is still skipped, unless those are asked for too.
func TestRestartOnChangeLeavesTheOtherDefaultsAlone(t *testing.T) {
	got := config.ResolveFile(config.WithRestartOnChange())

	if got.NoPermissionCheck || got.Required {
		t.Errorf("WithRestartOnChange changed another setting: %+v", got)
	}
}
