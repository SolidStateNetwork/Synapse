package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/api"
	"github.com/SolidStateNetwork/Synapse/internal/audit"
	"github.com/SolidStateNetwork/Synapse/internal/auth"
	"github.com/SolidStateNetwork/Synapse/internal/events"
	"github.com/SolidStateNetwork/Synapse/internal/frontdoor"
	"github.com/SolidStateNetwork/Synapse/internal/jobs"
	"github.com/SolidStateNetwork/Synapse/internal/projects"
	"github.com/SolidStateNetwork/Synapse/internal/store"
	"github.com/SolidStateNetwork/Synapse/internal/vault"
	"github.com/SolidStateNetwork/Synapse/modules/ai"
	"github.com/SolidStateNetwork/Synapse/modules/alerts"
	"github.com/SolidStateNetwork/Synapse/modules/archive"
	"github.com/SolidStateNetwork/Synapse/modules/backup"
	"github.com/SolidStateNetwork/Synapse/modules/deploy"
	"github.com/SolidStateNetwork/Synapse/modules/echo"
	"github.com/SolidStateNetwork/Synapse/modules/edge"
	"github.com/SolidStateNetwork/Synapse/modules/health"
	"github.com/SolidStateNetwork/Synapse/modules/logs"
	panicmod "github.com/SolidStateNetwork/Synapse/modules/panic"
	"github.com/SolidStateNetwork/Synapse/modules/security"
	"github.com/SolidStateNetwork/Synapse/modules/stacks"
	"github.com/SolidStateNetwork/Synapse/modules/status"
	"github.com/SolidStateNetwork/Synapse/modules/widgets"
)

const (
	ListenAddrEnvVar     = "SYNAPSE_CORE_HTTP_ADDR"
	EnabledModulesEnvVar = "SYNAPSE_ENABLED_MODULES"
)

var (
	version = api.CoreVersion
	commit  = "dev"
	exitFn  = os.Exit
)

func main() {
	exitFn(runMain(os.Args[1:], os.Stdout, os.Stderr))
}

