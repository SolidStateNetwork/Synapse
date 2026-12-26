package coreupdate

import (
	"cmp"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	// ChannelStable identifies the production release channel.
	ChannelStable = "stable"
	// ChannelBeta identifies the pre-release beta channel.
	ChannelBeta = "beta"
	// ChannelCanary identifies the early-access canary channel.
	ChannelCanary = "canary"

	// SchemaVersion is the required channel manifest schema identifier.
	SchemaVersion = "synapse.core-update.manifest.v1"

	// MaxChannelManifestBytes caps channel manifest payloads at 256 KiB.
	MaxChannelManifestBytes = 256 * 1024
)

// ValidateChannel accepts only stable, beta, or canary.
func ValidateChannel(channel string) error {
	switch channel {
	case ChannelStable, ChannelBeta, ChannelCanary:
		return nil
	default:
		return fmt.Errorf("%w: unsupported channel %q", ErrInvalidManifest, channel)
	}
}

// SemVer represents a parsed strict SemVer 2.0.0 version (optional leading v).
type SemVer struct {
	Major      uint64
	Minor      uint64
	Patch      uint64
	Prerelease []string
	Build      string
}

// ParseSemVer parses a strict SemVer 2.0.0 string with optional single leading 'v'.
func ParseSemVer(raw string) (SemVer, error) {
	if raw == "" || strings.TrimSpace(raw) != raw {
		return SemVer{}, fmt.Errorf("%w: invalid version %q", ErrInvalidManifest, raw)
	}
	s := raw
	if strings.HasPrefix(s, "v") {
		s = s[1:]
	}
	if s == "" {
		return SemVer{}, fmt.Errorf("%w: empty version", ErrInvalidManifest)
	}

	var build string
	if idx := strings.IndexByte(s, '+'); idx >= 0 {
		build = s[idx+1:]
		s = s[:idx]
		if !isValidDotIdentifiers(build, false) {
			return SemVer{}, fmt.Errorf("%w: invalid build metadata in %q", ErrInvalidManifest, raw)
		}
	}

	var prerelease []string
	if idx := strings.IndexByte(s, '-'); idx >= 0 {
		pre := s[idx+1:]
		s = s[:idx]
		if !isValidDotIdentifiers(pre, true) {
			return SemVer{}, fmt.Errorf("%w: invalid prerelease in %q", ErrInvalidManifest, raw)
		}
		prerelease = strings.Split(pre, ".")
	}

	parts := strings.Split(s, ".")
	if len(parts) != 3 {
		return SemVer{}, fmt.Errorf("%w: version %q must have MAJOR.MINOR.PATCH", ErrInvalidManifest, raw)
	}
	major, err := parseNumericCorePart(parts[0])
	if err != nil {
		return SemVer{}, fmt.Errorf("%w: invalid major in %q", ErrInvalidManifest, raw)
	}
	minor, err := parseNumericCorePart(parts[1])
	if err != nil {
		return SemVer{}, fmt.Errorf("%w: invalid minor in %q", ErrInvalidManifest, raw)
	}
	patch, err := parseNumericCorePart(parts[2])
	if err != nil {
		return SemVer{}, fmt.Errorf("%w: invalid patch in %q", ErrInvalidManifest, raw)
	}

	return SemVer{
		Major:      major,
		Minor:      minor,
		Patch:      patch,
		Prerelease: prerelease,
		Build:      build,
	}, nil
}

func parseNumericCorePart(part string) (uint64, error) {
	if part == "" || (len(part) > 1 && part[0] == '0') || !isAllDigits(part) {
		return 0, fmt.Errorf("invalid numeric part %q", part)
	}
	return strconv.ParseUint(part, 10, 64)
}

func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := range len(s) {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func isValidDotIdentifiers(s string, forbidLeadingZeroNumeric bool) bool {
	if s == "" {
		return false
	}
	for _, id := range strings.Split(s, ".") {
		if id == "" {
			return false
		}
		allDigits := true
		for i := range len(id) {
			c := id[i]
			if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '-') {
				return false
			}
			if c < '0' || c > '9' {
				allDigits = false
			}
		}
		if forbidLeadingZeroNumeric && allDigits && len(id) > 1 && id[0] == '0' {
			return false
		}
	}
	return true
}

// CompareVersions compares two strict SemVer 2.0.0 strings per SemVer §11.
// Returns -1 if a < b, 0 if a == b, and +1 if a > b (ignoring +build metadata).
func CompareVersions(a, b string) (int, error) {
	va, err := ParseSemVer(a)
	if err != nil {
		return 0, err
	}
	vb, err := ParseSemVer(b)
	if err != nil {
		return 0, err
	}
	return compareSemVer(va, vb), nil
}

