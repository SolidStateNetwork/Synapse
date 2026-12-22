package stackssvc

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/SolidStateNetwork/Synapse/internal/audit"
	"github.com/SolidStateNetwork/Synapse/internal/events"
	"github.com/SolidStateNetwork/Synapse/internal/store"
)

const (
	// DefaultModuleCallTimeout is the per-request timeout when calling modules/stacks.
	DefaultModuleCallTimeout = 10 * time.Second
	maxJSONBodyBytes         = 1 << 20
	maxActorRunes            = 128
	maxStackNameRunes        = 120
	maxRepoURLLen            = 300
	maxEnvVars               = 128
)

var (
	// ErrInvalidInput indicates malformed caller parameters or JSON payloads.
	ErrInvalidInput = errors.New("stacks: invalid input")
	// ErrNotFound indicates a requested stack or revision does not exist.
	ErrNotFound = store.ErrNotFound
	// ErrConflict indicates a duplicate stack or webhook hash collision.
	ErrConflict = store.ErrConflict
	// ErrCapacity indicates a hard SQLite storage ceiling was reached.
	ErrCapacity = store.ErrCapacityExceeded
	// ErrModuleUnavailable indicates modules/stacks is stopped, unreachable, or circuit-open (Z5).
	ErrModuleUnavailable = errors.New("stacks: module unavailable")
	// ErrValidationFailed indicates Compose spec failed stateless module guardrails.
	ErrValidationFailed = errors.New("stacks: compose validation failed")
	// ErrMissingEnvVar indicates a Compose-referenced variable is missing from env and Vault.
	ErrMissingEnvVar = errors.New("stacks: missing referenced environment variable")
	// ErrApprovalRequired indicates TIER_3_SUPERVISED execution lacks an ApprovalID (ADR-002).
	ErrApprovalRequired = errors.New("stacks: approval required for TIER_3_SUPERVISED operation")
	// ErrDockerUnavailable indicates the optional external Docker Engine is absent (ADR-010, N7).
	ErrDockerUnavailable = errors.New("stacks: docker engine unavailable")
	// ErrCheckpointFailed indicates Pre-Flight Checkpoint creation failed or is unavailable (ADR-004).
	ErrCheckpointFailed = errors.New("stacks: pre-flight checkpoint failed")
	// ErrSecretsUnavailable indicates the Vault SecretStore is missing or returned an error.
	ErrSecretsUnavailable = errors.New("stacks: secret store unavailable")
	// ErrWebhookUnauthorized indicates a missing, invalid, disabled, or rotated webhook token.
	ErrWebhookUnauthorized = errors.New("stacks: webhook token unauthorized")
	// ErrPathViolation indicates a symlink escape or unsafe filesystem path.
	ErrPathViolation = errors.New("stacks: path violates jail")

	stackSlugPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)
	envKeyPattern    = regexp.MustCompile(`^[A-Z_][A-Z0-9_]{0,127}$`)

	secretKeyMarkers = []string{
		"PASSWORD", "PASSWD", "SECRET", "TOKEN",
		"API_KEY", "PRIVATE_KEY", "ACCESS_KEY", "SIGNING_KEY", "WEBHOOK_KEY",
	}

	forbiddenEnvKeys = map[string]bool{
		"SYNAPSE_STACK_ID": true, "LD_PRELOAD": true, "LD_LIBRARY_PATH": true,
		"LD_AUDIT": true, "LD_DEBUG": true, "PATH": true,
		"IFS": true, "BASH_ENV": true, "ENV": true, "PROMPT_COMMAND": true,
	}

	pemBlockPattern  = regexp.MustCompile(`(?s)-----[B]EGIN (?:[A-Z0-9]+ )*PRIVATE [K]EY-----.*?-----[E]ND (?:[A-Z0-9]+ )*PRIVATE [K]EY-----`)
	pemLinePattern   = regexp.MustCompile(`-----(?:[B]EGIN|[E]ND) (?:[A-Z0-9]+ )*PRIVATE [K]EY-----`)
	bearerPattern    = regexp.MustCompile(`(?i)\bBearer\s+([A-Za-z0-9._~+/=-]{6,})`)
	synTokenPattern  = regexp.MustCompile(`\bsyn_(?:setup|join|sess|mcp|git|whk)_[A-Za-z0-9._~+/=-]{3,}`)
	ghTokenPattern   = regexp.MustCompile(`\b(?:[g]hp_[A-Za-z0-9_]{8,}|github_pat_[A-Za-z0-9_]{8,})\b`)
	skTokenPattern   = regexp.MustCompile(`\b[s]k-(?:proj-|ant-|live-|test-)?[A-Za-z0-9_-]{8,}\b`)
	akiaTokenPattern = regexp.MustCompile(`\b[A]KIA[0-9A-Z]{16}\b`)
	kvSecretPattern  = regexp.MustCompile(`(?i)(^|[\s"'({\[,?;&])([A-Za-z0-9_.-]*?(?:password|passwd|secret|token|api[-_]key))(["']?\s*[:=]\s*)(?:"([^"]+)"|'([^']+)'|(\[REDACTED_SECRET\]|[^\s&"',;}\]]+))`)
)