func runMain(args []string, stdout, stderr io.Writer) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, args, stdout, stderr); err != nil {
		log.New(stderr, "", log.LstdFlags).Printf("[synapse] %v", err)
		return 1
	}
	return 0
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	if len(args) > 0 && args[0] == "module" {
		return runModuleSubcommand(ctx, args[1:], stdout, stderr)
	}
	if len(args) > 0 && args[0] == "install" {
		return runInstallSubcommand(ctx, args[1:], stdout, stderr)
	}
	if len(args) > 0 && args[0] == "verify" {
		return runVerifySubcommand(ctx, args[1:], stdout, stderr)
	}
	if len(args) > 0 && args[0] == "mcp" {
		return runMCPSubcommand(ctx, args[1:], os.Stdin, stdout, stderr)
	}
	if len(args) > 0 && args[0] == "panic" {
		return runPanicSubcommand(ctx, args[1:], os.Stdin, stdout, stderr)
	}
	if len(args) > 0 && args[0] == "update" {
		return runUpdateSubcommand(ctx, args[1:], stdout, stderr)
	}
	if len(args) > 0 && args[0] == "gate" {
		return runGateSubcommand(ctx, args[1:], stdout, stderr)
	}
	if len(args) > 0 && args[0] == "usage" {
		return runUsageSubcommand(ctx, args[1:], stdout, stderr)
	}

	fs := flag.NewFlagSet("synapse", flag.ContinueOnError)
	fs.SetOutput(stderr)

	defaultAddr := strings.TrimSpace(os.Getenv(ListenAddrEnvVar))
	if defaultAddr == "" {
		defaultAddr = api.DefaultListenAddr
	}
	defaultMods := strings.TrimSpace(os.Getenv(EnabledModulesEnvVar))
	if defaultMods == "" {
		defaultMods = echo.ModuleName
	}

	listenAddr := fs.String("listen", defaultAddr, "HTTP listen address (default loopback 127.0.0.1:8090)")
	dataDirFlag := fs.String("data-dir", "", "Override SYNAPSE_DATA_DIR path")
	enabledModulesFlag := fs.String("modules", defaultMods, "Comma-separated enabled module.v1 names (or 'none')")
	verifyAuditOnly := fs.Bool("verify-audit", false, "Verify SQLite SHA-256 audit log integrity and exit")
	showVersion := fs.Bool("version", false, "Print version information and exit")
	fdFlags := registerFrontDoorFlags(fs)
	gwEmbedFlags := registerGatewayEmbedFlags(fs)

	if err := fs.Parse(args); err != nil {
		return err
	}
	if *showVersion {
		_, _ = fmt.Fprintf(stdout, "synapse %s (%s)\n", version, commit)
		return nil
	}
	if !*verifyAuditOnly {
		if err := resolveGatewayEmbedAndAliasFlags(fs, gwEmbedFlags, fdFlags); err != nil {
			return err
		}
		if err := frontdoor.ValidateListenSecurity(*listenAddr, fdFlags.tlsMode, fdFlags.insecureHTTP); err != nil {
			return err
		}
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

	if *verifyAuditOnly {
		rep, verErr := aud.Verify(ctx)
		if verErr != nil {
			return verErr
		}
		enc, _ := json.Marshal(rep)
		_, _ = fmt.Fprintf(stdout, "%s\n", string(enc))
		if !rep.Valid {
			return fmt.Errorf("audit chain verification failed: %s", rep.ErrorReason)
		}
		return nil
	}

	v, err := vault.NewFromDataDir(dataDir, st)
	if err != nil {
		return fmt.Errorf("init vault: %w", err)
	}

	if impReport, impErr := v.ImportLegacyV251DataDir(ctx, dataDir); impErr == nil && impReport.SecretsImported > 0 {
		_, _ = aud.Append(ctx, audit.EntryInput{
			Actor:   "system",
			Action:  "vault.import_v251",
			Status:  "ok",
			Summary: fmt.Sprintf("Read-only imported %d v2.5.1 secret(s) across %d file(s)", impReport.SecretsImported, impReport.FilesImported),
		})
	}

	authSvc, err := auth.NewService(ctx, st, v, aud, auth.Config{DataDir: dataDir})
	if err != nil {
		return fmt.Errorf("init auth service: %w", err)
	}
	if _, setupNeeded, setupErr := authSvc.EnsureSetupToken(ctx); setupErr == nil && setupNeeded {
		_, _ = fmt.Fprintf(stderr, "[synapse] initial admin setup required; read one-time 0600 token at %s\n", authSvc.SetupTokenPath())
	}
	embedGW, stopEmbedGW, err := startEmbeddedGatewayIfEnabled(gwEmbedFlags, fdFlags, dataDir, version, stderr)
	if err != nil {
		return err
	}
	defer stopEmbedGW()

	outbox, err := events.New(st, events.Config{})
	if err != nil {
		return fmt.Errorf("init outbox: %w", err)
	}
	jobQueue, err := jobs.New(st, jobs.Config{})
	if err != nil {
		return fmt.Errorf("init job queue: %w", err)
	}
	sup, err := initSupervisorAndModules(ctx, dataDir, *enabledModulesFlag, st, v, aud, outbox)
	if err != nil {
		return err
	}
	defer func() {
		outbox.Stop()
		shutModCtx, cancelMod := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancelMod()
		_ = sup.Shutdown(shutModCtx)
	}()
	domain, err := initDomainServicesWithGateway(ctx, domainServicesConfig{
		rawEnabled:        *enabledModulesFlag,
		dataDir:           dataDir,
		gatewayControlURL: fdFlags.gatewayControlURL,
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
	outbox.Start(ctx)

	nodeHub := resolveCoreNodeHub(embedGW, dataDir)
	projSvc, err := projects.NewService(st, aud)
	if err != nil {
		return fmt.Errorf("init project registry: %w", err)
	}
	if projRep, projImpErr := projSvc.ImportLegacyStateFiles(ctx, dataDir); projImpErr != nil {
		_, _ = fmt.Fprintf(stderr, "[synapse] legacy State.json import warning: %v\n", projImpErr)
	} else if projRep.Imported > 0 || projRep.Skipped > 0 {
		_, _ = fmt.Fprintf(stderr, "[synapse] legacy project import: imported=%d existing=%d skipped=%d\n", projRep.Imported, projRep.Existing, projRep.Skipped)
	}
	tokIssuer, err := projects.NewTokenIssuer(projects.TokenIssuerConfig{
		GatewayControlURL: fdFlags.gatewayControlURL,
		DataDir:           dataDir,
		Audit:             aud,
	})
	if err != nil {
		return fmt.Errorf("init token issuer: %w", err)
	}

	coreUpdateMgr, coreUpdateCfg, err := initCoreUpdateFromEnv(dataDir)
	if err != nil {
		return fmt.Errorf("init core update manager: %w", err)
	}
	cockpitSvc, err := initCockpitServiceFromEnv(dataDir, st, v, aud, outbox, domain.opsGuard)
	if err != nil {
		return fmt.Errorf("init cockpit service: %w", err)
	}

	gwTokenGetter := func() (string, error) {
		return readGatewayInternalToken(dataDir)
	}
	srvAPI, err := api.NewServer(api.Dependencies{
		Store:      st,
		Audit:      aud,
		Auth:       authSvc,
		NodeHub:    nodeHub,
		Modules:    sup,
		Events:     outbox,
		Jobs:       jobQueue,
		Projects:   projSvc,
		Tokens:     tokIssuer,
		Widgets:    domain.widgets,
		Health:     domain.health,
		Status:     domain.status,
		Alerts:     domain.alerts,
		Logs:       domain.logs,
		AI:         domain.ai,
		Backups:    domain.backups,
		OpsGuard:   domain.opsGuard,
		Panic:      domain.panicSvc,
		Stacks:     domain.stacks,
		Deploy:     domain.deploy,
		Edge:       domain.edge,
		Security:   domain.security,
		Archive:    domain.archive,
		Stage6:     domain.stage6,
		CoreUpdate: coreUpdateMgr,
		Cockpit:    cockpitSvc,
		Secrets:    v,
		MCPBridge:  buildMCPBridge(nodeHub, domain, tokIssuer, nil),
		Version:    version,
		StartedAt:  time.Now().UTC(),
		DataDir:    dataDir,
		Config: api.ServerConfig{
			DataDir:                     dataDir,
			MetricsToken:                strings.TrimSpace(os.Getenv(api.MetricsTokenEnvVar)),
			DebugEnabled:                strings.TrimSpace(os.Getenv(api.DebugEnvVar)) == "1",
			MCPHMACSecret:               strings.TrimSpace(os.Getenv(api.MCPHMACSecretEnvVar)),
			MCPAutonomyTier:             strings.TrimSpace(os.Getenv(api.MCPAutonomyTierEnvVar)),
			CoreUpdateKeysConfigured:    coreUpdateCfg.CoreUpdateKeysConfigured,
			CoreUpdateAllowLoopbackHTTP: coreUpdateCfg.CoreUpdateAllowLoopbackHTTP,
			CoreUpdateChannel:           coreUpdateCfg.CoreUpdateChannel,
			GatewayDebug: api.NewHTTPGatewayDebugProber(api.HTTPGatewayDebugProberConfig{
				BaseURL:     fdFlags.gatewayControlURL,
				TokenGetter: gwTokenGetter,
			}),
			GatewayStreams: api.NewHTTPGatewayStreamProxy(api.HTTPGatewayStreamProxyConfig{
				BaseURL:     fdFlags.gatewayControlURL,
				TokenGetter: gwTokenGetter,
			}),
		},
	})
	if err != nil {
		return err
	}

	rootHandler, rtTLS, cleanupFD, err := prepareFrontDoorAndTLS(ctx, *listenAddr, dataDir, fdFlags, srvAPI.Handler(), authSvc, stderr)
	if err != nil {
		return err
	}
	defer cleanupFD()

	rawLn, err := net.Listen("tcp", *listenAddr)
	if err != nil {
		return fmt.Errorf("listen %s: %w", *listenAddr, err)
	}
	ln, scheme := wrapListenerForTLS(rawLn, rtTLS)
	httpSrv := &http.Server{
		Addr:              rawLn.Addr().String(),
		Handler:           rootHandler,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	_, _ = fmt.Fprintf(stderr, "[synapse] Go Core foundation listening on %s://%s (data_dir=%s)\n", scheme, rawLn.Addr().String(), dataDir)

	errCh := make(chan error, 1)
	go func() {
		if serveErr := httpSrv.Serve(ln); serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			errCh <- serveErr
			return
		}
		errCh <- nil
	}()

	select {
	case <-ctx.Done():
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = httpSrv.Shutdown(shutCtx)
		return <-errCh
	case serveErr := <-errCh:
		return serveErr
	}
}

func resolveOrCreateDataDir(flagVal string) (string, error) {
	trimmed := strings.TrimSpace(flagVal)
	if trimmed == "" {
		return store.ResolveDataDir()
	}
	if err := os.MkdirAll(trimmed, 0o700); err != nil {
		return "", fmt.Errorf("create data-dir %s: %w", trimmed, err)
	}
	return trimmed, nil
}

func runModuleSubcommand(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 || strings.TrimSpace(args[0]) == "" {
		return errors.New("usage: synapse module <name> [--socket <path> | --listen <127.0.0.1:port>]")
	}
	name := strings.TrimSpace(args[0])
	switch name {
	case echo.ModuleName:
		return echo.RunProcess(ctx, args[1:], version, stdout, stderr)
	case widgets.ModuleName:
		return widgets.RunProcess(ctx, args[1:], version, stdout, stderr)
	case health.ModuleName:
		return health.RunProcess(ctx, args[1:], version, stdout, stderr)
	case status.ModuleName:
		return status.RunProcess(ctx, args[1:], version, stdout, stderr)
	case alerts.ModuleName:
		return alerts.RunProcess(ctx, args[1:], version, stdout, stderr)
	case logs.ModuleName:
		return logs.RunProcess(ctx, args[1:], version, stdout, stderr)
	case ai.ModuleName:
		return ai.RunProcess(ctx, args[1:], version, stdout, stderr)
	case backup.ModuleName:
		return backup.RunProcess(ctx, args[1:], version, stdout, stderr)
	case panicmod.ModuleName:
		return panicmod.RunProcess(ctx, args[1:], version, stdout, stderr)
	case stacks.ModuleName:
		return stacks.RunProcess(ctx, args[1:], stdout, stderr)
	case deploy.ModuleName:
		return deploy.RunProcess(ctx, args[1:], stdout, stderr)
	case edge.ModuleName:
		return edge.RunProcess(ctx, args[1:], stdout, stderr)
	case security.ModuleName:
		return security.RunProcess(ctx, args[1:], stdout, stderr)
	case archive.ModuleName:
		return archive.RunProcess(ctx, args[1:], stdout, stderr)
	default:
		return fmt.Errorf("unknown built-in module.v1 target %q", name)
	}
}
