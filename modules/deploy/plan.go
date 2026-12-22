package deploy

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/SolidStateNetwork/Synapse/internal/probeguard"
)

const (
	defaultProbeMethod    = "GET"
	defaultExpectedStatus = 200
	defaultProbeTimeoutMS = 3000
	minProbeTimeoutMS     = 500
	maxProbeTimeoutMS     = 15000
	defaultSampleCount    = 1
	maxSampleCount        = 5
	maxExpectedBodyRunes  = 256
	maxMapEntries         = 64
	maxMapKeyRunes        = 128
	maxMapValueRunes      = 512
)

// CanaryProbeSpec configures the HTTP(S) canary verification stage.
type CanaryProbeSpec struct {
	URL                  string `json:"url"`
	Method               string `json:"method,omitempty"`
	ExpectedStatus       int    `json:"expected_status,omitempty"`
	ExpectedBodyContains string `json:"expected_body_contains,omitempty"`
	TimeoutMS            int    `json:"timeout_ms,omitempty"`
	MaxLatencyMS         int64  `json:"max_latency_ms,omitempty"`
	SampleCount          int    `json:"sample_count,omitempty"`
}

// RolloutStage describes a single ordered stage in a rollout plan.
type RolloutStage struct {
	Name        string   `json:"name"`
	TargetNodes []string `json:"target_nodes"`
}

// PlanRolloutRequest is the JSON payload accepted by POST /v1/plan-rollout.
type PlanRolloutRequest struct {
	PipelineID      string            `json:"pipeline_id"`
	ReleaseID       string            `json:"release_id"`
	Environment     string            `json:"environment"`
	Strategy        string            `json:"strategy"`
	ArtifactRef     string            `json:"artifact_ref"`
	ArtifactSHA256  string            `json:"artifact_sha256"`
	TargetNodes     []string          `json:"target_nodes"`
	CanaryNodes     []string          `json:"canary_nodes,omitempty"`
	CanaryCount     int               `json:"canary_count,omitempty"`
	CanaryProbe     CanaryProbeSpec   `json:"canary_probe"`
	PreviousRelease *ReleaseBaseline  `json:"previous_release,omitempty"`
	AllowSameDigest bool              `json:"allow_same_digest,omitempty"`
	Metadata        map[string]string `json:"metadata,omitempty"`
	Labels          map[string]string `json:"labels,omitempty"`
}

// PlanRolloutResponse is returned by POST /v1/plan-rollout.
type PlanRolloutResponse struct {
	OK                   bool              `json:"ok"`
	Valid                bool              `json:"valid"`
	PipelineID           string            `json:"pipeline_id"`
	ReleaseID            string            `json:"release_id"`
	Environment          string            `json:"environment"`
	Strategy             string            `json:"strategy"`
	CanaryNodes          []string          `json:"canary_nodes"`
	RemainingNodes       []string          `json:"remaining_nodes"`
	Stages               []RolloutStage    `json:"stages"`
	RequiresCheckpoint   bool              `json:"requires_checkpoint"`
	RequiredAutonomyTier string            `json:"required_autonomy_tier"`
	PlanSHA256           string            `json:"plan_sha256,omitempty"`
	Issues               []ValidationIssue `json:"issues"`
}

type canonicalPlanDigest struct {
	PipelineID      string            `json:"pipeline_id"`
	ReleaseID       string            `json:"release_id"`
	Environment     string            `json:"environment"`
	Strategy        string            `json:"strategy"`
	ArtifactRef     string            `json:"artifact_ref"`
	ArtifactSHA256  string            `json:"artifact_sha256"`
	TargetNodes     []string          `json:"target_nodes"`
	CanaryNodes     []string          `json:"canary_nodes"`
	RemainingNodes  []string          `json:"remaining_nodes"`
	Stages          []RolloutStage    `json:"stages"`
	CanaryProbe     CanaryProbeSpec   `json:"canary_probe"`
	PreviousRelease *ReleaseBaseline  `json:"previous_release,omitempty"`
	AllowSameDigest bool              `json:"allow_same_digest"`
	Metadata        map[string]string `json:"metadata"`
	Labels          map[string]string `json:"labels"`
	Tier            string            `json:"required_autonomy_tier"`
}

func (e *Engine) handlePlanRollout(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var req PlanRolloutRequest
	if status, msg, ok := decodeStrictJSON(w, r, MaxRequestBytes, &req); !ok {
		writeError(w, status, msg)
		return
	}
	writeJSON(w, http.StatusOK, PlanRollout(req))
}

