package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/SolidStateNetwork/Synapse/internal/archivesvc"
)

const maxArchiveQueryValueBytes = 64

// Public API DTOs intentionally omit actor, signing_key_b64, known_secrets, ignore_dup,
// and path-supplied IDs so DisallowUnknownFields rejects spoofed fields with HTTP 400.
type archivePolicyCreatePayload struct {
	ID            string `json:"id"`
	TenantID      string `json:"tenant_id,omitempty"`
	ProjectID     string `json:"project_id"`
	NodeID        string `json:"node_id,omitempty"`
	Name          string `json:"name"`
	MetricKind    string `json:"metric_kind"`
	WindowKind    string `json:"window_kind"`
	RetentionDays int    `json:"retention_days"`
	Enabled       bool   `json:"enabled"`
}

type archivePolicyPatchPayload struct {
	NodeID        *string `json:"node_id,omitempty"`
	Name          *string `json:"name,omitempty"`
	MetricKind    *string `json:"metric_kind,omitempty"`
	WindowKind    *string `json:"window_kind,omitempty"`
	RetentionDays *int    `json:"retention_days,omitempty"`
	Enabled       *bool   `json:"enabled,omitempty"`
}

type archivePrunePayload struct {
	PolicyID string `json:"policy_id,omitempty"`
}

type archiveRollupCompactPayload struct {
	ID          string                    `json:"id,omitempty"`
	TenantID    string                    `json:"tenant_id,omitempty"`
	ProjectID   string                    `json:"project_id"`
	NodeID      string                    `json:"node_id,omitempty"`
	PolicyID    string                    `json:"policy_id,omitempty"`
	MetricKind  string                    `json:"metric_kind"`
	WindowKind  string                    `json:"window_kind"`
	BucketStart string                    `json:"bucket_start"`
	BucketEnd   string                    `json:"bucket_end"`
	Samples     []archivesvc.RollupSample `json:"samples"`
}

type archiveSnapshotSealPayload struct {
	SnapshotID         string `json:"snapshot_id,omitempty"`
	TenantID           string `json:"tenant_id,omitempty"`
	ProjectID          string `json:"project_id,omitempty"`
	PolicyID           string `json:"policy_id,omitempty"`
	FromSeq            int64  `json:"from_seq,omitempty"`
	ToSeq              int64  `json:"to_seq,omitempty"`
	PrevSnapshotSHA256 string `json:"prev_snapshot_sha256,omitempty"`
}

type archiveSnapshotVerifyPayload struct {
	Snapshot                   *archivesvc.SealedAuditSnapshot `json:"snapshot,omitempty"`
	ExpectedSnapshotSHA256     *string                         `json:"expected_snapshot_sha256,omitempty"`
	ExpectedPrevSnapshotSHA256 *string                         `json:"expected_prev_snapshot_sha256,omitempty"`
}

type archiveReportGeneratePayload struct {
	ReportID    string `json:"report_id,omitempty"`
	TenantID    string `json:"tenant_id,omitempty"`
	ProjectID   string `json:"project_id"`
	PolicyID    string `json:"policy_id,omitempty"`
	PeriodLabel string `json:"period_label"`
	Notes       string `json:"notes,omitempty"`
}

func (s *Server) serveArchiveCreatePolicy(w http.ResponseWriter, r *http.Request, svc *archivesvc.Service, actor string) {
	if rejectArchiveQuery(r) {
		writeArchiveError(w, archivesvc.ErrInvalidInput)
		return
	}
	var body archivePolicyCreatePayload
	if err := decodeArchiveJSON(r, &body, false); err != nil {
		writeArchiveError(w, err)
		return
	}
	if strings.TrimSpace(body.ID) == "prune" {
		writeArchiveError(w, archivesvc.ErrInvalidInput)
		return
	}
	ctx, cancel := s.beginArchiveMutation(r.Context(), w)
	defer cancel()
	created, err := svc.CreatePolicy(ctx, archivesvc.PolicyInput{
		ID: body.ID, TenantID: body.TenantID, ProjectID: body.ProjectID,
		NodeID: body.NodeID, Name: body.Name, MetricKind: body.MetricKind,
		WindowKind: body.WindowKind, RetentionDays: body.RetentionDays,
		Enabled: body.Enabled, Actor: actor,
	})
	if err != nil {
		writeArchiveError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"ok": true, "mode": "shadow", "policy": created})
}

