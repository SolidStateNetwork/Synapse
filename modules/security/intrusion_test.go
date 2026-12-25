package security

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/SolidStateNetwork/Synapse/internal/modulecontract"
)

func TestEvaluateIntrusionMatrixAndScrubbing(t *testing.T) {
	t.Parallel()
	nowStr := "2026-12-25T12:00:00Z"

	t.Run("defaults clamp and window filters stale and future events", func(t *testing.T) {
		t.Parallel()
		resp, err := EvaluateIntrusion(EvaluateIntrusionRequest{
			NowUTC: nowStr,
			Events: []IntrusionEventInput{
				{Kind: "", Code: "ssh_fail", Username: "alice", Message: "bad pw", OccurredAt: "2026-12-25T11:54:00Z"},        // stale (< -300s)
				{Kind: "ssh_auth_failure", Code: "ssh_fail", Username: "alice", Message: "bad pw", TimestampUnix: 1798200061}, // future (> +60s)
				{Kind: "ssh_auth_failure", Code: "ssh_fail", Username: "bob", Message: "bad pw", OccurredAt: "2026-12-25T11:59:00Z"},
			},
		})
		if err != nil {
			t.Fatalf("EvaluateIntrusion error = %v", err)
		}
		if resp.NodeID != DefaultNodeID || resp.WindowSeconds != 300 || resp.BurstThreshold != 5 || resp.CriticalThreshold != 10 {
			t.Fatalf("unexpected defaults: %+v", resp)
		}
		if resp.TotalEvents != 3 || resp.InWindowEvents != 1 || resp.SSHFailures != 1 || resp.Severity != "low" || resp.IntrusionDetected {
			t.Fatalf("unexpected counts/severity: %+v", resp)
		}
	})

	t.Run("scrubs before truncating to 240 runes", func(t *testing.T) {
		t.Parallel()
		secret := "ultraLongSecretValue99"
		msg := strings.Repeat("x", 230) + " " + secret + " tail"
		resp, err := EvaluateIntrusion(EvaluateIntrusionRequest{
			NowUTC:       nowStr,
			KnownSecrets: []string{secret, "short"},
			Events: []IntrusionEventInput{
				{Kind: "node_anomaly", Code: "anom", Severity: "warning", Message: msg, OccurredAt: nowStr},
			},
		})
		if err != nil {
			t.Fatalf("EvaluateIntrusion error = %v", err)
		}
		if resp.Severity != "medium" || !resp.IntrusionDetected || resp.AnomalyEvents != 1 {
			t.Fatalf("unexpected anomaly result: %+v", resp)
		}
		got := resp.Findings[0].Message
		if utf8.RuneCountInString(got) > 240 {
			t.Fatalf("message exceeded 240 runes: %d", utf8.RuneCountInString(got))
		}
		if strings.Contains(got, "ultraLong") {
			t.Fatalf("partial secret leaked before truncation: %q", got)
		}
	})

	t.Run("severity matrix covers none, low, medium, high, critical", func(t *testing.T) {
		t.Parallel()
		mkEvents := func(n int, kind, user, sev string) []IntrusionEventInput {
			out := make([]IntrusionEventInput, n)
			for i := range n {
				out[i] = IntrusionEventInput{Kind: kind, Username: user, Severity: sev, OccurredAt: nowStr}
			}
			return out
		}
		cases := []struct {
			name    string
			req     EvaluateIntrusionRequest
			wantSev string
			wantDet bool
		}{
			{name: "none", req: EvaluateIntrusionRequest{NowUTC: nowStr}, wantSev: "none", wantDet: false},
			{name: "low single user ssh", req: EvaluateIntrusionRequest{NowUTC: nowStr, Events: mkEvents(1, "ssh_auth_failure", "bob", "")}, wantSev: "low", wantDet: false},
			{name: "medium single root ssh", req: EvaluateIntrusionRequest{NowUTC: nowStr, Events: mkEvents(1, "ssh_auth_failure", "ROOT", "")}, wantSev: "medium", wantDet: true},
			{name: "medium 3 ssh failures", req: EvaluateIntrusionRequest{NowUTC: nowStr, Events: mkEvents(3, "ssh_auth_failure", "bob", "")}, wantSev: "medium", wantDet: true},
			{name: "medium anomaly", req: EvaluateIntrusionRequest{NowUTC: nowStr, Events: mkEvents(1, "node_anomaly", "", "medium")}, wantSev: "medium", wantDet: true},
			{name: "high 2 root ssh", req: EvaluateIntrusionRequest{NowUTC: nowStr, Events: mkEvents(2, "ssh_auth_failure", "root", "")}, wantSev: "high", wantDet: true},
			{name: "high burst threshold", req: EvaluateIntrusionRequest{NowUTC: nowStr, BurstThreshold: 2, Events: mkEvents(2, "ssh_auth_failure", "bob", "")}, wantSev: "high", wantDet: true},
			{name: "high explicit event severity", req: EvaluateIntrusionRequest{NowUTC: nowStr, Events: mkEvents(1, "node_anomaly", "", "high")}, wantSev: "high", wantDet: true},
			{name: "critical threshold", req: EvaluateIntrusionRequest{NowUTC: nowStr, BurstThreshold: 2, CriticalThreshold: 3, Events: mkEvents(3, "ssh_auth_failure", "bob", "")}, wantSev: "critical", wantDet: true},
			{name: "critical explicit event severity", req: EvaluateIntrusionRequest{NowUTC: nowStr, Events: mkEvents(1, "node_anomaly", "", "critical")}, wantSev: "critical", wantDet: true},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				resp, err := EvaluateIntrusion(tc.req)
				if err != nil {
					t.Fatalf("error = %v", err)
				}
				if resp.Severity != tc.wantSev || resp.IntrusionDetected != tc.wantDet {
					t.Fatalf("got sev=%q det=%v, want %q/%v", resp.Severity, resp.IntrusionDetected, tc.wantSev, tc.wantDet)
				}
			})
		}
	})

	t.Run("parameter upper and lower clamping", func(t *testing.T) {
		t.Parallel()
		resp, err := EvaluateIntrusion(EvaluateIntrusionRequest{
			NowUTC:            nowStr,
			WindowSeconds:     99999,
			BurstThreshold:    1,
			CriticalThreshold: 1,
		})
		if err != nil {
			t.Fatalf("error = %v", err)
		}
		if resp.WindowSeconds != 3600 || resp.BurstThreshold != 2 || resp.CriticalThreshold != 2 {
			t.Fatalf("unexpected clamped values: %+v", resp)
		}
		resp2, err := EvaluateIntrusion(EvaluateIntrusionRequest{
			NowUTC:            nowStr,
			WindowSeconds:     5,
			BurstThreshold:    999,
			CriticalThreshold: 99999,
		})
		if err != nil {
			t.Fatalf("error = %v", err)
		}
		if resp2.WindowSeconds != 30 || resp2.BurstThreshold != 500 || resp2.CriticalThreshold != 1000 {
			t.Fatalf("unexpected clamped values 2: %+v", resp2)
		}
	})
}

