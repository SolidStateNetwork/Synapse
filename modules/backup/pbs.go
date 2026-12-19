package backup

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/probeguard"
)

// Fixed error_class values returned by POST /v1/pbs-status (never echoing tokens, URLs, IPs, or raw bodies).
const (
	PBSErrNone           = ""
	PBSErrInvalidTarget  = "invalid_target"
	PBSErrBlockedAddress = "blocked_address"
	PBSErrAuthError      = "auth_error"
	PBSErrTimeout        = "timeout"
	PBSErrDNS            = "dns"
	PBSErrTLS            = "tls"
	PBSErrUpstreamError  = "upstream_error"
	PBSErrBadResponse    = "bad_response"

	discardPBSRespLimit = 4 << 10
	maxPBSAuthIDLen     = 256
	maxPBSAuthSecretLen = 512
)

// PBSStatusRequest is the JSON body accepted by POST /v1/pbs-status.
type PBSStatusRequest struct {
	BaseURL    string `json:"base_url"`
	Datastore  string `json:"datastore"`
	Node       string `json:"node,omitempty"`
	AuthID     string `json:"auth_id"`
	AuthSecret string `json:"auth_secret"`
	StaleHours int    `json:"stale_hours,omitempty"`
	TimeoutMS  int    `json:"timeout_ms,omitempty"`
	Now        string `json:"now,omitempty"`
}

// PBSStatusResponse is the sanitized health summary returned by POST /v1/pbs-status.
type PBSStatusResponse struct {
	OK                bool   `json:"ok"`
	Healthy           bool   `json:"healthy"`
	Datastore         string `json:"datastore"`
	SnapshotCount     int    `json:"snapshot_count"`
	LatestBackupAt    string `json:"latest_backup_at"`
	Stale             bool   `json:"stale"`
	UnverifiedCount   int    `json:"unverified_count"`
	FailedVerifyCount int    `json:"failed_verify_count"`
	ErrorClass        string `json:"error_class"`
}

type pbsSnapshotsPayload struct {
	Data []struct {
		BackupTime   int64 `json:"backup-time"`
		Verification *struct {
			State string `json:"state"`
		} `json:"verification"`
	} `json:"data"`
}

type pbsVerifyTasksPayload struct {
	Data []struct {
		Status string `json:"status"`
	} `json:"data"`
}

