package etcd_test

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"go.etcd.io/etcd/client/v3/namespace"

	"go.krak3n.dev/foundation/config"
	"go.krak3n.dev/foundation/config/etcd"
	"go.krak3n.dev/foundation/config/etcd/etcdtest"
)

type oneName struct {
	Name string `config:"name"`
}

// A client that is wrapped to a part of the keyspace would be read outside it, as
// the provider reads below the wrapper. It is refused, in every way of reading.
func TestAWrappedClientIsRefused(t *testing.T) {
	t.Parallel()

	for what, wrap := range map[string]func(*etcdtest.Server, *testing.T) *etcd.Provider{
		"kv": func(s *etcdtest.Server, t *testing.T) *etcd.Provider {
			c := s.Client(t)
			c.KV = namespace.NewKV(c.KV, "/tenant1")

			return etcd.New(t, "/p", etcd.WithClient(c), etcd.WithRestartOnChange())
		},
		"watcher": func(s *etcdtest.Server, t *testing.T) *etcd.Provider {
			c := s.Client(t)
			c.Watcher = namespace.NewWatcher(c.Watcher, "/tenant1")

			return etcd.New(t, "/p", etcd.WithClient(c), etcd.WithRestartOnChange())
		},
	} {
		t.Run(what, func(t *testing.T) {
			t.Parallel()

			s := etcdtest.NewServer(t)
			s.Put("/p/svc/name", "somebody else's")

			p := wrap(s, t)

			var dst oneName

			if err := p.Unmarshal([]string{"svc"}, &dst); err == nil || dst.Name != "" {
				t.Errorf("Unmarshal read %q, err %v", dst.Name, err)
			}

			// Describe reads nothing, so it needs no client and has nothing to refuse.
			if _, err := p.Describe([]string{"svc"}, &dst); err != nil {
				t.Errorf("Describe needs no client but failed: %v", err)
			}

			if err := p.Check([]string{"svc"}); err == nil {
				t.Error("Check accepted it")
			}

			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()

			if _, err := p.RestartTrigger([]string{"svc"}).Watch(ctx); err == nil {
				t.Error("the watch accepted it")
			}

			if n := len(s.Calls()); n != 0 {
				t.Errorf("the cluster was asked %d times", n)
			}
		})
	}
}

type RepeatedTag struct {
	//lint:ignore SA5008 the repeated key is what is tested
	A string `config:"a" etcd:"x" etcd:"-"`
}

// A tag that can't be trusted is found inside an embedded struct too, and the field
// is not loaded.
func TestABadTagIsFoundInEmbeddedStructsAndTheFieldIsLeftAlone(t *testing.T) {
	t.Parallel()

	type Middle struct{ RepeatedTag }

	var (
		direct struct {
			//lint:ignore SA5008 the repeated key is what is tested
			A string `config:"a" etcd:"x" etcd:"-"`
		}
		embedded struct{ RepeatedTag }
		deeper   struct{ Middle }
	)

	// A tag with a tab in it is built here, as go vet refuses one that is written.
	tabbed := reflect.New(reflect.StructOf([]reflect.StructField{{
		Name: "A", Type: reflect.TypeFor[string](), Tag: "config:\"a\"\tetcd:\"-\"",
	}}))

	for name, c := range map[string]struct {
		dst any
		got *string
	}{
		"direct":   {&direct, &direct.A},
		"embedded": {&embedded, &embedded.A},
		"deeper":   {&deeper, &deeper.A},
		"tab":      {tabbed.Interface(), tabbed.Elem().Field(0).Addr().Interface().(*string)},
	} {
		s := etcdtest.NewServer(t)
		s.Put("/p/svc/a", "value-a")
		s.Put("/p/svc/x", "value-x")

		p := etcd.New(t, "/p", etcd.WithClient(s.Client(t)), etcd.WithRestartOnChange())

		if err := p.Unmarshal([]string{"svc"}, c.dst); err == nil {
			t.Errorf("%s: no error", name)
		}

		if *c.got != "" {
			t.Errorf("%s: the field was loaded with %q", name, *c.got)
		}
	}
}

