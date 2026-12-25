package edge

import (
	"errors"
	"math"
	"net/http"
	"strings"
	"time"
)

// Certificate health state constants.
const (
	CertStateHealthy       = "healthy"
	CertStateRenewalDue    = "renewal_due"
	CertStateCritical      = "critical"
	CertStateExpired       = "expired"
	CertStateInvalidExpiry = "invalid_expiry"

	defaultWarnDays     = 30
	maxWarnDays         = 365
	defaultCriticalDays = 7
)

// CertificateInput describes a single TLS certificate expiry record to evaluate.
type CertificateInput struct {
	CertID    string `json:"cert_id"`
	Domain    string `json:"domain"`
	NotAfter  string `json:"not_after"`
	AutoRenew bool   `json:"auto_renew"`
	MonitorID string `json:"monitor_id,omitempty"`
}

// EvaluateCertsRequest is the JSON payload accepted by POST /v1/evaluate-certificates.
type EvaluateCertsRequest struct {
	NowUTC       string             `json:"now_utc"`
	WarnDays     int                `json:"warn_days,omitempty"`
	CriticalDays int                `json:"critical_days,omitempty"`
	Certificates []CertificateInput `json:"certificates"`
}

// CertificateResult reports the deterministic expiry classification for one certificate.
type CertificateResult struct {
	CertID           string `json:"cert_id"`
	Domain           string `json:"domain"`
	NotAfter         string `json:"not_after"`
	AutoRenew        bool   `json:"auto_renew"`
	MonitorID        string `json:"monitor_id,omitempty"`
	State            string `json:"state"`
	DaysLeft         int    `json:"days_left"`
	RenewRecommended bool   `json:"renew_recommended"`
}

// CertificateSummary aggregates counts across all evaluated certificate states.
type CertificateSummary struct {
	Total         int `json:"total"`
	Healthy       int `json:"healthy"`
	RenewalDue    int `json:"renewal_due"`
	Critical      int `json:"critical"`
	Expired       int `json:"expired"`
	InvalidExpiry int `json:"invalid_expiry"`
}

// EvaluateCertsResponse is the deterministic response returned by POST /v1/evaluate-certificates.
type EvaluateCertsResponse struct {
	OK           bool                `json:"ok"`
	NowUTC       string              `json:"now_utc"`
	WarnDays     int                 `json:"warn_days"`
	CriticalDays int                 `json:"critical_days"`
	Results      []CertificateResult `json:"results"`
	Summary      CertificateSummary  `json:"summary"`
}

func (e *Engine) handleEvaluateCertificates(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	var req EvaluateCertsRequest
	if status, msg, ok := decodeStrictJSON(w, r, MaxRequestBytes, &req); !ok {
		writeError(w, status, msg)
		return
	}
	resp, err := EvaluateCertificates(req)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

// EvaluateCertificates deterministically classifies certificate expiry states.
func EvaluateCertificates(req EvaluateCertsRequest) (EvaluateCertsResponse, error) {
	now, err := parseRFC3339Timestamp(req.NowUTC)
	if err != nil {
		return EvaluateCertsResponse{}, errors.New("invalid now_utc timestamp")
	}
	if req.WarnDays < 0 {
		return EvaluateCertsResponse{}, errors.New("warn_days must be non-negative")
	}
	if req.CriticalDays < 0 {
		return EvaluateCertsResponse{}, errors.New("critical_days must be non-negative")
	}
	if len(req.Certificates) > MaxCertificates {
		return EvaluateCertsResponse{}, errors.New("too many certificates")
	}

	warnDays := req.WarnDays
	if warnDays == 0 {
		warnDays = defaultWarnDays
	} else if warnDays > maxWarnDays {
		warnDays = maxWarnDays
	}

	criticalDays := req.CriticalDays
	if criticalDays == 0 {
		criticalDays = defaultCriticalDays
	}
	if criticalDays > warnDays {
		criticalDays = warnDays
	}

	critWindow := time.Duration(criticalDays) * 24 * time.Hour
	warnWindow := time.Duration(warnDays) * 24 * time.Hour

	results := make([]CertificateResult, 0, len(req.Certificates))
	summary := CertificateSummary{Total: len(req.Certificates)}

	for _, c := range req.Certificates {
		if !isValidSlugID(c.CertID) {
			return EvaluateCertsResponse{}, errors.New("invalid cert_id")
		}
		domain := strings.ToLower(strings.TrimSpace(c.Domain))
		if !isValidFQDN(domain) {
			return EvaluateCertsResponse{}, errors.New("invalid certificate domain")
		}
		if c.MonitorID != "" && !isValidSlugID(c.MonitorID) {
			return EvaluateCertsResponse{}, errors.New("invalid monitor_id")
		}

		res := CertificateResult{
			CertID:    c.CertID,
			Domain:    domain,
			NotAfter:  c.NotAfter,
			AutoRenew: c.AutoRenew,
			MonitorID: c.MonitorID,
		}

		notAfter, parseErr := parseRFC3339Timestamp(c.NotAfter)
		if parseErr != nil {
			res.NotAfter = ""
			res.State = CertStateInvalidExpiry
			res.DaysLeft = 0
			res.RenewRecommended = true
			summary.InvalidExpiry++
			results = append(results, res)
			continue
		}

		diff := notAfter.Sub(now)
		res.DaysLeft = int(math.Floor(diff.Hours() / 24))

		switch {
		case diff <= 0:
			res.State = CertStateExpired
			res.RenewRecommended = true
			summary.Expired++
		case diff <= critWindow:
			res.State = CertStateCritical
			res.RenewRecommended = true
			summary.Critical++
		case diff <= warnWindow:
			res.State = CertStateRenewalDue
			res.RenewRecommended = true
			summary.RenewalDue++
		default:
			res.State = CertStateHealthy
			res.RenewRecommended = false
			summary.Healthy++
		}
		results = append(results, res)
	}

	return EvaluateCertsResponse{
		OK:           true,
		NowUTC:       now.UTC().Format(time.RFC3339),
		WarnDays:     warnDays,
		CriticalDays: criticalDays,
		Results:      results,
		Summary:      summary,
	}, nil
}

func parseRFC3339Timestamp(raw string) (time.Time, error) {
	if hasControlOrInvalidUTF8(raw) {
		return time.Time{}, errors.New("invalid timestamp")
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return time.Time{}, errors.New("empty timestamp")
	}
	t, err := time.Parse(time.RFC3339Nano, trimmed)
	if err != nil {
		return time.Time{}, err
	}
	return t.UTC(), nil
}
