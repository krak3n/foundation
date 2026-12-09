package etcd

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"go.etcd.io/etcd/api/v3/etcdserverpb"
	clientv3 "go.etcd.io/etcd/client/v3"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"go.krak3n.dev/foundation/config"
	"go.krak3n.dev/foundation/internal/nilcheck"
	"go.krak3n.dev/foundation/internal/safetext"
)

// The limits that bound what the provider reads. A value or a prefix over them is
// an error, never cut short.
const (
	// MaxFields is the most fields (not counting groups) of one struct that are
	// read together, which is what etcd allows in one transaction by default.
	MaxFields = 128

	// MaxValueBytes is the longest value of one key.
	MaxValueBytes = 64 << 10

	// MaxTotalBytes is the most value text read for one struct.
	MaxTotalBytes = 1 << 20

	// MaxPrefixBytes is the longest prefix.
	MaxPrefixBytes = 256

	// MaxCheckKeys is the most keys under a root that Check looks at. More than
	// that is an error, not a partial report.
	MaxCheckKeys = 1024

	// DefaultTimeout is the time a read may take, unless WithTimeout says otherwise.
	DefaultTimeout = 5 * time.Second

	// MinTimeout and MaxTimeout are the bounds of WithTimeout.
	MinTimeout = 100 * time.Millisecond
	MaxTimeout = time.Minute

	// maxNameBytes is the longest name of a field in a key.
	maxNameBytes = 64

	// maxKeyBytes is the longest key that is read. A longer one is a mistake, and
	// enough of them would not fit in the answer.
	maxKeyBytes = 1024

	// maxResponse is what the client may receive for one read: every value, and room
	// for the keys and the framing of each.
	maxResponse = MaxTotalBytes + MaxFields*1024

	// maxCheckResponse is what the client may receive for the keys under a root.
	maxCheckResponse = 1 << 20

	// maxKeyShown is the longest key name Check reports before it is cut.
	maxKeyShown = 256

	// maxAsked is the most keys the provider remembers having been asked for.
	maxAsked = 1 << 16
)

// An Option changes a [Provider]. A nil one is skipped.
type Option interface {
	apply(*Provider)
}

// OptionFunc is an Option made of a function. A nil one does nothing.
type OptionFunc func(*Provider)

// Options is several options as one, applied in order.
type Options []Option

// WithTimeout sets how long one read of a struct may take, from MinTimeout to
// MaxTimeout; the default is DefaultTimeout. A value outside them is an error when
// the provider is used, never clamped.
func WithTimeout(d time.Duration) Option {
	return OptionFunc(func(p *Provider) { p.timeout = d })
}

// WithRestartOnChange makes the provider say when a key under its function changes,
// so that the framework starts the program again: it is how a program asks for the
// watch of [Provider.Trigger] without starting it by hand. It records the wish and
// nothing else (New never contacts etcd); the framework asks the provider for the
// trigger with [Provider.RestartTrigger], when the provider is given to
// f.Config().Add or f.Config().Set, and starts it before anything is read. It
// watches the keys of the root function, which is the function that makes the
// provider.
func WithRestartOnChange() Option {
	return OptionFunc(func(p *Provider) { p.restart = true })
}

// A Provider reads configuration from etcd. It is safe for concurrent use and
// gives the same answer when asked again, for as long as the keys are the same.
type Provider struct {
	prefix  string
	timeout time.Duration

	// How to connect, from the options: a client of the caller's, or the settings
	// of Dial. The client that was made is below, under clientMu.
	cfg           Config
	dialOpts      []DialOption
	targeted      bool // an option said where to connect or how to trust it: no default
	connectionSet bool // an option said how to connect: not with WithClient
	given         *clientv3.Client
	hasGiven      bool

	restart bool  // WithRestartOnChange
	fault   error // New was given an f it could not use: every use fails with it

	clientMu sync.Mutex
	made     *clientv3.Client
	closed   bool
	warned   bool

	mu         sync.Mutex
	asked      map[string]struct{}
	overflowed bool // more keys were asked for than maxAsked: Check then fails, for good
}

