package security

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/modulecontract"
)

func TestEvaluateFIMHappyPathsAndDrift(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	hA := strings.Repeat("a", 64)
	hB := strings.Repeat("B", 64)
	hBLower := strings.Repeat("b", 64)
	hC := strings.Repeat("c", 64)

	t.Run("classifies unchanged, modified reasons, added, and removed in sorted order", func(t *testing.T) {
		t.Parallel()
		resp, err := EvaluateFIM(EvaluateFIMRequest{
			BaselineID: "fim-prod-1",
			Baseline: []FIMFileEntry{
				{Path: "/etc/ssh/sshd_config", SHA256: hA, Mode: "644"},
				{Path: "/etc/passwd", SHA256: hA, Mode: "0644"},
				{Path: "/etc/shadow", SHA256: hA, Mode: "0600"},
				{Path: "/etc/hosts", SHA256: hA, Mode: "0644"},
				{Path: "/etc/old.conf", SHA256: hA, Mode: "0644"},
			},
			Observed: []FIMFileEntry{
				{Path: "/etc/ssh/sshd_config", SHA256: hA, Mode: "0644"},
				{Path: "/etc/passwd", SHA256: hB, Mode: "0644"},
				{Path: "/etc/shadow", SHA256: hA, Mode: ""},
				{Path: "/etc/hosts", SHA256: hC, Mode: "0666"},
				{Path: "/etc/new.conf", SHA256: hA, Mode: "0600"},
			},
		}, now)
		if err != nil {
			t.Fatalf("EvaluateFIM error = %v", err)
		}
		if !resp.OK || resp.NodeID != DefaultNodeID || resp.EvaluatedAt != now.Format(time.RFC3339) {
			t.Fatalf("unexpected header: %+v", resp)
		}
		if len(resp.BaselineSHA256) != 64 || len(resp.ObservedSHA256) != 64 {
			t.Fatalf("expected 64-hex digests: %q / %q", resp.BaselineSHA256, resp.ObservedSHA256)
		}
		if resp.Summary.TotalPaths != 6 || resp.Summary.Unchanged != 1 || resp.Summary.Modified != 3 || resp.Summary.Added != 1 || resp.Summary.Removed != 1 || !resp.Summary.DriftDetected {
			t.Fatalf("unexpected summary: %+v", resp.Summary)
		}
		byPath := make(map[string]FIMEntryResult, len(resp.Results))
		for i, r := range resp.Results {
			if i > 0 && resp.Results[i-1].Path >= r.Path {
				t.Fatalf("results not sorted: %q >= %q", resp.Results[i-1].Path, r.Path)
			}
			byPath[r.Path] = r
		}
		if byPath["/etc/ssh/sshd_config"].Status != "unchanged" || byPath["/etc/ssh/sshd_config"].ExpectedMode != "0644" {
			t.Fatalf("sshd_config: %+v", byPath["/etc/ssh/sshd_config"])
		}
		if byPath["/etc/passwd"].Reason != "sha256_mismatch" || byPath["/etc/passwd"].ObservedSHA256 != hBLower {
			t.Fatalf("passwd: %+v", byPath["/etc/passwd"])
		}
		if byPath["/etc/shadow"].Reason != "mode_mismatch" {
			t.Fatalf("shadow: %+v", byPath["/etc/shadow"])
		}
		if byPath["/etc/hosts"].Reason != "sha256_and_mode_mismatch" {
			t.Fatalf("hosts: %+v", byPath["/etc/hosts"])
		}
		if byPath["/etc/new.conf"].Status != "added" || byPath["/etc/old.conf"].Status != "removed" {
			t.Fatalf("added/removed mismatch: %+v / %+v", byPath["/etc/new.conf"], byPath["/etc/old.conf"])
		}
	})

	t.Run("null or omitted slices produce no drift", func(t *testing.T) {
		t.Parallel()
		resp, err := EvaluateFIM(EvaluateFIMRequest{
			BaselineID:  "fim-empty",
			NodeID:      "node-1",
			EvaluatedAt: "2026-12-25T11:00:00Z",
		}, now)
		if err != nil {
			t.Fatalf("EvaluateFIM error = %v", err)
		}
		if resp.Summary.DriftDetected || resp.Summary.TotalPaths != 0 || resp.Results == nil {
			t.Fatalf("unexpected empty response: %+v", resp)
		}
	})
}

