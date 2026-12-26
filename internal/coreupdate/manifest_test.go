package coreupdate

import (
	"errors"
	"strings"
	"testing"
)

func TestValidateChannel(t *testing.T) {
	for _, ch := range []string{ChannelStable, ChannelBeta, ChannelCanary} {
		if err := ValidateChannel(ch); err != nil {
			t.Fatalf("expected valid channel %q, got %v", ch, err)
		}
	}
	for _, bad := range []string{"", "alpha", "STABLE", "stable ", "../stable", "nightly"} {
		if err := ValidateChannel(bad); !errors.Is(err, ErrInvalidManifest) {
			t.Fatalf("expected ErrInvalidManifest for %q, got %v", bad, err)
		}
	}
}

func TestCompareVersions(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"1.0.0", "1.0.0", 0},
		{"v1.0.0", "1.0.0", 0},
		{"1.0.0+build.1", "1.0.0+build.2", 0},
		{"1.0.0", "1.0.1", -1},
		{"1.2.0", "1.10.0", -1},
		{"2.0.0", "1.9.9", 1},
		{"1.0.0-alpha", "1.0.0", -1},
		{"1.0.0-alpha", "1.0.0-alpha.1", -1},
		{"1.0.0-alpha.1", "1.0.0-alpha.beta", -1},
		{"1.0.0-beta", "1.0.0-beta.2", -1},
		{"1.0.0-beta.2", "1.0.0-beta.11", -1},
		{"1.0.0-beta.11", "1.0.0-rc.1", -1},
		{"1.0.0-rc.1", "1.0.0", -1},
		{"1.0.0-0a", "1.0.0-1", 1},
		{"1.0.0-alpha.1", "1.0.0-alpha.1.0", -1},
	}
	for _, tc := range cases {
		got, err := CompareVersions(tc.a, tc.b)
		if err != nil {
			t.Fatalf("CompareVersions(%q, %q) unexpected err: %v", tc.a, tc.b, err)
		}
		if got != tc.want {
			t.Fatalf("CompareVersions(%q, %q) = %d, want %d", tc.a, tc.b, got, tc.want)
		}
		rev, err := CompareVersions(tc.b, tc.a)
		if err != nil {
			t.Fatalf("CompareVersions(%q, %q) unexpected err: %v", tc.b, tc.a, err)
		}
		if rev != -tc.want {
			t.Fatalf("antisymmetry failed for (%q, %q): %d vs %d", tc.b, tc.a, rev, -tc.want)
		}
	}

	invalid := []string{
		"",
		"v",
		"1",
		"1.2",
		"1.2.3.4",
		"01.2.3",
		"1.02.3",
		"1.2.03",
		"vv1.2.3",
		"1.2.3-",
		"1.2.3-alpha..1",
		"1.2.3-01",
		"1.2.3-alpha_1",
		"1.2.3+",
		"1.2.3+build..1",
		"1.2.3+bad!",
		"1.2.3 ",
		" 1.2.3",
		"-1.2.3",
	}
	for _, bad := range invalid {
		if _, err := ParseSemVer(bad); err == nil {
			t.Fatalf("expected error for invalid SemVer %q", bad)
		}
		if _, err := CompareVersions(bad, "1.0.0"); err == nil {
			t.Fatalf("expected error for invalid left SemVer %q", bad)
		}
		if _, err := CompareVersions("1.0.0", bad); err == nil {
			t.Fatalf("expected error for invalid right SemVer %q", bad)
		}
	}
}

func validManifestJSON() string {
	digest := strings.Repeat("a", 64)
	return `{
		"schema_version": "synapse.core-update.manifest.v1",
		"channel": "stable",
		"generated_at": "2026-12-26T12:00:00Z",
		"releases": [
			{
				"version": "2.6.0",
				"min_version": "2.5.0",
				"published_at": "2026-12-26T11:00:00Z",
				"sums_url": "https://example.invalid/releases/2.6.0/SHA256SUMS.txt",
				"sums_sig_url": "https://example.invalid/releases/2.6.0/SHA256SUMS.txt.minisig",
				"artifacts": [
					{
						"os": "linux",
						"arch": "amd64",
						"name": "synapse_2.6.0_linux_amd64",
						"url": "https://example.invalid/releases/2.6.0/synapse_2.6.0_linux_amd64",
						"sha256": "` + digest + `",
						"size_bytes": 1024
					}
				]
			}
		]
	}`
}

