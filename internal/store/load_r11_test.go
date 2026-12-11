package store_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/audit"
	"github.com/SolidStateNetwork/Synapse/internal/events"
	"github.com/SolidStateNetwork/Synapse/internal/jobs"
	"github.com/SolidStateNetwork/Synapse/internal/store"
)

const (
	r11HeavyEnvVar     = "SYNAPSE_R11_LOAD"
	r11SubprocDirEnv   = "SYNAPSE_TEST_R11_SUBPROC_DIR"
	r11SubprocIDEnv    = "SYNAPSE_TEST_R11_SUBPROC_ID"
	r11SubprocCountEnv = "SYNAPSE_TEST_R11_SUBPROC_WRITES"
)

type r11SubprocResult struct {
	SubprocID   int     `json:"subproc_id"`
	Writes      int     `json:"writes"`
	Events      int     `json:"events"`
	Jobs        int     `json:"jobs"`
	Audits      int     `json:"audits"`
	Reads       int     `json:"reads"`
	BusyErrors  int     `json:"busy_errors"`
	OtherErrors int     `json:"other_errors"`
	LatenciesUS []int64 `json:"latencies_us"`
}

func isSQLiteBusyError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToUpper(err.Error())
	return strings.Contains(msg, "SQLITE_BUSY") || strings.Contains(msg, "DATABASE IS LOCKED")
}

func executeMixedWriteStep(
	ctx context.Context,
	st *store.Store,
	ob *events.Outbox,
	jq *jobs.Queue,
	aud *audit.Logger,
	workerPrefix string,
	step int,
) (kind string, durUS int64, err error) {
	t0 := time.Now()
	switch step % 20 {
	case 0:
		kind = "audit"
		_, err = aud.Append(ctx, audit.EntryInput{
			Actor:   "node:" + workerPrefix,
			Action:  "node.heartbeat.checkpoint",
			Target:  workerPrefix,
			Status:  "ok",
			Summary: fmt.Sprintf("R11 mixed audit step %d", step),
		})
	case 1, 2:
		kind = "event"
		_, _, err = ob.Publish(ctx, events.PublishInput{
			Topic:          "node.telemetry",
			IdempotencyKey: fmt.Sprintf("r11-evt-%s-%d", workerPrefix, step),
			Payload:        map[string]any{"worker": workerPrefix, "step": step},
			Consumers:      []string{"echo"},
		})
	case 3, 4:
		kind = "job"
		_, _, err = jq.Enqueue(ctx, jobs.EnqueueInput{
			Queue:          "telemetry",
			Kind:           "rollup",
			IdempotencyKey: fmt.Sprintf("r11-job-%s-%d", workerPrefix, step),
			Payload:        map[string]any{"worker": workerPrefix, "step": step},
		})
	default:
		kind = "node"
		err = st.UpsertNode(ctx, store.NodeRecord{
			NodeID:       workerPrefix,
			Tier:         "TIER_2_WORKSPACE_JAIL",
			Hostname:     workerPrefix + ".internal",
			OSArch:       "linux/amd64",
			RemoteAddr:   "127.0.0.1",
			Online:       true,
			LastSeenAt:   time.Now().UTC().Format(time.RFC3339Nano),
			MetadataJSON: fmt.Sprintf(`{"last_step":%d}`, step),
		})
	}
	return kind, time.Since(t0).Microseconds(), err
}

