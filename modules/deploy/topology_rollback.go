package deploy

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"sort"
	"strings"
)

const (
	defaultTopologySchema = "synapse-topology/v1"
	minSigningKeyBytes    = 32
)

var errorClassPattern = regexp.MustCompile(`^[a-z][a-z0-9_]{1,63}$`)

// TopologyService describes a registered service entry inside a signed topology bundle.
type TopologyService struct {
	ServiceID string `json:"service_id"`
	Name      string `json:"name,omitempty"`
	Port      int    `json:"port,omitempty"`
	Protocol  string `json:"protocol,omitempty"`
}

// TopologyRoute describes an edge routing entry inside a signed topology bundle.
type TopologyRoute struct {
	RouteID   string `json:"route_id"`
	ServiceID string `json:"service_id"`
	Path      string `json:"path"`
}

// TopologyBundle represents a signed declarative topology bundle.
type TopologyBundle struct {
	SchemaVersion     string            `json:"schema_version"`
	ProjectID         string            `json:"project_id"`
	Services          []TopologyService `json:"services"`
	ActiveCartridges  []string          `json:"active_cartridges"`
	Routes            []TopologyRoute   `json:"routes"`
	SignerFingerprint string            `json:"signer_fingerprint,omitempty"`
	BundleSignature   string            `json:"bundle_signature,omitempty"`
}

// VerifyTopologyDriftRequest is the JSON payload accepted by POST /v1/verify-topology-drift.
type VerifyTopologyDriftRequest struct {
	SigningKeyB64     string            `json:"signing_key_b64"`
	DesiredBundle     TopologyBundle    `json:"desired_bundle"`
	CurrentServices   []TopologyService `json:"current_services"`
	CurrentCartridges []string          `json:"current_cartridges,omitempty"`
	CurrentRoutes     []TopologyRoute   `json:"current_routes,omitempty"`
}

// VerifyTopologyDriftResponse is the fail-closed result returned by POST /v1/verify-topology-drift.
type VerifyTopologyDriftResponse struct {
	OK                 bool     `json:"ok"`
	SignatureValid     bool     `json:"signature_valid"`
	SignerFingerprint  string   `json:"signer_fingerprint,omitempty"`
	ErrorClass         string   `json:"error_class,omitempty"`
	DriftDetected      bool     `json:"drift_detected"`
	ServicesToAdd      []string `json:"services_to_add"`
	ServicesToUpdate   []string `json:"services_to_update"`
	ServicesToRemove   []string `json:"services_to_remove"`
	ServicesUnchanged  []string `json:"services_unchanged"`
	CartridgesToAdd    []string `json:"cartridges_to_add"`
	CartridgesToRemove []string `json:"cartridges_to_remove"`
	RoutesToAdd        []string `json:"routes_to_add"`
	RoutesToUpdate     []string `json:"routes_to_update"`
	RoutesToRemove     []string `json:"routes_to_remove"`
	TotalChanges       int      `json:"total_changes"`
}

// EvaluateRollbackRequest is the JSON payload accepted by POST /v1/evaluate-rollback.
type EvaluateRollbackRequest struct {
	PipelineID      string           `json:"pipeline_id"`
	ReleaseID       string           `json:"release_id"`
	CanaryPassed    bool             `json:"canary_passed"`
	StageErrorClass string           `json:"stage_error_class,omitempty"`
	AutoRollback    *bool            `json:"auto_rollback,omitempty"`
	PreviousRelease *ReleaseBaseline `json:"previous_release,omitempty"`
}

// EvaluateRollbackResponse is returned by POST /v1/evaluate-rollback.
type EvaluateRollbackResponse struct {
	OK                   bool   `json:"ok"`
	PipelineID           string `json:"pipeline_id"`
	ReleaseID            string `json:"release_id"`
	Decision             string `json:"decision"`
	EmitEvent            string `json:"emit_event"`
	Reason               string `json:"reason"`
	TargetReleaseID      string `json:"target_release_id,omitempty"`
	TargetArtifactRef    string `json:"target_artifact_ref,omitempty"`
	TargetArtifactSHA256 string `json:"target_artifact_sha256,omitempty"`
}

type canonicalTopologyPayload struct {
	SchemaVersion    string            `json:"schema_version"`
	ProjectID        string            `json:"project_id"`
	Services         []TopologyService `json:"services"`
	ActiveCartridges []string          `json:"active_cartridges"`
	Routes           []TopologyRoute   `json:"routes"`
}

func (e *Engine) handleVerifyTopologyDrift(w http.ResponseWriter, r *http.Request) {
	handlePostJSON(w, r, VerifyTopologyDrift)
}

