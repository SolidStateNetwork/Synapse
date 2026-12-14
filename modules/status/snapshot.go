package status

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	// MaxComponents caps the number of components accepted per snapshot request.
	MaxComponents = 200
	// MaxIncidents caps the number of incidents accepted per snapshot request.
	MaxIncidents = 100

	maxIDLen        = 64
	maxTitleLen     = 80
	maxBodyLen      = 2000
	maxTimestampLen = 64
)

// Component states accepted by POST /v1/snapshot.
const (
	StateOperational   = "operational"
	StateDegraded      = "degraded"
	StatePartialOutage = "partial_outage"
	StateMajorOutage   = "major_outage"
	StateMaintenance   = "maintenance"
	StateUnknown       = "unknown"
)

var (
	slugPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,47}$`)

	stateRanks = map[string]int{
		StateMajorOutage:   5,
		StatePartialOutage: 4,
		StateDegraded:      3,
		StateMaintenance:   2,
		StateUnknown:       1,
		StateOperational:   0,
	}
	incidentSeverities = map[string]bool{"minor": true, "major": true, "maintenance": true}
	incidentStates     = map[string]bool{"open": true, "resolved": true}
)

// SnapshotPage identifies the public status page being rendered.
type SnapshotPage struct {
	Slug  string `json:"slug"`
	Title string `json:"title"`
}

// SnapshotComponentInput is one component row supplied by the Core.
type SnapshotComponentInput struct {
	ID        string      `json:"id"`
	Name      string      `json:"name"`
	SortOrder int         `json:"sort_order"`
	State     string      `json:"state"`
	Uptime    []UptimeDay `json:"uptime,omitempty"`
	Uptime30D *float64    `json:"uptime_30d"`
}

// SnapshotIncident is one incident row; the same shape is used for input and output.
type SnapshotIncident struct {
	ID         string `json:"id"`
	Title      string `json:"title"`
	Body       string `json:"body"`
	Severity   string `json:"severity"`
	State      string `json:"state"`
	StartedAt  string `json:"started_at"`
	ResolvedAt string `json:"resolved_at"`
}

// SnapshotRequest is the POST /v1/snapshot body. Unknown fields are ignored and never echoed.
type SnapshotRequest struct {
	Page        SnapshotPage             `json:"page"`
	Components  []SnapshotComponentInput `json:"components"`
	Incidents   []SnapshotIncident       `json:"incidents"`
	GeneratedAt string                   `json:"generated_at"`
}

// SnapshotComponent is the public, allowlisted projection of a component.
type SnapshotComponent struct {
	ID        string      `json:"id"`
	Name      string      `json:"name"`
	State     string      `json:"state"`
	Uptime    []UptimeDay `json:"uptime,omitempty"`
	Uptime30D *float64    `json:"uptime_30d"`
}

// Snapshot is the sanitized, deterministic public status snapshot.
type Snapshot struct {
	Slug        string              `json:"slug"`
	Title       string              `json:"title"`
	Overall     string              `json:"overall"`
	Components  []SnapshotComponent `json:"components"`
	Incidents   []SnapshotIncident  `json:"incidents"`
	GeneratedAt string              `json:"generated_at"`
	ContentHash string              `json:"content_hash"`
}

// SnapshotResponse is the POST /v1/snapshot success envelope.
type SnapshotResponse struct {
	OK       bool     `json:"ok"`
	Snapshot Snapshot `json:"snapshot"`
}

// canonicalSnapshot is the hashed subset of Snapshot (everything except generated_at and the hash itself).
type canonicalSnapshot struct {
	Slug       string              `json:"slug"`
	Title      string              `json:"title"`
	Overall    string              `json:"overall"`
	Components []SnapshotComponent `json:"components"`
	Incidents  []SnapshotIncident  `json:"incidents"`
}

// StateRank returns the severity rank of a component state (major_outage=5 ... operational=0), or -1 if unknown to the enum.
func StateRank(state string) int {
	if rank, ok := stateRanks[state]; ok {
		return rank
	}
	return -1
}

// OverallState returns the highest-ranked state; empty input or input without any known state yields "unknown".
func OverallState(states []string) string {
	overall := StateUnknown
	best := -1
	for _, s := range states {
		if rank := StateRank(s); rank > best {
			best = rank
			overall = s
		}
	}
	if best < 0 {
		return StateUnknown
	}
	return overall
}

// ContainsForbiddenReference reports whether s contains a URL scheme separator ("://") or an IPv4/IPv6 literal.
func ContainsForbiddenReference(s string) bool {
	if strings.Contains(s, "://") {
		return true
	}
	tokens := strings.FieldsFunc(s, func(r rune) bool { return !isAddrRune(r) })
	for _, tok := range tokens {
		if tokenHasIP(tok) {
			return true
		}
	}
	return false
}

func isAddrRune(r rune) bool {
	switch {
	case r >= '0' && r <= '9', r >= 'a' && r <= 'f', r >= 'A' && r <= 'F':
		return true
	case r == ':', r == '.', r == '[', r == ']', r == '%':
		return true
	}
	return false
}

func tokenHasIP(tok string) bool {
	parts := strings.FieldsFunc(tok, func(r rune) bool { return r == '[' || r == ']' })
	for _, part := range parts {
		if zone := strings.IndexByte(part, '%'); zone >= 0 {
			part = part[:zone]
		}
		if strings.Count(part, ":") >= 2 && isIPv6Literal(part) {
			return true
		}
		if strings.Contains(part, ".") && hasIPv4Literal(part) {
			return true
		}
	}
	return false
}

func isIPv6Literal(part string) bool {
	part = strings.Trim(part, ".")
	if net.ParseIP(part) != nil {
		return true
	}
	trimmed := strings.TrimSuffix(part, ":")
	return trimmed != part && strings.Count(trimmed, ":") >= 2 && net.ParseIP(trimmed) != nil
}

func hasIPv4Literal(part string) bool {
	runs := strings.FieldsFunc(part, func(r rune) bool { return (r < '0' || r > '9') && r != '.' })
	for _, run := range runs {
		run = strings.Trim(run, ".")
		octets := strings.Split(run, ".")
		if len(octets) != 4 {
			continue
		}
		numeric := true
		for _, o := range octets {
			if o == "" {
				numeric = false
				break
			}
		}
		if numeric && net.ParseIP(run) != nil {
			return true
		}
	}
	return false
}

// BuildSnapshot validates req and returns the sanitized, sorted, hashed public snapshot.
// now is used for generated_at only when req.GeneratedAt is empty.
func BuildSnapshot(req SnapshotRequest, now time.Time) (Snapshot, error) {
	if !slugPattern.MatchString(req.Page.Slug) {
		return Snapshot{}, errors.New("page.slug is invalid")
	}
	if err := checkText("page.title", req.Page.Title, maxTitleLen, true); err != nil {
		return Snapshot{}, err
	}
	if len(req.Components) > MaxComponents {
		return Snapshot{}, fmt.Errorf("too many components (max %d)", MaxComponents)
	}
	if len(req.Incidents) > MaxIncidents {
		return Snapshot{}, fmt.Errorf("too many incidents (max %d)", MaxIncidents)
	}
	if utf8.RuneCountInString(req.GeneratedAt) > maxTimestampLen {
		return Snapshot{}, errors.New("generated_at is too long")
	}

	comps, err := validateComponents(req.Components)
	if err != nil {
		return Snapshot{}, err
	}
	incs, err := validateIncidents(req.Incidents)
	if err != nil {
		return Snapshot{}, err
	}

	states := make([]string, 0, len(comps))
	outComps := make([]SnapshotComponent, 0, len(comps))
	for _, c := range comps {
		states = append(states, c.State)
		outComps = append(outComps, SnapshotComponent{ID: c.ID, Name: c.Name, State: c.State, Uptime: c.Uptime, Uptime30D: c.Uptime30D})
	}

	canon := canonicalSnapshot{
		Slug:       req.Page.Slug,
		Title:      req.Page.Title,
		Overall:    OverallState(states),
		Components: outComps,
		Incidents:  incs,
	}
	raw, err := json.Marshal(canon)
	if err != nil {
		return Snapshot{}, fmt.Errorf("canonical encoding failed: %w", err)
	}
	sum := sha256.Sum256(raw)

	generatedAt := req.GeneratedAt
	if generatedAt == "" {
		generatedAt = now.UTC().Format(time.RFC3339)
	}
	return Snapshot{
		Slug:        canon.Slug,
		Title:       canon.Title,
		Overall:     canon.Overall,
		Components:  canon.Components,
		Incidents:   canon.Incidents,
		GeneratedAt: generatedAt,
		ContentHash: hex.EncodeToString(sum[:]),
	}, nil
}

func validateComponents(in []SnapshotComponentInput) ([]SnapshotComponentInput, error) {
	seen := make(map[string]bool, len(in))
	out := make([]SnapshotComponentInput, 0, len(in))
	for i, c := range in {
		field := fmt.Sprintf("components[%d]", i)
		if err := checkID(field+".id", c.ID, seen); err != nil {
			return nil, err
		}
		if err := checkText(field+".name", c.Name, maxTitleLen, true); err != nil {
			return nil, err
		}
		if StateRank(c.State) < 0 {
			return nil, fmt.Errorf("%s.state is invalid", field)
		}
		if err := validateUptime(c.Uptime, c.Uptime30D); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	sort.SliceStable(out, func(a, b int) bool {
		if out[a].SortOrder != out[b].SortOrder {
			return out[a].SortOrder < out[b].SortOrder
		}
		if out[a].Name != out[b].Name {
			return out[a].Name < out[b].Name
		}
		return out[a].ID < out[b].ID
	})
	return out, nil
}

func validateIncidents(in []SnapshotIncident) ([]SnapshotIncident, error) {
	seen := make(map[string]bool, len(in))
	out := make([]SnapshotIncident, 0, len(in))
	for i, inc := range in {
		field := fmt.Sprintf("incidents[%d]", i)
		if err := checkID(field+".id", inc.ID, seen); err != nil {
			return nil, err
		}
		if err := checkText(field+".title", inc.Title, maxTitleLen, true); err != nil {
			return nil, err
		}
		if err := checkText(field+".body", inc.Body, maxBodyLen, false); err != nil {
			return nil, err
		}
		if !incidentSeverities[inc.Severity] {
			return nil, fmt.Errorf("%s.severity is invalid", field)
		}
		if !incidentStates[inc.State] {
			return nil, fmt.Errorf("%s.state is invalid", field)
		}
		if utf8.RuneCountInString(inc.StartedAt) > maxTimestampLen || utf8.RuneCountInString(inc.ResolvedAt) > maxTimestampLen {
			return nil, fmt.Errorf("%s timestamp is too long", field)
		}
		out = append(out, inc)
	}
	keys := make(map[string]string, len(out))
	for _, inc := range out {
		keys[inc.ID] = timeSortKey(inc.StartedAt)
	}
	sort.SliceStable(out, func(a, b int) bool {
		ka, kb := keys[out[a].ID], keys[out[b].ID]
		if ka != kb {
			return ka > kb
		}
		return out[a].ID < out[b].ID
	})
	return out, nil
}

// timeSortKey normalizes RFC3339 timestamps to a fixed-width UTC string so lexical order equals time order.
func timeSortKey(raw string) string {
	if t, err := time.Parse(time.RFC3339Nano, raw); err == nil {
		return t.UTC().Format("2006-01-02T15:04:05.000000000Z")
	}
	return raw
}

func checkID(field, id string, seen map[string]bool) error {
	if strings.TrimSpace(id) == "" || utf8.RuneCountInString(id) > maxIDLen {
		return fmt.Errorf("%s must be 1-%d characters", field, maxIDLen)
	}
	if seen[id] {
		return fmt.Errorf("%s is a duplicate", field)
	}
	seen[id] = true
	return nil
}

func checkText(field, value string, maxLen int, required bool) error {
	if required && strings.TrimSpace(value) == "" {
		return fmt.Errorf("%s is required", field)
	}
	if utf8.RuneCountInString(value) > maxLen {
		return fmt.Errorf("%s exceeds %d characters", field, maxLen)
	}
	if ContainsForbiddenReference(value) {
		return fmt.Errorf("%s contains a forbidden URL or IP reference", field)
	}
	return nil
}
