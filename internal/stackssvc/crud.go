package stackssvc

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/SolidStateNetwork/Synapse/internal/store"
)

// ListStacks returns secret-free stack definitions from SQLite (works offline per Z5).
func (s *Service) ListStacks(ctx context.Context, projectID, nodeID string, limit int) ([]store.StackDefinitionRecord, error) {
	var cleanProj, cleanNode string
	var err error
	if projectID != "" {
		if cleanProj, err = validateSlug(projectID); err != nil {
			return nil, err
		}
	}
	if nodeID != "" {
		if cleanNode, err = validateSlug(nodeID); err != nil {
			return nil, err
		}
	}
	return s.store.ListStackDefinitions(ctx, cleanProj, cleanNode, limit)
}

// GetStack returns a single secret-free stack definition by ID (works offline per Z5).
func (s *Service) GetStack(ctx context.Context, stackID string) (store.StackDefinitionRecord, error) {
	cleanID, err := validateSlug(stackID)
	if err != nil {
		return store.StackDefinitionRecord{}, err
	}
	return s.store.GetStackDefinition(ctx, cleanID)
}

// ListRevisions returns secret-free stack revisions newest first (works offline per Z5).
func (s *Service) ListRevisions(ctx context.Context, stackID string, limit int) ([]store.StackRevisionRecord, error) {
	cleanID, err := validateSlug(stackID)
	if err != nil {
		return nil, err
	}
	return s.store.ListStackRevisions(ctx, cleanID, limit)
}

// ListDeployments returns secret-free stack deployments newest first (works offline per Z5).
func (s *Service) ListDeployments(ctx context.Context, stackID string, limit int) ([]store.StackDeploymentRecord, error) {
	cleanID, err := validateSlug(stackID)
	if err != nil {
		return nil, err
	}
	return s.store.ListStackDeployments(ctx, cleanID, limit)
}

// CreateStack creates a new secret-free stack definition in SQLite (works offline per Z5).
func (s *Service) CreateStack(ctx context.Context, actor string, in CreateStackInput) (store.StackDefinitionRecord, error) {
	cleanActor, err := validateActor(actor)
	if err != nil {
		return store.StackDefinitionRecord{}, err
	}
	id, err := validateSlug(in.ID)
	if err != nil {
		return store.StackDefinitionRecord{}, err
	}
	projectID, err := validateSlug(in.ProjectID)
	if err != nil {
		return store.StackDefinitionRecord{}, err
	}
	nodeID, err := validateSlug(in.NodeID)
	if err != nil {
		return store.StackDefinitionRecord{}, err
	}
	if hasControl(in.Name) || hasControl(in.RepoURL) || hasControl(in.Branch) {
		return store.StackDefinitionRecord{}, ErrInvalidInput
	}
	name := strings.TrimSpace(in.Name)
	if name == "" || utf8.RuneCountInString(name) > maxStackNameRunes {
		return store.StackDefinitionRecord{}, ErrInvalidInput
	}
	filename, err := validateRelativePath(in.Filename, "compose.yaml")
	if err != nil {
		return store.StackDefinitionRecord{}, err
	}
	composePath, err := validateRelativePath(in.ComposePath, filename)
	if err != nil {
		return store.StackDefinitionRecord{}, err
	}
	env, err := validateNonSecretEnv(in.NonSecretEnv)
	if err != nil {
		return store.StackDefinitionRecord{}, err
	}
	branch := strings.TrimSpace(in.Branch)
	if branch == "" {
		branch = "main"
	}
	policyJSON := "{}"
	if in.Policy != nil {
		rawPol, merr := json.Marshal(in.Policy)
		if merr != nil {
			return store.StackDefinitionRecord{}, ErrInvalidInput
		}
		policyJSON = string(rawPol)
	}
	nowStr := stamp(s.clock())
	rec := store.StackDefinitionRecord{
		ID:            id,
		ProjectID:     projectID,
		NodeID:        nodeID,
		Name:          name,
		Filename:      filename,
		RepoURL:       stripRepoURLUserinfo(in.RepoURL),
		Branch:        branch,
		ComposePath:   composePath,
		CurrentStatus: "pending",
		PolicyJSON:    policyJSON,
		NonSecretEnv:  env,
		SecretKeys:    []string{},
		Source:        "core",
		CreatedAt:     nowStr,
		UpdatedAt:     nowStr,
	}
	if err := s.store.CreateStackDefinition(ctx, rec); err != nil {
		return store.StackDefinitionRecord{}, err
	}
	s.auditAction(ctx, cleanActor, "stacks.created", id, "ok", "Stack definition created", map[string]any{
		"stack_id": id, "project_id": projectID, "node_id": nodeID,
	})
	return s.store.GetStackDefinition(ctx, id)
}

