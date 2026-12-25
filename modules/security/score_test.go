package security

import (
	"bytes"
	"math"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/modulecontract"
)

func TestEvaluateScoreGradesAndPenalties(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	boolFalse := false
	boolTrue := true

	cases := []struct {
		name      string
		req       EvaluateScoreRequest
		wantScore int
		wantGrade string
		wantTotal int
		wantPen   ScorePenalties
	}{
		{
			name:      "perfect score with nil anti_lockout defaulting true",
			req:       EvaluateScoreRequest{LAPIConfigured: true, LAPIReachable: true},
			wantScore: 100,
			wantGrade: "A",
			wantTotal: 0,
		},
		{
			name:      "grade A unconfigured LAPI",
			req:       EvaluateScoreRequest{AntiLockoutActive: &boolTrue},
			wantScore: 95,
			wantGrade: "A",
			wantTotal: 5,
			wantPen:   ScorePenalties{LAPI: 5},
		},
		{
			name:      "grade B unreachable LAPI",
			req:       EvaluateScoreRequest{LAPIConfigured: true, LAPIReachable: false},
			wantScore: 85,
			wantGrade: "B",
			wantTotal: 15,
			wantPen:   ScorePenalties{LAPI: 15},
		},
		{
			name:      "grade C anti-lockout disabled",
			req:       EvaluateScoreRequest{LAPIConfigured: true, LAPIReachable: true, AntiLockoutActive: &boolFalse},
			wantScore: 70,
			wantGrade: "C",
			wantTotal: 30,
			wantPen:   ScorePenalties{AntiLockout: 30},
		},
		{
			name:      "grade D capped FIM",
			req:       EvaluateScoreRequest{LAPIConfigured: true, LAPIReachable: true, FIMModified: 2, FIMRemoved: 2, FIMAdded: 2},
			wantScore: 65,
			wantGrade: "D",
			wantTotal: 35,
			wantPen:   ScorePenalties{FIM: 35},
		},
		{
			name:      "grade E intrusion + blocklist",
			req:       EvaluateScoreRequest{LAPIConfigured: true, LAPIReachable: true, OpenCritical: 1, OpenHigh: 1, FailedBlocklistCount: 1},
			wantScore: 55,
			wantGrade: "E",
			wantTotal: 45,
			wantPen:   ScorePenalties{Intrusion: 40, Blocklist: 5},
		},
		{
			name: "grade F overflow-safe floor clamped at 0",
			req: EvaluateScoreRequest{
				FIMModified:          math.MaxInt,
				OpenCritical:         math.MaxInt,
				LAPIConfigured:       true,
				LAPIReachable:        false,
				AntiLockoutActive:    &boolFalse,
				FailedBlocklistCount: math.MaxInt,
			},
			wantScore: 0,
			wantGrade: "F",
			wantTotal: 135,
			wantPen:   ScorePenalties{FIM: 35, Intrusion: 40, LAPI: 15, AntiLockout: 30, Blocklist: 15},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			resp, err := EvaluateScore(tc.req, now)
			if err != nil {
				t.Fatalf("EvaluateScore error = %v", err)
			}
			if !resp.OK || resp.Score != tc.wantScore || resp.Grade != tc.wantGrade || resp.TotalPenalty != tc.wantTotal || resp.Penalties != tc.wantPen {
				t.Fatalf("got %+v, want score=%d grade=%s total=%d pen=%+v", resp, tc.wantScore, tc.wantGrade, tc.wantTotal, tc.wantPen)
			}
		})
	}
}

func TestEvaluateScoreErrorsAndHandler(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)

	cases := []struct {
		name string
		req  EvaluateScoreRequest
	}{
		{name: "invalid node_id", req: EvaluateScoreRequest{NodeID: "bad node"}},
		{name: "invalid evaluated_at", req: EvaluateScoreRequest{EvaluatedAt: "nope"}},
		{name: "negative fim_modified", req: EvaluateScoreRequest{FIMModified: -1}},
		{name: "negative fim_removed", req: EvaluateScoreRequest{FIMRemoved: -1}},
		{name: "negative fim_added", req: EvaluateScoreRequest{FIMAdded: -1}},
		{name: "negative open_critical", req: EvaluateScoreRequest{OpenCritical: -1}},
		{name: "negative open_high", req: EvaluateScoreRequest{OpenHigh: -1}},
		{name: "negative open_medium", req: EvaluateScoreRequest{OpenMedium: -1}},
		{name: "negative failed_blocklist_count", req: EvaluateScoreRequest{FailedBlocklistCount: -1}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if _, err := EvaluateScore(tc.req, now); err == nil {
				t.Fatalf("expected error for %s, got nil", tc.name)
			}
		})
	}

	eng, _ := New(Config{ModuleToken: "tok", Clock: func() time.Time { return now }})
	h := eng.Handler()
	req := httptest.NewRequest(http.MethodPost, "/v1/evaluate-score", bytes.NewBufferString(`{"lapi_configured":true,"lapi_reachable":true}`))
	req.Header.Set(modulecontract.ModuleTokenHeader, "tok")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}

	badReq := httptest.NewRequest(http.MethodPost, "/v1/evaluate-score", bytes.NewBufferString(`{"fim_modified":-2}`))
	badReq.Header.Set(modulecontract.ModuleTokenHeader, "tok")
	badRec := httptest.NewRecorder()
	h.ServeHTTP(badRec, badReq)
	if badRec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", badRec.Code)
	}
}