func TestStructMistakesAreReportedWithAFailedRead(t *testing.T) {
	t.Parallel()

	s := etcdtest.NewServer(t)
	p := etcd.New(t, "/p", etcd.WithClient(s.Client(t)), etcd.WithTimeout(200*time.Millisecond), etcd.WithRestartOnChange())
	s.Close()

	var dst struct {
		Bad  chan int `config:"bad"`
		Name string   `config:"name"`
	}

	err := p.Unmarshal([]string{"svc"}, &dst)
	if err == nil {
		t.Fatal("no error")
	}

	for _, want := range []string{"Bad", "could not read configuration"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the error does not say %q: %v", want, err)
		}
	}
}

// Keys are named below the prefix everywhere, as Check names them: the prefix can
// come from the environment.
func TestThePrefixIsNeverShown(t *testing.T) {
	t.Parallel()

	const prefix = "/canary-prefix-55"

	s := etcdtest.NewServer(t)
	s.Put(prefix+"/svc/n", "not a number")

	p := etcd.New(t, prefix, etcd.WithClient(s.Client(t)), etcd.WithRestartOnChange())

	var dst struct {
		N     int      `config:"n"`
		Twice string   `config:"t"`
		Again string   `config:"t"`
		Bad   chan int `config:"bad"`
	}

	err := p.Unmarshal([]string{"svc"}, &dst)
	if err == nil {
		t.Fatal("no error")
	}

	if strings.Contains(err.Error(), "canary-prefix") {
		t.Errorf("the error shows the prefix: %v", err)
	}

	if !strings.Contains(err.Error(), "svc/n") {
		t.Errorf("the error does not name the key: %v", err)
	}

	var fe *config.FieldError
	if !errors.As(err, &fe) || strings.HasPrefix(fe.Key, "/") {
		t.Errorf("the key of a field problem is not below the prefix: %+v", fe)
	}

	keys, _ := p.Describe([]string{"svc"}, &dst)
	for _, k := range keys {
		if !strings.HasPrefix(k.Key, "svc/") {
			t.Errorf("Describe gives %q", k.Key)
		}
	}
}

func TestNamesThatDifferOnlyInCaseAreRefused(t *testing.T) {
	t.Parallel()

	var dst struct {
		A string `config:"addr"`
		B string `config:"Addr"`
	}

	_, err := etcd.New(t, "/p", etcd.WithRestartOnChange()).Describe([]string{"svc"}, &dst)
	if err == nil || !strings.Contains(err.Error(), "B") {
		t.Errorf("err = %v", err)
	}
}

func TestAKeyThatIsTooLongIsRefusedBeforeAnythingIsRead(t *testing.T) {
	t.Parallel()

	s := etcdtest.NewServer(t)

	var dst oneName

	err := etcd.New(t, "/p", etcd.WithClient(s.Client(t)), etcd.WithRestartOnChange()).Unmarshal([]string{strings.Repeat("w", 1100)}, &dst)
	if err == nil || !strings.Contains(err.Error(), "too long") {
		t.Errorf("err = %.200v", err)
	}

	if err != nil && len(err.Error()) > 300 {
		t.Errorf("the error is %d bytes", len(err.Error()))
	}

	if n := len(s.Calls()); n != 0 {
		t.Errorf("the cluster was asked %d times", n)
	}
}

// A field with a mistake still has a key that was meant to be there: strict mode
// must not call it a typo as well.
func TestCheckDoesNotCallTheKeyOfABadFieldUnknown(t *testing.T) {
	t.Parallel()

	s := etcdtest.NewServer(t)
	s.Put("/p/svc/c", "1")
	s.Put("/p/svc/a", "1")
	s.Put("/p/svc/Twice", "1")

	p := etcd.New(t, "/p", etcd.WithClient(s.Client(t)), etcd.WithRestartOnChange())

	var dst struct {
		C chan int `config:"c"`
		//lint:ignore SA5008 the repeated key is what is tested
		A     string `config:"a" etcd:"a" etcd:"b"`
		First string `config:"twice"`
		Next  string `config:"Twice"`
	}

	if err := p.Unmarshal([]string{"svc"}, &dst); err == nil {
		t.Fatal("no error")
	}

	if err := p.Check([]string{"svc"}); err != nil {
		t.Errorf("Check: %v", err)
	}
}