// New makes a provider that reads the keys under prefix, and closes its own client
// when the function that f belongs to stops. f is the f of the root function, which
// is the one that adds the provider with f.Config().Add: a function that stops sooner
// would close the client under the rest of the program. All New needs of f is
// Cleanup, so a test can give it its *testing.T. An f that is nil (a nil pointer in
// the interface too) or whose Cleanup panics is a mistake of the program's: New does
// not stop, and every use of the provider fails, without contacting etcd.
//
// The prefix is required and is checked when the provider is used (as a path is by a
// file provider): it starts with a slash, is not only a slash, does not end in one,
// has no empty, "." or ".." segment, no control, format or space characters, and is
// valid UTF-8 of at most MaxPrefixBytes.
//
// The provider makes its client itself, the first time it reads, checks or watches
// (describing, as help does, needs none), with [Dial]: with no options that is an
// etcd on this machine in plain text ([DefaultEndpoint]), which is for development.
// The options say anything else: [WithEndpoints], [WithPlaintext], [WithTLS],
// [WithTLSFiles], [WithLogin], [WithConfig] and [WithDialOptions], or [WithClient]
// for a client made elsewhere, which the caller closes. A mistake in them is an
// error when the client is first needed. [WithRestartOnChange] makes the program
// start again when a key changes. [Provider.Close] stays for a program that wants to
// close the client sooner.
//
// A program that restarts runs its root function for each instance, and so makes a
// provider, and a client, for each: two for every restart, one for the candidate
// that checks the change first and one for the instance that follows it.
func New(f interface{ Cleanup(func()) }, prefix string, opts ...Option) *Provider {
	p := &Provider{prefix: prefix, timeout: DefaultTimeout}

	Options(opts).apply(p)

	p.closeWith(f)

	return p
}

// RemoteLayer marks the provider as the remote layer.
func (*Provider) RemoteLayer() {}

// Describe lists the key of each field of dst for the function at path, without
// reading anything. A key is named below the prefix, as in every report: the
// prefix can come from the environment, so it is never shown.
func (p *Provider) Describe(path []string, dst any) ([]config.FieldKey, error) {
	pl, err := p.plan(path, dst)
	if err != nil {
		return nil, err
	}

	leaves, errs := pl.leaves, pl.errs

	if len(leaves) > MaxFields {
		return nil, errors.Join(append(errs, invalid("too many fields to read at once"))...)
	}

	keys := make([]config.FieldKey, len(leaves))
	for i, l := range leaves {
		keys[i] = config.FieldKey{Field: l.field, Key: l.shown}
	}

	keys, err = config.Annotate("etcd", dst, keys)

	return keys, errors.Join(append(errs, err)...)
}

// Unmarshal reads the keys of the fields of dst for the function at path in one
// transaction. A key that is not there leaves its field alone. If the cluster
// can't be read, or answers in a way that no honest one would, nothing is set; the
// mistakes in dst are reported with that failure.
func (p *Provider) Unmarshal(path []string, dst any) error {
	pl, err := p.plan(path, dst)
	if err != nil {
		return err
	}

	leaves, errs := pl.leaves, pl.errs

	if len(leaves) > MaxFields {
		return errors.Join(append(errs, invalid("too many fields to read at once"))...)
	}

	// The keys of fields that are not read are asked for too: they are mistakes
	// in the struct, which are reported, and not in the cluster.
	asked := pl.unread
	for _, l := range leaves {
		asked = append(asked, l.key)
	}

	p.record(asked)

	if len(leaves) == 0 {
		return errors.Join(errs...)
	}

	values, err := p.read(leaves)
	if err != nil {
		return errors.Join(append(errs, err)...)
	}

	for i, l := range leaves {
		v := values[i]
		if v == nil {
			continue
		}

		fe := func(reason error) error {
			return &config.FieldError{Provider: "etcd", Field: l.field, Key: l.shown, Err: reason}
		}

		switch {
		case len(*v) > MaxValueBytes:
			errs = append(errs, fe(errors.New("value too large")))
		case !utf8.ValidString(*v) || strings.ContainsRune(*v, 0):
			errs = append(errs, fe(errors.New("value is not valid text")))
		case *v == "" && !config.IsPlainString(l.value.Type()):
			// An empty value is not set, so that a stray empty key doesn't wipe a
			// default out or fail to parse.
		default:
			if err := config.SetString(l.value, *v); err != nil {
				errs = append(errs, fe(err))
			}
		}
	}

	return errors.Join(errs...)
}

