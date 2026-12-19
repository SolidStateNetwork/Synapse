package backupsvc

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"strings"
	"unicode/utf8"

	"github.com/SolidStateNetwork/Synapse/internal/probeguard"
	"github.com/SolidStateNetwork/Synapse/internal/store"
)

const (
	maxPolicyNameRunes  = 120
	maxPBSAuthIDLen     = 256
	maxPBSAuthSecretLen = 512
)

// PolicyInput defines create/update parameters for a Core backup policy.
type PolicyInput struct {
	ID                  string `json:"id"`
	Name                string `json:"name"`
	Kind                string `json:"kind"`
	Enabled             bool   `json:"enabled"`
	IntervalS           int64  `json:"interval_s"`
	DrillIntervalS      int64  `json:"drill_interval_s"`
	RetainCount         int    `json:"retain_count"`
	IncludeLexicon      bool   `json:"include_lexicon"`
	PBSDatastore        string `json:"pbs_datastore,omitempty"`
	PBSNode             string `json:"pbs_node,omitempty"`
	PBSStaleHours       int    `json:"pbs_stale_hours,omitempty"`
	PBSTimeoutMS        int    `json:"pbs_timeout_ms,omitempty"`
	PBSBaseURL          string `json:"pbs_base_url,omitempty"`
	PBSAuthID           string `json:"pbs_auth_id,omitempty"`
	PBSAuthSecret       string `json:"pbs_auth_secret,omitempty"`
	ClearPBSCredentials bool   `json:"clear_pbs_credentials,omitempty"`
}

// PolicyView is the secret-free representation returned to callers.
type PolicyView struct {
	store.BackupPolicyRecord
	PBSConfigured bool   `json:"pbs_configured"`
	PBSHost       string `json:"pbs_host,omitempty"`
}

type storedPBSCredentials struct {
	BaseURL    string `json:"base_url"`
	SchemeHost string `json:"scheme_host"`
	AuthID     string `json:"auth_id"`
	AuthSecret string `json:"auth_secret"`
}

func pbsSecretKey(policyID string) string { return "pbs:" + policyID }

func isLoopbackPBSHost(host string) bool {
	return host == "127.0.0.1" || host == "::1" || strings.EqualFold(host, "localhost")
}

func validatePBSBaseURL(rawURL string, allowInsecureHTTP, allowLoopbackHTTP bool) (string, string, error) {
	raw := strings.TrimSpace(rawURL)
	if raw == "" || hasControl(raw) || strings.ContainsAny(raw, " \t") {
		return "", "", ErrInvalidInput
	}
	if err := probeguard.ValidateTargetURL(raw); err != nil {
		return "", "", ErrInvalidInput
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", "", ErrInvalidInput
	}
	if u.ForceQuery || u.RawQuery != "" || u.Fragment != "" || strings.ContainsAny(raw, "?#") {
		return "", "", ErrInvalidInput
	}
	httpAllowed := allowInsecureHTTP || (allowLoopbackHTTP && isLoopbackPBSHost(u.Hostname()))
	if u.Scheme != "https" && !(httpAllowed && u.Scheme == "http") {
		return "", "", ErrInvalidInput
	}
	if _, err := probeguard.CheckLiteral(u.Hostname()); err != nil {
		return "", "", ErrInvalidInput
	}
	return strings.TrimRight(raw, "/"), u.Scheme + "://" + u.Host, nil
}

func validPBSAuth(authID, authSecret string) bool {
	if authID == "" || len(authID) > maxPBSAuthIDLen || hasControl(authID) || strings.ContainsAny(authID, " \t:") {
		return false
	}
	if authSecret == "" || len(authSecret) > maxPBSAuthSecretLen || hasControl(authSecret) || strings.ContainsAny(authSecret, " \t") {
		return false
	}
	return true
}

