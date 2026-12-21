package stackssvc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/SolidStateNetwork/Synapse/internal/store"
)

func decodePolicy(raw string) ValidationPolicy {
	var pol ValidationPolicy
	if strings.TrimSpace(raw) == "" {
		return pol
	}
	_ = json.Unmarshal([]byte(raw), &pol)
	return pol
}

func normalizeCallerTier(raw string) (string, error) {
	if hasControl(raw) {
		return "", ErrInvalidInput
	}
	clean := strings.TrimSpace(raw)
	if clean == "" {
		return AutonomyTier2WorkspaceJail, nil
	}
	switch clean {
	case AutonomyTier1Unleashed, AutonomyTier2WorkspaceJail, AutonomyTier3Supervised:
		return clean, nil
	default:
		return "", ErrInvalidInput
	}
}

func resolveDeployAction(requested, currentCompose string) string {
	switch requested {
	case "redeploy", "webhook_redeploy", "rollback":
		return requested
	default:
		if strings.TrimSpace(currentCompose) == "" {
			return "create"
		}
		return "update"
	}
}

func summarizeValidationIssues(issues []ValidationIssue) string {
	codes := make([]string, 0, len(issues))
	seen := map[string]bool{}
	for _, iss := range issues {
		if iss.Severity == "error" && !seen[iss.Code] {
			seen[iss.Code] = true
			codes = append(codes, iss.Code)
		}
	}
	if len(codes) == 0 {
		return "validation_failed"
	}
	sort.Strings(codes)
	return strings.Join(codes, ",")
}

func (s *Service) resolveMergedEnv(
	ctx context.Context,
	def store.StackDefinitionRecord,
	referencedVars []string,
) (map[string]string, []string, [][]byte, error) {
	merged := make(map[string]string, len(def.NonSecretEnv)+len(def.SecretKeys))
	for k, v := range def.NonSecretEnv {
		merged[k] = v
	}
	secretSet := make(map[string]bool, len(def.SecretKeys))
	var buffers [][]byte
	cleanupBuffers := func() {
		for _, b := range buffers {
			clear(b)
		}
	}

	if !isNilInterface(s.secrets) {
		scope := vaultScopeForStack(def.ID)
		stackKeys, err := s.secrets.ListKeys(ctx, scope)
		if err != nil {
			cleanupBuffers()
			return nil, nil, nil, ErrSecretsUnavailable
		}
		for _, key := range stackKeys {
			plain, gerr := s.secrets.Get(ctx, PurposeStacksEnv, scope, key)
			if errors.Is(gerr, store.ErrNotFound) {
				continue
			}
			if gerr != nil {
				cleanupBuffers()
				return nil, nil, nil, ErrSecretsUnavailable
			}
			buffers = append(buffers, plain)
			merged[key] = string(plain)
			secretSet[key] = true
		}

		// Fall back to project-level Vault secrets for referenced vars absent from stack scope.
		for _, ref := range referencedVars {
			if _, ok := merged[ref]; ok {
				continue
			}
			plain, gerr := s.secrets.Get(ctx, PurposeProjectSecrets, def.ProjectID, ref)
			if errors.Is(gerr, store.ErrNotFound) {
				continue
			}
			if gerr != nil {
				cleanupBuffers()
				return nil, nil, nil, ErrSecretsUnavailable
			}
			buffers = append(buffers, plain)
			merged[ref] = string(plain)
			secretSet[ref] = true
		}
	}

	for _, ref := range referencedVars {
		if _, ok := merged[ref]; !ok {
			cleanupBuffers()
			return nil, nil, nil, fmt.Errorf("%w: %s", ErrMissingEnvVar, ref)
		}
	}

	secretKeys := make([]string, 0, len(secretSet))
	for k := range secretSet {
		secretKeys = append(secretKeys, k)
	}
	sort.Strings(secretKeys)
	return merged, secretKeys, buffers, nil
}

func (s *Service) recordSimpleDeployment(
	ctx context.Context,
	def store.StackDefinitionRecord,
	action, status, actor, tier, approvalID, checkpointID, summary, errClass string,
	newStatus, newReason *string,
) {
	depID, err := generateID("dep")
	if err != nil {
		return
	}
	nowStr := stamp(s.clock())
	_, _ = s.store.CommitStackDeploymentTx(ctx, store.CommitStackDeploymentInput{
		StackID:       def.ID,
		CurrentStatus: newStatus,
		StatusReason:  newReason,
		Deployment: store.StackDeploymentRecord{
			ID:           depID,
			RevisionID:   def.ActiveRevisionID,
			Action:       action,
			Status:       status,
			Actor:        actor,
			AutonomyTier: tier,
			ApprovalID:   approvalID,
			CheckpointID: checkpointID,
			Summary:      summary,
			ErrorClass:   errClass,
			CreatedAt:    nowStr,
		},
		UpdatedAt: nowStr,
	})
}

