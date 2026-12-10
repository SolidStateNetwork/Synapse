package modules

import (
	"errors"
	"sync"
	"time"
)

// CircuitState models the three states of a per-module fault-containment breaker.
type CircuitState string

const (
	// CircuitClosed allows normal supervisor-to-module calls.
	CircuitClosed CircuitState = "closed"
	// CircuitOpen fast-fails calls after repeated timeouts/errors until cooldown expires.
	CircuitOpen CircuitState = "open"
	// CircuitHalfOpen permits a single trial health/RPC probe after cooldown.
	CircuitHalfOpen CircuitState = "half_open"
)

// ErrCircuitOpen is returned immediately when a module's circuit breaker is open.
var ErrCircuitOpen = errors.New("modules: circuit breaker is open")

// CircuitBreaker isolates a failing or hanging module so Core never blocks or crashes (module.v1 Section 7).
type CircuitBreaker struct {
	mu               sync.Mutex
	state            CircuitState
	failures         int
	failureThreshold int
	cooldown         time.Duration
	openedAt         time.Time
	halfOpenInFlight bool
	now              func() time.Time
}

// NewCircuitBreaker constructs a CircuitBreaker with sensible defaults.
func NewCircuitBreaker(failureThreshold int, cooldown time.Duration, now func() time.Time) *CircuitBreaker {
	if failureThreshold <= 0 {
		failureThreshold = 3
	}
	if cooldown <= 0 {
		cooldown = 10 * time.Second
	}
	if now == nil {
		now = func() time.Time { return time.Now().UTC() }
	}
	return &CircuitBreaker{
		state:            CircuitClosed,
		failureThreshold: failureThreshold,
		cooldown:         cooldown,
		now:              now,
	}
}

// State inspects the effective breaker state (promoting expired Open to HalfOpen read-only).
func (cb *CircuitBreaker) State() CircuitState {
	cb.mu.Lock()
	defer cb.mu.Unlock()
	if cb.state == CircuitOpen && !cb.now().Before(cb.openedAt.Add(cb.cooldown)) {
		return CircuitHalfOpen
	}
	return cb.state
}

// Allow checks whether an outbound module call may proceed.
func (cb *CircuitBreaker) Allow() (CircuitState, error) {
	cb.mu.Lock()
	defer cb.mu.Unlock()

	switch cb.state {
	case CircuitClosed:
		return CircuitClosed, nil
	case CircuitOpen:
		if cb.now().Before(cb.openedAt.Add(cb.cooldown)) {
			return CircuitOpen, ErrCircuitOpen
		}
		cb.state = CircuitHalfOpen
		cb.halfOpenInFlight = true
		return CircuitHalfOpen, nil
	case CircuitHalfOpen:
		if cb.halfOpenInFlight {
			return CircuitHalfOpen, ErrCircuitOpen
		}
		cb.halfOpenInFlight = true
		return CircuitHalfOpen, nil
	default:
		return CircuitClosed, nil
	}
}

// RecordSuccess resets failure counters and closes the breaker.
func (cb *CircuitBreaker) RecordSuccess() CircuitState {
	cb.mu.Lock()
	defer cb.mu.Unlock()
	cb.failures = 0
	cb.halfOpenInFlight = false
	cb.state = CircuitClosed
	return cb.state
}

// RecordFailure records a failed or timed-out call and reports whether the breaker transitioned to Open.
func (cb *CircuitBreaker) RecordFailure() (CircuitState, bool) {
	cb.mu.Lock()
	defer cb.mu.Unlock()
	cb.failures++
	wasOpen := cb.state == CircuitOpen
	cb.halfOpenInFlight = false
	if cb.state == CircuitHalfOpen || cb.failures >= cb.failureThreshold {
		cb.state = CircuitOpen
		cb.openedAt = cb.now()
		return CircuitOpen, !wasOpen
	}
	return cb.state, false
}

// Trip immediately opens the circuit breaker (for contract violations or crash quarantine).
func (cb *CircuitBreaker) Trip() {
	cb.mu.Lock()
	defer cb.mu.Unlock()
	cb.state = CircuitOpen
	cb.halfOpenInFlight = false
	cb.openedAt = cb.now()
	if cb.failures < cb.failureThreshold {
		cb.failures = cb.failureThreshold
	}
}

// Reset clears failures and returns the breaker to Closed (on explicit admin Start/Restart).
func (cb *CircuitBreaker) Reset() {
	cb.mu.Lock()
	defer cb.mu.Unlock()
	cb.state = CircuitClosed
	cb.failures = 0
	cb.halfOpenInFlight = false
	cb.openedAt = time.Time{}
}

// ComputeBackoff returns bounded exponential backoff: base * 2^(attempt-1), capped at maxDelay.
func ComputeBackoff(attempt int, base, maxDelay time.Duration) time.Duration {
	if base <= 0 {
		base = 100 * time.Millisecond
	}
	if maxDelay < base {
		maxDelay = base
	}
	if attempt <= 1 {
		return base
	}
	d := base
	for i := 1; i < attempt; i++ {
		if d >= maxDelay/2 {
			return maxDelay
		}
		d *= 2
	}
	if d > maxDelay {
		return maxDelay
	}
	return d
}
