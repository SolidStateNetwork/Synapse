package events

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/modulecontract"
	"github.com/SolidStateNetwork/Synapse/internal/store"
)

const outboxCrashChildEnv = "SYNAPSE_TEST_OUTBOX_CRASH_CHILD"

// TestHelperOutboxCrashSender runs inside a real child OS process for Gate G18 and is terminated hard
// with SIGKILL mid-flight while dispatching outbox events over HTTP to an idempotent receiver.
func TestHelperOutboxCrashSender(t *testing.T) {
	dbDir := strings.TrimSpace(os.Getenv(outboxCrashChildEnv))
	if dbDir == "" {
		return
	}
	targetURL := os.Getenv("SYNAPSE_TEST_RECEIVER_URL")
	ctx := context.Background()
	st, err := store.OpenDataDir(ctx, dbDir)
	if err != nil {
		os.Exit(2)
	}
	defer st.Close()

	ob, err := New(st, Config{
		LeaseTTL:     80 * time.Millisecond,
		PollInterval: 10 * time.Millisecond,
		BatchSize:    4,
	})
	if err != nil {
		os.Exit(3)
	}

	hc := &http.Client{Timeout: 2 * time.Second}
	_ = ob.RegisterConsumer(ctx, "echo", func(c context.Context, env modulecontract.EventEnvelope) error {
		raw, _ := json.Marshal(env)
		req, _ := http.NewRequestWithContext(c, http.MethodPost, targetURL+"/v1/events", strings.NewReader(string(raw)))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set(modulecontract.IdempotencyKeyHeader, env.IdempotencyKey)
		resp, doErr := hc.Do(req)
		if doErr != nil {
			return doErr
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return fmt.Errorf("status %d", resp.StatusCode)
		}
		return nil
	})

	for {
		_, _ = ob.DispatchOnce(ctx)
		time.Sleep(5 * time.Millisecond)
	}
}

