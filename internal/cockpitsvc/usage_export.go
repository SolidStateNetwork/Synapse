package cockpitsvc

import (
	"bytes"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
)

var (
	secretTokenRe = regexp.MustCompile(`(?i)(?:syn_[a-z0-9_]{8,}|ghp_[a-z0-9]{12,}|github_pat_[a-z0-9_]{12,}|sk-[a-z0-9_-]{12,}|sk_live_[a-z0-9_-]{12,}|AIza[a-z0-9_-]{20,}|AKIA[A-Z0-9]{16}|xox[baprs]-[a-z0-9-]{10,}|eyJ[a-zA-Z0-9_-]{10,}\.[a-zA-Z0-9_-]{10,})|-----BEGIN `)
	secretKVRe    = regexp.MustCompile(`(?i)\b(?:bearer\s+\S+|password\s*[=:]|secret\s*[=:]|token\s*[=:]|api[_-]?key\s*[=:])`)
	localPathRe   = regexp.MustCompile(`(?i)(?:/home/[a-z0-9_-]+(?:/|$)|/users/[a-z0-9_-]+(?:/|$)|/root/|/etc/|/var/(?:lib|run)/|/opt/|/tmp/|[a-z]:\\)`)
	urlRe         = regexp.MustCompile(`(?i)[a-z][a-z0-9+.-]*://`)
	ipv4Re        = regexp.MustCompile(`\d{1,3}(?:\.\d{1,3}){3}`)

	csvHeader = []string{
		"tenant_id",
		"period_start",
		"period_end",
		"scope",
		"provider_id",
		"provider_kind",
		"model",
		"request_count",
		"error_rows",
		"total_ai_units",
		"estimated_cost_micro_usd",
		"estimated_cost_usd",
	}
)

type usageGroupKey struct {
	scope        string
	providerID   string
	providerKind string
	model        string
}

func containsSecretPattern(s string) bool {
	return secretTokenRe.MatchString(s) || secretKVRe.MatchString(s)
}

// CheckCleanRoomLabel rejects control chars, URLs, IPs, local paths, PEM markers, and secret patterns.
func CheckCleanRoomLabel(raw string) error {
	if hasControlOrInvalidUTF8(raw) {
		return ErrCleanRoomViolation
	}
	if urlRe.MatchString(raw) || localPathRe.MatchString(raw) || containsSecretPattern(raw) {
		return ErrCleanRoomViolation
	}
	if ipv4Re.MatchString(raw) {
		for _, tok := range ipv4Re.FindAllString(raw, -1) {
			if _, err := netip.ParseAddr(tok); err == nil {
				return ErrCleanRoomViolation
			}
		}
	}
	// Reject bare or embedded IPv6 literals and CIDR prefixes containing colons.
	if strings.Contains(raw, ":") {
		for _, tok := range strings.FieldsFunc(raw, func(r rune) bool {
			return r == ' ' || r == '\t' || r == ',' || r == ';' || r == '(' || r == ')' || r == '[' || r == ']' || r == '=' || r == '"' || r == '\'' || r == '|'
		}) {
			if addr, err := netip.ParseAddr(tok); err == nil && addr.Is6() {
				return ErrCleanRoomViolation
			}
			if pfx, err := netip.ParsePrefix(tok); err == nil && pfx.Addr().Is6() {
				return ErrCleanRoomViolation
			}
			for _, seg := range strings.Split(tok, "/") {
				if addr, err := netip.ParseAddr(seg); err == nil && addr.Is6() {
					return ErrCleanRoomViolation
				}
			}
		}
	}
	return nil
}

// FormatMicroUSD renders a non-negative micro-USD integer as a deterministic 6-decimal USD string.
func FormatMicroUSD(micro int64) string {
	dollars := micro / 1_000_000
	frac := micro % 1_000_000
	if frac < 0 {
		frac = -frac
	}
	return fmt.Sprintf("%d.%06d", dollars, frac)
}

