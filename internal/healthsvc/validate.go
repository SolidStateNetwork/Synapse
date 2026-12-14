package healthsvc

import (
	"encoding/json"
	"io"
	"net"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/SolidStateNetwork/Synapse/internal/probeguard"
	"github.com/SolidStateNetwork/Synapse/internal/store"
)

var idPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,47}$`)

// DecodeInput rejects unknown fields, null, trailing values and bodies over 1 MiB.
// API adapters should map ErrInvalidInput to 400 without echoing the raw payload.
func DecodeInput(r io.Reader, in *MonitorInput) error {
	raw, err := io.ReadAll(io.LimitReader(r, (1<<20)+1))
	if err != nil || len(raw) > 1<<20 {
		return ErrInvalidInput
	}
	if strings.TrimSpace(string(raw)) == "null" {
		return ErrInvalidInput
	}
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(in); err != nil {
		return ErrInvalidInput
	}
	if _, err := dec.Token(); err != io.EOF {
		return ErrInvalidInput
	}
	return nil
}
func normalize(in MonitorInput) (store.HealthMonitorRecord, error) {
	if !idPattern.MatchString(in.ID) || !utf8.ValidString(in.Name) {
		return store.HealthMonitorRecord{}, ErrInvalidInput
	}
	in.Name = strings.TrimSpace(in.Name)
	if utf8.RuneCountInString(in.Name) < 1 || utf8.RuneCountInString(in.Name) > 80 || strings.ContainsFunc(in.Name, unicode.IsControl) {
		return store.HealthMonitorRecord{}, ErrInvalidInput
	}
	if err := validateTarget(in.Kind, in.Target); err != nil {
		return store.HealthMonitorRecord{}, ErrInvalidInput
	}
	if in.ExpectedStatus == 0 {
		in.ExpectedStatus = 200
	}
	if in.TimeoutMS == 0 {
		in.TimeoutMS = 3000
	}
	if in.IntervalS == 0 {
		in.IntervalS = 60
	}
	if in.FailureThreshold == 0 {
		in.FailureThreshold = 3
	}
	if in.RecoveryThreshold == 0 {
		in.RecoveryThreshold = 1
	}
	if in.ExpectedStatus < 100 || in.ExpectedStatus > 599 || in.TimeoutMS < 1000 || in.TimeoutMS > 10000 {
		return store.HealthMonitorRecord{}, ErrInvalidInput
	}
	if in.IntervalS < 15 || in.IntervalS > 3600 || in.FailureThreshold < 1 || in.FailureThreshold > 10 || in.RecoveryThreshold < 1 || in.RecoveryThreshold > 5 {
		return store.HealthMonitorRecord{}, ErrInvalidInput
	}
	days := slices.Clone(in.CertWarnDays)
	if days == nil {
		days = []int{14, 7, 3, 1}
	}
	if len(days) > 32 {
		return store.HealthMonitorRecord{}, ErrInvalidInput
	}
	for _, d := range days {
		if d < 1 || d > 3650 {
			return store.HealthMonitorRecord{}, ErrInvalidInput
		}
	}
	slices.SortFunc(days, func(a, b int) int { return b - a })
	days = slices.Compact(days)
	return store.HealthMonitorRecord{ID: in.ID, TenantID: "default", Name: in.Name, Kind: in.Kind, Target: in.Target, ExpectedStatus: in.ExpectedStatus, TimeoutMS: in.TimeoutMS, IntervalS: in.IntervalS, FailureThreshold: in.FailureThreshold, RecoveryThreshold: in.RecoveryThreshold, CertWarnDays: days, Enabled: in.Enabled}, nil
}
func validateTarget(kind, target string) error {
	if len(target) > probeguard.MaxURLLength || strings.ContainsFunc(target, unicode.IsSpace) || strings.ContainsFunc(target, unicode.IsControl) {
		return ErrInvalidInput
	}
	var host string
	switch kind {
	case "http":
		if err := probeguard.ValidateTargetURL(target); err != nil {
			return err
		}
		u, _ := url.Parse(target)
		// No query/fragment: credentials cannot be smuggled in token/cookie parameters.
		if u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.Contains(target, "#") || strings.Contains(target, "\\") {
			return ErrInvalidInput
		}
		host = u.Hostname()
	case "tcp", "tls":
		h, p, err := net.SplitHostPort(target)
		if err != nil || h == "" || strings.ContainsAny(h, "/@?#%\\") {
			return ErrInvalidInput
		}
		port, err := strconv.Atoi(p)
		if err != nil || port < 1 || port > 65535 {
			return ErrInvalidInput
		}
		host = h
	default:
		return ErrInvalidInput
	}
	_, err := probeguard.CheckLiteral(host)
	return err
}
