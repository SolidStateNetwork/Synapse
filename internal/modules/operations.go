package modules

import (
	"context"
	"fmt"
	"os"
	"sort"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/modulecontract"
)

func (s *Supervisor) runHealthLoop(ctx context.Context, interval time.Duration) {
	defer s.healthWG.Done()
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.CheckHealthAll(ctx)
		}
	}
}

// CheckHealthAll probes /healthz across all active supervised modules.
func (s *Supervisor) CheckHealthAll(ctx context.Context) {
	s.mu.RLock()
	names := make([]string, 0, len(s.modules))
	for name := range s.modules {
		names = append(names, name)
	}
	s.mu.RUnlock()
	sort.Strings(names)
	for _, name := range names {
		_ = s.CheckHealth(ctx, name)
	}
}

// CheckHealth probes /healthz on a single module, enforcing timeouts, circuit-breaker transitions,
// SQLite state updates, and audit records when health degrades, trips open, or recovers.
func (s *Supervisor) CheckHealth(ctx context.Context, name string) error {
	mm, err := s.lookup(name)
	if err != nil {
		return err
	}

	mm.mu.Lock()
	if !mm.state.Enabled || mm.client == nil || mm.cmd == nil {
		mm.mu.Unlock()
		return ErrModuleNotRunning
	}
	if _, allowErr := mm.breaker.Allow(); allowErr != nil {
		mm.state.CircuitState = string(CircuitOpen)
		mm.mu.Unlock()
		return allowErr
	}
	client := mm.client
	prevStatus := mm.state.Status
	mm.mu.Unlock()

	health, hErr := client.FetchHealth(ctx)

	mm.mu.Lock()
	defer mm.mu.Unlock()
	if mm.client != client {
		return nil
	}

	if hErr != nil || (health.Status != "ok" && health.Status != "degraded") {
		errMsg := "invalid healthz response"
		if hErr != nil {
			errMsg = hErr.Error()
		}
		cState, tripped := mm.breaker.RecordFailure()
		mm.state.CircuitState = string(cState)
		mm.state.LastError = errMsg
		mm.state.UpdatedAt = s.cfg.Now()
		if cState == CircuitOpen {
			mm.state.Status = StatusCircuitOpen
			if tripped {
				s.persistAndAudit(ctx, mm.state, "supervisor", "module.circuit_open", "error",
					fmt.Sprintf("Circuit breaker opened for module %s: %s", mm.spec.Name, errMsg))
			} else {
				_ = s.store.UpsertModuleState(ctx, mm.state)
			}
		} else {
			mm.state.Status = StatusDegraded
			_ = s.store.UpsertModuleState(ctx, mm.state)
		}
		if hErr != nil {
			return hErr
		}
		return fmt.Errorf("module %s reported invalid health status %q", mm.spec.Name, health.Status)
	}

	mm.breaker.RecordSuccess()
	newStatus := StatusHealthy
	if health.Status == "degraded" {
		newStatus = StatusDegraded
	}
	nowStr := s.cfg.Now().Format(time.RFC3339Nano)
	mm.state.Status = newStatus
	mm.state.CircuitState = string(CircuitClosed)
	mm.state.LastError = ""
	mm.state.LastHeartbeatAt = nowStr
	mm.state.UpdatedAt = s.cfg.Now()

	if prevStatus == StatusCircuitOpen || prevStatus == StatusDegraded && newStatus == StatusHealthy {
		s.persistAndAudit(ctx, mm.state, "supervisor", "module.recovered", "ok",
			fmt.Sprintf("Module %s recovered to %s", mm.spec.Name, newStatus))
	} else {
		_ = s.store.UpsertModuleState(ctx, mm.state)
	}
	return nil
}