// TestHelperR11SubprocessWorker runs inside 4 concurrent child OS processes against the same SQLite WAL file.
func TestHelperR11SubprocessWorker(t *testing.T) {
	dbDir := strings.TrimSpace(os.Getenv(r11SubprocDirEnv))
	if dbDir == "" {
		return
	}
	procID, _ := strconv.Atoi(os.Getenv(r11SubprocIDEnv))
	writeCount, _ := strconv.Atoi(os.Getenv(r11SubprocCountEnv))
	if writeCount <= 0 {
		writeCount = 20
	}

	ctx, cancel := context.WithTimeout(context.Background(), 55*time.Second)
	defer cancel()

	st, err := store.OpenDataDir(ctx, dbDir)
	if err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "subproc %d open store: %v\n", procID, err)
		os.Exit(2)
	}
	defer st.Close()

	ob, _ := events.New(st, events.Config{})
	jq, _ := jobs.New(st, jobs.Config{})
	aud, _ := audit.New(st)

	res := r11SubprocResult{
		SubprocID:   procID,
		LatenciesUS: make([]int64, 0, writeCount),
	}
	workerID := fmt.Sprintf("subproc-%02d", procID)
	if err := st.UpsertNode(ctx, store.NodeRecord{
		NodeID:     workerID,
		Tier:       "TIER_2_WORKSPACE_JAIL",
		Hostname:   workerID + ".internal",
		OSArch:     "linux/amd64",
		RemoteAddr: "127.0.0.1",
		Online:     true,
	}); err != nil {
		if isSQLiteBusyError(err) {
			res.BusyErrors++
		} else {
			res.OtherErrors++
		}
	}

	for step := 0; step < writeCount; step++ {
		kind, durUS, wErr := executeMixedWriteStep(ctx, st, ob, jq, aud, workerID, step)
		res.LatenciesUS = append(res.LatenciesUS, durUS)
		if wErr != nil {
			if isSQLiteBusyError(wErr) {
				res.BusyErrors++
			} else {
				res.OtherErrors++
			}
			continue
		}
		res.Writes++
		switch kind {
		case "event":
			res.Events++
		case "job":
			res.Jobs++
		case "audit":
			res.Audits++
		}
		if step%5 == 0 {
			if _, rErr := st.ListNodes(ctx); rErr != nil {
				if isSQLiteBusyError(rErr) {
					res.BusyErrors++
				} else {
					res.OtherErrors++
				}
			} else {
				res.Reads++
			}
		}
	}

	enc, _ := json.Marshal(res)
	_, _ = fmt.Fprintf(os.Stdout, "R11_SUBPROC_JSON:%s\n", string(enc))
}