// Check lists the keys under the root, the path of the root function, that
// nothing asked for, and returns a [*config.FieldError] wrapping
// [config.ErrUnknown] for each, named relative to the prefix ("svc/adrr"), sorted
// and joined with [errors.Join]. It is a typo detector: a key that differs in case
// or spelling from the one a field reads is never read. Call it once every
// function has loaded its configuration, as
// [go.krak3n.dev/foundation.Config.Strict] does, since the keys of a function
// that has not loaded yet look like typos.
//
// The keys asked for are remembered for as long as the provider lives, across the
// instances of a program that restarts and the candidates beside them, so a key
// that an earlier instance asked for is still known when a later one does not
// load that function: a typo detector that can miss a key, never report a good
// one. Past 65,536 keys remembered, Check is an error.
//
// It reads only the names of the keys, never a value, in one read of at most
// MaxCheckKeys; more keys than that, an answer that is not what was asked for, or a
// cluster that can't be read is an error that says no more than why, and is not
// an unknown key, so no ignore pattern covers it. The role that reads must be
// allowed to read the whole range of the root's keys.
func (p *Provider) Check(root []string) error {
	if err := p.check(); err != nil {
		return err
	}

	words := config.Keys(root)
	if len(words) == 0 {
		return invalid("the root names no function")
	}

	dir := p.prefix
	for _, w := range words {
		dir += "/" + strings.ToLower(w)
	}

	keys, err := p.list(dir + "/")
	if err != nil {
		return err
	}

	asked, overflowed := p.snapshot()
	if overflowed {
		return invalid("too many keys were asked for to check them")
	}

	var errs []error

	for _, key := range keys {
		if _, ok := asked[key]; ok {
			continue
		}

		name := safetext.Clip(strings.TrimPrefix(key, p.prefix+"/"), maxKeyShown)
		errs = append(errs, &config.FieldError{Provider: "etcd", Key: name, Err: config.ErrUnknown})
	}

	return errors.Join(errs...)
}

// closeWith has f close the provider when its function stops, or, if f cannot be
// used, makes every use of the provider fail.
func (p *Provider) closeWith(f interface{ Cleanup(func()) }) {
	if nilcheck.Is(f) {
		p.fault = invalid("New was given no function to close the provider with")

		return
	}

	// What f does is the program's: a panic in it is a mistake, not a crash, and
	// what it said is not repeated.
	defer func() {
		if recover() != nil {
			p.fault = invalid("the function given to New could not register the close of the provider")
		}
	}()

	f.Cleanup(p.closeAtEnd)
}

// closeAtEnd is the cleanup of the function: it closes the provider, and says with
// fixed text if that failed, as what the client says can name an address.
func (p *Provider) closeAtEnd() {
	if err := p.Close(); err != nil {
		say(slog.LevelWarn, "etcd: could not close the client")
	}
}

// check says what is wrong with the prefix and the timeout, if anything. It needs
// no client.
func (p *Provider) check() error {
	if p.fault != nil {
		return p.fault
	}

	if p.timeout < MinTimeout || p.timeout > MaxTimeout {
		return invalid("invalid timeout: it must be between " + MinTimeout.String() + " and " + MaxTimeout.String())
	}

	return checkPrefix(p.prefix)
}

// plan checks the provider and dst and lists what to read.
func (p *Provider) plan(path []string, dst any) (*planner, error) {
	elem, err := structOf(dst)
	if err != nil {
		return nil, err
	}

	if err := p.check(); err != nil {
		return nil, err
	}

	dir := p.prefix

	for _, k := range config.Keys(path) {
		dir += "/" + strings.ToLower(k)
	}

	pl := &planner{prefix: p.prefix, claimed: map[string]string{}}
	pl.walk(elem, dir, "")

	return pl, nil
}

// read asks for every key in one transaction and checks the answer, returning a
// value for each key that is there, in the order asked. An answer that is not
// exactly what was asked is an error, whatever else it holds.
func (p *Provider) read(leaves []leaf) (values []*string, err error) {
	// A client that was not made by clientv3.New has no connection, and the call
	// panics: that is a failure to read, not a crash at startup.
	defer func() {
		if recover() != nil {
			values, err = nil, &readError{reason: "request failed"}
		}
	}()

	client, err := p.client()
	if err != nil {
		return nil, err
	}

	req := &etcdserverpb.TxnRequest{}

	for _, l := range leaves {
		req.Success = append(req.Success, &etcdserverpb.RequestOp{
			Request: &etcdserverpb.RequestOp_RequestRange{RequestRange: &etcdserverpb.RangeRequest{Key: []byte(l.key), Limit: 1}},
		})
	}

	ctx, cancel := context.WithTimeout(context.Background(), p.timeout)
	defer cancel()

	resp, err := clientv3.RetryKVClient(client).Txn(ctx, req, grpc.MaxCallRecvMsgSize(maxResponse), grpc.WaitForReady(true))
	if err != nil {
		return nil, failure(ctx, err)
	}

	wrong := &readError{reason: "the answer is not what was asked for"}

	if resp == nil || !resp.Succeeded || len(resp.Responses) != len(leaves) {
		return nil, wrong
	}

	var total int

	values = make([]*string, len(leaves))

	for i, l := range leaves {
		rr := resp.Responses[i].GetResponseRange()
		if rr == nil || len(rr.Kvs) > 1 {
			return nil, wrong
		}

		if len(rr.Kvs) == 0 {
			continue
		}

		kv := rr.Kvs[0]
		if kv == nil || string(kv.Key) != l.key {
			return nil, wrong
		}

		if total += len(kv.Value); total > MaxTotalBytes {
			return nil, &readError{reason: "answer too large"}
		}

		v := string(kv.Value)
		values[i] = &v
	}

	return values, nil
}

