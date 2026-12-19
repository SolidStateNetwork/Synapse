package mcp

import (
	"encoding/json"
	"math"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	// RedactedPlaceholder replaces detected secrets in MCP outputs and resources.
	RedactedPlaceholder = "[REDACTED_SECRET]"
	// PurposeProjectSecrets identifies project secret entries inside Core Vault.
	PurposeProjectSecrets = "project-secrets"

	rateLimitWindow   = 60 * time.Second
	maxRateLimitValue = 1200
	minKnownSecretLen = 6
)

var (
	ansiOSCPattern = regexp.MustCompile(`\x1b\][^\x07\x1b]*(?:\x07|\x1b\\|$)`)
	ansiDCSPattern = regexp.MustCompile(`\x1b[PX^_][^\x1b]*(?:\x1b\\|$)`)
	ansiCSIPattern = regexp.MustCompile(`\x1b\[[0-?]*[ -/]*[@-~]`)
	ansiTwoByte    = regexp.MustCompile(`\x1b[@-Z\\-_]`)
	// Character classes avoid literal PEM header markers in tracked source files.
	pemBlockPattern  = regexp.MustCompile(`(?s)-----[B]EGIN (?:[A-Z0-9]+ )*PRIVATE [K]EY-----.*?-----[E]ND (?:[A-Z0-9]+ )*PRIVATE [K]EY-----`)
	pemLinePattern   = regexp.MustCompile(`-----(?:[B]EGIN|[E]ND) (?:[A-Z0-9]+ )*PRIVATE [K]EY-----`)
	bearerPattern    = regexp.MustCompile(`(?i)\bBearer\s+([A-Za-z0-9._~+/=-]{6,})`)
	synTokenPattern  = regexp.MustCompile(`\bsyn_(?:setup|join|sess|mcp|internal)_[A-Za-z0-9._~+/=-]{3,}`)
	ghTokenPattern   = regexp.MustCompile(`\b(?:[g]hp_[A-Za-z0-9_]{8,}|github_pat_[A-Za-z0-9_]{8,})\b`)
	skTokenPattern   = regexp.MustCompile(`\b[s]k-(?:proj-|ant-|live-|test-)?[A-Za-z0-9_-]{8,}\b`)
	akiaTokenPattern = regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`)
	urlCredsPattern  = regexp.MustCompile(`(?i)([a-z][a-z0-9+.-]*://)([^/\s:@]+:[^/\s@]+)(@)`)
	kvSecretPattern  = regexp.MustCompile(`(?i)(^|[\s"'({\[,?;&])([A-Za-z0-9_.-]*?(?:password|passwd|secret|token|api[-_]key))(["']?\s*[:=]\s*)(?:"([^"]+)"|'([^']+)'|(\[REDACTED_SECRET\]|[^\s&"',;}\]]+))`)
)

// RateLimitDecision reports the outcome of one sliding-window check.
type RateLimitDecision struct {
	Allowed       bool
	Limit         int
	Remaining     int
	RetryAfterSec int
}

type rateBucket struct {
	hits []time.Time
}

// RateLimiter implements a bounded, thread-safe 60-second sliding-window limiter.
type RateLimiter struct {
	mu      sync.Mutex
	clock   func() time.Time
	buckets map[string]*rateBucket
}

// NewRateLimiter constructs a RateLimiter with an optional deterministic clock.
func NewRateLimiter(clock func() time.Time) *RateLimiter {
	if clock == nil {
		clock = time.Now
	}
	return &RateLimiter{
		clock:   clock,
		buckets: map[string]*rateBucket{},
	}
}

// Allow enforces limitPerMin requests per 60-second sliding window for keyID.
func (rl *RateLimiter) Allow(keyID string, limitPerMin int) RateLimitDecision {
	limit := limitPerMin
	if limit <= 0 {
		limit = DefaultRateLimitPerMin
	}
	if limit > maxRateLimitValue {
		limit = maxRateLimitValue
	}
	id := strings.TrimSpace(keyID)
	if id == "" {
		id = "anon"
	}

	now := rl.clock().UTC()
	cutoff := now.Add(-rateLimitWindow)

	rl.mu.Lock()
	defer rl.mu.Unlock()

	if len(rl.buckets) >= MaxRateLimitBuckets {
		if _, exists := rl.buckets[id]; !exists {
			rl.evictLocked(cutoff)
		}
	}

	b, ok := rl.buckets[id]
	if !ok {
		b = &rateBucket{}
		rl.buckets[id] = b
	}
	pruned := b.hits[:0]
	for _, ts := range b.hits {
		if ts.After(cutoff) {
			pruned = append(pruned, ts)
		}
	}
	b.hits = pruned

	if len(b.hits) >= limit {
		oldest := b.hits[0]
		retry := int(math.Ceil(oldest.Add(rateLimitWindow).Sub(now).Seconds()))
		if retry < 1 {
			retry = 1
		}
		return RateLimitDecision{
			Allowed:       false,
			Limit:         limit,
			Remaining:     0,
			RetryAfterSec: retry,
		}
	}
	b.hits = append(b.hits, now)
	return RateLimitDecision{
		Allowed:       true,
		Limit:         limit,
		Remaining:     limit - len(b.hits),
		RetryAfterSec: 60,
	}
}

func (rl *RateLimiter) evictLocked(cutoff time.Time) {
	for k, b := range rl.buckets {
		active := false
		for _, ts := range b.hits {
			if ts.After(cutoff) {
				active = true
				break
			}
		}
		if !active {
			delete(rl.buckets, k)
		}
	}
	if len(rl.buckets) < MaxRateLimitBuckets {
		return
	}
	var oldestKey string
	var oldestTime time.Time
	for k, b := range rl.buckets {
		if len(b.hits) == 0 {
			oldestKey = k
			break
		}
		last := b.hits[len(b.hits)-1]
		if oldestKey == "" || last.Before(oldestTime) {
			oldestKey = k
			oldestTime = last
		}
	}
	if oldestKey != "" {
		delete(rl.buckets, oldestKey)
	}
}

type scrubSegment struct {
	text     string
	redacted bool
}

// ScrubText strips ANSI/control characters (keeping tab and newline) and redacts
// known Vault secrets plus standard secret/token/URL-credential patterns.
func ScrubText(text string, knownSecrets []string) (string, int) {
	cleaned := stripANSIAndControls(text)
	segments := []scrubSegment{{text: cleaned, redacted: false}}
	total := 0

	var n int
	segments, n = applyKnownSecrets(segments, knownSecrets)
	total += n
	segments, n = replaceFullRegex(segments, pemBlockPattern)
	total += n
	segments, n = replaceFullRegex(segments, pemLinePattern)
	total += n
	segments, n = replaceSubmatchGroup(segments, bearerPattern, 1)
	total += n
	segments, n = replaceFullRegex(segments, synTokenPattern)
	total += n
	segments, n = replaceFullRegex(segments, ghTokenPattern)
	total += n
	segments, n = replaceFullRegex(segments, skTokenPattern)
	total += n
	segments, n = replaceFullRegex(segments, akiaTokenPattern)
	total += n
	segments, n = replaceURLCreds(segments)
	total += n
	segments, n = replaceKeyValueSecrets(segments)
	total += n

	var b strings.Builder
	for _, seg := range segments {
		b.WriteString(seg.text)
	}
	return b.String(), total
}

// ScrubValue recursively scrubs strings and secret-named fields in JSON-compatible values.
func ScrubValue(v any, knownSecrets []string) any {
	if v == nil {
		return nil
	}
	switch tv := v.(type) {
	case string, []any, map[string]any, bool, int, int64, float64, json.Number:
		out, _ := scrubAnyValue("", tv, knownSecrets)
		return out
	default:
		raw, err := json.Marshal(tv)
		if err != nil {
			s, _ := ScrubText("redacted-non-json", knownSecrets)
			return s
		}
		var generic any
		if err := json.Unmarshal(raw, &generic); err != nil {
			s, _ := ScrubText(string(raw), knownSecrets)
			return s
		}
		out, _ := scrubAnyValue("", generic, knownSecrets)
		return out
	}
}

func scrubAnyValue(key string, v any, knownSecrets []string) (any, int) {
	switch tv := v.(type) {
	case string:
		if isSecretFieldName(key) && strings.TrimSpace(tv) != "" && tv != RedactedPlaceholder {
			return RedactedPlaceholder, 1
		}
		return ScrubText(tv, knownSecrets)
	case []any:
		out := make([]any, len(tv))
		total := 0
		for i, item := range tv {
			clean, n := scrubAnyValue(key, item, knownSecrets)
			out[i] = clean
			total += n
		}
		return out, total
	case map[string]any:
		out := make(map[string]any, len(tv))
		total := 0
		for k, item := range tv {
			clean, n := scrubAnyValue(k, item, knownSecrets)
			out[k] = clean
			total += n
		}
		return out, total
	default:
		return v, 0
	}
}

func isSecretFieldName(key string) bool {
	lower := strings.ToLower(strings.TrimSpace(key))
	switch lower {
	case "", "secret_keys", "secret_keys_available", "token_prefix",
		"prompt_tokens", "completion_tokens", "total_tokens", "max_tokens", "tokens":
		return false
	}
	return strings.Contains(lower, "password") ||
		strings.Contains(lower, "passwd") ||
		strings.Contains(lower, "secret") ||
		strings.Contains(lower, "api_key") ||
		strings.Contains(lower, "api-key") ||
		strings.Contains(lower, "token_hash") ||
		strings.Contains(lower, "key_hash") ||
		strings.HasSuffix(lower, "token")
}

func stripANSIAndControls(s string) string {
	valid := strings.ToValidUTF8(s, "\uFFFD")
	if strings.ContainsRune(valid, '\x1b') {
		valid = ansiOSCPattern.ReplaceAllString(valid, "")
		valid = ansiDCSPattern.ReplaceAllString(valid, "")
		valid = ansiCSIPattern.ReplaceAllString(valid, "")
		valid = ansiTwoByte.ReplaceAllString(valid, "")
	}
	var b strings.Builder
	b.Grow(len(valid))
	for _, r := range valid {
		switch {
		case r == '\t' || r == '\n':
			b.WriteRune(r)
		case r == '\r':
			continue
		case r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f):
			continue
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

func applyKnownSecrets(segments []scrubSegment, knownSecrets []string) ([]scrubSegment, int) {
	if len(knownSecrets) == 0 {
		return segments, 0
	}
	seen := map[string]bool{}
	filtered := make([]string, 0, len(knownSecrets))
	for _, raw := range knownSecrets {
		trimmed := strings.TrimSpace(raw)
		if len(trimmed) < minKnownSecretLen || trimmed == RedactedPlaceholder || seen[trimmed] {
			continue
		}
		seen[trimmed] = true
		filtered = append(filtered, trimmed)
	}
	sort.Slice(filtered, func(i, j int) bool {
		if len(filtered[i]) != len(filtered[j]) {
			return len(filtered[i]) > len(filtered[j])
		}
		return filtered[i] < filtered[j]
	})
	count := 0
	cur := segments
	for _, secret := range filtered {
		next := make([]scrubSegment, 0, len(cur))
		for _, seg := range cur {
			if seg.redacted || !strings.Contains(seg.text, secret) {
				next = append(next, seg)
				continue
			}
			parts := strings.Split(seg.text, secret)
			count += len(parts) - 1
			for idx, part := range parts {
				if part != "" {
					next = append(next, scrubSegment{text: part})
				}
				if idx < len(parts)-1 {
					next = append(next, scrubSegment{text: RedactedPlaceholder, redacted: true})
				}
			}
		}
		cur = next
	}
	return cur, count
}

func replaceFullRegex(segments []scrubSegment, rx *regexp.Regexp) ([]scrubSegment, int) {
	count := 0
	next := make([]scrubSegment, 0, len(segments))
	for _, seg := range segments {
		if seg.redacted {
			next = append(next, seg)
			continue
		}
		matches := rx.FindAllStringIndex(seg.text, -1)
		if len(matches) == 0 {
			next = append(next, seg)
			continue
		}
		pos := 0
		for _, m := range matches {
			if m[0] > pos {
				next = append(next, scrubSegment{text: seg.text[pos:m[0]]})
			}
			next = append(next, scrubSegment{text: RedactedPlaceholder, redacted: true})
			count++
			pos = m[1]
		}
		if pos < len(seg.text) {
			next = append(next, scrubSegment{text: seg.text[pos:]})
		}
	}
	return next, count
}

func replaceURLCreds(segments []scrubSegment) ([]scrubSegment, int) {
	return replaceSubmatchGroup(segments, urlCredsPattern, 2)
}

func replaceSubmatchGroup(segments []scrubSegment, rx *regexp.Regexp, group int) ([]scrubSegment, int) {
	count := 0
	next := make([]scrubSegment, 0, len(segments))
	idx := group * 2
	for _, seg := range segments {
		if seg.redacted {
			next = append(next, seg)
			continue
		}
		matches := rx.FindAllStringSubmatchIndex(seg.text, -1)
		if len(matches) == 0 {
			next = append(next, seg)
			continue
		}
		pos := 0
		for _, m := range matches {
			if m[idx] < 0 {
				continue
			}
			if m[idx] > pos {
				next = append(next, scrubSegment{text: seg.text[pos:m[idx]]})
			}
			next = append(next, scrubSegment{text: RedactedPlaceholder, redacted: true})
			count++
			pos = m[idx+1]
		}
		if pos < len(seg.text) {
			next = append(next, scrubSegment{text: seg.text[pos:]})
		}
	}
	return next, count
}

func replaceKeyValueSecrets(segments []scrubSegment) ([]scrubSegment, int) {
	count := 0
	next := make([]scrubSegment, 0, len(segments))
	for _, seg := range segments {
		if seg.redacted {
			next = append(next, seg)
			continue
		}
		matches := kvSecretPattern.FindAllStringSubmatchIndex(seg.text, -1)
		if len(matches) == 0 {
			next = append(next, seg)
			continue
		}
		pos := 0
		for _, m := range matches {
			valStart, valEnd := -1, -1
			for _, pairIdx := range []int{8, 10, 12} {
				if m[pairIdx] >= 0 {
					valStart, valEnd = m[pairIdx], m[pairIdx+1]
					break
				}
			}
			if valStart < 0 || seg.text[valStart:valEnd] == RedactedPlaceholder {
				continue
			}
			if valStart > pos {
				next = append(next, scrubSegment{text: seg.text[pos:valStart]})
			}
			next = append(next, scrubSegment{text: RedactedPlaceholder, redacted: true})
			count++
			pos = valEnd
		}
		if pos < len(seg.text) {
			next = append(next, scrubSegment{text: seg.text[pos:]})
		}
	}
	return next, count
}
