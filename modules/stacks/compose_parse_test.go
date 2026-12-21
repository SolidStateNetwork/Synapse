package stacks

import (
	"strings"
	"testing"
)

func TestParseComposeSpec_ValidYAMLAndJSON(t *testing.T) {
	t.Parallel()

	yamlInput := `
# Sample hardened Compose stack
name: web-stack
services:
  db:
    image: postgres:16.6-alpine
    restart: unless-stopped
    environment:
      POSTGRES_DB: app
      POSTGRES_PASSWORD: ${DB_PASSWORD}
    volumes:
      - db_data:/var/lib/postgresql/data
    healthcheck:
      test: ["CMD", "pg_isready", "-U", "app"]
      interval: 5s
      timeout: 3s
      retries: 3
      start_period: 10s
  api:
    image: ghcr.io/example/api:1.2.3
    container_name: demo-api
    restart: unless-stopped
    command: ["--port", "8080"]
    entrypoint: /app/server
    ports:
      - "127.0.0.1:8080:8080/tcp"
    environment:
      - APP_ENV=production
      - EMPTY_PASS
    env_file:
      - .env
    depends_on:
      db:
        condition: service_healthy
    labels:
      app.role: backend
    networks:
      - internal
  api-health:
    image: curlimages/curl:8.11.0
    network_mode: "service:api"
    entrypoint: ["sleep", "infinity"]
    healthcheck:
      test: "CMD curl -f http://localhost:8080/health"
      disable: false
volumes:
  db_data:
    driver: local
networks:
  internal:
    external: false
`
	spec, issues, err := ParseComposeSpec(yamlInput)
	if err != nil {
		t.Fatalf("ParseComposeSpec(yaml) error: %v, issues: %+v", err, issues)
	}
	if len(issues) != 0 {
		t.Fatalf("unexpected issues: %+v", issues)
	}
	if spec.Name != "web-stack" || len(spec.Services) != 3 {
		t.Fatalf("unexpected spec header: name=%q services=%d", spec.Name, len(spec.Services))
	}
	if spec.Services["db"].Healthcheck == nil || spec.Services["db"].Healthcheck.Retries != 3 {
		t.Fatalf("unexpected db healthcheck: %+v", spec.Services["db"].Healthcheck)
	}
	if spec.Services["api"].DependsOn["db"].Condition != "service_healthy" {
		t.Fatalf("unexpected api depends_on: %+v", spec.Services["api"].DependsOn)
	}
	if spec.Services["api"].Environment["APP_ENV"] != "production" {
		t.Fatalf("unexpected api env: %+v", spec.Services["api"].Environment)
	}
	if spec.Services["api-health"].NetworkMode != "service:api" {
		t.Fatalf("unexpected sidecar network_mode: %q", spec.Services["api-health"].NetworkMode)
	}
	if len(spec.Volumes) != 1 || spec.Volumes["db_data"].Driver != "local" {
		t.Fatalf("unexpected volumes: %+v", spec.Volumes)
	}
	if len(spec.Networks) != 1 {
		t.Fatalf("unexpected networks: %+v", spec.Networks)
	}

	jsonInput := `{
		"name": "web-stack",
		"services": {
			"web": {
				"image": "nginx:1.27.3",
				"restart": "unless-stopped",
				"ports": ["127.0.0.1:8080:80"],
				"env_file": ".env",
				"depends_on": ["db"],
				"labels": ["tier=frontend"]
			},
			"db": {
				"image": "postgres:16.6-alpine",
				"restart": "unless-stopped"
			}
		}
	}`
	jspec, jissues, jerr := ParseComposeSpec(jsonInput)
	if jerr != nil {
		t.Fatalf("ParseComposeSpec(json) error: %v, issues: %+v", jerr, jissues)
	}
	if len(jspec.Services) != 2 || len(jspec.Services["web"].EnvFile) != 1 {
		t.Fatalf("unexpected json spec: %+v", jspec)
	}
	if _, ok := jspec.Services["web"].DependsOn["db"]; !ok {
		t.Fatalf("expected depends_on list converted to map: %+v", jspec.Services["web"].DependsOn)
	}
	if jspec.Services["web"].Labels["tier"] != "frontend" {
		t.Fatalf("expected labels list converted to map: %+v", jspec.Services["web"].Labels)
	}
}