// csvSafeText neutralizes spreadsheet formula injection by prefixing values whose original
// or left-trimmed text begins with '=', '+', '-', '@', '\t', '\r', or '\n'.
func csvSafeText(s string) string {
	if s == "" {
		return ""
	}
	isFormulaStart := func(b byte) bool {
		switch b {
		case '=', '+', '-', '@', '\t', '\r', '\n':
			return true
		default:
			return false
		}
	}
	if isFormulaStart(s[0]) {
		return "'" + s
	}
	trimmed := strings.TrimLeftFunc(s, unicode.IsSpace)
	if trimmed != "" && isFormulaStart(trimmed[0]) {
		return "'" + s
	}
	return s
}

// BuildUsageExport deterministically aggregates tenant usage for external ERP billing (N2).
// ContentHash is the lowercase 64-hex SHA-256 digest of the exact rendered Payload bytes.
func BuildUsageExport(in UsageExportInput) (*UsageExportResult, error) {
	tenantID := strings.TrimSpace(in.TenantID)
	if !isValidSlug(tenantID) {
		return nil, fmt.Errorf("%w: invalid tenant_id", ErrInvalidInput)
	}
	if err := CheckCleanRoomLabel(tenantID); err != nil {
		return nil, err
	}
	format := strings.ToLower(strings.TrimSpace(in.Format))
	if format == "" {
		format = FormatJSON
	}
	if format != FormatJSON && format != FormatCSV {
		return nil, fmt.Errorf("%w: format must be json or csv", ErrInvalidInput)
	}
	if in.PeriodStart.IsZero() || in.PeriodEnd.IsZero() {
		return nil, fmt.Errorf("%w: period_start and period_end required", ErrInvalidInput)
	}
	pStart := in.PeriodStart.UTC()
	pEnd := in.PeriodEnd.UTC()
	if !pStart.Before(pEnd) {
		return nil, fmt.Errorf("%w: period_start must be before period_end", ErrInvalidInput)
	}
	if pEnd.Sub(pStart) > MaxExportWindow {
		return nil, fmt.Errorf("%w: export window exceeds 366 days", ErrInvalidInput)
	}
	if in.HostMetricSamples < 0 || in.ProbeSamples < 0 || in.ArchiveRollups < 0 {
		return nil, fmt.Errorf("%w: telemetry sample counts must be non-negative", ErrInvalidInput)
	}
	genAt := in.GeneratedAt.UTC()
	if in.GeneratedAt.IsZero() {
		genAt = pEnd
	}
	pStartStr := pStart.Format(time.RFC3339Nano)
	pEndStr := pEnd.Format(time.RFC3339Nano)

	groups := make(map[usageGroupKey]*UsageExportRow)
	var totalUnits, totalMicro int64
	for _, raw := range in.AIRows {
		if raw.TotalTokens < 0 {
			return nil, fmt.Errorf("%w: negative token count", ErrInvalidInput)
		}
		micro, ok := usdToMicro(raw.EstimatedCostUSD)
		if !ok {
			return nil, fmt.Errorf("%w: invalid cost value", ErrInvalidInput)
		}
		key := usageGroupKey{
			scope:        strings.TrimSpace(raw.Scope),
			providerID:   strings.TrimSpace(raw.ProviderID),
			providerKind: strings.TrimSpace(raw.ProviderKind),
			model:        strings.TrimSpace(raw.Model),
		}
		for _, lbl := range []string{key.scope, key.providerID, key.providerKind, key.model} {
			if err := CheckCleanRoomLabel(lbl); err != nil {
				return nil, err
			}
		}
		if totalUnits > math.MaxInt64-raw.TotalTokens {
			return nil, fmt.Errorf("%w: total_ai_units overflow", ErrOverflow)
		}
		if totalMicro > math.MaxInt64-micro {
			return nil, fmt.Errorf("%w: total_cost_micro_usd overflow", ErrOverflow)
		}
		totalUnits += raw.TotalTokens
		totalMicro += micro

		row, exists := groups[key]
		if !exists {
			row = &UsageExportRow{
				TenantID:     tenantID,
				PeriodStart:  pStartStr,
				PeriodEnd:    pEndStr,
				Scope:        key.scope,
				ProviderID:   key.providerID,
				ProviderKind: key.providerKind,
				Model:        key.model,
			}
			groups[key] = row
		}
		row.RequestCount++
		if strings.TrimSpace(raw.ErrorClass) != "" {
			row.ErrorRows++
		}
		row.TotalAIUnits += raw.TotalTokens
		row.EstimatedCostMicroUSD += micro
	}

	keys := make([]usageGroupKey, 0, len(groups))
	for k := range groups {
		keys = append(keys, k)
	}
	slices.SortFunc(keys, func(a, b usageGroupKey) int {
		if c := strings.Compare(a.scope, b.scope); c != 0 {
			return c
		}
		if c := strings.Compare(a.providerID, b.providerID); c != 0 {
			return c
		}
		if c := strings.Compare(a.providerKind, b.providerKind); c != 0 {
			return c
		}
		return strings.Compare(a.model, b.model)
	})

	rows := make([]UsageExportRow, 0, len(keys))
	for _, k := range keys {
		r := *groups[k]
		r.EstimatedCostUSD = FormatMicroUSD(r.EstimatedCostMicroUSD)
		rows = append(rows, r)
	}

	var payload []byte
	var err error
	if format == FormatCSV {
		payload, err = renderUsageCSV(rows)
	} else {
		doc := UsageExportDocument{
			SchemaVersion:     UsageExportSchemaVersion,
			TenantID:          tenantID,
			PeriodStart:       pStartStr,
			PeriodEnd:         pEndStr,
			GeneratedAt:       genAt.Format(time.RFC3339Nano),
			TotalAIUnits:      totalUnits,
			TotalCostMicroUSD: totalMicro,
			TotalCostUSD:      FormatMicroUSD(totalMicro),
			HostMetricSamples: in.HostMetricSamples,
			ProbeSamples:      in.ProbeSamples,
			ArchiveRollups:    in.ArchiveRollups,
			RowCount:          len(rows),
			Rows:              rows,
		}
		rawJSON, mErr := json.MarshalIndent(doc, "", "  ")
		if mErr != nil {
			err = fmt.Errorf("cockpit: marshal usage json: %w", mErr)
		} else {
			payload = append(rawJSON, '\n')
		}
	}
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(payload)
	return &UsageExportResult{
		TenantID:          tenantID,
		PeriodStart:       pStartStr,
		PeriodEnd:         pEndStr,
		Format:            format,
		TotalAIUnits:      totalUnits,
		TotalCostMicroUSD: totalMicro,
		TotalCostUSD:      FormatMicroUSD(totalMicro),
		HostMetricSamples: in.HostMetricSamples,
		ProbeSamples:      in.ProbeSamples,
		ArchiveRollups:    in.ArchiveRollups,
		RowCount:          len(rows),
		ContentHash:       hex.EncodeToString(sum[:]),
		Payload:           payload,
	}, nil
}

func renderUsageCSV(rows []UsageExportRow) ([]byte, error) {
	var buf bytes.Buffer
	w := csv.NewWriter(&buf)
	w.UseCRLF = false
	if err := w.Write(csvHeader); err != nil {
		return nil, err
	}
	for _, r := range rows {
		rec := []string{
			csvSafeText(r.TenantID),
			csvSafeText(r.PeriodStart),
			csvSafeText(r.PeriodEnd),
			csvSafeText(r.Scope),
			csvSafeText(r.ProviderID),
			csvSafeText(r.ProviderKind),
			csvSafeText(r.Model),
			strconv.FormatInt(r.RequestCount, 10),
			strconv.FormatInt(r.ErrorRows, 10),
			strconv.FormatInt(r.TotalAIUnits, 10),
			strconv.FormatInt(r.EstimatedCostMicroUSD, 10),
			r.EstimatedCostUSD,
		}
		if err := w.Write(rec); err != nil {
			return nil, err
		}
	}
	w.Flush()
	if err := w.Error(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