// ModuleCaller is satisfied by internal/modules.Supervisor; nil-safe for offline reads.
type ModuleCaller interface {
	GetModule(ctx context.Context, name string) (store.ModuleStateRecord, error)
	CallJSONWithTimeout(ctx context.Context, module, method, path string, req, resp any, timeout time.Duration) error
}

// SecretStore matches *vault.Vault Set/Get/Delete/ListKeys without importing internal/vault.
type SecretStore interface {
	Set(ctx context.Context, purpose, scope, key string, plaintext []byte) error
	Get(ctx context.Context, purpose, scope, key string) ([]byte, error)
	Delete(ctx context.Context, scope, key string) error
	ListKeys(ctx context.Context, scope string) ([]string, error)
}

// CheckpointCoordinator captures Pre-Flight Checkpoints before mutating writes or applies (ADR-004).
// Adapters backed by opsguard.CreateCheckpoint must pass Kind: "manual" and omit rollback_cmd.
type CheckpointCoordinator interface {
	CreatePreFlightCheckpoint(ctx context.Context, projectID, nodeID, title, summary string, files []string) (checkpointID string, err error)
}

// StackApplyRequest carries the staged compose file and 0600 .env path into RuntimeRunner.
type StackApplyRequest struct {
	StackID     string
	ProjectID   string
	NodeID      string
	Filename    string
	ComposeText string
	EnvFilePath string
	Action      string
}

// RuntimeRunner isolates optional external Docker Engine execution (ADR-010, ADR-018, N4, N7).
type RuntimeRunner interface {
	DockerAvailable(ctx context.Context, nodeID string) bool
	InspectContainers(ctx context.Context, nodeID, stackID string) ([]ContainerStatus, error)
	ApplyStack(ctx context.Context, req StackApplyRequest) error
	RemoveStack(ctx context.Context, nodeID, stackID string) error
}

// Outbox publishes durable secret-free events into the Core SQLite outbox.
type Outbox interface {
	Publish(ctx context.Context, in events.PublishInput) (*events.Event, bool, error)
}

// Audit appends SHA-256 hash-chained records to SQLite audit_logs.
type Audit interface {
	Append(ctx context.Context, in audit.EntryInput) (*audit.Entry, error)
}

// Clock provides deterministic UTC timestamps for runtime and tests.
type Clock func() time.Time

// Config wires dependencies into a Core stackssvc.Service instance.
type Config struct {
	Store        *store.Store
	Audit        Audit
	Outbox       Outbox
	ModuleCaller ModuleCaller
	Secrets      SecretStore
	Checkpoints  CheckpointCoordinator
	Runtime      RuntimeRunner
	DataDir      string
	Clock        Clock
	CallTimeout  time.Duration
}

// CreateStackInput defines secret-free fields for creating a stack definition.
type CreateStackInput struct {
	ID           string            `json:"id"`
	ProjectID    string            `json:"project_id"`
	NodeID       string            `json:"node_id"`
	Name         string            `json:"name"`
	Filename     string            `json:"filename,omitempty"`
	RepoURL      string            `json:"repo_url,omitempty"`
	Branch       string            `json:"branch,omitempty"`
	ComposePath  string            `json:"compose_path,omitempty"`
	Policy       *ValidationPolicy `json:"policy,omitempty"`
	NonSecretEnv map[string]string `json:"non_secret_env,omitempty"`
}

