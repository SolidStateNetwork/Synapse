package deploy

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func testSigningKey(ch byte) string {
	raw := make([]byte, 32)
	for i := range raw {
		raw[i] = ch
	}
	return base64.StdEncoding.EncodeToString(raw)
}

func TestSignAndVerifyTopologyDriftCanonical(t *testing.T) {
	t.Parallel()

	keyB64 := testSigningKey('S')
	bundleA := TopologyBundle{
		SchemaVersion: "synapse-topology/v1",
		ProjectID:     "erp-prod",
		Services: []TopologyService{
			{ServiceID: "api", Name: "API", Port: 8080, Protocol: "http"},
			{ServiceID: "web", Name: "Web", Port: 443, Protocol: "https"},
		},
		ActiveCartridges: []string{"zero-trust", "docker-first"},
		Routes: []TopologyRoute{
			{RouteID: "r-api", ServiceID: "api", Path: "/api"},
			{RouteID: "r-web", ServiceID: "web", Path: "/"},
		},
	}
	bundleB := TopologyBundle{
		SchemaVersion: "synapse-topology/v1",
		ProjectID:     "erp-prod",
		Services: []TopologyService{
			{ServiceID: "web", Name: "Web", Port: 443, Protocol: "https"},
			{ServiceID: "api", Name: "API", Port: 8080, Protocol: "http"},
		},
		ActiveCartridges: []string{"docker-first", "zero-trust"},
		Routes: []TopologyRoute{
			{RouteID: "r-web", ServiceID: "web", Path: "/"},
			{RouteID: "r-api", ServiceID: "api", Path: "/api"},
		},
	}

	signedA, err := SignTopologyBundle(bundleA, keyB64)
	if err != nil {
		t.Fatalf("SignTopologyBundle A: %v", err)
	}
	signedB, err := SignTopologyBundle(bundleB, keyB64)
	if err != nil {
		t.Fatalf("SignTopologyBundle B: %v", err)
	}
	if signedA.BundleSignature != signedB.BundleSignature || signedA.SignerFingerprint != signedB.SignerFingerprint {
		t.Fatalf("canonical signature mismatch: A=%+v B=%+v", signedA, signedB)
	}
	if !strings.HasPrefix(signedA.SignerFingerprint, "sha256:") || len(signedA.SignerFingerprint) != len("sha256:")+16 {
		t.Fatalf("unexpected fingerprint format: %q", signedA.SignerFingerprint)
	}

	resp, err := VerifyTopologyDrift(VerifyTopologyDriftRequest{
		SigningKeyB64: keyB64,
		DesiredBundle: signedA,
		CurrentServices: []TopologyService{
			{ServiceID: "api", Name: "API", Port: 9090, Protocol: "http"},     // update
			{ServiceID: "legacy", Name: "Legacy", Port: 80, Protocol: "http"}, // remove
		},
		CurrentCartridges: []string{"docker-first", "old-cartridge"},
		CurrentRoutes: []TopologyRoute{
			{RouteID: "r-api", ServiceID: "api", Path: "/v1"},
			{RouteID: "r-old", ServiceID: "legacy", Path: "/old"},
		},
	})
	if err != nil {
		t.Fatalf("VerifyTopologyDrift: %v", err)
	}
	if !resp.OK || !resp.SignatureValid || !resp.DriftDetected || resp.ErrorClass != "" {
		t.Fatalf("unexpected verify response: %+v", resp)
	}
	if resp.SignerFingerprint != signedA.SignerFingerprint {
		t.Fatalf("fingerprint = %q, want %q", resp.SignerFingerprint, signedA.SignerFingerprint)
	}
	if strings.Join(resp.ServicesToAdd, ",") != "web" ||
		strings.Join(resp.ServicesToUpdate, ",") != "api" ||
		strings.Join(resp.ServicesToRemove, ",") != "legacy" ||
		len(resp.ServicesUnchanged) != 0 {
		t.Fatalf("unexpected service drift: %+v", resp)
	}
	if strings.Join(resp.CartridgesToAdd, ",") != "zero-trust" ||
		strings.Join(resp.CartridgesToRemove, ",") != "old-cartridge" ||
		strings.Join(resp.RoutesToAdd, ",") != "r-web" ||
		strings.Join(resp.RoutesToUpdate, ",") != "r-api" ||
		strings.Join(resp.RoutesToRemove, ",") != "r-old" {
		t.Fatalf("unexpected cartridge/route drift: %+v", resp)
	}
	if resp.TotalChanges != 8 {
		t.Fatalf("TotalChanges = %d, want 8", resp.TotalChanges)
	}

	// Identical desired vs current yields zero drift.
	noDrift, err := VerifyTopologyDrift(VerifyTopologyDriftRequest{
		SigningKeyB64:     keyB64,
		DesiredBundle:     signedA,
		CurrentServices:   bundleA.Services,
		CurrentCartridges: bundleA.ActiveCartridges,
		CurrentRoutes:     bundleA.Routes,
	})
	if err != nil || !noDrift.SignatureValid || noDrift.DriftDetected || noDrift.TotalChanges != 0 || strings.Join(noDrift.ServicesUnchanged, ",") != "api,web" {
		t.Fatalf("unexpected no-drift response: %+v err=%v", noDrift, err)
	}
	raw, _ := json.Marshal(resp)
	if strings.Contains(string(raw), keyB64) {
		t.Fatalf("drift response leaked signing key")
	}
}

