package stacks

import (
	"encoding/json"
	"strings"
	"testing"
)

func hasIssue(issues []ValidationIssue, severity, code string) bool {
	for _, iss := range issues {
		if iss.Severity == severity && iss.Code == code {
			return true
		}
	}
	return false
}

func TestValidateCompose_HardenedStackAndYAMLJSONParity(t *testing.T) {
	t.Parallel()

	yamlDoc := `
name: app
services:
  db:
    image: postgres:16.6-alpine
    restart: unless-stopped
    environment:
      POSTGRES_PASSWORD: ${DB_PASSWORD}
    volumes:
      - pgdata:/var/lib/postgresql/data
    healthcheck:
      test: ["CMD", "pg_isready"]
      interval: 5s
      timeout: 3s
      retries: 3
  api:
    image: ghcr.io/example/api:1.4.2
    restart: unless-stopped
    ports:
      - "127.0.0.1:8080:8080/tcp"
    environment:
      APP_TAG: ${APP_TAG:-default}
    depends_on:
      db:
        condition: service_healthy
  api-health:
    image: curlimages/curl:8.11.0
    restart: unless-stopped
    network_mode: "service:api"
    entrypoint: ["sleep", "infinity"]
    healthcheck:
      test: ["CMD", "curl", "-f", "http://localhost:8080/health"]
volumes:
  pgdata:
`
	jsonDoc := `{
		"name": "app",
		"services": {
			"api-health": {
				"image": "curlimages/curl:8.11.0",
				"restart": "unless-stopped",
				"network_mode": "service:api",
				"entrypoint": ["sleep", "infinity"],
				"healthcheck": {"test": ["CMD", "curl", "-f", "http://localhost:8080/health"]}
			},
			"api": {
				"image": "ghcr.io/example/api:1.4.2",
				"restart": "unless-stopped",
				"ports": ["127.0.0.1:8080:8080/tcp"],
				"environment": {"APP_TAG": "${APP_TAG:-default}"},
				"depends_on": {"db": {"condition": "service_healthy"}}
			},
			"db": {
				"image": "postgres:16.6-alpine",
				"restart": "unless-stopped",
				"environment": {"POSTGRES_PASSWORD": "${DB_PASSWORD}"},
				"volumes": ["pgdata:/var/lib/postgresql/data"],
				"healthcheck": {"test": ["CMD", "pg_isready"], "interval": "5s", "timeout": "3s", "retries": 3}
			}
		},
		"volumes": {"pgdata": {}}
	}`

	yRes := ValidateCompose(ValidateComposeRequest{Compose: yamlDoc, Filename: "compose.yaml"})
	jRes := ValidateCompose(ValidateComposeRequest{Compose: jsonDoc, Filename: "compose.yaml"})

	if !yRes.Valid || !jRes.Valid {
		t.Fatalf("expected valid YAML/JSON stacks: yaml=%+v json=%+v", yRes.Issues, jRes.Issues)
	}
	if yRes.NormalizedSHA256 != jRes.NormalizedSHA256 || len(yRes.NormalizedSHA256) != 64 {
		t.Fatalf("YAML/JSON digest mismatch: yaml=%q json=%q", yRes.NormalizedSHA256, jRes.NormalizedSHA256)
	}
	if !yRes.HasHostPorts || yRes.HasBindMounts {
		t.Fatalf("unexpected mount/port flags: host_ports=%v bind_mounts=%v", yRes.HasHostPorts, yRes.HasBindMounts)
	}
	wantOrder := []string{"db", "api", "api-health"}
	if strings.Join(yRes.StartupOrder, ",") != strings.Join(wantOrder, ",") {
		t.Fatalf("startup_order = %v, want %v", yRes.StartupOrder, wantOrder)
	}
	wantVars := []string{"APP_TAG", "DB_PASSWORD"}
	if strings.Join(yRes.ReferencedVars, ",") != strings.Join(wantVars, ",") {
		t.Fatalf("referenced_vars = %v, want %v", yRes.ReferencedVars, wantVars)
	}
}

