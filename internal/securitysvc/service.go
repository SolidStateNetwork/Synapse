// Package securitysvc coordinates secret-free security SQLite state,
// Vault-backed CrowdSec LAPI credentials, module.v1 planning and evaluation,
// Pre-Flight Checkpoints, anti-lockout-guarded blocklist application, and
// alertsvc-compatible outbox events without importing modules/* or internal/vault.
package securitysvc

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/SolidStateNetwork/Synapse/internal/audit"
	"github.com/SolidStateNetwork/Synapse/internal/store"
)

const (
	maxActorRunes  = 128
	maxReasonRunes = 240
	maxTenantBytes = 64
)

var slugPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

// Config wires dependencies into a Core securitysvc.Service.
type Config struct {
	Store                 *store.Store
	Audit                 Audit
	Outbox                Outbox
	ModuleCaller          ModuleCaller
	Secrets               SecretStore
	Checkpoints           CheckpointCoordinator
	Applier               SecurityApplier
	AllowLoopbackLAPIHTTP bool
	Now                   Clock
}

// Service coordinates secret-free security SQLite state, Vault-backed CrowdSec LAPI creds,
// module.v1 calls, Pre-Flight Checkpoints, and alertsvc-compatible outbox events.
type Service struct {
	store                 *store.Store
	audit                 Audit
	outbox                Outbox
	caller                ModuleCaller
	secrets               SecretStore
	checkpoints           CheckpointCoordinator
	applier               SecurityApplier
	allowLoopbackLAPIHTTP bool
	now                   Clock
	lapiMu                sync.Mutex
	blocklistMu           sync.Mutex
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

// New validates required dependencies and constructs a Core securitysvc.Service.
func New(cfg Config) (*Service, error) {
	if cfg.Store == nil || isNilInterface(cfg.Audit) || isNilInterface(cfg.Outbox) {
		return nil, errors.New("security: store, audit, and outbox are required")
	}
	caller, secrets, checkpoints, applier := cfg.ModuleCaller, cfg.Secrets, cfg.Checkpoints, cfg.Applier
	if isNilInterface(caller) {
		caller = nil
	}
	if isNilInterface(secrets) {
		secrets = nil
	}
	if isNilInterface(checkpoints) {
		checkpoints = nil
	}
	if isNilInterface(applier) {
		applier = nil
	}
	now := cfg.Now
	if now == nil {
		now = func() time.Time { return time.Now().UTC() }
	}
	return &Service{
		store: cfg.Store, audit: cfg.Audit, outbox: cfg.Outbox, caller: caller,
		secrets: secrets, checkpoints: checkpoints, applier: applier,
		allowLoopbackLAPIHTTP: cfg.AllowLoopbackLAPIHTTP, now: now,
	}, nil
}

func (s *Service) nowUTC() time.Time {
	return s.now().UTC()
}

func (s *Service) nowRFC3339() string {
	return s.nowUTC().Format(time.RFC3339)
}

// ModuleAvailable reports whether modules/security is healthy/degraded with a non-open circuit breaker.
func (s *Service) ModuleAvailable(ctx context.Context) bool {
	if s.caller == nil {
		return false
	}
	rec, err := s.caller.GetModule(ctx, ModuleName)
	return err == nil && (rec.Status == "healthy" || rec.Status == "degraded") && rec.CircuitState != "open"
}

// ApplierAvailable reports whether the configured security applier can reach nodeID.
func (s *Service) ApplierAvailable(ctx context.Context, nodeID string) bool {
	if s.applier == nil {
		return false
	}
	return s.applier.ApplierAvailable(ctx, defaultStr(strings.TrimSpace(nodeID), "local-node"))
}

// Status returns offline-safe readiness and SQLite resource counts.
func (s *Service) Status(ctx context.Context, nodeID string) (StatusOverview, error) {
	out := StatusOverview{
		ModuleAvailable:  s.ModuleAvailable(ctx),
		ApplierAvailable: s.ApplierAvailable(ctx, nodeID),
	}
	queries := []struct {
		sql string
		dst *int
	}{
		{`SELECT count(*) FROM security_lapi_targets`, &out.LAPITargetCount},
		{`SELECT count(*) FROM security_fim_baselines`, &out.FIMBaselineCount},
		{`SELECT count(*) FROM security_findings WHERE status='open'`, &out.OpenFindingCount},
		{`SELECT count(*) FROM security_blocklist_entries`, &out.BlocklistCount},
		{`SELECT count(*) FROM security_audit_scores`, &out.ScoreCount},
	}
	for _, q := range queries {
		if err := s.store.ReaderDB().QueryRowContext(ctx, q.sql).Scan(q.dst); err != nil {
			return StatusOverview{}, err
		}
	}
	return out, nil
}

func (s *Service) callModule(ctx context.Context, path string, req, resp any, timeout time.Duration) error {
	if !s.ModuleAvailable(ctx) {
		return ErrModuleUnavailable
	}
	if timeout <= 0 {
		timeout = DefaultPlanTimeout
	}
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if err := s.caller.CallJSONWithTimeout(cctx, ModuleName, "POST", path, req, resp, timeout); err != nil {
		return ErrModuleUnavailable
	}
	return nil
}

func hasControl(s string) bool {
	return !utf8.ValidString(s) || strings.ContainsFunc(s, unicode.IsControl)
}

func hasWhitespace(s string) bool {
	return strings.ContainsFunc(s, unicode.IsSpace)
}

func validateSlug(raw string) (string, error) {
	if hasControl(raw) {
		return "", ErrInvalidInput
	}
	clean := strings.TrimSpace(raw)
	if !slugPattern.MatchString(clean) || strings.Contains(clean, "..") {
		return "", ErrInvalidInput
	}
	return clean, nil
}

func validateTenantID(raw string) (string, error) {
	if hasControl(raw) {
		return "", ErrInvalidInput
	}
	clean := defaultStr(strings.TrimSpace(raw), "default")
	if len(clean) > maxTenantBytes {
		return "", ErrInvalidInput
	}
	return clean, nil
}

func validateActor(raw string) (string, error) {
	if hasControl(raw) {
		return "", ErrInvalidInput
	}
	clean := strings.TrimSpace(raw)
	if clean == "" {
		return "system", nil
	}
	if utf8.RuneCountInString(clean) > maxActorRunes {
		return "", ErrInvalidInput
	}
	return clean, nil
}

func validateApprovalAndNode(approvalRaw, nodeRaw string) (approvalID, nodeID string, err error) {
	if hasControl(approvalRaw) || hasControl(nodeRaw) {
		return "", "", ErrInvalidInput
	}
	approvalID = strings.TrimSpace(approvalRaw)
	if len(approvalID) > 128 {
		return "", "", ErrInvalidInput
	}
	nodeID = defaultStr(strings.TrimSpace(nodeRaw), "local-node")
	if _, err := validateSlug(nodeID); err != nil {
		return "", "", ErrInvalidInput
	}
	return approvalID, nodeID, nil
}

func defaultStr(v, fallback string) string {
	if v == "" {
		return fallback
	}
	return v
}

func truncateRunes(s string, maxLen int) string {
	if maxLen <= 0 {
		return ""
	}
	if utf8.RuneCountInString(s) <= maxLen {
		return s
	}
	return string([]rune(s)[:maxLen])
}

func sanitizeSlug(raw string, maxLen int) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(raw)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.' {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	out := b.String()
	for strings.Contains(out, "..") {
		out = strings.ReplaceAll(out, "..", ".")
	}
	out = strings.Trim(out, "-._")
	if out == "" {
		return "item"
	}
	if maxLen > 0 && len(out) > maxLen {
		out = strings.TrimRight(out[:maxLen], "-._")
	}
	if out == "" {
		return "item"
	}
	return out
}

