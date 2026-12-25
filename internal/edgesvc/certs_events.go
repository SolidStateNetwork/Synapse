package edgesvc

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/events"
	"github.com/SolidStateNetwork/Synapse/internal/modulecontract"
	"github.com/SolidStateNetwork/Synapse/internal/store"
)

type healthCertExpiringPayload struct {
	MonitorID string `json:"monitor_id"`
	Name      string `json:"name"`
	DaysLeft  int    `json:"days_left"`
	Threshold int    `json:"threshold"`
	NotAfter  string `json:"not_after"`
}

func classifyCertExpiryFallback(now time.Time, notAfter string, warnDays, criticalDays int) (state string, daysLeft int, renewRec bool) {
	parsed, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(notAfter))
	if err != nil {
		return "invalid_expiry", 0, true
	}
	diff := parsed.UTC().Sub(now.UTC())
	daysLeft = int(math.Floor(diff.Hours() / 24))
	critWindow := time.Duration(criticalDays) * 24 * time.Hour
	warnWindow := time.Duration(warnDays) * 24 * time.Hour
	switch {
	case diff <= 0:
		return "expired", daysLeft, true
	case diff <= critWindow:
		return "critical", daysLeft, true
	case diff <= warnWindow:
		return "renewal_due", daysLeft, true
	default:
		return "healthy", daysLeft, false
	}
}

// UpsertCertificate stores tracked TLS certificate expiry metadata without private keys.
func (s *Service) UpsertCertificate(ctx context.Context, in CertificateUpsertInput) (store.EdgeCertificateRecord, error) {
	id, err := validateSlug(in.ID)
	if err != nil || id == "evaluate" {
		return store.EdgeCertificateRecord{}, ErrInvalidInput
	}
	actor, err := validateActor(in.Actor)
	if err != nil {
		return store.EdgeCertificateRecord{}, err
	}
	if hasControl(in.ProjectID) || hasControl(in.MonitorID) {
		return store.EdgeCertificateRecord{}, ErrInvalidInput
	}
	projectID := strings.TrimSpace(in.ProjectID)
	if projectID != "" {
		if projectID, err = validateSlug(projectID); err != nil {
			return store.EdgeCertificateRecord{}, ErrInvalidInput
		}
	}
	monitorID := strings.TrimSpace(in.MonitorID)
	if len(monitorID) > 64 {
		return store.EdgeCertificateRecord{}, ErrInvalidInput
	}
	domain, ok := validateFQDN(in.Domain)
	if !ok || hasControl(in.NotAfter) {
		return store.EdgeCertificateRecord{}, ErrInvalidInput
	}
	notAfter := strings.TrimSpace(in.NotAfter)
	if len(notAfter) < 10 || len(notAfter) > 64 {
		return store.EdgeCertificateRecord{}, ErrInvalidInput
	}
	if _, perr := time.Parse(time.RFC3339Nano, notAfter); perr != nil {
		return store.EdgeCertificateRecord{}, ErrInvalidInput
	}
	source := defaultStr(strings.ToLower(strings.TrimSpace(in.Source)), "manual")
	if source != "manual" && source != "health_event" {
		return store.EdgeCertificateRecord{}, ErrInvalidInput
	}
	state, daysLeft, renewRec := classifyCertExpiryFallback(s.nowUTC(), notAfter, 30, 7)
	now := s.nowRFC3339()
	rec := store.EdgeCertificateRecord{
		ID: id, TenantID: defaultStr(strings.TrimSpace(in.TenantID), "default"),
		ProjectID: projectID, Domain: domain,
		MonitorID: monitorID, NotAfter: notAfter,
		AutoRenew: in.AutoRenew, State: state, DaysLeft: daysLeft,
		RenewRecommended: renewRec, LastEvaluatedAt: now, Source: source,
		CreatedAt: now, UpdatedAt: now,
	}
	saved, err := s.store.UpsertEdgeCertificate(ctx, rec)
	if err != nil {
		return store.EdgeCertificateRecord{}, err
	}
	s.appendAudit(ctx, actor, "edge.cert.upserted", saved.ID, "success", saved.ProjectID, "edge certificate metadata saved", map[string]any{
		"state": saved.State, "source": saved.Source,
	})
	return saved, nil
}

// GetCertificate returns a tracked certificate record by ID (works offline per Z5).
func (s *Service) GetCertificate(ctx context.Context, id string) (store.EdgeCertificateRecord, error) {
	cleanID, err := validateSlug(id)
	if err != nil {
		return store.EdgeCertificateRecord{}, err
	}
	return s.store.GetEdgeCertificate(ctx, cleanID)
}

// ListCertificates lists tracked certificates optionally filtered by projectID and state (works offline).
func (s *Service) ListCertificates(ctx context.Context, projectID, state string, limit int) ([]store.EdgeCertificateRecord, error) {
	return s.store.ListEdgeCertificates(ctx, strings.TrimSpace(projectID), strings.TrimSpace(state), limit)
}