func (e *Engine) handleEvaluateRollback(w http.ResponseWriter, r *http.Request) {
	handlePostJSON(w, r, EvaluateRollback)
}

func handlePostJSON[Req, Resp any](w http.ResponseWriter, r *http.Request, fn func(Req) (Resp, error)) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var req Req
	if status, msg, ok := decodeStrictJSON(w, r, MaxRequestBytes, &req); !ok {
		writeError(w, status, msg)
		return
	}
	resp, err := fn(req)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

// SignTopologyBundle signs bundle using HMAC-SHA256 over canonical JSON.
func SignTopologyBundle(bundle TopologyBundle, signingKeyB64 string) (TopologyBundle, error) {
	key, err := decodeSigningKey(signingKeyB64)
	if err != nil {
		return TopologyBundle{}, err
	}
	defer clear(key)
	if strings.TrimSpace(bundle.SchemaVersion) == "" {
		bundle.SchemaVersion = defaultTopologySchema
	}
	canon, err := canonicalizeTopologyBundle(bundle)
	if err != nil {
		return TopologyBundle{}, err
	}
	macBytes := computeTopologyMAC(key, canon)
	defer clear(macBytes)
	return TopologyBundle{
		SchemaVersion:     canon.SchemaVersion,
		ProjectID:         canon.ProjectID,
		Services:          canon.Services,
		ActiveCartridges:  canon.ActiveCartridges,
		Routes:            canon.Routes,
		SignerFingerprint: computeSignerFingerprint(key),
		BundleSignature:   hex.EncodeToString(macBytes),
	}, nil
}

// VerifyTopologyDrift verifies HMAC-SHA256 authenticity and computes desired-vs-current drift.
// Invalid signatures fail closed without leaking desired topology drift or signer fingerprints.
func VerifyTopologyDrift(req VerifyTopologyDriftRequest) (VerifyTopologyDriftResponse, error) {
	key, err := decodeSigningKey(req.SigningKeyB64)
	if err != nil {
		return VerifyTopologyDriftResponse{}, err
	}
	defer clear(key)
	if strings.TrimSpace(req.DesiredBundle.SchemaVersion) == "" {
		return VerifyTopologyDriftResponse{}, errors.New("missing schema_version")
	}
	desired, err := canonicalizeTopologyBundle(req.DesiredBundle)
	if err != nil {
		return VerifyTopologyDriftResponse{}, err
	}
	curServices, err := canonicalizeServices(req.CurrentServices)
	if err != nil {
		return VerifyTopologyDriftResponse{}, err
	}
	curCartridges, err := canonicalizeCartridges(req.CurrentCartridges)
	if err != nil {
		return VerifyTopologyDriftResponse{}, err
	}
	curRoutes, err := canonicalizeRoutes(req.CurrentRoutes)
	if err != nil {
		return VerifyTopologyDriftResponse{}, err
	}
	if !sha256HexPattern.MatchString(req.DesiredBundle.BundleSignature) {
		return newDriftResponse(false, "", "invalid_signature"), nil
	}
	candMAC, decErr := hex.DecodeString(req.DesiredBundle.BundleSignature)
	if decErr != nil {
		return newDriftResponse(false, "", "invalid_signature"), nil
	}
	expectedMAC := computeTopologyMAC(key, desired)
	defer clear(expectedMAC)
	signerFP := computeSignerFingerprint(key)
	fpOK := req.DesiredBundle.SignerFingerprint == "" ||
		subtle.ConstantTimeCompare([]byte(req.DesiredBundle.SignerFingerprint), []byte(signerFP)) == 1
	if subtle.ConstantTimeCompare(candMAC, expectedMAC) != 1 || !fpOK {
		return newDriftResponse(false, "", "invalid_signature"), nil
	}

	resp := newDriftResponse(true, signerFP, "")
	diffTopologyServices(desired.Services, curServices, &resp)
	diffTopologyCartridges(desired.ActiveCartridges, curCartridges, &resp)
	diffTopologyRoutes(desired.Routes, curRoutes, &resp)
	resp.TotalChanges = len(resp.ServicesToAdd) + len(resp.ServicesToUpdate) + len(resp.ServicesToRemove) +
		len(resp.CartridgesToAdd) + len(resp.CartridgesToRemove) +
		len(resp.RoutesToAdd) + len(resp.RoutesToUpdate) + len(resp.RoutesToRemove)
	resp.DriftDetected = resp.TotalChanges > 0
	return resp, nil
}

