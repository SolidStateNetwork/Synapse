package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/aisvc"
	"github.com/SolidStateNetwork/Synapse/internal/alertsvc"
	"github.com/SolidStateNetwork/Synapse/internal/archivesvc"
	"github.com/SolidStateNetwork/Synapse/internal/audit"
	"github.com/SolidStateNetwork/Synapse/internal/backupsvc"
	"github.com/SolidStateNetwork/Synapse/internal/deploysvc"
	"github.com/SolidStateNetwork/Synapse/internal/edgesvc"
	"github.com/SolidStateNetwork/Synapse/internal/events"
	"github.com/SolidStateNetwork/Synapse/internal/healthsvc"
	"github.com/SolidStateNetwork/Synapse/internal/logsvc"
	"github.com/SolidStateNetwork/Synapse/internal/modulecontract"
	"github.com/SolidStateNetwork/Synapse/internal/modules"
	"github.com/SolidStateNetwork/Synapse/internal/opsguard"
	"github.com/SolidStateNetwork/Synapse/internal/panicsvc"
	"github.com/SolidStateNetwork/Synapse/internal/projects"
	"github.com/SolidStateNetwork/Synapse/internal/securitysvc"
	"github.com/SolidStateNetwork/Synapse/internal/stackssvc"
	"github.com/SolidStateNetwork/Synapse/internal/stage6svc"
	"github.com/SolidStateNetwork/Synapse/internal/statussvc"
	"github.com/SolidStateNetwork/Synapse/internal/store"
	"github.com/SolidStateNetwork/Synapse/internal/vault"
	"github.com/SolidStateNetwork/Synapse/internal/widgetsvc"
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

// BackupAllowLoopbackHTTPEnvVar enables plain HTTP strictly for loopback PBS hosts (127.0.0.1, ::1, localhost).
const BackupAllowLoopbackHTTPEnvVar = "SYNAPSE_BACKUP_ALLOW_LOOPBACK_HTTP"

// parseEnabledModules turns "--modules echo,widgets,status" (or "none") into a lookup set.
func parseEnabledModules(raw string) map[string]bool {
	enabled := make(map[string]bool)
	for _, part := range strings.Split(raw, ",") {
		p := strings.ToLower(strings.TrimSpace(part))
		if p != "" && p != "none" {
			enabled[p] = true
		}
	}
	return enabled
}

