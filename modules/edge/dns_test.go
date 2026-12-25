package edge

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

func baseDNSReq() DNSPlanRequest {
	return DNSPlanRequest{
		RecordID:   "rec-api",
		ProjectID:  "proj-core",
		Zone:       "Example.Test",
		Name:       "api",
		RecordType: "a",
		Value:      "198.51.100.10",
	}
}

func TestPlanDNSValidTiersAndNoop(t *testing.T) {
	t.Parallel()

	t.Run("new non-apex unproxied A record gets TIER_2 and default TTL 300", func(t *testing.T) {
		t.Parallel()
		resp := PlanDNS(baseDNSReq())
		if !resp.OK || !resp.Valid || !resp.RequiresCheckpoint || resp.Noop {
			t.Fatalf("unexpected dns plan: %+v", resp)
		}
		if resp.RequiredAutonomyTier != AutonomyTier2WorkspaceJail {
			t.Fatalf("tier = %q, want %s", resp.RequiredAutonomyTier, AutonomyTier2WorkspaceJail)
		}
		if resp.NormalizedRecord == nil || resp.NormalizedRecord.TTLSeconds != 300 || resp.NormalizedRecord.Zone != "example.test" || resp.NormalizedRecord.RecordType != "A" {
			t.Fatalf("unexpected normalized record: %+v", resp.NormalizedRecord)
		}
		if len(resp.PlanSHA256) != 64 {
			t.Fatalf("plan_sha256 = %q, want 64 hex chars", resp.PlanSHA256)
		}
	})

	t.Run("FQDN within zone normalizes relative name", func(t *testing.T) {
		t.Parallel()
		req := baseDNSReq()
		req.Name = "API.Staging.Example.Test"
		resp := PlanDNS(req)
		if !resp.Valid || resp.NormalizedRecord == nil || resp.NormalizedRecord.Name != "api.staging" {
			t.Fatalf("unexpected normalized FQDN name: %+v", resp)
		}
	})

	t.Run("apex zone name normalizes to @ and requires TIER_3", func(t *testing.T) {
		t.Parallel()
		req := baseDNSReq()
		req.Name = "example.test"
		resp := PlanDNS(req)
		if !resp.Valid || resp.NormalizedRecord.Name != "@" || resp.RequiredAutonomyTier != AutonomyTier3Supervised {
			t.Fatalf("expected apex TIER_3, got %+v", resp)
		}
	})

	t.Run("proxied, delete, and modification require TIER_3", func(t *testing.T) {
		t.Parallel()
		reqProxied := baseDNSReq()
		reqProxied.Proxied = true
		if r := PlanDNS(reqProxied); !r.Valid || r.RequiredAutonomyTier != AutonomyTier3Supervised {
			t.Fatalf("proxied: %+v", r)
		}

		reqDel := baseDNSReq()
		reqDel.Action = DNSActionDelete
		if r := PlanDNS(reqDel); !r.Valid || r.RequiredAutonomyTier != AutonomyTier3Supervised {
			t.Fatalf("delete: %+v", r)
		}

		reqMod := baseDNSReq()
		reqMod.PreviousRecord = &NormalizedDNSRecord{
			RecordID:   reqMod.RecordID,
			ProjectID:  reqMod.ProjectID,
			Zone:       "example.test",
			Name:       "api",
			RecordType: "A",
			Value:      "198.51.100.11",
			TTLSeconds: 300,
		}
		if r := PlanDNS(reqMod); !r.Valid || r.Noop || r.RequiredAutonomyTier != AutonomyTier3Supervised {
			t.Fatalf("modified: %+v", r)
		}
	})

	t.Run("AAAA, CNAME, and benign TXT succeed", func(t *testing.T) {
		t.Parallel()
		reqAAAA := baseDNSReq()
		reqAAAA.RecordType = "AAAA"
		reqAAAA.Value = "2001:db8::1"
		if r := PlanDNS(reqAAAA); !r.Valid || r.NormalizedRecord.Value != "2001:db8::1" {
			t.Fatalf("AAAA failed: %+v", r)
		}

		reqCNAME := baseDNSReq()
		reqCNAME.RecordType = "CNAME"
		reqCNAME.Value = "TARGET.Example.Test"
		if r := PlanDNS(reqCNAME); !r.Valid || r.NormalizedRecord.Value != "target.example.test" {
			t.Fatalf("CNAME failed: %+v", r)
		}

		reqTXT := baseDNSReq()
		reqTXT.RecordType = "TXT"
		reqTXT.Value = "v=spf1 include:mail.example.test -all"
		if r := PlanDNS(reqTXT); !r.Valid || r.NormalizedRecord.Value != reqTXT.Value {
			t.Fatalf("TXT failed: %+v", r)
		}

		reqBenignTXT := baseDNSReq()
		reqBenignTXT.RecordType = "TXT"
		reqBenignTXT.Value = "disk-0 task-123 risk-low"
		if r := PlanDNS(reqBenignTXT); !r.Valid || r.NormalizedRecord.Value != reqBenignTXT.Value {
			t.Fatalf("benign TXT falsely flagged: %+v", r)
		}
	})

	t.Run("delete relaxes value, ttl, and proxied checks for remediation", func(t *testing.T) {
		t.Parallel()
		secretTXT := "s" + "k-remediationsk12345"
		reqTXT := DNSPlanRequest{
			Action:     DNSActionDelete,
			RecordID:   "rec-leak",
			ProjectID:  "proj-core",
			Zone:       "example.test",
			Name:       "info",
			RecordType: "TXT",
			Value:      secretTXT,
			Proxied:    true,
			TTLSeconds: 10,
		}
		rTXT := PlanDNS(reqTXT)
		if !rTXT.Valid || rTXT.RequiredAutonomyTier != AutonomyTier3Supervised || !rTXT.RequiresCheckpoint {
			t.Fatalf("expected valid TIER_3 delete for secret TXT, got %+v", rTXT)
		}

		reqApexCNAME := DNSPlanRequest{
			Action:     DNSActionDelete,
			RecordID:   "rec-apex",
			ProjectID:  "proj-core",
			Zone:       "example.test",
			Name:       "@",
			RecordType: "CNAME",
			Value:      "",
		}
		rApex := PlanDNS(reqApexCNAME)
		if !rApex.Valid || rApex.RequiredAutonomyTier != AutonomyTier3Supervised || rApex.NormalizedRecord.Value != "" {
			t.Fatalf("expected valid TIER_3 delete for apex CNAME, got %+v", rApex)
		}
	})

	t.Run("same_record_noop", func(t *testing.T) {
		t.Parallel()
		req := baseDNSReq()
		req.TTLSeconds = 300
		req.PreviousRecord = &NormalizedDNSRecord{
			RecordID:   req.RecordID,
			ProjectID:  req.ProjectID,
			Zone:       "example.test",
			Name:       "api",
			RecordType: "A",
			Value:      "198.51.100.10",
			TTLSeconds: 300,
		}
		resp := PlanDNS(req)
		if !resp.Valid || !resp.Noop || resp.Reason != "same_record_noop" {
			t.Fatalf("expected same_record_noop, got %+v", resp)
		}
		if resp.RequiredAutonomyTier != AutonomyTier2WorkspaceJail {
			t.Fatalf("expected TIER_2 for unproxied non-apex noop, got %q", resp.RequiredAutonomyTier)
		}
	})
}

