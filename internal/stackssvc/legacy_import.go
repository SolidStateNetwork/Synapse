package stackssvc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/SolidStateNetwork/Synapse/internal/store"
)

const (
	maxLegacyGitStacksBytes = 2 << 20 // 2 MiB hard cap per INFO-02
	maxLegacySummaryRunes   = 400
)

// LegacyImportResult summarizes an idempotent read-only GitStacks.json import.
type LegacyImportResult struct {
	Imported int `json:"imported"`
	Skipped  int `json:"skipped"`
}

type legacyGitStackEntry struct {
	StackID            string   `json:"stack_id"`
	Name               string   `json:"name"`
	RepoURL            string   `json:"repo_url"`
	Branch             string   `json:"branch"`
	NodeID             string   `json:"node_id"`
	ComposePath        string   `json:"compose_path"`
	InjectedSecretKeys []string `json:"injected_secret_keys"`
	LastDeployedAt     string   `json:"last_deployed_at"`
	Status             string   `json:"status"`
	LastOutput         string   `json:"last_output"`
	// start_command, webhook_token_sha256, and webhook_token_preview are intentionally
	// omitted so legacy shell strings and raw webhook hashes are never imported (INFO-02).
}

func checkAncestorsNoSymlink(path string) error {
	clean := filepath.Clean(path)
	dir := filepath.Dir(clean)
	for {
		info, err := os.Lstat(dir)
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return ErrPathViolation
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return nil
}

func readJailedLegacyFile(filePath string) ([]byte, error) {
	if err := checkAncestorsNoSymlink(filePath); err != nil {
		return nil, err
	}
	lInfo, err := os.Lstat(filePath)
	if err != nil {
		return nil, err
	}
	if lInfo.Mode()&os.ModeSymlink != 0 || !lInfo.Mode().IsRegular() {
		return nil, ErrPathViolation
	}
	if lInfo.Size() > maxLegacyGitStacksBytes {
		return nil, ErrInvalidInput
	}
	if lInfo.Size() == 0 {
		return nil, ErrInvalidInput
	}

	f, err := os.Open(filePath)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()

	fInfo, err := f.Stat()
	if err != nil || !fInfo.Mode().IsRegular() || !os.SameFile(lInfo, fInfo) {
		return nil, ErrPathViolation
	}
	if fInfo.Size() > maxLegacyGitStacksBytes {
		return nil, ErrInvalidInput
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxLegacyGitStacksBytes+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > maxLegacyGitStacksBytes {
		return nil, ErrInvalidInput
	}
	trimmed := bytes.TrimSpace(bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF}))
	if len(trimmed) == 0 {
		return nil, ErrInvalidInput
	}
	return trimmed, nil
}

func truncateRunes(s string, maxRunes int) string {
	if utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	return string([]rune(s)[:maxRunes])
}

