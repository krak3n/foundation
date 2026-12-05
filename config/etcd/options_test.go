package etcd_test

import (
	"testing"
	"time"

	"go.krak3n.dev/foundation/config/etcd"
)

func TestOptionsCanBeGatheredAndWritten(t *testing.T) {
	t.Parallel()

	var dst oneName

	for name, opt := range map[string]etcd.Option{
		"slice":    etcd.Options{nil, etcd.WithTimeout(time.Hour)},
		"nested":   etcd.Options{etcd.Options{etcd.WithTimeout(time.Hour)}},
		"function": etcd.OptionFunc(nil),
	} {
		_, err := etcd.New(nil, "/p", opt).Describe([]string{"svc"}, &dst)

		// A timeout that is refused shows that it was applied; a nil function is
		// skipped, as a nil option is.
		if wantErr := name != "function"; (err != nil) != wantErr {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}
