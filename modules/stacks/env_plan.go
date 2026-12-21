package stacks

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strings"
)

var (
	envKeyPattern    = regexp.MustCompile(`^[A-Z_][A-Z0-9_]{0,127}$`)
	sha256HexPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

	forbiddenEnvKeys = map[string]bool{
		"SYNAPSE_STACK_ID": true,
		"LD_PRELOAD":       true,
		"LD_LIBRARY_PATH":  true,
		"LD_AUDIT":         true,
		"LD_DEBUG":         true,
		"PATH":             true,
		"IFS":              true,
		"BASH_ENV":         true,
		"ENV":              true,
		"PROMPT_COMMAND":   true,
	}
)

// RenderEnvRequest is the payload for POST /v1/render-env.
type RenderEnvRequest struct {
	StackID    string            `json:"stack_id"`
	Env        map[string]string `json:"env"`
	SecretKeys []string          `json:"secret_keys,omitempty"`
}

// RenderEnvResponse is returned by POST /v1/render-env.
type RenderEnvResponse struct {
	OK                 bool     `json:"ok"`
	StackID            string   `json:"stack_id"`
	RenderedEnv        string   `json:"rendered_env"`
	EnvSHA256          string   `json:"env_sha256"`
	InjectedSecretKeys []string `json:"injected_secret_keys"`
	ScrubbedPreview    string   `json:"scrubbed_preview"`
}

// PlanRevisionRequest is the payload for POST /v1/plan-revision.
type PlanRevisionRequest struct {
	StackID          string           `json:"stack_id"`
	Action           string           `json:"action,omitempty"`
	DesiredCompose   string           `json:"desired_compose,omitempty"`
	CurrentCompose   string           `json:"current_compose,omitempty"`
	DesiredEnvSHA256 string           `json:"desired_env_sha256,omitempty"`
	CurrentEnvSHA256 string           `json:"current_env_sha256,omitempty"`
	Filename         string           `json:"filename,omitempty"`
	Policy           ValidationPolicy `json:"policy,omitempty"`
}

// PlanRevisionResponse is returned by POST /v1/plan-revision.
type PlanRevisionResponse struct {
	OK                   bool              `json:"ok"`
	Valid                bool              `json:"valid"`
	StackID              string            `json:"stack_id"`
	Action               string            `json:"action"`
	AddedServices        []string          `json:"added_services"`
	UpdatedServices      []string          `json:"updated_services"`
	RemovedServices      []string          `json:"removed_services"`
	UnchangedServices    []string          `json:"unchanged_services"`
	EnvChanged           bool              `json:"env_changed"`
	RequiresCheckpoint   bool              `json:"requires_checkpoint"`
	RequiredAutonomyTier string            `json:"required_autonomy_tier,omitempty"`
	DesiredSHA256        string            `json:"desired_sha256,omitempty"`
	CurrentSHA256        string            `json:"current_sha256,omitempty"`
	Summary              string            `json:"summary"`
	Issues               []ValidationIssue `json:"issues"`
}