func (e *Engine) handlePBSStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, PBSErrInvalidTarget, "method not allowed")
		return
	}
	var req PBSStatusRequest
	if msg, ok := decodeStrictJSON(w, r, MaxControlRequestBytes, &req); !ok {
		writeError(w, http.StatusBadRequest, PBSErrInvalidTarget, msg)
		return
	}
	resp, err := e.CheckPBSStatus(r.Context(), req)
	if err != nil {
		writeError(w, http.StatusBadRequest, PBSErrInvalidTarget, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

// CheckPBSStatus performs read-only PBS snapshot and verify-task inspection via internal/probeguard.
func (e *Engine) CheckPBSStatus(ctx context.Context, req PBSStatusRequest) (PBSStatusResponse, error) {
	if req.StaleHours < 0 || req.StaleHours > MaxPBSStaleHours {
		return PBSStatusResponse{}, errors.New("invalid stale_hours")
	}
	if req.TimeoutMS < 0 {
		return PBSStatusResponse{}, errors.New("invalid timeout_ms")
	}
	nowUTC, err := e.resolveNow(req.Now)
	if err != nil {
		return PBSStatusResponse{}, err
	}

	sanitizedDS := ""
	if isValidSlugID(req.Datastore) {
		sanitizedDS = req.Datastore
	} else {
		return failedPBSStatus("", PBSErrInvalidTarget), nil
	}

	node := req.Node
	if node == "" {
		node = "localhost"
	}
	if !isValidSlugID(node) {
		return failedPBSStatus(sanitizedDS, PBSErrInvalidTarget), nil
	}
	if !validPBSAuth(req.AuthID, req.AuthSecret) {
		return failedPBSStatus(sanitizedDS, PBSErrInvalidTarget), nil
	}
	if err := e.guard.ValidateURL(req.BaseURL); err != nil {
		return failedPBSStatus(sanitizedDS, PBSErrInvalidTarget), nil
	}
	parsedBase, err := url.Parse(req.BaseURL)
	if err != nil || parsedBase.RawQuery != "" || parsedBase.Fragment != "" {
		return failedPBSStatus(sanitizedDS, PBSErrInvalidTarget), nil
	}

	reqCtx, cancel := context.WithTimeout(ctx, clampPBSTimeout(req.TimeoutMS))
	defer cancel()

	if err := e.guard.CheckHost(reqCtx, parsedBase.Hostname()); err != nil {
		return failedPBSStatus(sanitizedDS, classifyPBSError(err)), nil
	}

	base := strings.TrimRight(req.BaseURL, "/")
	authHeader := "PBSAPIToken=" + req.AuthID + ":" + req.AuthSecret
	snapURL := base + "/api2/json/admin/datastore/" + req.Datastore + "/snapshots"
	taskURL := base + "/api2/json/nodes/" + node + "/tasks?typefilter=verify"

	snapBody, errClass := e.doPBSGet(reqCtx, snapURL, authHeader)
	if errClass != PBSErrNone {
		return failedPBSStatus(sanitizedDS, errClass), nil
	}
	var snaps pbsSnapshotsPayload
	if err := json.Unmarshal(snapBody, &snaps); err != nil || snaps.Data == nil {
		return failedPBSStatus(sanitizedDS, PBSErrBadResponse), nil
	}

	taskBody, errClass := e.doPBSGet(reqCtx, taskURL, authHeader)
	if errClass != PBSErrNone {
		return failedPBSStatus(sanitizedDS, errClass), nil
	}
	var tasks pbsVerifyTasksPayload
	if err := json.Unmarshal(taskBody, &tasks); err != nil || tasks.Data == nil {
		return failedPBSStatus(sanitizedDS, PBSErrBadResponse), nil
	}

	staleHours := req.StaleHours
	if staleHours == 0 {
		staleHours = DefaultPBSStaleHours
	}

	var maxBackupTime int64
	unverifiedCount := 0
	for _, s := range snaps.Data {
		if s.BackupTime <= 0 {
			return failedPBSStatus(sanitizedDS, PBSErrBadResponse), nil
		}
		if s.BackupTime > maxBackupTime {
			maxBackupTime = s.BackupTime
		}
		if s.Verification == nil || !strings.EqualFold(strings.TrimSpace(s.Verification.State), "ok") {
			unverifiedCount++
		}
	}

	failedVerifyCount := 0
	for _, t := range tasks.Data {
		st := strings.TrimSpace(t.Status)
		if strings.EqualFold(st, "OK") || strings.EqualFold(st, "RUNNING") {
			continue
		}
		failedVerifyCount++
	}

	snapshotCount := len(snaps.Data)
	latestBackupAt := ""
	stale := true
	if snapshotCount > 0 {
		latest := time.Unix(maxBackupTime, 0).UTC()
		latestBackupAt = latest.Format(time.RFC3339)
		stale = nowUTC.Sub(latest) > time.Duration(staleHours)*time.Hour
	}

	healthy := snapshotCount > 0 && !stale && unverifiedCount == 0 && failedVerifyCount == 0
	return PBSStatusResponse{
		OK:                true,
		Healthy:           healthy,
		Datastore:         sanitizedDS,
		SnapshotCount:     snapshotCount,
		LatestBackupAt:    latestBackupAt,
		Stale:             stale,
		UnverifiedCount:   unverifiedCount,
		FailedVerifyCount: failedVerifyCount,
		ErrorClass:        PBSErrNone,
	}, nil
}

func (e *Engine) doPBSGet(ctx context.Context, targetURL, authHeader string) ([]byte, string) {
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return nil, PBSErrInvalidTarget
	}
	httpReq.Header.Set("Authorization", authHeader)
	httpReq.Header.Set("Accept", "application/json")
	httpReq.Header.Set("User-Agent", "synapse-backup/"+e.version)

	resp, err := e.httpClient.Do(httpReq)
	if err != nil {
		return nil, classifyPBSError(err)
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, discardPBSRespLimit))
		return nil, PBSErrInvalidTarget
	}
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, discardPBSRespLimit))
		return nil, PBSErrAuthError
	}
	if resp.StatusCode >= 500 {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, discardPBSRespLimit))
		return nil, PBSErrUpstreamError
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, discardPBSRespLimit))
		return nil, PBSErrBadResponse
	}

	data, err := io.ReadAll(io.LimitReader(resp.Body, MaxPBSResponseBytes+1))
	if err != nil {
		return nil, classifyPBSError(err)
	}
	if len(data) > MaxPBSResponseBytes {
		return nil, PBSErrBadResponse
	}
	return data, PBSErrNone
}

func validPBSAuth(authID, authSecret string) bool {
	if authID == "" || len(authID) > maxPBSAuthIDLen || hasControlChars(authID) || strings.ContainsAny(authID, " \t:") {
		return false
	}
	if authSecret == "" || len(authSecret) > maxPBSAuthSecretLen || hasControlChars(authSecret) || strings.ContainsAny(authSecret, " \t") {
		return false
	}
	return true
}

func clampPBSTimeout(ms int) time.Duration {
	switch {
	case ms == 0:
		return DefaultPBSTimeoutMS * time.Millisecond
	case ms < MinPBSTimeoutMS:
		return MinPBSTimeoutMS * time.Millisecond
	case ms > MaxPBSTimeoutMS:
		return MaxPBSTimeoutMS * time.Millisecond
	default:
		return time.Duration(ms) * time.Millisecond
	}
}

func failedPBSStatus(datastore, errClass string) PBSStatusResponse {
	return PBSStatusResponse{
		OK:         true,
		Healthy:    false,
		Datastore:  datastore,
		ErrorClass: errClass,
	}
}

func classifyPBSError(err error) string {
	if err == nil {
		return PBSErrNone
	}
	var dnsErr *net.DNSError
	var netErr net.Error
	var certErr *tls.CertificateVerificationError
	var recordErr tls.RecordHeaderError
	var alertErr tls.AlertError
	var authErr x509.UnknownAuthorityError
	var hostErr x509.HostnameError
	var invalidErr x509.CertificateInvalidError
	switch {
	case errors.Is(err, probeguard.ErrInvalidURL):
		return PBSErrInvalidTarget
	case errors.Is(err, probeguard.ErrBlocked):
		return PBSErrBlockedAddress
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &netErr) && netErr.Timeout():
		return PBSErrTimeout
	case errors.As(err, &dnsErr):
		return PBSErrDNS
	case errors.As(err, &certErr), errors.As(err, &recordErr), errors.As(err, &alertErr), errors.As(err, &authErr), errors.As(err, &hostErr), errors.As(err, &invalidErr), errors.Is(err, http.ErrSchemeMismatch):
		return PBSErrTLS
	default:
		return PBSErrUpstreamError
	}
}
