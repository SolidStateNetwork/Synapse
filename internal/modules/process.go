package modules

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/audit"
	"github.com/SolidStateNetwork/Synapse/internal/modulecontract"
	"github.com/SolidStateNetwork/Synapse/internal/store"
)

func (s *Supervisor) spawnAndHandshakeLocked(ctx context.Context, mm *managedModule, actor string, isRestart bool) error {
	transport, endpoint, err := s.allocateEndpoint(mm.spec)
	if err != nil {
		mm.breaker.Trip()
		mm.state.Status = StatusFailed
		mm.state.CircuitState = string(CircuitOpen)
		mm.state.LastError = err.Error()
		mm.state.UpdatedAt = s.cfg.Now()
		s.persistAndAudit(ctx, mm.state, actor, "module.startup_failed", "error", err.Error())
		return err
	}

	modToken, err := randomHexPrefixed("syn_mod_", 24)
	if err != nil {
		return err
	}

	childEnv := ScrubChildEnv(os.Environ())
	childEnv = append(childEnv, mm.spec.ExtraEnv...)
	childEnv = append(childEnv, modulecontract.ModuleTokenEnvVar+"="+modToken)
	if HasVaultSubkeyRight(mm.spec.Name, mm.spec.AllowedRights) {
		sv, svErr := NewScopedVault(s.vault, mm.spec.Name, mm.spec.AllowedRights)
		if svErr == nil {
			if subkey, dkErr := sv.DeriveSubkey("default"); dkErr == nil {
				childEnv = append(childEnv, modulecontract.ModuleVaultSubkeyEnvVar+"="+hex.EncodeToString(subkey))
			}
		}
	}

	args := append([]string{}, mm.spec.Args...)
	if transport == modulecontract.TransportUnix {
		args = append(args, "--socket", endpoint)
	} else {
		args = append(args, "--listen", endpoint)
	}

	cmd := exec.Command(mm.spec.Command, args...)
	cmd.Env = childEnv
	cmd.Stdout = io.Discard
	cmd.Stderr = io.Discard

	mm.state.Status = StatusStarting
	mm.state.Transport = transport
	mm.state.Endpoint = endpoint
	mm.state.LastError = ""
	mm.state.UpdatedAt = s.cfg.Now()
	_ = s.store.UpsertModuleState(ctx, mm.state)

	if err := cmd.Start(); err != nil {
		mm.breaker.Trip()
		mm.state.Status = StatusFailed
		mm.state.CircuitState = string(CircuitOpen)
		mm.state.LastError = err.Error()
		mm.state.UpdatedAt = s.cfg.Now()
		s.persistAndAudit(ctx, mm.state, actor, "module.startup_failed", "error", fmt.Sprintf("Failed to spawn %s: %v", mm.spec.Name, err))
		return fmt.Errorf("spawn module %s: %w", mm.spec.Name, err)
	}

	doneCh := make(chan struct{})
	mm.cmd = cmd
	mm.procDone = doneCh
	mm.stopping = false
	mm.generation++
	gen := mm.generation

	go func() {
		_ = cmd.Wait()
		close(doneCh)
		s.onProcessExited(mm, gen)
	}()

	client, err := newModuleClient(transport, endpoint, modToken, s.cfg.RequestTimeout)
	if err != nil {
		s.terminateProcessLocked(mm)
		return err
	}

	manifest, health, hsErr := s.waitForHandshake(ctx, mm, client, doneCh)
	if hsErr != nil {
		s.terminateProcessLocked(mm)
		mm.breaker.Trip()
		mm.state.Status = StatusFailed
		if strings.Contains(hsErr.Error(), "deadline exceeded") || strings.Contains(hsErr.Error(), "timeout") {
			mm.state.Status = StatusCircuitOpen
		}
		mm.state.PID = 0
		mm.state.CircuitState = string(CircuitOpen)
		mm.state.LastError = hsErr.Error()
		mm.state.UpdatedAt = s.cfg.Now()
		s.persistAndAudit(ctx, mm.state, actor, "module.contract_violation", "error", fmt.Sprintf("Isolated module %s: %v", mm.spec.Name, hsErr))
		return hsErr
	}

	uiEntries := make([]store.ModuleUIEntry, 0, len(manifest.UIEntries))
	for _, ue := range manifest.UIEntries {
		uiEntries = append(uiEntries, store.ModuleUIEntry{
			ID:       ue.ID,
			Title:    ue.Title,
			Route:    ue.Route,
			Category: ue.Category,
		})
	}

	nowStr := s.cfg.Now().Format(time.RFC3339Nano)
	mm.client = client
	mm.grantedRights = append([]string{}, manifest.Rights...)
	mm.breaker.RecordSuccess()
	mm.state.Status = StatusHealthy
	if health.Status == "degraded" {
		mm.state.Status = StatusDegraded
	}
	mm.state.Version = manifest.Version
	mm.state.ContractVersion = manifest.ContractVersion
	mm.state.PID = cmd.Process.Pid
	mm.state.Rights = append([]string{}, manifest.Rights...)
	mm.state.UIEntries = uiEntries
	mm.state.CircuitState = string(CircuitClosed)
	mm.state.LastError = ""
	mm.state.LastHeartbeatAt = nowStr
	mm.state.StartedAt = nowStr
	mm.state.UpdatedAt = s.cfg.Now()

	action := "module.started"
	if isRestart {
		action = "module.restarted"
	}
	s.persistAndAudit(ctx, mm.state, actor, action, "ok", fmt.Sprintf("Module %s (%s) healthy over %s", mm.spec.Name, manifest.ContractVersion, transport))
	return nil
}

