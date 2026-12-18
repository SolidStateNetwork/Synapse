package logsvc

import (
	"encoding/base64"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestDecodeJSONStrictness(t *testing.T) {
	type sample struct {
		Name string `json:"name"`
	}
	var nilDst sample
	if err := DecodeJSON(nil, &nilDst); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("DecodeJSON(nil) = %v, want ErrInvalidInput", err)
	}

	tests := []struct {
		name    string
		raw     string
		wantErr bool
	}{
		{name: "valid object", raw: `{"name":"core"}`, wantErr: false},
		{name: "null literal rejected", raw: `null`, wantErr: true},
		{name: "unknown field rejected", raw: `{"name":"core","redact_secrets":["abc123"]}`, wantErr: true},
		{name: "trailing token rejected", raw: `{"name":"core"}{"extra":1}`, wantErr: true},
		{name: "oversized body rejected", raw: `{"name":"` + strings.Repeat("a", (1<<20)+16) + `"}`, wantErr: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var dst sample
			err := DecodeJSON(strings.NewReader(tc.raw), &dst)
			if tc.wantErr && !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("DecodeJSON(%s) = %v, want ErrInvalidInput", tc.name, err)
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("DecodeJSON(%s) unexpected error: %v", tc.name, err)
			}
		})
	}
}

func TestValidateIDSourceTargetAndMetadata(t *testing.T) {
	validIDs := []string{"core-errors", "a1", "synapse-log-query-01"}
	for _, id := range validIDs {
		if err := ValidateID(id); err != nil {
			t.Fatalf("ValidateID(%q) unexpected error: %v", id, err)
		}
	}

	invalidIDs := []string{"", "a", "-leading", "Upper-Case", "has_underscore", strings.Repeat("a", 49)}
	for _, id := range invalidIDs {
		if err := ValidateID(id); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("ValidateID(%q) = %v, want ErrInvalidInput", id, err)
		}
	}

	targetCases := []struct {
		name    string
		source  string
		target  string
		wantErr bool
	}{
		{name: "journald valid", source: SourceJournald, target: "synapse@edge_1.service", wantErr: false},
		{name: "journald flag injection", source: SourceJournald, target: "--output=cat", wantErr: true},
		{name: "journald shell metachar", source: SourceJournald, target: "synapse;id", wantErr: true},
		{name: "docker valid", source: SourceDocker, target: "synapse-core_1.prod", wantErr: false},
		{name: "docker flag injection", source: SourceDocker, target: "-f", wantErr: true},
		{name: "docker slash rejected", source: SourceDocker, target: "org/container", wantErr: true},
		{name: "workspace valid nested", source: SourceWorkspace, target: "project-a/logs/app-01.log", wantErr: false},
		{name: "workspace dotdot traversal", source: SourceWorkspace, target: "project-a/../secrets.txt", wantErr: true},
		{name: "workspace leading slash", source: SourceWorkspace, target: "/etc/passwd", wantErr: true},
		{name: "workspace backslash", source: SourceWorkspace, target: `project-a\app.log`, wantErr: true},
		{name: "workspace drive colon", source: SourceWorkspace, target: "C:/app.log", wantErr: true},
		{name: "workspace leading dash", source: SourceWorkspace, target: "-app.log", wantErr: true},
		{name: "workspace dot segment", source: SourceWorkspace, target: "project-a/./app.log", wantErr: true},
		{name: "workspace double slash", source: SourceWorkspace, target: "project-a//app.log", wantErr: true},
		{name: "empty target", source: SourceDocker, target: "", wantErr: true},
		{name: "unknown source", source: "syslog", target: "messages", wantErr: true},
	}

	for _, tc := range targetCases {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateTarget(tc.source, tc.target)
			if tc.wantErr && !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("ValidateTarget(%q, %q) = %v, want ErrInvalidInput", tc.source, tc.target, err)
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("ValidateTarget(%q, %q) unexpected error: %v", tc.source, tc.target, err)
			}
		})
	}
}

