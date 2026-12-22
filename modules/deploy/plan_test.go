package deploy

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func validDigest(ch string) string {
	return strings.Repeat(ch, 64)
}

func validPlanRequest() PlanRolloutRequest {
	return PlanRolloutRequest{
		PipelineID:     "web-app",
		ReleaseID:      "rel-2026-12-22-02",
		Environment:    "prod",
		Strategy:       "canary",
		ArtifactRef:    "ghcr.io/example/webapp:1.4.2",
		ArtifactSHA256: validDigest("a"),
		TargetNodes:    []string{"node-1", "node-2", "node-3"},
		CanaryNodes:    []string{"node-1"},
		CanaryProbe: CanaryProbeSpec{
			URL:                  "https://app.example.test/healthz",
			Method:               "GET",
			ExpectedStatus:       200,
			ExpectedBodyContains: "ok",
			TimeoutMS:            3000,
			MaxLatencyMS:         500,
			SampleCount:          2,
		},
		PreviousRelease: &ReleaseBaseline{
			ReleaseID:      "rel-2026-12-22-01",
			ArtifactRef:    "ghcr.io/example/webapp:1.4.1",
			ArtifactSHA256: validDigest("b"),
		},
		Metadata: map[string]string{"owner": "platform"},
		Labels:   map[string]string{"tier": "web"},
	}
}

func hasIssueCode(issues []ValidationIssue, severity, code string) bool {
	for _, iss := range issues {
		if iss.Severity == severity && iss.Code == code {
			return true
		}
	}
	return false
}

func TestPlanRolloutAutonomyTiersAndStages(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name          string
		mutate        func(*PlanRolloutRequest)
		wantTier      string
		wantCanary    []string
		wantRemaining []string
		wantWarn      string
	}{
		{
			name: "prod multi-node canary requires tier 3",
			mutate: func(r *PlanRolloutRequest) {
			},
			wantTier:      AutonomyTier3Supervised,
			wantCanary:    []string{"node-1"},
			wantRemaining: []string{"node-2", "node-3"},
		},
		{
			name: "dev single-node canary uses tier 2",
			mutate: func(r *PlanRolloutRequest) {
				r.Environment = "dev"
				r.TargetNodes = []string{"dev-1"}
				r.CanaryNodes = nil
				r.CanaryCount = 0
			},
			wantTier:      AutonomyTier2WorkspaceJail,
			wantCanary:    []string{"dev-1"},
			wantRemaining: []string{},
		},
		{
			name: "staging single-node rolling uses tier 2",
			mutate: func(r *PlanRolloutRequest) {
				r.Environment = "staging"
				r.Strategy = "rolling"
				r.TargetNodes = []string{"stage-1"}
				r.CanaryNodes = []string{"stage-1"}
			},
			wantTier:      AutonomyTier2WorkspaceJail,
			wantCanary:    []string{"stage-1"},
			wantRemaining: []string{},
		},
		{
			name: "prod single-node canary requires tier 3",
			mutate: func(r *PlanRolloutRequest) {
				r.Environment = "prod"
				r.TargetNodes = []string{"prod-1"}
				r.CanaryNodes = []string{"prod-1"}
			},
			wantTier:      AutonomyTier3Supervised,
			wantCanary:    []string{"prod-1"},
			wantRemaining: []string{},
		},
		{
			name: "dev multi-node rolling requires tier 3",
			mutate: func(r *PlanRolloutRequest) {
				r.Environment = "dev"
				r.Strategy = "rolling"
				r.CanaryNodes = nil
				r.CanaryCount = 2
			},
			wantTier:      AutonomyTier3Supervised,
			wantCanary:    []string{"node-1", "node-2"},
			wantRemaining: []string{"node-3"},
		},
		{
			name: "dev single-node all_at_once requires tier 3",
			mutate: func(r *PlanRolloutRequest) {
				r.Environment = "dev"
				r.Strategy = "all_at_once"
				r.TargetNodes = []string{"dev-1"}
				r.CanaryNodes = nil
				r.CanaryCount = 0
			},
			wantTier:      AutonomyTier3Supervised,
			wantCanary:    []string{"dev-1"},
			wantRemaining: []string{},
		},
		{
			name: "missing previous_release emits warning but stays valid",
			mutate: func(r *PlanRolloutRequest) {
				r.PreviousRelease = nil
				r.CanaryProbe.Method = ""
				r.CanaryProbe.ExpectedStatus = 0
				r.CanaryProbe.TimeoutMS = 0
				r.CanaryProbe.SampleCount = 0
			},
			wantTier:      AutonomyTier3Supervised,
			wantCanary:    []string{"node-1"},
			wantRemaining: []string{"node-2", "node-3"},
			wantWarn:      "no_rollback_baseline",
		},
		{
			name: "same digest allowed when explicitly opted in",
			mutate: func(r *PlanRolloutRequest) {
				r.PreviousRelease.ArtifactSHA256 = r.ArtifactSHA256
				r.AllowSameDigest = true
				r.ArtifactRef = "ghcr.io/example/webapp@sha256:" + validDigest("a")
			},
			wantTier:      AutonomyTier3Supervised,
			wantCanary:    []string{"node-1"},
			wantRemaining: []string{"node-2", "node-3"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			req := validPlanRequest()
			tc.mutate(&req)
			resp := PlanRollout(req)
			if !resp.OK || !resp.Valid {
				t.Fatalf("expected valid plan, got %+v", resp)
			}
			if !resp.RequiresCheckpoint {
				t.Fatal("RequiresCheckpoint must always be true")
			}
			if resp.RequiredAutonomyTier != tc.wantTier {
				t.Fatalf("RequiredAutonomyTier = %q, want %q", resp.RequiredAutonomyTier, tc.wantTier)
			}
			if !sha256HexPattern.MatchString(resp.PlanSHA256) {
				t.Fatalf("PlanSHA256 invalid: %q", resp.PlanSHA256)
			}
			wantStages := []string{"preflight_checkpoint", "canary_deploy", "canary_probe", "fleet_promote"}
			if len(resp.Stages) != len(wantStages) {
				t.Fatalf("stage count = %d, want %d", len(resp.Stages), len(wantStages))
			}
			for i, name := range wantStages {
				if resp.Stages[i].Name != name {
					t.Fatalf("stage[%d].Name = %q, want %q", i, resp.Stages[i].Name, name)
				}
			}
			if strings.Join(resp.CanaryNodes, ",") != strings.Join(tc.wantCanary, ",") {
				t.Fatalf("CanaryNodes = %v, want %v", resp.CanaryNodes, tc.wantCanary)
			}
			if resp.RemainingNodes == nil || strings.Join(resp.RemainingNodes, ",") != strings.Join(tc.wantRemaining, ",") {
				t.Fatalf("RemainingNodes = %#v, want %v", resp.RemainingNodes, tc.wantRemaining)
			}
			if tc.wantWarn != "" && !hasIssueCode(resp.Issues, "warning", tc.wantWarn) {
				t.Fatalf("expected warning %q, got %+v", tc.wantWarn, resp.Issues)
			}
		})
	}
}