func TestParseChannelManifest(t *testing.T) {
	m, err := ParseChannelManifest([]byte(validManifestJSON()))
	if err != nil {
		t.Fatalf("ParseChannelManifest failed: %v", err)
	}
	if m.SchemaVersion != SchemaVersion || m.Channel != ChannelStable || len(m.Releases) != 1 {
		t.Fatalf("unexpected manifest: %+v", m)
	}

	digest := strings.Repeat("a", 64)
	cases := []struct {
		name string
		raw  string
	}{
		{"oversize", strings.Repeat(" ", MaxChannelManifestBytes+1)},
		{"empty", ""},
		{"bad_json", "{"},
		{"unknown_field", strings.Replace(validManifestJSON(), `"channel": "stable",`, `"channel": "stable", "extra": true,`, 1)},
		{"trailing_token", validManifestJSON() + ` {}`},
		{"bad_schema", strings.Replace(validManifestJSON(), SchemaVersion, "wrong.v1", 1)},
		{"bad_channel", strings.Replace(validManifestJSON(), `"stable"`, `"invalid"`, 1)},
		{"bad_generated_at", strings.Replace(validManifestJSON(), `"2026-12-26T12:00:00Z"`, `"not-a-date"`, 1)},
		{"empty_releases", `{"schema_version":"synapse.core-update.manifest.v1","channel":"stable","generated_at":"2026-12-26T12:00:00Z","releases":[]}`},
		{"bad_version", strings.Replace(validManifestJSON(), `"2.6.0"`, `"02.6.0"`, 1)},
		{"bad_min_version", strings.Replace(validManifestJSON(), `"2.5.0"`, `"bad"`, 1)},
		{"bad_published_at", strings.Replace(validManifestJSON(), `"2026-12-26T11:00:00Z"`, `"nope"`, 1)},
		{"missing_sums_url", strings.Replace(validManifestJSON(), `"https://example.invalid/releases/2.6.0/SHA256SUMS.txt"`, `""`, 1)},
		{"missing_sums_sig_url", strings.Replace(validManifestJSON(), `"https://example.invalid/releases/2.6.0/SHA256SUMS.txt.minisig"`, `""`, 1)},
		{"empty_artifacts", strings.Replace(validManifestJSON(), `"artifacts": [`, `"artifacts": []`, 1)},
		{"bad_os", strings.Replace(validManifestJSON(), `"linux"`, `"Linux/bad"`, 1)},
		{"bad_arch", strings.Replace(validManifestJSON(), `"amd64"`, `""`, 1)},
		{"unsafe_name_slash", strings.Replace(validManifestJSON(), `"synapse_2.6.0_linux_amd64"`, `"dir/synapse"`, 1)},
		{"unsafe_name_backslash", strings.Replace(validManifestJSON(), `"synapse_2.6.0_linux_amd64"`, `"dir\\synapse"`, 1)},
		{"unsafe_name_dotdot", strings.Replace(validManifestJSON(), `"synapse_2.6.0_linux_amd64"`, `"..synapse"`, 1)},
		{"unsafe_name_ws", strings.Replace(validManifestJSON(), `"synapse_2.6.0_linux_amd64"`, `"synapse bin"`, 1)},
		{"missing_url", strings.Replace(validManifestJSON(), `"https://example.invalid/releases/2.6.0/synapse_2.6.0_linux_amd64"`, `""`, 1)},
		{"uppercase_sha256", strings.Replace(validManifestJSON(), digest, strings.Repeat("A", 64), 1)},
		{"short_sha256", strings.Replace(validManifestJSON(), digest, strings.Repeat("a", 63), 1)},
		{"zero_size", strings.Replace(validManifestJSON(), `"size_bytes": 1024`, `"size_bytes": 0`, 1)},
		{"oversize_artifact", strings.Replace(validManifestJSON(), `"size_bytes": 1024`, `"size_bytes": 67108865`, 1)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.name == "empty_artifacts" {
				raw := `{"schema_version":"synapse.core-update.manifest.v1","channel":"stable","generated_at":"2026-12-26T12:00:00Z","releases":[{"version":"2.6.0","published_at":"2026-12-26T11:00:00Z","sums_url":"https://example.invalid/s","sums_sig_url":"https://example.invalid/sig","artifacts":[]}]}`
				if _, err := ParseChannelManifest([]byte(raw)); !errors.Is(err, ErrInvalidManifest) {
					t.Fatalf("expected ErrInvalidManifest, got %v", err)
				}
				return
			}
			if _, err := ParseChannelManifest([]byte(tc.raw)); !errors.Is(err, ErrInvalidManifest) {
				t.Fatalf("expected ErrInvalidManifest, got %v", err)
			}
		})
	}
}

func TestParseChannelManifestDuplicateVersion(t *testing.T) {
	digest := strings.Repeat("b", 64)
	raw := `{
		"schema_version": "synapse.core-update.manifest.v1",
		"channel": "beta",
		"generated_at": "2026-12-26T12:00:00Z",
		"releases": [
			{"version":"2.6.0","published_at":"2026-12-26T11:00:00Z","sums_url":"https://example.invalid/s1","sums_sig_url":"https://example.invalid/sig1","artifacts":[{"os":"linux","arch":"amd64","name":"synapse","url":"https://example.invalid/b1","sha256":"` + digest + `","size_bytes":10}]},
			{"version":"v2.6.0","published_at":"2026-12-26T11:30:00Z","sums_url":"https://example.invalid/s2","sums_sig_url":"https://example.invalid/sig2","artifacts":[{"os":"linux","arch":"amd64","name":"synapse","url":"https://example.invalid/b2","sha256":"` + digest + `","size_bytes":10}]}
		]
	}`
	if _, err := ParseChannelManifest([]byte(raw)); !errors.Is(err, ErrInvalidManifest) {
		t.Fatalf("expected ErrInvalidManifest on duplicate version, got %v", err)
	}
}

