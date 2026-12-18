package aisvc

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
	maxJSONBodyBytes = 1 << 20
	maxTitleRunes    = 120
	maxActorRunes    = 80
)

var (
	// ErrInvalidInput indicates malformed caller parameters or JSON payloads.
	ErrInvalidInput = errors.New("ai: invalid input")
	// ErrNotFound indicates a requested record does not exist.
	ErrNotFound = store.ErrNotFound
	// ErrExists indicates a conflicting unique identifier already exists.
	ErrExists = store.ErrConflict
	// ErrCapacity indicates a hard storage or active-provider ceiling was reached.
	ErrCapacity = store.ErrCapacityExceeded
	// ErrBudgetExceeded indicates a daily token or USD budget limit has been reached.
	ErrBudgetExceeded = errors.New("ai: daily budget exceeded")
	// ErrRateLimited indicates a per-minute request limit has been reached.
	ErrRateLimited = errors.New("ai: rate limit exceeded")
	// ErrModuleUnavailable indicates modules/ai is stopped, unreachable, or circuit-open (Z5).
	ErrModuleUnavailable = errors.New("ai: module unavailable")
	// ErrNoProvidersConfigured indicates no enabled AI providers are stored in Vault.
	ErrNoProvidersConfigured = errors.New("ai: no enabled providers configured")
	// ErrSecretsUnavailable indicates the Vault SecretStore dependency is not configured or failed.
	ErrSecretsUnavailable = errors.New("ai: secret store unavailable")
	// ErrInvalidMCPKey indicates an invalid, unknown, expired, or revoked MCP API key.
	ErrInvalidMCPKey = errors.New("ai: invalid MCP API key")

	idPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,47}$`)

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

// Outbox publishes durable events into Core SQLite events outbox.
type Outbox interface {
	Publish(context.Context, events.PublishInput) (*events.Event, bool, error)
}

// Audit appends SHA-256 hash-chained records to SQLite audit_logs.
type Audit interface {
	Append(context.Context, audit.EntryInput) (*audit.Entry, error)
}

// SecretStore matches *vault.Vault's Set/Get/Delete/ListKeys methods without modifying internal/vault.
type SecretStore interface {
	Set(ctx context.Context, purpose, scope, key string, plaintext []byte) error
	Get(ctx context.Context, purpose, scope, key string) ([]byte, error)
	Delete(ctx context.Context, scope, key string) error
	ListKeys(ctx context.Context, scope string) ([]string, error)
}

// Clock provides deterministic UTC timestamps for tests and runtime operations.
type Clock func() time.Time

// Config wires dependencies into a Core aisvc.Service instance.
type Config struct {
	Store        *store.Store
	Audit        Audit
	Outbox       Outbox
	ModuleCaller ModuleCaller
	Secrets      SecretStore
	Clock        Clock
}

// Service coordinates Core AI persistence, Vault provider configs, budgets, completions,
// read-only sentinel triage, and hashed MCP key lifecycle.
type Service struct {
	store      *store.Store
	audit      Audit
	outbox     Outbox
	caller     ModuleCaller
	secrets    SecretStore
	clock      Clock
	providerMu sync.Mutex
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

// New validates required dependencies and constructs a Core aisvc Service.
func New(cfg Config) (*Service, error) {
	if cfg.Store == nil || isNilInterface(cfg.Audit) || isNilInterface(cfg.Outbox) {
		return nil, errors.New("ai: store, audit, and outbox are required")
	}
	caller := cfg.ModuleCaller
	if isNilInterface(caller) {
		caller = nil
	}
	secrets := cfg.Secrets
	if isNilInterface(secrets) {
		secrets = nil
	}
	clock := cfg.Clock
	if clock == nil {
		clock = time.Now
	}
	return &Service{
		store:   cfg.Store,
		audit:   cfg.Audit,
		outbox:  cfg.Outbox,
		caller:  caller,
		secrets: secrets,
		clock:   clock,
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

func generateSlugID(prefix string) (string, error) {
	buf := make([]byte, 8)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return prefix + "-" + hex.EncodeToString(buf), nil
}

// ModuleAvailable reports whether modules/ai is supervised, healthy/degraded, and circuit-closed.
func (s *Service) ModuleAvailable(ctx context.Context) bool {
	if isNilInterface(s.caller) {
		return false
	}
	m, err := s.caller.GetModule(ctx, ModuleName)
	return err == nil && (m.Status == "healthy" || m.Status == "degraded") && m.CircuitState != "open"
}

func (s *Service) auditAction(ctx context.Context, actor, action, target, summary string, details map[string]any) error {
	_, err := s.audit.Append(ctx, audit.EntryInput{
		Timestamp: s.clock().UTC(),
		Actor:     actor,
		Action:    action,
		Target:    target,
		Status:    "ok",
		Summary:   summary,
		Details:   details,
	})
	return err
}

// CreateConversation validates, scrubs the title, persists, and audits a new AI conversation.
func (s *Service) CreateConversation(ctx context.Context, actor string, in ConversationInput) (Conversation, error) {
	cleanActor, err := validateActor(actor)
	if err != nil {
		return Conversation{}, err
	}
	id := strings.TrimSpace(in.ID)
	if id == "" {
		id, err = generateSlugID("conv")
		if err != nil {
			return Conversation{}, err
		}
	} else if err := ValidateID(id); err != nil {
		return Conversation{}, err
	}
	title := sanitizeTitle(in.Title, nil)
	nowStr := stamp(s.clock())
	rec := Conversation{
		ID:        id,
		ProjectID: strings.TrimSpace(in.ProjectID),
		Title:     title,
		CreatedBy: cleanActor,
		CreatedAt: nowStr,
		UpdatedAt: nowStr,
	}
	if err := s.store.InsertAIConversation(ctx, rec); err != nil {
		return Conversation{}, err
	}
	if err := s.auditAction(ctx, cleanActor, "ai.conversation.created", id, "AI conversation created", map[string]any{
		"conversation_id": id,
		"project_id":      rec.ProjectID,
	}); err != nil {
		return Conversation{}, err
	}
	return s.store.GetAIConversation(ctx, id)
}

// GetConversation fetches a single conversation by slug ID.
func (s *Service) GetConversation(ctx context.Context, id string) (Conversation, error) {
	if err := ValidateID(id); err != nil {
		return Conversation{}, err
	}
	return s.store.GetAIConversation(ctx, id)
}

// ListConversations returns conversations ordered newest-updated first, bounded to 1..500.
func (s *Service) ListConversations(ctx context.Context, projectID string, limit int) ([]Conversation, error) {
	return s.store.ListAIConversations(ctx, projectID, limit)
}

// ListMessages returns up to limit (clamped 1..500) scrubbed messages in chronological order.
func (s *Service) ListMessages(ctx context.Context, conversationID string, limit int) ([]MessageRecord, error) {
	if err := ValidateID(conversationID); err != nil {
		return nil, err
	}
	return s.store.ListAIMessages(ctx, conversationID, limit)
}

// DeleteConversation removes a conversation (cascading all messages) and records an audit entry.
func (s *Service) DeleteConversation(ctx context.Context, actor, id string) error {
	cleanActor, err := validateActor(actor)
	if err != nil {
		return err
	}
	if err := ValidateID(id); err != nil {
		return err
	}
	if err := s.store.DeleteAIConversation(ctx, id); err != nil {
		return err
	}
	return s.auditAction(ctx, cleanActor, "ai.conversation.deleted", id, "AI conversation deleted", map[string]any{
		"conversation_id": id,
	})
}

func sanitizeTitle(raw string, knownSecrets []string) string {
	clean, _ := scrubMessageText(raw, knownSecrets)
	clean = strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(clean, "\n", " "), "\r", " "))
	if clean == "" {
		return "New Conversation"
	}
	runes := []rune(clean)
	if len(runes) > maxTitleRunes {
		return string(runes[:maxTitleRunes])
	}
	return clean
}

// resolveRedactSecrets gathers known project secrets and provider API keys per call without caching or logging.
func (s *Service) resolveRedactSecrets(ctx context.Context, extra []string) ([]string, error) {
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
	if err != nil || (len(scopes) > 0 && isNilInterface(s.secrets)) {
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
	for _, extraVal := range extra {
		add(extraVal)
	}
	return out, nil
}

func scrubMessageText(text string, knownSecrets []string) (string, int) {
	out := text
	count := 0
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
		if n := strings.Count(out, sec); n > 0 {
			out = strings.ReplaceAll(out, sec, RedactedPlaceholder)
			count += n
		}
	}
	for _, pat := range []*regexp.Regexp{pemBlockPattern, pemLinePattern, synTokenPattern, ghTokenPattern, skTokenPattern, akiaTokenPattern} {
		out, count = replaceCount(out, pat, RedactedPlaceholder, count)
	}
	out = bearerPattern.ReplaceAllStringFunc(out, func(m string) string {
		if strings.Contains(m, RedactedPlaceholder) {
			return m
		}
		count++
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
		count++
		if sub[4] != "" {
			return sub[1] + sub[2] + sub[3] + `"` + RedactedPlaceholder + `"`
		}
		if sub[5] != "" {
			return sub[1] + sub[2] + sub[3] + `'` + RedactedPlaceholder + `'`
		}
		return sub[1] + sub[2] + sub[3] + RedactedPlaceholder
	})
	return out, count
}

func replaceCount(s string, pat *regexp.Regexp, repl string, count int) (string, int) {
	hits := pat.FindAllStringIndex(s, -1)
	if len(hits) == 0 {
		return s, count
	}
	return pat.ReplaceAllString(s, repl), count + len(hits)
}

func sanitizeErrorClass(raw string) string {
	switch raw {
	case "", "invalid_request", "invalid_target", "blocked_address", "auth_error",
		"rate_limited", "timeout", "upstream_error", "bad_response":
		return raw
	default:
		return "upstream_error"
	}
}