// initSupervisorAndModules registers the built-in module.v1 child processes. widgets and status are opt-in
// shadow modules (ADR-026): they are registered and started only when listed in rawEnabled; the default stays echo.
func initSupervisorAndModules(
	ctx context.Context,
	dataDir, rawEnabled string,
	st *store.Store,
	v *vault.Vault,
	aud *audit.Logger,
	outbox *events.Outbox,
) (*modules.Supervisor, error) {
	sup, err := modules.NewSupervisor(modules.Config{
		DataDir:        dataDir,
		HealthInterval: 10 * time.Second,
	}, st, v, aud)
	if err != nil {
		return nil, fmt.Errorf("init module supervisor: %w", err)
	}

	exePath, err := os.Executable()
	if err != nil {
		return nil, fmt.Errorf("resolve executable path: %w", err)
	}
	enabledSet := parseEnabledModules(rawEnabled)

	// echo keeps its P2b behavior (always registered, auto-started only when enabled). The P3a shadow modules
	// are registered only when explicitly enabled, so the default /api/v2/modules inventory stays unchanged.
	specs := []modules.ModuleSpec{{Name: echo.ModuleName, AllowedRights: echo.DefaultRights()}}
	if enabledSet[widgets.ModuleName] {
		specs = append(specs, modules.ModuleSpec{Name: widgets.ModuleName, AllowedRights: widgets.DefaultRights()})
	}
	if enabledSet[status.ModuleName] {
		specs = append(specs, modules.ModuleSpec{Name: status.ModuleName, AllowedRights: status.DefaultRights()})
	}
	if enabledSet[health.ModuleName] {
		specs = append(specs, modules.ModuleSpec{Name: health.ModuleName, AllowedRights: health.DefaultRights()})
	}
	if enabledSet[alerts.ModuleName] {
		specs = append(specs, modules.ModuleSpec{Name: alerts.ModuleName, AllowedRights: alerts.DefaultRights()})
	}
	if enabledSet[logs.ModuleName] {
		workspaceRoot := strings.TrimSpace(os.Getenv(logs.WorkspaceRootEnvVar))
		if workspaceRoot == "" {
			workspaceRoot = filepath.Join(dataDir, "workspaces")
			if err := os.MkdirAll(workspaceRoot, 0o700); err != nil {
				return nil, fmt.Errorf("create logs workspace root %s: %w", workspaceRoot, err)
			}
			_ = os.Chmod(workspaceRoot, 0o700)
		}
		specs = append(specs, modules.ModuleSpec{
			Name:          logs.ModuleName,
			AllowedRights: logs.DefaultRights(),
			ExtraEnv:      []string{logs.WorkspaceRootEnvVar + "=" + workspaceRoot},
		})
	}
	if enabledSet[ai.ModuleName] {
		specs = append(specs, modules.ModuleSpec{Name: ai.ModuleName, AllowedRights: ai.DefaultRights()})
	}
	if enabledSet[backup.ModuleName] {
		specs = append(specs, modules.ModuleSpec{Name: backup.ModuleName, AllowedRights: nil})
	}
	if enabledSet[panicmod.ModuleName] {
		specs = append(specs, modules.ModuleSpec{Name: panicmod.ModuleName, AllowedRights: nil})
	}
	if enabledSet[stacks.ModuleName] {
		specs = append(specs, modules.ModuleSpec{Name: stacks.ModuleName, AllowedRights: nil})
	}
	if enabledSet[deploy.ModuleName] {
		specs = append(specs, modules.ModuleSpec{Name: deploy.ModuleName, AllowedRights: nil})
	}
	if enabledSet[edge.ModuleName] {
		specs = append(specs, modules.ModuleSpec{Name: edge.ModuleName, AllowedRights: nil})
	}
	if enabledSet[security.ModuleName] {
		specs = append(specs, modules.ModuleSpec{Name: security.ModuleName, AllowedRights: nil})
	}
	if enabledSet[archive.ModuleName] {
		specs = append(specs, modules.ModuleSpec{Name: archive.ModuleName, AllowedRights: nil})
	}
	for _, spec := range specs {
		spec.Command = exePath
		spec.Args = []string{"module", spec.Name}
		spec.AutoStart = enabledSet[spec.Name]
		if err := sup.Register(ctx, spec); err != nil {
			return nil, err
		}
	}

	_ = outbox.RegisterConsumer(ctx, "module:"+echo.ModuleName, func(c context.Context, env modulecontract.EventEnvelope) error {
		_, dErr := sup.DeliverEvent(c, echo.ModuleName, env)
		return dErr
	})

	_ = sup.StartAll(ctx)
	return sup, nil
}

// domainServices bundles the Core-side services that persist widgets/status data and drive the modules.
type domainServices struct {
	health   *healthsvc.Service
	widgets  *widgetsvc.Service
	status   *statussvc.Service
	alerts   *alertsvc.Service
	logs     *logsvc.Service
	ai       *aisvc.Service
	backups  *backupsvc.Service
	opsGuard *opsguard.Service
	panicSvc *panicsvc.Service
	stacks   *stackssvc.Service
	deploy   *deploysvc.Service
	edge     *edgesvc.Service
	security *securitysvc.Service
	archive  *archivesvc.Service
	stage6   *stage6svc.Service
	stop     func()
}

type domainServicesConfig struct {
	rawEnabled        string
	dataDir           string
	gatewayControlURL string
	sup               *modules.Supervisor
	store             *store.Store
	vault             *vault.Vault
	audit             *audit.Logger
	outbox            *events.Outbox
}

func readGatewayInternalToken(dataDir string) (string, error) {
	if envTok := strings.TrimSpace(os.Getenv(projects.InternalTokenEnvVar)); envTok != "" {
		if len(envTok) < projects.MinInternalTokenLength {
			return "", errors.New("SYNAPSE_INTERNAL_TOKEN is shorter than 32 characters")
		}
		return envTok, nil
	}
	cleanDir := strings.TrimSpace(dataDir)
	if cleanDir == "" {
		return "", errors.New("data directory is not configured")
	}
	raw, err := os.ReadFile(filepath.Join(cleanDir, projects.InternalTokenFilename))
	if err != nil {
		return "", err
	}
	trimmed := strings.TrimSpace(string(raw))
	if len(trimmed) < projects.MinInternalTokenLength {
		return "", errors.New(".synapse-internal.token is shorter than 32 characters")
	}
	return trimmed, nil
}

func resolveGatewayHostSource(enabledSet map[string]bool, gatewayControlURL, dataDir string) healthsvc.HostSnapshotSource {
	if !enabledSet[health.ModuleName] {
		return nil
	}
	rawURL := strings.TrimSpace(gatewayControlURL)
	if rawURL == "" || strings.EqualFold(rawURL, "off") || strings.EqualFold(rawURL, "none") {
		return nil
	}
	if _, err := readGatewayInternalToken(dataDir); err != nil {
		return nil
	}
	src, err := healthsvc.NewGatewayHostSource(healthsvc.GatewayHostSourceConfig{
		BaseURL: rawURL,
		TokenGetter: func() (string, error) {
			return readGatewayInternalToken(dataDir)
		},
	})
	if err != nil {
		return nil
	}
	return src
}

