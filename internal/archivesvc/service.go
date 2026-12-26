package archivesvc

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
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
	maxNameRunes   = 120
	maxTenantBytes = 64
	http413Prefix  = "module HTTP 413:"
	http422Prefix  = "module HTTP 422:"
)

var (
	slugPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

	allowedModuleErrorClasses = map[string]struct{}{
		"invalid_slug":         {},
		"invalid_metric":       {},
		"invalid_window":       {},
		"invalid_bounds":       {},
		"invalid_sample":       {},
		"invalid_key":          {},
		"invalid_timestamp":    {},
		"invalid_digest":       {},
		"invalid_entry":        {},
		"unredacted_secret":    {},
		"clean_room_violation": {},
		"chain_broken":         {},
		"metadata_mismatch":    {},
		"signature_mismatch":   {},
		"digest_mismatch":      {},
		"invalid_label":        {},
		"invalid_drill":        {},
		"invalid_rollup":       {},
		"report_too_large":     {},
	}
)

// Config wires dependencies into a Core archivesvc.Service.
type Config struct {
	Store        *store.Store
	Audit        Audit
	Outbox       Outbox
	ModuleCaller ModuleCaller
	Secrets      SecretStore
	Subkeys      SubkeyDeriver
	DataDir      string
	CallTimeout  time.Duration
	Now          Clock
}

// Service coordinates secret-free archive SQLite state, Vault HKDF signing keys,
// symlink-jailed snapshot persistence, module.v1 calls, and alertsvc-compatible events.
type Service struct {
	store       *store.Store
	audit       Audit
	outbox      Outbox
	caller      ModuleCaller
	secrets     SecretStore
	subkeys     SubkeyDeriver
	dataDir     string
	callTimeout time.Duration
	now         Clock
	policyMu    sync.Mutex
	snapshotMu  sync.Mutex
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

// New validates required dependencies and constructs a Core archivesvc.Service.
func New(cfg Config) (*Service, error) {
	if cfg.Store == nil || isNilInterface(cfg.Audit) || isNilInterface(cfg.Outbox) {
		return nil, errors.New("archive: store, audit, and outbox are required")
	}
	caller, secrets, subkeys := cfg.ModuleCaller, cfg.Secrets, cfg.Subkeys
	if isNilInterface(caller) {
		caller = nil
	}
	if isNilInterface(secrets) {
		secrets = nil
	}
	if isNilInterface(subkeys) {
		subkeys = nil
	}
	if subkeys == nil && secrets != nil {
		if d, ok := secrets.(SubkeyDeriver); ok && !isNilInterface(d) {
			subkeys = d
		}
	}
	dataDir := strings.TrimSpace(cfg.DataDir)
	if dataDir == "" {
		dataDir = cfg.Store.DataDir()
	}
	dataDir = filepath.Clean(dataDir)
	timeout := cfg.CallTimeout
	if timeout <= 0 {
		timeout = DefaultCallTimeout
	}
	now := cfg.Now
	if now == nil {
		now = func() time.Time { return time.Now().UTC() }
	}
	return &Service{
		store:       cfg.Store,
		audit:       cfg.Audit,
		outbox:      cfg.Outbox,
		caller:      caller,
		secrets:     secrets,
		subkeys:     subkeys,
		dataDir:     dataDir,
		callTimeout: timeout,
		now:         now,
	}, nil
}

func (s *Service) nowUTC() time.Time {
	return s.now().UTC()
}

func (s *Service) nowRFC3339() string {
	return s.nowUTC().Format(time.RFC3339)
}

// ModuleAvailable reports whether modules/archive is healthy/degraded with a closed circuit breaker.
func (s *Service) ModuleAvailable(ctx context.Context) bool {
	if s.caller == nil {
		return false
	}
	rec, err := s.caller.GetModule(ctx, ModuleName)
	return err == nil && (rec.Status == "healthy" || rec.Status == "degraded") && rec.CircuitState != "open"
}

// Status returns offline-safe readiness and SQLite counts across all four archive tables.
func (s *Service) Status(ctx context.Context) (StatusOverview, error) {
	out := StatusOverview{ModuleAvailable: s.ModuleAvailable(ctx)}
	queries := []struct {
		sql string
		dst *int
	}{
		{`SELECT count(*) FROM archive_policies`, &out.PolicyCount},
		{`SELECT count(*) FROM archive_rollups`, &out.RollupCount},
		{`SELECT count(*) FROM archive_signed_digests`, &out.DigestCount},
		{`SELECT count(*) FROM archive_compliance_reports`, &out.ReportCount},
	}
	for _, q := range queries {
		if err := s.store.ReaderDB().QueryRowContext(ctx, q.sql).Scan(q.dst); err != nil {
			return StatusOverview{}, err
		}
	}
	return out, nil
}

func (s *Service) deriveSigningKey(tenantID string) ([]byte, error) {
	if isNilInterface(s.subkeys) {
		return nil, ErrSubkeyUnavailable
	}
	key, err := s.subkeys.DeriveSubkey(PurposeArchiveSigningPrefix + tenantID)
	if err != nil {
		return nil, ErrSubkeyUnavailable
	}
	if len(key) < ArchiveKeyBytes || len(key) > MaxSigningKeyBytes {
		clear(key)
		return nil, ErrSubkeyUnavailable
	}
	return key, nil
}

func mapModuleError(err error) error {
	if err == nil {
		return nil
	}
	msg := err.Error()
	if strings.HasPrefix(msg, http413Prefix) {
		return ErrPayloadTooLarge
	}
	if strings.HasPrefix(msg, http422Prefix) {
		rawJSON := strings.TrimSpace(msg[len(http422Prefix):])
		var parsed struct {
			ErrorClass string `json:"error_class"`
		}
		if json.Unmarshal([]byte(rawJSON), &parsed) == nil {
			switch parsed.ErrorClass {
			case "unredacted_secret", "clean_room_violation":
				return ErrCleanRoomViolation
			case "chain_broken":
				return ErrChainBroken
			default:
				if _, ok := allowedModuleErrorClasses[parsed.ErrorClass]; ok {
					return fmt.Errorf("%w: %s", ErrValidationFailed, parsed.ErrorClass)
				}
			}
		}
		return ErrValidationFailed
	}
	return ErrModuleUnavailable
}

func (s *Service) callModule(ctx context.Context, path string, req, resp any) error {
	if !s.ModuleAvailable(ctx) {
		return ErrModuleUnavailable
	}
	cctx, cancel := context.WithTimeout(ctx, s.callTimeout)
	defer cancel()
	if err := s.caller.CallJSONWithTimeout(cctx, ModuleName, "POST", path, req, resp, s.callTimeout); err != nil {
		return mapModuleError(err)
	}
	return nil
}

func hasControl(s string) bool {
	if !utf8.ValidString(s) {
		return true
	}
	for _, r := range s {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return true
		}
	}
	return false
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
	return validateSlug(clean)
}