func (s *Server) serveArchivePatchPolicy(w http.ResponseWriter, r *http.Request, svc *archivesvc.Service, actor, id string) {
	if !isValidArchiveSlug(id) || rejectArchiveQuery(r) {
		writeArchiveError(w, archivesvc.ErrInvalidInput)
		return
	}
	var body archivePolicyPatchPayload
	if err := decodeArchiveJSON(r, &body, false); err != nil {
		writeArchiveError(w, err)
		return
	}
	ctx, cancel := s.beginArchiveMutation(r.Context(), w)
	defer cancel()
	updated, err := svc.PatchPolicy(ctx, archivesvc.PolicyPatchInput{
		ID: id, NodeID: body.NodeID, Name: body.Name, MetricKind: body.MetricKind,
		WindowKind: body.WindowKind, RetentionDays: body.RetentionDays,
		Enabled: body.Enabled, Actor: actor,
	})
	if err != nil {
		writeArchiveError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "mode": "shadow", "policy": updated})
}

func (s *Server) serveArchivePrune(w http.ResponseWriter, r *http.Request, svc *archivesvc.Service, actor string) {
	if rejectArchiveQuery(r) {
		writeArchiveError(w, archivesvc.ErrInvalidInput)
		return
	}
	var body archivePrunePayload
	if err := decodeArchiveJSON(r, &body, true); err != nil {
		writeArchiveError(w, err)
		return
	}
	if body.PolicyID != "" {
		pid := strings.TrimSpace(body.PolicyID)
		if !isValidArchiveSlug(pid) || pid == "prune" {
			writeArchiveError(w, archivesvc.ErrInvalidInput)
			return
		}
		body.PolicyID = pid
	}
	ctx, cancel := s.beginArchiveMutation(r.Context(), w)
	defer cancel()
	res, err := svc.PruneExpired(ctx, body.PolicyID, actor)
	if err != nil {
		writeArchiveError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "mode": "shadow", "result": res})
}

func (s *Server) serveArchiveCompactRollup(w http.ResponseWriter, r *http.Request, svc *archivesvc.Service, actor string) {
	if rejectArchiveQuery(r) {
		writeArchiveError(w, archivesvc.ErrInvalidInput)
		return
	}
	var body archiveRollupCompactPayload
	if err := decodeArchiveJSON(r, &body, false); err != nil {
		writeArchiveError(w, err)
		return
	}
	if strings.TrimSpace(body.ID) == "compact" {
		writeArchiveError(w, archivesvc.ErrInvalidInput)
		return
	}
	ctx, cancel := s.beginArchiveMutation(r.Context(), w)
	defer cancel()
	rec, err := svc.CompactRollup(ctx, archivesvc.CompactRollupInput{
		ID: body.ID, TenantID: body.TenantID, ProjectID: body.ProjectID,
		NodeID: body.NodeID, PolicyID: body.PolicyID, MetricKind: body.MetricKind,
		WindowKind: body.WindowKind, BucketStart: body.BucketStart,
		BucketEnd: body.BucketEnd, Samples: body.Samples, Actor: actor,
	})
	if err != nil {
		writeArchiveError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"ok": true, "mode": "shadow", "rollup": rec})
}

func (s *Server) serveArchiveSealSnapshot(w http.ResponseWriter, r *http.Request, svc *archivesvc.Service, actor string) {
	if rejectArchiveQuery(r) {
		writeArchiveError(w, archivesvc.ErrInvalidInput)
		return
	}
	var body archiveSnapshotSealPayload
	if err := decodeArchiveJSON(r, &body, true); err != nil {
		writeArchiveError(w, err)
		return
	}
	if strings.TrimSpace(body.SnapshotID) == "seal" {
		writeArchiveError(w, archivesvc.ErrInvalidInput)
		return
	}
	ctx, cancel := s.beginArchiveMutation(r.Context(), w)
	defer cancel()
	rec, err := svc.SealAuditSnapshot(ctx, archivesvc.SealSnapshotInput{
		SnapshotID: body.SnapshotID, TenantID: body.TenantID, ProjectID: body.ProjectID,
		PolicyID: body.PolicyID, FromSeq: body.FromSeq, ToSeq: body.ToSeq,
		PrevSnapshotSHA256: body.PrevSnapshotSHA256, Actor: actor,
	})
	if err != nil {
		writeArchiveError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"ok": true, "mode": "shadow", "snapshot": rec})
}