// PlanRollout validates a rollout specification and computes a deterministic stage plan.
func PlanRollout(req PlanRolloutRequest) PlanRolloutResponse {
	resp := PlanRolloutResponse{
		OK:                   true,
		CanaryNodes:          []string{},
		RemainingNodes:       []string{},
		Stages:               []RolloutStage{},
		RequiresCheckpoint:   true,
		RequiredAutonomyTier: AutonomyTier3Supervised,
		Issues:               []ValidationIssue{},
	}
	addIssue := func(sev, code, field, msg string) {
		resp.Issues = append(resp.Issues, ValidationIssue{Severity: sev, Code: code, Field: field, Message: msg})
	}

	if isValidSlugID(req.PipelineID) {
		resp.PipelineID = req.PipelineID
	} else {
		addIssue("error", "invalid_pipeline_id", "pipeline_id", "pipeline_id must be a valid slug identifier")
	}
	if isValidSlugID(req.ReleaseID) {
		resp.ReleaseID = req.ReleaseID
	} else {
		addIssue("error", "invalid_release_id", "release_id", "release_id must be a valid slug identifier")
	}

	switch req.Environment {
	case "dev", "staging", "prod":
		resp.Environment = req.Environment
	default:
		addIssue("error", "invalid_environment", "environment", "environment must be dev, staging, or prod")
	}

	switch req.Strategy {
	case "canary", "rolling", "all_at_once":
		resp.Strategy = req.Strategy
	default:
		addIssue("error", "invalid_strategy", "strategy", "strategy must be canary, rolling, or all_at_once")
	}

	cleanArtifact, artCode := validateArtifactRef(req.ArtifactRef)
	if artCode != "" {
		addIssue("error", artCode, "artifact_ref", "artifact_ref is invalid or uses a floating latest tag")
	}
	if !sha256HexPattern.MatchString(req.ArtifactSHA256) {
		addIssue("error", "invalid_artifact_sha256", "artifact_sha256", "artifact_sha256 must be 64 lowercase hex characters")
	}

	targetNodes, targetSet := validateTargetNodes(req.TargetNodes, addIssue)
	canaryNodes, remainingNodes := validateCanarySelection(req.Strategy, targetNodes, targetSet, req.CanaryNodes, req.CanaryCount, addIssue)
	normProbe := validateCanaryProbe(req.CanaryProbe, addIssue)
	normPrev := validatePreviousRelease(req.PreviousRelease, req.ArtifactSHA256, req.AllowSameDigest, addIssue)
	cleanMeta := validateCleanMap("metadata", "too_many_metadata_entries", "invalid_metadata_value", req.Metadata, addIssue)
	cleanLabels := validateCleanMap("labels", "too_many_label_entries", "invalid_label_value", req.Labels, addIssue)

	hasErr := false
	for _, iss := range resp.Issues {
		if iss.Severity == "error" {
			hasErr = true
			break
		}
	}
	if hasErr {
		return resp
	}

	resp.Valid = true
	resp.CanaryNodes = canaryNodes
	resp.RemainingNodes = remainingNodes
	isSingleNonProdStaged := (resp.Environment == "dev" || resp.Environment == "staging") &&
		len(targetNodes) == 1 &&
		(resp.Strategy == "canary" || resp.Strategy == "rolling")
	if isSingleNonProdStaged {
		resp.RequiredAutonomyTier = AutonomyTier2WorkspaceJail
	}
	resp.Stages = []RolloutStage{
		{Name: "preflight_checkpoint", TargetNodes: slices.Clone(targetNodes)},
		{Name: "canary_deploy", TargetNodes: slices.Clone(canaryNodes)},
		{Name: "canary_probe", TargetNodes: slices.Clone(canaryNodes)},
		{Name: "fleet_promote", TargetNodes: slices.Clone(remainingNodes)},
	}

	digestPayload := canonicalPlanDigest{
		PipelineID:      resp.PipelineID,
		ReleaseID:       resp.ReleaseID,
		Environment:     resp.Environment,
		Strategy:        resp.Strategy,
		ArtifactRef:     cleanArtifact,
		ArtifactSHA256:  req.ArtifactSHA256,
		TargetNodes:     targetNodes,
		CanaryNodes:     canaryNodes,
		RemainingNodes:  remainingNodes,
		Stages:          resp.Stages,
		CanaryProbe:     normProbe,
		PreviousRelease: normPrev,
		AllowSameDigest: req.AllowSameDigest,
		Metadata:        cleanMeta,
		Labels:          cleanLabels,
		Tier:            resp.RequiredAutonomyTier,
	}
	raw, _ := json.Marshal(digestPayload)
	sum := sha256.Sum256(raw)
	resp.PlanSHA256 = hex.EncodeToString(sum[:])
	return resp
}

