package main

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/audit"
	"github.com/SolidStateNetwork/Synapse/internal/events"
	"github.com/SolidStateNetwork/Synapse/internal/healthsvc"
	"github.com/SolidStateNetwork/Synapse/internal/modulecontract"
	"github.com/SolidStateNetwork/Synapse/internal/modules"
	"github.com/SolidStateNetwork/Synapse/internal/statussvc"
	"github.com/SolidStateNetwork/Synapse/internal/store"
	"github.com/SolidStateNetwork/Synapse/internal/vault"
	"github.com/SolidStateNetwork/Synapse/internal/widgetsvc"
	"github.com/SolidStateNetwork/Synapse/modules/echo"
	"github.com/SolidStateNetwork/Synapse/modules/health"
	"github.com/SolidStateNetwork/Synapse/modules/status"
	"github.com/SolidStateNetwork/Synapse/modules/widgets"
)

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
	health  *healthsvc.Service
	widgets *widgetsvc.Service
	status  *statussvc.Service
	stop    func()
}

// initDomainServices builds widgetsvc and statussvc. The widgets scheduler only runs when the widgets module
// is enabled, and the status outbox consumer is only registered when the status module is enabled, so
// disabled modules never accumulate undeliverable events.
func initDomainServices(
	ctx context.Context,
	rawEnabled string,
	sup *modules.Supervisor,
	st *store.Store,
	aud *audit.Logger,
	outbox *events.Outbox,
) (*domainServices, error) {
	enabledSet := parseEnabledModules(rawEnabled)
	wsvc, err := widgetsvc.New(widgetsvc.Config{Store: st, Audit: aud, Events: outbox, Runtime: sup})
	if err != nil {
		return nil, fmt.Errorf("init widgets service: %w", err)
	}
	ssvc, err := statussvc.New(statussvc.Config{Store: st, Audit: aud, Events: outbox, Runtime: sup})
	if err != nil {
		return nil, fmt.Errorf("init status service: %w", err)
	}
	hsvc, err := healthsvc.New(healthsvc.Config{Store: st, Audit: aud, Outbox: outbox, ModuleCaller: sup})
	if err != nil {
		return nil, fmt.Errorf("init health service: %w", err)
	}
	if enabledSet[health.ModuleName] {
		if err := hsvc.Start(ctx); err != nil {
			return nil, err
		}
	}
	if enabledSet[widgets.ModuleName] {
		wsvc.Start(ctx)
	}
	if enabledSet[status.ModuleName] {
		if err := outbox.RegisterConsumer(ctx, "module:"+status.ModuleName, ssvc.HandleEvent); err != nil {
			wsvc.Stop()
			hsvc.Stop()
			return nil, fmt.Errorf("register status consumer: %w", err)
		}
	}
	return &domainServices{health: hsvc, widgets: wsvc, status: ssvc, stop: func() { hsvc.Stop(); wsvc.Stop() }}, nil
}