func (e *Engine) handleRenderEnv(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var req RenderEnvRequest
	if status, msg, ok := decodeStrictJSON(w, r, MaxRequestBytes, &req); !ok {
		writeError(w, status, msg)
		return
	}
	resp, err := RenderEnv(req)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (e *Engine) handlePlanRevision(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var req PlanRevisionRequest
	if status, msg, ok := decodeStrictJSON(w, r, MaxRequestBytes, &req); !ok {
		writeError(w, status, msg)
		return
	}
	writeJSON(w, http.StatusOK, PlanRevision(req))
}

// RenderEnv validates and deterministically renders a 0600-ready .env payload.
func RenderEnv(req RenderEnvRequest) (RenderEnvResponse, error) {
	stackID := strings.TrimSpace(req.StackID)
	if !isValidSlugID(stackID) {
		return RenderEnvResponse{}, errors.New("invalid stack_id")
	}
	if len(req.Env) > MaxEnvVars {
		return RenderEnvResponse{}, errors.New("env exceeds maximum variable count")
	}
	explicitSecret := make(map[string]bool, len(req.SecretKeys))
	for _, sk := range req.SecretKeys {
		if !envKeyPattern.MatchString(sk) {
			return RenderEnvResponse{}, errors.New("invalid secret_keys entry")
		}
		explicitSecret[sk] = true
	}

	keys := sortedKeys(req.Env)
	var rendered strings.Builder
	var preview strings.Builder
	rendered.WriteString(`SYNAPSE_STACK_ID="`)
	rendered.WriteString(stackID)
	rendered.WriteString("\"\n")
	preview.WriteString(`SYNAPSE_STACK_ID="`)
	preview.WriteString(stackID)
	preview.WriteString("\"\n")

	secretList := make([]string, 0)
	for _, key := range keys {
		if !envKeyPattern.MatchString(key) {
			return RenderEnvResponse{}, errors.New("invalid environment variable key")
		}
		if forbiddenEnvKeys[key] {
			return RenderEnvResponse{}, errors.New("forbidden environment variable key")
		}
		val := req.Env[key]
		if hasControlOrInvalidUTF8(val) {
			return RenderEnvResponse{}, errors.New("environment variable value contains forbidden control characters or invalid UTF-8")
		}
		escaped := escapeDotEnvValue(val)
		rendered.WriteString(key)
		rendered.WriteString(`="`)
		rendered.WriteString(escaped)
		rendered.WriteString("\"\n")

		isSecret := explicitSecret[key] || isSecretLikeEnvKey(key) || containsHighConfidenceSecret(val)
		preview.WriteString(key)
		preview.WriteString(`="`)
		if isSecret {
			preview.WriteString(RedactedPlaceholder)
			secretList = append(secretList, key)
		} else {
			preview.WriteString(scrubHighConfidenceSecrets(escaped))
		}
		preview.WriteString("\"\n")
	}

	renderedStr := rendered.String()
	sum := sha256.Sum256([]byte(renderedStr))
	return RenderEnvResponse{
		OK:                 true,
		StackID:            stackID,
		RenderedEnv:        renderedStr,
		EnvSHA256:          hex.EncodeToString(sum[:]),
		InjectedSecretKeys: secretList,
		ScrubbedPreview:    preview.String(),
	}, nil
}

func escapeDotEnvValue(val string) string {
	var b strings.Builder
	b.Grow(len(val))
	for i := 0; i < len(val); i++ {
		switch val[i] {
		case '\\', '"', '$':
			b.WriteByte('\\')
			b.WriteByte(val[i])
		default:
			b.WriteByte(val[i])
		}
	}
	return b.String()
}

// PlanRevision computes a deterministic desired-vs-current revision plan.
func PlanRevision(req PlanRevisionRequest) PlanRevisionResponse {
	resp := PlanRevisionResponse{
		OK:                true,
		StackID:           strings.TrimSpace(req.StackID),
		Action:            "invalid",
		AddedServices:     []string{},
		UpdatedServices:   []string{},
		RemovedServices:   []string{},
		UnchangedServices: []string{},
		Issues:            []ValidationIssue{},
	}
	if !isValidSlugID(resp.StackID) {
		resp.Issues = append(resp.Issues, ValidationIssue{Severity: "error", Code: "invalid_stack_id", Field: "stack_id", Message: "invalid stack_id"})
		resp.Summary = "invalid stack_id"
		return resp
	}
	action := strings.ToLower(strings.TrimSpace(req.Action))
	if action == "" {
		action = "deploy"
	}
	if action != "deploy" && action != "remove" {
		resp.Issues = append(resp.Issues, ValidationIssue{Severity: "error", Code: "invalid_action", Field: "action", Message: "action must be deploy or remove"})
		resp.Summary = "invalid revision action"
		return resp
	}
	if req.DesiredEnvSHA256 != "" && !sha256HexPattern.MatchString(req.DesiredEnvSHA256) {
		resp.Issues = append(resp.Issues, ValidationIssue{Severity: "error", Code: "invalid_env_sha256", Field: "desired_env_sha256", Message: "desired_env_sha256 must be 64 lowercase hex characters"})
		resp.Summary = "invalid desired_env_sha256"
		return resp
	}
	if req.CurrentEnvSHA256 != "" && !sha256HexPattern.MatchString(req.CurrentEnvSHA256) {
		resp.Issues = append(resp.Issues, ValidationIssue{Severity: "error", Code: "invalid_env_sha256", Field: "current_env_sha256", Message: "current_env_sha256 must be 64 lowercase hex characters"})
		resp.Summary = "invalid current_env_sha256"
		return resp
	}

	var currentSpec *ComposeSpec
	if strings.TrimSpace(req.CurrentCompose) != "" {
		parsedCur, _, err := ParseComposeSpec(req.CurrentCompose)
		if err == nil && parsedCur != nil {
			currentSpec = parsedCur
			if raw, merr := json.Marshal(parsedCur); merr == nil {
				sum := sha256.Sum256(raw)
				resp.CurrentSHA256 = hex.EncodeToString(sum[:])
			}
		}
	}

	if action == "remove" {
		if currentSpec != nil {
			resp.RemovedServices = sortedServiceNames(currentSpec.Services)
		}
		resp.Valid = true
		resp.Action = "remove"
		resp.RequiresCheckpoint = true
		resp.RequiredAutonomyTier = AutonomyTier3Supervised
		resp.Summary = fmt.Sprintf("remove stack %s (%d service(s))", resp.StackID, len(resp.RemovedServices))
		return resp
	}

	desiredVal := ValidateCompose(ValidateComposeRequest{Compose: req.DesiredCompose, Filename: req.Filename, Policy: req.Policy})
	resp.Issues = append(resp.Issues, desiredVal.Issues...)
	resp.DesiredSHA256 = desiredVal.NormalizedSHA256
	if !desiredVal.Valid || desiredVal.Spec == nil {
		resp.Summary = "desired compose specification is invalid"
		return resp
	}

	resp.Valid = true
	resp.EnvChanged = req.DesiredEnvSHA256 != req.CurrentEnvSHA256
	diffServices(desiredVal.Spec, currentSpec, &resp)

	switch {
	case currentSpec == nil:
		resp.Action = "create"
	case len(resp.AddedServices) == 0 && len(resp.UpdatedServices) == 0 && len(resp.RemovedServices) == 0 && !resp.EnvChanged:
		resp.Action = "noop"
	default:
		resp.Action = "update"
	}

	if resp.Action == "noop" {
		resp.RequiresCheckpoint = false
		resp.RequiredAutonomyTier = AutonomyTier2WorkspaceJail
		resp.Summary = fmt.Sprintf("stack %s has no changes", resp.StackID)
		return resp
	}

	resp.RequiresCheckpoint = true
	resp.RequiredAutonomyTier = AutonomyTier2WorkspaceJail
	if desiredVal.HasBindMounts || desiredVal.HasHostPorts || len(resp.RemovedServices) > 0 {
		resp.RequiredAutonomyTier = AutonomyTier3Supervised
	}
	resp.Summary = fmt.Sprintf("%s stack %s: +%d ~%d -%d env_changed=%t tier=%s",
		resp.Action, resp.StackID, len(resp.AddedServices), len(resp.UpdatedServices), len(resp.RemovedServices), resp.EnvChanged, resp.RequiredAutonomyTier)
	return resp
}

func diffServices(desired, current *ComposeSpec, resp *PlanRevisionResponse) {
	if current == nil {
		resp.AddedServices = sortedServiceNames(desired.Services)
		return
	}
	for _, name := range sortedServiceNames(desired.Services) {
		curSvc, exists := current.Services[name]
		if !exists {
			resp.AddedServices = append(resp.AddedServices, name)
			continue
		}
		dRaw, _ := json.Marshal(desired.Services[name])
		cRaw, _ := json.Marshal(curSvc)
		if string(dRaw) == string(cRaw) {
			resp.UnchangedServices = append(resp.UnchangedServices, name)
		} else {
			resp.UpdatedServices = append(resp.UpdatedServices, name)
		}
	}
	for _, name := range sortedServiceNames(current.Services) {
		if _, exists := desired.Services[name]; !exists {
			resp.RemovedServices = append(resp.RemovedServices, name)
		}
	}
	sort.Strings(resp.AddedServices)
	sort.Strings(resp.UpdatedServices)
	sort.Strings(resp.RemovedServices)
	sort.Strings(resp.UnchangedServices)
}
