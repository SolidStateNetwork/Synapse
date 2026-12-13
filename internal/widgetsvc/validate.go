package widgetsvc

import (
	"fmt"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/SolidStateNetwork/Synapse/internal/store"
)

const (
	checkKindNone = "none"
	checkKindHTTP = "http"
	checkKindAPI  = "api"

	maxTitleRunes    = 80
	maxCategoryRunes = 40
	maxURLLen        = 2048
	minSortOrder     = -1000
	maxSortOrder     = 1000

	defaultExpectedStatus = 200
	defaultTimeoutMS      = 3000
	minTimeoutMS          = 1000
	maxTimeoutMS          = 10000
	defaultIntervalS      = 60
	minIntervalS          = 15
	maxIntervalS          = 3600

	defaultOpenMode = "new_tab"
	defaultAuthHint = "none"
)

var (
	idPattern   = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,47}$`)
	iconPattern = regexp.MustCompile(`^[a-z0-9-]{1,32}$`)
	hexLabel    = regexp.MustCompile(`^0x[0-9a-f]*$`)

	openModes = []string{"new_tab", "same_tab"}
	authHints = []string{"none", "vpn", "sso", "login"}
	allRoles  = []string{RoleAdmin, RoleOperator}
)

// invalid wraps ErrInvalidInput with a short reason that never echoes user-supplied values.
func invalid(reason string) error {
	return fmt.Errorf("%w: %s", ErrInvalidInput, reason)
}

// validateID enforces the tile identifier slug pattern.
func validateID(id string) (string, error) {
	id = strings.TrimSpace(id)
	if !idPattern.MatchString(id) {
		return "", invalid("id must match [a-z0-9][a-z0-9-]{1,47}")
	}
	return id, nil
}

func hasControlChars(s string) bool {
	return strings.IndexFunc(s, unicode.IsControl) >= 0
}

// validateText trims s and enforces a rune range and the absence of control characters.
func validateText(field, s string, minRunes, maxRunes int) (string, error) {
	s = strings.TrimSpace(s)
	n := utf8.RuneCountInString(s)
	if !utf8.ValidString(s) || n < minRunes || n > maxRunes {
		return "", invalid(fmt.Sprintf("%s must be %d-%d characters", field, minRunes, maxRunes))
	}
	if hasControlChars(s) {
		return "", invalid(field + " must not contain control characters")
	}
	return s, nil
}

// validateURL accepts only absolute http(s) URLs without userinfo and without dangerous IP literals.
func validateURL(field, raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", invalid(field + " is required")
	}
	if len(raw) > maxURLLen {
		return "", invalid(fmt.Sprintf("%s must be at most %d bytes", field, maxURLLen))
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", invalid(field + " is not a valid URL")
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", invalid(field + " scheme must be http or https")
	}
	if !u.IsAbs() || u.Opaque != "" || u.Hostname() == "" {
		return "", invalid(field + " must be absolute with a host")
	}
	if u.User != nil {
		return "", invalid(field + " must not contain credentials")
	}
	if err := checkHost(field, u.Hostname()); err != nil {
		return "", err
	}
	return raw, nil
}

// checkHost rejects unspecified, multicast, and link-local IP literals (including IPv4-mapped IPv6)
// as well as ambiguous numeric host spellings that resolvers may interpret as IPv4 addresses.
func checkHost(field, host string) error {
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	if host == "" {
		return invalid(field + " must be absolute with a host")
	}
	addr, err := netip.ParseAddr(host)
	if err != nil {
		labels := strings.Split(host, ".")
		last := labels[len(labels)-1]
		if isAllDigits(last) || hexLabel.MatchString(last) {
			return invalid(field + " host is an ambiguous numeric address")
		}
		return nil
	}
	addr = addr.WithZone("").Unmap()
	blocked := addr.IsUnspecified() || addr.IsMulticast() || addr.IsLinkLocalUnicast() ||
		addr.IsLinkLocalMulticast() || addr.IsInterfaceLocalMulticast() ||
		(addr.Is4() && addr.As4()[0] == 0)
	if blocked {
		return invalid(field + " host address is not allowed")
	}
	return nil
}

func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// normalizeRoles validates roles against the allow-list and returns a sorted, deduplicated, non-nil slice.
func normalizeRoles(in []string) ([]string, error) {
	out := []string{}
	for _, r := range in {
		r = strings.TrimSpace(r)
		if !slices.Contains(allRoles, r) {
			return nil, invalid("roles may only contain admin or operator")
		}
		if !slices.Contains(out, r) {
			out = append(out, r)
		}
	}
	slices.Sort(out)
	return out, nil
}

func enumOrDefault(field, value, def string, allowed []string) (string, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return def, nil
	}
	if !slices.Contains(allowed, value) {
		return "", invalid(fmt.Sprintf("%s must be one of %s", field, strings.Join(allowed, ", ")))
	}
	return value, nil
}

func intOrDefault(field string, value, def, minV, maxV int) (int, error) {
	if value == 0 {
		return def, nil
	}
	if value < minV || value > maxV {
		return 0, invalid(fmt.Sprintf("%s must be %d-%d", field, minV, maxV))
	}
	return value, nil
}

// applyCheck validates the status check and writes the normalized values into rec.
func applyCheck(rec *store.WidgetItemRecord, in *StatusCheckInput) error {
	rec.CheckKind = checkKindNone
	rec.CheckURL = ""
	rec.CheckExpectedStatus = defaultExpectedStatus
	rec.CheckTimeoutMS = defaultTimeoutMS
	rec.CheckIntervalS = defaultIntervalS
	if in == nil {
		return nil
	}
	kind := strings.TrimSpace(in.Kind)
	switch kind {
	case "", checkKindNone:
		return nil
	case checkKindHTTP, checkKindAPI:
	default:
		return invalid("status_check.kind must be one of none, http, api")
	}
	checkURL := rec.URL
	if strings.TrimSpace(in.URL) != "" {
		v, err := validateURL("status_check.url", in.URL)
		if err != nil {
			return err
		}
		checkURL = v
	}
	expected, err := intOrDefault("status_check.expected_status", in.ExpectedStatus, defaultExpectedStatus, 100, 599)
	if err != nil {
		return err
	}
	timeout, err := intOrDefault("status_check.timeout_ms", in.TimeoutMS, defaultTimeoutMS, minTimeoutMS, maxTimeoutMS)
	if err != nil {
		return err
	}
	interval, err := intOrDefault("status_check.interval_s", in.IntervalS, defaultIntervalS, minIntervalS, maxIntervalS)
	if err != nil {
		return err
	}
	rec.CheckKind = kind
	rec.CheckURL = checkURL
	rec.CheckExpectedStatus = expected
	rec.CheckTimeoutMS = timeout
	rec.CheckIntervalS = interval
	return nil
}

// buildRecord validates a full ItemInput and returns the normalized store record (timestamps unset).
func buildRecord(in ItemInput) (store.WidgetItemRecord, error) {
	var rec store.WidgetItemRecord
	var err error
	if rec.ID, err = validateID(in.ID); err != nil {
		return rec, err
	}
	if rec.Title, err = validateText("title", in.Title, 1, maxTitleRunes); err != nil {
		return rec, err
	}
	if rec.URL, err = validateURL("url", in.URL); err != nil {
		return rec, err
	}
	rec.Icon = strings.TrimSpace(in.Icon)
	if rec.Icon != "" && !iconPattern.MatchString(rec.Icon) {
		return rec, invalid("icon must match [a-z0-9-]{1,32}")
	}
	if rec.Category, err = validateText("category", in.Category, 0, maxCategoryRunes); err != nil {
		return rec, err
	}
	if in.SortOrder < minSortOrder || in.SortOrder > maxSortOrder {
		return rec, invalid(fmt.Sprintf("sort_order must be %d-%d", minSortOrder, maxSortOrder))
	}
	rec.SortOrder = in.SortOrder
	if rec.OpenMode, err = enumOrDefault("open_mode", in.OpenMode, defaultOpenMode, openModes); err != nil {
		return rec, err
	}
	if rec.AuthHint, err = enumOrDefault("auth_hint", in.AuthHint, defaultAuthHint, authHints); err != nil {
		return rec, err
	}
	if rec.Roles, err = normalizeRoles(in.Roles); err != nil {
		return rec, err
	}
	if err = applyCheck(&rec, in.StatusCheck); err != nil {
		return rec, err
	}
	rec.TenantID = "default"
	return rec, nil
}

// inputFromRecord converts a persisted record back into an ItemInput so patches can be re-validated.
func inputFromRecord(rec store.WidgetItemRecord) ItemInput {
	in := ItemInput{
		ID: rec.ID, Title: rec.Title, URL: rec.URL, Icon: rec.Icon, Category: rec.Category,
		SortOrder: rec.SortOrder, OpenMode: rec.OpenMode, AuthHint: rec.AuthHint,
		Roles: slices.Clone(rec.Roles),
	}
	if rec.CheckKind == checkKindHTTP || rec.CheckKind == checkKindAPI {
		in.StatusCheck = &StatusCheckInput{
			Kind: rec.CheckKind, URL: rec.CheckURL, ExpectedStatus: rec.CheckExpectedStatus,
			TimeoutMS: rec.CheckTimeoutMS, IntervalS: rec.CheckIntervalS,
		}
	}
	return in
}

// mergePatch applies non-nil patch fields onto the existing record's input representation.
func mergePatch(rec store.WidgetItemRecord, p ItemPatch) ItemInput {
	in := inputFromRecord(rec)
	if p.Title != nil {
		in.Title = *p.Title
	}
	if p.URL != nil {
		in.URL = *p.URL
		// A check that followed the tile URL keeps following it.
		if p.StatusCheck == nil && in.StatusCheck != nil && rec.CheckURL == rec.URL {
			in.StatusCheck.URL = ""
		}
	}
	if p.Icon != nil {
		in.Icon = *p.Icon
	}
	if p.Category != nil {
		in.Category = *p.Category
	}
	if p.SortOrder != nil {
		in.SortOrder = *p.SortOrder
	}
	if p.OpenMode != nil {
		in.OpenMode = *p.OpenMode
	}
	if p.AuthHint != nil {
		in.AuthHint = *p.AuthHint
	}
	if p.Roles != nil {
		in.Roles = slices.Clone(*p.Roles)
	}
	if p.StatusCheck != nil {
		sc := *p.StatusCheck
		in.StatusCheck = &sc
	}
	return in
}
