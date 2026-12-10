package modulecontract

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// SuiteConfig parameterizes a full module.v1 contract compliance check against a running module endpoint.
type SuiteConfig struct {
	ExpectedName  string
	Transport     string
	Endpoint      string
	ModuleToken   string
	AllowedRights []string
	CoreMajor     int
	Timeout       time.Duration
}

// SuiteReport captures the verified manifest, health, and event-acknowledgement evidence of a contract run.
type SuiteReport struct {
	Manifest         Manifest
	Health           HealthResponse
	TokenEnforced    bool
	EventAckFirst    EventAckResponse
	EventAckDuplicate EventAckResponse
}

// TestingT abstracts *testing.T so RunTestSuite can be invoked from any module's Go test suite without coupling.
type TestingT interface {
	Helper()
	Fatalf(format string, args ...any)
}

// VerifyEndpoint executes the full module.v1 contract test suite (/manifest, N/N-1 version, Section 8 rights,
// /healthz, token auth gate, and idempotent /v1/events delivery if events:consume is declared).
func VerifyEndpoint(ctx context.Context, cfg SuiteConfig) (*SuiteReport, error) {
	coreMajor := cfg.CoreMajor
	if coreMajor <= 0 {
		coreMajor = CurrentContractMajor
	}
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = 2 * time.Second
	}
	client, baseURL, err := NewHTTPClient(cfg.Transport, cfg.Endpoint, timeout)
	if err != nil {
		return nil, err
	}

	report := &SuiteReport{}

	// 1. If a module token is configured, verify unauthenticated callers are rejected with 401.
	if strings.TrimSpace(cfg.ModuleToken) != "" {
		req, reqErr := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/manifest", nil)
		if reqErr != nil {
			return nil, reqErr
		}
		resp, doErr := client.Do(req)
		if doErr != nil {
			return nil, fmt.Errorf("probe unauthenticated /manifest: %w", doErr)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			return nil, fmt.Errorf("expected 401 without %s, got %d", ModuleTokenHeader, resp.StatusCode)
		}
		report.TokenEnforced = true
	}

	// 2. Fetch and validate GET /manifest.
	var manifest Manifest
	if err := doModuleJSON(ctx, client, http.MethodGet, baseURL+"/manifest", cfg.ModuleToken, "", nil, &manifest); err != nil {
		return nil, fmt.Errorf("GET /manifest: %w", err)
	}
	if err := ValidateManifest(manifest, cfg.ExpectedName, coreMajor); err != nil {
		return nil, err
	}
	if len(cfg.AllowedRights) > 0 {
		if err := ValidateGrantedRights(manifest.Name, manifest.Rights, cfg.AllowedRights); err != nil {
			return nil, err
		}
	}
	report.Manifest = manifest

	// 3. Fetch and validate GET /healthz.
	var health HealthResponse
	if err := doModuleJSON(ctx, client, http.MethodGet, baseURL+"/healthz", cfg.ModuleToken, "", nil, &health); err != nil {
		return nil, fmt.Errorf("GET /healthz: %w", err)
	}
	if health.Status != "ok" && health.Status != "degraded" {
		return nil, fmt.Errorf("unexpected /healthz status %q", health.Status)
	}
	if health.Name != manifest.Name || health.Version != manifest.Version || health.ContractVersion != manifest.ContractVersion {
		return nil, fmt.Errorf("/healthz metadata %+v disagrees with /manifest %+v", health, manifest)
	}
	report.Health = health

	// 4. If module declares events:consume, verify POST /v1/events delivery + idempotent replay deduplication.
	if hasRight(manifest.Rights, RightEventsConsume) {
		idemKey := fmt.Sprintf("contract-suite-%s-%d", manifest.Name, time.Now().UTC().UnixNano())
		env := EventEnvelope{
			EventID:        1,
			TenantID:       "default",
			Topic:          "contract.ping",
			IdempotencyKey: idemKey,
			Payload:        json.RawMessage(`{"probe":"module.v1"}`),
			CreatedAt:      time.Now().UTC().Format(time.RFC3339Nano),
		}
		var firstAck EventAckResponse
		if err := doModuleJSON(ctx, client, http.MethodPost, baseURL+"/v1/events", cfg.ModuleToken, idemKey, env, &firstAck); err != nil {
			return nil, fmt.Errorf("first POST /v1/events: %w", err)
		}
		if !firstAck.OK || !firstAck.Acked || firstAck.Deduplicated || firstAck.IdempotencyKey != idemKey {
			return nil, fmt.Errorf("unexpected first event ack: %+v", firstAck)
		}
		report.EventAckFirst = firstAck

		var dupAck EventAckResponse
		if err := doModuleJSON(ctx, client, http.MethodPost, baseURL+"/v1/events", cfg.ModuleToken, idemKey, env, &dupAck); err != nil {
			return nil, fmt.Errorf("duplicate POST /v1/events: %w", err)
		}
		if !dupAck.OK || !dupAck.Acked || !dupAck.Deduplicated || dupAck.TotalUnique != firstAck.TotalUnique {
			return nil, fmt.Errorf("idempotency violation on duplicate event delivery: first=%+v dup=%+v", firstAck, dupAck)
		}
		report.EventAckDuplicate = dupAck
	}

	return report, nil
}

// RunTestSuite runs VerifyEndpoint and fails t immediately if any module.v1 invariant is violated.
func RunTestSuite(t TestingT, cfg SuiteConfig) *SuiteReport {
	t.Helper()
	rep, err := VerifyEndpoint(context.Background(), cfg)
	if err != nil {
		t.Fatalf("module.v1 contract suite failed: %v", err)
	}
	return rep
}

func hasRight(rights []string, target string) bool {
	for _, r := range rights {
		if strings.TrimSpace(r) == target {
			return true
		}
	}
	return false
}

func doModuleJSON(
	ctx context.Context,
	client *http.Client,
	method, fullURL, moduleToken, idemKey string,
	reqBody any,
	dst any,
) error {
	var bodyReader io.Reader
	if reqBody != nil {
		raw, err := json.Marshal(reqBody)
		if err != nil {
			return err
		}
		bodyReader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, fullURL, bodyReader)
	if err != nil {
		return err
	}
	if reqBody != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if tok := strings.TrimSpace(moduleToken); tok != "" {
		req.Header.Set(ModuleTokenHeader, tok)
	}
	if ik := strings.TrimSpace(idemKey); ik != "" {
		req.Header.Set(IdempotencyKeyHeader, ik)
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(msg)))
	}
	if dst != nil {
		if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(dst); err != nil {
			return fmt.Errorf("decode JSON: %w", err)
		}
	}
	return nil
}