func TestValidateCompose_SecurityGuardrailsAndNoSecretEcho(t *testing.T) {
	t.Parallel()

	skSecret := "sk-" + strings.Repeat("x", 32)
	ghpSecret := "ghp_" + strings.Repeat("a", 36)
	ghPatSecret := "github_pat_" + strings.Repeat("B", 36)
	akiaSecret := "AK" + "IA" + "1234567890ABCDEF"
	xoxSecret := "xox" + "b-" + "123456789012-abcdef"
	synSecret := "syn_" + "mcp_" + strings.Repeat("9", 24)
	pemSecret := "-----BE" + "GIN RSA PRI" + "VATE KEY-----"

	cases := []struct {
		name       string
		compose    string
		policy     ValidationPolicy
		wantValid  bool
		wantCode   string
		forbidEcho string
	}{
		{
			name:     "privileged container rejected",
			compose:  "services:\n  web:\n    image: nginx:1.27.3\n    privileged: true\n",
			wantCode: "privileged_container",
		},
		{
			name:     "host network mode rejected",
			compose:  "services:\n  web:\n    image: nginx:1.27.3\n    network_mode: host\n",
			wantCode: "host_namespace_escape",
		},
		{
			name:     "container network mode rejected",
			compose:  "services:\n  web:\n    image: nginx:1.27.3\n    network_mode: container:other\n",
			wantCode: "host_namespace_escape",
		},
		{
			name:     "host pid rejected",
			compose:  "services:\n  web:\n    image: nginx:1.27.3\n    pid: host\n",
			wantCode: "host_namespace_escape",
		},
		{
			name:     "host ipc rejected",
			compose:  "services:\n  web:\n    image: nginx:1.27.3\n    ipc: host\n",
			wantCode: "host_namespace_escape",
		},
		{
			name:     "host userns_mode rejected",
			compose:  "services:\n  web:\n    image: nginx:1.27.3\n    userns_mode: host\n",
			wantCode: "host_namespace_escape",
		},
		{
			name:     "self service network_mode rejected",
			compose:  "services:\n  web:\n    image: nginx:1.27.3\n    network_mode: service:web\n",
			wantCode: "host_namespace_escape",
		},
		{
			name:     "unknown peer service network_mode rejected",
			compose:  "services:\n  web:\n    image: nginx:1.27.3\n    network_mode: service:ghost\n",
			wantCode: "host_namespace_escape",
		},
		{
			name:     "docker socket mount rejected",
			compose:  "services:\n  web:\n    image: nginx:1.27.3\n    volumes:\n      - /var/run/docker.sock:/var/run/docker.sock\n",
			wantCode: "forbidden_mount_source",
		},
		{
			name:     "containerd socket mount rejected",
			compose:  "services:\n  web:\n    image: nginx:1.27.3\n    volumes:\n      - /run/containerd/containerd.sock:/tmp/c.sock\n",
			wantCode: "forbidden_mount_source",
		},
		{
			name:     "crio socket mount rejected",
			compose:  "services:\n  web:\n    image: nginx:1.27.3\n    volumes:\n      - /run/crio/crio.sock:/tmp/c.sock\n",
			wantCode: "forbidden_mount_source",
		},
		{
			name:     "etc mount rejected even with allow_bind_mounts",
			compose:  "services:\n  web:\n    image: nginx:1.27.3\n    volumes:\n      - /etc/synapse:/data\n",
			policy:   ValidationPolicy{AllowBindMounts: true, AllowedBindPrefixes: []string{"/etc"}},
			wantCode: "forbidden_mount_source",
		},
		{
			name:     "ancestor /var mount rejected even with allow_bind_mounts",
			compose:  "services:\n  web:\n    image: nginx:1.27.3\n    volumes:\n      - /var:/data\n",
			policy:   ValidationPolicy{AllowBindMounts: true, AllowedBindPrefixes: []string{"/var"}},
			wantCode: "forbidden_mount_source",
		},
		{
			name:     "ancestor /var/lib mount rejected",
			compose:  "services:\n  web:\n    image: nginx:1.27.3\n    volumes:\n      - /var/lib:/data\n",
			policy:   ValidationPolicy{AllowBindMounts: true, AllowedBindPrefixes: []string{"/var/lib"}},
			wantCode: "forbidden_mount_source",
		},
		{
			name:     "path traversal mount rejected",
			compose:  "services:\n  web:\n    image: nginx:1.27.3\n    volumes:\n      - /srv/apps/../etc:/data\n",
			policy:   ValidationPolicy{AllowBindMounts: true, AllowedBindPrefixes: []string{"/srv/apps"}},
			wantCode: "forbidden_mount_source",
		},
		{
			name:     "bind mount disallowed by default",
			compose:  "services:\n  web:\n    image: nginx:1.27.3\n    volumes:\n      - /srv/apps/web:/data\n",
			wantCode: "bind_mount_disallowed",
		},
		{
			name:     "relative bind mount disallowed",
			compose:  "services:\n  web:\n    image: nginx:1.27.3\n    volumes:\n      - ./data:/data\n",
			wantCode: "bind_mount_disallowed",
		},
		{
			name:      "allowed bind mount prefix accepted",
			compose:   "services:\n  web:\n    image: nginx:1.27.3\n    restart: unless-stopped\n    volumes:\n      - /srv/apps/web:/data:ro\n",
			policy:    ValidationPolicy{AllowBindMounts: true, AllowedBindPrefixes: []string{"/srv/apps"}},
			wantValid: true,
		},
		{
			name:     "undeclared named volume rejected",
			compose:  "services:\n  web:\n    image: nginx:1.27.3\n    volumes:\n      - orphan:/data\n",
			wantCode: "undeclared_named_volume",
		},
		{
			name:     "cap_add rejected",
			compose:  "services:\n  web:\n    image: nginx:1.27.3\n    cap_add:\n      - NET_ADMIN\n",
			wantCode: "dangerous_security_option",
		},
		{
			name:     "devices rejected",
			compose:  "services:\n  web:\n    image: nginx:1.27.3\n    devices:\n      - /dev/net/tun\n",
			wantCode: "dangerous_security_option",
		},
		{
			name:     "seccomp unconfined rejected",
			compose:  "services:\n  web:\n    image: nginx:1.27.3\n    security_opt:\n      - seccomp:unconfined\n",
			wantCode: "dangerous_security_option",
		},
		{
			name:     "label disable rejected",
			compose:  "services:\n  web:\n    image: nginx:1.27.3\n    security_opt:\n      - label:disable\n",
			wantCode: "dangerous_security_option",
		},
		{
			name:     "missing image rejected",
			compose:  "services:\n  web:\n    restart: unless-stopped\n",
			wantCode: "unpinned_image",
		},
		{
			name:     "untagged image rejected",
			compose:  "services:\n  web:\n    image: nginx\n",
			wantCode: "unpinned_image",
		},
		{
			name:     "registry with port and no tag rejected",
			compose:  "services:\n  web:\n    image: localhost:5000/my-app\n",
			wantCode: "unpinned_image",
		},
		{
			name:     "latest tag rejected",
			compose:  "services:\n  web:\n    image: nginx:latest\n",
			wantCode: "unpinned_image",
		},
		{
			name:      "latest allowed when policy relaxes",
			compose:   "services:\n  web:\n    image: nginx:latest\n    restart: unless-stopped\n",
			policy:    ValidationPolicy{AllowUnpinnedImages: true},
			wantValid: true,
		},
		{
			name:      "digest pinned image accepted",
			compose:   "services:\n  web:\n    image: nginx@sha256:" + strings.Repeat("a", 64) + "\n    restart: unless-stopped\n",
			wantValid: true,
		},
		{
			name:       "inline password plaintext rejected without echo",
			compose:    "services:\n  web:\n    image: nginx:1.27.3\n    environment:\n      DB_PASSWORD: \"plain-secret-value-99\"\n",
			wantCode:   "inline_secret_detected",
			forbidEcho: "plain-secret-value-99",
		},
		{
			name:       "inline secret fallback rejected without echo",
			compose:    "services:\n  web:\n    image: nginx:1.27.3\n    environment:\n      API_KEY: \"${API_KEY:-fallback-secret-88}\"\n",
			wantCode:   "inline_secret_detected",
			forbidEcho: "fallback-secret-88",
		},
		{name: "sk token pattern rejected", compose: "services:\n  web:\n    image: nginx:1.27.3\n    environment:\n      FOO: \"" + skSecret + "\"\n", wantCode: "inline_secret_detected", forbidEcho: skSecret},
		{name: "ghp token pattern rejected", compose: "services:\n  web:\n    image: nginx:1.27.3\n    environment:\n      FOO: \"" + ghpSecret + "\"\n", wantCode: "inline_secret_detected", forbidEcho: ghpSecret},
		{name: "github_pat pattern rejected", compose: "services:\n  web:\n    image: nginx:1.27.3\n    environment:\n      FOO: \"" + ghPatSecret + "\"\n", wantCode: "inline_secret_detected", forbidEcho: ghPatSecret},
		{name: "akia pattern rejected", compose: "services:\n  web:\n    image: nginx:1.27.3\n    environment:\n      FOO: \"" + akiaSecret + "\"\n", wantCode: "inline_secret_detected", forbidEcho: akiaSecret},
		{name: "xox pattern rejected", compose: "services:\n  web:\n    image: nginx:1.27.3\n    environment:\n      FOO: \"" + xoxSecret + "\"\n", wantCode: "inline_secret_detected", forbidEcho: xoxSecret},
		{name: "syn_mcp pattern rejected", compose: "services:\n  web:\n    image: nginx:1.27.3\n    environment:\n      FOO: \"" + synSecret + "\"\n", wantCode: "inline_secret_detected", forbidEcho: synSecret},
		{name: "pem header pattern rejected", compose: "services:\n  web:\n    image: nginx:1.27.3\n    environment:\n      FOO: \"" + pemSecret + "\"\n", wantCode: "inline_secret_detected", forbidEcho: pemSecret},
		{
			name:     "privileged port rejected by default",
			compose:  "services:\n  web:\n    image: nginx:1.27.3\n    ports:\n      - \"127.0.0.1:80:80\"\n",
			wantCode: "invalid_port_binding",
		},
		{
			name:      "privileged port allowed by policy",
			compose:   "services:\n  web:\n    image: nginx:1.27.3\n    restart: unless-stopped\n    ports:\n      - \"127.0.0.1:80:80\"\n",
			policy:    ValidationPolicy{AllowPrivilegedPorts: true},
			wantValid: true,
		},
		{
			name:     "out of range port rejected",
			compose:  "services:\n  web:\n    image: nginx:1.27.3\n    ports:\n      - \"70000:80\"\n",
			wantCode: "invalid_port_binding",
		},
		{
			name:     "duplicate wildcard vs specific host port rejected",
			compose:  "services:\n  a:\n    image: nginx:1.27.3\n    ports:\n      - \"0.0.0.0:8080:80\"\n  b:\n    image: nginx:1.27.3\n    ports:\n      - \"127.0.0.1:8080:80\"\n",
			wantCode: "duplicate_host_port",
		},
		{
			name:     "unknown depends_on target rejected",
			compose:  "services:\n  web:\n    image: nginx:1.27.3\n    depends_on:\n      - missing\n",
			wantCode: "invalid_dependency",
		},
		{
			name:     "service_healthy without healthcheck rejected",
			compose:  "services:\n  db:\n    image: postgres:16.6-alpine\n  web:\n    image: nginx:1.27.3\n    depends_on:\n      db:\n        condition: service_healthy\n",
			wantCode: "invalid_dependency",
		},
		{
			name:     "dependency cycle via depends_on rejected",
			compose:  "services:\n  a:\n    image: nginx:1.27.3\n    depends_on:\n      - b\n  b:\n    image: nginx:1.27.3\n    depends_on:\n      - a\n",
			wantCode: "dependency_cycle",
		},
		{
			name:     "dependency cycle via network_mode service peer rejected",
			compose:  "services:\n  a:\n    image: nginx:1.27.3\n    network_mode: service:b\n  b:\n    image: nginx:1.27.3\n    network_mode: service:a\n",
			wantCode: "dependency_cycle",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			res := ValidateCompose(ValidateComposeRequest{Compose: tc.compose, Policy: tc.policy})
			if res.Valid != tc.wantValid {
				t.Fatalf("Valid = %v, want %v; issues = %+v", res.Valid, tc.wantValid, res.Issues)
			}
			if tc.wantCode != "" && !hasIssue(res.Issues, "error", tc.wantCode) {
				t.Fatalf("expected error code %q, got %+v", tc.wantCode, res.Issues)
			}
			if tc.forbidEcho != "" {
				raw, _ := json.Marshal(res)
				if strings.Contains(string(raw), tc.forbidEcho) {
					t.Fatalf("response echoed secret %q: %s", tc.forbidEcho, string(raw))
				}
			}
		})
	}
}

