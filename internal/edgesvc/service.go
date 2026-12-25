package edgesvc

import (
	"context"
	"errors"
	"net/netip"
	"reflect"
	"regexp"
	"sort"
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
)

var (
	slugPattern   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
	dnsLabelRe    = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$`)
	allDigitsRe   = regexp.MustCompile(`^[0-9]+$`)
	urlUserRe     = regexp.MustCompile(`(?i)([a-z][a-z0-9+.-]*://)([^/\s@]+@)`)
	pemBlockRe    = regexp.MustCompile(`(?s)-----` + `BEGIN (?:[A-Z0-9]+ )*PRIVATE KEY-----.*?-----` + `END (?:[A-Z0-9]+ )*PRIVATE KEY-----`)
	pemMarkerRe   = regexp.MustCompile(`-----` + `(?:BEGIN|END) [A-Z0-9 ]+-----`)
	bearerRe      = regexp.MustCompile(`(?i)\bBearer\s+([A-Za-z0-9._~+/=-]{6,})`)
	basicAuthRe   = regexp.MustCompile(`(?i)\bBasic\s+([A-Za-z0-9+/=_-]{4,})`)
	synTokRe      = regexp.MustCompile(`\b` + `syn_(?:setup|join|sess|mcp|git|whk)_[A-Za-z0-9_-]+`)
	ghTokRe       = regexp.MustCompile(`\b(?:` + `gh[pousr]_[A-Za-z0-9]+|` + `github_pat_[A-Za-z0-9_]+)`)
	glTokRe       = regexp.MustCompile(`\b` + `glpat-[A-Za-z0-9_-]+`)
	slackTokRe    = regexp.MustCompile(`\b` + `xox[baprs]-[A-Za-z0-9-]+`)
	skTokRe       = regexp.MustCompile(`\b` + `sk-[A-Za-z0-9_-]{8,}`)
	awsTokRe      = regexp.MustCompile(`\b` + `AKIA[0-9A-Z]{8,}`)
	gcpTokRe      = regexp.MustCompile(`\b` + `AIza[0-9A-Za-z_-]{12,}`)
	apiKeySpaceRe = regexp.MustCompile(`(?i)\bapikey\s+[A-Za-z0-9_-]{8,}`)
	kvSecretRe    = regexp.MustCompile(`(?i)(^|[\s"'({\[,?;&])([A-Za-z0-9_.-]*?(?:password|passwd|secret|token|api[-_]?key))(["']?\s*[:=]\s*)(?:"([^"]+)"|'([^']+)'|(\[REDACTED_SECRET\]|[^\s&"',;}\]]+))`)
	redactLiteral = "[REDACTED_SECRET]"
)

// Config wires dependencies into a Core edgesvc.Service.
type Config struct {
	Store                    *store.Store
	Audit                    Audit
	Outbox                   Outbox
	ModuleCaller             ModuleCaller
	Secrets                  SecretStore
	Checkpoints              CheckpointCoordinator
	Applier                  EdgeApplier
	DataDir                  string
	AllowLoopbackAdapterHTTP bool
	Now                      Clock
}

// Service coordinates secret-free edge SQLite state, Vault-backed adapter credentials,
// module.v1 planning/probing/certificate evaluation, Pre-Flight Checkpoints, and outbox events.
type Service struct {
	store                    *store.Store
	audit                    Audit
	outbox                   Outbox
	caller                   ModuleCaller
	secrets                  SecretStore
	checkpoints              CheckpointCoordinator
	applier                  EdgeApplier
	dataDir                  string
	allowLoopbackAdapterHTTP bool
	now                      Clock
	adapterMu                sync.Mutex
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

// New validates required dependencies and constructs a Core edgesvc.Service.
func New(cfg Config) (*Service, error) {
	if cfg.Store == nil || isNilInterface(cfg.Audit) || isNilInterface(cfg.Outbox) {
		return nil, errors.New("edge: store, audit, and outbox are required")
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
	applier := cfg.Applier
	if isNilInterface(applier) {
		applier = nil
	}
	now := cfg.Now
	if now == nil {
		now = func() time.Time { return time.Now().UTC() }
	}
	return &Service{
		store:                    cfg.Store,
		audit:                    cfg.Audit,
		outbox:                   cfg.Outbox,
		caller:                   caller,
		secrets:                  secrets,
		checkpoints:              checkpoints,
		applier:                  applier,
		dataDir:                  strings.TrimSpace(cfg.DataDir),
		allowLoopbackAdapterHTTP: cfg.AllowLoopbackAdapterHTTP,
		now:                      now,
	}, nil
}

func (s *Service) nowUTC() time.Time {
	return s.now().UTC()
}

func (s *Service) nowRFC3339() string {
	return s.nowUTC().Format(time.RFC3339)
}

// ModuleAvailable reports whether modules/edge is healthy/degraded with a non-open circuit breaker.
func (s *Service) ModuleAvailable(ctx context.Context) bool {
	if s.caller == nil {
		return false
	}
	rec, err := s.caller.GetModule(ctx, ModuleName)
	if err != nil {
		return false
	}
	return (rec.Status == "healthy" || rec.Status == "degraded") && rec.CircuitState != "open"
}

// ApplierAvailable reports whether the configured edge applier can reach nodeID.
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
	tables := []struct {
		name string
		dst  *int
	}{
		{"edge_adapter_targets", &out.AdapterCount},
		{"edge_routes", &out.RouteCount},
		{"edge_dns_records", &out.DNSRecordCount},
		{"edge_certificates", &out.CertificateCount},
	}
	for _, t := range tables {
		if err := s.store.ReaderDB().QueryRowContext(ctx, `SELECT count(*) FROM `+t.name).Scan(t.dst); err != nil {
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

func validateSlug(raw string) (string, error) {
	if hasControl(raw) {
		return "", ErrInvalidInput
	}
	clean := strings.TrimSpace(raw)
	if !slugPattern.MatchString(clean) {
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

func validateFQDN(raw string) (string, bool) {
	if hasControl(raw) {
		return "", false
	}
	clean := strings.ToLower(strings.TrimSpace(raw))
	if clean == "" || len(clean) > 253 || strings.HasPrefix(clean, ".") || strings.HasSuffix(clean, ".") {
		return "", false
	}
	if strings.ContainsAny(clean, "*:/%\\") {
		return "", false
	}
	if _, err := netip.ParseAddr(clean); err == nil {
		return "", false
	}
	labels := strings.Split(clean, ".")
	if len(labels) < 2 {
		return "", false
	}
	for _, lbl := range labels {
		if !dnsLabelRe.MatchString(lbl) {
			return "", false
		}
	}
	if allDigitsRe.MatchString(labels[len(labels)-1]) {
		return "", false
	}
	return clean, true
}

func defaultStr(v, fallback string) string {
	if v == "" {
		return fallback
	}
	return v
}

func truncateRunes(s string, max int) string {
	if utf8.RuneCountInString(s) <= max {
		return s
	}
	return string([]rune(s)[:max])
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
	out := strings.Trim(b.String(), "-._")
	if out == "" {
		out = "item"
	}
	if len(out) > maxLen {
		out = strings.TrimRight(out[:maxLen], "-._")
	}
	if out == "" {
		return "item"
	}
	return out
}

func (s *Service) scrubSecrets(ctx context.Context, projectID, text string) string {
	if text == "" {
		return ""
	}
	out := text
	if s.secrets != nil && projectID != "" {
		if keys, err := s.secrets.ListKeys(ctx, projectID); err == nil && len(keys) > 0 {
			vals := make([]string, 0, len(keys))
			for _, k := range keys {
				raw, gerr := s.secrets.Get(ctx, VaultPurposeProjectSecrets, projectID, k)
				if gerr != nil || len(raw) == 0 {
					continue
				}
				vals = append(vals, string(raw))
				clear(raw)
			}
			sort.Slice(vals, func(i, j int) bool { return len(vals[i]) > len(vals[j]) })
			for _, v := range vals {
				if len(v) >= 4 {
					out = strings.ReplaceAll(out, v, redactLiteral)
				}
			}
		}
	}
	out = pemBlockRe.ReplaceAllString(out, redactLiteral)
	out = pemMarkerRe.ReplaceAllString(out, redactLiteral)
	out = bearerRe.ReplaceAllString(out, "Bearer "+redactLiteral)
	out = basicAuthRe.ReplaceAllString(out, "Basic "+redactLiteral)
	for _, re := range []*regexp.Regexp{synTokRe, ghTokRe, glTokRe, slackTokRe, skTokRe, awsTokRe, gcpTokRe} {
		out = re.ReplaceAllString(out, redactLiteral)
	}
	out = apiKeySpaceRe.ReplaceAllString(out, "apikey "+redactLiteral)
	out = urlUserRe.ReplaceAllString(out, "${1}"+redactLiteral+"@")
	out = kvSecretRe.ReplaceAllString(out, "${1}${2}${3}"+redactLiteral)
	return out
}

func (s *Service) appendAudit(ctx context.Context, actor, action, target, status, projectID, summary string, details map[string]any) {
	safeSummary := s.scrubSecrets(ctx, projectID, summary)
	cleanDetails := make(map[string]any, len(details))
	for k, v := range details {
		if str, ok := v.(string); ok {
			cleanDetails[k] = s.scrubSecrets(ctx, projectID, str)
		} else {
			cleanDetails[k] = v
		}
	}
	_, _ = s.audit.Append(ctx, audit.EntryInput{
		Timestamp: s.nowUTC(),
		Actor:     actor,
		Action:    action,
		Target:    target,
		Status:    status,
		Summary:   truncateRunes(safeSummary, maxReasonRunes),
		Details:   cleanDetails,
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