func (s *Server) serveArchiveVerifySnapshot(w http.ResponseWriter, r *http.Request, svc *archivesvc.Service, actor, id string) {
	if !isValidArchiveSlug(id) || rejectArchiveQuery(r) {
		writeArchiveError(w, archivesvc.ErrInvalidInput)
		return
	}
	var body archiveSnapshotVerifyPayload
	if err := decodeArchiveJSON(r, &body, true); err != nil {
		writeArchiveError(w, err)
		return
	}
	ctx, cancel := s.beginArchiveMutation(r.Context(), w)
	defer cancel()
	in := archivesvc.VerifySnapshotInput{
		ExpectedSnapshotSHA256:     body.ExpectedSnapshotSHA256,
		ExpectedPrevSnapshotSHA256: body.ExpectedPrevSnapshotSHA256,
		Actor:                      actor,
	}
	if body.Snapshot != nil {
		rec, err := svc.GetSnapshot(ctx, id)
		if err != nil {
			writeArchiveError(w, err)
			return
		}
		if body.Snapshot.SnapshotID != rec.ID || body.Snapshot.ProjectID != rec.ProjectID {
			writeArchiveError(w, archivesvc.ErrInvalidInput)
			return
		}
		if body.ExpectedSnapshotSHA256 != nil && *body.ExpectedSnapshotSHA256 != rec.SnapshotSHA256 {
			writeArchiveError(w, archivesvc.ErrSignatureInvalid)
			return
		}
		if body.ExpectedPrevSnapshotSHA256 != nil && *body.ExpectedPrevSnapshotSHA256 != rec.PrevSnapshotSHA256 {
			writeArchiveError(w, archivesvc.ErrSignatureInvalid)
			return
		}
		snapSHA, prevSHA := rec.SnapshotSHA256, rec.PrevSnapshotSHA256
		in.TenantID = rec.TenantID
		in.Snapshot = body.Snapshot
		in.ExpectedSnapshotSHA256 = &snapSHA
		in.ExpectedPrevSnapshotSHA256 = &prevSHA
	} else {
		in.SnapshotID = id
	}
	resp, err := svc.VerifyAuditSnapshot(ctx, in)
	if err != nil && !errors.Is(err, archivesvc.ErrSignatureInvalid) && !errors.Is(err, archivesvc.ErrChainBroken) {
		writeArchiveError(w, err)
		return
	}
	if err != nil || !resp.Valid {
		msg := "archive audit snapshot signature verification failed"
		if err != nil {
			_, msg = archiveErrorCodeAndMsg(err)
		}
		payload := map[string]any{
			"ok": false, "mode": "shadow", "error": msg,
			"valid": false, "signature_valid": resp.SignatureValid, "chain_valid": resp.ChainValid,
		}
		if resp.ErrorClass != "" {
			payload["error_class"] = resp.ErrorClass
		}
		if resp.BrokenAtSeq > 0 {
			payload["broken_at_seq"] = resp.BrokenAtSeq
		}
		writeJSON(w, http.StatusUnprocessableEntity, payload)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "mode": "shadow", "verification": resp})
}

func (s *Server) serveArchiveExportSnapshot(rawW, w http.ResponseWriter, r *http.Request, svc *archivesvc.Service, id string) {
	if !isValidArchiveSlug(id) || rejectArchiveQuery(r) {
		writeArchiveError(w, archivesvc.ErrInvalidInput)
		return
	}
	raw, err := svc.ExportAuditSnapshot(r.Context(), id)
	if err != nil {
		writeArchiveError(w, err)
		return
	}
	writeArchiveDownload(rawW, "application/json; charset=utf-8", id+".AuditSnapshot.json", raw)
}

func (s *Server) serveArchiveGenerateReport(w http.ResponseWriter, r *http.Request, svc *archivesvc.Service, actor string) {
	if rejectArchiveQuery(r) {
		writeArchiveError(w, archivesvc.ErrInvalidInput)
		return
	}
	var body archiveReportGeneratePayload
	if err := decodeArchiveJSON(r, &body, false); err != nil {
		writeArchiveError(w, err)
		return
	}
	if strings.TrimSpace(body.ReportID) == "generate" {
		writeArchiveError(w, archivesvc.ErrInvalidInput)
		return
	}
	ctx, cancel := s.beginArchiveMutation(r.Context(), w)
	defer cancel()
	rec, err := svc.GenerateComplianceReport(ctx, archivesvc.GenerateReportInput{
		ReportID: body.ReportID, TenantID: body.TenantID, ProjectID: body.ProjectID,
		PolicyID: body.PolicyID, PeriodLabel: body.PeriodLabel, Notes: body.Notes, Actor: actor,
	})
	if err != nil {
		writeArchiveError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"ok": true, "mode": "shadow", "report": rec})
}