func TestEvaluateFIMValidationErrorsAndHandler(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	validHash := strings.Repeat("0", 64)
	tooMany := make([]FIMFileEntry, MaxFIMEntries+1)
	for i := range tooMany {
		tooMany[i] = FIMFileEntry{Path: "/etc/f", SHA256: validHash}
	}

	cases := []struct {
		name string
		req  EvaluateFIMRequest
	}{
		{name: "invalid baseline_id", req: EvaluateFIMRequest{BaselineID: "bad id"}},
		{name: "invalid node_id", req: EvaluateFIMRequest{BaselineID: "b1", NodeID: "bad..node"}},
		{name: "invalid evaluated_at", req: EvaluateFIMRequest{BaselineID: "b1", EvaluatedAt: "nope"}},
		{name: "too many baseline entries", req: EvaluateFIMRequest{BaselineID: "b1", Baseline: tooMany}},
		{name: "too many observed entries", req: EvaluateFIMRequest{BaselineID: "b1", Observed: tooMany}},
		{name: "relative path", req: EvaluateFIMRequest{BaselineID: "b1", Baseline: []FIMFileEntry{{Path: "etc/passwd", SHA256: validHash}}}},
		{name: "bare slash", req: EvaluateFIMRequest{BaselineID: "b1", Baseline: []FIMFileEntry{{Path: "/", SHA256: validHash}}}},
		{name: "trailing slash", req: EvaluateFIMRequest{BaselineID: "b1", Baseline: []FIMFileEntry{{Path: "/etc/", SHA256: validHash}}}},
		{name: "dot segment", req: EvaluateFIMRequest{BaselineID: "b1", Baseline: []FIMFileEntry{{Path: "/etc/./passwd", SHA256: validHash}}}},
		{name: "dotdot segment", req: EvaluateFIMRequest{BaselineID: "b1", Baseline: []FIMFileEntry{{Path: "/etc/../passwd", SHA256: validHash}}}},
		{name: "double slash", req: EvaluateFIMRequest{BaselineID: "b1", Baseline: []FIMFileEntry{{Path: "/etc//passwd", SHA256: validHash}}}},
		{name: "backslash", req: EvaluateFIMRequest{BaselineID: "b1", Baseline: []FIMFileEntry{{Path: `/etc\passwd`, SHA256: validHash}}}},
		{name: "leading whitespace", req: EvaluateFIMRequest{BaselineID: "b1", Baseline: []FIMFileEntry{{Path: " /etc/passwd", SHA256: validHash}}}},
		{name: "control char", req: EvaluateFIMRequest{BaselineID: "b1", Baseline: []FIMFileEntry{{Path: "/etc/\npasswd", SHA256: validHash}}}},
		{name: "over 512 bytes", req: EvaluateFIMRequest{BaselineID: "b1", Baseline: []FIMFileEntry{{Path: "/" + strings.Repeat("a", 512), SHA256: validHash}}}},
		{name: "duplicate path", req: EvaluateFIMRequest{BaselineID: "b1", Baseline: []FIMFileEntry{{Path: "/etc/a", SHA256: validHash}, {Path: "/etc/a", SHA256: validHash}}}},
		{name: "short sha256", req: EvaluateFIMRequest{BaselineID: "b1", Baseline: []FIMFileEntry{{Path: "/etc/a", SHA256: "abc"}}}},
		{name: "non-hex sha256", req: EvaluateFIMRequest{BaselineID: "b1", Baseline: []FIMFileEntry{{Path: "/etc/a", SHA256: strings.Repeat("z", 64)}}}},
		{name: "invalid mode", req: EvaluateFIMRequest{BaselineID: "b1", Baseline: []FIMFileEntry{{Path: "/etc/a", SHA256: validHash, Mode: "0899"}}}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if _, err := EvaluateFIM(tc.req, now); err == nil {
				t.Fatalf("expected error for %s, got nil", tc.name)
			}
		})
	}

	eng, _ := New(Config{ModuleToken: "tok", Clock: func() time.Time { return now }})
	h := eng.Handler()
	okReq := httptest.NewRequest(http.MethodPost, "/v1/evaluate-fim", bytes.NewBufferString(`{"baseline_id":"fim-1"}`))
	okReq.Header.Set(modulecontract.ModuleTokenHeader, "tok")
	okRec := httptest.NewRecorder()
	h.ServeHTTP(okRec, okReq)
	if okRec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", okRec.Code)
	}

	badReq := httptest.NewRequest(http.MethodPost, "/v1/evaluate-fim", bytes.NewBufferString(`{"baseline_id":"bad id"}`))
	badReq.Header.Set(modulecontract.ModuleTokenHeader, "tok")
	badRec := httptest.NewRecorder()
	h.ServeHTTP(badRec, badReq)
	if badRec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", badRec.Code)
	}
}