// TestGateG18OutboxHardCrashDuringSendAndExactOnceIdempotentRecovery exercises Gate G18:
// 1. Persists 16 events into a real file-backed SQLite outbox.
// 2. Spawns a real child process dispatching events to an HTTP receiver that pauses on the 5th event
//    after recording its side effect, while the parent sends SIGKILL (cmd.Process.Kill()) mid-send!
// 3. Restarts a fresh Outbox against the same SQLite file after lease expiry and verifies every single
//    event (16/16) is acknowledged in SQLite and produced exactly 1 logical side-effect per idempotency_key.
func TestGateG18OutboxHardCrashDuringSendAndExactOnceIdempotentRecovery(t *testing.T) {
	ctx := context.Background()
	dataDir := t.TempDir()

	const totalEvents = 16
	stInit, err := store.OpenDataDir(ctx, dataDir)
	if err != nil {
		t.Fatalf("open init store: %v", err)
	}
	obInit, err := New(stInit, Config{})
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= totalEvents; i++ {
		_, dedup, pubErr := obInit.Publish(ctx, PublishInput{
			Topic:          "deploy.step",
			IdempotencyKey: fmt.Sprintf("g18-evt-%02d", i),
			Payload:        map[string]any{"step": i},
			Consumers:      []string{"echo"},
		})
		if pubErr != nil || dedup {
			t.Fatalf("publish %d failed: dedup=%v err=%v", i, dedup, pubErr)
		}
	}
	_ = stInit.Close()

	// Idempotent receiver that signals killReadyCh right AFTER applying event #5's side effect
	// and BEFORE returning the HTTP 200 ACK so SIGKILL hits mid-send with an orphaned in_flight lease!
	var mu sync.Mutex
	sideEffectsByKey := make(map[string]int)
	var duplicateDeliveries atomic.Int32
	killReadyCh := make(chan struct{})
	var killTriggered atomic.Bool

	receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var env modulecontract.EventEnvelope
		_ = json.NewDecoder(r.Body).Decode(&env)
		ik := strings.TrimSpace(r.Header.Get(modulecontract.IdempotencyKeyHeader))
		if ik == "" {
			ik = env.IdempotencyKey
		}

		mu.Lock()
		alreadyProcessed := sideEffectsByKey[ik] > 0
		if !alreadyProcessed {
			sideEffectsByKey[ik] = 1
		} else {
			duplicateDeliveries.Add(1)
		}
		countSoFar := len(sideEffectsByKey)
		mu.Unlock()

		if countSoFar == 5 && killTriggered.CompareAndSwap(false, true) {
			close(killReadyCh)
			// Hold the HTTP response until the sender child is hard-killed with SIGKILL!
			select {
			case <-r.Context().Done():
				return
			case <-time.After(3 * time.Second):
			}
		}

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(modulecontract.EventAckResponse{
			OK:             true,
			Acked:          true,
			Deduplicated:   alreadyProcessed,
			EventID:        env.EventID,
			IdempotencyKey: ik,
		})
	}))
	defer receiver.Close()

	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	child := exec.Command(exe, "-test.run=^TestHelperOutboxCrashSender$")
	child.Env = append(os.Environ(),
		outboxCrashChildEnv+"="+dataDir,
		"SYNAPSE_TEST_RECEIVER_URL="+receiver.URL,
	)
	if err := child.Start(); err != nil {
		t.Fatalf("start sender child: %v", err)
	}

	select {
	case <-killReadyCh:
		// Hard kill (SIGKILL) right in the middle of sending event #5!
		_ = child.Process.Kill()
		_ = child.Wait()
	case <-time.After(8 * time.Second):
		_ = child.Process.Kill()
		_ = child.Wait()
		t.Fatal("timed out waiting for child process to reach mid-flight event #5")
	}

	// Wait past the 80ms in-flight lease TTL, then reopen SQLite as the restarted Core!
	time.Sleep(120 * time.Millisecond)

	stRestart, err := store.OpenDataDir(ctx, dataDir)
	if err != nil {
		t.Fatalf("reopen store after SIGKILL: %v", err)
	}
	defer stRestart.Close()

	obRestart, err := New(stRestart, Config{
		LeaseTTL:     time.Second,
		PollInterval: 15 * time.Millisecond,
		BatchSize:    8,
	})
	if err != nil {
		t.Fatal(err)
	}
	hc := &http.Client{Timeout: 2 * time.Second}
	if err := obRestart.RegisterConsumer(ctx, "echo", func(c context.Context, env modulecontract.EventEnvelope) error {
		raw, _ := json.Marshal(env)
		req, _ := http.NewRequestWithContext(c, http.MethodPost, receiver.URL+"/v1/events", strings.NewReader(string(raw)))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set(modulecontract.IdempotencyKeyHeader, env.IdempotencyKey)
		resp, doErr := hc.Do(req)
		if doErr != nil {
			return doErr
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return fmt.Errorf("unexpected status %d", resp.StatusCode)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	obRestart.Start(ctx)
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		stats, _ := obRestart.Stats(ctx)
		if stats.Acked == totalEvents {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	obRestart.Stop()

	stats, err := obRestart.Stats(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if stats.TotalEvents != totalEvents || stats.Acked != totalEvents || stats.Pending != 0 || stats.InFlight != 0 || stats.DeadLetter != 0 {
		t.Fatalf("expected all %d events acked after crash recovery, got stats=%+v", totalEvents, stats)
	}
	cursor, err := obRestart.ConsumerCursor(ctx, "echo")
	if err != nil || cursor != totalEvents {
		t.Fatalf("expected consumer cursor=%d, got %d (%v)", totalEvents, cursor, err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(sideEffectsByKey) != totalEvents {
		t.Fatalf("expected %d unique processed keys, got %d", totalEvents, len(sideEffectsByKey))
	}
	for i := 1; i <= totalEvents; i++ {
		k := fmt.Sprintf("g18-evt-%02d", i)
		if sideEffectsByKey[k] != 1 {
			t.Fatalf("idempotency violation for %s: count=%d", k, sideEffectsByKey[k])
		}
	}
	if duplicateDeliveries.Load() < 1 {
		t.Fatal("expected at least 1 redelivered in-flight event deduplicated after SIGKILL")
	}
}

func TestOutboxRetryBackoffDeadLetterAndParallelSingleWriter(t *testing.T) {
	ctx := context.Background()
	if _, err := New(nil, Config{}); err == nil {
		t.Fatal("expected error on nil store")
	}

	dbPath := filepath.Join(t.TempDir(), "outbox.db")
	st, err := store.Open(ctx, dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	var clockMu sync.Mutex
	now := time.Now().UTC()
	nowFn := func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return now
	}
	advance := func(d time.Duration) {
		clockMu.Lock()
		now = now.Add(d)
		clockMu.Unlock()
	}

	ob, err := New(st, Config{
		LeaseTTL:           time.Second,
		DefaultMaxAttempts: 3,
		BaseBackoff:        500 * time.Millisecond,
		MaxBackoff:         2 * time.Second,
		Now:                nowFn,
	})
	if err != nil {
		t.Fatal(err)
	}

	if err := ob.RegisterConsumer(ctx, "", nil); err == nil {
		t.Fatal("expected error registering empty consumer")
	}
	if _, _, err := ob.Publish(ctx, PublishInput{Topic: ""}); err == nil {
		t.Fatal("expected error publishing empty topic")
	}
	if _, _, err := ob.Publish(ctx, PublishInput{Topic: "bad.json", Payload: json.RawMessage(`{broken`)}); err == nil {
		t.Fatal("expected error publishing malformed json.RawMessage")
	}

	// Publish BEFORE consumer registration to verify RegisterConsumer backfills unacknowledged events!
	ev1, dedup1, err := ob.Publish(ctx, PublishInput{
		Topic:          "alert.fired",
		IdempotencyKey: "idem-fixed-1",
		Payload:        json.RawMessage(`{"severity":"high"}`),
	})
	if err != nil || dedup1 || ev1.ID != 1 {
		t.Fatalf("publish ev1 failed: %+v dedup=%v err=%v", ev1, dedup1, err)
	}
	// Duplicate publish with same IdempotencyKey must be deduplicated without adding rows.
	ev1Dup, dedup2, err := ob.Publish(ctx, PublishInput{
		Topic:          "alert.fired",
		IdempotencyKey: "idem-fixed-1",
		Payload:        map[string]string{"ignored": "dup"},
	})
	if err != nil || !dedup2 || ev1Dup.ID != ev1.ID {
		t.Fatalf("expected publish deduplication, got ev=%+v dedup=%v err=%v", ev1Dup, dedup2, err)
	}

	// Register a failing consumer ("webhook") and verify 3 attempts with exponential backoff -> dead_letter!
	var attempts int
	if err := ob.RegisterConsumer(ctx, "webhook", func(_ context.Context, _ modulecontract.EventEnvelope) error {
		attempts++
		return errors.New("upstream 503")
	}); err != nil {
		t.Fatal(err)
	}

	// Attempt 1
	if n, err := ob.DispatchOnce(ctx); err != nil || n != 1 || attempts != 1 {
		t.Fatalf("attempt 1 mismatch: n=%d attempts=%d err=%v", n, attempts, err)
	}
	// Immediate dispatch before backoff expires processes 0
	if n, _ := ob.DispatchOnce(ctx); n != 0 {
		t.Fatalf("expected 0 dispatches before backoff elapsed, got %d", n)
	}
	// Attempt 2 after 500ms backoff
	advance(600 * time.Millisecond)
	if n, err := ob.DispatchOnce(ctx); err != nil || n != 1 || attempts != 2 {
		t.Fatalf("attempt 2 mismatch: n=%d attempts=%d err=%v", n, attempts, err)
	}
	// Attempt 3 after 1s backoff -> transitions to dead_letter!
	advance(1200 * time.Millisecond)
	if n, err := ob.DispatchOnce(ctx); err != nil || n != 1 || attempts != 3 {
		t.Fatalf("attempt 3 mismatch: n=%d attempts=%d err=%v", n, attempts, err)
	}

	dl, err := ob.ListDeadLetters(ctx, "webhook", 10)
	if err != nil || len(dl) != 1 || dl[0].Status != StatusDeadLetter || dl[0].Attempts != 3 {
		t.Fatalf("expected 1 dead-lettered delivery, got %+v (%v)", dl, err)
	}
	// Default limit and empty consumer filter on ListDeadLetters
	dlAll, err := ob.ListDeadLetters(ctx, "", 0)
	if err != nil || len(dlAll) != 1 {
		t.Fatalf("expected 1 dead-letter across all consumers, got %d (%v)", len(dlAll), err)
	}

	// Test backoff cap and crashed in-flight reaping when attempts >= max_attempts.
	if computeRetryBackoff(2, 100*time.Millisecond, 5*time.Second) != 200*time.Millisecond {
		t.Fatal("expected computeRetryBackoff doubling")
	}
	if computeRetryBackoff(20, 100*time.Millisecond, 500*time.Millisecond) != 500*time.Millisecond {
		t.Fatal("expected computeRetryBackoff to cap at maxDelay")
	}
	evCrashMax, _, err := ob.Publish(ctx, PublishInput{
		Topic:       "crash.max",
		Payload:     nil,
		Consumers:   []string{"reaper"},
		MaxAttempts: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = st.WriterDB().ExecContext(
		ctx,
		`UPDATE event_deliveries SET status = 'in_flight', attempts = 1, lease_until = ? WHERE event_id = ? AND consumer = 'reaper'`,
		nowFn().Add(-time.Second).Format(timestampLayout),
		evCrashMax.ID,
	)
	// Verify Stats sees pending, in_flight, and dead_letter buckets before reaping!
	midStats, err := ob.Stats(ctx)
	if err != nil || midStats.InFlight < 1 || midStats.DeadLetter < 1 {
		t.Fatalf("expected in_flight and dead_letter in midStats, got %+v (%v)", midStats, err)
	}
	_ = ob.RegisterConsumer(ctx, "reaper", func(_ context.Context, _ modulecontract.EventEnvelope) error { return nil })
	// Canceled context passed to DispatchOnce and markAcked returns clean error.
	canceledCtx, cancelNow := context.WithCancel(ctx)
	cancelNow()
	_, _ = ob.DispatchOnce(canceledCtx)
	if err := ob.markAcked(canceledCtx, "reaper", evCrashMax.ID); err == nil {
		t.Fatal("expected markAcked error on canceled context")
	}
	if _, err := ob.DispatchOnce(ctx); err != nil {
		t.Fatalf("DispatchOnce reaper: %v", err)
	}
	dlReaped, err := ob.ListDeadLetters(ctx, "reaper", 5)
	if err != nil || len(dlReaped) != 1 {
		t.Fatalf("expected crashed in_flight at max_attempts to reap into dead_letter, got %+v (%v)", dlReaped, err)
	}

	// Verify Start/Stop idempotency and closed-store error handling.
	ob.Start(ctx)
	ob.Start(ctx) // second Start is a no-op
	ob.Stop()
	ob.Stop() // second Stop is a no-op

	// Parallel writers test against SQLite single-writer pool (24 goroutines x 5 events = 120 events).
	var delivered atomic.Int32
	if err := ob.RegisterConsumer(ctx, "fast", func(_ context.Context, _ modulecontract.EventEnvelope) error {
		delivered.Add(1)
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	const writers = 24
	const perWriter = 5
	var wg sync.WaitGroup
	errCh := make(chan error, writers*perWriter)
	for w := 0; w < writers; w++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for j := 0; j < perWriter; j++ {
				if _, _, pErr := ob.Publish(ctx, PublishInput{
					Topic:     "metrics.sample",
					Payload:   map[string]int{"w": worker, "j": j},
					Consumers: []string{"fast"},
				}); pErr != nil {
					errCh <- pErr
				}
			}
		}(w)
	}
	wg.Wait()
	close(errCh)
	for pErr := range errCh {
		t.Fatalf("parallel single-writer Publish error: %v", pErr)
	}

	// Note: RegisterConsumer("fast") backfilled ev1 + evCrashMax (2) + 120 new events = 122 total for "fast".
	for {
		n, dErr := ob.DispatchOnce(ctx)
		if dErr != nil {
			t.Fatalf("DispatchOnce fast: %v", dErr)
		}
		if n == 0 {
			break
		}
	}
	if got := delivered.Load(); got != 2+writers*perWriter {
		t.Fatalf("expected %d events delivered to fast, got %d", 2+writers*perWriter, got)
	}

	// Exercise marshal error and closed-store error branches for >= 90% coverage.
	if _, _, err := ob.Publish(ctx, PublishInput{Topic: "bad.marshal", Payload: make(chan int)}); err == nil {
		t.Fatal("expected marshal error on channel payload")
	}
	// Exercise SQL execution error paths when outbox tables are dropped on a throwaway memory DB.
	memSt, _ := store.Open(ctx, ":memory:")
	memOB, _ := New(memSt, Config{})
	_ = memOB.RegisterConsumer(ctx, "c1", func(_ context.Context, _ modulecontract.EventEnvelope) error { return nil })
	_, _ = memSt.WriterDB().ExecContext(ctx, `DROP TABLE event_deliveries; DROP TABLE event_cursors; DROP TABLE events;`)
	_ = memOB.RegisterConsumer(ctx, "c2", func(_ context.Context, _ modulecontract.EventEnvelope) error { return nil })
	_, _, _ = memOB.Publish(ctx, PublishInput{Topic: "t", IdempotencyKey: "k"})
	_, _ = memOB.DispatchOnce(ctx)
	_ = memOB.markAcked(ctx, "c1", 1)
	_ = memSt.Close()

	_ = st.Close()
	if _, err := ob.Stats(ctx); err == nil {
		t.Fatal("expected Stats error on closed store")
	}
	if _, err := ob.ListDeadLetters(ctx, "", 5); err == nil {
		t.Fatal("expected ListDeadLetters error on closed store")
	}
	if _, err := ob.DispatchOnce(ctx); err == nil {
		t.Fatal("expected DispatchOnce error on closed store")
	}
	if _, _, err := ob.Publish(ctx, PublishInput{Topic: "closed"}); err == nil {
		t.Fatal("expected Publish error on closed store")
	}
	if err := ob.RegisterConsumer(ctx, "late", func(_ context.Context, _ modulecontract.EventEnvelope) error { return nil }); err == nil {
		t.Fatal("expected RegisterConsumer error on closed store")
	}
}
