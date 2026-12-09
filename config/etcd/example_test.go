package etcd_test

import (
	"crypto/tls"
	"fmt"
	"time"

	"go.krak3n.dev/foundation"
	"go.krak3n.dev/foundation/config/etcd"
)

// The key of a field is the prefix, then the words of the function's path, then the
// field's name. Describe says so without reading anything, so it needs no cluster.
func ExampleProvider_Describe() {
	type Config struct {
		Addr    string        `config:"addr"`
		Timeout time.Duration `config:"timeout"`
	}

	// A provider that is only asked where it would look needs no client. A program
	// gives New the f of its root function; here nothing is run, and nothing opened.
	p := etcd.New(noCleanup{}, "/config")

	keys, err := p.Describe([]string{"shop", "api"}, &Config{})
	if err != nil {
		fmt.Println("error:", err)

		return
	}

	for _, k := range keys {
		fmt.Println(k.Key)
	}

	// Output:
	// shop/api/addr
	// shop/api/timeout
}

// Dial refuses what would make a client unsafe, and says which setting and never
// what it was set to.
func ExampleDial_refusals() {
	for _, cfg := range []etcd.Config{
		{Endpoints: []string{"etcd.internal:2379"}},
		{Endpoints: []string{"etcd.internal:2379"}, TLS: &tls.Config{InsecureSkipVerify: true}},
		{Endpoints: []string{"10.0.0.5:2379"}, Plaintext: true},
		{Endpoints: []string{"https://user:secret@etcd.internal:2379"}, TLS: &tls.Config{}},
	} {
		_, err := etcd.Dial(cfg)
		fmt.Println(err)
	}

	// Output:
	// etcd: TLS is required: give TLS, or Plaintext for a cluster on this machine
	// etcd: TLS must verify the server
	// etcd: invalid endpoint 1: with Plaintext it must be a loopback IP address
	// etcd: invalid endpoint 1: it has a character that is not allowed in a host and port
}

// A program makes the provider in its root function and adds it with f.Config().Add:
// the provider closes its client when the function stops, and strict mode makes a
// misspelt key in etcd stop startup. It is compiled, not run, as it needs a cluster;
// example/main.go is the whole program.
func ExampleProvider_Check() {
	foundation.Run("shop", func(f *foundation.F) {
		f.Config().Strict()
		f.Config().Add(etcd.New(f, "/config",
			etcd.WithEndpoints("etcd.internal:2379"),
			etcd.WithTLS(&tls.Config{MinVersion: tls.VersionTLS13}),
			etcd.WithRestartOnChange(),
		))

		// f.Config().Load reads /config/shop/<function>/<field> from etcd, and the
		// end of the root function checks that nothing under /config/shop/ was left
		// unread.
	})
}

// noCleanup is the f of an example that is not run in a program.
type noCleanup struct{}

func (noCleanup) Cleanup(func()) {}
