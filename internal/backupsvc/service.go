package backupsvc

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"path/filepath"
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
	maxJSONBodyBytes = 1 << 20
	maxActorRunes    = 80
)

var (
	// ErrInvalidInput indicates malformed caller parameters or JSON payloads.
	ErrInvalidInput = errors.New("backup: invalid input")
	// ErrNotFound indicates a requested record does not exist.
	ErrNotFound = store.ErrNotFound
	// ErrExists indicates a conflicting unique identifier already exists.
	ErrExists = store.ErrConflict
	// ErrCapacity indicates a hard storage ceiling was reached.
	ErrCapacity = store.ErrCapacityExceeded
	// ErrModuleUnavailable indicates modules/backup is stopped, unreachable, or circuit-open (Z5).
	ErrModuleUnavailable = errors.New("backup: module unavailable")
	// ErrSecretsUnavailable indicates Vault SecretStore or SubkeyDeriver is missing or failed.
	ErrSecretsUnavailable = errors.New("backup: secret store unavailable")
	// ErrArchiveTooLarge indicates archive inputs exceed MaxRawArchiveBytes.
	ErrArchiveTooLarge = errors.New("backup: archive input exceeds size limit")
	// ErrArtifactMissing indicates a backup .synbak artifact is missing or already pruned.
	ErrArtifactMissing = errors.New("backup: artifact missing")
	// ErrPathViolation indicates a symlink escape or unsafe filesystem path.
	ErrPathViolation = errors.New("backup: path violates jail")

	idPattern     = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,47}$`)
	pbsSlugRegexp = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

	// Character classes avoid embedding literal PEM header markers in tracked files.
	pemBlockPattern  = regexp.MustCompile(`(?s)-----[B]EGIN (?:[A-Z0-9]+ )*PRIVATE [K]EY-----.*?-----[E]ND (?:[A-Z0-9]+ )*PRIVATE [K]EY-----`)
	pemLinePattern   = regexp.MustCompile(`-----(?:[B]EGIN|[E]ND) (?:[A-Z0-9]+ )*PRIVATE [K]EY-----`)
	bearerPattern    = regexp.MustCompile(`(?i)\bBearer\s+([A-Za-z0-9._~+/=-]{6,})`)
	synTokenPattern  = regexp.MustCompile(`\bsyn_(?:setup|join|sess|mcp)_[A-Za-z0-9._~+/=-]{3,}`)
	ghTokenPattern   = regexp.MustCompile(`\b(?:[g]hp_[A-Za-z0-9_]{8,}|github_pat_[A-Za-z0-9_]{8,})\b`)
	skTokenPattern   = regexp.MustCompile(`\b[s]k-(?:proj-|ant-|live-|test-)?[A-Za-z0-9_-]{8,}\b`)
	akiaTokenPattern = regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`)
	kvSecretPattern  = regexp.MustCompile(`(?i)(^|[\s"'({\[,?;&])([A-Za-z0-9_.-]*?(?:password|passwd|secret|token|api[-_]key))(["']?\s*[:=]\s*)(?:"([^"]+)"|'([^']+)'|(\[REDACTED_SECRET\]|[^\s&"',;}\]]+))`)
)

// ModuleCaller is satisfied by internal/modules.Supervisor; nil-safe for offline reads.
type ModuleCaller interface {
	GetModule(context.Context, string) (store.ModuleStateRecord, error)
	CallJSONWithTimeout(context.Context, string, string, string, any, any, time.Duration) error
}

// SecretStore matches *vault.Vault Set/Get/Delete/ListKeys without importing internal/vault.
type SecretStore interface {
	Set(ctx context.Context, purpose, scope, key string, plaintext []byte) error
	Get(ctx context.Context, purpose, scope, key string) ([]byte, error)
	Delete(ctx context.Context, scope, key string) error
	ListKeys(ctx context.Context, scope string) ([]string, error)
}

// SubkeyDeriver matches *vault.Vault DeriveSubkey without importing internal/vault.
type SubkeyDeriver interface {
	DeriveSubkey(purpose string) ([]byte, error)
}

// Outbox publishes durable events into Core SQLite events outbox.
type Outbox interface {
	Publish(context.Context, events.PublishInput) (*events.Event, bool, error)
}

// Audit appends SHA-256 hash-chained records to SQLite audit_logs.
type Audit interface {
	Append(context.Context, audit.EntryInput) (*audit.Entry, error)
}

// Clock provides deterministic UTC timestamps for tests and runtime operations.
type Clock func() time.Time