// DeleteCertificate deletes a tracked certificate record by ID.
func (s *Service) DeleteCertificate(ctx context.Context, id, actor string) error {
	cleanID, err := validateSlug(id)
	if err != nil {
		return err
	}
	cleanActor, err := validateActor(actor)
	if err != nil {
		return err
	}
	if err := s.store.DeleteEdgeCertificate(ctx, cleanID); err != nil {
		return err
	}
	s.appendAudit(ctx, cleanActor, "edge.cert.deleted", cleanID, "success", "", "edge certificate deleted", map[string]any{})
	return nil
}

// EvaluateCertificates calls POST /v1/evaluate-certificates and persists the updated batch atomically.
func (s *Service) EvaluateCertificates(ctx context.Context, warnDays, criticalDays int, actor string) (EvaluateCertsResponse, error) {
	cleanActor, err := validateActor(actor)
	if err != nil {
		return EvaluateCertsResponse{}, err
	}
	if warnDays < 0 || criticalDays < 0 {
		return EvaluateCertsResponse{}, ErrInvalidInput
	}
	if !s.ModuleAvailable(ctx) {
		return EvaluateCertsResponse{}, ErrModuleUnavailable
	}
	recs, err := s.store.ListEdgeCertificates(ctx, "", "", 500)
	if err != nil {
		return EvaluateCertsResponse{}, err
	}
	inputs := make([]CertificateInput, 0, len(recs))
	for _, r := range recs {
		inputs = append(inputs, CertificateInput{
			CertID: r.ID, Domain: r.Domain, NotAfter: r.NotAfter,
			AutoRenew: r.AutoRenew, MonitorID: r.MonitorID,
		})
	}
	nowStr := s.nowRFC3339()
	var resp EvaluateCertsResponse
	if err := s.callModule(ctx, "/v1/evaluate-certificates", EvaluateCertsRequest{
		NowUTC: nowStr, WarnDays: warnDays, CriticalDays: criticalDays, Certificates: inputs,
	}, &resp, DefaultPlanTimeout); err != nil {
		return EvaluateCertsResponse{}, err
	}
	evals := make([]store.EdgeCertificateRecord, 0, len(resp.Results))
	for _, res := range resp.Results {
		evals = append(evals, store.EdgeCertificateRecord{
			ID: res.CertID, State: res.State, DaysLeft: res.DaysLeft,
			RenewRecommended: res.RenewRecommended, LastEvaluatedAt: nowStr, UpdatedAt: nowStr,
		})
	}
	if len(evals) > 0 {
		if err := s.store.UpdateEdgeCertificateEvaluationsTx(ctx, evals); err != nil {
			return EvaluateCertsResponse{}, err
		}
	}
	s.appendAudit(ctx, cleanActor, "edge.certs.evaluated", "batch", "success", "", "edge certificates evaluated", map[string]any{
		"total": resp.Summary.Total, "renewal_due": resp.Summary.RenewalDue, "critical": resp.Summary.Critical,
	})
	return resp, nil
}

// RecordCertificateRenewal validates newNotAfter via modules/edge, rejects expired/invalid dates,
// commits renewal atomically with edge.cert.renewed, and appends an audit entry.
func (s *Service) RecordCertificateRenewal(ctx context.Context, id, newNotAfter, actor string) (store.EdgeCertificateRecord, error) {
	cleanID, err := validateSlug(id)
	if err != nil {
		return store.EdgeCertificateRecord{}, err
	}
	cleanActor, err := validateActor(actor)
	if err != nil {
		return store.EdgeCertificateRecord{}, err
	}
	if hasControl(newNotAfter) || strings.TrimSpace(newNotAfter) == "" {
		return store.EdgeCertificateRecord{}, ErrInvalidInput
	}
	if !s.ModuleAvailable(ctx) {
		return store.EdgeCertificateRecord{}, ErrModuleUnavailable
	}
	existing, err := s.store.GetEdgeCertificate(ctx, cleanID)
	if err != nil {
		return store.EdgeCertificateRecord{}, err
	}
	cleanNotAfter := strings.TrimSpace(newNotAfter)
	nowStr := s.nowRFC3339()
	var resp EvaluateCertsResponse
	if err := s.callModule(ctx, "/v1/evaluate-certificates", EvaluateCertsRequest{
		NowUTC: nowStr,
		Certificates: []CertificateInput{{
			CertID: existing.ID, Domain: existing.Domain, NotAfter: cleanNotAfter,
			AutoRenew: existing.AutoRenew, MonitorID: existing.MonitorID,
		}},
	}, &resp, DefaultPlanTimeout); err != nil {
		return store.EdgeCertificateRecord{}, err
	}
	if len(resp.Results) != 1 {
		return store.EdgeCertificateRecord{}, ErrValidationFailed
	}
	res := resp.Results[0]
	if res.State == "invalid_expiry" || res.State == "expired" {
		return store.EdgeCertificateRecord{}, fmt.Errorf("%w: %s", ErrValidationFailed, res.State)
	}
	renewRec := store.EdgeCertificateRecord{
		ID: existing.ID, NotAfter: cleanNotAfter, State: res.State, DaysLeft: res.DaysLeft,
		RenewRecommended: res.RenewRecommended, LastRenewedAt: nowStr,
		LastEvaluatedAt: nowStr, UpdatedAt: nowStr,
	}
	idemKey := fmt.Sprintf("edge:cert:renewed:%s:%s", existing.ID, cleanNotAfter)
	committed, err := s.store.CommitEdgeCertificateRenewalTx(ctx, renewRec, func(tx *sql.Tx) error {
		_, _, perr := s.outbox.PublishTx(ctx, tx, events.PublishInput{
			TenantID: existing.TenantID, Topic: TopicEdgeCertRenewed, IdempotencyKey: idemKey,
			Payload: map[string]any{
				"cert_id": existing.ID, "project_id": existing.ProjectID,
				"domain": existing.Domain, "not_after": cleanNotAfter, "state": res.State,
			},
		})
		return perr
	})
	if err != nil {
		return store.EdgeCertificateRecord{}, err
	}
	s.appendAudit(ctx, cleanActor, "edge.cert.renewed", existing.ID, "success", existing.ProjectID, "edge certificate renewed", map[string]any{
		"not_after": cleanNotAfter, "state": res.State,
	})
	return committed, nil
}