// UpdateStack updates mutable secret-free fields on an existing stack definition.
func (s *Service) UpdateStack(ctx context.Context, actor, stackID string, in UpdateStackInput) (store.StackDefinitionRecord, error) {
	cleanActor, err := validateActor(actor)
	if err != nil {
		return store.StackDefinitionRecord{}, err
	}
	cleanID, err := validateSlug(stackID)
	if err != nil {
		return store.StackDefinitionRecord{}, err
	}
	rec, err := s.store.GetStackDefinition(ctx, cleanID)
	if err != nil {
		return store.StackDefinitionRecord{}, err
	}
	if in.Name != nil {
		if hasControl(*in.Name) {
			return store.StackDefinitionRecord{}, ErrInvalidInput
		}
		n := strings.TrimSpace(*in.Name)
		if n == "" || utf8.RuneCountInString(n) > maxStackNameRunes {
			return store.StackDefinitionRecord{}, ErrInvalidInput
		}
		rec.Name = n
	}
	if in.Filename != nil {
		fn, ferr := validateRelativePath(*in.Filename, "compose.yaml")
		if ferr != nil {
			return store.StackDefinitionRecord{}, ferr
		}
		rec.Filename = fn
	}
	if in.ComposePath != nil {
		cp, cerr := validateRelativePath(*in.ComposePath, rec.Filename)
		if cerr != nil {
			return store.StackDefinitionRecord{}, cerr
		}
		rec.ComposePath = cp
	}
	if in.RepoURL != nil {
		if hasControl(*in.RepoURL) {
			return store.StackDefinitionRecord{}, ErrInvalidInput
		}
		rec.RepoURL = stripRepoURLUserinfo(*in.RepoURL)
	}
	if in.Branch != nil {
		if hasControl(*in.Branch) {
			return store.StackDefinitionRecord{}, ErrInvalidInput
		}
		if b := strings.TrimSpace(*in.Branch); b != "" {
			rec.Branch = b
		}
	}
	if in.Policy != nil {
		rawPol, merr := json.Marshal(in.Policy)
		if merr != nil {
			return store.StackDefinitionRecord{}, ErrInvalidInput
		}
		rec.PolicyJSON = string(rawPol)
	}
	if in.NonSecretEnv != nil {
		env, eerr := validateNonSecretEnv(in.NonSecretEnv)
		if eerr != nil {
			return store.StackDefinitionRecord{}, eerr
		}
		rec.NonSecretEnv = env
	}
	rec.UpdatedAt = stamp(s.clock())
	if err := s.store.UpdateStackDefinition(ctx, rec); err != nil {
		return store.StackDefinitionRecord{}, err
	}
	s.auditAction(ctx, cleanActor, "stacks.updated", cleanID, "ok", "Stack definition updated", map[string]any{
		"stack_id": cleanID,
	})
	return s.store.GetStackDefinition(ctx, cleanID)
}

