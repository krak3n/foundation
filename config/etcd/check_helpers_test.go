package etcd_test

import (
	"context"
	"errors"
	"testing"

	"go.etcd.io/etcd/api/v3/etcdserverpb"

	"go.krak3n.dev/foundation/config"
	"go.krak3n.dev/foundation/config/etcd"
	"go.krak3n.dev/foundation/config/etcd/etcdtest"
)

// maxCheckKeys is the number of keys Check looks at: one more than that is a
// limit that was reached, not a partial report. The implementation exports it
// as etcd.MaxCheckKeys and a test then pins the two together.
const maxCheckKeys = 1024

// checker is the provider as a config.Checker, which the framework calls when
// strict mode is on. A provider that is not one fails every test that needs it.
func checker(t *testing.T, p *etcd.Provider) config.Checker {
	t.Helper()

	c, ok := any(p).(config.Checker)
	if !ok {
		t.Fatal("*etcd.Provider is not a config.Checker")
	}

	return c
}

// unknown returns the keys of the problems that say a key was not recognised,
// in the order reported, and fails on any problem that is something else.
func unknown(t *testing.T, err error) []string {
	t.Helper()

	var keys []string

	for _, fe := range fieldErrors(err) {
		if fe.Provider != "etcd" || fe.Field != "" || !errors.Is(fe.Err, config.ErrUnknown) {
			t.Errorf("problem %+v is not an unknown key of the etcd provider", fe)

			continue
		}

		keys = append(keys, fe.Key)
	}

	return keys
}

// rangeCalls returns the plain reads the server received.
func rangeCalls(s *etcdtest.Server) []*etcdserverpb.RangeRequest {
	var out []*etcdserverpb.RangeRequest

	for _, c := range s.Calls() {
		if r, ok := c.Request.(*etcdserverpb.RangeRequest); ok {
			out = append(out, r)
		}
	}

	return out
}

// hostileRange is a provider for a server that answers a plain read with fn.
func hostileRange(t *testing.T, prefix string, fn func(context.Context, *etcdserverpb.RangeRequest) (*etcdserverpb.RangeResponse, error), opts ...etcd.Option) (*etcd.Provider, *etcdtest.Server) {
	t.Helper()

	s := etcdtest.NewServer(t, etcdtest.WithKV(hostileKV{rng: fn}))

	return etcd.New(t, prefix, append([]etcd.Option{etcd.WithClient(s.Client(t))}, opts...)...), s
}

func TestTheKeyLimitIsTheOneThatIsDocumented(t *testing.T) {
	t.Parallel()

	if etcd.MaxCheckKeys != maxCheckKeys {
		t.Errorf("MaxCheckKeys = %d, want %d", etcd.MaxCheckKeys, maxCheckKeys)
	}
}
