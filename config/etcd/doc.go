// Package etcd reads configuration from an etcd cluster, as the remote layer of a
// foundation program (config.RemoteLayer: above the documents, below the
// environment).
//
// A field is one key: the prefix the program gives, the words of the function's
// path in lower case, and the name of the field (its config tag), so a field
// addr of the function ["svc", "http.server"] under the prefix /services/shop is
// the key /services/shop/svc/http/server/addr, and a field of a nested struct adds
// its name to the path. Values are text, parsed as every provider parses them. A
// key that is not there leaves the field alone.
//
// Everything one struct needs is read in one transaction, so one load sees one
// revision (two loads may see two), with a deadline, and nothing is written. The
// provider fails closed: a cluster that can't be reached, refuses, or answers
// wrongly is an error, never a fallback to what other layers hold. Errors give a
// reason, never a value, an address or the prefix. They name a key below the
// prefix, which for the strict check is the name of a key found in the cluster,
// escaped and cut.
//
// A program makes the provider in its root function, from the f of that function,
// and adds it:
//
//	foundation.Run("shop", func(f *foundation.F) {
//		f.Config().Strict()
//		f.Config().Add(etcd.New(f, "/services/shop", etcd.WithRestartOnChange()))
//
//		// ...
//	})
//
// etcd.New(f, "/services/shop") is the simple form. The provider closes its own
// client when the root function stops, so f must be the root's: the f of a child that
// stops sooner would close the client under the rest of the program. It needs only
// f.Cleanup, so a test can give it its *testing.T. The provider makes its client with
// [Dial], the first time it reads, checks or watches, and with no options that is an
// etcd on this machine in plain text ([DefaultEndpoint]), which is for development and
// is said once in the log. Options say anything else: [WithEndpoints],
// [WithPlaintext], [WithTLS], [WithTLSFiles], [WithLogin], [WithConfig] (everything
// at once) and [WithDialOptions]. [Provider.Close] closes the client sooner.
// [WithClient] gives a client made elsewhere, which the caller closes; its KV and
// Watcher must be the library's own, as the provider reads below them, so one with a
// wrapper, such as a namespace, is refused.
//
// With f.Config().Strict() the provider also checks, once everything has
// loaded, for keys under the root that nothing asked for (a misspelt key is
// otherwise never read): one read of the names of the keys, never their values,
// of at most MaxCheckKeys, reported relative to the prefix, so "svc/adrr". The
// role that reads must be allowed to read the whole range under the root.
//
// [WithRestartOnChange] makes the program start again when a key under its function
// changes: the framework asks the provider for [Provider.RestartTrigger] when it is
// added with f.Config().Add or f.Config().Set, and starts it before anything is read.
// RestartTrigger starts and contacts nothing itself; a mistake, such as a path that
// can't be watched or a cluster that can't be read, stops the program before it reads
// anything. A program that is not started by foundation, or wants the keys of a
// child function, calls [Provider.RestartTrigger] with that function's path and
// gives the result to f.Watch before the function loads. It says only that
// something changed, never what: the program loads afresh. It is made again from where
// it was when the connection is lost, and the program is never stopped for it; if what
// happened in the gap can't be known, that is a restart too. Each restart makes two
// providers, and so two clients: one for the candidate that checks the change, and one
// for the instance that follows it.
//
// The client is made with [Dial], which refuses what would make it unsafe: no TLS
// (a cluster on this machine may be reached in plain text, if asked), TLS that
// does not verify the cluster, a login without TLS, an endpoint that says more
// than a host and a port, and a file of the settings (CAFile, CertFile, KeyFile,
// PasswordFile) that group or others can write or that is reached through a folder
// they can write. It limits what the client receives and sends, never
// lets the cluster or a proxy variable change where it goes, and says nothing on
// its own. The role the client logs in as should be able to read the keys of its
// program and nothing else (see SECURITY.md).
//
// For a real cluster, give the endpoints, the files and a login (a login needs TLS):
//
//	remote := etcd.New(f, "/services/shop", etcd.WithConfig(etcd.Config{
//		Endpoints:    []string{"etcd-1.internal:2379", "etcd-2.internal:2379"},
//		CAFile:       "/run/secrets/etcd/ca.pem",
//		CertFile:     "/run/secrets/etcd/client.pem",
//		KeyFile:      "/run/secrets/etcd/client-key.pem",
//		Username:     "shop",
//		PasswordFile: "/run/secrets/etcd/password",
//	}))
//
// Each file must be one that only its owner can change: see [Config].
//
// Its log is the program's choice, as options of [Dial]: [WithSlogLogger] writes
// it to a [log/slog] logger, with every entry escaped, cut and limited to 16
// fields, and [WithLogger] gives the client a zap logger as it is, so what the
// client says (addresses, keys, the text of a server's answer) goes there
// unchanged. gRPC logs separately, through one logger for the whole process that
// no option can set: a program sets it with grpclog.SetLoggerV2 early in main,
// and the etcd client sets its own, which writes to the standard error, when the
// environment variable ETCD_CLIENT_DEBUG is set, so a program that must not print
// that calls grpclog.SetLoggerV2 itself (a call in main replaces it).
package etcd