func TestEvaluateIntrusionErrorsAndHandler(t *testing.T) {
	t.Parallel()
	nowStr := "2026-12-25T12:00:00Z"
	tooManyEvents := make([]IntrusionEventInput, MaxIntrusionEvents+1)
	tooManySecrets := make([]string, MaxKnownSecrets+1)

	cases := []struct {
		name string
		req  EvaluateIntrusionRequest
	}{
		{name: "missing now_utc", req: EvaluateIntrusionRequest{}},
		{name: "invalid node_id", req: EvaluateIntrusionRequest{NodeID: "bad node", NowUTC: nowStr}},
		{name: "negative window", req: EvaluateIntrusionRequest{NowUTC: nowStr, WindowSeconds: -1}},
		{name: "negative burst", req: EvaluateIntrusionRequest{NowUTC: nowStr, BurstThreshold: -1}},
		{name: "negative critical", req: EvaluateIntrusionRequest{NowUTC: nowStr, CriticalThreshold: -1}},
		{name: "too many events", req: EvaluateIntrusionRequest{NowUTC: nowStr, Events: tooManyEvents}},
		{name: "too many secrets", req: EvaluateIntrusionRequest{NowUTC: nowStr, KnownSecrets: tooManySecrets}},
		{name: "invalid event kind", req: EvaluateIntrusionRequest{NowUTC: nowStr, Events: []IntrusionEventInput{{Kind: "port_scan", OccurredAt: nowStr}}}},
		{name: "missing event timestamp", req: EvaluateIntrusionRequest{NowUTC: nowStr, Events: []IntrusionEventInput{{Kind: "ssh_auth_failure"}}}},
		{name: "invalid event occurred_at", req: EvaluateIntrusionRequest{NowUTC: nowStr, Events: []IntrusionEventInput{{Kind: "ssh_auth_failure", OccurredAt: "yesterday"}}}},
		{name: "invalid event severity", req: EvaluateIntrusionRequest{NowUTC: nowStr, Events: []IntrusionEventInput{{Kind: "node_anomaly", Severity: "fatal", OccurredAt: nowStr}}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if _, err := EvaluateIntrusion(tc.req); err == nil {
				t.Fatalf("expected error for %s, got nil", tc.name)
			}
		})
	}

	eng, _ := New(Config{ModuleToken: "tok"})
	h := eng.Handler()
	req := httptest.NewRequest(http.MethodPost, "/v1/evaluate-intrusion", bytes.NewBufferString(`{"now_utc":"2026-12-25T12:00:00Z"}`))
	req.Header.Set(modulecontract.ModuleTokenHeader, "tok")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}

	badReq := httptest.NewRequest(http.MethodPost, "/v1/evaluate-intrusion", bytes.NewBufferString(`{}`))
	badReq.Header.Set(modulecontract.ModuleTokenHeader, "tok")
	badRec := httptest.NewRecorder()
	h.ServeHTTP(badRec, badReq)
	if badRec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", badRec.Code)
	}
}
