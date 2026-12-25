package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/api"
	"github.com/SolidStateNetwork/Synapse/internal/audit"
	"github.com/SolidStateNetwork/Synapse/internal/events"
	"github.com/SolidStateNetwork/Synapse/internal/gateway/hub"
	"github.com/SolidStateNetwork/Synapse/internal/mcp"
	"github.com/SolidStateNetwork/Synapse/internal/modules"
	"github.com/SolidStateNetwork/Synapse/internal/projects"
	"github.com/SolidStateNetwork/Synapse/internal/store"
	"github.com/SolidStateNetwork/Synapse/internal/vault"
	"github.com/SolidStateNetwork/Synapse/modules/echo"
)

const mcpUsageText = "usage: synapse mcp stdio [--data-dir <dir>] [--project-id <slug>] [--scope <read,...>] [--mcp-key <key> | --mcp-key-env <ENV>]"

func runMCPSubcommand(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	if len(args) == 0 || strings.TrimSpace(args[0]) != "stdio" {
		return errors.New(mcpUsageText)
	}
	fs := flag.NewFlagSet("synapse mcp stdio", flag.ContinueOnError)
	fs.SetOutput(stderr)

	dataDirFlag := fs.String("data-dir", "", "Override SYNAPSE_DATA_DIR path")
	projectIDFlag := fs.String("project-id", mcp.DefaultProjectID, "Default project ID for MCP tool and resource calls")
	scopeFlag := fs.String("scope", mcp.ScopeRead, "Comma-separated requested scopes (default read)")
	mcpKeyFlag := fs.String("mcp-key", "", "Optional raw syn_mcp_... API key for authentication")
	mcpKeyEnvFlag := fs.String("mcp-key-env", "", "Optional environment variable name holding syn_mcp_... API key")

	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected positional arguments\n%s", mcpUsageText)
	}

	visited := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { visited[f.Name] = true })
	if visited["mcp-key"] && visited["mcp-key-env"] {
		return errors.New("cannot specify both --mcp-key and --mcp-key-env")
	}

	projectID := strings.TrimSpace(*projectIDFlag)
	if err := mcp.ValidateProjectID(projectID); err != nil {
		return fmt.Errorf("invalid --project-id %q", projectID)
	}
	requestedScopes, err := parseMCPScopes(*scopeFlag)
	if err != nil {
		return err
	}

	dataDir, err := resolveOrCreateDataDir(*dataDirFlag)
	if err != nil {
		return err
	}
	st, err := store.OpenDataDir(ctx, dataDir)
	if err != nil {
		return fmt.Errorf("open store: %w", err)
	}
	defer st.Close()

	aud, err := audit.New(st)
	if err != nil {
		return fmt.Errorf("init audit logger: %w", err)
	}
	v, err := vault.NewFromDataDir(dataDir, st)
	if err != nil {
		return fmt.Errorf("init vault: %w", err)
	}
	_, _ = v.ImportLegacyV251DataDir(ctx, dataDir)

	outbox, err := events.New(st, events.Config{})
	if err != nil {
		return fmt.Errorf("init outbox: %w", err)
	}

	enabledMods := strings.TrimSpace(os.Getenv(EnabledModulesEnvVar))
	if enabledMods == "" {
		enabledMods = echo.ModuleName
	}
	var sup *modules.Supervisor
	if hasOptInModules(enabledMods) {
		sup, err = initSupervisorAndModules(ctx, dataDir, enabledMods, st, v, aud, outbox)
		if err != nil {
			return err
		}
		defer func() {
			shutCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			_ = sup.Shutdown(shutCtx)
		}()
	}
	defer outbox.Stop()

	gwURL := strings.TrimSpace(os.Getenv(projects.CoreGatewayURLEnvVar))
	domain, err := initDomainServicesWithGateway(ctx, domainServicesConfig{
		rawEnabled:        enabledMods,
		dataDir:           dataDir,
		gatewayControlURL: gwURL,
		sup:               sup,
		store:             st,
		vault:             v,
		audit:             aud,
		outbox:            outbox,
	})
	if err != nil {
		return err
	}
	defer domain.stop()

	if sup != nil {
		outbox.Start(ctx)
	}

	projSvc, err := projects.NewService(st, aud)
	if err != nil {
		return fmt.Errorf("init projects: %w", err)
	}
	_, _ = projSvc.ImportLegacyStateFiles(ctx, dataDir)

	tokIssuer, err := projects.NewTokenIssuer(projects.TokenIssuerConfig{
		GatewayControlURL: gwURL,
		DataDir:           dataDir,
		Audit:             aud,
	})
	if err != nil {
		return fmt.Errorf("init token issuer: %w", err)
	}

	caller := mcp.Caller{
		Actor:     "stdio:local",
		KeyID:     "stdio:local",
		Scopes:    requestedScopes,
		ProjectID: projectID,
	}
	if visited["mcp-key"] || visited["mcp-key-env"] {
		rawKey := strings.TrimSpace(*mcpKeyFlag)
		if visited["mcp-key"] {
			_, _ = fmt.Fprintln(stderr, "[synapse] warning: --mcp-key exposes credentials in argv; prefer --mcp-key-env")
		}
		if visited["mcp-key-env"] {
			envName := strings.TrimSpace(*mcpKeyEnvFlag)
			if envName == "" {
				return errors.New("--mcp-key-env requires a non-empty variable name")
			}
			rawKey = strings.TrimSpace(os.Getenv(envName))
		}
		if rawKey == "" {
			return errors.New("MCP API key is empty or unset")
		}
		meta, verErr := domain.ai.VerifyMCPKey(ctx, rawKey)
		if verErr != nil {
			return errors.New("invalid, revoked, or expired MCP API key")
		}
		if visited["scope"] {
			for _, sc := range requestedScopes {
				if !mcp.HasScope(meta.Scopes, sc) {
					return fmt.Errorf("verified MCP key lacks requested scope %q", sc)
				}
			}
			caller.Scopes = requestedScopes
		} else {
			caller.Scopes = meta.Scopes
		}
		caller.Actor = "mcp:key:" + meta.ID
		caller.KeyID = "key:" + meta.ID
	}

	nodeHub := hub.NewHub(filepath.Join(dataDir, "projects"))
	mcpSrv, err := mcp.New(mcp.Config{
		Store:        st,
		Audit:        aud,
		Secrets:      v,
		Nodes:        nodeHub,
		Health:       domain.health,
		Logs:         domain.logs,
		Projects:     projSvc,
		Modules:      sup,
		Jobs:         nil,
		Alerts:       domain.alerts,
		MCPKeys:      domain.ai,
		Bridge:       buildMCPBridge(nodeHub, domain, tokIssuer, nil),
		AutonomyTier: strings.TrimSpace(os.Getenv(api.MCPAutonomyTierEnvVar)),
		DataDir:      dataDir,
		Version:      version,
	})
	if err != nil {
		return fmt.Errorf("init mcp server: %w", err)
	}
	return mcp.ServeStdio(ctx, mcpSrv, stdin, stdout, stderr, caller)
}

func parseMCPScopes(raw string) ([]string, error) {
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		sc := strings.TrimSpace(p)
		if sc == "" {
			continue
		}
		if !mcp.IsValidScope(sc) {
			return nil, fmt.Errorf("invalid MCP scope %q (expected read, execute, or admin)", sc)
		}
		if !slices.Contains(out, sc) {
			out = append(out, sc)
		}
	}
	if len(out) == 0 {
		return nil, errors.New("at least one valid MCP scope is required")
	}
	return out, nil
}