// UpdateStackInput defines mutable secret-free fields for updating a stack definition.
type UpdateStackInput struct {
	Name         *string           `json:"name,omitempty"`
	Filename     *string           `json:"filename,omitempty"`
	RepoURL      *string           `json:"repo_url,omitempty"`
	Branch       *string           `json:"branch,omitempty"`
	ComposePath  *string           `json:"compose_path,omitempty"`
	Policy       *ValidationPolicy `json:"policy,omitempty"`
	NonSecretEnv map[string]string `json:"non_secret_env,omitempty"`
}

// Service coordinates secret-free SQLite stack definitions, Vault-backed env secrets,
// module.v1 validation/planning/env rendering, Pre-Flight Checkpoints, atomic 0600 .env
// staging, status transitions, webhook redeploys, and legacy GitStacks.json imports.
type Service struct {
	store       *store.Store
	audit       Audit
	outbox      Outbox
	caller      ModuleCaller
	secrets     SecretStore
	checkpoints CheckpointCoordinator
	runtime     RuntimeRunner
	dataDir     string
	clock       Clock
	callTimeout time.Duration

	mu sync.Mutex
}

func isNilInterface(v any) bool {
	if v == nil {
		return true
	}
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Ptr, reflect.Interface, reflect.Map, reflect.Slice, reflect.Chan, reflect.Func:
		return rv.IsNil()
	default:
		return false
	}
}

// New validates required dependencies and constructs a Core stackssvc.Service.
func New(cfg Config) (*Service, error) {
	if cfg.Store == nil || isNilInterface(cfg.Audit) || isNilInterface(cfg.Outbox) {
		return nil, errors.New("stacks: store, audit, and outbox are required")
	}
	caller := cfg.ModuleCaller
	if isNilInterface(caller) {
		caller = nil
	}
	secrets := cfg.Secrets
	if isNilInterface(secrets) {
		secrets = nil
	}
	checkpoints := cfg.Checkpoints
	if isNilInterface(checkpoints) {
		checkpoints = nil
	}
	runtime := cfg.Runtime
	if isNilInterface(runtime) {
		runtime = nil
	}
	dataDir := strings.TrimSpace(cfg.DataDir)
	if dataDir == "" {
		dataDir = cfg.Store.DataDir()
	}
	clock := cfg.Clock
	if clock == nil {
		clock = func() time.Time { return time.Now().UTC() }
	}
	timeout := cfg.CallTimeout
	if timeout <= 0 {
		timeout = DefaultModuleCallTimeout
	}
	return &Service{
		store:       cfg.Store,
		audit:       cfg.Audit,
		outbox:      cfg.Outbox,
		caller:      caller,
		secrets:     secrets,
		checkpoints: checkpoints,
		runtime:     runtime,
		dataDir:     filepath.Clean(dataDir),
		clock:       clock,
		callTimeout: timeout,
	}, nil
}

// DecodeJSON strictly decodes a JSON body capped at 1 MiB, rejecting null, unknown fields, and trailing data.
func DecodeJSON(r io.Reader, dst any) error {
	raw, err := io.ReadAll(io.LimitReader(r, maxJSONBodyBytes+1))
	if err != nil || len(raw) > maxJSONBodyBytes {
		return ErrInvalidInput
	}
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return ErrInvalidInput
	}
	dec := json.NewDecoder(strings.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return ErrInvalidInput
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return ErrInvalidInput
	}
	return nil
}

func stamp(t time.Time) string { return t.UTC().Format(time.RFC3339Nano) }

func hasControl(s string) bool {
	return !utf8.ValidString(s) || strings.ContainsFunc(s, unicode.IsControl)
}

func validateSlug(raw string) (string, error) {
	if hasControl(raw) || raw != strings.TrimSpace(raw) {
		return "", ErrInvalidInput
	}
	if !stackSlugPattern.MatchString(raw) || strings.Contains(raw, "..") {
		return "", ErrInvalidInput
	}
	return raw, nil
}

func validateRelativePath(raw, fallback string) (string, error) {
	if hasControl(raw) {
		return "", ErrInvalidInput
	}
	clean := strings.TrimSpace(raw)
	if clean == "" {
		return fallback, nil
	}
	if strings.HasPrefix(clean, "/") || strings.HasPrefix(clean, "\\") || strings.Contains(clean, "..") {
		return "", ErrInvalidInput
	}
	return filepath.ToSlash(filepath.Clean(clean)), nil
}