// record remembers that the keys were asked for, so Check does not take them for
// typos.
func (p *Provider) record(keys []string) {
	p.mu.Lock()
	defer p.mu.Unlock()

	if p.asked == nil {
		p.asked = map[string]struct{}{}
	}

	for _, key := range keys {
		if _, ok := p.asked[key]; !ok && len(p.asked) >= maxAsked {
			p.overflowed = true

			return
		}

		p.asked[key] = struct{}{}
	}
}

// snapshot returns the keys asked for so far, and whether there were more than
// maxAsked, in which case the set is incomplete.
func (p *Provider) snapshot() (map[string]struct{}, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()

	return maps.Clone(p.asked), p.overflowed
}

// list returns the keys under dir, which ends in a slash, in one read of keys
// only, and checks the answer: every key is under dir, they are in order without
// repeats, none has a value, and there are no more than MaxCheckKeys.
func (p *Provider) list(dir string) (keys []string, err error) {
	defer func() {
		if recover() != nil {
			keys, err = nil, &readError{reason: "request failed"}
		}
	}()

	client, err := p.client()
	if err != nil {
		return nil, err
	}

	req := &etcdserverpb.RangeRequest{
		Key:      []byte(dir),
		RangeEnd: []byte(clientv3.GetPrefixRangeEnd(dir)),
		KeysOnly: true,
		Limit:    MaxCheckKeys + 1,
	}

	ctx, cancel := context.WithTimeout(context.Background(), p.timeout)
	defer cancel()

	resp, err := clientv3.RetryKVClient(client).Range(ctx, req, grpc.MaxCallRecvMsgSize(maxCheckResponse), grpc.WaitForReady(true))
	if err != nil {
		return nil, failure(ctx, err)
	}

	if resp.More || len(resp.Kvs) > MaxCheckKeys {
		return nil, &readError{reason: "a limit was reached: there are too many keys to check"}
	}

	previous := ""

	for i, kv := range resp.Kvs {
		if kv == nil || len(kv.Value) != 0 {
			return nil, &readError{reason: "the answer is not what was asked for"}
		}

		key := string(kv.Key)
		if !strings.HasPrefix(key, dir) || (i > 0 && key <= previous) {
			return nil, &readError{reason: "the answer is not what was asked for"}
		}

		keys = append(keys, key)
		previous = key
	}

	return keys, nil
}

func (f OptionFunc) apply(p *Provider) {
	if f != nil {
		f(p)
	}
}

func (o Options) apply(p *Provider) {
	for _, opt := range o {
		if opt != nil {
			opt.apply(p)
		}
	}
}

// A readError is a failure to read, with a fixed reason. The error of the client
// is not kept: it can name an address, a key or a user.
type readError struct {
	reason string
	cause  error
}

func (e *readError) Error() string { return "etcd: could not read configuration: " + e.reason }

func (e *readError) Unwrap() error { return e.cause }

// failure turns what a call returned into a reason. The deadline is the only cause
// that is kept, for errors.Is.
func failure(ctx context.Context, err error) error {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) || errors.Is(err, context.DeadlineExceeded) {
		return &readError{reason: "timed out", cause: context.DeadlineExceeded}
	}

	switch status.Code(err) {
	case codes.DeadlineExceeded:
		return &readError{reason: "timed out", cause: context.DeadlineExceeded}
	case codes.PermissionDenied:
		return &readError{reason: "permission denied"}
	case codes.Unauthenticated:
		return &readError{reason: "not authenticated"}
	case codes.Unavailable:
		return &readError{reason: "unavailable"}
	case codes.ResourceExhausted:
		return &readError{reason: "a limit was reached, such as the size of the answer or too many requests"}
	}

	return &readError{reason: "request failed"}
}