// DeliverEvent pushes a durable outbox EventEnvelope to a running module holding events:consume,
// guarded by per-request timeouts and the module's circuit breaker.
func (s *Supervisor) DeliverEvent(ctx context.Context, name string, env modulecontract.EventEnvelope) (modulecontract.EventAckResponse, error) {
	mm, err := s.lookup(name)
	if err != nil {
		return modulecontract.EventAckResponse{}, err
	}

	mm.mu.Lock()
	if !mm.state.Enabled || mm.client == nil || mm.cmd == nil {
		mm.mu.Unlock()
		return modulecontract.EventAckResponse{}, ErrModuleNotRunning
	}
	hasConsume := false
	for _, r := range mm.grantedRights {
		if r == modulecontract.RightEventsConsume {
			hasConsume = true
			break
		}
	}
	if !hasConsume {
		mm.mu.Unlock()
		return modulecontract.EventAckResponse{}, fmt.Errorf("%w: module %q lacks %s", ErrPermissionDenied, mm.spec.Name, modulecontract.RightEventsConsume)
	}
	if _, allowErr := mm.breaker.Allow(); allowErr != nil {
		mm.mu.Unlock()
		return modulecontract.EventAckResponse{}, allowErr
	}
	client := mm.client
	mm.mu.Unlock()

	ack, dErr := client.DeliverEvent(ctx, env)

	mm.mu.Lock()
	if mm.client == client {
		if dErr != nil {
			cState, tripped := mm.breaker.RecordFailure()
			mm.state.CircuitState = string(cState)
			mm.state.LastError = dErr.Error()
			mm.state.UpdatedAt = s.cfg.Now()
			if cState == CircuitOpen {
				mm.state.Status = StatusCircuitOpen
				if tripped {
					s.persistAndAudit(ctx, mm.state, "supervisor", "module.circuit_open", "error",
						fmt.Sprintf("Circuit breaker opened for %s on event delivery failure: %v", mm.spec.Name, dErr))
				}
			} else {
				mm.state.Status = StatusDegraded
				_ = s.store.UpsertModuleState(ctx, mm.state)
			}
		} else {
			mm.breaker.RecordSuccess()
			mm.state.CircuitState = string(CircuitClosed)
		}
	}
	mm.mu.Unlock()

	if dErr != nil {
		return modulecontract.EventAckResponse{}, dErr
	}
	if !ack.OK || !ack.Acked {
		return ack, fmt.Errorf("module %s rejected event %d", name, env.EventID)
	}
	return ack, nil
}

// CallJSON invokes a module's /v1/... JSON endpoint through its timeout- and circuit-breaker-guarded client.
func (s *Supervisor) CallJSON(ctx context.Context, name, method, path string, reqBody, dst any) error {
	return s.CallJSONWithTimeout(ctx, name, method, path, reqBody, dst, 0)
}

// CallJSONWithTimeout behaves exactly like CallJSON (same circuit-breaker semantics) but overrides the
// per-request timeout for long-running module RPCs such as batched probes. timeout <= 0 uses the
// supervisor default RequestTimeout, which keeps /healthz and event delivery budgets unchanged.
func (s *Supervisor) CallJSONWithTimeout(ctx context.Context, name, method, path string, reqBody, dst any, timeout time.Duration) error {
	mm, err := s.lookup(name)
	if err != nil {
		return err
	}
	mm.mu.Lock()
	if !mm.state.Enabled || mm.client == nil || mm.cmd == nil {
		mm.mu.Unlock()
		return ErrModuleNotRunning
	}
	if _, allowErr := mm.breaker.Allow(); allowErr != nil {
		mm.mu.Unlock()
		return allowErr
	}
	client := mm.client
	mm.mu.Unlock()

	callErr := client.doJSONTimeout(ctx, timeout, method, path, "", reqBody, dst)

	mm.mu.Lock()
	if mm.client == client {
		if callErr != nil {
			cState, tripped := mm.breaker.RecordFailure()
			mm.state.CircuitState = string(cState)
			mm.state.LastError = callErr.Error()
			mm.state.UpdatedAt = s.cfg.Now()
			if cState == CircuitOpen {
				mm.state.Status = StatusCircuitOpen
				if tripped {
					s.persistAndAudit(ctx, mm.state, "supervisor", "module.circuit_open", "error",
						fmt.Sprintf("Circuit breaker opened for %s on RPC failure: %v", mm.spec.Name, callErr))
				}
			}
		} else {
			mm.breaker.RecordSuccess()
			mm.state.CircuitState = string(CircuitClosed)
		}
	}
	mm.mu.Unlock()
	return callErr
}

// Shutdown gracefully stops the background health loop and terminates all supervised child processes.
func (s *Supervisor) Shutdown(ctx context.Context) error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	stopHealth := s.stopHealth
	mods := make([]*managedModule, 0, len(s.modules))
	for _, mm := range s.modules {
		mods = append(mods, mm)
	}
	s.mu.Unlock()

	if stopHealth != nil {
		stopHealth()
		s.healthWG.Wait()
	}

	for _, mm := range mods {
		mm.mu.Lock()
		if mm.cancelBackoff != nil {
			mm.cancelBackoff()
			mm.cancelBackoff = nil
		}
		wasRunning := mm.cmd != nil
		s.terminateProcessLocked(mm)
		mm.state.Status = StatusStopped
		mm.state.PID = 0
		mm.state.Endpoint = ""
		mm.state.UpdatedAt = s.cfg.Now()
		if wasRunning {
			s.persistAndAudit(ctx, mm.state, "supervisor", "module.shutdown", "ok", fmt.Sprintf("Gracefully shut down module %s", mm.spec.Name))
		} else {
			_ = s.store.UpsertModuleState(ctx, mm.state)
		}
		mm.mu.Unlock()
	}

	if s.tempSocketDir && s.socketDir != "" {
		_ = os.RemoveAll(s.socketDir)
	}
	return nil
}
