package alerts

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/modulecontract"
)

func postBriefing(t *testing.T, eng *Engine, req BriefingRequest) (*httptest.ResponseRecorder, BriefingResponse) {
	t.Helper()
	raw, err := json.Marshal(req)
	if err != nil {
		t.Fatalf("marshal BriefingRequest: %v", err)
	}
	httpReq := httptest.NewRequest(http.MethodPost, "/v1/briefing", bytes.NewReader(raw))
	httpReq.Header.Set(modulecontract.ModuleTokenHeader, "briefing-token")
	rec := httptest.NewRecorder()
	eng.Handler().ServeHTTP(rec, httpReq)
	var resp BriefingResponse
	if rec.Code == http.StatusOK {
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("unmarshal BriefingResponse: %v", err)
		}
	}
	return rec, resp
}

func TestBriefingSeveritiesAndDeterministicContentHash(t *testing.T) {
	t.Parallel()

	fixedClock := time.Date(2026, 12, 17, 7, 0, 0, 0, time.UTC)
	eng, err := New(Config{
		ModuleToken: "briefing-token",
		Clock:       func() time.Time { return fixedClock },
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	t.Run("healthy summary produces ok severity", func(t *testing.T) {
		t.Parallel()
		rec, resp := postBriefing(t, eng, BriefingRequest{
			Summary: BriefingSummaryInput{
				NodesTotal:    4,
				NodesOnline:   4,
				MonitorsTotal: 12,
			},
		})
		if rec.Code != http.StatusOK || !resp.OK {
			t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
		}
		if resp.Severity != BriefingSeverityOK || resp.WindowHours != 24 || resp.GeneratedAt != "2026-12-17T07:00:00Z" {
			t.Fatalf("unexpected healthy briefing: %+v", resp)
		}
		if len(resp.ContentHash) != 64 || !strings.Contains(resp.Subject, "OK") || !strings.Contains(resp.TextBody, "Nodes: 4/4 online") {
			t.Fatalf("unexpected subject/body/hash: %+v", resp)
		}
	})

	t.Run("degraded monitor and 14-day cert produce warning severity", func(t *testing.T) {
		t.Parallel()
		rec, resp := postBriefing(t, eng, BriefingRequest{
			GeneratedAt: "2026-12-17T07:00:00Z",
			WindowHours: 24,
			Summary: BriefingSummaryInput{
				NodesTotal:       3,
				NodesOnline:      3,
				MonitorsTotal:    10,
				MonitorsDegraded: 1,
				ExpiringCerts: []BriefingExpiringCert{
					{MonitorID: "mon-portal", Name: "Customer Portal TLS", DaysLeft: 14, NotAfter: "2026-12-31T00:00:00Z"},
				},
			},
		})
		if rec.Code != http.StatusOK || resp.Severity != BriefingSeverityWarning {
			t.Fatalf("got status=%d severity=%q body=%s", rec.Code, resp.Severity, rec.Body.String())
		}
	})

	t.Run("unsorted incidents and certs produce identical critical briefing and hash", func(t *testing.T) {
		t.Parallel()
		incWarn := BriefingIncident{
			ID:       "inc-2",
			RuleID:   "rule-cert",
			Title:    "Edge TLS renewal pending",
			Severity: SeverityWarning,
			OpenedAt: "2026-12-17T02:00:00Z",
		}
		incCrit := BriefingIncident{
			ID:       "inc-1",
			RuleID:   "rule-api",
			Title:    "Primary API monitor unreachable",
			Severity: SeverityCritical,
			OpenedAt: "2026-12-17T04:00:00Z",
		}
		certSoon := BriefingExpiringCert{MonitorID: "mon-edge", Name: "Edge Ingress", DaysLeft: 5}
		certLater := BriefingExpiringCert{MonitorID: "mon-auth", Name: "Auth Service", DaysLeft: 21}

		reqA := BriefingRequest{
			GeneratedAt: "2026-12-17T07:00:00Z",
			WindowHours: 24,
			Summary: BriefingSummaryInput{
				NodesTotal:     3,
				NodesOnline:    2,
				MonitorsTotal:  8,
				MonitorsDown:   1,
				OpenIncidents:  []BriefingIncident{incWarn, incCrit},
				ExpiringCerts:  []BriefingExpiringCert{certLater, certSoon},
				BackupFailures: 1,
			},
		}
		reqB := reqA
		reqB.Summary.OpenIncidents = []BriefingIncident{incCrit, incWarn}
		reqB.Summary.ExpiringCerts = []BriefingExpiringCert{certSoon, certLater}

		_, respA := postBriefing(t, eng, reqA)
		_, respB := postBriefing(t, eng, reqB)

		if respA.Severity != BriefingSeverityCritical {
			t.Fatalf("severity = %q, want critical", respA.Severity)
		}
		if respA.ContentHash != respB.ContentHash || respA.TextBody != respB.TextBody || respA.Subject != respB.Subject {
			t.Fatalf("hash/body drift across input order:\nA=%+v\nB=%+v", respA, respB)
		}
		if respA.Summary.OpenIncidents[0].ID != "inc-1" || respA.Summary.ExpiringCerts[0].MonitorID != "mon-edge" {
			t.Fatalf("expected critical-first / soonest-cert-first ordering: %+v", respA.Summary)
		}
	})

	t.Run("critical incident or imminent cert triggers critical and tie-breaks deterministically", func(t *testing.T) {
		t.Parallel()
		_, respCritInc := postBriefing(t, eng, BriefingRequest{
			Summary: BriefingSummaryInput{
				OpenIncidents: []BriefingIncident{
					{ID: "inc-b", Title: "Second", Severity: SeverityCritical, OpenedAt: "2026-12-17T01:00:00Z"},
					{ID: "inc-a", Title: "First", Severity: SeverityCritical, OpenedAt: "2026-12-17T01:00:00Z"},
				},
				ExpiringCerts: []BriefingExpiringCert{
					{MonitorID: "mon-b", DaysLeft: 10},
					{MonitorID: "mon-a", DaysLeft: 10},
				},
			},
		})
		if respCritInc.Severity != BriefingSeverityCritical || respCritInc.Summary.OpenIncidents[0].ID != "inc-a" || respCritInc.Summary.ExpiringCerts[0].MonitorID != "mon-a" {
			t.Fatalf("unexpected critical incident / tie-break: %+v", respCritInc)
		}

		_, respCritCert := postBriefing(t, eng, BriefingRequest{
			Summary: BriefingSummaryInput{
				ExpiringCerts: []BriefingExpiringCert{{MonitorID: "mon-soon", DaysLeft: 3}},
			},
		})
		if respCritCert.Severity != BriefingSeverityCritical {
			t.Fatalf("expected critical for <=7d cert, got %+v", respCritCert)
		}
	})
}

func TestBriefingCleanRoomRejectsURLsIPsSecretsAndBadCounts(t *testing.T) {
	t.Parallel()

	eng, err := New(Config{ModuleToken: "briefing-token"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	cases := []struct {
		name       string
		req        BriefingRequest
		forbidLeak string
	}{
		{
			name: "raw target URL in incident title rejected",
			req: BriefingRequest{
				WindowHours: 24,
				Summary: BriefingSummaryInput{
					OpenIncidents: []BriefingIncident{{
						ID:       "inc-url",
						Title:    "Probe https://internal-api.example.invalid:8443/health failed",
						Severity: SeverityCritical,
						OpenedAt: "2026-12-17T01:00:00Z",
					}},
				},
			},
			forbidLeak: "https://internal-api.example.invalid:8443/health",
		},
		{
			name: "IPv4 literal in cert name rejected",
			req: BriefingRequest{
				WindowHours: 24,
				Summary: BriefingSummaryInput{
					ExpiringCerts: []BriefingExpiringCert{{
						MonitorID: "mon-ip4",
						Name:      "Gateway 192.0.2.44 cert",
						DaysLeft:  10,
					}},
				},
			},
			forbidLeak: "192.0.2.44",
		},
		{
			name: "IPv6 literal in incident title rejected",
			req: BriefingRequest{
				WindowHours: 24,
				Summary: BriefingSummaryInput{
					OpenIncidents: []BriefingIncident{{
						ID:       "inc-ip6",
						Title:    "Node [2001:db8::42] unreachable",
						Severity: SeverityWarning,
						OpenedAt: "2026-12-17T01:00:00Z",
					}},
				},
			},
			forbidLeak: "2001:db8::42",
		},
		{
			name: "secret token prefix in incident title rejected",
			req: BriefingRequest{
				WindowHours: 24,
				Summary: BriefingSummaryInput{
					OpenIncidents: []BriefingIncident{{
						ID:       "inc-sec",
						Title:    "Auth failed for syn_mcp_supersecret123",
						Severity: SeverityCritical,
						OpenedAt: "2026-12-17T01:00:00Z",
					}},
				},
			},
			forbidLeak: "syn_mcp_supersecret123",
		},
		{
			name: "nodes_online greater than nodes_total rejected",
			req: BriefingRequest{
				WindowHours: 24,
				Summary: BriefingSummaryInput{
					NodesTotal:  2,
					NodesOnline: 3,
				},
			},
		},
		{
			name: "monitors_down plus degraded exceeding total rejected",
			req: BriefingRequest{
				WindowHours: 24,
				Summary: BriefingSummaryInput{
					MonitorsTotal:    2,
					MonitorsDown:     2,
					MonitorsDegraded: 1,
				},
			},
		},
		{
			name: "invalid window_hours rejected",
			req: BriefingRequest{
				WindowHours: 500,
			},
		},
		{
			name: "invalid generated_at rejected",
			req: BriefingRequest{
				GeneratedAt: "yesterday",
			},
		},
		{
			name: "negative backup_failures rejected",
			req:  BriefingRequest{Summary: BriefingSummaryInput{BackupFailures: -1}},
		},
		{
			name: "empty incident title rejected",
			req: BriefingRequest{Summary: BriefingSummaryInput{
				OpenIncidents: []BriefingIncident{{ID: "inc-1", Title: "   ", Severity: SeverityWarning, OpenedAt: "2026-12-17T01:00:00Z"}},
			}},
		},
		{
			name: "invalid incident id rejected",
			req: BriefingRequest{Summary: BriefingSummaryInput{
				OpenIncidents: []BriefingIncident{{ID: "bad id", Title: "Valid", Severity: SeverityWarning, OpenedAt: "2026-12-17T01:00:00Z"}},
			}},
		},
		{
			name: "invalid incident rule_id rejected",
			req: BriefingRequest{Summary: BriefingSummaryInput{
				OpenIncidents: []BriefingIncident{{ID: "inc-1", RuleID: "bad id", Title: "Valid", Severity: SeverityWarning, OpenedAt: "2026-12-17T01:00:00Z"}},
			}},
		},
		{
			name: "invalid incident severity rejected",
			req: BriefingRequest{Summary: BriefingSummaryInput{
				OpenIncidents: []BriefingIncident{{ID: "inc-1", Title: "Valid", Severity: "bad", OpenedAt: "2026-12-17T01:00:00Z"}},
			}},
		},
		{
			name: "invalid incident opened_at rejected",
			req: BriefingRequest{Summary: BriefingSummaryInput{
				OpenIncidents: []BriefingIncident{{ID: "inc-1", Title: "Valid", Severity: SeverityWarning, OpenedAt: "bad"}},
			}},
		},
		{
			name: "invalid cert monitor_id rejected",
			req: BriefingRequest{Summary: BriefingSummaryInput{
				ExpiringCerts: []BriefingExpiringCert{{MonitorID: "bad id", DaysLeft: 10}},
			}},
		},
		{
			name: "invalid cert not_after rejected",
			req: BriefingRequest{Summary: BriefingSummaryInput{
				ExpiringCerts: []BriefingExpiringCert{{MonitorID: "mon-1", DaysLeft: 10, NotAfter: "bad"}},
			}},
		},
		{
			name: "zoned IPv6 literal in title rejected",
			req: BriefingRequest{Summary: BriefingSummaryInput{
				OpenIncidents: []BriefingIncident{{ID: "inc-z", Title: "Link [fe80::1%eth0] down", Severity: SeverityWarning, OpenedAt: "2026-12-17T01:00:00Z"}},
			}},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			rec, _ := postBriefing(t, eng, tc.req)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400; body=%s", rec.Code, rec.Body.String())
			}
			if tc.forbidLeak != "" && strings.Contains(rec.Body.String(), tc.forbidLeak) {
				t.Fatalf("error response leaked %q: %s", tc.forbidLeak, rec.Body.String())
			}
		})
	}
}
