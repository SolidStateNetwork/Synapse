package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/gateway/hub"
	"github.com/SolidStateNetwork/Synapse/internal/gatewayembed"
	"github.com/SolidStateNetwork/Synapse/internal/projects"
)

const (
	// EmbedGatewayEnvVar enables in-process embedded mTLS gateway listeners when set to "1" or "true".
	EmbedGatewayEnvVar = "SYNAPSE_EMBED_GATEWAY"
	// EnrollListenEnvVar configures the embedded enrollment HTTP listen address (default ":8081").
	EnrollListenEnvVar = "SYNAPSE_ENROLL_HTTP_ADDR"
	// GatewayControlListenEnvVar configures the embedded loopback-only control HTTP listen address.
	GatewayControlListenEnvVar = "SYNAPSE_GATEWAY_CONTROL_ADDR"
	// LegacyGatewayHTTPEnvVar provides fallback for the embedded control HTTP listen address.
	LegacyGatewayHTTPEnvVar = "SYNAPSE_GATEWAY_HTTP_ADDR"
	// TunnelListenEnvVar configures the embedded mTLS 1.3 + Yamux tunnel listen address (default ":8443").
	TunnelListenEnvVar = "SYNAPSE_TUNNEL_LISTEN_ADDR"
)

type gatewayEmbedCLIFlags struct {
	embedGateway       bool
	enrollListen       string
	controlListen      string
	tunnelListen       string
	gatewayURLAlias    string
	envErr             error
	explicitControlURL bool
	explicitEnrollURL  bool
}

func parseBoolEnvStrict(name string) (bool, error) {
	raw, ok := os.LookupEnv(name)
	if !ok {
		return false, nil
	}
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "0", "false":
		return false, nil
	case "1", "true":
		return true, nil
	default:
		return false, fmt.Errorf("invalid %s value: expected 1, true, 0, or false", name)
	}
}

func firstNonEmptyEnv(fallback string, names ...string) string {
	for _, name := range names {
		if val, ok := os.LookupEnv(name); ok {
			if trimmed := strings.TrimSpace(val); trimmed != "" {
				return trimmed
			}
		}
	}
	return fallback
}

func hasNonEmptyEnv(name string) bool {
	val, ok := os.LookupEnv(name)
	return ok && strings.TrimSpace(val) != ""
}

func isLoopbackListenAddr(addr string) bool {
	host, _, err := net.SplitHostPort(strings.TrimSpace(addr))
	if err != nil || host == "" {
		return false
	}
	ip, err := netip.ParseAddr(host)
	return err == nil && ip.IsLoopback() && !ip.Is4In6() && ip.Zone() == ""
}

func registerGatewayEmbedFlags(fs *flag.FlagSet) *gatewayEmbedCLIFlags {
	cfg := &gatewayEmbedCLIFlags{}
	embedDefault, envErr := parseBoolEnvStrict(EmbedGatewayEnvVar)
	cfg.envErr = envErr

	enrollDefault := firstNonEmptyEnv(gatewayembed.DefaultEnrollListenAddr, EnrollListenEnvVar)
	controlDefault := firstNonEmptyEnv(gatewayembed.DefaultControlListenAddr, GatewayControlListenEnvVar, LegacyGatewayHTTPEnvVar)
	tunnelDefault := firstNonEmptyEnv(gatewayembed.DefaultTunnelListenAddr, TunnelListenEnvVar)

	fs.BoolVar(&cfg.embedGateway, "embed-gateway", embedDefault, "Embed mTLS 1.3 gateway listeners in-process (default false; env SYNAPSE_EMBED_GATEWAY)")
	fs.StringVar(&cfg.enrollListen, "enroll-listen", enrollDefault, "Embedded enrollment HTTP listen address (env SYNAPSE_ENROLL_HTTP_ADDR)")
	fs.StringVar(&cfg.controlListen, "gateway-control-listen", controlDefault, "Embedded loopback-only control HTTP listen address (env SYNAPSE_GATEWAY_CONTROL_ADDR, fallback SYNAPSE_GATEWAY_HTTP_ADDR)")
	fs.StringVar(&cfg.tunnelListen, "tunnel-listen", tunnelDefault, "Embedded mTLS 1.3 tunnel listen address (env SYNAPSE_TUNNEL_LISTEN_ADDR)")
	fs.StringVar(&cfg.gatewayURLAlias, "gateway-url", "", "Alias for --gateway-control-url (env CORE_GATEWAY_URL)")
	return cfg
}

