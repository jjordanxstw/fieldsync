// Package ratelimit limits how often each client may call an endpoint.
//
// A Limiter keeps one token bucket per key, usually a client address. A
// bucket holds up to a minute's worth of requests and refills continuously,
// so a client may send a burst of that size and then one request per
// interval. Buckets live in memory: limits are per server process and reset
// when it restarts, which suits a single instance
// (docs/adr/0015-tls-proxy-and-rate-limits.md).
package ratelimit

import (
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"
)

// sweepEvery is how often idle buckets are dropped. A bucket that has been
// idle for a minute is full again, so forgetting it changes nothing.
const sweepEvery = time.Minute

// Limiter allows each key a number of requests per minute.
type Limiter struct {
	perMinute int
	interval  time.Duration
	now       func() time.Time

	mu        sync.Mutex
	buckets   map[string]*bucket
	lastSweep time.Time
}

type bucket struct {
	tokens float64
	last   time.Time
}

// New returns a limiter that allows each key perMinute requests per minute,
// all at once or spread out. now is the clock; nil means time.Now. It panics
// if perMinute is not positive.
func New(perMinute int, now func() time.Time) *Limiter {
	if perMinute <= 0 {
		panic("ratelimit: perMinute must be positive")
	}
	if now == nil {
		now = time.Now
	}
	return &Limiter{
		perMinute: perMinute,
		interval:  time.Minute / time.Duration(perMinute),
		now:       now,
		buckets:   make(map[string]*bucket),
		lastSweep: now(),
	}
}

// Allow reports whether a request for key may go ahead now, and if not,
// how long until it may.
func (l *Limiter) Allow(key string) (bool, time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	if now.Sub(l.lastSweep) >= sweepEvery {
		l.sweep(now)
	}
	b, ok := l.buckets[key]
	if !ok {
		b = &bucket{tokens: float64(l.perMinute), last: now}
		l.buckets[key] = b
	}
	l.refill(b, now)
	if b.tokens >= 1 {
		b.tokens--
		return true, 0
	}
	wait := time.Duration((1 - b.tokens) * float64(l.interval))
	return false, wait
}

func (l *Limiter) refill(b *bucket, now time.Time) {
	if elapsed := now.Sub(b.last); elapsed > 0 {
		b.tokens += float64(elapsed) / float64(l.interval)
		if limit := float64(l.perMinute); b.tokens > limit {
			b.tokens = limit
		}
	}
	b.last = now
}

// sweep drops buckets that have refilled completely.
func (l *Limiter) sweep(now time.Time) {
	for key, b := range l.buckets {
		l.refill(b, now)
		if b.tokens >= float64(l.perMinute) {
			delete(l.buckets, key)
		}
	}
	l.lastSweep = now
}

// Len returns the number of keys with a bucket, for tests and metrics.
func (l *Limiter) Len() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.buckets)
}

// ClientAddr finds the address of the client that sent r.
//
// It is the connection's remote address, unless that address belongs to a
// trusted proxy. Then it is the right-most address in X-Forwarded-For that
// is not a trusted proxy: proxies append the address they received the
// request from, so everything to the left of it may have been made up by
// the client. If every address is trusted, the left-most one is used.
func ClientAddr(r *http.Request, trusted []netip.Prefix) string {
	remote := remoteAddr(r.RemoteAddr)
	if !isTrusted(remote, trusted) {
		return addrString(remote, r.RemoteAddr)
	}
	var hops []string
	for _, header := range r.Header.Values("X-Forwarded-For") {
		for _, hop := range strings.Split(header, ",") {
			if hop = strings.TrimSpace(hop); hop != "" {
				hops = append(hops, hop)
			}
		}
	}
	for i := len(hops) - 1; i >= 0; i-- {
		addr, err := netip.ParseAddr(hops[i])
		if err != nil {
			// A malformed hop cannot be trusted or traced further back.
			return hops[i]
		}
		addr = addr.Unmap()
		if !isTrusted(addr, trusted) || i == 0 {
			return addr.String()
		}
	}
	return addrString(remote, r.RemoteAddr)
}

func remoteAddr(hostPort string) netip.Addr {
	host, _, err := net.SplitHostPort(hostPort)
	if err != nil {
		host = hostPort
	}
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return netip.Addr{}
	}
	return addr.Unmap()
}

func addrString(addr netip.Addr, fallback string) string {
	if addr.IsValid() {
		return addr.String()
	}
	return fallback
}

func isTrusted(addr netip.Addr, trusted []netip.Prefix) bool {
	if !addr.IsValid() {
		return false
	}
	for _, prefix := range trusted {
		if prefix.Contains(addr) {
			return true
		}
	}
	return false
}
