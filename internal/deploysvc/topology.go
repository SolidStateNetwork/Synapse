package deploysvc

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"sort"
	"strings"
)

// VerifyTopologyDriftInput defines caller parameters for signed topology drift verification.
type VerifyTopologyDriftInput struct {
	DesiredBundle     TopologyBundle    `json:"desired_bundle"`
	CurrentServices   []TopologyService `json:"current_services"`
	CurrentCartridges []string          `json:"current_cartridges,omitempty"`
	CurrentRoutes     []TopologyRoute   `json:"current_routes,omitempty"`
}

type canonicalTopologyPayload struct {
	SchemaVersion    string            `json:"schema_version"`
	ProjectID        string            `json:"project_id"`
	Services         []TopologyService `json:"services"`
	ActiveCartridges []string          `json:"active_cartridges"`
	Routes           []TopologyRoute   `json:"routes"`
}

func (s *Service) deriveTopologyKey(projectID string) ([]byte, error) {
	if isNilInterface(s.subkeys) {
		return nil, ErrSubkeyUnavailable
	}
	key, err := s.subkeys.DeriveSubkey(PurposeTopologyKeyPrefix + projectID)
	if err != nil {
		return nil, ErrSubkeyUnavailable
	}
	if len(key) < TopologyKeyBytes {
		clear(key)
		return nil, ErrSubkeyUnavailable
	}
	return key, nil
}

func computeSignerFingerprint(key []byte) string {
	sum := sha256.Sum256(key)
	return "sha256:" + hex.EncodeToString(sum[:8])
}

func canonicalizeTopologyBundle(projectID string, b TopologyBundle) (canonicalTopologyPayload, error) {
	schema := strings.TrimSpace(b.SchemaVersion)
	if hasControl(b.SchemaVersion) || containsHighConfidenceSecret(b.SchemaVersion) {
		return canonicalTopologyPayload{}, ErrInvalidInput
	}
	if schema == "" {
		schema = DefaultTopologySchema
	}
	if b.ProjectID != "" && b.ProjectID != projectID {
		return canonicalTopologyPayload{}, ErrInvalidInput
	}
	svcs, err := canonicalizeTopologyServices(b.Services)
	if err != nil {
		return canonicalTopologyPayload{}, err
	}
	carts, err := canonicalizeTopologyCartridges(b.ActiveCartridges)
	if err != nil {
		return canonicalTopologyPayload{}, err
	}
	routes, err := canonicalizeTopologyRoutes(b.Routes)
	if err != nil {
		return canonicalTopologyPayload{}, err
	}
	return canonicalTopologyPayload{
		SchemaVersion:    schema,
		ProjectID:        projectID,
		Services:         svcs,
		ActiveCartridges: carts,
		Routes:           routes,
	}, nil
}

func canonicalizeTopologyServices(in []TopologyService) ([]TopologyService, error) {
	if len(in) > MaxTopologyServices {
		return nil, ErrInvalidInput
	}
	seen := make(map[string]bool, len(in))
	out := make([]TopologyService, 0, len(in))
	for _, svc := range in {
		if _, err := validateSlug(svc.ServiceID); err != nil || seen[svc.ServiceID] || svc.Port < 0 || svc.Port > 65535 {
			return nil, ErrInvalidInput
		}
		if hasControl(svc.Name) || hasControl(svc.Protocol) || containsHighConfidenceSecret(svc.Name) || containsHighConfidenceSecret(svc.Protocol) {
			return nil, ErrInvalidInput
		}
		seen[svc.ServiceID] = true
		out = append(out, svc)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ServiceID < out[j].ServiceID })
	return out, nil
}

func canonicalizeTopologyCartridges(in []string) ([]string, error) {
	if len(in) > MaxTopologyServices {
		return nil, ErrInvalidInput
	}
	seen := make(map[string]bool, len(in))
	out := make([]string, 0, len(in))
	for _, c := range in {
		if _, err := validateSlug(c); err != nil || seen[c] {
			return nil, ErrInvalidInput
		}
		seen[c] = true
		out = append(out, c)
	}
	sort.Strings(out)
	return out, nil
}

func canonicalizeTopologyRoutes(in []TopologyRoute) ([]TopologyRoute, error) {
	if len(in) > MaxTopologyServices {
		return nil, ErrInvalidInput
	}
	seen := make(map[string]bool, len(in))
	out := make([]TopologyRoute, 0, len(in))
	for _, rt := range in {
		if _, err := validateSlug(rt.RouteID); err != nil || seen[rt.RouteID] {
			return nil, ErrInvalidInput
		}
		if _, err := validateSlug(rt.ServiceID); err != nil {
			return nil, ErrInvalidInput
		}
		if hasControl(rt.Path) || containsHighConfidenceSecret(rt.Path) || !strings.HasPrefix(rt.Path, "/") {
			return nil, ErrInvalidInput
		}
		seen[rt.RouteID] = true
		out = append(out, rt)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].RouteID < out[j].RouteID })
	return out, nil
}