func compareSemVer(a, b SemVer) int {
	if c := cmp.Compare(a.Major, b.Major); c != 0 {
		return c
	}
	if c := cmp.Compare(a.Minor, b.Minor); c != 0 {
		return c
	}
	if c := cmp.Compare(a.Patch, b.Patch); c != 0 {
		return c
	}
	if len(a.Prerelease) == 0 && len(b.Prerelease) == 0 {
		return 0
	}
	if len(a.Prerelease) == 0 {
		return 1
	}
	if len(b.Prerelease) == 0 {
		return -1
	}
	for i := range min(len(a.Prerelease), len(b.Prerelease)) {
		if c := comparePreIdent(a.Prerelease[i], b.Prerelease[i]); c != 0 {
			return c
		}
	}
	return cmp.Compare(len(a.Prerelease), len(b.Prerelease))
}

func comparePreIdent(a, b string) int {
	if a == b {
		return 0
	}
	aNum, bNum := isAllDigits(a), isAllDigits(b)
	switch {
	case aNum && bNum:
		if len(a) != len(b) {
			return cmp.Compare(len(a), len(b))
		}
		return cmp.Compare(a, b)
	case aNum:
		return -1
	case bNum:
		return 1
	default:
		return cmp.Compare(a, b)
	}
}

// ChannelManifest describes available Synapse Core releases for a single channel.
type ChannelManifest struct {
	SchemaVersion string           `json:"schema_version"`
	Channel       string           `json:"channel"`
	GeneratedAt   string           `json:"generated_at"`
	Releases      []ChannelRelease `json:"releases"`
}

// ChannelRelease describes one versioned Core release and its signed checksum metadata.
type ChannelRelease struct {
	Version     string            `json:"version"`
	MinVersion  string            `json:"min_version,omitempty"`
	PublishedAt string            `json:"published_at"`
	SumsURL     string            `json:"sums_url"`
	SumsSigURL  string            `json:"sums_sig_url"`
	Artifacts   []ChannelArtifact `json:"artifacts"`
}

// ChannelArtifact describes a platform-specific Core binary artifact.
type ChannelArtifact struct {
	OS        string `json:"os"`
	Arch      string `json:"arch"`
	Name      string `json:"name"`
	URL       string `json:"url"`
	SHA256    string `json:"sha256"`
	SizeBytes int64  `json:"size_bytes"`
}

// ParseChannelManifest strictly decodes and validates a channel manifest payload.
func ParseChannelManifest(raw []byte) (ChannelManifest, error) {
	if len(raw) > MaxChannelManifestBytes {
		return ChannelManifest{}, fmt.Errorf("%w: manifest exceeds %d bytes", ErrInvalidManifest, MaxChannelManifestBytes)
	}
	var m ChannelManifest
	if err := decodeStrictJSON(raw, &m, true); err != nil {
		return ChannelManifest{}, fmt.Errorf("%w: %v", ErrInvalidManifest, err)
	}
	if m.SchemaVersion != SchemaVersion {
		return ChannelManifest{}, fmt.Errorf("%w: unsupported schema_version %q", ErrInvalidManifest, m.SchemaVersion)
	}
	if err := ValidateChannel(m.Channel); err != nil {
		return ChannelManifest{}, err
	}
	if _, err := time.Parse(time.RFC3339, m.GeneratedAt); err != nil {
		return ChannelManifest{}, fmt.Errorf("%w: invalid generated_at timestamp", ErrInvalidManifest)
	}
	if len(m.Releases) == 0 {
		return ChannelManifest{}, fmt.Errorf("%w: releases list must be non-empty", ErrInvalidManifest)
	}

	seenVersions := make(map[string]struct{}, len(m.Releases))
	for _, rel := range m.Releases {
		ver, err := ParseSemVer(rel.Version)
		if err != nil {
			return ChannelManifest{}, err
		}
		canonKey := fmt.Sprintf("%d.%d.%d-%s", ver.Major, ver.Minor, ver.Patch, strings.Join(ver.Prerelease, "."))
		if _, dup := seenVersions[canonKey]; dup {
			return ChannelManifest{}, fmt.Errorf("%w: duplicate release version %q", ErrInvalidManifest, rel.Version)
		}
		seenVersions[canonKey] = struct{}{}
		if rel.MinVersion != "" {
			minVer, err := ParseSemVer(rel.MinVersion)
			if err != nil {
				return ChannelManifest{}, fmt.Errorf("%w: invalid min_version %q", ErrInvalidManifest, rel.MinVersion)
			}
			if compareSemVer(minVer, ver) > 0 {
				return ChannelManifest{}, fmt.Errorf("%w: min_version %q exceeds release version %q", ErrInvalidManifest, rel.MinVersion, rel.Version)
			}
		}
		if _, err := time.Parse(time.RFC3339, rel.PublishedAt); err != nil {
			return ChannelManifest{}, fmt.Errorf("%w: invalid published_at timestamp for %q", ErrInvalidManifest, rel.Version)
		}
		if strings.TrimSpace(rel.SumsURL) == "" || strings.TrimSpace(rel.SumsSigURL) == "" {
			return ChannelManifest{}, fmt.Errorf("%w: sums_url and sums_sig_url are required", ErrInvalidManifest)
		}
		if len(rel.Artifacts) == 0 {
			return ChannelManifest{}, fmt.Errorf("%w: release %q has zero artifacts", ErrInvalidManifest, rel.Version)
		}
		seenPlatforms := make(map[string]struct{}, len(rel.Artifacts))
		for _, art := range rel.Artifacts {
			if err := validateArtifact(art); err != nil {
				return ChannelManifest{}, err
			}
			platKey := art.OS + "/" + art.Arch
			if _, dup := seenPlatforms[platKey]; dup {
				return ChannelManifest{}, fmt.Errorf("%w: duplicate artifact platform %q in release %q", ErrInvalidManifest, platKey, rel.Version)
			}
			seenPlatforms[platKey] = struct{}{}
		}
	}
	return m, nil
}

