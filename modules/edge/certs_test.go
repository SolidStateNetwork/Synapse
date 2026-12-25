package edge

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestEvaluateCertificatesStatesAndThresholds(t *testing.T) {
	t.Parallel()

	req := EvaluateCertsRequest{
		NowUTC:       "2026-12-25T12:00:00Z",
		WarnDays:     30,
		CriticalDays: 7,
		Certificates: []CertificateInput{
			{CertID: "c-healthy", Domain: "OK.Example.Test", NotAfter: "2027-02-01T12:00:00Z", AutoRenew: true, MonitorID: "mon-1"},
			{CertID: "c-due", Domain: "due.example.test", NotAfter: "2027-01-10T11:00:00Z", AutoRenew: true},
			{CertID: "c-crit", Domain: "crit.example.test", NotAfter: "2026-12-30T12:00:00Z", AutoRenew: false},
			{CertID: "c-expired-exact", Domain: "exp.example.test", NotAfter: "2026-12-25T12:00:00Z", AutoRenew: true},
			{CertID: "c-expired-past", Domain: "past.example.test", NotAfter: "2026-12-24T11:00:00Z", AutoRenew: true},
			{CertID: "c-invalid", Domain: "inv.example.test", NotAfter: "bad\rsentinel-do-not-echo", AutoRenew: false},
		},
	}

	resp, err := EvaluateCertificates(req)
	if err != nil {
		t.Fatalf("EvaluateCertificates error = %v", err)
	}
	if !resp.OK || resp.NowUTC != "2026-12-25T12:00:00Z" || resp.WarnDays != 30 || resp.CriticalDays != 7 {
		t.Fatalf("unexpected header: %+v", resp)
	}
	if len(resp.Results) != 6 {
		t.Fatalf("results len = %d, want 6", len(resp.Results))
	}

	want := []struct {
		id    string
		state string
		days  int
		renew bool
	}{
		{id: "c-healthy", state: CertStateHealthy, days: 38, renew: false},
		{id: "c-due", state: CertStateRenewalDue, days: 15, renew: true},
		{id: "c-crit", state: CertStateCritical, days: 5, renew: true},
		{id: "c-expired-exact", state: CertStateExpired, days: 0, renew: true},
		{id: "c-expired-past", state: CertStateExpired, days: -2, renew: true},
		{id: "c-invalid", state: CertStateInvalidExpiry, days: 0, renew: true},
	}
	for i, w := range want {
		got := resp.Results[i]
		if got.CertID != w.id || got.State != w.state || got.DaysLeft != w.days || got.RenewRecommended != w.renew {
			t.Fatalf("result[%d] = %+v, want %+v", i, got, w)
		}
	}
	if resp.Results[5].NotAfter != "" {
		t.Fatalf("invalid_expiry must not echo not_after, got %q", resp.Results[5].NotAfter)
	}
	if resp.Results[0].Domain != "ok.example.test" || resp.Results[0].MonitorID != "mon-1" {
		t.Fatalf("expected lowercased domain and preserved monitor_id: %+v", resp.Results[0])
	}

	sum := resp.Summary
	if sum.Total != 6 || sum.Healthy != 1 || sum.RenewalDue != 1 || sum.Critical != 1 || sum.Expired != 2 || sum.InvalidExpiry != 1 {
		t.Fatalf("unexpected summary: %+v", sum)
	}
}

func TestEvaluateCertificatesDefaultsAndClamping(t *testing.T) {
	t.Parallel()

	t.Run("defaults warn=30 critical=7 and empty slice non-nil", func(t *testing.T) {
		t.Parallel()
		resp, err := EvaluateCertificates(EvaluateCertsRequest{NowUTC: "2026-12-25T12:00:00.5Z"})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if resp.WarnDays != 30 || resp.CriticalDays != 7 || resp.NowUTC != "2026-12-25T12:00:00Z" {
			t.Fatalf("unexpected defaults: %+v", resp)
		}
		if resp.Results == nil || len(resp.Results) != 0 {
			t.Fatalf("expected non-nil empty results, got %#v", resp.Results)
		}
	})

	t.Run("warn clamped to 365 and critical clamped to warn", func(t *testing.T) {
		t.Parallel()
		r1, err := EvaluateCertificates(EvaluateCertsRequest{NowUTC: "2026-12-25T12:00:00Z", WarnDays: 999, CriticalDays: 500})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if r1.WarnDays != 365 || r1.CriticalDays != 365 {
			t.Fatalf("got warn=%d critical=%d, want 365/365", r1.WarnDays, r1.CriticalDays)
		}

		r2, err := EvaluateCertificates(EvaluateCertsRequest{NowUTC: "2026-12-25T12:00:00Z", WarnDays: 5, CriticalDays: 10})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if r2.WarnDays != 5 || r2.CriticalDays != 5 {
			t.Fatalf("got warn=%d critical=%d, want 5/5", r2.WarnDays, r2.CriticalDays)
		}
	})
}

func TestEvaluateCertificatesStrictHTTP400(t *testing.T) {
	t.Parallel()

	tooMany := make([]CertificateInput, MaxCertificates+1)
	for i := range tooMany {
		tooMany[i] = CertificateInput{CertID: fmt.Sprintf("c-%d", i), Domain: "a.example.test", NotAfter: "2027-01-01T00:00:00Z"}
	}

	cases := []struct {
		name string
		req  EvaluateCertsRequest
	}{
		{name: "missing now_utc", req: EvaluateCertsRequest{}},
		{name: "invalid now_utc", req: EvaluateCertsRequest{NowUTC: "2026-12-25"}},
		{name: "negative warn_days", req: EvaluateCertsRequest{NowUTC: "2026-12-25T12:00:00Z", WarnDays: -1}},
		{name: "negative critical_days", req: EvaluateCertsRequest{NowUTC: "2026-12-25T12:00:00Z", CriticalDays: -1}},
		{name: "more than 500 certs", req: EvaluateCertsRequest{NowUTC: "2026-12-25T12:00:00Z", Certificates: tooMany}},
		{name: "invalid cert_id", req: EvaluateCertsRequest{NowUTC: "2026-12-25T12:00:00Z", Certificates: []CertificateInput{{CertID: "bad..id", Domain: "a.example.test"}}}},
		{name: "invalid domain", req: EvaluateCertsRequest{NowUTC: "2026-12-25T12:00:00Z", Certificates: []CertificateInput{{CertID: "c1", Domain: "*.example.test"}}}},
		{name: "invalid monitor_id", req: EvaluateCertsRequest{NowUTC: "2026-12-25T12:00:00Z", Certificates: []CertificateInput{{CertID: "c1", Domain: "a.example.test", MonitorID: "-bad"}}}},
	}

	eng, err := New(Config{})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			payload, _ := json.Marshal(tc.req)
			req := httptest.NewRequest(http.MethodPost, "/v1/evaluate-certificates", bytes.NewReader(payload))
			rec := httptest.NewRecorder()
			eng.Handler().ServeHTTP(rec, req)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400 (body=%s)", rec.Code, rec.Body.String())
			}
		})
	}
}