// invalid is the error for a mistake in the provider's own settings, without the
// setting.
func invalid(reason string) error { return errors.New("etcd: " + reason) }

func checkPrefix(prefix string) error {
	reason := ""

	switch {
	case prefix == "":
		reason = "it is required"
	case len(prefix) > MaxPrefixBytes:
		reason = "it is too long"
	case !utf8.ValidString(prefix):
		reason = "it is not valid UTF-8"
	case prefix[0] != '/':
		reason = "it must start with a slash"
	case prefix == "/":
		reason = "it must name something under the root"
	case strings.HasSuffix(prefix, "/"):
		reason = "it must not end with a slash"
	}

	if reason == "" {
		for _, seg := range strings.Split(prefix[1:], "/") {
			if seg == "" || seg == "." || seg == ".." {
				reason = "it must have no empty, . or .. segment"

				break
			}
		}
	}

	if reason == "" {
		for _, r := range prefix {
			if unicode.IsControl(r) || unicode.IsSpace(r) || unicode.Is(unicode.Cf, r) || unicode.Is(unicode.Zs, r) || unicode.Is(unicode.Zl, r) || unicode.Is(unicode.Zp, r) {
				reason = "it must have no control, format or space characters"

				break
			}
		}
	}

	if reason != "" {
		return invalid("invalid prefix: " + reason)
	}

	return nil
}

// A leaf is a field to read, and the key it is read from.
type leaf struct {
	field string
	key   string
	shown string // the key below the prefix, for a report
	value reflect.Value
}

// A planner walks a struct and lists what to read, with the mistakes in it.
type planner struct {
	prefix  string
	claimed map[string]string // the field that reads each key, by the key in lower case

	leaves []leaf
	unread []string // keys of fields that have a mistake
	errs   []error
}

// walk adds the fields of rv. dir is the key of the struct, goPrefix the Go path
// to it.
func (pl *planner) walk(rv reflect.Value, dir, goPrefix string) {
	fields, problems := config.Fields(rv, "etcd", parseTag)

	groups := map[fieldID]bool{}

	for _, f := range fields {
		if f.Group {
			groups[idOf(f.Value)] = true
		}
	}

	bad := map[fieldID]bool{}
	pl.mistagged(rv, goPrefix, groups, bad)

	for _, pr := range problems {
		key := ""
		if plainWord(pr.Name) && len(dir) < maxKeyBytes {
			pl.unread = append(pl.unread, dir+"/"+pr.Name)
			key = pl.shown(dir + "/" + pr.Name)
		}

		pl.fail(goPath(goPrefix, pr.GoName), key, pr.Err)
	}

	for _, f := range fields {
		field := goPath(goPrefix, f.GoName)
		key := dir + "/" + f.Name

		switch other, taken := pl.claimed[strings.ToLower(key)]; {
		case len(key) > maxKeyBytes:
			pl.fail(field, "", errors.New("the key is too long"))
		case bad[idOf(f.Value)]:
			pl.unread = append(pl.unread, key)
		case f.Group:
			pl.walk(f.Value, key, field)
		case !f.Value.CanSet():
			// An unexported embedded field. A newer core refuses it too, but the
			// one this module builds against hands it over, and setting it panics.
			pl.unread = append(pl.unread, key)
			pl.fail(field, pl.shown(key), errors.New("an unexported embedded field can't be set"))
		case taken:
			pl.unread = append(pl.unread, key)
			pl.fail(field, pl.shown(key), fmt.Errorf("key is also read by field %s, perhaps in another case; rename one of them", other))
		default:
			pl.claimed[strings.ToLower(key)] = field
			pl.leaves = append(pl.leaves, leaf{field: field, key: key, shown: pl.shown(key), value: f.Value})
		}
	}
}

// mistagged marks and reports the fields of rv, and of the structs that are
// flattened into it, whose etcd tag can't be trusted. groups are the structs that
// are walked on their own.
func (pl *planner) mistagged(rv reflect.Value, goPrefix string, groups, bad map[fieldID]bool) {
	for i := range rv.NumField() {
		sf, fv := rv.Type().Field(i), rv.Field(i)

		if tagMistake(sf.Tag) {
			bad[idOf(fv)] = true
			pl.fail(goPath(goPrefix, sf.Name), "", errors.New("the etcd tag is given twice or can't be read"))

			continue
		}

		if _, tagged := sf.Tag.Lookup("etcd"); sf.Anonymous && !tagged && sf.Type.Kind() == reflect.Struct && !groups[idOf(fv)] {
			pl.mistagged(fv, goPrefix, groups, bad)
		}
	}
}