func normalizePolicyRecord(id string, in PolicyInput, nowStr string) (store.BackupPolicyRecord, error) {
	if err := ValidateID(id); err != nil {
		return store.BackupPolicyRecord{}, err
	}
	name := strings.TrimSpace(in.Name)
	if name == "" || utf8.RuneCountInString(name) > maxPolicyNameRunes || hasControl(name) {
		return store.BackupPolicyRecord{}, ErrInvalidInput
	}
	if in.Kind != KindCoreArchive && in.Kind != KindPBSMonitor {
		return store.BackupPolicyRecord{}, ErrInvalidInput
	}
	if in.IntervalS < MinPolicyIntervalS || in.IntervalS > MaxPolicyIntervalS {
		return store.BackupPolicyRecord{}, ErrInvalidInput
	}
	if in.DrillIntervalS != 0 && (in.DrillIntervalS < MinPolicyDrillIntervalS || in.DrillIntervalS > MaxPolicyIntervalS) {
		return store.BackupPolicyRecord{}, ErrInvalidInput
	}
	retain := in.RetainCount
	if retain == 0 {
		retain = DefaultRetainCount
	}
	if retain < 1 || retain > MaxRetainCount {
		return store.BackupPolicyRecord{}, ErrInvalidInput
	}

	staleHours := in.PBSStaleHours
	if staleHours == 0 {
		staleHours = DefaultPBSStaleHours
	}
	if staleHours < 1 || staleHours > MaxPBSStaleHours {
		return store.BackupPolicyRecord{}, ErrInvalidInput
	}
	timeoutMS := in.PBSTimeoutMS
	if timeoutMS == 0 {
		timeoutMS = DefaultPBSTimeoutMS
	}
	if timeoutMS < MinPBSTimeoutMS || timeoutMS > MaxPBSTimeoutMS {
		return store.BackupPolicyRecord{}, ErrInvalidInput
	}

	rec := store.BackupPolicyRecord{
		ID:             id,
		Name:           name,
		Kind:           in.Kind,
		Enabled:        in.Enabled,
		IntervalS:      in.IntervalS,
		DrillIntervalS: in.DrillIntervalS,
		RetainCount:    retain,
		IncludeLexicon: in.IncludeLexicon,
		PBSNode:        "localhost",
		PBSStaleHours:  staleHours,
		PBSTimeoutMS:   timeoutMS,
		CreatedAt:      nowStr,
		UpdatedAt:      nowStr,
	}

	if in.Kind == KindCoreArchive {
		if strings.TrimSpace(in.PBSDatastore) != "" || strings.TrimSpace(in.PBSBaseURL) != "" ||
			strings.TrimSpace(in.PBSAuthID) != "" || strings.TrimSpace(in.PBSAuthSecret) != "" {
			return store.BackupPolicyRecord{}, ErrInvalidInput
		}
		return rec, nil
	}

	// pbs_monitor policies must not request Core archive restore drills.
	if in.DrillIntervalS != 0 {
		return store.BackupPolicyRecord{}, ErrInvalidInput
	}
	ds := strings.TrimSpace(in.PBSDatastore)
	if !validatePBSSlug(ds) {
		return store.BackupPolicyRecord{}, ErrInvalidInput
	}
	node := strings.TrimSpace(in.PBSNode)
	if node == "" {
		node = "localhost"
	}
	if !validatePBSSlug(node) {
		return store.BackupPolicyRecord{}, ErrInvalidInput
	}
	rec.PBSDatastore = ds
	rec.PBSNode = node
	rec.IncludeLexicon = false
	return rec, nil
}

func (s *Service) hasAnyPBSCredInput(in PolicyInput) bool {
	return strings.TrimSpace(in.PBSBaseURL) != "" ||
		strings.TrimSpace(in.PBSAuthID) != "" ||
		strings.TrimSpace(in.PBSAuthSecret) != ""
}