// EvaluateRollback deterministically decides whether to promote, roll back, or fail without rollback.
func EvaluateRollback(req EvaluateRollbackRequest) (EvaluateRollbackResponse, error) {
	if !isValidSlugID(req.PipelineID) {
		return EvaluateRollbackResponse{}, errors.New("invalid pipeline_id")
	}
	if !isValidSlugID(req.ReleaseID) {
		return EvaluateRollbackResponse{}, errors.New("invalid release_id")
	}
	stageErr := strings.TrimSpace(req.StageErrorClass)
	if stageErr != "" && !errorClassPattern.MatchString(stageErr) {
		return EvaluateRollbackResponse{}, errors.New("invalid stage_error_class")
	}
	resp := EvaluateRollbackResponse{OK: true, PipelineID: req.PipelineID, ReleaseID: req.ReleaseID}
	if req.CanaryPassed && stageErr == "" {
		resp.Decision, resp.EmitEvent, resp.Reason = "promote", "deploy.canary.passed", "canary_healthy"
		return resp, nil
	}
	autoRollback := req.AutoRollback == nil || *req.AutoRollback
	if autoRollback && isUsableRollbackTarget(req.PreviousRelease, req.ReleaseID) {
		resp.Decision, resp.EmitEvent, resp.Reason = "rollback", "deploy.rolled_back", "auto_rollback_triggered"
		if stageErr != "" {
			resp.Reason = stageErr
		}
		resp.TargetReleaseID = req.PreviousRelease.ReleaseID
		resp.TargetArtifactRef = strings.TrimSpace(req.PreviousRelease.ArtifactRef)
		resp.TargetArtifactSHA256 = req.PreviousRelease.ArtifactSHA256
		return resp, nil
	}
	resp.Decision, resp.EmitEvent, resp.Reason = "fail_no_rollback", "deploy.failed", "no_valid_rollback_baseline"
	if !autoRollback {
		resp.Reason = "auto_rollback_disabled"
	}
	return resp, nil
}

func decodeSigningKey(rawB64 string) ([]byte, error) {
	if rawB64 == "" || hasControlOrInvalidUTF8(rawB64) {
		return nil, errors.New("invalid signing_key_b64")
	}
	key, err := base64.StdEncoding.DecodeString(strings.TrimSpace(rawB64))
	if err != nil {
		return nil, errors.New("invalid signing_key_b64")
	}
	if len(key) < minSigningKeyBytes {
		clear(key)
		return nil, errors.New("signing key must be at least 32 bytes")
	}
	return key, nil
}

func computeSignerFingerprint(key []byte) string {
	sum := sha256.Sum256(key)
	return "sha256:" + hex.EncodeToString(sum[:8])
}

func computeTopologyMAC(key []byte, canon canonicalTopologyPayload) []byte {
	raw, _ := json.Marshal(canon)
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write(raw)
	return mac.Sum(nil)
}

func newDriftResponse(sigValid bool, fp, errClass string) VerifyTopologyDriftResponse {
	return VerifyTopologyDriftResponse{
		OK: true, SignatureValid: sigValid, SignerFingerprint: fp, ErrorClass: errClass,
		ServicesToAdd: []string{}, ServicesToUpdate: []string{}, ServicesToRemove: []string{}, ServicesUnchanged: []string{},
		CartridgesToAdd: []string{}, CartridgesToRemove: []string{},
		RoutesToAdd: []string{}, RoutesToUpdate: []string{}, RoutesToRemove: []string{},
	}
}

func canonicalizeTopologyBundle(b TopologyBundle) (canonicalTopologyPayload, error) {
	if hasControlOrInvalidUTF8(b.SchemaVersion) || containsHighConfidenceSecret(b.SchemaVersion) {
		return canonicalTopologyPayload{}, errors.New("invalid schema_version")
	}
	if !isValidSlugID(b.ProjectID) {
		return canonicalTopologyPayload{}, errors.New("invalid project_id")
	}
	svcs, err := canonicalizeServices(b.Services)
	if err != nil {
		return canonicalTopologyPayload{}, err
	}
	carts, err := canonicalizeCartridges(b.ActiveCartridges)
	if err != nil {
		return canonicalTopologyPayload{}, err
	}
	routes, err := canonicalizeRoutes(b.Routes)
	if err != nil {
		return canonicalTopologyPayload{}, err
	}
	return canonicalTopologyPayload{SchemaVersion: strings.TrimSpace(b.SchemaVersion), ProjectID: b.ProjectID, Services: svcs, ActiveCartridges: carts, Routes: routes}, nil
}