// resolveGatewayEmbedAndAliasFlags validates SYNAPSE_EMBED_GATEWAY, reconciles the --gateway-url alias
// with --gateway-control-url, rejects empty explicit listener/control flags when embedded mode is on,
// and records explicit flag/env overrides before auto-wiring.
func resolveGatewayEmbedAndAliasFlags(fs *flag.FlagSet, gwFlags *gatewayEmbedCLIFlags, fdFlags *frontDoorCLIFlags) error {
	if gwFlags == nil || fdFlags == nil {
		return nil
	}
	if gwFlags.envErr != nil {
		return gwFlags.envErr
	}
	visited := make(map[string]bool)
	fs.Visit(func(f *flag.Flag) {
		visited[f.Name] = true
	})

	if visited["gateway-url"] {
		aliasVal := strings.TrimSpace(gwFlags.gatewayURLAlias)
		if visited["gateway-control-url"] && aliasVal != strings.TrimSpace(fdFlags.gatewayControlURL) {
			return fmt.Errorf("conflicting --gateway-url (%q) and --gateway-control-url (%q) values", aliasVal, strings.TrimSpace(fdFlags.gatewayControlURL))
		}
		if !visited["gateway-control-url"] {
			fdFlags.gatewayControlURL = aliasVal
		}
	}

	if gwFlags.embedGateway {
		if (visited["gateway-control-url"] || visited["gateway-url"]) && strings.TrimSpace(fdFlags.gatewayControlURL) == "" {
			return fmt.Errorf("explicit empty --gateway-control-url/--gateway-url is not allowed when --embed-gateway is enabled")
		}
		if visited["enroll-listen"] && strings.TrimSpace(gwFlags.enrollListen) == "" {
			return fmt.Errorf("--enroll-listen must not be empty when --embed-gateway is enabled")
		}
		if visited["gateway-control-listen"] && strings.TrimSpace(gwFlags.controlListen) == "" {
			return fmt.Errorf("--gateway-control-listen must not be empty when --embed-gateway is enabled")
		}
		if visited["tunnel-listen"] && strings.TrimSpace(gwFlags.tunnelListen) == "" {
			return fmt.Errorf("--tunnel-listen must not be empty when --embed-gateway is enabled")
		}
	}

	gwFlags.explicitControlURL = visited["gateway-control-url"] || visited["gateway-url"] || hasNonEmptyEnv(projects.CoreGatewayURLEnvVar)
	gwFlags.explicitEnrollURL = visited["gateway-enroll-url"] || hasNonEmptyEnv(GatewayEnrollURLEnvVar)
	return nil
}

// startEmbeddedGatewayIfEnabled starts the opt-in gatewayembed listeners and points unset control
// and enrollment URLs at the bound local listeners. Callers must defer the returned shutdown func.
func startEmbeddedGatewayIfEnabled(
	gwFlags *gatewayEmbedCLIFlags,
	fdFlags *frontDoorCLIFlags,
	dataDir string,
	ver string,
	stderr io.Writer,
) (*gatewayembed.Server, func(), error) {
	noop := func() {}
	if gwFlags == nil || !gwFlags.embedGateway {
		return nil, noop, nil
	}
	rt, err := gatewayembed.Start(gatewayembed.Config{
		DataDir:           dataDir,
		EnrollListenAddr:  gwFlags.enrollListen,
		ControlListenAddr: gwFlags.controlListen,
		TunnelListenAddr:  gwFlags.tunnelListen,
		Version:           ver,
	})
	if err != nil {
		return nil, noop, fmt.Errorf("start embedded gateway: %w", err)
	}
	if fdFlags != nil {
		if !gwFlags.explicitControlURL {
			fdFlags.gatewayControlURL = rt.ControlHTTPURL()
		}
		if !gwFlags.explicitEnrollURL {
			fdFlags.gatewayEnrollURL = rt.LocalEnrollHTTPURL()
		}
	}
	if stderr != nil {
		if !isLoopbackListenAddr(rt.EnrollAddr()) {
			_, _ = fmt.Fprintf(stderr, "[synapse] WARNING: embedded enrollment listener %s serves plain HTTP on a non-loopback interface; terminate TLS via a reverse proxy or bind 127.0.0.1\n", rt.EnrollAddr())
		}
		_, _ = fmt.Fprintf(
			stderr,
			"[synapse] embedded gateway listening (enroll=%s control=%s tunnel=%s)\n",
			rt.EnrollAddr(),
			rt.ControlAddr(),
			rt.TunnelAddr(),
		)
	}
	stopFn := func() {
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if shutErr := rt.Shutdown(shutCtx); shutErr != nil && stderr != nil {
			_, _ = fmt.Fprintf(stderr, "[synapse] embedded gateway shutdown warning: %v\n", shutErr)
		}
	}
	return rt, stopFn, nil
}

func resolveCoreNodeHub(embedGW *gatewayembed.Server, dataDir string) *hub.Hub {
	if embedGW != nil {
		return embedGW.Hub()
	}
	return hub.NewHub(filepath.Join(dataDir, "projects"))
}