func ensureNoSymlinkDir(path string, createMode os.FileMode) error {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		if createMode == 0 {
			return err
		}
		if mkErr := os.Mkdir(path, createMode); mkErr != nil {
			return mkErr
		}
		return os.Chmod(path, createMode)
	}
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return ErrPathViolation
	}
	if createMode != 0 {
		return os.Chmod(path, createMode)
	}
	return nil
}

func (s *Service) stageEnvFileAtomic(stackID string, content []byte) (string, error) {
	if err := ensureNoSymlinkDir(s.dataDir, 0); err != nil {
		return "", ErrPathViolation
	}
	stacksRoot := filepath.Join(s.dataDir, "stacks")
	if err := ensureNoSymlinkDir(stacksRoot, 0o700); err != nil {
		return "", err
	}
	stackDir := filepath.Join(stacksRoot, stackID)
	rel, err := filepath.Rel(stacksRoot, stackDir)
	if err != nil || rel != stackID {
		return "", ErrPathViolation
	}
	if err := ensureNoSymlinkDir(stackDir, 0o700); err != nil {
		return "", err
	}
	envPath := filepath.Join(stackDir, ".env")
	if info, lerr := os.Lstat(envPath); lerr == nil && (info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular()) {
		return "", ErrPathViolation
	}

	tmp, err := os.CreateTemp(stackDir, ".env-tmp-*")
	if err != nil {
		return "", err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return "", err
	}
	if _, err := tmp.Write(content); err != nil {
		_ = tmp.Close()
		return "", err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return "", err
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}
	if err := os.Rename(tmpPath, envPath); err != nil {
		return "", err
	}
	cleanup = false
	_ = os.Chmod(envPath, 0o600)
	return envPath, nil
}

func (s *Service) unlinkEnvFileJailed(stackID string) error {
	envPath := filepath.Join(s.dataDir, "stacks", stackID, ".env")
	info, err := os.Lstat(envPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return ErrPathViolation
	}
	return os.Remove(envPath)
}

func (s *Service) resolveKnownScopeSecrets(ctx context.Context, purpose, scope string) []string {
	if isNilInterface(s.secrets) || scope == "" {
		return nil
	}
	keys, err := s.secrets.ListKeys(ctx, scope)
	if err != nil {
		return nil
	}
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		plain, gerr := s.secrets.Get(ctx, purpose, scope, k)
		if gerr != nil {
			continue
		}
		if trimmed := strings.TrimSpace(string(plain)); len(trimmed) >= MinRedactionSecretLen && trimmed != RedactedPlaceholder {
			out = append(out, trimmed)
		}
		clear(plain)
	}
	return out
}

func (s *Service) resolveKnownProjectSecrets(ctx context.Context, projectID string) []string {
	return s.resolveKnownScopeSecrets(ctx, PurposeProjectSecrets, projectID)
}

func (s *Service) knownSecretsForScrub(ctx context.Context, projectID, stackID string) []string {
	out := s.resolveKnownScopeSecrets(ctx, PurposeProjectSecrets, projectID)
	if stackID != "" {
		out = append(out, s.resolveKnownScopeSecrets(ctx, PurposeStacksEnv, vaultScopeForStack(stackID))...)
	}
	return out
}

func scrubText(text string, knownSecrets []string) string {
	out := text
	dedup := make([]string, 0, len(knownSecrets))
	seen := make(map[string]bool, len(knownSecrets))
	for _, sec := range knownSecrets {
		trimmed := strings.TrimSpace(sec)
		if len(trimmed) < MinRedactionSecretLen || trimmed == RedactedPlaceholder || seen[trimmed] {
			continue
		}
		seen[trimmed] = true
		dedup = append(dedup, trimmed)
	}
	sort.Slice(dedup, func(i, j int) bool { return len(dedup[i]) > len(dedup[j]) })
	for _, sec := range dedup {
		out = strings.ReplaceAll(out, sec, RedactedPlaceholder)
	}
	for _, pat := range []*regexp.Regexp{pemBlockPattern, pemLinePattern, synTokenPattern, ghTokenPattern, skTokenPattern, akiaTokenPattern} {
		out = pat.ReplaceAllString(out, RedactedPlaceholder)
	}
	out = bearerPattern.ReplaceAllStringFunc(out, func(m string) string {
		if strings.Contains(m, RedactedPlaceholder) {
			return m
		}
		return "Bearer " + RedactedPlaceholder
	})
	out = kvSecretPattern.ReplaceAllStringFunc(out, func(m string) string {
		sub := kvSecretPattern.FindStringSubmatch(m)
		if len(sub) < 7 {
			return m
		}
		val := sub[4] + sub[5] + sub[6]
		if val == RedactedPlaceholder || strings.EqualFold(val, "true") || strings.EqualFold(val, "false") || strings.EqualFold(val, "none") || strings.EqualFold(val, "null") {
			return m
		}
		if sub[4] != "" {
			return sub[1] + sub[2] + sub[3] + `"` + RedactedPlaceholder + `"`
		}
		if sub[5] != "" {
			return sub[1] + sub[2] + sub[3] + `'` + RedactedPlaceholder + `'`
		}
		return sub[1] + sub[2] + sub[3] + RedactedPlaceholder
	})
	return out
}