func TestVerifyTopologyDriftFailClosedAndValidation(t *testing.T) {
	t.Parallel()

	keyB64 := testSigningKey('K')
	wrongKeyB64 := testSigningKey('W')
	signed, err := SignTopologyBundle(TopologyBundle{
		ProjectID: "shop",
		Services:  []TopologyService{{ServiceID: "web", Name: "Web", Port: 443, Protocol: "https"}},
	}, keyB64)
	if err != nil {
		t.Fatalf("SignTopologyBundle: %v", err)
	}

	failCases := []struct {
		name   string
		keyB64 string
		mutate func(*TopologyBundle)
	}{
		{name: "tampered port", keyB64: keyB64, mutate: func(b *TopologyBundle) { b.Services[0].Port = 9999 }},
		{name: "tampered signature", keyB64: keyB64, mutate: func(b *TopologyBundle) { b.BundleSignature = validDigest("0") }},
		{name: "missing signature", keyB64: keyB64, mutate: func(b *TopologyBundle) { b.BundleSignature = "" }},
		{name: "uppercase signature", keyB64: keyB64, mutate: func(b *TopologyBundle) { b.BundleSignature = strings.ToUpper(b.BundleSignature) }},
		{name: "wrong signing key", keyB64: wrongKeyB64, mutate: func(*TopologyBundle) {}},
		{name: "mismatched fingerprint", keyB64: keyB64, mutate: func(b *TopologyBundle) { b.SignerFingerprint = "sha256:0000000000000000" }},
	}

	for _, tc := range failCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			b := signed
			b.Services = append([]TopologyService(nil), signed.Services...)
			tc.mutate(&b)
			resp, err := VerifyTopologyDrift(VerifyTopologyDriftRequest{
				SigningKeyB64:   tc.keyB64,
				DesiredBundle:   b,
				CurrentServices: []TopologyService{},
			})
			if err != nil {
				t.Fatalf("unexpected error for invalid signature case: %v", err)
			}
			if !resp.OK || resp.SignatureValid || resp.SignerFingerprint != "" || resp.ErrorClass != "invalid_signature" || resp.DriftDetected || resp.TotalChanges != 0 {
				t.Fatalf("expected fail-closed empty response, got %+v", resp)
			}
			if resp.ServicesToAdd == nil || len(resp.ServicesToAdd) != 0 || resp.ServicesToUpdate == nil || resp.ServicesToRemove == nil || resp.ServicesUnchanged == nil {
				t.Fatalf("expected non-nil empty diff slices, got %+v", resp)
			}
			raw, _ := json.Marshal(resp)
			if strings.Contains(string(raw), tc.keyB64) || strings.Contains(string(raw), "web") {
				t.Fatalf("fail-closed response leaked key or desired service: %s", string(raw))
			}
		})
	}

	tooMany := make([]TopologyService, MaxTopologyServices+1)
	for i := range tooMany {
		tooMany[i] = TopologyService{ServiceID: fmt.Sprintf("svc-%03d", i)}
	}
	synthToken := "gh" + "p_" + strings.Repeat("B", 24)
	badKey := base64.StdEncoding.EncodeToString([]byte("short-secret-key"))
	if _, err := SignTopologyBundle(TopologyBundle{ProjectID: "p"}, badKey); err == nil || strings.Contains(err.Error(), badKey) {
		t.Fatalf("expected short-key error without echo, got %v", err)
	}
	if _, err := VerifyTopologyDrift(VerifyTopologyDriftRequest{SigningKeyB64: "!!!", DesiredBundle: signed}); err == nil {
		t.Fatal("expected invalid base64 error")
	}
	if _, err := VerifyTopologyDrift(VerifyTopologyDriftRequest{
		SigningKeyB64: keyB64,
		DesiredBundle: TopologyBundle{SchemaVersion: "synapse-topology/v1", ProjectID: "p", Services: tooMany},
	}); err == nil {
		t.Fatal("expected too-many-services error")
	}
	if _, err := SignTopologyBundle(TopologyBundle{
		ProjectID: "p",
		Services:  []TopologyService{{ServiceID: "svc", Name: synthToken}},
	}, keyB64); err == nil || strings.Contains(err.Error(), synthToken) {
		t.Fatalf("expected inline secret error without echo, got %v", err)
	}
	if _, err := VerifyTopologyDrift(VerifyTopologyDriftRequest{
		SigningKeyB64: keyB64,
		DesiredBundle: TopologyBundle{SchemaVersion: "", ProjectID: "p"},
	}); err == nil {
		t.Fatal("expected missing schema_version error")
	}
}

