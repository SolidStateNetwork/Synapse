package deploysvc

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"unicode/utf8"

	"github.com/SolidStateNetwork/Synapse/internal/probeguard"
	"github.com/SolidStateNetwork/Synapse/internal/store"
)

// CreatePipelineInput defines secret-free fields for creating a deploy pipeline.
type CreatePipelineInput struct {
	ID                    string          `json:"id"`
	ProjectID             string          `json:"project_id"`
	Name                  string          `json:"name"`
	Environment           string          `json:"environment"`
	Strategy              string          `json:"strategy"`
	TargetNodes           []string        `json:"target_nodes"`
	CanaryNodes           []string        `json:"canary_nodes,omitempty"`
	CanaryCount           int             `json:"canary_count,omitempty"`
	CanaryProbe           CanaryProbeSpec `json:"canary_probe"`
	AutoRollback          *bool           `json:"auto_rollback,omitempty"`
	RequireTopologyVerify bool            `json:"require_topology_verify,omitempty"`
}

// UpdatePipelineInput defines mutable secret-free fields for updating a deploy pipeline.
type UpdatePipelineInput struct {
	Name                  *string          `json:"name,omitempty"`
	Environment           *string          `json:"environment,omitempty"`
	Strategy              *string          `json:"strategy,omitempty"`
	TargetNodes           []string         `json:"target_nodes,omitempty"`
	CanaryNodes           []string         `json:"canary_nodes,omitempty"`
	CanaryCount           *int             `json:"canary_count,omitempty"`
	CanaryProbe           *CanaryProbeSpec `json:"canary_probe,omitempty"`
	AutoRollback          *bool            `json:"auto_rollback,omitempty"`
	RequireTopologyVerify *bool            `json:"require_topology_verify,omitempty"`
}

func validateEnvironment(env string) bool {
	return env == "dev" || env == "staging" || env == "prod"
}

func validateStrategy(strategy string) bool {
	return strategy == "canary" || strategy == "rolling" || strategy == "all_at_once"
}

func validatePipelineNodes(strategy string, targetNodes, canaryNodes []string, canaryCount int) ([]string, []string, error) {
	if len(targetNodes) == 0 || len(targetNodes) > MaxPipelineNodes || canaryCount < 0 {
		return nil, nil, ErrInvalidInput
	}
	targetSet := make(map[string]bool, len(targetNodes))
	cleanTargets := make([]string, 0, len(targetNodes))
	for _, n := range targetNodes {
		clean, err := validateSlug(n)
		if err != nil || targetSet[clean] {
			return nil, nil, ErrInvalidInput
		}
		targetSet[clean] = true
		cleanTargets = append(cleanTargets, clean)
	}
	cleanCanary := []string{}
	if len(canaryNodes) > 0 {
		seen := make(map[string]bool, len(canaryNodes))
		for _, cn := range canaryNodes {
			clean, err := validateSlug(cn)
			if err != nil || seen[clean] || !targetSet[clean] {
				return nil, nil, ErrInvalidInput
			}
			seen[clean] = true
			cleanCanary = append(cleanCanary, clean)
		}
		if canaryCount > 0 && canaryCount != len(cleanCanary) {
			return nil, nil, ErrInvalidInput
		}
	} else if canaryCount > len(cleanTargets) {
		return nil, nil, ErrInvalidInput
	}
	effectiveCount := len(cleanCanary)
	if effectiveCount == 0 {
		effectiveCount = canaryCount
	}
	if strategy == "canary" && len(cleanTargets) > 1 && effectiveCount >= len(cleanTargets) {
		return nil, nil, ErrInvalidInput
	}
	return cleanTargets, cleanCanary, nil
}

func validateCanaryProbeSpec(spec CanaryProbeSpec) (CanaryProbeSpec, error) {
	if hasControl(spec.URL) || probeguard.ValidateTargetURL(spec.URL) != nil {
		return CanaryProbeSpec{}, ErrInvalidInput
	}
	parsed, err := url.Parse(spec.URL)
	if err != nil {
		return CanaryProbeSpec{}, ErrInvalidInput
	}
	if _, err := probeguard.CheckLiteral(parsed.Hostname()); err != nil {
		return CanaryProbeSpec{}, ErrInvalidInput
	}
	out := spec
	if out.Method == "" {
		out.Method = http.MethodGet
	} else if out.Method != http.MethodGet && out.Method != http.MethodHead {
		return CanaryProbeSpec{}, ErrInvalidInput
	}
	if out.ExpectedStatus == 0 {
		out.ExpectedStatus = http.StatusOK
	} else if out.ExpectedStatus < 100 || out.ExpectedStatus > 599 {
		return CanaryProbeSpec{}, ErrInvalidInput
	}
	if out.TimeoutMS != 0 && (out.TimeoutMS < minProbeTimeoutMS || out.TimeoutMS > maxProbeTimeoutMS) {
		return CanaryProbeSpec{}, ErrInvalidInput
	}
	if out.MaxLatencyMS < 0 || out.SampleCount < 0 || out.SampleCount > maxSampleCount {
		return CanaryProbeSpec{}, ErrInvalidInput
	}
	if out.ExpectedBodyContains != "" {
		if !utf8.ValidString(out.ExpectedBodyContains) || strings.ContainsRune(out.ExpectedBodyContains, 0) ||
			utf8.RuneCountInString(out.ExpectedBodyContains) > maxExpectedBodyRunes || containsHighConfidenceSecret(out.ExpectedBodyContains) {
			return CanaryProbeSpec{}, ErrInvalidInput
		}
	}
	return out, nil
}