func TestNormalizeSavedQueryBookmarkQueryAndBurstInputs(t *testing.T) {
	sq, err := normalizeSavedQueryInput("user:admin", SavedQueryInput{
		ID:       "core-warn",
		Name:     "Core Warnings",
		Source:   SourceJournald,
		Target:   "synapse.service",
		Level:    "WARN",
		Contains: "  retry  ",
	})
	if err != nil {
		t.Fatalf("normalizeSavedQueryInput valid: %v", err)
	}
	if sq.LimitLines != DefaultQueryLimit || sq.Level != LevelWarn || sq.Contains != "retry" {
		t.Fatalf("unexpected normalized SavedQuery: %+v", sq)
	}

	badQueries := []struct {
		name  string
		actor string
		in    SavedQueryInput
	}{
		{name: "bad actor", actor: "   ", in: SavedQueryInput{ID: "ab", Name: "N", Source: SourceDocker, Target: "c1"}},
		{name: "bad id", actor: "admin", in: SavedQueryInput{ID: "A", Name: "N", Source: SourceDocker, Target: "c1"}},
		{name: "bad target", actor: "admin", in: SavedQueryInput{ID: "ab", Name: "N", Source: SourceDocker, Target: "-c1"}},
		{name: "empty name", actor: "admin", in: SavedQueryInput{ID: "ab", Name: "  ", Source: SourceDocker, Target: "c1"}},
		{name: "long name", actor: "admin", in: SavedQueryInput{ID: "ab", Name: strings.Repeat("n", 129), Source: SourceDocker, Target: "c1"}},
		{name: "control char in name", actor: "admin", in: SavedQueryInput{ID: "ab", Name: "Bad\nName", Source: SourceDocker, Target: "c1"}},
		{name: "bad level", actor: "admin", in: SavedQueryInput{ID: "ab", Name: "N", Source: SourceDocker, Target: "c1", Level: "trace"}},
		{name: "negative limit", actor: "admin", in: SavedQueryInput{ID: "ab", Name: "N", Source: SourceDocker, Target: "c1", LimitLines: -1}},
		{name: "limit over 500", actor: "admin", in: SavedQueryInput{ID: "ab", Name: "N", Source: SourceDocker, Target: "c1", LimitLines: 501}},
		{name: "secret in contains", actor: "admin", in: SavedQueryInput{ID: "ab", Name: "N", Source: SourceDocker, Target: "c1", Contains: "Bearer eyJhbGciOi"}},
	}
	for _, tc := range badQueries {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := normalizeSavedQueryInput(tc.actor, tc.in); !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("%s: got %v, want ErrInvalidInput", tc.name, err)
			}
		})
	}

	bm, err := normalizeBookmarkInput("user:admin", BookmarkInput{
		ID:       "deploy-mark",
		Name:     "Rollout Anchor",
		Source:   SourceWorkspace,
		Target:   "demo/app.log",
		AnchorTS: "2026-12-18T13:00:00+01:00",
		Note:     "Pre-deployment marker",
	})
	if err != nil || bm.AnchorTS != "2026-12-18T12:00:00Z" {
		t.Fatalf("normalizeBookmarkInput valid = %+v (%v)", bm, err)
	}

	badBookmarks := []BookmarkInput{
		{ID: "A", Name: "BM", Source: SourceDocker, Target: "core", AnchorTS: "2026-12-18T12:00:00Z"},
		{ID: "bm-1", Name: "", Source: SourceDocker, Target: "core", AnchorTS: "2026-12-18T12:00:00Z"},
		{ID: "bm-1", Name: "BM", Source: SourceDocker, Target: "-bad", AnchorTS: "2026-12-18T12:00:00Z"},
		{ID: "bm-1", Name: "BM", Source: SourceDocker, Target: "core", AnchorTS: ""},
		{ID: "bm-1", Name: "BM", Source: SourceDocker, Target: "core", AnchorTS: "not-rfc3339"},
		{ID: "bm-1", Name: "BM", Source: SourceDocker, Target: "core", AnchorTS: "2026-12-18T12:00:00Z", Note: strings.Repeat("x", 281)},
		{ID: "bm-1", Name: "BM", Source: SourceDocker, Target: "core", AnchorTS: "2026-12-18T12:00:00Z", Note: "-----BEGIN " + "PRIVATE KEY-----"},
		{ID: "bm-1", Name: "BM", Source: SourceDocker, Target: "core", AnchorTS: "2026-12-18T12:00:00Z", Note: "Authorization: Bearer topsecret123"},
		{ID: "bm-1", Name: "BM", Source: SourceDocker, Target: "core", AnchorTS: "2026-12-18T12:00:00Z", Note: "token=mysecretvalue"},
		{ID: "bm-1", Name: "BM", Source: SourceDocker, Target: "core", AnchorTS: "2026-12-18T12:00:00Z", Note: "syn_sess_abcdef123456"},
		{ID: "bm-1", Name: "BM", Source: SourceDocker, Target: "core", AnchorTS: "2026-12-18T12:00:00Z", Note: "ghp_1234567890abcdef"},
		{ID: "bm-1", Name: "BM", Source: SourceDocker, Target: "core", AnchorTS: "2026-12-18T12:00:00Z", Note: "sk-live-secret12345"},
	}
	for i, in := range badBookmarks {
		if _, err := normalizeBookmarkInput("user:admin", in); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("badBookmarks[%d] = %v, want ErrInvalidInput", i, err)
		}
	}
	if _, err := normalizeBookmarkInput("", BookmarkInput{
		ID: "bm-1", Name: "BM", Source: SourceDocker, Target: "core", AnchorTS: "2026-12-18T12:00:00Z",
	}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("empty actor normalizeBookmarkInput = %v, want ErrInvalidInput", err)
	}

	// Cursor and range validation on live QueryInput
	validCursor := base64.RawURLEncoding.EncodeToString([]byte("v1:50"))
	nq, err := normalizeQueryInput(QueryInput{
		Source: SourceDocker, Target: "core", Limit: 25, Level: "info",
		Since: "2026-12-18T11:00:00Z", Until: "2026-12-18T12:00:00Z",
		Contains: "ready", Cursor: validCursor,
	})
	if err != nil || nq.Cursor != validCursor || nq.Limit != 25 {
		t.Fatalf("normalizeQueryInput valid = %+v (%v)", nq, err)
	}

	badCursors := []string{
		"not-valid-base64-cursor!",
		strings.Repeat("a", 130),
		base64.RawURLEncoding.EncodeToString([]byte("v2:10")),
		base64.RawURLEncoding.EncodeToString([]byte("v1:")),
		base64.RawURLEncoding.EncodeToString([]byte("v1:+10")),
		base64.RawURLEncoding.EncodeToString([]byte("v1:-10")),
		base64.RawURLEncoding.EncodeToString([]byte("v1:2000000")),
	}
	for _, cur := range badCursors {
		if _, err := normalizeQueryInput(QueryInput{Source: SourceDocker, Target: "core", Cursor: cur}); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("expected ErrInvalidInput for cursor %q, got %v", cur, err)
		}
	}
	badLiveQueries := []QueryInput{
		{Source: SourceDocker, Target: "-bad"},
		{Source: SourceDocker, Target: "core", Limit: 999},
		{Source: SourceDocker, Target: "core", Level: "verbose"},
		{Source: SourceDocker, Target: "core", Contains: "bad\x00char"},
		{Source: SourceDocker, Target: "core", Since: "bad-ts"},
		{Source: SourceDocker, Target: "core", Until: "bad-ts"},
		{Source: SourceDocker, Target: "core", Since: "2026-12-18T13:00:00Z", Until: "2026-12-18T12:00:00Z"},
	}
	for i, q := range badLiveQueries {
		if _, err := normalizeQueryInput(q); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("badLiveQueries[%d] = %v, want ErrInvalidInput", i, err)
		}
	}

	// Burst input normalization, burstEntityID, and sanitizeSourceError
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	nb, err := normalizeDetectBurstInput(now, DetectBurstInput{
		Source:  SourceWorkspace,
		Target:  "demo/app.log",
		Now:     "2026-12-18T12:00:00Z",
		Entries: []BurstInputEntry{{TS: "2026-12-18T11:59:00Z", Level: "error", Message: "failed"}},
	})
	if err != nil || nb.windowSeconds != DefaultBurstWindowSeconds || nb.threshold != DefaultBurstThreshold || len(nb.entries) != 1 {
		t.Fatalf("normalizeDetectBurstInput valid = %+v (%v)", nb, err)
	}

	badBursts := []DetectBurstInput{
		{Source: SourceDocker, Target: "-bad"},
		{Source: SourceDocker, Target: "core", WindowSeconds: -1},
		{Source: SourceDocker, Target: "core", Threshold: 501},
		{Source: SourceDocker, Target: "core", Now: "bad-now"},
		{Source: SourceDocker, Target: "core", Entries: []BurstInputEntry{{TS: "bad-entry-ts", Message: "err"}}},
		{Source: SourceDocker, Target: "core", Entries: make([]BurstInputEntry, MaxBurstEntries+1)},
	}
	for i, b := range badBursts {
		if _, err := normalizeDetectBurstInput(now, b); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("badBursts[%d] = %v, want ErrInvalidInput", i, err)
		}
	}

	if got := burstEntityID("---", "///"); got != "logs" {
		t.Fatalf("burstEntityID fallback = %q, want logs", got)
	}
	longSlug := burstEntityID("workspace", strings.Repeat("segment/", 16)+"app.log")
	if len(longSlug) > 64 || strings.Contains(longSlug, "/") {
		t.Fatalf("burstEntityID long = %q (len=%d)", longSlug, len(longSlug))
	}

	for _, cls := range []string{"invalid_request", "invalid_source", "invalid_target", "not_found", "unavailable", "timeout", "unknown"} {
		gotCls, gotMsg := sanitizeSourceError(cls)
		if gotCls == "" || gotMsg == "" {
			t.Fatalf("sanitizeSourceError(%q) returned empty: %q %q", cls, gotCls, gotMsg)
		}
	}
}
