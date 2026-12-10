package jobs

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/store"
)

func TestJobQueueLeasingTimeoutCrashRecoveryFencingAndParallelSingleWriter(t *testing.T) {
	ctx := context.Background()
	if _, err := New(nil, Config{}); err == nil {
		t.Fatal("expected error for nil store")
	}

	dbPath := filepath.Join(t.TempDir(), "jobs.db")
	st, err := store.Open(ctx, dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	// Exercise default Config branches in New().
	if _, err := New(st, Config{}); err != nil {
		t.Fatalf("New with default Config failed: %v", err)
	}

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

	q, err := New(st, Config{
		DefaultLeaseTTL:    2 * time.Second,
		DefaultMaxAttempts: 3,
		BaseBackoff:        500 * time.Millisecond,
		MaxBackoff:         4 * time.Second,
		Now:                nowFn,
	})
	if err != nil {
		t.Fatal(err)
	}

	if _, _, err := q.Enqueue(ctx, EnqueueInput{Kind: " "}); err == nil {
		t.Fatal("expected error for empty kind")
	}
	if _, err := q.ClaimNext(ctx, "default", "", time.Second); err == nil {
		t.Fatal("expected error for empty workerID")
	}
	if _, err := q.Get(ctx, "missing"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
	if _, err := q.ClaimNext(ctx, "default", "w1", time.Second); !errors.Is(err, ErrNoJobAvailable) {
		t.Fatalf("expected ErrNoJobAvailable on empty queue, got %v", err)
	}

	// 1. Enqueue with idempotency key and verify duplicate deduplication.
	j1, dedup1, err := q.Enqueue(ctx, EnqueueInput{
		Kind:           "backup.verify",
		IdempotencyKey: "job-idem-1",
		Payload:        map[string]any{"snapshot": "snap-01"},
		MaxAttempts:    2,
	})
	if err != nil || dedup1 || j1.Status != StatusQueued {
		t.Fatalf("enqueue j1 failed: %+v dedup=%v err=%v", j1, dedup1, err)
	}
	j1Dup, dedup2, err := q.Enqueue(ctx, EnqueueInput{
		Kind:           "backup.verify",
		IdempotencyKey: "job-idem-1",
		Payload:        map[string]any{"snapshot": "dup"},
	})
	if err != nil || !dedup2 || j1Dup.ID != j1.ID {
		t.Fatalf("expected job idempotency deduplication, got %+v dedup=%v err=%v", j1Dup, dedup2, err)
	}

	// 2. Worker-A claims j1, then crashes (simulated by advancing clock past lease_until without completing!).
	claimedA, err := q.ClaimNext(ctx, "default", "worker-A", 2*time.Second)
	if err != nil || claimedA.ID != j1.ID || claimedA.Attempts != 1 || claimedA.LeaseOwner != "worker-A" {
		t.Fatalf("worker-A claim failed: %+v (%v)", claimedA, err)
	}
	// While Worker-A's lease is active, Worker-B sees no job available.
	if _, err := q.ClaimNext(ctx, "default", "worker-B", 2*time.Second); !errors.Is(err, ErrNoJobAvailable) {
		t.Fatalf("expected ErrNoJobAvailable while lease is active, got %v", err)
	}
	// Heartbeat by active owner succeeds; heartbeat by wrong owner fails.
	if err := q.HeartbeatLease(ctx, j1.ID, "worker-A", 2*time.Second); err != nil {
		t.Fatalf("HeartbeatLease worker-A: %v", err)
	}
	if err := q.HeartbeatLease(ctx, j1.ID, "worker-B", 2*time.Second); !errors.Is(err, ErrLeaseLost) {
		t.Fatalf("expected ErrLeaseLost for non-owner heartbeat, got %v", err)
	}

	// Simulate Worker-A crash: advance clock 3s past lease expiry -> Worker-B re-claims j1 (attempt 2/2)!
	advance(3 * time.Second)
	claimedB, err := q.ClaimNext(ctx, "", "worker-B", 0)
	if err != nil || claimedB.ID != j1.ID || claimedB.Attempts != 2 || claimedB.LeaseOwner != "worker-B" {
		t.Fatalf("worker-B crash-recovery claim failed: %+v (%v)", claimedB, err)
	}

	// Zombie Worker-A wakes up late and tries to Complete/Fail -> fenced with ErrLeaseLost!
	if err := q.Complete(ctx, j1.ID, "worker-A", map[string]bool{"zombie": true}); !errors.Is(err, ErrLeaseLost) {
		t.Fatalf("expected zombie worker-A Complete to fail with ErrLeaseLost, got %v", err)
	}
	if err := q.Fail(ctx, j1.ID, "worker-A", "zombie err"); !errors.Is(err, ErrLeaseLost) {
		t.Fatalf("expected zombie worker-A Fail to fail with ErrLeaseLost, got %v", err)
	}

	// Worker-B completes j1 cleanly.
	if err := q.Complete(ctx, j1.ID, "worker-B", map[string]string{"verified": "ok"}); err != nil {
		t.Fatalf("worker-B Complete failed: %v", err)
	}
	done1, err := q.Get(ctx, j1.ID)
	if err != nil || done1.Status != StatusSucceeded || string(done1.Result) == "" {
		t.Fatalf("expected succeeded j1 with result, got %+v (%v)", done1, err)
	}

	// 3. Test Fail backoff retry + dead-lettering + crashed lease reaping at max_attempts.
	j2, _, err := q.Enqueue(ctx, EnqueueInput{
		Queue:       "ops",
		Kind:        "tls.renew",
		MaxAttempts: 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	c2a, err := q.ClaimNext(ctx, "ops", "w1", time.Second)
	if err != nil || c2a.Attempts != 1 {
		t.Fatalf("claim j2 attempt 1: %+v (%v)", c2a, err)
	}
	if err := q.Fail(ctx, j2.ID, "w1", "acme timeout"); err != nil {
		t.Fatalf("Fail j2 attempt 1: %v", err)
	}
	// Not claimable before 500ms backoff
	if _, err := q.ClaimNext(ctx, "ops", "w1", time.Second); !errors.Is(err, ErrNoJobAvailable) {
		t.Fatalf("expected backoff delay on j2, got %v", err)
	}
	advance(600 * time.Millisecond)
	c2b, err := q.ClaimNext(ctx, "ops", "w1", time.Second)
	if err != nil || c2b.Attempts != 2 {
		t.Fatalf("claim j2 attempt 2: %+v (%v)", c2b, err)
	}
	// Simulate crash on final attempt (attempts == max_attempts == 2) -> reaped to dead_letter!
	advance(2 * time.Second)
	if _, err := q.ClaimNext(ctx, "ops", "w2", time.Second); !errors.Is(err, ErrNoJobAvailable) {
		t.Fatalf("expected dead-letter reap and ErrNoJobAvailable, got %v", err)
	}
	dl2, _ := q.Get(ctx, j2.ID)
	if dl2.Status != StatusDeadLetter {
		t.Fatalf("expected j2 reaped into dead_letter, got %+v", dl2)
	}

	// Also test explicit Fail() reaching max_attempts -> dead_letter directly.
	j3, _, _ := q.Enqueue(ctx, EnqueueInput{Queue: "ops", Kind: "notify.test", MaxAttempts: 1})
	_, _ = q.ClaimNext(ctx, "ops", "w1", time.Second)
	if err := q.Fail(ctx, j3.ID, "w1", "permanent 400"); err != nil {
		t.Fatalf("Fail j3 at max_attempts: %v", err)
	}
	dl3, _ := q.Get(ctx, j3.ID)
	if dl3.Status != StatusDeadLetter {
		t.Fatalf("expected j3 dead_letter on final Fail, got %+v", dl3)
	}

	// 4. Parallel writers + parallel workers against the single-writer SQLite pool (20 writers x 4 jobs = 80 jobs).
	const writers = 20
	const perWriter = 4
	const totalBatch = writers * perWriter
	var wg sync.WaitGroup
	errCh := make(chan error, totalBatch)
	for w := 0; w < writers; w++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for k := 0; k < perWriter; k++ {
				if _, _, eErr := q.Enqueue(ctx, EnqueueInput{
					Queue:   "parallel",
					Kind:    "audit.scrub",
					Payload: map[string]int{"w": worker, "k": k},
				}); eErr != nil {
					errCh <- eErr
				}
			}
		}(w)
	}
	wg.Wait()
	close(errCh)
	for eErr := range errCh {
		t.Fatalf("parallel Enqueue failed: %v", eErr)
	}

	var completed atomic.Int32
	var workerWG sync.WaitGroup
	for c := 0; c < 6; c++ {
		workerWG.Add(1)
		go func(cid int) {
			defer workerWG.Done()
			wName := fmt.Sprintf("consumer-%d", cid)
			for {
				job, cErr := q.ClaimNext(ctx, "parallel", wName, 5*time.Second)
				if errors.Is(cErr, ErrNoJobAvailable) {
					return
				}
				if cErr != nil {
					t.Errorf("parallel ClaimNext error: %v", cErr)
					return
				}
				if compErr := q.Complete(ctx, job.ID, wName, map[string]bool{"ok": true}); compErr != nil {
					t.Errorf("parallel Complete error: %v", compErr)
					return
				}
				completed.Add(1)
			}
		}(c)
	}
	workerWG.Wait()
	if completed.Load() != totalBatch {
		t.Fatalf("expected %d parallel jobs completed, got %d", totalBatch, completed.Load())
	}

	stats, err := q.Stats(ctx)
	if err != nil || stats.Succeeded != 1+totalBatch || stats.DeadLetter != 2 {
		t.Fatalf("unexpected queue stats: %+v (%v)", stats, err)
	}
	listed, err := q.List(ctx, ListFilter{Queue: "ops", Status: StatusDeadLetter, Limit: 10})
	if err != nil || len(listed) != 2 {
		t.Fatalf("expected 2 dead-letter jobs in ops queue, got %d (%v)", len(listed), err)
	}
	// Default/capped List limits and RunAfter scheduling + helper edge cases
	allListed, err := q.List(ctx, ListFilter{Limit: 9999})
	if err != nil || len(allListed) == 0 {
		t.Fatalf("expected non-empty List with capped limit, got %d (%v)", len(allListed), err)
	}
	defaultListed, err := q.List(ctx, ListFilter{})
	if err != nil || len(defaultListed) == 0 {
		t.Fatalf("expected non-empty default List, got %d (%v)", len(defaultListed), err)
	}
	futureJob, _, err := q.Enqueue(ctx, EnqueueInput{
		Kind:     "scheduled.future",
		RunAfter: nowFn().Add(time.Hour),
	})
	if err != nil || futureJob == nil {
		t.Fatalf("future Enqueue failed: %v", err)
	}
	if _, _, err := q.Enqueue(ctx, EnqueueInput{Kind: "bad", Payload: make(chan int)}); err == nil {
		t.Fatal("expected marshal error on channel payload")
	}
	if err := q.Complete(ctx, futureJob.ID, "w1", make(chan int)); err == nil {
		t.Fatal("expected marshal error on Complete channel result")
	}
	if err := q.Fail(ctx, "nonexistent", "w1", "err"); !errors.Is(err, ErrLeaseLost) {
		t.Fatalf("expected ErrLeaseLost on nonexistent job Fail, got %v", err)
	}
	if err := q.HeartbeatLease(ctx, futureJob.ID, "w1", 0); !errors.Is(err, ErrLeaseLost) {
		t.Fatalf("expected ErrLeaseLost on unleased HeartbeatLease, got %v", err)
	}
	if _, err := getJobByColumn(ctx, st.ReaderDB(), "invalid_col", "x"); err == nil {
		t.Fatal("expected error for unsupported column in getJobByColumn")
	}
	if jobBackoff(2, 100*time.Millisecond, 5*time.Second) != 200*time.Millisecond {
		t.Fatal("expected jobBackoff exponential doubling")
	}
	if jobBackoff(20, 100*time.Millisecond, 500*time.Millisecond) != 500*time.Millisecond {
		t.Fatal("expected jobBackoff cap")
	}
	// Verify Stats covers queued, leased, failed, succeeded, and dead_letter rows simultaneously.
	leasedSample, _, _ := q.Enqueue(ctx, EnqueueInput{Queue: "statsq", Kind: "s.leased"})
	_, _ = q.ClaimNext(ctx, "statsq", "w-stat", 10*time.Second)
	_, _ = st.WriterDB().ExecContext(ctx, `UPDATE jobs SET status = 'failed' WHERE id = ?`, futureJob.ID)
	_, _, _ = q.Enqueue(ctx, EnqueueInput{Queue: "statsq", Kind: "s.queued"})
	fullStats, err := q.Stats(ctx)
	if err != nil || fullStats.Queued < 1 || fullStats.Leased < 1 || fullStats.Failed < 1 || fullStats.Succeeded < 1 || fullStats.DeadLetter < 1 {
		t.Fatalf("expected all 5 status buckets populated in Stats, got %+v (%v) [leased=%s]", fullStats, err, leasedSample.ID)
	}
	// Exercise SQL query failure branches when table is dropped on an in-memory DB.
	memSt, _ := store.Open(ctx, ":memory:")
	memQ, _ := New(memSt, Config{})
	_, _ = memSt.WriterDB().ExecContext(ctx, `DROP TABLE jobs`)
	_, _, _ = memQ.Enqueue(ctx, EnqueueInput{Kind: "k", IdempotencyKey: "ik"})
	_, _ = memQ.ClaimNext(ctx, "default", "w1", time.Second)
	_ = memQ.HeartbeatLease(ctx, "id", "w1", time.Second)
	_ = memQ.Complete(ctx, "id", "w1", nil)
	_, _ = memQ.Get(ctx, "id")
	_ = memSt.Close()

	_ = st.Close()
	if _, err := q.Stats(ctx); err == nil {
		t.Fatal("expected Stats error on closed store")
	}
	if _, err := q.List(ctx, ListFilter{}); err == nil {
		t.Fatal("expected List error on closed store")
	}
	if _, err := q.ClaimNext(ctx, "default", "w1", time.Second); err == nil {
		t.Fatal("expected ClaimNext error on closed store")
	}
	if _, _, err := q.Enqueue(ctx, EnqueueInput{Kind: "closed"}); err == nil {
		t.Fatal("expected Enqueue error on closed store")
	}
}
