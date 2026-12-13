package modules

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/modulecontract"
)

type moduleClient struct {
	httpClient  *http.Client
	baseURL     string
	moduleToken string
	timeout     time.Duration
}

func newModuleClient(transport, endpoint, moduleToken string, timeout time.Duration) (*moduleClient, error) {
	if timeout <= 0 {
		timeout = 2 * time.Second
	}
	hc, baseURL, err := modulecontract.NewHTTPClient(transport, endpoint, timeout)
	if err != nil {
		return nil, err
	}
	return &moduleClient{
		httpClient:  hc,
		baseURL:     baseURL,
		moduleToken: strings.TrimSpace(moduleToken),
		timeout:     timeout,
	}, nil
}

func (c *moduleClient) FetchManifest(ctx context.Context) (modulecontract.Manifest, error) {
	var m modulecontract.Manifest
	if err := c.doJSON(ctx, http.MethodGet, "/manifest", "", nil, &m); err != nil {
		return modulecontract.Manifest{}, err
	}
	return m, nil
}

func (c *moduleClient) FetchHealth(ctx context.Context) (modulecontract.HealthResponse, error) {
	var h modulecontract.HealthResponse
	if err := c.doJSON(ctx, http.MethodGet, "/healthz", "", nil, &h); err != nil {
		return modulecontract.HealthResponse{}, err
	}
	return h, nil
}

func (c *moduleClient) DeliverEvent(ctx context.Context, env modulecontract.EventEnvelope) (modulecontract.EventAckResponse, error) {
	var ack modulecontract.EventAckResponse
	if err := c.doJSON(ctx, http.MethodPost, "/v1/events", env.IdempotencyKey, env, &ack); err != nil {
		return modulecontract.EventAckResponse{}, err
	}
	return ack, nil
}

func (c *moduleClient) doJSON(ctx context.Context, method, path, idemKey string, reqBody, dst any) error {
	return c.doJSONTimeout(ctx, c.timeout, method, path, idemKey, reqBody, dst)
}

// doJSONTimeout performs a module call whose context deadline and http.Client timeout both carry timeout
// (falling back to the client default when timeout <= 0).
func (c *moduleClient) doJSONTimeout(ctx context.Context, timeout time.Duration, method, path, idemKey string, reqBody, dst any) error {
	if timeout <= 0 {
		timeout = c.timeout
	}
	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	hc := c.httpClient
	if timeout != c.timeout {
		override := *c.httpClient
		override.Timeout = timeout
		hc = &override
	}

	var bodyReader io.Reader
	if reqBody != nil {
		raw, err := json.Marshal(reqBody)
		if err != nil {
			return err
		}
		bodyReader = bytes.NewReader(raw)
	}
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	req, err := http.NewRequestWithContext(reqCtx, method, c.baseURL+path, bodyReader)
	if err != nil {
		return err
	}
	if reqBody != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.moduleToken != "" {
		req.Header.Set(modulecontract.ModuleTokenHeader, c.moduleToken)
	}
	if ik := strings.TrimSpace(idemKey); ik != "" {
		req.Header.Set(modulecontract.IdempotencyKeyHeader, ik)
	}

	resp, err := hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("module HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(msg)))
	}
	if dst != nil {
		if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(dst); err != nil {
			return fmt.Errorf("decode module JSON: %w", err)
		}
	}
	return nil
}