func TestValidateCompose_Warnings(t *testing.T) {
	t.Parallel()

	compose := `
services:
  db:
    image: postgres:16.6-alpine
  web:
    image: nginx:1.27.3
    ports:
      - "8080:80"
    depends_on:
      - db
`
	res := ValidateCompose(ValidateComposeRequest{
		Compose:  compose,
		Filename: "docker-compose.yml",
	})
	if !res.Valid {
		t.Fatalf("warnings must remain non-blocking, got issues: %+v", res.Issues)
	}
	for _, code := range []string{
		"legacy_compose_filename",
		"missing_restart_policy",
		"unconditional_depends_on",
		"stateful_service_missing_healthcheck",
		"wildcard_port_exposure",
	} {
		if !hasIssue(res.Issues, "warning", code) {
			t.Fatalf("expected warning %q in %+v", code, res.Issues)
		}
	}
}

func TestValidateCompose_AdditionalEdgeCases(t *testing.T) {
	t.Parallel()

	skSecret := "sk-" + strings.Repeat("k", 32)
	cases := []struct {
		name       string
		compose    string
		policy     ValidationPolicy
		wantValid  bool
		wantCode   string
		forbidEcho string
	}{
		{
			name:      "ipv6 loopback port binding accepted",
			compose:   "services:\n  web:\n    image: nginx:1.27.3\n    restart: unless-stopped\n    ports:\n      - \"[::1]:8080:80/tcp\"\n",
			wantValid: true,
		},
		{
			name:     "ipv6 malformed port binding rejected",
			compose:  "services:\n  web:\n    image: nginx:1.27.3\n    ports:\n      - \"[::1]8080:80\"\n",
			wantCode: "invalid_port_binding",
		},
		{
			name:     "invalid port protocol rejected",
			compose:  "services:\n  web:\n    image: nginx:1.27.3\n    ports:\n      - \"8080:80/sctp\"\n",
			wantCode: "invalid_port_binding",
		},
		{
			name:     "invalid port bind IP rejected",
			compose:  "services:\n  web:\n    image: nginx:1.27.3\n    ports:\n      - \"not-an-ip:8080:80\"\n",
			wantCode: "invalid_port_binding",
		},
		{
			name:     "invalid single-number port rejected",
			compose:  "services:\n  web:\n    image: nginx:1.27.3\n    ports:\n      - \"8080\"\n",
			wantCode: "invalid_port_binding",
		},
		{
			name:     "unsupported network_mode rejected",
			compose:  "services:\n  web:\n    image: nginx:1.27.3\n    network_mode: macvlan\n",
			wantCode: "host_namespace_escape",
		},
		{
			name:     "invalid volume format rejected",
			compose:  "services:\n  web:\n    image: nginx:1.27.3\n    volumes:\n      - single-segment\n",
			wantCode: "forbidden_mount_source",
		},
		{
			name:     "allowed prefix with traversal ignored",
			compose:  "services:\n  web:\n    image: nginx:1.27.3\n    volumes:\n      - /srv/apps/web:/data\n",
			policy:   ValidationPolicy{AllowBindMounts: true, AllowedBindPrefixes: []string{"/srv/../etc", "relative"}},
			wantCode: "bind_mount_disallowed",
		},
		{
			name:     "invalid sha256 digest rejected",
			compose:  "services:\n  web:\n    image: nginx@sha256:nothex\n",
			wantCode: "unpinned_image",
		},
		{
			name:       "inline secret in command rejected without echo",
			compose:    "services:\n  web:\n    image: nginx:1.27.3\n    command: [\"--token\", \"" + skSecret + "\"]\n",
			wantCode:   "inline_secret_detected",
			forbidEcho: skSecret,
		},
		{
			name:       "inline secret in label rejected without echo",
			compose:    "services:\n  web:\n    image: nginx:1.27.3\n    labels:\n      note: \"" + skSecret + "\"\n",
			wantCode:   "inline_secret_detected",
			forbidEcho: skSecret,
		},
		{
			name:     "unsupported depends_on condition rejected",
			compose:  "services:\n  db:\n    image: postgres:16.6-alpine\n  web:\n    image: nginx:1.27.3\n    depends_on:\n      db:\n        condition: service_magic\n",
			wantCode: "invalid_dependency",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			res := ValidateCompose(ValidateComposeRequest{Compose: tc.compose, Policy: tc.policy})
			if res.Valid != tc.wantValid {
				t.Fatalf("Valid = %v, want %v; issues = %+v", res.Valid, tc.wantValid, res.Issues)
			}
			if tc.wantCode != "" && !hasIssue(res.Issues, "error", tc.wantCode) {
				t.Fatalf("want error code %q, got %+v", tc.wantCode, res.Issues)
			}
			if tc.forbidEcho != "" {
				raw, _ := json.Marshal(res)
				if strings.Contains(string(raw), tc.forbidEcho) {
					t.Fatalf("response echoed secret: %s", string(raw))
				}
			}
		})
	}
}