// initDomainServices builds widgetsvc, statussvc, and healthsvc without gateway host polling.
func initDomainServices(
	ctx context.Context,
	rawEnabled string,
	sup *modules.Supervisor,
	st *store.Store,
	aud *audit.Logger,
	outbox *events.Outbox,
) (*domainServices, error) {
	return initDomainServicesWithGateway(ctx, domainServicesConfig{
		rawEnabled: rawEnabled,
		sup:        sup,
		store:      st,
		audit:      aud,
		outbox:     outbox,
	})
}

// initDomainServicesWithGateway wires Core domain services and attaches GatewayHostSource only when
// health is enabled and both GatewayControlURL and an internal token (env or 0600 file) are available.
func initDomainServicesWithGateway(ctx context.Context, cfg domainServicesConfig) (*domainServices, error) {
	enabledSet := parseEnabledModules(cfg.rawEnabled)
	var widgetsRuntime widgetsvc.ModuleRuntime
	var statusRuntime statussvc.ModuleRuntime
	var healthCaller healthsvc.ModuleCaller
	if cfg.sup != nil {
		widgetsRuntime = cfg.sup
		statusRuntime = cfg.sup
		healthCaller = cfg.sup
	}
	wsvc, err := widgetsvc.New(widgetsvc.Config{Store: cfg.store, Audit: cfg.audit, Events: cfg.outbox, Runtime: widgetsRuntime})
	if err != nil {
		return nil, fmt.Errorf("init widgets service: %w", err)
	}
	ssvc, err := statussvc.New(statussvc.Config{Store: cfg.store, Audit: cfg.audit, Events: cfg.outbox, Runtime: statusRuntime})
	if err != nil {
		return nil, fmt.Errorf("init status service: %w", err)
	}
	hsvc, err := healthsvc.New(healthsvc.Config{
		Store:        cfg.store,
		Audit:        cfg.audit,
		Outbox:       cfg.outbox,
		ModuleCaller: healthCaller,
		HostSource:   resolveGatewayHostSource(enabledSet, cfg.gatewayControlURL, cfg.dataDir),
	})
	if err != nil {
		return nil, fmt.Errorf("init health service: %w", err)
	}
	var alertsCaller alertsvc.ModuleCaller
	if enabledSet[alerts.ModuleName] && cfg.sup != nil {
		alertsCaller = cfg.sup
	}
	asvc, err := alertsvc.New(alertsvc.Config{
		Store:        cfg.store,
		Audit:        cfg.audit,
		Outbox:       cfg.outbox,
		ModuleCaller: alertsCaller,
		Secrets:      cfg.vault,
	})
	if err != nil {
		return nil, fmt.Errorf("init alerts service: %w", err)
	}
	var logsCaller logsvc.ModuleCaller
	if enabledSet[logs.ModuleName] && cfg.sup != nil {
		logsCaller = cfg.sup
	}
	lsvc, err := logsvc.New(logsvc.Config{
		Store:        cfg.store,
		Audit:        cfg.audit,
		Outbox:       cfg.outbox,
		ModuleCaller: logsCaller,
		Secrets:      cfg.vault,
	})
	if err != nil {
		return nil, fmt.Errorf("init logs service: %w", err)
	}
	var aiCaller aisvc.ModuleCaller
	if enabledSet[ai.ModuleName] && cfg.sup != nil {
		aiCaller = cfg.sup
	}
	aisvcInst, err := aisvc.New(aisvc.Config{
		Store:        cfg.store,
		Audit:        cfg.audit,
		Outbox:       cfg.outbox,
		ModuleCaller: aiCaller,
		Secrets:      cfg.vault,
	})
	if err != nil {
		return nil, fmt.Errorf("init ai service: %w", err)
	}
	var backupCaller backupsvc.ModuleCaller
	if enabledSet[backup.ModuleName] && cfg.sup != nil {
		backupCaller = cfg.sup
	}
	bsvc, err := backupsvc.New(backupsvc.Config{
		Store:                cfg.store,
		Audit:                cfg.audit,
		Outbox:               cfg.outbox,
		ModuleCaller:         backupCaller,
		Secrets:              cfg.vault,
		Subkeys:              cfg.vault,
		DataDir:              cfg.dataDir,
		AllowLoopbackPBSHTTP: strings.TrimSpace(os.Getenv(BackupAllowLoopbackHTTPEnvVar)) == "1",
	})
	if err != nil {
		return nil, fmt.Errorf("init backups service: %w", err)
	}
	ogSvc, err := opsguard.New(opsguard.Config{
		Store:   cfg.store,
		Audit:   cfg.audit,
		Outbox:  cfg.outbox,
		Secrets: cfg.vault,
		DataDir: cfg.dataDir,
	})
	if err != nil {
		return nil, fmt.Errorf("init opsguard service: %w", err)
	}
	var panicCaller panicsvc.ModuleCaller
	if enabledSet[panicmod.ModuleName] && cfg.sup != nil {
		panicCaller = cfg.sup
	}
	psvc, err := panicsvc.New(panicsvc.Config{
		Store:        cfg.store,
		Audit:        cfg.audit,
		Outbox:       cfg.outbox,
		ModuleCaller: panicCaller,
		Secrets:      cfg.vault,
		Subkeys:      cfg.vault,
		Firewall:     &opsguardFirewallCoordinator{og: ogSvc},
		DataDir:      cfg.dataDir,
	})
	if err != nil {
		return nil, fmt.Errorf("init panic service: %w", err)
	}
	var stacksCaller stackssvc.ModuleCaller
	if enabledSet[stacks.ModuleName] && cfg.sup != nil {
		stacksCaller = cfg.sup
	}
	stkSvc, err := stackssvc.New(stackssvc.Config{
		Store:        cfg.store,
		Audit:        cfg.audit,
		Outbox:       cfg.outbox,
		ModuleCaller: stacksCaller,
		Secrets:      cfg.vault,
		Checkpoints:  &opsguardCheckpointCoordinator{og: ogSvc},
		Runtime:      newStacksRuntime(cfg.dataDir),
		DataDir:      cfg.dataDir,
	})
	if err != nil {
		return nil, fmt.Errorf("init stacks service: %w", err)
	}
	var deployCaller deploysvc.ModuleCaller
	if enabledSet[deploy.ModuleName] && cfg.sup != nil {
		deployCaller = cfg.sup
	}
	depSvc, err := deploysvc.New(deploysvc.Config{
		Store:        cfg.store,
		Audit:        cfg.audit,
		Outbox:       cfg.outbox,
		ModuleCaller: deployCaller,
		Secrets:      cfg.vault,
		Subkeys:      cfg.vault,
		Checkpoints:  &opsguardCheckpointCoordinator{og: ogSvc},
		Applier:      newDeployTargetApplier(cfg.dataDir),
	})
	if err != nil {
		return nil, fmt.Errorf("init deploy service: %w", err)
	}
	edgeSvc, err := initEdgeService(cfg, enabledSet, ogSvc)
	if err != nil {
		return nil, fmt.Errorf("init edge service: %w", err)
	}
	secSvc, err := initSecurityService(cfg, enabledSet, ogSvc)
	if err != nil {
		return nil, fmt.Errorf("init security service: %w", err)
	}
	archSvc, err := initArchiveService(cfg, enabledSet)
	if err != nil {
		return nil, fmt.Errorf("init archive service: %w", err)
	}
	stage6Svc, err := initStage6Service(cfg, ogSvc)
	if err != nil {
		return nil, fmt.Errorf("init stage6 service: %w", err)
	}
	if enabledSet[health.ModuleName] {
		if err := hsvc.Start(ctx); err != nil {
			return nil, err
		}
	}
	if enabledSet[widgets.ModuleName] {
		wsvc.Start(ctx)
	}
	if enabledSet[backup.ModuleName] {
		if err := bsvc.Start(ctx); err != nil {
			wsvc.Stop()
			hsvc.Stop()
			return nil, fmt.Errorf("start backups scheduler: %w", err)
		}
	}
	stopStarted := func() { bsvc.Stop(); wsvc.Stop(); hsvc.Stop() }
	if err := registerDomainOutboxConsumers(ctx, cfg, enabledSet, ssvc, asvc, aisvcInst, edgeSvc, secSvc, archSvc); err != nil {
		stopStarted()
		return nil, err
	}
	return &domainServices{
		health:   hsvc,
		widgets:  wsvc,
		status:   ssvc,
		alerts:   asvc,
		logs:     lsvc,
		ai:       aisvcInst,
		backups:  bsvc,
		opsGuard: ogSvc,
		panicSvc: psvc,
		stacks:   stkSvc,
		deploy:   depSvc,
		edge:     edgeSvc,
		security: secSvc,
		archive:  archSvc,
		stage6:   stage6Svc,
		stop:     stopStarted,
	}, nil
}