func TestPlanRolloutValidationErrorsAndSecretRedaction(t *testing.T) {
	t.Parallel()

	synthGh := "gh" + "p_" + strings.Repeat("A", 24)
	synthPem := "-----BE" + "GIN PRIVATE KEY-----"
	tooManyNodes := make([]string, MaxPipelineNodes+1)
	for i := range tooManyNodes {
		tooManyNodes[i] = fmt.Sprintf("node-%02d", i+1)
	}
	tooManyMeta := make(map[string]string, 65)
	for i := range 65 {
		tooManyMeta[fmt.Sprintf("k%02d", i)] = "v"
	}

	cases := []struct {
		name     string
		mutate   func(*PlanRolloutRequest)
		wantCode string
		noEcho   string
	}{
		{name: "invalid pipeline_id", mutate: func(r *PlanRolloutRequest) { r.PipelineID = "../bad" }, wantCode: "invalid_pipeline_id"},
		{name: "invalid release_id", mutate: func(r *PlanRolloutRequest) { r.ReleaseID = "" }, wantCode: "invalid_release_id"},
		{name: "invalid environment", mutate: func(r *PlanRolloutRequest) { r.Environment = "qa" }, wantCode: "invalid_environment"},
		{name: "invalid strategy", mutate: func(r *PlanRolloutRequest) { r.Strategy = "blue_green" }, wantCode: "invalid_strategy"},
		{name: "floating latest tag", mutate: func(r *PlanRolloutRequest) { r.ArtifactRef = "ghcr.io/example/webapp:latest" }, wantCode: "floating_latest_tag"},
		{name: "floating LATEST tag with digest", mutate: func(r *PlanRolloutRequest) {
			r.ArtifactRef = "ghcr.io/example/webapp:LATEST@sha256:" + validDigest("c")
		}, wantCode: "floating_latest_tag"},
		{name: "bare latest ref", mutate: func(r *PlanRolloutRequest) { r.ArtifactRef = "latest" }, wantCode: "floating_latest_tag"},
		{name: "artifact shell metachar", mutate: func(r *PlanRolloutRequest) { r.ArtifactRef = "ghcr.io/example/app:1.0;rm -rf /" }, wantCode: "invalid_artifact_ref", noEcho: "rm -rf"},
		{name: "artifact control char", mutate: func(r *PlanRolloutRequest) { r.ArtifactRef = "ghcr.io/example/app:1.0\n" }, wantCode: "invalid_artifact_ref"},
		{name: "artifact URL userinfo", mutate: func(r *PlanRolloutRequest) { r.ArtifactRef = "https://user:pass@registry.example.test/app.tgz" }, wantCode: "invalid_artifact_ref", noEcho: "user:pass"},
		{name: "artifact bad @ syntax", mutate: func(r *PlanRolloutRequest) { r.ArtifactRef = "user@ghcr.io/example/app:1.0" }, wantCode: "invalid_artifact_ref", noEcho: "user@"},
		{name: "artifact empty", mutate: func(r *PlanRolloutRequest) { r.ArtifactRef = "" }, wantCode: "invalid_artifact_ref"},
		{name: "artifact_sha256 uppercase rejected", mutate: func(r *PlanRolloutRequest) { r.ArtifactSHA256 = validDigest("A") }, wantCode: "invalid_artifact_sha256"},
		{name: "empty target_nodes", mutate: func(r *PlanRolloutRequest) { r.TargetNodes = nil }, wantCode: "empty_target_nodes"},
		{name: "too many target_nodes", mutate: func(r *PlanRolloutRequest) { r.TargetNodes = tooManyNodes }, wantCode: "too_many_target_nodes"},
		{name: "invalid target_node", mutate: func(r *PlanRolloutRequest) { r.TargetNodes = []string{" node-1"} }, wantCode: "invalid_target_node"},
		{name: "duplicate target_node", mutate: func(r *PlanRolloutRequest) { r.TargetNodes = []string{"node-1", "node-1"} }, wantCode: "duplicate_target_node"},
		{name: "explicit empty canary_nodes", mutate: func(r *PlanRolloutRequest) { r.CanaryNodes = []string{} }, wantCode: "empty_canary_nodes"},
		{name: "invalid canary_node", mutate: func(r *PlanRolloutRequest) { r.CanaryNodes = []string{"bad/node"} }, wantCode: "invalid_canary_node"},
		{name: "duplicate canary_node", mutate: func(r *PlanRolloutRequest) { r.CanaryNodes = []string{"node-1", "node-1"} }, wantCode: "duplicate_canary_node"},
		{name: "unknown canary_node", mutate: func(r *PlanRolloutRequest) { r.CanaryNodes = []string{"node-9"} }, wantCode: "unknown_canary_node"},
		{name: "canary_count mismatch", mutate: func(r *PlanRolloutRequest) { r.CanaryCount = 2 }, wantCode: "canary_count_mismatch"},
		{name: "canary_count negative", mutate: func(r *PlanRolloutRequest) { r.CanaryCount = -1 }, wantCode: "invalid_canary_count"},
		{name: "canary_count exceeds targets", mutate: func(r *PlanRolloutRequest) { r.CanaryNodes = nil; r.CanaryCount = 5 }, wantCode: "invalid_canary_count"},
		{name: "canary not strict subset", mutate: func(r *PlanRolloutRequest) { r.CanaryNodes = []string{"node-1", "node-2", "node-3"} }, wantCode: "canary_not_strict_subset"},
		{name: "invalid probe url", mutate: func(r *PlanRolloutRequest) { r.CanaryProbe.URL = "ftp://user:pw@host.example.test/x" }, wantCode: "invalid_probe_url", noEcho: "user:pw"},
		{name: "invalid probe method", mutate: func(r *PlanRolloutRequest) { r.CanaryProbe.Method = "POST" }, wantCode: "invalid_probe_method"},
		{name: "invalid expected_status", mutate: func(r *PlanRolloutRequest) { r.CanaryProbe.ExpectedStatus = 999 }, wantCode: "invalid_probe_expected_status"},
		{name: "invalid timeout_ms low", mutate: func(r *PlanRolloutRequest) { r.CanaryProbe.TimeoutMS = 100 }, wantCode: "invalid_probe_timeout_ms"},
		{name: "invalid timeout_ms high", mutate: func(r *PlanRolloutRequest) { r.CanaryProbe.TimeoutMS = 20000 }, wantCode: "invalid_probe_timeout_ms"},
		{name: "invalid max_latency_ms", mutate: func(r *PlanRolloutRequest) { r.CanaryProbe.MaxLatencyMS = -5 }, wantCode: "invalid_probe_max_latency_ms"},
		{name: "invalid sample_count", mutate: func(r *PlanRolloutRequest) { r.CanaryProbe.SampleCount = 6 }, wantCode: "invalid_probe_sample_count"},
		{name: "invalid expected_body_contains too long", mutate: func(r *PlanRolloutRequest) { r.CanaryProbe.ExpectedBodyContains = strings.Repeat("x", 257) }, wantCode: "invalid_probe_expected_body"},
		{name: "secret in expected_body_contains", mutate: func(r *PlanRolloutRequest) { r.CanaryProbe.ExpectedBodyContains = synthGh }, wantCode: "inline_secret_detected", noEcho: synthGh},
		{name: "same digest noop", mutate: func(r *PlanRolloutRequest) { r.PreviousRelease.ArtifactSHA256 = r.ArtifactSHA256 }, wantCode: "same_digest_noop"},
		{name: "invalid previous release_id", mutate: func(r *PlanRolloutRequest) { r.PreviousRelease.ReleaseID = "../prev" }, wantCode: "invalid_previous_release_id"},
		{name: "invalid previous artifact_ref", mutate: func(r *PlanRolloutRequest) { r.PreviousRelease.ArtifactRef = "app:latest" }, wantCode: "invalid_previous_artifact_ref"},
		{name: "invalid previous artifact_sha256", mutate: func(r *PlanRolloutRequest) { r.PreviousRelease.ArtifactSHA256 = "bad" }, wantCode: "invalid_previous_artifact_sha256"},
		{name: "too many metadata entries", mutate: func(r *PlanRolloutRequest) { r.Metadata = tooManyMeta }, wantCode: "too_many_metadata_entries"},
		{name: "inline secret key in metadata", mutate: func(r *PlanRolloutRequest) { r.Metadata = map[string]string{"DB_PASSWORD": "never-echo-this-value"} }, wantCode: "inline_secret_detected", noEcho: "never-echo-this-value"},
		{name: "inline secret token in labels", mutate: func(r *PlanRolloutRequest) { r.Labels = map[string]string{"note": synthPem} }, wantCode: "inline_secret_detected", noEcho: synthPem},
		{name: "secret pattern in metadata key", mutate: func(r *PlanRolloutRequest) { r.Metadata = map[string]string{synthGh: "val"} }, wantCode: "inline_secret_detected", noEcho: synthGh},
		{name: "control char in metadata value", mutate: func(r *PlanRolloutRequest) { r.Metadata = map[string]string{"note": "a\nb"} }, wantCode: "invalid_metadata_value"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			req := validPlanRequest()
			tc.mutate(&req)
			resp := PlanRollout(req)
			if !resp.OK || resp.Valid {
				t.Fatalf("expected invalid plan, got %+v", resp)
			}
			if !resp.RequiresCheckpoint {
				t.Fatal("RequiresCheckpoint must remain true")
			}
			if resp.RequiredAutonomyTier != AutonomyTier3Supervised {
				t.Fatalf("invalid plan tier = %q, want %q", resp.RequiredAutonomyTier, AutonomyTier3Supervised)
			}
			if resp.PlanSHA256 != "" {
				t.Fatalf("invalid plan must not emit PlanSHA256, got %q", resp.PlanSHA256)
			}
			if resp.Stages == nil || len(resp.Stages) != 0 || resp.CanaryNodes == nil || resp.RemainingNodes == nil {
				t.Fatalf("expected non-nil empty slices on invalid plan: %+v", resp)
			}
			if !hasIssueCode(resp.Issues, "error", tc.wantCode) {
				t.Fatalf("expected issue code %q, got %+v", tc.wantCode, resp.Issues)
			}
			if tc.noEcho != "" {
				raw, _ := json.Marshal(resp)
				if strings.Contains(string(raw), tc.noEcho) {
					t.Fatalf("response echoed sensitive string %q: %s", tc.noEcho, string(raw))
				}
			}
		})
	}
}

func TestPlanRolloutHashDeterminism(t *testing.T) {
	t.Parallel()

	r1 := validPlanRequest()
	r1.Metadata = map[string]string{"b": "2", "a": "1"}
	r1.Labels = map[string]string{"z": "9", "c": "3"}
	r2 := validPlanRequest()
	r2.Metadata = map[string]string{"a": "1", "b": "2"}
	r2.Labels = map[string]string{"c": "3", "z": "9"}

	p1 := PlanRollout(r1)
	p2 := PlanRollout(r2)
	if !p1.Valid || !p2.Valid || p1.PlanSHA256 != p2.PlanSHA256 {
		t.Fatalf("plan hashes differed: %q vs %q", p1.PlanSHA256, p2.PlanSHA256)
	}
}