func TestParseComposeSpec_FailClosedErrors(t *testing.T) {
	t.Parallel()

	tooMany := "services:\n"
	for i := 0; i <= MaxServicesPerStack; i++ {
		tooMany += "  svc" + string(rune('a'+(i%26))) + string(rune('0'+(i/26))) + ":\n    image: nginx:1.27.3\n"
	}

	cases := []struct {
		name     string
		raw      string
		wantCode string
		wantLine int
	}{
		{name: "empty input", raw: "   \n  ", wantCode: "empty_compose", wantLine: 1},
		{name: "oversized input", raw: "services:\n  a:\n    image: " + strings.Repeat("x", MaxComposeBytes), wantCode: "compose_too_large", wantLine: 1},
		{name: "invalid utf8", raw: "services:\n  a:\n    image: \xff\n", wantCode: "invalid_utf8", wantLine: 1},
		{name: "nul control char", raw: "services:\n  a:\x00\n    image: nginx:1.27.3\n", wantCode: "invalid_control_char", wantLine: 2},
		{name: "tab indentation", raw: "services:\n\tweb:\n\t\timage: nginx:1.27.3\n", wantCode: "tab_indentation", wantLine: 2},
		{name: "yaml anchor", raw: "services:\n  web: &web_tpl\n    image: nginx:1.27.3\n", wantCode: "yaml_anchor_or_alias", wantLine: 2},
		{name: "yaml alias", raw: "services:\n  web:\n    image: *img\n", wantCode: "yaml_anchor_or_alias", wantLine: 3},
		{name: "yaml merge key", raw: "services:\n  web:\n    <<: *base\n    image: nginx:1.27.3\n", wantCode: "yaml_anchor_or_alias", wantLine: 3},
		{name: "yaml custom tag", raw: "services:\n  web:\n    image: !custom nginx:1.27.3\n", wantCode: "yaml_custom_tag", wantLine: 3},
		{name: "yaml multi doc start", raw: "---\nservices:\n  web:\n    image: nginx:1.27.3\n", wantCode: "yaml_multi_document", wantLine: 1},
		{name: "yaml multi doc end", raw: "services:\n  web:\n    image: nginx:1.27.3\n...\n", wantCode: "yaml_multi_document", wantLine: 4},
		{name: "yaml duplicate sibling key", raw: "services:\n  web:\n    image: nginx:1.27.3\n    image: caddy:2.9.0\n", wantCode: "duplicate_key", wantLine: 4},
		{name: "json duplicate sibling key", raw: `{"services":{"web":{"image":"nginx:1.27.3","image":"caddy:2.9.0"}}}`, wantCode: "duplicate_key"},
		{name: "json trailing token", raw: `{"services":{"web":{"image":"nginx:1.27.3"}}} {}`, wantCode: "json_syntax_error"},
		{name: "json syntax error", raw: `{"services":`, wantCode: "json_syntax_error"},
		{name: "unknown top-level key", raw: "version: '3.9'\nservices:\n  web:\n    image: nginx:1.27.3\n", wantCode: "unknown_top_level_key", wantLine: 1},
		{name: "unknown service key", raw: "services:\n  web:\n    image: nginx:1.27.3\n    build: .\n", wantCode: "unknown_service_key", wantLine: 4},
		{name: "too many services", raw: tooMany, wantCode: "too_many_services"},
		{name: "invalid service identifier", raw: "services:\n  bad/svc:\n    image: nginx:1.27.3\n", wantCode: "invalid_identifier"},
		{name: "empty services map", raw: "services: {}\n", wantCode: "empty_services"},
		{name: "block scalar rejected", raw: "services:\n  web:\n    image: nginx:1.27.3\n    command: |\n      echo hi\n", wantCode: "yaml_syntax_error"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, issues, err := ParseComposeSpec(tc.raw)
			if err == nil {
				t.Fatalf("expected error for %s, got nil (issues=%+v)", tc.name, issues)
			}
			found := false
			for _, iss := range issues {
				if iss.Code == tc.wantCode && iss.Severity == "error" {
					if tc.wantLine > 0 && iss.Line != tc.wantLine {
						t.Fatalf("issue %s line = %d, want %d (%+v)", tc.wantCode, iss.Line, tc.wantLine, iss)
					}
					found = true
					break
				}
			}
			if !found {
				t.Fatalf("want error code %q, got issues: %+v (err=%v)", tc.wantCode, issues, err)
			}
		})
	}
}