func TestSelectRelease(t *testing.T) {
	digest := strings.Repeat("c", 64)
	art := func(goos, goarch string) ChannelArtifact {
		return ChannelArtifact{OS: goos, Arch: goarch, Name: "synapse", URL: "https://example.invalid/bin", SHA256: digest, SizeBytes: 12}
	}
	m := ChannelManifest{
		SchemaVersion: SchemaVersion,
		Channel:       ChannelStable,
		GeneratedAt:   "2026-12-26T12:00:00Z",
		Releases: []ChannelRelease{
			{Version: "2.5.1", PublishedAt: "2026-12-25T10:00:00Z", SumsURL: "https://example.invalid/s", SumsSigURL: "https://example.invalid/g", Artifacts: []ChannelArtifact{art("linux", "amd64")}},
			{Version: "2.6.0", MinVersion: "2.5.5", PublishedAt: "2026-12-26T10:00:00Z", SumsURL: "https://example.invalid/s", SumsSigURL: "https://example.invalid/g", Artifacts: []ChannelArtifact{art("linux", "amd64")}},
			{Version: "2.5.5", MinVersion: "2.5.0", PublishedAt: "2026-12-25T12:00:00Z", SumsURL: "https://example.invalid/s", SumsSigURL: "https://example.invalid/g", Artifacts: []ChannelArtifact{art("linux", "amd64")}},
		},
	}

	// Stepping stone: 2.5.1 cannot jump to 2.6.0 (min 2.5.5), picks 2.5.5.
	rel, _, err := SelectRelease(m, ChannelStable, "2.5.1", "linux", "amd64")
	if err != nil || rel.Version != "2.5.5" {
		t.Fatalf("expected stepping stone 2.5.5, got rel=%+v err=%v", rel, err)
	}
	// From 2.5.5 can upgrade to 2.6.0.
	rel, _, err = SelectRelease(m, ChannelStable, "2.5.5", "linux", "amd64")
	if err != nil || rel.Version != "2.6.0" {
		t.Fatalf("expected 2.6.0, got rel=%+v err=%v", rel, err)
	}
	// At latest version -> returns 2.6.0 (no_op handled in Manager).
	rel, _, err = SelectRelease(m, ChannelStable, "2.6.0", "linux", "amd64")
	if err != nil || rel.Version != "2.6.0" {
		t.Fatalf("expected current 2.6.0, got rel=%+v err=%v", rel, err)
	}
	// Downgrade blocked.
	if _, _, err := SelectRelease(m, ChannelStable, "3.0.0", "linux", "amd64"); !errors.Is(err, ErrDowngradeBlocked) {
		t.Fatalf("expected ErrDowngradeBlocked, got %v", err)
	}
	// Missing platform.
	if _, _, err := SelectRelease(m, ChannelStable, "2.5.1", "darwin", "arm64"); !errors.Is(err, ErrNoEligibleRelease) {
		t.Fatalf("expected ErrNoEligibleRelease, got %v", err)
	}
	// Channel mismatch.
	if _, _, err := SelectRelease(m, ChannelBeta, "2.5.1", "linux", "amd64"); !errors.Is(err, ErrInvalidManifest) {
		t.Fatalf("expected ErrInvalidManifest on channel mismatch, got %v", err)
	}
	// Invalid current version.
	if _, _, err := SelectRelease(m, ChannelStable, "bad", "linux", "amd64"); !errors.Is(err, ErrInvalidManifest) {
		t.Fatalf("expected ErrInvalidManifest on bad currentVersion, got %v", err)
	}
	// MinVersion not met with no eligible stepping stone.
	strict := ChannelManifest{
		SchemaVersion: SchemaVersion,
		Channel:       ChannelStable,
		Releases: []ChannelRelease{
			{Version: "2.6.0", MinVersion: "2.5.9", PublishedAt: "2026-12-26T10:00:00Z", SumsURL: "https://example.invalid/s", SumsSigURL: "https://example.invalid/g", Artifacts: []ChannelArtifact{art("linux", "amd64")}},
		},
	}
	if _, _, err := SelectRelease(strict, ChannelStable, "2.5.0", "linux", "amd64"); !errors.Is(err, ErrMinVersionNotMet) {
		t.Fatalf("expected ErrMinVersionNotMet, got %v", err)
	}
}
