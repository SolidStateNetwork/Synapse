package auth

import (
	"math"
	"strings"
	"sync"
	"time"
)

const (
	// DefaultLoginMaxFailures caps failed logins per window before returning 429.
	DefaultLoginMaxFailures = 5
	// DefaultLoginWindow is the sliding-window duration for failed login attempts.
	DefaultLoginWindow = 60 * time.Second
	// DefaultMaxRateBuckets caps in-memory rate-limit entries against IP spoofing memory growth.
	DefaultMaxRateBuckets = 1024
)

// LoginRateLimiter enforces bounded sliding-window brute-force throttling per IP and username.
type LoginRateLimiter struct {
	mu          sync.Mutex
	maxFailures int
	window      time.Duration
	maxBuckets  int
	nowFn       func() time.Time
	buckets     map[string][]time.Time
}

// NewLoginRateLimiter constructs a sliding-window login limiter.
func NewLoginRateLimiter(maxFailures int, window time.Duration, nowFn func() time.Time) *LoginRateLimiter {
	if maxFailures <= 0 {
		maxFailures = DefaultLoginMaxFailures
	}
	if window <= 0 {
		window = DefaultLoginWindow
	}
	if nowFn == nil {
		nowFn = func() time.Time { return time.Now().UTC() }
	}
	return &LoginRateLimiter{
		maxFailures: maxFailures,
		window:      window,
		maxBuckets:  DefaultMaxRateBuckets,
		nowFn:       nowFn,
		buckets:     make(map[string][]time.Time),
	}
}

// Allow checks whether a login attempt for (ip, username) is currently permitted.
// When throttled, it returns false and retryAfterSec >= 1.
func (r *LoginRateLimiter) Allow(ip, username string) (bool, int) {
	r.mu.Lock()
	defer r.mu.Unlock()

	now := r.nowFn()
	keys := rateKeys(ip, username)
	maxRetry := 0
	blocked := false

	for _, k := range keys {
		active := r.pruneKeyLocked(k, now)
		if len(active) >= r.maxFailures {
			blocked = true
			oldest := active[0]
			rem := oldest.Add(r.window).Sub(now)
			sec := int(math.Ceil(rem.Seconds()))
			if sec < 1 {
				sec = 1
			}
			if sec > maxRetry {
				maxRetry = sec
			}
		}
	}
	return !blocked, maxRetry
}

// RecordFailure records a failed authentication attempt against both IP and username buckets.
func (r *LoginRateLimiter) RecordFailure(ip, username string) {
	r.mu.Lock()
	defer r.mu.Unlock()

	now := r.nowFn()
	for _, k := range rateKeys(ip, username) {
		active := r.pruneKeyLocked(k, now)
		if _, exists := r.buckets[k]; !exists && len(r.buckets) >= r.maxBuckets {
			r.evictStaleOrAnyLocked(now)
		}
		r.buckets[k] = append(active, now)
	}
}

// Reset clears failure counters for (ip, username) upon successful authentication.
func (r *LoginRateLimiter) Reset(ip, username string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, k := range rateKeys(ip, username) {
		delete(r.buckets, k)
	}
}

func (r *LoginRateLimiter) pruneKeyLocked(key string, now time.Time) []time.Time {
	entries, ok := r.buckets[key]
	if !ok {
		return nil
	}
	cutoff := now.Add(-r.window)
	kept := entries[:0]
	for _, ts := range entries {
		if ts.After(cutoff) {
			kept = append(kept, ts)
		}
	}
	if len(kept) == 0 {
		delete(r.buckets, key)
		return nil
	}
	r.buckets[key] = kept
	return kept
}

func (r *LoginRateLimiter) evictStaleOrAnyLocked(now time.Time) {
	var fallbackKey string
	for k := range r.buckets {
		if fallbackKey == "" {
			fallbackKey = k
		}
		if len(r.pruneKeyLocked(k, now)) == 0 {
			return
		}
	}
	if len(r.buckets) >= r.maxBuckets && fallbackKey != "" {
		delete(r.buckets, fallbackKey)
	}
}

func rateKeys(ip, username string) []string {
	var out []string
	if cleanIP := strings.TrimSpace(ip); cleanIP != "" {
		out = append(out, "ip:"+cleanIP)
	}
	if cleanUser := strings.ToLower(strings.TrimSpace(username)); cleanUser != "" {
		out = append(out, "user:"+cleanUser)
	}
	if len(out) == 0 {
		out = append(out, "ip:unknown")
	}
	return out
}