func canonicalizeServices(in []TopologyService) ([]TopologyService, error) {
	if len(in) > MaxTopologyServices {
		return nil, errors.New("services exceeds maximum limit")
	}
	seen, out := make(map[string]bool, len(in)), make([]TopologyService, 0, len(in))
	for _, s := range in {
		if !isValidSlugID(s.ServiceID) || seen[s.ServiceID] || s.Port < 0 || s.Port > 65535 {
			return nil, errors.New("invalid or duplicate service")
		}
		if hasControlOrInvalidUTF8(s.Name) || hasControlOrInvalidUTF8(s.Protocol) ||
			containsHighConfidenceSecret(s.Name) || containsHighConfidenceSecret(s.Protocol) {
			return nil, errors.New("invalid service field")
		}
		seen[s.ServiceID], out = true, append(out, s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ServiceID < out[j].ServiceID })
	return out, nil
}

func canonicalizeCartridges(in []string) ([]string, error) {
	if len(in) > MaxTopologyServices {
		return nil, errors.New("active_cartridges exceeds maximum limit")
	}
	seen, out := make(map[string]bool, len(in)), make([]string, 0, len(in))
	for _, c := range in {
		if !isValidSlugID(c) || seen[c] {
			return nil, errors.New("invalid or duplicate cartridge")
		}
		seen[c], out = true, append(out, c)
	}
	sort.Strings(out)
	return out, nil
}

func canonicalizeRoutes(in []TopologyRoute) ([]TopologyRoute, error) {
	if len(in) > MaxTopologyServices {
		return nil, errors.New("routes exceeds maximum limit")
	}
	seen, out := make(map[string]bool, len(in)), make([]TopologyRoute, 0, len(in))
	for _, rt := range in {
		if !isValidSlugID(rt.RouteID) || !isValidSlugID(rt.ServiceID) || seen[rt.RouteID] ||
			hasControlOrInvalidUTF8(rt.Path) || containsHighConfidenceSecret(rt.Path) || !strings.HasPrefix(rt.Path, "/") {
			return nil, errors.New("invalid or duplicate route")
		}
		seen[rt.RouteID], out = true, append(out, rt)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].RouteID < out[j].RouteID })
	return out, nil
}

func diffTopologyServices(desired, current []TopologyService, resp *VerifyTopologyDriftResponse) {
	curMap, desMap := make(map[string]TopologyService, len(current)), make(map[string]bool, len(desired))
	for _, s := range current {
		curMap[s.ServiceID] = s
	}
	for _, s := range desired {
		desMap[s.ServiceID] = true
		if prev, exists := curMap[s.ServiceID]; !exists {
			resp.ServicesToAdd = append(resp.ServicesToAdd, s.ServiceID)
		} else if prev != s {
			resp.ServicesToUpdate = append(resp.ServicesToUpdate, s.ServiceID)
		} else {
			resp.ServicesUnchanged = append(resp.ServicesUnchanged, s.ServiceID)
		}
	}
	for _, s := range current {
		if !desMap[s.ServiceID] {
			resp.ServicesToRemove = append(resp.ServicesToRemove, s.ServiceID)
		}
	}
}

func diffTopologyCartridges(desired, current []string, resp *VerifyTopologyDriftResponse) {
	curSet, desSet := make(map[string]bool, len(current)), make(map[string]bool, len(desired))
	for _, c := range current {
		curSet[c] = true
	}
	for _, c := range desired {
		desSet[c] = true
		if !curSet[c] {
			resp.CartridgesToAdd = append(resp.CartridgesToAdd, c)
		}
	}
	for _, c := range current {
		if !desSet[c] {
			resp.CartridgesToRemove = append(resp.CartridgesToRemove, c)
		}
	}
}

func diffTopologyRoutes(desired, current []TopologyRoute, resp *VerifyTopologyDriftResponse) {
	curMap, desSet := make(map[string]TopologyRoute, len(current)), make(map[string]bool, len(desired))
	for _, rt := range current {
		curMap[rt.RouteID] = rt
	}
	for _, rt := range desired {
		desSet[rt.RouteID] = true
		if prev, exists := curMap[rt.RouteID]; !exists {
			resp.RoutesToAdd = append(resp.RoutesToAdd, rt.RouteID)
		} else if prev != rt {
			resp.RoutesToUpdate = append(resp.RoutesToUpdate, rt.RouteID)
		}
	}
	for _, rt := range current {
		if !desSet[rt.RouteID] {
			resp.RoutesToRemove = append(resp.RoutesToRemove, rt.RouteID)
		}
	}
}

func isUsableRollbackTarget(prev *ReleaseBaseline, currentReleaseID string) bool {
	if prev == nil || !isValidSlugID(prev.ReleaseID) || prev.ReleaseID == currentReleaseID {
		return false
	}
	_, code := validateArtifactRef(prev.ArtifactRef)
	return code == "" && sha256HexPattern.MatchString(prev.ArtifactSHA256)
}
