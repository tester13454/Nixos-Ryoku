package api

// Rate limiting.
//
// The service had no limiter of any kind while running 120k-iteration PBKDF2
// on an unauthenticated login route, so a single client could saturate a core
// for free. This is a per-identity token bucket: enough to blunt abuse without
// needing a shared store, and cheap enough to sit in front of every request.

import (
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

type bucket struct {
	tokens float64
	last   time.Time
}

// Limiter is a sharded token-bucket limiter keyed by client identity.
type Limiter struct {
	mu      sync.Mutex
	buckets map[string]*bucket
	limit   float64
	// perSec is the refill rate: limit tokens per window.
	perSec   float64
	window   time.Duration
	lastGC   time.Time
	gcPeriod time.Duration
	now      func() time.Time // injectable for tests
}

// NewLimiter allows `limit` requests per `window` per identity. A limit of
// zero or less disables limiting entirely.
func NewLimiter(limit int, window time.Duration) *Limiter {
	if limit <= 0 || window <= 0 {
		return &Limiter{}
	}
	return &Limiter{
		buckets:  make(map[string]*bucket),
		limit:    float64(limit),
		perSec:   float64(limit) / window.Seconds(),
		window:   window,
		lastGC:   time.Now(),
		gcPeriod: window * 10,
		now:      time.Now,
	}
}

// Allow consumes one token for key, reporting whether it was available.
func (l *Limiter) Allow(key string) bool {
	if l == nil || l.limit <= 0 {
		return true
	}
	now := l.now()

	l.mu.Lock()
	defer l.mu.Unlock()

	b, ok := l.buckets[key]
	if !ok {
		b = &bucket{tokens: l.limit, last: now}
		l.buckets[key] = b
	} else {
		elapsed := now.Sub(b.last).Seconds()
		if elapsed > 0 {
			b.tokens += elapsed * l.perSec
			if b.tokens > l.limit {
				b.tokens = l.limit
			}
		}
		b.last = now
	}

	if b.tokens < 1 {
		return false
	}
	b.tokens--

	// Sweep idle buckets occasionally so the map cannot grow without bound
	// from one-shot identities (every new IP would otherwise leave an entry).
	if now.Sub(l.lastGC) > l.gcPeriod {
		for k, v := range l.buckets {
			if now.Sub(v.last) > l.window*2 {
				delete(l.buckets, k)
			}
		}
		l.lastGC = now
	}
	return true
}

// clientKey identifies a caller. Authenticated routes key on the session
// token's hash so one user cannot exhaust another's budget by guessing ids;
// unauthenticated routes fall back to the peer address.
func clientKey(r *http.Request, authenticated string) string {
	if authenticated != "" {
		return "tok:" + authenticated
	}
	return "ip:" + peerIP(r)
}

// peerIP extracts the client address. X-Forwarded-For / X-Real-IP are trusted
// only when the direct peer is a loopback proxy (e.g. Anubis). Otherwise a
// caller could spoof the header and reset their own bucket.
func peerIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	ip := net.ParseIP(host)
	// Tailscale Funnel (and Anubis, when enabled) sit in front of the
	// platform and append the real visitor address to X-Forwarded-For.
	// Their peer addresses are loopback or Tailscale's CGNAT range, so
	// trust the header only from those hops. Taking the LAST entry keeps a
	// spoofed first hop from overriding the proxy's appended value.
	trusted := ip != nil && ip.IsLoopback() ||
		(ip != nil && isTailscaleCGNAT(ip) &&
			(r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")))
	if trusted {
		if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
			parts := splitXFF(xff)
			last := strings.TrimSpace(parts[len(parts)-1])
			if p := net.ParseIP(last); p != nil {
				return p.String()
			}
		}
		if xr := r.Header.Get("X-Real-IP"); xr != "" {
			if p := net.ParseIP(xr); p != nil {
				return p.String()
			}
		}
	}
	return host
}

// isTailscaleCGNAT reports whether ip is in 100.64.0.0/10, the range
// Tailscale uses for node addresses. Used to recognise the funnel's hop.
func isTailscaleCGNAT(ip net.IP) bool {
	_, cidr, err := net.ParseCIDR("100.64.0.0/10")
	if err != nil {
		return false
	}
	return cidr.Contains(ip)
}

func splitXFF(v string) []string {
	var out []string
	for _, part := range strings.Split(v, ",") {
		out = append(out, strings.TrimSpace(part))
	}
	return out
}
