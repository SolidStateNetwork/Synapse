package gatewayembed

import (
	"math"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"
)

type csrRateBucket struct {
	hits     []time.Time
	lastSeen time.Time
}

// csrBootstrapGuard enforces a bounded per-IP sliding-window rate limit and
// a non-blocking concurrency cap on POST /api/v1/bootstrap/csr without logging IPs.
type csrBootstrapGuard struct {
	mu         sync.Mutex
	clock      func() time.Time
	window     time.Duration
	limit      int
	maxBuckets int
	buckets    map[string]*csrRateBucket
	sem        chan struct{}
}

func newCSRBootstrapGuard(limitPerMin, maxConcurrent, maxBuckets int, clock func() time.Time) *csrBootstrapGuard {
	if limitPerMin <= 0 {
		limitPerMin = DefaultCSRRateLimitPerMin
	}
	if limitPerMin > MaxCSRRateLimitPerMin {
		limitPerMin = MaxCSRRateLimitPerMin
	}
	if maxConcurrent <= 0 {
		maxConcurrent = DefaultCSRMaxConcurrent
	}
	if maxConcurrent > MaxCSRConcurrentCap {
		maxConcurrent = MaxCSRConcurrentCap
	}
	if maxBuckets <= 0 {
		maxBuckets = DefaultCSRMaxRateBuckets
	}
	if clock == nil {
		clock = time.Now
	}
	return &csrBootstrapGuard{
		clock:      clock,
		window:     DefaultCSRRateLimitWindow,
		limit:      limitPerMin,
		maxBuckets: maxBuckets,
		buckets:    map[string]*csrRateBucket{},
		sem:        make(chan struct{}, maxConcurrent),
	}
}

func (g *csrBootstrapGuard) allowIP(clientKey string) (bool, int) {
	if g == nil {
		return true, 0
	}
	if clientKey == "" {
		clientKey = "unknown"
	}
	g.mu.Lock()
	defer g.mu.Unlock()

	now := g.clock().UTC()
	cutoff := now.Add(-g.window)

	if len(g.buckets) >= g.maxBuckets {
		if _, exists := g.buckets[clientKey]; !exists {
			g.evictLocked(cutoff)
		}
	}

	b, ok := g.buckets[clientKey]
	if !ok {
		b = &csrRateBucket{}
		g.buckets[clientKey] = b
	}
	b.lastSeen = now

	pruned := b.hits[:0]
	for _, ts := range b.hits {
		if ts.After(cutoff) {
			pruned = append(pruned, ts)
		}
	}
	b.hits = pruned

	if len(b.hits) >= g.limit {
		oldest := b.hits[0]
		retry := int(math.Ceil(oldest.Add(g.window).Sub(now).Seconds()))
		if retry < 1 {
			retry = 1
		}
		return false, retry
	}
	b.hits = append(b.hits, now)
	return true, 0
}

func (g *csrBootstrapGuard) evictLocked(cutoff time.Time) {
	for k, b := range g.buckets {
		active := false
		for _, ts := range b.hits {
			if ts.After(cutoff) {
				active = true
				break
			}
		}
		if !active {
			delete(g.buckets, k)
		}
	}
	if len(g.buckets) < g.maxBuckets {
		return
	}
	var oldestKey string
	var oldestSeen time.Time
	for k, b := range g.buckets {
		if oldestKey == "" || b.lastSeen.Before(oldestSeen) || (b.lastSeen.Equal(oldestSeen) && k < oldestKey) {
			oldestKey = k
			oldestSeen = b.lastSeen
		}
	}
	if oldestKey != "" {
		delete(g.buckets, oldestKey)
	}
}

func (g *csrBootstrapGuard) tryAcquire() bool {
	if g == nil {
		return true
	}
	select {
	case g.sem <- struct{}{}:
		return true
	default:
		return false
	}
}

func (g *csrBootstrapGuard) release() {
	if g == nil {
		return
	}
	select {
	case <-g.sem:
	default:
	}
}

// extractCSRClientKey derives a canonical rate-limit bucket key strictly from r.RemoteAddr.
// Forwarded headers (X-Forwarded-For, X-Real-IP) are intentionally ignored to prevent spoofing.
func extractCSRClientKey(r *http.Request) string {
	if r == nil {
		return "unknown"
	}
	raw := strings.TrimSpace(r.RemoteAddr)
	if raw == "" {
		return "unknown"
	}
	host := raw
	if h, _, err := net.SplitHostPort(raw); err == nil && h != "" {
		host = h
	}
	ip, err := netip.ParseAddr(host)
	if err != nil || !ip.IsValid() {
		return "unknown"
	}
	ip = ip.Unmap().WithZone("")
	if ip.Is6() && !ip.IsLoopback() {
		return netip.PrefixFrom(ip, 64).Masked().String()
	}
	return ip.String()
}