func validateTargetNodes(nodes []string, addIssue func(string, string, string, string)) ([]string, map[string]bool) {
	if len(nodes) == 0 {
		addIssue("error", "empty_target_nodes", "target_nodes", "target_nodes must contain at least one node")
		return []string{}, map[string]bool{}
	}
	if len(nodes) > MaxPipelineNodes {
		addIssue("error", "too_many_target_nodes", "target_nodes", "target_nodes exceeds maximum pipeline node count")
		return []string{}, map[string]bool{}
	}
	seen := make(map[string]bool, len(nodes))
	out := make([]string, 0, len(nodes))
	for _, n := range nodes {
		if !isValidSlugID(n) {
			addIssue("error", "invalid_target_node", "target_nodes", "target node must be a valid slug identifier")
			continue
		}
		if seen[n] {
			addIssue("error", "duplicate_target_node", "target_nodes", "target_nodes must not contain duplicates")
			continue
		}
		seen[n] = true
		out = append(out, n)
	}
	return out, seen
}

func validateCanarySelection(
	strategy string,
	targetNodes []string,
	targetSet map[string]bool,
	explicitCanary []string,
	canaryCount int,
	addIssue func(string, string, string, string),
) ([]string, []string) {
	if canaryCount < 0 {
		addIssue("error", "invalid_canary_count", "canary_count", "canary_count must not be negative")
		return []string{}, []string{}
	}
	if explicitCanary != nil && len(explicitCanary) == 0 && canaryCount == 0 {
		addIssue("error", "empty_canary_nodes", "canary_nodes", "canary_nodes must not be explicitly empty")
		return []string{}, []string{}
	}

	canary := []string{}
	switch {
	case len(explicitCanary) > 0:
		seen := make(map[string]bool, len(explicitCanary))
		for _, cn := range explicitCanary {
			if !isValidSlugID(cn) {
				addIssue("error", "invalid_canary_node", "canary_nodes", "canary node must be a valid slug identifier")
				continue
			}
			if seen[cn] {
				addIssue("error", "duplicate_canary_node", "canary_nodes", "canary_nodes must not contain duplicates")
				continue
			}
			if !targetSet[cn] {
				addIssue("error", "unknown_canary_node", "canary_nodes", "canary node must belong to target_nodes")
				continue
			}
			seen[cn] = true
			canary = append(canary, cn)
		}
		if canaryCount > 0 && canaryCount != len(explicitCanary) {
			addIssue("error", "canary_count_mismatch", "canary_count", "canary_count must match canary_nodes length")
		}
	case canaryCount > 0:
		if canaryCount > len(targetNodes) {
			addIssue("error", "invalid_canary_count", "canary_count", "canary_count exceeds target_nodes length")
			return []string{}, []string{}
		}
		canary = slices.Clone(targetNodes[:canaryCount])
	case len(targetNodes) > 0:
		if strategy == "all_at_once" {
			canary = slices.Clone(targetNodes)
		} else {
			canary = []string{targetNodes[0]}
		}
	}

	if strategy == "canary" && len(targetNodes) > 1 && len(canary) >= len(targetNodes) {
		addIssue("error", "canary_not_strict_subset", "canary_nodes", "canary_nodes must be a strict subset of target_nodes for multi-node canary strategy")
	}

	canarySet := make(map[string]bool, len(canary))
	for _, cn := range canary {
		canarySet[cn] = true
	}
	remaining := make([]string, 0, len(targetNodes))
	for _, tn := range targetNodes {
		if !canarySet[tn] {
			remaining = append(remaining, tn)
		}
	}
	return canary, remaining
}