// derivedID constructs a collision-resistant slug ID bounded to 64 characters.
func derivedID(prefix string, parts ...string) string {
	all := make([]string, 0, len(parts)+1)
	all = append(all, prefix)
	all = append(all, parts...)
	joined := strings.Join(all, "-")
	clean := sanitizeSlug(joined, 0)
	if len(clean) <= 64 {
		return clean
	}
	sum := sha256.Sum256([]byte(joined))
	hashSuffix := hex.EncodeToString(sum[:])[:12]
	head := strings.TrimRight(clean[:51], "-._")
	if head == "" {
		head = sanitizeSlug(prefix, 51)
	}
	return head + "-" + hashSuffix
}

func randomIdemSuffix() string {
	var buf [8]byte
	if _, err := rand.Read(buf[:]); err == nil {
		return hex.EncodeToString(buf[:])
	}
	sum := sha256.Sum256([]byte(time.Now().UTC().Format(time.RFC3339Nano)))
	return hex.EncodeToString(sum[:8])
}

func shaPrefix(sum string) string {
	if len(sum) >= 12 {
		return sum[:12]
	}
	return sum
}

func canonicalSHA256(v any) string {
	raw, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func validationErr(violations []string) error {
	if len(violations) == 0 {
		return ErrValidationFailed
	}
	return fmt.Errorf("%w: %s", ErrValidationFailed, strings.Join(violations, ","))
}

func alertSeverityForFinding(sev string) string {
	switch strings.ToLower(strings.TrimSpace(sev)) {
	case "critical":
		return "critical"
	case "high", "medium", "warning":
		return "warning"
	default:
		return "info"
	}
}

func (s *Service) appendAudit(ctx context.Context, actor, action, target, status, projectID, summary string, details map[string]any) {
	vals, cleanup := s.collectProjectSecrets(ctx, projectID)
	defer cleanup()
	safeSummary := scrubWithKnownSecrets(summary, vals)
	cleanDetails := make(map[string]any, len(details))
	for k, v := range details {
		cleanDetails[k] = scrubDetailValue(v, vals)
	}
	_, _ = s.audit.Append(ctx, audit.EntryInput{
		Timestamp: s.nowUTC(), Actor: actor, Action: action, Target: target, Status: status,
		Summary: truncateRunes(safeSummary, maxReasonRunes), Details: cleanDetails,
	})
}

func (s *Service) requireCheckpoint(ctx context.Context, projectID, nodeID, title, summary string, files []string) (string, error) {
	if s.checkpoints == nil {
		return "", ErrCheckpointUnavailable
	}
	id, err := s.checkpoints.CreatePreFlightCheckpoint(ctx, projectID, nodeID, title, summary, files)
	if err != nil || strings.TrimSpace(id) == "" {
		return "", ErrCheckpointUnavailable
	}
	return strings.TrimSpace(id), nil
}
