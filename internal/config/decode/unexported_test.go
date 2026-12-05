package decode_test

import (
	"strings"
	"testing"

	"go.krak3n.dev/foundation/config/env"
)

type hiddenString string

type hiddenInt int

// An unexported embedded field that is not a struct can't be set. A tag on one is a
// mistake that is reported, not a panic when a value turns up.
func TestATaggedUnexportedEmbeddedFieldIsAProblemNotAPanic(t *testing.T) {
	t.Parallel()

	const canary = "canary-hidden-4412"

	vars := env.WithMap(map[string]string{"SVC_X": canary, "SVC_N": "7"})

	for name, dst := range map[string]any{
		"common name": &struct {
			hiddenString `config:"x"`
		}{},
		"own tag": &struct {
			hiddenString `env:"X"`
		}{},
		"number": &struct {
			hiddenInt `config:"n"`
		}{},
		"pointer": &struct {
			*hiddenString `config:"x"`
		}{},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			err := env.New(vars).Unmarshal([]string{"svc"}, dst)
			if err == nil {
				t.Fatal("a field that can't be set was accepted")
			}

			if strings.Contains(err.Error(), canary) {
				t.Errorf("the error repeats the value: %v", err)
			}
		})
	}
}

// Without a tag it is left alone, as before.
func TestAnUntaggedUnexportedEmbeddedFieldIsIgnored(t *testing.T) {
	t.Parallel()

	var dst struct {
		hiddenString
	}

	if err := env.New(env.WithMap(nil)).Unmarshal([]string{"svc"}, &dst); err != nil {
		t.Fatal(err)
	}
}