func (s *Service) buildPBSCreds(in PolicyInput, existing *storedPBSCredentials) (storedPBSCredentials, error) {
	rawURL := strings.TrimSpace(in.PBSBaseURL)
	authID := strings.TrimSpace(in.PBSAuthID)
	authSecret := in.PBSAuthSecret

	if existing != nil {
		if rawURL == "" {
			rawURL = existing.BaseURL
		}
		if authID == "" {
			authID = existing.AuthID
		}
		if authSecret == "" {
			authSecret = existing.AuthSecret
		}
	}
	cleanURL, schemeHost, err := validatePBSBaseURL(rawURL, s.allowInsecurePBSHTTP, s.allowLoopbackPBSHTTP)
	if err != nil {
		return storedPBSCredentials{}, err
	}
	if !validPBSAuth(authID, authSecret) {
		return storedPBSCredentials{}, ErrInvalidInput
	}
	return storedPBSCredentials{
		BaseURL:    cleanURL,
		SchemeHost: schemeHost,
		AuthID:     authID,
		AuthSecret: authSecret,
	}, nil
}

func (s *Service) savePBSCreds(ctx context.Context, policyID string, creds storedPBSCredentials) error {
	if isNilInterface(s.secrets) {
		return ErrSecretsUnavailable
	}
	raw, err := json.Marshal(creds)
	if err != nil {
		return err
	}
	defer clear(raw)
	return s.secrets.Set(ctx, PurposeBackupPBS, ScopeBackup, pbsSecretKey(policyID), raw)
}

func (s *Service) loadPBSCreds(ctx context.Context, policyID string) (*storedPBSCredentials, error) {
	if isNilInterface(s.secrets) {
		return nil, ErrSecretsUnavailable
	}
	raw, err := s.secrets.Get(ctx, PurposeBackupPBS, ScopeBackup, pbsSecretKey(policyID))
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer clear(raw)
	var creds storedPBSCredentials
	if err := json.Unmarshal(raw, &creds); err != nil {
		return nil, err
	}
	return &creds, nil
}

func (s *Service) deletePBSCreds(ctx context.Context, policyID string) {
	if isNilInterface(s.secrets) {
		return
	}
	_ = s.secrets.Delete(ctx, ScopeBackup, pbsSecretKey(policyID))
}

func (s *Service) toPolicyView(ctx context.Context, rec store.BackupPolicyRecord) PolicyView {
	view := PolicyView{BackupPolicyRecord: rec}
	if rec.Kind != KindPBSMonitor || isNilInterface(s.secrets) {
		return view
	}
	creds, err := s.loadPBSCreds(ctx, rec.ID)
	if err != nil || creds == nil {
		return view
	}
	view.PBSConfigured = creds.BaseURL != "" && creds.AuthID != "" && creds.AuthSecret != ""
	view.PBSHost = creds.SchemeHost
	return view
}

// CreatePolicy validates and creates a secret-free backup policy, encrypting PBS credentials in Vault.
func (s *Service) CreatePolicy(ctx context.Context, actor string, in PolicyInput) (PolicyView, error) {
	cleanActor, err := validateActor(actor)
	if err != nil {
		return PolicyView{}, err
	}
	nowStr := stamp(s.clock())
	rec, err := normalizePolicyRecord(in.ID, in, nowStr)
	if err != nil {
		return PolicyView{}, err
	}

	var credsToStore *storedPBSCredentials
	if rec.Kind == KindPBSMonitor && s.hasAnyPBSCredInput(in) {
		creds, cErr := s.buildPBSCreds(in, nil)
		if cErr != nil {
			return PolicyView{}, cErr
		}
		if isNilInterface(s.secrets) {
			return PolicyView{}, ErrSecretsUnavailable
		}
		credsToStore = &creds
	}

	s.policyMu.Lock()
	defer s.policyMu.Unlock()

	if err := s.store.CreateBackupPolicy(ctx, rec); err != nil {
		return PolicyView{}, err
	}
	if credsToStore != nil {
		if err := s.savePBSCreds(ctx, rec.ID, *credsToStore); err != nil {
			_ = s.store.DeleteBackupPolicy(ctx, rec.ID)
			return PolicyView{}, err
		}
	}
	if err := s.auditAction(ctx, cleanActor, "backup.policy.created", rec.ID, "ok", "Backup policy created", map[string]any{
		"policy_id": rec.ID,
		"kind":      rec.Kind,
		"enabled":   rec.Enabled,
	}); err != nil {
		return PolicyView{}, err
	}
	return s.toPolicyView(ctx, rec), nil
}

