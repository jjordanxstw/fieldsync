package ratelimit

import (
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"
	"time"
)

// fakeClock is a clock the tests move by hand.
type fakeClock struct{ t time.Time }

func (c *fakeClock) now() time.Time { return c.t }

func (c *fakeClock) advance(d time.Duration) { c.t = c.t.Add(d) }

func newLimiter(perMinute int) (*Limiter, *fakeClock) {
	clock := &fakeClock{t: time.Unix(1_800_000_000, 0)}
	return New(perMinute, clock.now), clock
}

func TestAllowsABurstThenOneRequestPerInterval(t *testing.T) {
	limiter, clock := newLimiter(6) // one request every 10 s
	for i := range 6 {
		if ok, _ := limiter.Allow("a"); !ok {
			t.Fatalf("request %d of the burst was refused", i+1)
		}
	}
	ok, wait := limiter.Allow("a")
	if ok || wait != 10*time.Second {
		t.Fatalf("seventh request: allowed %v, wait %v; want refused, 10s", ok, wait)
	}
	clock.advance(4 * time.Second)
	if ok, wait := limiter.Allow("a"); ok || wait != 6*time.Second {
		t.Fatalf("after 4 s: allowed %v, wait %v; want refused, 6s", ok, wait)
	}
	clock.advance(6 * time.Second)
	if ok, _ := limiter.Allow("a"); !ok {
		t.Fatal("a request was refused after the interval passed")
	}
	if ok, _ := limiter.Allow("a"); ok {
		t.Fatal("a second request in the same interval was allowed")
	}
}

func TestKeysHaveTheirOwnBuckets(t *testing.T) {
	limiter, _ := newLimiter(1)
	if ok, _ := limiter.Allow("a"); !ok {
		t.Fatal("first request of a was refused")
	}
	if ok, _ := limiter.Allow("a"); ok {
		t.Fatal("second request of a was allowed")
	}
	if ok, _ := limiter.Allow("b"); !ok {
		t.Fatal("b was limited by a's requests")
	}
}

func TestBucketsRefillOnlyUpToTheLimit(t *testing.T) {
	limiter, clock := newLimiter(2)
	limiter.Allow("a")
	clock.advance(time.Hour)
	for range 2 {
		if ok, _ := limiter.Allow("a"); !ok {
			t.Fatal("a refilled bucket refused a request")
		}
	}
	if ok, _ := limiter.Allow("a"); ok {
		t.Fatal("a bucket held more than a minute's worth of requests")
	}
}

func TestIdleBucketsAreForgotten(t *testing.T) {
	limiter, clock := newLimiter(2)
	limiter.Allow("a")
	limiter.Allow("b")
	limiter.Allow("b")
	if n := limiter.Len(); n != 2 {
		t.Fatalf("Len = %d, want 2", n)
	}
	// After a minute both buckets are full again; the next call sweeps them
	// before creating its own.
	clock.advance(time.Minute)
	limiter.Allow("c")
	if n := limiter.Len(); n != 1 {
		t.Fatalf("Len after a sweep = %d, want 1", n)
	}
	// A bucket that is still refilling survives a sweep.
	limiter.Allow("c")
	clock.advance(time.Minute - time.Second)
	limiter.Allow("d")
	clock.advance(2 * time.Second)
	limiter.Allow("e")
	if n := limiter.Len(); n != 2 {
		t.Fatalf("Len = %d, want 2 (d and e)", n)
	}
}

func TestNewRejectsAZeroRate(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("New(0) did not panic")
		}
	}()
	New(0, nil)
}

func TestNewDefaultsToTheSystemClock(t *testing.T) {
	limiter := New(1, nil)
	if ok, _ := limiter.Allow("a"); !ok {
		t.Fatal("the first request was refused")
	}
}

func TestClientAddr(t *testing.T) {
	proxies := []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8"), netip.MustParsePrefix("fd00::/8")}
	cases := []struct {
		name      string
		remote    string
		forwarded []string
		want      string
	}{
		{"direct client", "203.0.113.7:51000", nil, "203.0.113.7"},
		{"untrusted remote's header is ignored", "203.0.113.7:51000", []string{"198.51.100.1"}, "203.0.113.7"},
		{"trusted proxy without header", "10.1.2.3:443", nil, "10.1.2.3"},
		{"trusted proxy", "10.1.2.3:443", []string{"198.51.100.1"}, "198.51.100.1"},
		{"spoofed hops left of the real client", "10.1.2.3:443", []string{"1.2.3.4, 198.51.100.1"}, "198.51.100.1"},
		{"chain of proxies", "10.1.2.3:443", []string{"198.51.100.1, 10.9.9.9"}, "198.51.100.1"},
		{"several headers", "10.1.2.3:443", []string{"198.51.100.1", "10.9.9.9"}, "198.51.100.1"},
		{"every hop trusted", "10.1.2.3:443", []string{"10.4.4.4, 10.5.5.5"}, "10.4.4.4"},
		{"malformed hop", "10.1.2.3:443", []string{"198.51.100.1, not-an-ip"}, "not-an-ip"},
		{"empty hops are skipped", "10.1.2.3:443", []string{" , 198.51.100.1, "}, "198.51.100.1"},
		{"blank header", "10.1.2.3:443", []string{" "}, "10.1.2.3"},
		{"IPv6 proxy", "[fd00::1]:443", []string{"2001:db8::5"}, "2001:db8::5"},
		{"IPv4-mapped addresses", "[::ffff:10.1.2.3]:443", []string{"::ffff:198.51.100.1"}, "198.51.100.1"},
		{"remote without a port", "203.0.113.7", nil, "203.0.113.7"},
		{"unparsable remote", "pipe", []string{"198.51.100.1"}, "pipe"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/", http.NoBody)
			r.RemoteAddr = c.remote
			for _, value := range c.forwarded {
				r.Header.Add("X-Forwarded-For", value)
			}
			if got := ClientAddr(r, proxies); got != c.want {
				t.Errorf("ClientAddr = %q, want %q", got, c.want)
			}
		})
	}
}