func TestParseComposeSpec_EdgeCasesAndSchemaErrors(t *testing.T) {
	t.Parallel()

	// Valid edge cases: quoted keys, single-quoted escapes, double-quoted escapes, flush list, null volume, external network.
	validYAML := `
name: "edge-stack"
services:
  "app":
    image: 'nginx:1.27.3'
    restart: unless-stopped
    environment:
      NOTE: "line1\nline2\t\"quoted\"\\end"
      SINGLE: 'it''s fine'
      EMPTY: null
    command:
    - echo
    - "hi # not comment"
    labels:
      "app.name": "demo"
volumes:
  data: null
  cache:
    name: custom_cache
    external: true
networks:
  net1:
    external: true
`
	spec, issues, err := ParseComposeSpec(validYAML)
	if err != nil {
		t.Fatalf("valid edge YAML failed: %v, issues=%+v", err, issues)
	}
	if spec.Services["app"].Environment["SINGLE"] != "it's fine" {
		t.Fatalf("unexpected single-quoted value: %q", spec.Services["app"].Environment["SINGLE"])
	}
	if spec.Volumes["cache"].Name != "custom_cache" || !spec.Volumes["cache"].External {
		t.Fatalf("unexpected cache volume: %+v", spec.Volumes["cache"])
	}
	if len(spec.Services["app"].Command) != 2 {
		t.Fatalf("expected flush sequence command, got %+v", spec.Services["app"].Command)
	}

	// JSON root non-object and deep nesting.
	deepJSON := strings.Repeat(`{"a":`, 20) + `1` + strings.Repeat(`}`, 20)
	errCases := []struct {
		name     string
		raw      string
		wantCode string
	}{
		{name: "json deep nesting", raw: deepJSON, wantCode: "json_syntax_error"},
		{name: "yaml comment only", raw: "# just a comment\n   \n", wantCode: "empty_compose"},
		{name: "yaml bad mapping line", raw: "services\n  web:\n    image: nginx:1.27.3\n", wantCode: "yaml_syntax_error"},
		{name: "yaml bad indentation", raw: "services:\n    web:\n  bad:\n", wantCode: "yaml_syntax_error"},
		{name: "yaml bad quoted escape", raw: "services:\n  web:\n    image: \"bad\\q\"\n", wantCode: "yaml_syntax_error"},
		{name: "yaml inline list trailing comma", raw: "services:\n  web:\n    image: nginx:1.27.3\n    command: [\"a\",]\n", wantCode: "yaml_syntax_error"},
		{name: "yaml inline list empty item", raw: "services:\n  web:\n    image: nginx:1.27.3\n    command: [\"a\", , \"b\"]\n", wantCode: "yaml_syntax_error"},
		{name: "yaml inline list unterminated quote", raw: "services:\n  web:\n    image: nginx:1.27.3\n    command: [\"a]\n", wantCode: "yaml_syntax_error"},
		{name: "yaml missing services key", raw: "name: orphan\n", wantCode: "empty_services"},
		{name: "yaml invalid name type", raw: "name: [1]\nservices:\n  web:\n    image: nginx:1.27.3\n", wantCode: "invalid_value"},
		{name: "yaml invalid services type", raw: "services: []\n", wantCode: "invalid_value"},
		{name: "yaml invalid service type", raw: "services:\n  web: nginx\n", wantCode: "invalid_value"},
		{name: "yaml invalid privileged type", raw: "services:\n  web:\n    image: nginx:1.27.3\n    privileged: yes\n", wantCode: "invalid_value"},
		{name: "yaml invalid ports type", raw: "services:\n  web:\n    image: nginx:1.27.3\n    ports: 8080\n", wantCode: "invalid_value"},
		{name: "yaml invalid environment type", raw: "services:\n  web:\n    image: nginx:1.27.3\n    environment: bad\n", wantCode: "invalid_value"},
		{name: "yaml invalid depends_on type", raw: "services:\n  web:\n    image: nginx:1.27.3\n    depends_on: bad\n", wantCode: "invalid_value"},
		{name: "yaml invalid depends_on entry", raw: "services:\n  web:\n    image: nginx:1.27.3\n    depends_on:\n      db: bad\n", wantCode: "invalid_value"},
		{name: "yaml invalid healthcheck type", raw: "services:\n  web:\n    image: nginx:1.27.3\n    healthcheck: bad\n", wantCode: "invalid_value"},
		{name: "yaml invalid healthcheck retries", raw: "services:\n  web:\n    image: nginx:1.27.3\n    healthcheck:\n      retries: many\n", wantCode: "invalid_value"},
		{name: "yaml invalid healthcheck disable", raw: "services:\n  web:\n    image: nginx:1.27.3\n    healthcheck:\n      disable: nope\n", wantCode: "invalid_value"},
		{name: "yaml unknown healthcheck key", raw: "services:\n  web:\n    image: nginx:1.27.3\n    healthcheck:\n      bogus: true\n", wantCode: "unknown_healthcheck_key"},
		{name: "yaml invalid volumes section", raw: "services:\n  web:\n    image: nginx:1.27.3\nvolumes: []\n", wantCode: "invalid_value"},
		{name: "yaml invalid volume identifier", raw: "services:\n  web:\n    image: nginx:1.27.3\nvolumes:\n  bad/vol: {}\n", wantCode: "invalid_identifier"},
		{name: "yaml invalid volume entry", raw: "services:\n  web:\n    image: nginx:1.27.3\nvolumes:\n  data: []\n", wantCode: "invalid_value"},
		{name: "yaml unknown resource key", raw: "services:\n  web:\n    image: nginx:1.27.3\nvolumes:\n  data:\n    bogus: true\n", wantCode: "unknown_resource_key"},
	}

	for _, tc := range errCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, iss, parseErr := ParseComposeSpec(tc.raw)
			if parseErr == nil {
				t.Fatalf("expected error for %s, got nil", tc.name)
			}
			found := false
			for _, it := range iss {
				if it.Code == tc.wantCode {
					found = true
					break
				}
			}
			if !found {
				t.Fatalf("want code %q, got issues=%+v", tc.wantCode, iss)
			}
		})
	}
}