func (s *Server) serveArchiveExportReport(rawW, w http.ResponseWriter, r *http.Request, svc *archivesvc.Service, id string) {
	if !isValidArchiveSlug(id) || r.URL.ForceQuery {
		writeArchiveError(w, archivesvc.ErrInvalidInput)
		return
	}
	q, err := parseStrictArchiveQuery(r.URL.RawQuery, "format")
	if err != nil {
		writeArchiveError(w, err)
		return
	}
	format := strings.ToLower(strings.TrimSpace(q.Get("format")))
	if format == "" {
		format = "json"
	}
	if format != "json" && format != "markdown" {
		writeArchiveError(w, archivesvc.ErrInvalidInput)
		return
	}
	rec, err := svc.GetReport(r.Context(), id)
	if err != nil {
		writeArchiveError(w, err)
		return
	}
	if format == "markdown" {
		writeArchiveDownload(rawW, "text/markdown; charset=utf-8", id+".compliance.md", []byte(rec.Markdown))
		return
	}
	raw, err := json.Marshal(rec)
	if err != nil {
		writeArchiveError(w, err)
		return
	}
	writeArchiveDownload(rawW, "application/json; charset=utf-8", id+".compliance.json", raw)
}

func writeArchiveDownload(rawW http.ResponseWriter, contentType, filename string, data []byte) {
	rawW.Header().Set("Cache-Control", "no-store")
	rawW.Header().Set("X-Content-Type-Options", "nosniff")
	rawW.Header().Set("Content-Type", contentType)
	rawW.Header().Set("Content-Disposition", `attachment; filename="`+filename+`"`)
	rawW.WriteHeader(http.StatusOK)
	_, _ = rawW.Write(data)
}

func (s *Server) serveArchiveDeleteSimple(w http.ResponseWriter, r *http.Request, id, actor string, del func(context.Context, string, string) error) {
	if !isValidArchiveSlug(id) || rejectArchiveQuery(r) {
		writeArchiveError(w, archivesvc.ErrInvalidInput)
		return
	}
	var empty struct{}
	if err := decodeArchiveJSON(r, &empty, true); err != nil {
		writeArchiveError(w, err)
		return
	}
	ctx, cancel := s.beginArchiveMutation(r.Context(), w)
	defer cancel()
	if err := del(ctx, id, actor); err != nil {
		writeArchiveError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "mode": "shadow", "deleted": id})
}

func rejectArchiveQuery(r *http.Request) bool {
	return r.URL.ForceQuery || r.URL.RawQuery != ""
}

func hasArchiveControlOrFormat(raw string) bool {
	if !utf8.ValidString(raw) {
		return true
	}
	for _, r := range raw {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return true
		}
	}
	return false
}

func parseStrictArchiveQuery(rawQuery string, allowedKeys ...string) (url.Values, error) {
	if rawQuery == "" {
		return url.Values{}, nil
	}
	if hasArchiveControlOrFormat(rawQuery) {
		return nil, archivesvc.ErrInvalidInput
	}
	q, err := url.ParseQuery(rawQuery)
	if err != nil {
		return nil, archivesvc.ErrInvalidInput
	}
	allowed := make(map[string]bool, len(allowedKeys))
	for _, k := range allowedKeys {
		allowed[k] = true
	}
	for k, vals := range q {
		if !allowed[k] || len(vals) > 1 || hasArchiveControlOrFormat(vals[0]) || len(vals[0]) > maxArchiveQueryValueBytes {
			return nil, archivesvc.ErrInvalidInput
		}
	}
	return q, nil
}

func parseArchiveQueryFields(r *http.Request, keys ...string) ([]string, int, error) {
	if r.URL.ForceQuery {
		return nil, 0, archivesvc.ErrInvalidInput
	}
	allowed := append(append([]string(nil), keys...), "limit")
	q, err := parseStrictArchiveQuery(r.URL.RawQuery, allowed...)
	if err != nil {
		return nil, 0, err
	}
	vals := make([]string, len(keys))
	for i, k := range keys {
		vals[i] = strings.TrimSpace(q.Get(k))
	}
	limit := defaultArchiveListLimit
	if rawLim := strings.TrimSpace(q.Get("limit")); rawLim != "" {
		n, convErr := strconv.Atoi(rawLim)
		if convErr != nil || n < 1 || n > maxArchiveListLimit {
			return nil, 0, archivesvc.ErrInvalidInput
		}
		limit = n
	}
	return vals, limit, nil
}