// fail reports a mistake in a field.
func (pl *planner) fail(field, key string, err error) {
	pl.errs = append(pl.errs, &config.FieldError{Provider: "etcd", Field: field, Key: key, Err: err})
}

// shown is a key as a report names it: below the prefix.
func (pl *planner) shown(key string) string { return strings.TrimPrefix(key, pl.prefix+"/") }

// A fieldID tells one field of a struct from another: a struct and its first field
// share an address, so the type is needed too.
type fieldID struct {
	addr uintptr
	typ  reflect.Type
}

// idOf is the identity of an addressable field.
func idOf(v reflect.Value) fieldID { return fieldID{addr: v.UnsafeAddr(), typ: v.Type()} }

// own says whether a part of a client is the library's and not a wrapper around
// it. A client without the part, which clientv3.New did not make, fails when used.
func own(part any) bool {
	t := reflect.TypeOf(part)
	if t == nil {
		return true
	}

	if t.Kind() == reflect.Pointer {
		t = t.Elem()
	}

	return t.PkgPath() == reflect.TypeFor[clientv3.Client]().PkgPath()
}

// structOf returns the struct dst points to.
func structOf(dst any) (reflect.Value, error) {
	rv := reflect.ValueOf(dst)

	if rv.Kind() != reflect.Pointer || rv.IsNil() || rv.Elem().Kind() != reflect.Struct {
		return reflect.Value{}, invalid("the destination must be a non-nil pointer to a struct")
	}

	return rv.Elem(), nil
}

// parseTag reads an etcd tag: a name, which is a part of a key and so a plain
// word, and no options. "-" skips the field, and no name takes the common name.
func parseTag(tag string) (config.Tag, error) {
	name, opts, _ := strings.Cut(tag, ",")

	switch {
	case opts != "":
		return config.Tag{}, errors.New("unknown option in the etcd tag")
	case name == "-":
		return config.Tag{Skip: true}, nil
	case name == "":
		return config.Tag{}, nil
	case !plainWord(name):
		return config.Tag{}, errors.New("the etcd tag's name must be a letter then letters, digits and underscores, at most 64 bytes")
	}

	return config.Tag{Name: name}, nil
}

// plainWord is [A-Za-z][A-Za-z0-9_]* of at most maxNameBytes.
func plainWord(s string) bool {
	if s == "" || len(s) > maxNameBytes {
		return false
	}

	for i := range len(s) {
		c := s[i]

		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z':
		case i > 0 && (c >= '0' && c <= '9' || c == '_'):
		default:
			return false
		}
	}

	return true
}

// tagMistake reports an etcd key that is given more than once (reflect would use
// the first and drop the rest) or whose value can't be read. It follows how
// reflect.StructTag reads a tag, so what the other keys of the tag hold, even the
// text "etcd:", is no mistake.
func tagMistake(tag reflect.StructTag) bool {
	seen := 0

	for tag != "" {
		i := 0
		for i < len(tag) && tag[i] == ' ' {
			i++
		}

		if tag = tag[i:]; tag == "" {
			break
		}

		i = 0
		for i < len(tag) && tag[i] > ' ' && tag[i] != ':' && tag[i] != '"' && tag[i] != 0x7f {
			i++
		}

		if i == 0 || i+1 >= len(tag) || tag[i] != ':' || tag[i+1] != '"' {
			// reflect stops here, so a key behind a tab or a newline is never read.
			return strings.HasPrefix(strings.TrimLeft(string(tag), " \t\r\n"), "etcd:")
		}

		name := string(tag[:i])
		tag = tag[i+1:]

		i = 1
		for i < len(tag) && tag[i] != '"' {
			if tag[i] == '\\' {
				i++
			}

			i++
		}

		if i >= len(tag) {
			return name == "etcd"
		}

		quoted := string(tag[:i+1])
		tag = tag[i+1:]

		if name == "etcd" {
			if _, err := strconv.Unquote(quoted); err != nil {
				return true
			}

			seen++
		}
	}

	return seen > 1
}

// goPath is the Go path to a field.
func goPath(prefix, name string) string {
	if prefix == "" {
		return name
	}

	return prefix + "." + name
}