// SignTopologyBundle derives a per-project 32-byte HMAC key, clears it on return,
// and signs the canonical topology JSON using HMAC-SHA256.
func (s *Service) SignTopologyBundle(ctx context.Context, projectID string, bundle TopologyBundle) (TopologyBundle, error) {
	_ = ctx
	cleanProj, err := validateSlug(projectID)
	if err != nil {
		return TopologyBundle{}, err
	}
	canon, err := canonicalizeTopologyBundle(cleanProj, bundle)
	if err != nil {
		return TopologyBundle{}, err
	}
	rawKey, err := s.deriveTopologyKey(cleanProj)
	if err != nil {
		return TopologyBundle{}, err
	}
	defer clear(rawKey)

	raw, _ := json.Marshal(canon)
	mac := hmac.New(sha256.New, rawKey)
	_, _ = mac.Write(raw)
	macBytes := mac.Sum(nil)
	defer clear(macBytes)

	return TopologyBundle{
		SchemaVersion:     canon.SchemaVersion,
		ProjectID:         canon.ProjectID,
		Services:          canon.Services,
		ActiveCartridges:  canon.ActiveCartridges,
		Routes:            canon.Routes,
		SignerFingerprint: computeSignerFingerprint(rawKey),
		BundleSignature:   hex.EncodeToString(macBytes),
	}, nil
}

// VerifyTopologyDrift verifies HMAC-SHA256 authenticity via modules/deploy POST /v1/verify-topology-drift
// using a per-project derived subkey (cleared on return). Invalid signatures fail closed with zero
// drift data, zero signer fingerprint, and zero key material.
func (s *Service) VerifyTopologyDrift(ctx context.Context, projectID string, in VerifyTopologyDriftInput) (VerifyTopologyDriftResponse, error) {
	cleanProj, err := validateSlug(projectID)
	if err != nil {
		return VerifyTopologyDriftResponse{}, err
	}
	canon, err := canonicalizeTopologyBundle(cleanProj, in.DesiredBundle)
	if err != nil {
		return VerifyTopologyDriftResponse{}, err
	}
	curSvcs, err := canonicalizeTopologyServices(in.CurrentServices)
	if err != nil {
		return VerifyTopologyDriftResponse{}, err
	}
	curCarts, err := canonicalizeTopologyCartridges(in.CurrentCartridges)
	if err != nil {
		return VerifyTopologyDriftResponse{}, err
	}
	curRoutes, err := canonicalizeTopologyRoutes(in.CurrentRoutes)
	if err != nil {
		return VerifyTopologyDriftResponse{}, err
	}
	if !s.ModuleAvailable(ctx) {
		return VerifyTopologyDriftResponse{}, ErrModuleUnavailable
	}
	rawKey, err := s.deriveTopologyKey(cleanProj)
	if err != nil {
		return VerifyTopologyDriftResponse{}, err
	}
	defer clear(rawKey)

	b64Buf := make([]byte, base64.StdEncoding.EncodedLen(len(rawKey)))
	base64.StdEncoding.Encode(b64Buf, rawKey)
	defer clear(b64Buf)

	req := VerifyTopologyDriftRequest{
		SigningKeyB64: string(b64Buf),
		DesiredBundle: TopologyBundle{
			SchemaVersion:     canon.SchemaVersion,
			ProjectID:         canon.ProjectID,
			Services:          canon.Services,
			ActiveCartridges:  canon.ActiveCartridges,
			Routes:            canon.Routes,
			SignerFingerprint: in.DesiredBundle.SignerFingerprint,
			BundleSignature:   in.DesiredBundle.BundleSignature,
		},
		CurrentServices:   curSvcs,
		CurrentCartridges: curCarts,
		CurrentRoutes:     curRoutes,
	}
	var resp VerifyTopologyDriftResponse
	callErr := s.caller.CallJSONWithTimeout(ctx, ModuleName, http.MethodPost, EndpointVerifyTopologyDrift, req, &resp, s.callTimeout)
	req.SigningKeyB64 = ""
	if callErr != nil {
		return VerifyTopologyDriftResponse{}, ErrModuleUnavailable
	}
	if !resp.SignatureValid {
		return VerifyTopologyDriftResponse{}, ErrTopologySignatureInvalid
	}
	return resp, nil
}
