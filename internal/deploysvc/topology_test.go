package deploysvc_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/SolidStateNetwork/Synapse/internal/deploysvc"
)

func sampleTopologyBundle(projectID string) deploysvc.TopologyBundle {
	return deploysvc.TopologyBundle{
		ProjectID: projectID,
		Services: []deploysvc.TopologyService{
			{ServiceID: "svc-web", Name: "web", Port: 8080, Protocol: "http"},
			{ServiceID: "svc-api", Name: "api", Port: 9000, Protocol: "http"},
		},
		ActiveCartridges: []string{"zero-trust-networking", "docker-first"},
		Routes: []deploysvc.TopologyRoute{
			{RouteID: "rt-root", ServiceID: "svc-web", Path: "/"},
			{RouteID: "rt-api", ServiceID: "svc-api", Path: "/api"},
		},
	}
}

func TestSignAndVerifyTopologyDriftRealEngineAndKeyIsolation(t *testing.T) {
	ctx := context.Background()
	h := newTestHarness(t)

	rawKeyA, err := h.vault.DeriveSubkey(deploysvc.PurposeTopologyKeyPrefix + "proj-a")
	if err != nil {
		t.Fatal(err)
	}
	b64KeyA := base64.StdEncoding.EncodeToString(rawKeyA)
	rawHexA := string(rawKeyA)
	defer clear(rawKeyA)

	signed, err := h.svc.SignTopologyBundle(ctx, "proj-a", sampleTopologyBundle("proj-a"))
	if err != nil {
		t.Fatalf("SignTopologyBundle: %v", err)
	}
	if !strings.HasPrefix(signed.SignerFingerprint, "sha256:") || len(signed.BundleSignature) != 64 {
		t.Fatalf("unexpected signature metadata: fp=%q sig=%q", signed.SignerFingerprint, signed.BundleSignature)
	}
	// Canonical ordering check.
	if signed.Services[0].ServiceID != "svc-api" || signed.ActiveCartridges[0] != "docker-first" || signed.Routes[0].RouteID != "rt-api" {
		t.Fatalf("bundle was not canonicalized before signing: %+v", signed)
	}

	// Valid signature detects drift against current state.
	drift, err := h.svc.VerifyTopologyDrift(ctx, "proj-a", deploysvc.VerifyTopologyDriftInput{
		DesiredBundle: signed,
		CurrentServices: []deploysvc.TopologyService{
			{ServiceID: "svc-web", Name: "web", Port: 8080, Protocol: "http"},
		},
		CurrentCartridges: []string{"docker-first"},
		CurrentRoutes: []deploysvc.TopologyRoute{
			{RouteID: "rt-root", ServiceID: "svc-web", Path: "/"},
		},
	})
	if err != nil {
		t.Fatalf("VerifyTopologyDrift valid: %v", err)
	}
	if !drift.SignatureValid || !drift.DriftDetected || drift.SignerFingerprint != signed.SignerFingerprint || len(drift.ServicesToAdd) != 1 || drift.ServicesToAdd[0] != "svc-api" {
		t.Fatalf("unexpected drift result: %+v", drift)
	}

	// Cross-project verification must fail closed (different HKDF key).
	signedOtherProj := signed
	signedOtherProj.ProjectID = "proj-b"
	badResp, err := h.svc.VerifyTopologyDrift(ctx, "proj-b", deploysvc.VerifyTopologyDriftInput{
		DesiredBundle: signedOtherProj,
	})
	if !errors.Is(err, deploysvc.ErrTopologySignatureInvalid) {
		t.Fatalf("cross-project VerifyTopologyDrift = %v, want ErrTopologySignatureInvalid", err)
	}
	if badResp.SignatureValid || badResp.DriftDetected || badResp.SignerFingerprint != "" || len(badResp.ServicesToAdd) != 0 {
		t.Fatalf("invalid signature leaked drift or fingerprint: %+v", badResp)
	}

	// Tampered bundle fails closed without echoing drift or key material.
	tampered := signed
	tampered.Services = append([]deploysvc.TopologyService{}, signed.Services...)
	tampered.Services[0].Port = 9999
	tamperedResp, err := h.svc.VerifyTopologyDrift(ctx, "proj-a", deploysvc.VerifyTopologyDriftInput{
		DesiredBundle: tampered,
	})
	if !errors.Is(err, deploysvc.ErrTopologySignatureInvalid) {
		t.Fatalf("tampered VerifyTopologyDrift = %v, want ErrTopologySignatureInvalid", err)
	}
	rawJSON, _ := json.Marshal(tamperedResp)
	if strings.Contains(string(rawJSON), b64KeyA) || strings.Contains(string(rawJSON), rawHexA) || strings.Contains(string(rawJSON), "svc-api") {
		t.Fatalf("tampered drift response leaked sensitive data: %s", string(rawJSON))
	}

	// Offline module returns ErrModuleUnavailable before deriving subkeys.
	h.caller.status.Store("stopped")
	beforeCalls := h.subkeys.calls.Load()
	if _, err := h.svc.VerifyTopologyDrift(ctx, "proj-a", deploysvc.VerifyTopologyDriftInput{DesiredBundle: signed}); !errors.Is(err, deploysvc.ErrModuleUnavailable) {
		t.Fatalf("offline VerifyTopologyDrift = %v, want ErrModuleUnavailable", err)
	}
	if h.subkeys.calls.Load() != beforeCalls {
		t.Fatal("derived subkey while module was offline")
	}

	// Subkey failure / short key returns ErrSubkeyUnavailable.
	h.caller.status.Store("healthy")
	h.subkeys.short = true
	if _, err := h.svc.SignTopologyBundle(ctx, "proj-a", sampleTopologyBundle("proj-a")); !errors.Is(err, deploysvc.ErrSubkeyUnavailable) {
		t.Fatalf("short subkey SignTopologyBundle = %v, want ErrSubkeyUnavailable", err)
	}
	h.subkeys.short = false
	h.subkeys.err = errors.New("subkey error")
	if _, err := h.svc.VerifyTopologyDrift(ctx, "proj-a", deploysvc.VerifyTopologyDriftInput{DesiredBundle: signed}); !errors.Is(err, deploysvc.ErrSubkeyUnavailable) {
		t.Fatalf("error subkey VerifyTopologyDrift = %v, want ErrSubkeyUnavailable", err)
	}
	h.subkeys.err = nil

	// Validation errors fail closed before key derivation.
	if _, err := h.svc.SignTopologyBundle(ctx, "bad project!", sampleTopologyBundle("bad project!")); !errors.Is(err, deploysvc.ErrInvalidInput) {
		t.Fatalf("invalid project = %v, want ErrInvalidInput", err)
	}
	if _, err := h.svc.SignTopologyBundle(ctx, "proj-a", sampleTopologyBundle("proj-other")); !errors.Is(err, deploysvc.ErrInvalidInput) {
		t.Fatalf("mismatched bundle project = %v, want ErrInvalidInput", err)
	}
	badRoute := sampleTopologyBundle("proj-a")
	badRoute.Routes = []deploysvc.TopologyRoute{{RouteID: "rt-1", ServiceID: "svc-api", Path: "no-leading-slash"}}
	if _, err := h.svc.SignTopologyBundle(ctx, "proj-a", badRoute); !errors.Is(err, deploysvc.ErrInvalidInput) {
		t.Fatalf("invalid route path = %v, want ErrInvalidInput", err)
	}
	h.assertNoLeaksInDB(t, b64KeyA, rawHexA)
}