// ConsumeEnvelope handles health.cert.expiring events with edge.* loop guard and offline fallback.
func (s *Service) ConsumeEnvelope(ctx context.Context, env modulecontract.EventEnvelope) error {
	if strings.HasPrefix(env.Topic, "edge.") || env.Topic != TopicHealthCertExpiring {
		return nil
	}
	var payload healthCertExpiringPayload
	if err := json.Unmarshal(env.Payload, &payload); err != nil {
		return nil
	}
	monitorID := strings.TrimSpace(payload.MonitorID)
	if monitorID == "" || hasControl(monitorID) {
		return nil
	}
	existing, err := s.store.GetEdgeCertificateByMonitorID(ctx, monitorID)
	certID := "mon-" + sanitizeSlug(monitorID, 60)
	domain := sanitizeSlug(monitorID, 40) + ".monitor.internal"
	if fqdn, ok := validateFQDN(payload.Name); ok {
		domain = fqdn
	}
	tenantID, projectID := "default", ""
	autoRenew := true
	if err == nil {
		certID, domain = existing.ID, existing.Domain
		tenantID, projectID, autoRenew = existing.TenantID, existing.ProjectID, existing.AutoRenew
	} else if !errors.Is(err, store.ErrNotFound) {
		return err
	}
	notAfter := strings.TrimSpace(payload.NotAfter)
	if notAfter == "" || hasControl(notAfter) {
		notAfter = s.nowUTC().Add(time.Duration(payload.DaysLeft) * 24 * time.Hour).Format(time.RFC3339)
	}
	if parsed, perr := time.Parse(time.RFC3339Nano, notAfter); perr == nil {
		notAfter = parsed.UTC().Format(time.RFC3339Nano)
	} else {
		notAfter = "0001-01-01T00:00:00Z"
	}
	if len(notAfter) < 10 || len(notAfter) > 64 {
		notAfter = "0001-01-01T00:00:00Z"
	}
	nowStr := s.nowRFC3339()
	state, daysLeft, renewRec := classifyCertExpiryFallback(s.nowUTC(), notAfter, 30, 7)
	if s.ModuleAvailable(ctx) {
		var resp EvaluateCertsResponse
		if merr := s.callModule(ctx, "/v1/evaluate-certificates", EvaluateCertsRequest{
			NowUTC: nowStr,
			Certificates: []CertificateInput{{
				CertID: certID, Domain: domain, NotAfter: notAfter, AutoRenew: autoRenew, MonitorID: monitorID,
			}},
		}, &resp, DefaultPlanTimeout); merr == nil && len(resp.Results) == 1 {
			state, daysLeft, renewRec = resp.Results[0].State, resp.Results[0].DaysLeft, resp.Results[0].RenewRecommended
		}
	}
	_, err = s.store.UpsertEdgeCertificate(ctx, store.EdgeCertificateRecord{
		ID: certID, TenantID: tenantID, ProjectID: projectID, Domain: domain,
		MonitorID: monitorID, NotAfter: notAfter, AutoRenew: autoRenew,
		State: state, DaysLeft: daysLeft, RenewRecommended: renewRec,
		LastEvaluatedAt: nowStr, Source: "health_event", CreatedAt: nowStr, UpdatedAt: nowStr,
	})
	return err
}
