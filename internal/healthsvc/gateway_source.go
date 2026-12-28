package healthsvc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode"

	"github.com/SolidStateNetwork/Synapse/internal/projects"
)

const (
	// DefaultGatewayTimeout bounds read-only GET /api/v1/nodes polls against core-gateway.
	DefaultGatewayTimeout = 3 * time.Second
	// MaxGatewayBodyBytes caps core-gateway /api/v1/nodes responses at 2 MiB.
	MaxGatewayBodyBytes = 2 << 20
)

// GatewayHostSourceConfig configures read-only polling of core-gateway GET /api/v1/nodes.
type GatewayHostSourceConfig struct {
	BaseURL     string
	TokenGetter func() (string, error)
	Clock       Clock
	HTTPClient  *http.Client
}

// GatewayHostSource collects sanitized host and container snapshots from core-gateway /api/v1/nodes.
type GatewayHostSource struct {
	endpointURL string
	tokenGetter func() (string, error)
	clock       Clock
	client      *http.Client
}

// NewGatewayHostSource validates BaseURL and constructs a redirect-disabled, timeout-bounded GatewayHostSource.
func NewGatewayHostSource(cfg GatewayHostSourceConfig) (*GatewayHostSource, error) {
	if cfg.TokenGetter == nil {
		return nil, errors.New("health: gateway token getter is required")
	}
	rawURL := strings.TrimSpace(cfg.BaseURL)
	if rawURL == "" {
		return nil, errors.New("health: gateway base URL is required")
	}
	parsed, err := url.Parse(rawURL)
	isHTTP := parsed != nil && (parsed.Scheme == "http" || parsed.Scheme == "https")
	hasCredsOrParams := parsed != nil && (parsed.User != nil || parsed.RawQuery != "" || parsed.ForceQuery || parsed.Fragment != "")
	if err != nil || !isHTTP || parsed.Host == "" || hasCredsOrParams {
		return nil, errors.New("health: invalid gateway base URL")
	}

	clock := cfg.Clock
	if clock == nil {
		clock = time.Now
	}

	timeout := DefaultGatewayTimeout
	var transport http.RoundTripper
	if cfg.HTTPClient != nil {
		transport = cfg.HTTPClient.Transport
		if cfg.HTTPClient.Timeout > 0 && cfg.HTTPClient.Timeout < timeout {
			timeout = cfg.HTTPClient.Timeout
		}
	}
	if transport == nil {
		transport = cloneNoProxyTransport()
	}
	client := &http.Client{
		Transport: transport,
		Timeout:   timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	base := strings.TrimRight(parsed.String(), "/")
	return &GatewayHostSource{
		endpointURL: base + "/api/v1/nodes",
		tokenGetter: cfg.TokenGetter,
		clock:       clock,
		client:      client,
	}, nil
}

type gatewayNodesEnvelope struct {
	Nodes []gatewayNodeWire `json:"nodes"`
}

type gatewayNodeWire struct {
	NodeID        string                `json:"node_id"`
	Hostname      string                `json:"hostname"`
	OSArch        string                `json:"os_arch"`
	Online        bool                  `json:"online"`
	LastHeartbeat *gatewayHeartbeatWire `json:"last_heartbeat"`
}

type gatewayHeartbeatWire struct {
	Hostname       string               `json:"hostname"`
	OSArch         string               `json:"os_arch"`
	CPUPercent     float64              `json:"cpu_percent"`
	RAMPercent     float64              `json:"ram_percent"`
	RAMUsedBytes   int64                `json:"ram_used_bytes"`
	RAMTotalBytes  int64                `json:"ram_total_bytes"`
	DiskPercent    float64              `json:"disk_percent"`
	DiskUsedBytes  int64                `json:"disk_used_bytes"`
	DiskTotalBytes int64                `json:"disk_total_bytes"`
	TimestampUnix  int64                `json:"timestamp_unix"`
	Services       []gatewayServiceWire `json:"services"`
}

type gatewayServiceWire struct {
	Healthy       bool   `json:"healthy"`
	ContainerName string `json:"container_name"`
}

// FetchHostSnapshots queries GET <baseURL>/api/v1/nodes and extracts sanitized telemetry for nodes with a heartbeat.
func (g *GatewayHostSource) FetchHostSnapshots(ctx context.Context) ([]HostSnapshot, error) {
	token, err := g.tokenGetter()
	if err != nil {
		return nil, fmt.Errorf("health: read internal token: %w", err)
	}
	token = strings.TrimSpace(token)
	if token == "" {
		return nil, errors.New("health: empty internal token")
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, g.endpointURL, nil)
	if err != nil {
		return nil, fmt.Errorf("health: build gateway request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set(projects.InternalTokenHeader, token)

	resp, err := g.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("health: query gateway nodes: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("health: gateway returned HTTP %d", resp.StatusCode)
	}

	raw, err := io.ReadAll(io.LimitReader(resp.Body, MaxGatewayBodyBytes+1))
	if err != nil {
		return nil, fmt.Errorf("health: read gateway response: %w", err)
	}
	if len(raw) > MaxGatewayBodyBytes {
		return nil, errors.New("health: gateway response exceeds 2 MiB")
	}
	if strings.TrimSpace(string(raw)) == "null" {
		return nil, errors.New("health: invalid null gateway response")
	}

	var env gatewayNodesEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, fmt.Errorf("health: decode gateway response: %w", err)
	}

	out := make([]HostSnapshot, 0, len(env.Nodes))
	for _, n := range env.Nodes {
		nodeID := strings.TrimSpace(n.NodeID)
		if nodeID == "" || !ValidNodeID(nodeID) || n.LastHeartbeat == nil {
			continue
		}
		hb := n.LastHeartbeat
		cpu, okCPU := clampFinitePercent(hb.CPUPercent)
		ram, okRAM := clampFinitePercent(hb.RAMPercent)
		disk, okDisk := clampFinitePercent(hb.DiskPercent)
		if !okCPU || !okRAM || !okDisk {
			continue
		}

		servicesTotal := 0
		servicesHealthy := 0
		containersTotal := 0
		containersHealthy := 0
		for _, svc := range hb.Services {
			servicesTotal++
			if svc.Healthy {
				servicesHealthy++
			}
			if sanitizeLabel(svc.ContainerName) != "" {
				containersTotal++
				if svc.Healthy {
					containersHealthy++
				}
			}
		}

		ts := g.clock().UTC().Format(time.RFC3339)
		if hb.TimestampUnix > 0 {
			ts = time.Unix(hb.TimestampUnix, 0).UTC().Format(time.RFC3339)
		}

		out = append(out, HostSnapshot{
			NodeID:            nodeID,
			TS:                ts,
			Online:            n.Online,
			CPUPercent:        cpu,
			RAMPercent:        ram,
			RAMUsedBytes:      clampNonNegative(hb.RAMUsedBytes),
			RAMTotalBytes:     clampNonNegative(hb.RAMTotalBytes),
			DiskPercent:       disk,
			DiskUsedBytes:     clampNonNegative(hb.DiskUsedBytes),
			DiskTotalBytes:    clampNonNegative(hb.DiskTotalBytes),
			ServicesTotal:     servicesTotal,
			ServicesHealthy:   servicesHealthy,
			ContainersTotal:   containersTotal,
			ContainersHealthy: containersHealthy,
			OSArch:            firstSanitized(hb.OSArch, n.OSArch),
			Hostname:          firstSanitized(hb.Hostname, n.Hostname),
		})
	}
	return out, nil
}

func clampFinitePercent(v float64) (float64, bool) {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, false
	}
	if v <= 0 {
		return 0, true
	}
	if v > 100 {
		return 100, true
	}
	return v, true
}

func clampNonNegative(v int64) int64 {
	if v < 0 {
		return 0
	}
	return v
}

func sanitizeLabel(raw string) string {
	cleaned := strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, raw)
	cleaned = strings.TrimSpace(cleaned)
	if len(cleaned) > 255 {
		cleaned = string([]rune(cleaned)[:255])
	}
	return cleaned
}

func firstSanitized(primary, fallback string) string {
	if p := sanitizeLabel(primary); p != "" {
		return p
	}
	return sanitizeLabel(fallback)
}

func cloneNoProxyTransport() *http.Transport {
	if def, ok := http.DefaultTransport.(*http.Transport); ok && def != nil {
		tr := def.Clone()
		tr.Proxy = nil
		return tr
	}
	return &http.Transport{Proxy: nil}
}