// DeleteStack removes an inactive stack definition, cascades its revisions and deployments,
// and performs best-effort cleanup of its Vault keys and staged .env file.
// Active stacks ("deployed", "starting", or "degraded") return ErrConflict so running
// containers are never orphaned; operators must run RemoveStack first.
func (s *Service) DeleteStack(ctx context.Context, actor, stackID string) error {
	cleanActor, err := validateActor(actor)
	if err != nil {
		return err
	}
	cleanID, err := validateSlug(stackID)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	def, err := s.store.GetStackDefinition(ctx, cleanID)
	if err != nil {
		return err
	}
	switch def.CurrentStatus {
	case "deployed", "starting", "degraded":
		return ErrConflict
	}
	if err := s.store.DeleteStackDefinition(ctx, cleanID); err != nil {
		return err
	}
	if !isNilInterface(s.secrets) {
		scope := vaultScopeForStack(cleanID)
		for _, key := range def.SecretKeys {
			_ = s.secrets.Delete(ctx, scope, key)
		}
	}
	_ = s.unlinkEnvFileJailed(cleanID)
	s.auditAction(ctx, cleanActor, "stacks.deleted", cleanID, "ok", "Stack definition deleted", map[string]any{
		"stack_id": cleanID,
	})
	return nil
}

// SetStackSecret encrypts value strictly in Vault under PurposeStacksEnv and stores only the key name in SQLite.
func (s *Service) SetStackSecret(ctx context.Context, actor, stackID, key string, value []byte) error {
	cleanActor, err := validateActor(actor)
	if err != nil {
		return err
	}
	cleanID, err := validateSlug(stackID)
	if err != nil {
		return err
	}
	if hasControl(key) || !envKeyPattern.MatchString(key) || forbiddenEnvKeys[key] || len(value) == 0 || hasControl(string(value)) {
		return ErrInvalidInput
	}
	if isNilInterface(s.secrets) {
		return ErrSecretsUnavailable
	}
	rec, err := s.store.GetStackDefinition(ctx, cleanID)
	if err != nil {
		return err
	}
	if err := s.secrets.Set(ctx, PurposeStacksEnv, vaultScopeForStack(cleanID), key, value); err != nil {
		return ErrSecretsUnavailable
	}
	if !slices.Contains(rec.SecretKeys, key) {
		rec.SecretKeys = append(rec.SecretKeys, key)
		sort.Strings(rec.SecretKeys)
		rec.UpdatedAt = stamp(s.clock())
		if err := s.store.UpdateStackDefinition(ctx, rec); err != nil {
			return err
		}
	}
	s.auditAction(ctx, cleanActor, "stacks.secret.set", cleanID, "ok", "Stack secret updated in Vault", map[string]any{
		"stack_id": cleanID, "secret_key": key,
	})
	return nil
}

// DeleteStackSecret removes a secret from Vault and drops its key name from SQLite metadata.
func (s *Service) DeleteStackSecret(ctx context.Context, actor, stackID, key string) error {
	cleanActor, err := validateActor(actor)
	if err != nil {
		return err
	}
	cleanID, err := validateSlug(stackID)
	if err != nil {
		return err
	}
	if hasControl(key) || !envKeyPattern.MatchString(key) {
		return ErrInvalidInput
	}
	if isNilInterface(s.secrets) {
		return ErrSecretsUnavailable
	}
	rec, err := s.store.GetStackDefinition(ctx, cleanID)
	if err != nil {
		return err
	}
	if err := s.secrets.Delete(ctx, vaultScopeForStack(cleanID), key); err != nil && !errors.Is(err, store.ErrNotFound) {
		return ErrSecretsUnavailable
	}
	filtered := make([]string, 0, len(rec.SecretKeys))
	for _, k := range rec.SecretKeys {
		if k != key {
			filtered = append(filtered, k)
		}
	}
	rec.SecretKeys = filtered
	rec.UpdatedAt = stamp(s.clock())
	if err := s.store.UpdateStackDefinition(ctx, rec); err != nil {
		return err
	}
	s.auditAction(ctx, cleanActor, "stacks.secret.deleted", cleanID, "ok", "Stack secret removed from Vault", map[string]any{
		"stack_id": cleanID, "secret_key": key,
	})
	return nil
}
