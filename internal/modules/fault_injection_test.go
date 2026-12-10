package modules

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/modulecontract"
	"github.com/SolidStateNetwork/Synapse/modules/echo"
)

// TestGateG17FaultIsolationBrokenManifestHangingHealthAndCrashBackoff exercises Gate G17:
// 1. Bad manifest / unauthorized rights modules are detected, terminated, and isolated immediately.
// 2. A hanging /healthz module times out and trips its Circuit Breaker open without affecting Core or echo.
// 3. After cooldown + recovery, the half-open probe closes the Circuit Breaker cleanly.
// 4. An unexpectedly crashing module restarts with bounded exponential backoff and quarantines after MaxRestarts.
func TestGateG17FaultIsolationBrokenManifestHangingHealthAndCrashBackoff(t *testing.T) {
	ctx := context.Background()

	var clockMu sync.Mutex
	now := time.Now().UTC()
	nowFn := func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return now
	}
	advanceClock := func(d time.Duration) {
		clockMu.Lock()
		now = now.Add(d)
		clockMu.Unlock()
	}

	sup, _, v, aud := newSupervisorTestEnv(t, Config{
		RequestTimeout:     160 * time.Millisecond,
		StartupTimeout:     2 * time.Second,
		ShutdownTimeout:    400 * time.Millisecond,
		BreakerThreshold:   2,
		BreakerCooldown:    2 * time.Second,
		RestartBaseBackoff: 25 * time.Millisecond,
		RestartMaxBackoff:  60 * time.Millisecond,
		MaxRestarts:        2,
		Now:                nowFn,
	})

	// Register healthy reference echo alongside intentionally broken test modules.
	_ = sup.Register(ctx, helperChildSpec("echo", "echo", echo.DefaultRights(), true, false))
	_ = sup.Register(ctx, helperChildSpec("badmanifest", "bad_contract", nil, true, false))
	_ = sup.Register(ctx, helperChildSpec("badrights", "bad_rights", []string{modulecontract.RightEventsConsume}, false, false))
	_ = sup.Register(ctx, helperChildSpec("earlyexit", "exit_immediately", nil, false, true))
	_ = sup.Register(ctx, helperChildSpec("degradedmod", "degraded_health", []string{modulecontract.RightEventsConsume}, false, true))
	_ = sup.Register(ctx, helperChildSpec("hanger", "normal", []string{modulecontract.RightEventsConsume}, true, true))
	_ = sup.Register(ctx, helperChildSpec("crasher", "normal", []string{modulecontract.RightEventsConsume}, false, true))

	// Invalid command binary fails spawn cleanly and isolates module.
	_ = sup.Register(ctx, ModuleSpec{Name: "nobinary", Command: "/nonexistent/synapse-missing-bin", AutoStart: false})
	if err := sup.StartModule(ctx, "admin", "nobinary"); err == nil {
		t.Fatal("expected missing binary to fail StartModule")
	}

	// Premature child exit during handshake is isolated cleanly.
	if err := sup.StartModule(ctx, "admin", "earlyexit"); err == nil {
		t.Fatal("expected premature exit child to fail handshake")
	}

	// Degraded health status is recorded accurately as StatusDegraded.
	if err := sup.StartModule(ctx, "admin", "degradedmod"); err != nil {
		t.Fatalf("expected degraded module to start, got %v", err)
	}
	if degSnap, _ := sup.GetModule(ctx, "degradedmod"); degSnap.Status != StatusDegraded {
		t.Fatalf("expected StatusDegraded, got %+v", degSnap)
	}

	// StartAll encounters badmanifest's contract error, isolates it, and still starts echo and hanger!
	if err := sup.StartAll(ctx); err == nil {
		t.Fatal("expected StartAll to report badmanifest error while keeping sibling modules healthy")
	}

	badSnap, err := sup.GetModule(ctx, "badmanifest")
	if err != nil {
		t.Fatal(err)
	}
	if badSnap.Status != StatusFailed || badSnap.CircuitState != string(CircuitOpen) || badSnap.PID != 0 {
		t.Fatalf("expected badmanifest isolated in failed/open state, got %+v", badSnap)
	}

	// Attempting to start badrights (requests cross-module vault:subkey:panic) must fail Section 8 check.
	if err := sup.StartModule(ctx, "user:admin", "badrights"); !errors.Is(err, modulecontract.ErrUnauthorizedRight) {
		t.Fatalf("expected ErrUnauthorizedRight for badrights, got %v", err)
	}

	// Meanwhile, reference module echo is 100% healthy!
	echoSnap, err := sup.GetModule(ctx, "echo")
	if err != nil || echoSnap.Status != StatusHealthy {
		t.Fatalf("expected echo completely unaffected and healthy, got %+v (%v)", echoSnap, err)
	}
	allList := sup.ListModules(ctx)
	if len(allList) < 6 {
		t.Fatalf("expected >= 6 registered modules in ListModules, got %d", len(allList))
	}

	// Arm the hanging health check on "hanger" and trigger 2 consecutive health timeouts -> CircuitOpen!
	if err := sup.CallJSON(ctx, "hanger", http.MethodPost, "v1/arm-hang", map[string]any{}, nil); err != nil {
		t.Fatalf("arm-hang failed: %v", err)
	}

	if err := sup.CheckHealth(ctx, "hanger"); err == nil {
		t.Fatal("expected first hanging healthz check to time out")
	}
	midSnap, _ := sup.GetModule(ctx, "hanger")
	if midSnap.Status != StatusDegraded || midSnap.CircuitState != string(CircuitClosed) {
		t.Fatalf("expected degraded/closed after 1st timeout, got %+v", midSnap)
	}

	// DeliverEvent failing on non-existent /v1/events on hanger trips 2nd failure -> CircuitOpen!
	if _, err := sup.DeliverEvent(ctx, "hanger", modulecontract.EventEnvelope{
		EventID: 1, Topic: "t", IdempotencyKey: "k1", Payload: json.RawMessage(`{}`),
	}); err == nil {
		t.Fatal("expected DeliverEvent 404 on hanger to record failure and open breaker")
	}
	openSnap, _ := sup.GetModule(ctx, "hanger")
	if openSnap.Status != StatusCircuitOpen || openSnap.CircuitState != string(CircuitOpen) {
		t.Fatalf("expected circuit_open/open after reaching threshold=2, got %+v", openSnap)
	}

	// While circuit is open, calls to hanger fail fast (< 40ms) with ErrCircuitOpen without blocking Core!
	startFast := time.Now()
	if err := sup.CheckHealth(ctx, "hanger"); !errors.Is(err, ErrCircuitOpen) {
		t.Fatalf("expected fast-fail ErrCircuitOpen, got %v", err)
	}
	if _, err := sup.DeliverEvent(ctx, "hanger", modulecontract.EventEnvelope{EventID: 2, Topic: "t", IdempotencyKey: "k2"}); !errors.Is(err, ErrCircuitOpen) {
		t.Fatalf("expected fast-fail ErrCircuitOpen on DeliverEvent, got %v", err)
	}
	if err := sup.CallJSON(ctx, "hanger", http.MethodGet, "/healthz", nil, nil); !errors.Is(err, ErrCircuitOpen) {
		t.Fatalf("expected fast-fail ErrCircuitOpen on CallJSON, got %v", err)
	}
	if elapsed := time.Since(startFast); elapsed > 50*time.Millisecond {
		t.Fatalf("circuit breaker did not fail fast: took %s", elapsed)
	}

	// CheckHealthAll probes all modules without panicking or disrupting echo.
	sup.CheckHealthAll(ctx)
	if err := sup.CheckHealth(ctx, "echo"); err != nil {
		t.Fatalf("sibling module echo was disrupted by hanger: %v", err)
	}

	// Advance clock past cooldown -> HalfOpen probe fails if still hanging, re-opening breaker.
	advanceClock(3 * time.Second)
	if st, _ := sup.GetModule(ctx, "hanger"); st.CircuitState != string(CircuitHalfOpen) {
		t.Fatalf("expected half_open state after cooldown, got %+v", st)
	}
	if err := sup.CheckHealth(ctx, "hanger"); err == nil {
		t.Fatal("expected half-open probe on still-hanging module to fail")
	}

	// Advance clock again, disarm hang via CallJSON (succeeds in HalfOpen and closes breaker!), then CheckHealth recovers!
	advanceClock(3 * time.Second)
	if err := sup.CallJSON(ctx, "hanger", http.MethodPost, "/v1/disarm-hang", map[string]any{}, nil); err != nil {
		t.Fatalf("disarm-hang in half-open failed: %v", err)
	}
	if err := sup.CheckHealth(ctx, "hanger"); err != nil {
		t.Fatalf("CheckHealth after disarm failed: %v", err)
	}
	recSnap, _ := sup.GetModule(ctx, "hanger")
	if recSnap.Status != StatusHealthy || recSnap.CircuitState != string(CircuitClosed) {
		t.Fatalf("expected healthy/closed after recovery, got %+v", recSnap)
	}

	// Test crash recovery with exponential backoff and quarantine after MaxRestarts=2.
	if err := sup.StartModule(ctx, "user:admin", "crasher"); err != nil {
		t.Fatalf("StartModule crasher: %v", err)
	}
	for i := 1; i <= 3; i++ {
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			snap, _ := sup.GetModule(ctx, "crasher")
			if snap.Status == StatusHealthy {
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		_ = sup.CallJSON(ctx, "crasher", http.MethodPost, "/v1/crash-now", map[string]any{}, nil)
		if i <= 2 {
			deadline = time.Now().Add(3 * time.Second)
			for time.Now().Before(deadline) {
				snap, _ := sup.GetModule(ctx, "crasher")
				if snap.Status == StatusHealthy && snap.RestartCount >= i {
					break
				}
				time.Sleep(20 * time.Millisecond)
			}
		}
	}

	// After 3rd crash (> MaxRestarts=2), crasher must enter circuit_open quarantine.
	deadline := time.Now().Add(3 * time.Second)
	var finalCrashSnap string
	for time.Now().Before(deadline) {
		snap, _ := sup.GetModule(ctx, "crasher")
		finalCrashSnap = snap.Status
		if snap.Status == StatusCircuitOpen && snap.RestartCount > 2 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if finalCrashSnap != StatusCircuitOpen {
		t.Fatalf("expected crasher quarantined in circuit_open after exceeding MaxRestarts, got %s", finalCrashSnap)
	}

	// Verify unknown/stopped module and ScopedVault/CircuitBreaker edge cases.
	if _, err := NewScopedVault(nil, "", nil); err == nil {
		t.Fatal("expected error for nil vault in NewScopedVault")
	}
	_ = v
	if err := sup.CheckHealth(ctx, "earlyexit"); !errors.Is(err, ErrModuleNotRunning) {
		t.Fatalf("expected ErrModuleNotRunning on stopped module CheckHealth, got %v", err)
	}
	if err := sup.CallJSON(ctx, "earlyexit", http.MethodGet, "/healthz", nil, nil); !errors.Is(err, ErrModuleNotRunning) {
		t.Fatalf("expected ErrModuleNotRunning on stopped module CallJSON, got %v", err)
	}
	for _, err := range []error{
		sup.StartModule(ctx, "admin", "unknown"),
		sup.StopModule(ctx, "admin", "unknown"),
		sup.RestartModule(ctx, "admin", "unknown"),
		sup.CheckHealth(ctx, "unknown"),
		sup.CallJSON(ctx, "unknown", http.MethodGet, "/healthz", nil, nil),
	} {
		if !errors.Is(err, ErrModuleNotFound) {
			t.Fatalf("expected ErrModuleNotFound, got %v", err)
		}
	}
	if _, err := sup.GetModule(ctx, "unknown"); !errors.Is(err, ErrModuleNotFound) {
		t.Fatalf("expected ErrModuleNotFound on GetModule, got %v", err)
	}
	if _, err := sup.ScopedVaultFor("unknown"); !errors.Is(err, ErrModuleNotFound) {
		t.Fatalf("expected ErrModuleNotFound on ScopedVaultFor, got %v", err)
	}
	if _, err := sup.DeliverEvent(ctx, "unknown", modulecontract.EventEnvelope{}); !errors.Is(err, ErrModuleNotFound) {
		t.Fatalf("expected ErrModuleNotFound on DeliverEvent, got %v", err)
	}

	if ComputeBackoff(0, 0, 0) != 100*time.Millisecond {
		t.Fatal("unexpected default backoff")
	}
	if ComputeBackoff(10, 50*time.Millisecond, 200*time.Millisecond) != 200*time.Millisecond {
		t.Fatal("expected backoff cap at 200ms")
	}
	cb := NewCircuitBreaker(1, time.Second, nowFn)
	cb.Trip()
	advanceClock(2 * time.Second)
	if st, err := cb.Allow(); err != nil || st != CircuitHalfOpen {
		t.Fatalf("expected HalfOpen probe allowed, got %s (%v)", st, err)
	}
	if _, err := cb.Allow(); !errors.Is(err, ErrCircuitOpen) {
		t.Fatal("expected concurrent second HalfOpen probe to be rejected")
	}

	// Shutdown is idempotent and blocks new registrations once closed.
	if err := sup.Shutdown(ctx); err != nil {
		t.Fatalf("Shutdown failed: %v", err)
	}
	if err := sup.Shutdown(ctx); err != nil {
		t.Fatalf("second Shutdown failed: %v", err)
	}
	if err := sup.Register(ctx, helperChildSpec("late", "echo", nil, false, false)); err == nil {
		t.Fatal("expected Register after Shutdown to fail")
	}

	rep, err := aud.Verify(ctx)
	if err != nil || !rep.Valid {
		t.Fatalf("audit chain broken after fault injection: %+v (%v)", rep, err)
	}
}