// GetPolicy returns a single secret-free PolicyView.
func (s *Service) GetPolicy(ctx context.Context, id string) (PolicyView, error) {
	if err := ValidateID(id); err != nil {
		return PolicyView{}, err
	}
	rec, err := s.store.GetBackupPolicy(ctx, id)
	if err != nil {
		return PolicyView{}, err
	}
	return s.toPolicyView(ctx, rec), nil
}

// ListPolicies returns all backup policies enriched with secret-free PBS status (non-nil empty slice).
func (s *Service) ListPolicies(ctx context.Context) ([]PolicyView, error) {
	recs, err := s.store.ListBackupPolicies(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]PolicyView, 0, len(recs))
	for _, rec := range recs {
		out = append(out, s.toPolicyView(ctx, rec))
	}
	return out, nil
}

// UpdatePolicy updates an existing backup policy, preserving write-only PBS secrets unless cleared.
func (s *Service) UpdatePolicy(ctx context.Context, actor, id string, in PolicyInput) (PolicyView, error) {
	cleanActor, err := validateActor(actor)
	if err != nil {
		return PolicyView{}, err
	}
	if err := ValidateID(id); err != nil {
		return PolicyView{}, err
	}
	if in.ID != "" && in.ID != id {
		return PolicyView{}, ErrInvalidInput
	}
	nowStr := stamp(s.clock())
	rec, err := normalizePolicyRecord(id, in, nowStr)
	if err != nil {
		return PolicyView{}, err
	}

	s.policyMu.Lock()
	defer s.policyMu.Unlock()

	existingPol, err := s.store.GetBackupPolicy(ctx, id)
	if err != nil {
		return PolicyView{}, err
	}
	rec.CreatedAt = existingPol.CreatedAt
	rec.LastDrillAt = existingPol.LastDrillAt

	if rec.Kind == KindPBSMonitor && !in.ClearPBSCredentials && s.hasAnyPBSCredInput(in) {
		var existingCreds *storedPBSCredentials
		if !isNilInterface(s.secrets) {
			existingCreds, _ = s.loadPBSCreds(ctx, id)
		}
		creds, cErr := s.buildPBSCreds(in, existingCreds)
		if cErr != nil {
			return PolicyView{}, cErr
		}
		if err := s.savePBSCreds(ctx, id, creds); err != nil {
			return PolicyView{}, err
		}
	}
	if err := s.store.UpdateBackupPolicy(ctx, rec); err != nil {
		return PolicyView{}, err
	}
	if rec.Kind == KindCoreArchive || in.ClearPBSCredentials {
		s.deletePBSCreds(ctx, id)
	}
	if err := s.auditAction(ctx, cleanActor, "backup.policy.updated", rec.ID, "ok", "Backup policy updated", map[string]any{
		"policy_id": rec.ID,
		"kind":      rec.Kind,
		"enabled":   rec.Enabled,
	}); err != nil {
		return PolicyView{}, err
	}
	return s.toPolicyView(ctx, rec), nil
}

// DeletePolicy removes a backup policy, deletes its Vault PBS credentials, and cleans jailed artifacts.
func (s *Service) DeletePolicy(ctx context.Context, actor, id string) error {
	cleanActor, err := validateActor(actor)
	if err != nil {
		return err
	}
	if err := ValidateID(id); err != nil {
		return err
	}
	s.policyMu.Lock()
	defer s.policyMu.Unlock()

	if err := s.store.DeleteBackupPolicy(ctx, id); err != nil {
		return err
	}
	s.deletePBSCreds(ctx, id)
	_ = s.removePolicyBackupDir(id)
	return s.auditAction(ctx, cleanActor, "backup.policy.deleted", id, "ok", "Backup policy deleted", map[string]any{
		"policy_id": id,
	})
}