// Config wires dependencies into a Core backupsvc.Service instance.
type Config struct {
	Store                *store.Store
	Audit                Audit
	Outbox               Outbox
	ModuleCaller         ModuleCaller
	Secrets              SecretStore
	Subkeys              SubkeyDeriver
	DataDir              string
	Clock                Clock
	TickInterval         time.Duration
	MaxRawArchiveBytes   int64
	AllowInsecurePBSHTTP bool
	AllowLoopbackPBSHTTP bool
}

// Service coordinates backup policies, Vault PBS credentials, HKDF archive sealing,
// symlink-jailed .synbak persistence, PBS status checks, restore drills, and scheduling.
type Service struct {
	store                *store.Store
	audit                Audit
	outbox               Outbox
	caller               ModuleCaller
	secrets              SecretStore
	subkeys              SubkeyDeriver
	dataDir              string
	clock                Clock
	tickInterval         time.Duration
	maxRawArchiveBytes   int64
	allowInsecurePBSHTTP bool
	allowLoopbackPBSHTTP bool

	policyMu    sync.Mutex
	evalMu      sync.Mutex
	lifecycleMu sync.Mutex
	cancel      context.CancelFunc
	wg          sync.WaitGroup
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

// New validates required dependencies and constructs a Core backupsvc Service.
func New(cfg Config) (*Service, error) {
	if cfg.Store == nil || isNilInterface(cfg.Audit) || isNilInterface(cfg.Outbox) {
		return nil, errors.New("backup: store, audit, and outbox are required")
	}
	if cfg.MaxRawArchiveBytes < 0 || cfg.MaxRawArchiveBytes > MaxRawArchiveInputBytes {
		return nil, errors.New("backup: MaxRawArchiveBytes out of range")
	}
	maxRaw := cfg.MaxRawArchiveBytes
	if maxRaw == 0 {
		maxRaw = MaxRawArchiveInputBytes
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
	dataDir := strings.TrimSpace(cfg.DataDir)
	if dataDir == "" {
		dataDir = cfg.Store.DataDir()
	}
	dataDir = filepath.Clean(dataDir)
	clock := cfg.Clock
	if clock == nil {
		clock = time.Now
	}
	tick := cfg.TickInterval
	if tick <= 0 {
		tick = DefaultScheduleTick
	}
	return &Service{
		store:                cfg.Store,
		audit:                cfg.Audit,
		outbox:               cfg.Outbox,
		caller:               caller,
		secrets:              secrets,
		subkeys:              subkeys,
		dataDir:              dataDir,
		clock:                clock,
		tickInterval:         tick,
		maxRawArchiveBytes:   maxRaw,
		allowInsecurePBSHTTP: cfg.AllowInsecurePBSHTTP,
		allowLoopbackPBSHTTP: cfg.AllowLoopbackPBSHTTP,
	}, nil
}

func stamp(t time.Time) string { return t.UTC().Format(time.RFC3339Nano) }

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

// ValidateID checks canonical slug identifiers (^[a-z0-9][a-z0-9-]{1,47}$).
func ValidateID(id string) error {
	if !idPattern.MatchString(id) {
		return ErrInvalidInput
	}
	return nil
}

func validatePBSSlug(s string) bool {
	if !pbsSlugRegexp.MatchString(s) {
		return false
	}
	return !strings.Contains(s, "..")
}

func validateActor(actor string) (string, error) {
	clean := strings.TrimSpace(actor)
	if clean == "" || utf8.RuneCountInString(clean) > maxActorRunes || hasControl(clean) {
		return "", ErrInvalidInput
	}
	return clean, nil
}

func hasControl(s string) bool {
	return !utf8.ValidString(s) || strings.ContainsFunc(s, unicode.IsControl)
}

func generateRunID(prefix string) (string, error) {
	buf := make([]byte, 8)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return prefix + "-" + hex.EncodeToString(buf), nil
}

// ModuleAvailable reports whether modules/backup is supervised, healthy/degraded, and circuit-closed.
func (s *Service) ModuleAvailable(ctx context.Context) bool {
	if isNilInterface(s.caller) {
		return false
	}
	m, err := s.caller.GetModule(ctx, ModuleName)
	return err == nil && (m.Status == "healthy" || m.Status == "degraded") && m.CircuitState != "open"
}

// Start launches the owned background scheduler loop. Stop cancels and waits for exit.
func (s *Service) Start(ctx context.Context) error {
	s.lifecycleMu.Lock()
	defer s.lifecycleMu.Unlock()
	if s.cancel != nil {
		return nil
	}
	runCtx, cancel := context.WithCancel(ctx)
	s.cancel = cancel
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		ticker := time.NewTicker(s.tickInterval)
		defer ticker.Stop()
		for {
			select {
			case <-runCtx.Done():
				return
			case <-ticker.C:
				_, _ = s.EvaluateAndRunDue(runCtx)
			}
		}
	}()
	return nil
}

// Stop cancels the background scheduler loop and waits deterministically for shutdown.
func (s *Service) Stop() {
	s.lifecycleMu.Lock()
	cancel := s.cancel
	s.cancel = nil
	s.lifecycleMu.Unlock()
	if cancel == nil {
		return
	}
	cancel()
	s.wg.Wait()
}

// GetRun returns a single backup run record by ID.
func (s *Service) GetRun(ctx context.Context, runID string) (store.BackupRunRecord, error) {
	if err := ValidateID(runID); err != nil {
		return store.BackupRunRecord{}, err
	}
	return s.store.GetBackupRun(ctx, runID)
}

// ListRuns returns backup runs ordered newest first, bounded to 1..500.
func (s *Service) ListRuns(ctx context.Context, policyID string, limit int) ([]store.BackupRunRecord, error) {
	if policyID != "" {
		if err := ValidateID(policyID); err != nil {
			return nil, err
		}
	}
	return s.store.ListBackupRuns(ctx, policyID, limit)
}

// ListVerifyResults returns PBS verification results newest first, bounded to 1..500.
func (s *Service) ListVerifyResults(ctx context.Context, policyID string, limit int) ([]store.BackupVerifyResultRecord, error) {
	if policyID != "" {
		if err := ValidateID(policyID); err != nil {
			return nil, err
		}
	}
	return s.store.ListBackupVerifyResults(ctx, policyID, limit)
}

// ListRestoreDrills returns restore drills newest first, bounded to 1..500.
func (s *Service) ListRestoreDrills(ctx context.Context, policyID, runID string, limit int) ([]store.BackupRestoreDrillRecord, error) {
	if policyID != "" {
		if err := ValidateID(policyID); err != nil {
			return nil, err
		}
	}
	if runID != "" {
		if err := ValidateID(runID); err != nil {
			return nil, err
		}
	}
	return s.store.ListBackupRestoreDrills(ctx, policyID, runID, limit)
}

func (s *Service) auditAction(ctx context.Context, actor, action, target, status, summary string, details map[string]any) error {
	_, err := s.audit.Append(ctx, audit.EntryInput{
		Timestamp: s.clock().UTC(),
		Actor:     actor,
		Action:    action,
		Target:    target,
		Status:    status,
		Summary:   summary,
		Details:   details,
	})
	return err
}

func (s *Service) publishEvent(ctx context.Context, topic, idemKey string, payload map[string]any) {
	_, _, _ = s.outbox.Publish(ctx, events.PublishInput{
		Topic:          topic,
		IdempotencyKey: idemKey,
		Payload:        payload,
	})
}

func (s *Service) resolveRedactSecrets(ctx context.Context) ([]string, error) {
	seen := make(map[string]bool)
	out := []string{}
	add := func(raw string) {
		trimmed := strings.TrimSpace(raw)
		if len(trimmed) >= MinRedactionSecretLen && !seen[trimmed] {
			seen[trimmed] = true
			out = append(out, trimmed)
		}
	}
	scopes, err := s.store.ListVaultScopesByPurpose(ctx, PurposeProjectSecrets)
	if err != nil {
		return nil, ErrSecretsUnavailable
	}
	if len(scopes) > 0 && isNilInterface(s.secrets) {
		return nil, ErrSecretsUnavailable
	}
	for _, scope := range scopes {
		keys, listErr := s.secrets.ListKeys(ctx, scope)
		if listErr != nil {
			return nil, ErrSecretsUnavailable
		}
		for _, key := range keys {
			rec, recErr := s.store.GetVaultEntry(ctx, scope, key)
			if errors.Is(recErr, store.ErrNotFound) {
				continue
			}
			if recErr != nil {
				return nil, ErrSecretsUnavailable
			}
			if rec.Purpose != PurposeProjectSecrets {
				continue
			}
			plain, getErr := s.secrets.Get(ctx, PurposeProjectSecrets, scope, key)
			if errors.Is(getErr, store.ErrNotFound) {
				continue
			}
			if getErr != nil {
				return nil, ErrSecretsUnavailable
			}
			add(string(plain))
			clear(plain)
		}
	}
	return out, nil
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