func TestR11SQLiteMultiNodeAndSubprocessContention(t *testing.T) {
	heavy := strings.TrimSpace(os.Getenv(r11HeavyEnvVar)) == "1"
	modeName := "light (default go test)"
	numNodes, writesPerNode, numReaders, numSubprocs, writesPerSubproc := 8, 200, 4, 4, 20
	if heavy {
		modeName = "heavy (SYNAPSE_R11_LOAD=1)"
		numNodes, writesPerNode, numReaders, numSubprocs, writesPerSubproc = 50, 2000, 6, 4, 60
	}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	dataDir := t.TempDir()
	st, err := store.OpenDataDir(ctx, dataDir)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	ob, err := events.New(st, events.Config{})
	if err != nil {
		t.Fatalf("init outbox: %v", err)
	}
	jq, err := jobs.New(st, jobs.Config{})
	if err != nil {
		t.Fatalf("init jobs: %v", err)
	}
	aud, err := audit.New(st)
	if err != nil {
		t.Fatalf("init audit: %v", err)
	}

	var (
		busyErrs, otherErrs, parentWrites                     atomic.Int64
		expectedEvents, expectedJobs, expectedAudits, readOps atomic.Int64
		stopReaders                                           atomic.Bool
	)
	nodeLatencies := make([][]int64, numNodes)
	for i := 0; i < numNodes; i++ {
		nodeLatencies[i] = make([]int64, 0, writesPerNode)
	}

	startWall := time.Now()

	var readerWG sync.WaitGroup
	for r := 0; r < numReaders; r++ {
		readerWG.Add(1)
		go func(readerIdx int) {
			defer readerWG.Done()
			for iter := 0; !stopReaders.Load(); iter++ {
				var rErr error
				switch (readerIdx + iter) % 4 {
				case 0:
					_, rErr = st.ListNodes(ctx)
				case 1:
					_, rErr = ob.Stats(ctx)
				case 2:
					_, rErr = jq.Stats(ctx)
				default:
					_, rErr = aud.List(ctx, 20)
				}
				if rErr != nil {
					if ctx.Err() != nil {
						return
					}
					if isSQLiteBusyError(rErr) {
						busyErrs.Add(1)
					} else {
						otherErrs.Add(1)
					}
				} else {
					readOps.Add(1)
				}
				time.Sleep(10 * time.Millisecond)
			}
		}(r)
	}

	subprocResults := make([]r11SubprocResult, numSubprocs)
	subprocErrs := make([]error, numSubprocs)
	var subprocWG sync.WaitGroup
	for p := 0; p < numSubprocs; p++ {
		subprocWG.Add(1)
		go func(procIdx int) {
			defer subprocWG.Done()
			cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestHelperR11SubprocessWorker$")
			cmd.Env = append(
				os.Environ(),
				r11SubprocDirEnv+"="+dataDir,
				fmt.Sprintf("%s=%d", r11SubprocIDEnv, procIdx+1),
				fmt.Sprintf("%s=%d", r11SubprocCountEnv, writesPerSubproc),
			)
			var stdoutBuf, stderrBuf bytes.Buffer
			cmd.Stdout = &stdoutBuf
			cmd.Stderr = &stderrBuf
			if runErr := cmd.Run(); runErr != nil {
				subprocErrs[procIdx] = fmt.Errorf("subproc %d failed: %w (stderr=%s)", procIdx+1, runErr, stderrBuf.String())
				return
			}
			for _, line := range strings.Split(stdoutBuf.String(), "\n") {
				if raw, ok := strings.CutPrefix(strings.TrimSpace(line), "R11_SUBPROC_JSON:"); ok {
					subprocErrs[procIdx] = json.Unmarshal([]byte(raw), &subprocResults[procIdx])
					return
				}
			}
			subprocErrs[procIdx] = fmt.Errorf("subproc %d missing JSON result", procIdx+1)
		}(p)
	}

	var writerWG sync.WaitGroup
	for n := 0; n < numNodes; n++ {
		writerWG.Add(1)
		go func(nodeIdx int) {
			defer writerWG.Done()
			nodeID := fmt.Sprintf("node-%03d", nodeIdx+1)
			for step := 0; step < writesPerNode; step++ {
				kind, durUS, wErr := executeMixedWriteStep(ctx, st, ob, jq, aud, nodeID, step)
				nodeLatencies[nodeIdx] = append(nodeLatencies[nodeIdx], durUS)
				if wErr != nil {
					if isSQLiteBusyError(wErr) {
						busyErrs.Add(1)
					} else {
						otherErrs.Add(1)
					}
					continue
				}
				parentWrites.Add(1)
				switch kind {
				case "event":
					expectedEvents.Add(1)
				case "job":
					expectedJobs.Add(1)
				case "audit":
					expectedAudits.Add(1)
				}
			}
		}(n)
	}

	writerWG.Wait()
	subprocWG.Wait()
	stopReaders.Store(true)
	readerWG.Wait()
	elapsed := time.Since(startWall)

	allLatUS := make([]int64, 0, numNodes*writesPerNode+numSubprocs*writesPerSubproc)
	for _, slice := range nodeLatencies {
		allLatUS = append(allLatUS, slice...)
	}
	var subprocTotalWrites int64
	for _, sr := range subprocResults {
		busyErrs.Add(int64(sr.BusyErrors))
		otherErrs.Add(int64(sr.OtherErrors))
		readOps.Add(int64(sr.Reads))
		subprocTotalWrites += int64(sr.Writes)
		expectedEvents.Add(int64(sr.Events))
		expectedJobs.Add(int64(sr.Jobs))
		expectedAudits.Add(int64(sr.Audits))
		allLatUS = append(allLatUS, sr.LatenciesUS...)
	}

	totalExpectedWrites := int64(numNodes*writesPerNode + numSubprocs*writesPerSubproc)
	totalActualWrites := parentWrites.Load() + subprocTotalWrites
	lostWrites := totalExpectedWrites - totalActualWrites

	verifyCtx := context.Background()
	countQuery := func(query string) int64 {
		var c int64
		if qErr := st.ReaderDB().QueryRowContext(verifyCtx, query).Scan(&c); qErr != nil {
			t.Fatalf("count query %q failed: %v", query, qErr)
		}
		return c
	}
	actualNodes := countQuery(`SELECT COUNT(*) FROM nodes`)
	actualEvents := countQuery(`SELECT COUNT(*) FROM events`)
	actualDeliveries := countQuery(`SELECT COUNT(*) FROM event_deliveries`)
	actualJobs := countQuery(`SELECT COUNT(*) FROM jobs`)
	actualAudits := countQuery(`SELECT COUNT(*) FROM audit_logs`)

	verifyRep, verErr := aud.Verify(verifyCtx)
	if verErr != nil {
		t.Fatalf("Audit.Verify error: %v", verErr)
	}
	var quickCheck string
	if qcErr := st.WriterDB().QueryRowContext(verifyCtx, `PRAGMA quick_check`).Scan(&quickCheck); qcErr != nil {
		t.Fatalf("PRAGMA quick_check error: %v", qcErr)
	}

	slices.Sort(allLatUS)
	p50MS, p95MS, p99MS, maxMS := percentileMS(allLatUS, 0.50), percentileMS(allLatUS, 0.95), percentileMS(allLatUS, 0.99), percentileMS(allLatUS, 1.00)
	writesPerSec := float64(totalActualWrites) / elapsed.Seconds()
	readsPerSec := float64(readOps.Load()) / elapsed.Seconds()

	t.Logf("\n=== R11 SQLite Mixed-Workload Contention Report ===\n"+
		"| Metric | Value |\n"+
		"| :--- | :--- |\n"+
		"| Mode | %s |\n"+
		"| In-Process Nodes x Writes | %d x %d (%d) |\n"+
		"| OS Subprocesses x Writes | %d x %d (%d) |\n"+
		"| Total Logical Writes | %d (nodes=%d, events=%d, jobs=%d, audit=%d) |\n"+
		"| Concurrent Reader Queries | %d (%.1f reads/s) |\n"+
		"| Elapsed Wall Time | %.3f s (budget <= 60.0 s) |\n"+
		"| Write Throughput | %.1f writes/s |\n"+
		"| Write Latency p50 / p95 / p99 / max | %.3f ms / %.3f ms / %.3f ms / %.3f ms |\n"+
		"| SQLITE_BUSY Errors | %d |\n"+
		"| Other Errors | %d |\n"+
		"| Lost Writes | %d |\n"+
		"| Audit.Verify | valid=%v (entries=%d) |\n"+
		"| PRAGMA quick_check | %s |",
		modeName,
		numNodes, writesPerNode, numNodes*writesPerNode,
		numSubprocs, writesPerSubproc, numSubprocs*writesPerSubproc,
		totalActualWrites, actualNodes, actualEvents, actualJobs, actualAudits,
		readOps.Load(), readsPerSec,
		elapsed.Seconds(),
		writesPerSec,
		p50MS, p95MS, p99MS, maxMS,
		busyErrs.Load(),
		otherErrs.Load(),
		lostWrites,
		verifyRep.Valid, verifyRep.TotalEntries,
		quickCheck,
	)

	for i, sErr := range subprocErrs {
		if sErr != nil {
			t.Fatalf("subprocess %d error: %v", i+1, sErr)
		}
	}
	if busyErrs.Load() != 0 || otherErrs.Load() != 0 || lostWrites != 0 {
		t.Fatalf("R11 failures: busy=%d other=%d lost=%d", busyErrs.Load(), otherErrs.Load(), lostWrites)
	}
	if actualNodes != int64(numNodes+numSubprocs) || actualEvents != expectedEvents.Load() || actualDeliveries != expectedEvents.Load() || actualJobs != expectedJobs.Load() || actualAudits != expectedAudits.Load() {
		t.Fatalf("row count mismatch: nodes=%d/%d events=%d/%d deliveries=%d jobs=%d/%d audit=%d/%d",
			actualNodes, numNodes+numSubprocs, actualEvents, expectedEvents.Load(), actualDeliveries, actualJobs, expectedJobs.Load(), actualAudits, expectedAudits.Load())
	}
	if !verifyRep.Valid || int64(verifyRep.TotalEntries) != expectedAudits.Load() || !strings.EqualFold(strings.TrimSpace(quickCheck), "ok") {
		t.Fatalf("integrity check failed: audit=%+v quick_check=%q", verifyRep, quickCheck)
	}
	if elapsed > 60*time.Second {
		t.Fatalf("R11 workload exceeded 60s budget: %s", elapsed)
	}
}

func percentileMS(sortedUS []int64, q float64) float64 {
	if len(sortedUS) == 0 {
		return 0
	}
	if q >= 1.0 {
		return float64(sortedUS[len(sortedUS)-1]) / 1000.0
	}
	return float64(sortedUS[int(float64(len(sortedUS)-1)*q)]) / 1000.0
}