// ImportLegacyGitStacks performs a one-time idempotent, read-only, symlink-jailed import
// of legacy GitStacks.json (with .bak fallback), stripping start_command and webhook hashes (INFO-02).
func (s *Service) ImportLegacyGitStacks(ctx context.Context, projectID, legacyPath string) (LegacyImportResult, error) {
	cleanProj, err := validateSlug(projectID)
	if err != nil {
		return LegacyImportResult{}, err
	}
	if hasControl(legacyPath) || strings.TrimSpace(legacyPath) == "" {
		return LegacyImportResult{}, ErrInvalidInput
	}
	cleanPath := filepath.Clean(strings.TrimSpace(legacyPath))
	if err := checkAncestorsNoSymlink(cleanPath); err != nil {
		return LegacyImportResult{}, err
	}

	var entries []legacyGitStackEntry
	parsed := false
	readErr := error(nil)

	raw, err := readJailedLegacyFile(cleanPath)
	if err == nil {
		if jerr := json.Unmarshal(raw, &entries); jerr == nil {
			parsed = true
		}
	} else if errors.Is(err, ErrPathViolation) || errors.Is(err, ErrInvalidInput) {
		return LegacyImportResult{}, err
	} else {
		readErr = err
	}

	if !parsed {
		bakRaw, berr := readJailedLegacyFile(cleanPath + ".bak")
		if berr != nil {
			if errors.Is(berr, ErrPathViolation) || errors.Is(berr, ErrInvalidInput) {
				return LegacyImportResult{}, berr
			}
			if readErr != nil {
				return LegacyImportResult{}, readErr
			}
			return LegacyImportResult{}, ErrInvalidInput
		}
		if jerr := json.Unmarshal(bakRaw, &entries); jerr != nil {
			return LegacyImportResult{}, ErrInvalidInput
		}
	}

	knownSecrets := s.resolveKnownProjectSecrets(ctx, cleanProj)
	nowStr := stamp(s.clock())
	var out LegacyImportResult

	for _, entry := range entries {
		stackID, serr := validateSlug(strings.ToLower(strings.TrimSpace(entry.StackID)))
		if serr != nil {
			out.Skipped++
			continue
		}
		if _, gerr := s.store.GetStackDefinition(ctx, stackID); gerr == nil {
			out.Skipped++
			continue
		}

		nodeID, nerr := validateSlug(strings.ToLower(strings.TrimSpace(entry.NodeID)))
		if nerr != nil {
			nodeID = "local-node"
		}
		name := strings.TrimSpace(scrubText(entry.Name, knownSecrets))
		if name == "" {
			name = stackID
		}
		if utf8.RuneCountInString(name) > maxStackNameRunes {
			name = truncateRunes(name, maxStackNameRunes)
		}
		composePath, cerr := validateRelativePath(entry.ComposePath, "compose.yaml")
		if cerr != nil {
			composePath = "compose.yaml"
		}
		branch := strings.TrimSpace(entry.Branch)
		if branch == "" || hasControl(branch) {
			branch = "main"
		}
		status := "pending"
		if strings.EqualFold(strings.TrimSpace(entry.Status), "error") {
			status = "error"
		}
		secretKeys := make([]string, 0, len(entry.InjectedSecretKeys))
		for _, k := range entry.InjectedSecretKeys {
			ck := strings.TrimSpace(k)
			if envKeyPattern.MatchString(ck) {
				secretKeys = append(secretKeys, ck)
			}
		}
		createdAt := strings.TrimSpace(entry.LastDeployedAt)
		if createdAt == "" || hasControl(createdAt) {
			createdAt = nowStr
		}

		rec := store.StackDefinitionRecord{
			ID:                   stackID,
			ProjectID:            cleanProj,
			NodeID:               nodeID,
			Name:                 name,
			Filename:             filepath.Base(composePath),
			RepoURL:              stripRepoURLUserinfo(entry.RepoURL),
			Branch:               branch,
			ComposePath:          composePath,
			CurrentStatus:        status,
			PolicyJSON:           "{}",
			NonSecretEnv:         map[string]string{},
			SecretKeys:           secretKeys,
			WebhookEnabled:       false,
			WebhookKeyHashSHA256: "",
			WebhookKeyPrefix:     "",
			Source:               "legacy_import",
			CreatedAt:            createdAt,
			UpdatedAt:            nowStr,
		}
		if err := s.store.CreateStackDefinition(ctx, rec); err != nil {
			out.Skipped++
			continue
		}

		depID, derr := generateID("dep")
		if derr == nil {
			summary := truncateRunes(scrubText(strings.TrimSpace(entry.LastOutput), knownSecrets), maxLegacySummaryRunes)
			if summary == "" {
				summary = "imported from legacy GitStacks.json"
			}
			_, _ = s.store.CommitStackDeploymentTx(ctx, store.CommitStackDeploymentInput{
				StackID: stackID,
				Deployment: store.StackDeploymentRecord{
					ID:        depID,
					Action:    "legacy_import",
					Status:    "succeeded",
					Actor:     "legacy-import",
					Summary:   summary,
					CreatedAt: nowStr,
				},
				UpdatedAt: nowStr,
			})
		}
		out.Imported++
	}

	if out.Imported > 0 {
		s.auditAction(ctx, "system", "stacks.legacy_import", cleanProj, "ok", "Imported legacy GitStacks.json metadata", map[string]any{
			"project_id": cleanProj, "imported": out.Imported, "skipped": out.Skipped,
		})
	}
	return out, nil
}