func validateActor(raw string) (string, error) {
	if hasControl(raw) {
		return "", ErrInvalidInput
	}
	clean := strings.TrimSpace(raw)
	if clean == "" || utf8.RuneCountInString(clean) > maxActorRunes {
		return "", ErrInvalidInput
	}
	return clean, nil
}

func validateNonSecretEnv(env map[string]string) (map[string]string, error) {
	if len(env) > maxEnvVars {
		return nil, ErrInvalidInput
	}
	out := make(map[string]string, len(env))
	for k, v := range env {
		if hasControl(k) || hasControl(v) || !envKeyPattern.MatchString(k) || forbiddenEnvKeys[k] {
			return nil, ErrInvalidInput
		}
		if isSecretLikeEnvKey(k) || containsHighConfidenceSecret(v) {
			return nil, ErrInvalidInput
		}
		out[k] = v
	}
	return out, nil
}

func isSecretLikeEnvKey(key string) bool {
	upper := strings.ToUpper(strings.TrimSpace(key))
	for _, marker := range secretKeyMarkers {
		if strings.Contains(upper, marker) {
			return true
		}
	}
	return false
}

func containsHighConfidenceSecret(v string) bool {
	for _, pat := range []*regexp.Regexp{pemBlockPattern, pemLinePattern, synTokenPattern, ghTokenPattern, skTokenPattern, akiaTokenPattern} {
		if pat.MatchString(v) {
			return true
		}
	}
	return false
}

func stripRepoURLUserinfo(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || len(trimmed) > maxRepoURLLen {
		return ""
	}
	if strings.Contains(trimmed, "://") {
		parsed, err := url.Parse(trimmed)
		if err != nil || parsed.Host == "" {
			if scheme, rest, ok := strings.Cut(trimmed, "://"); ok {
				if _, afterAt, hasAt := strings.Cut(rest, "@"); hasAt {
					return scrubText(scheme+"://"+afterAt, nil)
				}
			}
			return scrubText(trimmed, nil)
		}
		parsed.User = nil
		parsed.RawQuery = ""
		parsed.Fragment = ""
		return scrubText(parsed.String(), nil)
	}
	if beforeAt, afterAt, hasAt := strings.Cut(trimmed, "@"); hasAt && strings.Contains(beforeAt, ":") {
		return scrubText(afterAt, nil)
	}
	return scrubText(trimmed, nil)
}

func generateID(prefix string) (string, error) {
	var buf [8]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", err
	}
	return prefix + "-" + hex.EncodeToString(buf[:]), nil
}

func vaultScopeForStack(stackID string) string {
	return "stacks:" + stackID
}

// ModuleAvailable reports whether modules/stacks is supervised, healthy/degraded, and circuit-closed (Z5).
func (s *Service) ModuleAvailable(ctx context.Context) bool {
	if isNilInterface(s.caller) {
		return false
	}
	m, err := s.caller.GetModule(ctx, ModuleName)
	return err == nil && (m.Status == "healthy" || m.Status == "degraded") && m.CircuitState != "open"
}

// DockerAvailable reports whether the optional external Docker Engine is available for nodeID (ADR-010, N7).
func (s *Service) DockerAvailable(ctx context.Context, nodeID string) bool {
	if isNilInterface(s.runtime) {
		return false
	}
	cleanNode, err := validateSlug(nodeID)
	if err != nil {
		return false
	}
	return s.runtime.DockerAvailable(ctx, cleanNode)
}

func (s *Service) auditAction(ctx context.Context, actor, action, target, status, summary string, details map[string]any) {
	_, _ = s.audit.Append(ctx, audit.EntryInput{
		Timestamp: s.clock().UTC(),
		Actor:     actor,
		Action:    action,
		Target:    target,
		Status:    status,
		Summary:   summary,
		Details:   details,
	})
}

func (s *Service) publishEvent(ctx context.Context, topic, idemKey string, payload map[string]any) {
	_, _, _ = s.outbox.Publish(ctx, events.PublishInput{
		Topic:          topic,
		IdempotencyKey: idemKey,
		Payload:        payload,
	})
}