func (s *Supervisor) waitForHandshake(
	ctx context.Context,
	mm *managedModule,
	client *moduleClient,
	doneCh <-chan struct{},
) (modulecontract.Manifest, modulecontract.HealthResponse, error) {
	deadline := time.Now().Add(s.cfg.StartupTimeout)
	var lastErr error

	for time.Now().Before(deadline) {
		select {
		case <-ctx.Done():
			return modulecontract.Manifest{}, modulecontract.HealthResponse{}, ctx.Err()
		case <-doneCh:
			if lastErr != nil {
				return modulecontract.Manifest{}, modulecontract.HealthResponse{}, fmt.Errorf("process exited during handshake: %w", lastErr)
			}
			return modulecontract.Manifest{}, modulecontract.HealthResponse{}, fmt.Errorf("module %s exited prematurely before handshake", mm.spec.Name)
		default:
		}

		manifest, mErr := client.FetchManifest(ctx)
		if mErr != nil {
			lastErr = mErr
			time.Sleep(20 * time.Millisecond)
			continue
		}
		if err := modulecontract.ValidateManifest(manifest, mm.spec.Name, s.cfg.CoreContractMajor); err != nil {
			return modulecontract.Manifest{}, modulecontract.HealthResponse{}, err
		}
		if err := modulecontract.ValidateGrantedRights(mm.spec.Name, manifest.Rights, mm.spec.AllowedRights); err != nil {
			return modulecontract.Manifest{}, modulecontract.HealthResponse{}, err
		}

		health, hErr := client.FetchHealth(ctx)
		if hErr != nil {
			lastErr = fmt.Errorf("healthz probe failed: %w", hErr)
			time.Sleep(20 * time.Millisecond)
			continue
		}
		if health.Status != "ok" && health.Status != "degraded" {
			return modulecontract.Manifest{}, modulecontract.HealthResponse{}, fmt.Errorf("invalid healthz status %q", health.Status)
		}
		if health.Name != manifest.Name || health.ContractVersion != manifest.ContractVersion {
			return modulecontract.Manifest{}, modulecontract.HealthResponse{}, fmt.Errorf("healthz metadata mismatch for %s", mm.spec.Name)
		}
		return manifest, health, nil
	}
	if lastErr == nil {
		lastErr = context.DeadlineExceeded
	}
	return modulecontract.Manifest{}, modulecontract.HealthResponse{}, fmt.Errorf("startup handshake timeout for %s: %w", mm.spec.Name, lastErr)
}

func (s *Supervisor) allocateEndpoint(spec ModuleSpec) (string, string, error) {
	if !spec.PreferHTTP {
		sockPath := filepath.Join(s.socketDir, spec.Name+".sock")
		if len(sockPath) <= maxSafeUnixSocketPathLen && canBindUnixSocket(sockPath) {
			return modulecontract.TransportUnix, sockPath, nil
		}
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", "", fmt.Errorf("allocate loopback fallback port: %w", err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	return modulecontract.TransportHTTP, addr, nil
}

func canBindUnixSocket(sockPath string) bool {
	if err := os.MkdirAll(filepath.Dir(sockPath), 0o700); err != nil {
		return false
	}
	_ = os.Remove(sockPath)
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		return false
	}
	_ = ln.Close()
	_ = os.Remove(sockPath)
	return true
}