// ListPipelines returns secret-free deploy pipelines from SQLite (works offline per Z5).
func (s *Service) ListPipelines(ctx context.Context, projectID, environment string, limit int) ([]store.DeployPipelineRecord, error) {
	var cleanProj string
	if projectID != "" {
		var err error
		if cleanProj, err = validateSlug(projectID); err != nil {
			return nil, err
		}
	}
	if environment != "" && !validateEnvironment(environment) {
		return nil, ErrInvalidInput
	}
	return s.store.ListDeployPipelines(ctx, cleanProj, environment, limit)
}

// GetPipeline returns a single deploy pipeline by ID (works offline per Z5).
func (s *Service) GetPipeline(ctx context.Context, pipelineID string) (store.DeployPipelineRecord, error) {
	cleanID, err := validateSlug(pipelineID)
	if err != nil {
		return store.DeployPipelineRecord{}, err
	}
	return s.store.GetDeployPipeline(ctx, cleanID)
}

// GetRelease returns a single release scoped to pipelineID (works offline per Z5).
func (s *Service) GetRelease(ctx context.Context, pipelineID, releaseID string) (store.DeployReleaseRecord, error) {
	cleanPipe, err := validateSlug(pipelineID)
	if err != nil {
		return store.DeployReleaseRecord{}, err
	}
	cleanRel, err := validateSlug(releaseID)
	if err != nil {
		return store.DeployReleaseRecord{}, err
	}
	return s.store.GetDeployRelease(ctx, cleanPipe, cleanRel)
}

// ListReleases returns releases for pipelineID newest first (works offline per Z5).
func (s *Service) ListReleases(ctx context.Context, pipelineID string, limit int) ([]store.DeployReleaseRecord, error) {
	cleanID, err := validateSlug(pipelineID)
	if err != nil {
		return nil, err
	}
	return s.store.ListDeployReleases(ctx, cleanID, limit)
}

// ListCanaryChecks returns canary check records for pipelineID newest first (works offline per Z5).
func (s *Service) ListCanaryChecks(ctx context.Context, pipelineID string, limit int) ([]store.DeployCanaryCheckRecord, error) {
	cleanID, err := validateSlug(pipelineID)
	if err != nil {
		return nil, err
	}
	return s.store.ListDeployCanaryChecks(ctx, cleanID, limit)
}

// ListRollbacks returns rollback records for pipelineID newest first (works offline per Z5).
func (s *Service) ListRollbacks(ctx context.Context, pipelineID string, limit int) ([]store.DeployRollbackRecord, error) {
	cleanID, err := validateSlug(pipelineID)
	if err != nil {
		return nil, err
	}
	return s.store.ListDeployRollbacks(ctx, cleanID, limit)
}

// CreatePipeline creates a new secret-free deploy pipeline in SQLite (works offline per Z5).
func (s *Service) CreatePipeline(ctx context.Context, actor string, in CreatePipelineInput) (store.DeployPipelineRecord, error) {
	cleanActor, err := validateActor(actor)
	if err != nil {
		return store.DeployPipelineRecord{}, err
	}
	id, err := validateSlug(in.ID)
	if err != nil {
		return store.DeployPipelineRecord{}, err
	}
	projectID, err := validateSlug(in.ProjectID)
	if err != nil {
		return store.DeployPipelineRecord{}, err
	}
	if hasControl(in.Name) {
		return store.DeployPipelineRecord{}, ErrInvalidInput
	}
	name := strings.TrimSpace(in.Name)
	if name == "" || utf8.RuneCountInString(name) > maxPipelineNameRunes {
		return store.DeployPipelineRecord{}, ErrInvalidInput
	}
	if !validateEnvironment(in.Environment) || !validateStrategy(in.Strategy) {
		return store.DeployPipelineRecord{}, ErrInvalidInput
	}
	targets, canaries, err := validatePipelineNodes(in.Strategy, in.TargetNodes, in.CanaryNodes, in.CanaryCount)
	if err != nil {
		return store.DeployPipelineRecord{}, err
	}
	probe, err := validateCanaryProbeSpec(in.CanaryProbe)
	if err != nil {
		return store.DeployPipelineRecord{}, err
	}
	probeRaw, err := json.Marshal(probe)
	if err != nil {
		return store.DeployPipelineRecord{}, ErrInvalidInput
	}
	autoRB := true
	if in.AutoRollback != nil {
		autoRB = *in.AutoRollback
	}
	nowStr := stamp(s.clock())
	rec := store.DeployPipelineRecord{
		ID:                    id,
		ProjectID:             projectID,
		Name:                  name,
		Environment:           in.Environment,
		Strategy:              in.Strategy,
		TargetNodes:           targets,
		CanaryNodes:           canaries,
		CanaryCount:           in.CanaryCount,
		CanaryProbeJSON:       string(probeRaw),
		AutoRollback:          autoRB,
		RequireTopologyVerify: in.RequireTopologyVerify,
		CurrentStatus:         "idle",
		CreatedAt:             nowStr,
		UpdatedAt:             nowStr,
	}
	if err := s.store.CreateDeployPipeline(ctx, rec); err != nil {
		return store.DeployPipelineRecord{}, err
	}
	s.auditAction(ctx, cleanActor, "deploy.pipeline.created", id, "ok", "Deploy pipeline created", map[string]any{
		"pipeline_id": id, "project_id": projectID, "environment": in.Environment, "strategy": in.Strategy,
	})
	return s.store.GetDeployPipeline(ctx, id)
}

