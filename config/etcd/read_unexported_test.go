package etcd_test

import (
	"testing"

	"go.krak3n.dev/foundation/config/etcd"
	"go.krak3n.dev/foundation/config/etcd/etcdtest"
)

type hiddenName string

// The module builds against a released core, so it doesn't lean on a newer one to
// refuse a field that can't be set.
func TestAnUnexportedEmbeddedFieldIsAProblemNotAPanic(t *testing.T) {
	t.Parallel()

	s := etcdtest.NewServer(t)
	s.Put("/p/svc/name", "value")

	var dst struct {
		hiddenName `config:"name"`
	}

	if err := etcd.New(t, "/p", etcd.WithClient(s.Client(t))).Unmarshal([]string{"svc"}, &dst); err == nil {
		t.Error("a field that can't be set was accepted")
	}
}