func TestEvaluateRollbackDecisions(t *testing.T) {
	t.Parallel()

	tVal := true
	fVal := false
	prev := &ReleaseBaseline{
		ReleaseID:      "rel-1",
		ArtifactRef:    "ghcr.io/example/app:1.0.0",
		ArtifactSHA256: validDigest("b"),
	}

	cases := []struct {
		name       string
		req        EvaluateRollbackRequest
		wantDec    string
		wantEvent  string
		wantTarget string
	}{
		{
			name:      "healthy canary promotes",
			req:       EvaluateRollbackRequest{PipelineID: "app", ReleaseID: "rel-2", CanaryPassed: true},
			wantDec:   "promote",
			wantEvent: "deploy.canary.passed",
		},
		{
			name:       "failed canary defaults auto_rollback true",
			req:        EvaluateRollbackRequest{PipelineID: "app", ReleaseID: "rel-2", CanaryPassed: false, StageErrorClass: ProbeErrUnexpectedStatus, PreviousRelease: prev},
			wantDec:    "rollback",
			wantEvent:  "deploy.rolled_back",
			wantTarget: "rel-1",
		},
		{
			name:       "stage error overrides canary_passed true",
			req:        EvaluateRollbackRequest{PipelineID: "app", ReleaseID: "rel-2", CanaryPassed: true, StageErrorClass: "timeout", AutoRollback: &tVal, PreviousRelease: prev},
			wantDec:    "rollback",
			wantEvent:  "deploy.rolled_back",
			wantTarget: "rel-1",
		},
		{
			name:      "auto_rollback false fails without rollback",
			req:       EvaluateRollbackRequest{PipelineID: "app", ReleaseID: "rel-2", CanaryPassed: false, AutoRollback: &fVal, PreviousRelease: prev},
			wantDec:   "fail_no_rollback",
			wantEvent: "deploy.failed",
		},
		{
			name:      "missing previous release fails without rollback",
			req:       EvaluateRollbackRequest{PipelineID: "app", ReleaseID: "rel-2", CanaryPassed: false},
			wantDec:   "fail_no_rollback",
			wantEvent: "deploy.failed",
		},
		{
			name:      "invalid previous release fails without rollback",
			req:       EvaluateRollbackRequest{PipelineID: "app", ReleaseID: "rel-2", CanaryPassed: false, PreviousRelease: &ReleaseBaseline{ReleaseID: "rel-2", ArtifactRef: "app:latest", ArtifactSHA256: "bad"}},
			wantDec:   "fail_no_rollback",
			wantEvent: "deploy.failed",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			resp, err := EvaluateRollback(tc.req)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if !resp.OK || resp.Decision != tc.wantDec || resp.EmitEvent != tc.wantEvent || resp.TargetReleaseID != tc.wantTarget {
				t.Fatalf("got %+v, want decision=%q event=%q target=%q", resp, tc.wantDec, tc.wantEvent, tc.wantTarget)
			}
		})
	}

	for _, bad := range []EvaluateRollbackRequest{
		{PipelineID: "../bad", ReleaseID: "r1"},
		{PipelineID: "app", ReleaseID: ""},
		{PipelineID: "app", ReleaseID: "r1", StageErrorClass: "INVALID-CLASS"},
	} {
		if _, err := EvaluateRollback(bad); err == nil {
			t.Fatalf("expected error for %+v", bad)
		}
	}
}