// UpdatePipeline updates mutable fields on a pipeline, returning ErrConflict while deploying.
func (s *Service) UpdatePipeline(ctx context.Context, actor, pipelineID string, in UpdatePipelineInput) (store.DeployPipelineRecord, error) {
	cleanActor, err := validateActor(actor)
	if err != nil {
		return store.DeployPipelineRecord{}, err
	}
	cleanID, err := validateSlug(pipelineID)
	if err != nil {
		return store.DeployPipelineRecord{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	rec, err := s.store.GetDeployPipeline(ctx, cleanID)
	if err != nil {
		return store.DeployPipelineRecord{}, err
	}
	if rec.CurrentStatus == "deploying" {
		return store.DeployPipelineRecord{}, ErrConflict
	}
	if in.Name != nil {
		if hasControl(*in.Name) {
			return store.DeployPipelineRecord{}, ErrInvalidInput
		}
		n := strings.TrimSpace(*in.Name)
		if n == "" || utf8.RuneCountInString(n) > maxPipelineNameRunes {
			return store.DeployPipelineRecord{}, ErrInvalidInput
		}
		rec.Name = n
	}
	if in.Environment != nil {
		if !validateEnvironment(*in.Environment) {
			return store.DeployPipelineRecord{}, ErrInvalidInput
		}
		rec.Environment = *in.Environment
	}
	if in.Strategy != nil {
		if !validateStrategy(*in.Strategy) {
			return store.DeployPipelineRecord{}, ErrInvalidInput
		}
		rec.Strategy = *in.Strategy
	}
	targets, canaries, canaryCount := rec.TargetNodes, rec.CanaryNodes, rec.CanaryCount
	if in.TargetNodes != nil {
		targets = in.TargetNodes
	}
	if in.CanaryNodes != nil {
		canaries = in.CanaryNodes
	}
	if in.CanaryCount != nil {
		canaryCount = *in.CanaryCount
	}
	if in.TargetNodes != nil || in.CanaryNodes != nil || in.CanaryCount != nil || in.Strategy != nil {
		vt, vc, verr := validatePipelineNodes(rec.Strategy, targets, canaries, canaryCount)
		if verr != nil {
			return store.DeployPipelineRecord{}, verr
		}
		rec.TargetNodes, rec.CanaryNodes, rec.CanaryCount = vt, vc, canaryCount
	}
	if in.CanaryProbe != nil {
		probe, perr := validateCanaryProbeSpec(*in.CanaryProbe)
		if perr != nil {
			return store.DeployPipelineRecord{}, perr
		}
		raw, merr := json.Marshal(probe)
		if merr != nil {
			return store.DeployPipelineRecord{}, ErrInvalidInput
		}
		rec.CanaryProbeJSON = string(raw)
	}
	if in.AutoRollback != nil {
		rec.AutoRollback = *in.AutoRollback
	}
	if in.RequireTopologyVerify != nil {
		rec.RequireTopologyVerify = *in.RequireTopologyVerify
	}
	rec.UpdatedAt = stamp(s.clock())
	if err := s.store.UpdateDeployPipeline(ctx, rec); err != nil {
		return store.DeployPipelineRecord{}, err
	}
	s.auditAction(ctx, cleanActor, "deploy.pipeline.updated", cleanID, "ok", "Deploy pipeline updated", map[string]any{
		"pipeline_id": cleanID,
	})
	return s.store.GetDeployPipeline(ctx, cleanID)
}

// DeletePipeline removes a pipeline, returning ErrConflict while deploying.
func (s *Service) DeletePipeline(ctx context.Context, actor, pipelineID string) error {
	cleanActor, err := validateActor(actor)
	if err != nil {
		return err
	}
	cleanID, err := validateSlug(pipelineID)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	rec, err := s.store.GetDeployPipeline(ctx, cleanID)
	if err != nil {
		return err
	}
	if rec.CurrentStatus == "deploying" {
		return ErrConflict
	}
	if err := s.store.DeleteDeployPipeline(ctx, cleanID); err != nil {
		return err
	}
	s.auditAction(ctx, cleanActor, "deploy.pipeline.deleted", cleanID, "ok", "Deploy pipeline deleted", map[string]any{
		"pipeline_id": cleanID,
	})
	return nil
}