func TestPlanDNSRejectionsAndNoSecretEcho(t *testing.T) {
	t.Parallel()

	skFixture := "s" + "k-testsecret123456"
	ghpFixture := "g" + "hp_testsecret123456"
	ghoFixture := "g" + "ho_testoauth123456"
	ghPatFixture := "github" + "_pat_1234567890"
	glPatFixture := "gl" + "pat-testtoken12345"
	xoxbFixture := "xo" + "xb-testslacktoken"
	synFixture := "s" + "yn_mcp_secretvalue"
	pemFixture := "-----B" + "EGIN PRIVATE KEY-----"
	bearerFixture := "Bea" + "rer eyjfixturetoken"

	cases := []struct {
		name      string
		mutate    func(*DNSPlanRequest)
		violation string
		forbidden string
	}{
		{name: "invalid action", mutate: func(r *DNSPlanRequest) { r.Action = "patch" }, violation: "invalid_action"},
		{name: "invalid record_id", mutate: func(r *DNSPlanRequest) { r.RecordID = "../bad" }, violation: "invalid_record_id"},
		{name: "invalid zone", mutate: func(r *DNSPlanRequest) { r.Zone = "not-a-fqdn" }, violation: "invalid_zone"},
		{name: "wildcard name", mutate: func(r *DNSPlanRequest) { r.Name = "*.example.test" }, violation: "wildcard_dns_forbidden"},
		{name: "outside zone suffix trick", mutate: func(r *DNSPlanRequest) { r.Name = "evil-example.test" }, violation: "name_outside_zone"},
		{name: "outside zone other domain", mutate: func(r *DNSPlanRequest) { r.Name = "api.other.test" }, violation: "name_outside_zone"},
		{name: "invalid relative label", mutate: func(r *DNSPlanRequest) { r.Name = "-bad" }, violation: "invalid_name"},
		{name: "invalid record_type", mutate: func(r *DNSPlanRequest) { r.RecordType = "MX" }, violation: "invalid_record_type"},
		{name: "A unspecified", mutate: func(r *DNSPlanRequest) { r.Value = "0.0.0.0" }, violation: "invalid_value"},
		{name: "A broadcast", mutate: func(r *DNSPlanRequest) { r.Value = "255.255.255.255" }, violation: "invalid_value"},
		{name: "A multicast", mutate: func(r *DNSPlanRequest) { r.Value = "224.0.0.1" }, violation: "invalid_value"},
		{name: "A link-local", mutate: func(r *DNSPlanRequest) { r.Value = "169.254.169.254" }, violation: "invalid_value"},
		{name: "A rejects v6", mutate: func(r *DNSPlanRequest) { r.Value = "2001:db8::1" }, violation: "invalid_value"},
		{name: "AAAA link-local", mutate: func(r *DNSPlanRequest) { r.RecordType = "AAAA"; r.Value = "fe80::1" }, violation: "invalid_value"},
		{name: "AAAA zoned", mutate: func(r *DNSPlanRequest) { r.RecordType = "AAAA"; r.Value = "2001:db8::1%eth0" }, violation: "invalid_value"},
		{name: "AAAA v4-mapped", mutate: func(r *DNSPlanRequest) { r.RecordType = "AAAA"; r.Value = "::ffff:198.51.100.1" }, violation: "invalid_value"},
		{name: "CNAME at apex", mutate: func(r *DNSPlanRequest) { r.Name = "@"; r.RecordType = "CNAME"; r.Value = "target.example.test" }, violation: "cname_at_apex_forbidden"},
		{name: "CNAME self-reference", mutate: func(r *DNSPlanRequest) { r.Name = "api"; r.RecordType = "CNAME"; r.Value = "api.example.test" }, violation: "cname_self_reference"},
		{name: "CNAME invalid target", mutate: func(r *DNSPlanRequest) { r.RecordType = "CNAME"; r.Value = "198.51.100.10" }, violation: "invalid_value"},
		{name: "TXT empty", mutate: func(r *DNSPlanRequest) { r.RecordType = "TXT"; r.Value = "" }, violation: "invalid_value"},
		{name: "TXT control char", mutate: func(r *DNSPlanRequest) { r.RecordType = "TXT"; r.Value = "ok\r\nInjected" }, violation: "invalid_value"},
		{name: "TXT over 255 bytes", mutate: func(r *DNSPlanRequest) { r.RecordType = "TXT"; r.Value = strings.Repeat("a", 256) }, violation: "invalid_value"},
		{name: "TXT sk pattern", mutate: func(r *DNSPlanRequest) { r.RecordType = "TXT"; r.Value = skFixture }, violation: "txt_secret_forbidden", forbidden: skFixture},
		{name: "TXT ghp pattern", mutate: func(r *DNSPlanRequest) { r.RecordType = "TXT"; r.Value = ghpFixture }, violation: "txt_secret_forbidden", forbidden: ghpFixture},
		{name: "TXT gho pattern", mutate: func(r *DNSPlanRequest) { r.RecordType = "TXT"; r.Value = ghoFixture }, violation: "txt_secret_forbidden", forbidden: ghoFixture},
		{name: "TXT github_pat pattern", mutate: func(r *DNSPlanRequest) { r.RecordType = "TXT"; r.Value = ghPatFixture }, violation: "txt_secret_forbidden", forbidden: ghPatFixture},
		{name: "TXT glpat pattern", mutate: func(r *DNSPlanRequest) { r.RecordType = "TXT"; r.Value = glPatFixture }, violation: "txt_secret_forbidden", forbidden: glPatFixture},
		{name: "TXT xoxb pattern", mutate: func(r *DNSPlanRequest) { r.RecordType = "TXT"; r.Value = xoxbFixture }, violation: "txt_secret_forbidden", forbidden: xoxbFixture},
		{name: "TXT syn pattern", mutate: func(r *DNSPlanRequest) { r.RecordType = "TXT"; r.Value = synFixture }, violation: "txt_secret_forbidden", forbidden: synFixture},
		{name: "TXT pem pattern", mutate: func(r *DNSPlanRequest) { r.RecordType = "TXT"; r.Value = pemFixture }, violation: "txt_secret_forbidden", forbidden: pemFixture},
		{name: "TXT password colon", mutate: func(r *DNSPlanRequest) { r.RecordType = "TXT"; r.Value = "password: shouldnotleak" }, violation: "txt_secret_forbidden", forbidden: "shouldnotleak"},
		{name: "TXT secret equals", mutate: func(r *DNSPlanRequest) { r.RecordType = "TXT"; r.Value = "secret=shouldnotleak" }, violation: "txt_secret_forbidden", forbidden: "shouldnotleak"},
		{name: "TXT token equals", mutate: func(r *DNSPlanRequest) { r.RecordType = "TXT"; r.Value = "token=shouldnotleak" }, violation: "txt_secret_forbidden", forbidden: "shouldnotleak"},
		{name: "TXT bearer header", mutate: func(r *DNSPlanRequest) { r.RecordType = "TXT"; r.Value = bearerFixture }, violation: "txt_secret_forbidden", forbidden: "eyjfixturetoken"},
		{name: "TXT api_key assignment", mutate: func(r *DNSPlanRequest) { r.RecordType = "TXT"; r.Value = "api_key=shouldnotleak" }, violation: "txt_secret_forbidden", forbidden: "shouldnotleak"},
		{name: "proxied TXT forbidden", mutate: func(r *DNSPlanRequest) { r.RecordType = "TXT"; r.Value = "ok"; r.Proxied = true }, violation: "proxied_txt_forbidden"},
		{name: "ttl too low", mutate: func(r *DNSPlanRequest) { r.TTLSeconds = 30 }, violation: "invalid_ttl"},
		{name: "ttl too high", mutate: func(r *DNSPlanRequest) { r.TTLSeconds = 86401 }, violation: "invalid_ttl"},
		{
			name: "previous_record mismatch",
			mutate: func(r *DNSPlanRequest) {
				r.PreviousRecord = &NormalizedDNSRecord{RecordID: "other", ProjectID: r.ProjectID, Value: "do-not-echo"}
			},
			violation: "previous_record_mismatch",
			forbidden: "do-not-echo",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			req := baseDNSReq()
			tc.mutate(&req)
			resp := PlanDNS(req)
			if !resp.OK || resp.Valid {
				t.Fatalf("expected ok=true valid=false, got %+v", resp)
			}
			if !slices.Contains(resp.Violations, tc.violation) {
				t.Fatalf("violations = %v, want %q", resp.Violations, tc.violation)
			}
			if tc.violation == "invalid_action" && resp.Action != "" {
				t.Fatalf("invalid_action must not echo action, got %q", resp.Action)
			}
			if resp.NormalizedRecord != nil || resp.PlanSHA256 != "" {
				t.Fatalf("invalid DNS plan must omit normalized_record and plan_sha256: %+v", resp)
			}
			raw, _ := json.Marshal(resp)
			if tc.forbidden != "" && strings.Contains(string(raw), tc.forbidden) {
				t.Fatalf("invalid DNS response leaked forbidden value: %s", string(raw))
			}
			if strings.Contains(string(raw), `"previous_record":`) {
				t.Fatalf("response must never echo previous_record: %s", string(raw))
			}
		})
	}
}

func TestHandlePlanDNSHTTP(t *testing.T) {
	t.Parallel()

	eng, err := New(Config{})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	payload, _ := json.Marshal(baseDNSReq())
	req := httptest.NewRequest(http.MethodPost, "/v1/plan-dns", bytes.NewReader(payload))
	rec := httptest.NewRecorder()
	eng.Handler().ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	var resp DNSPlanResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if !resp.OK || !resp.Valid || resp.PlanSHA256 == "" {
		t.Fatalf("unexpected HTTP response: %+v", resp)
	}
}
