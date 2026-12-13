package modules

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/modulecontract"
)

// TestCallJSONWithTimeoutOverridesDeadlineWithoutChangingBreakerSemantics verifies that long-running module
// RPCs can carry a larger per-call timeout while the default RequestTimeout (used by /healthz, events, and
// CallJSON) stays unchanged, and that failures under either variant feed the same circuit breaker.
func TestCallJSONWithTimeoutOverridesDeadlineWithoutChangingBreakerSemantics(t *testing.T) {
	ctx := context.Background()
	sup, _, _, aud := newSupervisorTestEnv(t, Config{
		RequestTimeout:   150 * time.Millisecond,
		StartupTimeout:   3 * time.Second,
		BreakerThreshold: 2,
		BreakerCooldown:  time.Hour,
	})
	if err := sup.Register(ctx, helperChildSpec("slowmod", "normal", []string{modulecontract.RightEventsConsume}, true, false)); err != nil {
		t.Fatalf("register: %v", err)
	}
	if err := sup.Register(ctx, helperChildSpec("slowhttp", "normal", []string{modulecontract.RightEventsConsume}, true, true)); err != nil {
		t.Fatalf("register http: %v", err)
	}
	if err := sup.StartAll(ctx); err != nil {
		t.Fatalf("StartAll: %v", err)
	}

	for _, name := range []string{"slowmod", "slowhttp"} {
		var out struct {
			OK    bool   `json:"ok"`
			Slept string `json:"slept"`
		}
		// Default budget (150 ms) is too small for a 400 ms RPC ...
		if err := sup.CallJSON(ctx, name, http.MethodGet, "/v1/slow?d=400ms", nil, &out); err == nil {
			t.Fatalf("%s: expected default CallJSON timeout for slow RPC", name)
		}
		// ... while the override carries both the context deadline and the http.Client timeout.
		if err := sup.CallJSONWithTimeout(ctx, name, http.MethodGet, "/v1/slow?d=400ms", nil, &out, 3*time.Second); err != nil || !out.OK {
			t.Fatalf("%s: expected CallJSONWithTimeout success, got %+v (%v)", name, out, err)
		}
		// Success closes the breaker again; a zero override falls back to the default budget.
		if err := sup.CallJSONWithTimeout(ctx, name, http.MethodGet, "/v1/slow?d=1ms", nil, &out, 0); err != nil {
			t.Fatalf("%s: expected fast call with default budget, got %v", name, err)
		}
		if snap, _ := sup.GetModule(ctx, name); snap.CircuitState != string(CircuitClosed) {
			t.Fatalf("%s: expected closed breaker after success, got %+v", name, snap)
		}
		// /healthz keeps its default timeout budget.
		if err := sup.CheckHealth(ctx, name); err != nil {
			t.Fatalf("%s: CheckHealth: %v", name, err)
		}
	}

	// Two override timeouts trip the shared breaker; subsequent calls fail fast for both variants.
	for i := 0; i < 2; i++ {
		if err := sup.CallJSONWithTimeout(ctx, "slowmod", http.MethodGet, "/v1/slow?d=2s", nil, nil, 120*time.Millisecond); err == nil {
			t.Fatal("expected override timeout failure")
		}
	}
	snap, _ := sup.GetModule(ctx, "slowmod")
	if snap.Status != StatusCircuitOpen || snap.CircuitState != string(CircuitOpen) {
		t.Fatalf("expected circuit_open after threshold, got %+v", snap)
	}
	start := time.Now()
	if err := sup.CallJSONWithTimeout(ctx, "slowmod", http.MethodGet, "/v1/slow?d=1ms", nil, nil, 5*time.Second); !errors.Is(err, ErrCircuitOpen) {
		t.Fatalf("expected ErrCircuitOpen, got %v", err)
	}
	if err := sup.CallJSON(ctx, "slowmod", http.MethodGet, "/v1/slow?d=1ms", nil, nil); !errors.Is(err, ErrCircuitOpen) {
		t.Fatalf("expected ErrCircuitOpen on CallJSON, got %v", err)
	}
	if elapsed := time.Since(start); elapsed > 100*time.Millisecond {
		t.Fatalf("open breaker did not fail fast: %s", elapsed)
	}

	if err := sup.CallJSONWithTimeout(ctx, "unknown", http.MethodGet, "/v1/slow", nil, nil, time.Second); !errors.Is(err, ErrModuleNotFound) {
		t.Fatalf("expected ErrModuleNotFound, got %v", err)
	}
	if err := sup.StopModule(ctx, "user:admin", "slowhttp"); err != nil {
		t.Fatal(err)
	}
	if err := sup.CallJSONWithTimeout(ctx, "slowhttp", http.MethodGet, "/v1/slow", nil, nil, time.Second); !errors.Is(err, ErrModuleNotRunning) {
		t.Fatalf("expected ErrModuleNotRunning, got %v", err)
	}
	if rep, err := aud.Verify(ctx); err != nil || !rep.Valid {
		t.Fatalf("audit chain invalid: %+v (%v)", rep, err)
	}
}