func (s *Supervisor) terminateProcessLocked(mm *managedModule) {
	mm.stopping = true
	cmd := mm.cmd
	doneCh := mm.procDone
	sockEndpoint := ""
	if mm.state.Transport == modulecontract.TransportUnix {
		sockEndpoint = mm.state.Endpoint
	}
	mm.cmd = nil
	mm.client = nil
	mm.procDone = nil

	if cmd != nil && cmd.Process != nil && doneCh != nil {
		_ = cmd.Process.Signal(syscall.SIGTERM)
		select {
		case <-doneCh:
		case <-time.After(s.cfg.ShutdownTimeout):
			_ = cmd.Process.Kill()
			<-doneCh
		}
	}
	if sockEndpoint != "" {
		_ = os.Remove(sockEndpoint)
	}
}

func (s *Supervisor) onProcessExited(mm *managedModule, gen uint64) {
	s.mu.RLock()
	closed := s.closed
	s.mu.RUnlock()
	if closed {
		return
	}

	mm.mu.Lock()
	if mm.stopping || mm.generation != gen || !mm.state.Enabled {
		mm.mu.Unlock()
		return
	}
	mm.cmd = nil
	mm.client = nil
	mm.procDone = nil
	mm.state.PID = 0
	mm.state.RestartCount++
	attempt := mm.state.RestartCount
	mm.breaker.RecordFailure()

	if attempt > s.cfg.MaxRestarts {
		mm.breaker.Trip()
		mm.state.Status = StatusCircuitOpen
		mm.state.CircuitState = string(CircuitOpen)
		mm.state.LastError = fmt.Sprintf("quarantined after %d unexpected crashes", attempt)
		mm.state.UpdatedAt = s.cfg.Now()
		snap := mm.state
		mm.mu.Unlock()
		s.persistAndAudit(context.Background(), snap, "supervisor", "module.quarantined", "error", snap.LastError)
		return
	}

	backoff := ComputeBackoff(attempt, s.cfg.RestartBaseBackoff, s.cfg.RestartMaxBackoff)
	mm.state.Status = StatusDegraded
	mm.state.CircuitState = string(mm.breaker.State())
	mm.state.LastError = fmt.Sprintf("process exited unexpectedly; restarting in %s (attempt %d/%d)", backoff, attempt, s.cfg.MaxRestarts)
	mm.state.UpdatedAt = s.cfg.Now()
	bCtx, cancel := context.WithCancel(context.Background())
	mm.cancelBackoff = cancel
	snap := mm.state
	mm.mu.Unlock()

	s.persistAndAudit(context.Background(), snap, "supervisor", "module.crashed", "degraded", snap.LastError)

	timer := time.NewTimer(backoff)
	defer timer.Stop()
	select {
	case <-bCtx.Done():
		return
	case <-timer.C:
	}

	s.mu.RLock()
	closed = s.closed
	s.mu.RUnlock()
	if closed {
		return
	}

	mm.mu.Lock()
	defer mm.mu.Unlock()
	if mm.generation != gen || !mm.state.Enabled {
		return
	}
	mm.cancelBackoff = nil
	_ = s.spawnAndHandshakeLocked(context.Background(), mm, "supervisor", true)
}

func (s *Supervisor) persistAndAudit(ctx context.Context, state store.ModuleStateRecord, actor, action, status, summary string) {
	_ = s.store.UpsertModuleState(ctx, state)
	if strings.TrimSpace(actor) == "" {
		actor = "supervisor"
	}
	_, _ = s.audit.Append(ctx, audit.EntryInput{
		Actor:   actor,
		Action:  action,
		Target:  "modules/" + state.Name,
		Status:  status,
		Summary: summary,
		Details: map[string]any{
			"module":        state.Name,
			"module_status": state.Status,
			"circuit_state": state.CircuitState,
			"transport":     state.Transport,
			"restart_count": state.RestartCount,
		},
	})
}

func randomHexPrefixed(prefix string, numBytes int) (string, error) {
	buf := make([]byte, numBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return prefix + hex.EncodeToString(buf), nil
}