func (s *Service) validatePolicyTenant(ctx context.Context, policyID, tenantID string) error {
	if policyID == "" {
		return nil
	}
	pol, err := s.store.GetArchivePolicy(ctx, policyID)
	if err != nil {
		return err
	}
	if pol.TenantID != tenantID {
		return ErrInvalidInput
	}
	return nil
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

func isValidMetricKind(kind string) bool {
	switch kind {
	case "cpu_pct", "ram_pct", "disk_pct", "availability_pct", "latency_ms":
		return true
	default:
		return false
	}
}

func isValidWindowKind(kind string) bool {
	switch kind {
	case "hourly", "daily", "monthly":
		return true
	default:
		return false
	}
}

func defaultStr(v, fallback string) string {
	if v == "" {
		return fallback
	}
	return v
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

func generateID(prefix string) string {
	var buf [6]byte
	if _, err := rand.Read(buf[:]); err == nil {
		return prefix + "-" + hex.EncodeToString(buf[:])
	}
	sum := sha256.Sum256([]byte(time.Now().UTC().Format(time.RFC3339Nano)))
	return prefix + "-" + hex.EncodeToString(sum[:6])
}

func (s *Service) appendAudit(ctx context.Context, actor, action, target, status, projectID, summary string, details map[string]any) {
	s.appendAuditWithSecrets(ctx, actor, action, target, status, projectID, summary, details, nil, false)
}

func (s *Service) appendAuditWithSecrets(ctx context.Context, actor, action, target, status, projectID, summary string, details map[string]any, knownSecrets []string, skipVault bool) {
	vals := knownSecrets
	cleanup := func() {}
	if !skipVault && vals == nil {
		vals, cleanup = s.collectProjectSecrets(ctx, projectID)
	}
	defer cleanup()
	safeSummary := scrubWithKnownSecrets(summary, vals)
	cleanDetails := make(map[string]any, len(details))
	for k, v := range details {
		cleanDetails[k] = scrubDetailValue(v, vals)
	}
	_, _ = s.audit.Append(ctx, audit.EntryInput{
		Timestamp: s.nowUTC(),
		Actor:     actor,
		Action:    action,
		Target:    target,
		Status:    status,
		Summary:   truncateRunesPlaceholderSafe(safeSummary, maxReasonRunes),
		Details:   cleanDetails,
	})
}