func validateCanaryProbe(spec CanaryProbeSpec, addIssue func(string, string, string, string)) CanaryProbeSpec {
	out := spec
	if hasControlOrInvalidUTF8(spec.URL) || probeguard.ValidateTargetURL(spec.URL) != nil {
		addIssue("error", "invalid_probe_url", "canary_probe.url", "canary probe URL is invalid")
	}
	if out.Method == "" {
		out.Method = defaultProbeMethod
	} else if out.Method != http.MethodGet && out.Method != http.MethodHead {
		addIssue("error", "invalid_probe_method", "canary_probe.method", "canary probe method must be GET or HEAD")
	}
	if out.ExpectedStatus == 0 {
		out.ExpectedStatus = defaultExpectedStatus
	} else if out.ExpectedStatus < 100 || out.ExpectedStatus > 599 {
		addIssue("error", "invalid_probe_expected_status", "canary_probe.expected_status", "expected_status must be between 100 and 599")
	}
	if out.TimeoutMS == 0 {
		out.TimeoutMS = defaultProbeTimeoutMS
	} else if out.TimeoutMS < minProbeTimeoutMS || out.TimeoutMS > maxProbeTimeoutMS {
		addIssue("error", "invalid_probe_timeout_ms", "canary_probe.timeout_ms", "timeout_ms must be between 500 and 15000")
	}
	if out.MaxLatencyMS < 0 {
		addIssue("error", "invalid_probe_max_latency_ms", "canary_probe.max_latency_ms", "max_latency_ms must not be negative")
	}
	if out.SampleCount == 0 {
		out.SampleCount = defaultSampleCount
	} else if out.SampleCount < 1 || out.SampleCount > maxSampleCount {
		addIssue("error", "invalid_probe_sample_count", "canary_probe.sample_count", "sample_count must be between 1 and 5")
	}
	if out.ExpectedBodyContains != "" {
		if !utf8.ValidString(out.ExpectedBodyContains) || strings.ContainsRune(out.ExpectedBodyContains, 0) || utf8.RuneCountInString(out.ExpectedBodyContains) > maxExpectedBodyRunes {
			addIssue("error", "invalid_probe_expected_body", "canary_probe.expected_body_contains", "expected_body_contains is invalid or exceeds 256 runes")
		} else if containsHighConfidenceSecret(out.ExpectedBodyContains) {
			addIssue("error", "inline_secret_detected", "canary_probe.expected_body_contains", "inline secret material is forbidden")
		}
	}
	return out
}

func validatePreviousRelease(prev *ReleaseBaseline, currentSHA string, allowSame bool, addIssue func(string, string, string, string)) *ReleaseBaseline {
	if prev == nil {
		addIssue("warning", "no_rollback_baseline", "previous_release", "no previous_release baseline provided for automatic rollback")
		return nil
	}
	if !isValidSlugID(prev.ReleaseID) {
		addIssue("error", "invalid_previous_release_id", "previous_release.release_id", "previous release_id must be a valid slug identifier")
	}
	cleanRef, refCode := validateArtifactRef(prev.ArtifactRef)
	if refCode != "" {
		addIssue("error", "invalid_previous_artifact_ref", "previous_release.artifact_ref", "previous artifact_ref is invalid or uses a floating latest tag")
	}
	if !sha256HexPattern.MatchString(prev.ArtifactSHA256) {
		addIssue("error", "invalid_previous_artifact_sha256", "previous_release.artifact_sha256", "previous artifact_sha256 must be 64 lowercase hex characters")
	} else if sha256HexPattern.MatchString(currentSHA) && prev.ArtifactSHA256 == currentSHA && !allowSame {
		addIssue("error", "same_digest_noop", "previous_release.artifact_sha256", "artifact_sha256 matches previous_release unless allow_same_digest is true")
	}
	return &ReleaseBaseline{
		ReleaseID:      prev.ReleaseID,
		ArtifactRef:    cleanRef,
		ArtifactSHA256: prev.ArtifactSHA256,
	}
}

func validateCleanMap(field, tooManyCode, invalidValCode string, m map[string]string, addIssue func(string, string, string, string)) map[string]string {
	clean := map[string]string{}
	if len(m) > maxMapEntries {
		addIssue("error", tooManyCode, field, field+" exceeds maximum entry count")
		return clean
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		v := m[k]
		if k == "" || hasControlOrInvalidUTF8(k) || utf8.RuneCountInString(k) > maxMapKeyRunes {
			addIssue("error", invalidValCode, field, "invalid "+field+" key")
			continue
		}
		if containsHighConfidenceSecret(k) {
			addIssue("error", "inline_secret_detected", field, "inline secret material is forbidden in "+field)
			continue
		}
		safeField := field + "." + k
		if hasControlOrInvalidUTF8(v) || utf8.RuneCountInString(v) > maxMapValueRunes {
			addIssue("error", invalidValCode, safeField, "invalid "+field+" value")
			continue
		}
		if (isSecretLikeKey(k) && strings.TrimSpace(v) != "") || containsHighConfidenceSecret(v) {
			addIssue("error", "inline_secret_detected", safeField, "inline secret material is forbidden in "+field)
			continue
		}
		clean[k] = v
	}
	return clean
}
