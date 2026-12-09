package etcd

import "time"

// SetWatchTimings changes the delays of the watch for a test, and returns what puts
// them back. They are values of the package, not options: a program has no
// business choosing them, and a test can't wait for real ones. Only tests that are
// not parallel may call it, as the trigger reads them when it starts.
//
// min and max are the first and the longest wait before a stream is made again,
// healthy is how long a stream must stay up before the wait starts over, and
// created is how long the server has to confirm a watch.
func SetConnectMaxDelay(d time.Duration) (restore func()) {
	old := connectMaxDelay
	connectMaxDelay = d

	return func() { connectMaxDelay = old }
}

// SetWatchTimings changes the delays of watches started after it.
func SetWatchTimings(min, max, healthy, created time.Duration) (restore func()) {
	oMin, oMax, oHealthy, oCreated := watchBackoffMin, watchBackoffMax, watchHealthy, watchCreated

	watchBackoffMin, watchBackoffMax, watchHealthy, watchCreated = min, max, healthy, created

	return func() {
		watchBackoffMin, watchBackoffMax, watchHealthy, watchCreated = oMin, oMax, oHealthy, oCreated
	}
}

// LongestWaits is the longest the watch waits before it makes a lost stream again,
// and Dial before it tries to connect again.
func LongestWaits() (watch, connect time.Duration) { return watchBackoffMax, connectMaxDelay }

// CloseTheClientBehindTheProvider closes the client that the provider made, without
// the provider knowing, so that the provider's own Close of it fails (a client
// closed twice reports an error).
func CloseTheClientBehindTheProvider(p *Provider) {
	p.clientMu.Lock()
	defer p.clientMu.Unlock()

	if p.made != nil {
		_ = p.made.Close()
	}
}