func validateArtifact(art ChannelArtifact) error {
	if !isValidPlatformToken(art.OS) || !isValidPlatformToken(art.Arch) {
		return fmt.Errorf("%w: invalid artifact platform %s/%s", ErrInvalidManifest, art.OS, art.Arch)
	}
	if !isSafeArtifactName(art.Name) {
		return fmt.Errorf("%w: unsafe artifact name %q", ErrInvalidManifest, art.Name)
	}
	if strings.TrimSpace(art.URL) == "" {
		return fmt.Errorf("%w: artifact url is required", ErrInvalidManifest)
	}
	if !isLowerHex64(art.SHA256) {
		return fmt.Errorf("%w: artifact sha256 must be lowercase 64-hex", ErrInvalidManifest)
	}
	if art.SizeBytes < 1 || art.SizeBytes > MaxDownloadBytes {
		return fmt.Errorf("%w: artifact size_bytes %d out of range", ErrInvalidManifest, art.SizeBytes)
	}
	return nil
}

func isValidPlatformToken(s string) bool {
	if s == "" || len(s) > 32 {
		return false
	}
	for i := range len(s) {
		c := s[i]
		if !((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_') {
			return false
		}
	}
	return true
}

func isSafeArtifactName(name string) bool {
	if name == "" || name == "." || name == ".." {
		return false
	}
	if strings.Contains(name, "..") || strings.ContainsAny(name, `/\`) {
		return false
	}
	for i := range len(name) {
		b := name[i]
		if b <= 0x20 || b == 0x7f {
			return false
		}
	}
	return true
}

func isLowerHex64(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := range len(s) {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

// SelectRelease picks the highest eligible SemVer release matching channel and (goos, goarch).
// It enforces min_version (ErrMinVersionNotMet) and blocks downgrades (ErrDowngradeBlocked).
// If the highest eligible release equals currentVersion, it returns that release so Manager can report no_op.
func SelectRelease(m ChannelManifest, channel, currentVersion, goos, goarch string) (ChannelRelease, ChannelArtifact, error) {
	if err := ValidateChannel(channel); err != nil {
		return ChannelRelease{}, ChannelArtifact{}, err
	}
	if m.Channel != channel {
		return ChannelRelease{}, ChannelArtifact{}, fmt.Errorf("%w: manifest channel %q does not match %q", ErrInvalidManifest, m.Channel, channel)
	}
	curVer, err := ParseSemVer(currentVersion)
	if err != nil {
		return ChannelRelease{}, ChannelArtifact{}, err
	}

	type candidate struct {
		rel ChannelRelease
		art ChannelArtifact
		ver SemVer
	}
	cands := make([]candidate, 0, len(m.Releases))
	for _, rel := range m.Releases {
		ver, err := ParseSemVer(rel.Version)
		if err != nil {
			return ChannelRelease{}, ChannelArtifact{}, err
		}
		for _, art := range rel.Artifacts {
			if art.OS == goos && art.Arch == goarch {
				cands = append(cands, candidate{rel: rel, art: art, ver: ver})
				break
			}
		}
	}
	if len(cands) == 0 {
		return ChannelRelease{}, ChannelArtifact{}, fmt.Errorf("%w: no artifact for %s/%s", ErrNoEligibleRelease, goos, goarch)
	}

	sort.Slice(cands, func(i, j int) bool {
		return compareSemVer(cands[i].ver, cands[j].ver) > 0
	})

	sawMinVersionBlock := false
	var currentMatch *candidate
	for i := range cands {
		c := &cands[i]
		cmp := compareSemVer(c.ver, curVer)
		if cmp < 0 {
			break
		}
		if c.rel.MinVersion != "" {
			minVer, err := ParseSemVer(c.rel.MinVersion)
			if err != nil {
				return ChannelRelease{}, ChannelArtifact{}, err
			}
			if compareSemVer(curVer, minVer) < 0 {
				sawMinVersionBlock = true
				continue
			}
		}
		if cmp > 0 {
			return c.rel, c.art, nil
		}
		currentMatch = c
	}

	if sawMinVersionBlock {
		return ChannelRelease{}, ChannelArtifact{}, fmt.Errorf("%w: current version %s cannot upgrade to available release", ErrMinVersionNotMet, currentVersion)
	}
	if currentMatch != nil {
		return currentMatch.rel, currentMatch.art, nil
	}
	return ChannelRelease{}, ChannelArtifact{}, fmt.Errorf("%w: running %s is newer than latest %s", ErrDowngradeBlocked, currentVersion, cands[0].rel.Version)
}
