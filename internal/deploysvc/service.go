package deploysvc

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"reflect"
	"regexp"
	"sort"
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
	// DefaultModuleCallTimeout is the per-request timeout when calling modules/deploy.
	DefaultModuleCallTimeout = 10 * time.Second
	maxJSONBodyBytes         = 1 << 20
	maxActorRunes            = 128
	maxPipelineNameRunes     = 120
	maxSummaryRunes          = 512
	maxReasonRunes           = 280
	maxArtifactRefLen        = 512
	maxExpectedBodyRunes     = 256
	minProbeTimeoutMS        = 500
	maxProbeTimeoutMS        = 15000
	maxSampleCount           = 5
)

var (
	// ErrInvalidInput indicates malformed caller parameters or JSON payloads.
	ErrInvalidInput = errors.New("deploy: invalid input")
	// ErrNotFound indicates a requested pipeline or release does not exist.
	ErrNotFound = store.ErrNotFound
	// ErrConflict indicates a duplicate ID or mutation attempted while deploying.
	ErrConflict = store.ErrConflict
	// ErrCapacity indicates a hard SQLite storage ceiling was reached.
	ErrCapacity = store.ErrCapacityExceeded
	// ErrModuleUnavailable indicates modules/deploy is stopped, unreachable, or circuit-open (Z5).
	ErrModuleUnavailable = errors.New("deploy: module unavailable")
	// ErrValidationFailed indicates rollout specification failed module guardrails.
	ErrValidationFailed = errors.New("deploy: rollout validation failed")
	// ErrApprovalRequired indicates TIER_3_SUPERVISED execution lacks an ApprovalID (ADR-002).
	ErrApprovalRequired = errors.New("deploy: approval required for TIER_3_SUPERVISED operation")
	// ErrTopologySignatureInvalid indicates missing or invalid topology bundle HMAC signature.
	ErrTopologySignatureInvalid = errors.New("deploy: topology signature invalid")
	// ErrTargetsUnavailable indicates target execution nodes are unavailable.
	ErrTargetsUnavailable = errors.New("deploy: target nodes unavailable")
	// ErrCheckpointFailed indicates Pre-Flight Checkpoint creation failed or is unavailable (ADR-004).
	ErrCheckpointFailed = errors.New("deploy: pre-flight checkpoint failed")
	// ErrSubkeyUnavailable indicates per-project HMAC subkey derivation failed or returned short key.
	ErrSubkeyUnavailable = errors.New("deploy: subkey unavailable")
	// ErrNoRollbackBaseline indicates no valid baseline release exists for rollback.
	ErrNoRollbackBaseline = errors.New("deploy: no rollback baseline available")
	// ErrRollbackFailed indicates an automatic or manual rollback apply/verify failed.
	ErrRollbackFailed = errors.New("deploy: rollback failed")

	slugPattern      = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
	sha256HexPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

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

// SecretStore provides read-only Vault access for two-layer project secret scrubbing.
type SecretStore interface {
	ListKeys(ctx context.Context, scope string) ([]string, error)
	Get(ctx context.Context, purpose, scope, key string) ([]byte, error)
}

// SubkeyDeriver derives per-project 32-byte HMAC topology keys without importing internal/vault.
type SubkeyDeriver interface {
	DeriveSubkey(purpose string) ([]byte, error)
}

// CheckpointCoordinator captures Pre-Flight Checkpoints before mutating target rollouts (ADR-004).
// Adapters backed by opsguard.CreateCheckpoint must pass Kind: "manual" and omit rollback_cmd.
type CheckpointCoordinator interface {
	CreatePreFlightCheckpoint(ctx context.Context, projectID, nodeID, title, summary string, files []string) (checkpointID string, err error)
}

// TargetApplyRequest carries release artifact details to an injectable TargetApplier.
type TargetApplyRequest struct {
	PipelineID     string
	ProjectID      string
	Environment    string
	ReleaseID      string
	Stage          string
	ArtifactRef    string
	ArtifactSHA256 string
	TargetNodes    []string
	IsRollback     bool
}

// TargetApplier isolates external target node release application (zero os/exec in deploysvc).
type TargetApplier interface {
	TargetsAvailable(ctx context.Context, nodes []string) bool
	ApplyRelease(ctx context.Context, req TargetApplyRequest) error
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

// Config wires dependencies into a Core deploysvc.Service instance.
type Config struct {
	Store        *store.Store
	Audit        Audit
	Outbox       Outbox
	ModuleCaller ModuleCaller
	Secrets      SecretStore
	Subkeys      SubkeyDeriver
	Checkpoints  CheckpointCoordinator
	Applier      TargetApplier
	Clock        Clock
	CallTimeout  time.Duration
}

// Service coordinates secret-free SQLite deploy pipelines, module.v1 planning/probing/drift/rollback
// evaluation, per-project HMAC topology verification, Pre-Flight Checkpoints, and durable events.
type Service struct {
	store       *store.Store
	audit       Audit
	outbox      Outbox
	caller      ModuleCaller
	secrets     SecretStore
	subkeys     SubkeyDeriver
	checkpoints CheckpointCoordinator
	applier     TargetApplier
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

// New validates required dependencies and constructs a Core deploysvc.Service.
func New(cfg Config) (*Service, error) {
	if cfg.Store == nil || isNilInterface(cfg.Audit) || isNilInterface(cfg.Outbox) {
		return nil, errors.New("deploy: store, audit, and outbox are required")
	}
	caller := cfg.ModuleCaller
	if isNilInterface(caller) {
		caller = nil
	}
	secrets := cfg.Secrets
	if isNilInterface(secrets) {
		secrets = nil
	}
	subkeys := cfg.Subkeys
	if isNilInterface(subkeys) {
		subkeys = nil
	}
	if subkeys == nil && secrets != nil {
		if d, ok := secrets.(SubkeyDeriver); ok && !isNilInterface(d) {
			subkeys = d
		}
	}
	checkpoints := cfg.Checkpoints
	if isNilInterface(checkpoints) {
		checkpoints = nil
	}
	applier := cfg.Applier
	if isNilInterface(applier) {
		applier = nil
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
		subkeys:     subkeys,
		checkpoints: checkpoints,
		applier:     applier,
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

// ModuleAvailable reports whether modules/deploy is healthy/degraded and circuit-closed (Z5).
func (s *Service) ModuleAvailable(ctx context.Context) bool {
	if isNilInterface(s.caller) {
		return false
	}
	m, err := s.caller.GetModule(ctx, ModuleName)
	return err == nil && (m.Status == "healthy" || m.Status == "degraded") && m.CircuitState != "open"
}

// TargetsAvailable reports whether target nodes are reachable via the injected TargetApplier.
func (s *Service) TargetsAvailable(ctx context.Context, nodes []string) bool {
	if s == nil || isNilInterface(s.applier) || len(nodes) == 0 {
		return false
	}
	cleanNodes := make([]string, 0, len(nodes))
	for _, n := range nodes {
		clean, err := validateSlug(n)
		if err != nil {
			return false
		}
		cleanNodes = append(cleanNodes, clean)
	}
	return s.applier.TargetsAvailable(ctx, cleanNodes)
}

func stamp(t time.Time) string { return t.UTC().Format(time.RFC3339Nano) }

func hasControl(s string) bool {
	return !utf8.ValidString(s) || strings.ContainsFunc(s, unicode.IsControl)
}

func validateSlug(raw string) (string, error) {
	if hasControl(raw) || raw != strings.TrimSpace(raw) {
		return "", ErrInvalidInput
	}
	if !slugPattern.MatchString(raw) || strings.Contains(raw, "..") {
		return "", ErrInvalidInput
	}
	return raw, nil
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

func normalizeCallerTier(raw string) (string, error) {
	if hasControl(raw) {
		return "", ErrInvalidInput
	}
	clean := strings.TrimSpace(raw)
	if clean == "" {
		return AutonomyTier2WorkspaceJail, nil
	}
	switch clean {
	case AutonomyTier2WorkspaceJail, AutonomyTier3Supervised:
		return clean, nil
	default:
		return "", ErrInvalidInput
	}
}

func containsHighConfidenceSecret(v string) bool {
	for _, pat := range []*regexp.Regexp{pemBlockPattern, pemLinePattern, synTokenPattern, ghTokenPattern, skTokenPattern, akiaTokenPattern} {
		if pat.MatchString(v) {
			return true
		}
	}
	return false
}

func generateID(prefix string) (string, error) {
	var buf [8]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", err
	}
	return prefix + "-" + hex.EncodeToString(buf[:]), nil
}

func (s *Service) resolveKnownProjectSecrets(ctx context.Context, projectID string) []string {
	if isNilInterface(s.secrets) || projectID == "" {
		return nil
	}
	keys, err := s.secrets.ListKeys(ctx, projectID)
	if err != nil {
		return nil
	}
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		plain, gerr := s.secrets.Get(ctx, PurposeProjectSecrets, projectID, k)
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
