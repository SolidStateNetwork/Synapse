package backup

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
	"time"
)

func TestEvaluateScheduleBoundariesAndSorting(t *testing.T) {
	t.Parallel()

	fixedNow := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	eng, err := New(Config{Clock: func() time.Time { return fixedNow }})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	resp, err := eng.EvaluateSchedule(ScheduleDueRequest{
		Now: "",
		Policies: []SchedulePolicy{
			{ID: "zeta-disabled", Enabled: false, IntervalS: 60, DrillIntervalS: 3600, RetainCount: 1},
			{ID: "delta-future", Enabled: true, IntervalS: 3600, DrillIntervalS: 3600, RetainCount: 2},
			{ID: "beta-cutoff", Enabled: true, IntervalS: 3600, DrillIntervalS: 7200, RetainCount: 2},
			{ID: "alpha-initial", Enabled: true, IntervalS: 300, DrillIntervalS: 3600, RetainCount: 1},
			{ID: "gamma-running", Enabled: true, IntervalS: 60, DrillIntervalS: 3600, RetainCount: 2},
		},
		Runs: []ScheduleRun{
			{ID: "run-z-old", PolicyID: "beta-cutoff", Status: RunStatusSucceeded, CompletedAt: "2026-12-19T09:00:00Z"},
			{ID: "run-b-mid", PolicyID: "beta-cutoff", Status: RunStatusSucceeded, CompletedAt: "2026-12-19T10:00:00Z", DrillAt: "2026-12-19T10:00:00Z"},
			{ID: "run-a-new", PolicyID: "beta-cutoff", Status: RunStatusSucceeded, CompletedAt: "2026-12-19T11:00:00Z"},
			{ID: "run-f-fail", PolicyID: "beta-cutoff", Status: RunStatusFailed, CompletedAt: "2026-12-19T08:00:00Z"},
			{ID: "run-d-veryold", PolicyID: "beta-cutoff", Status: RunStatusSucceeded, CompletedAt: "2026-12-19T07:00:00Z"},
			{ID: "run-future", PolicyID: "delta-future", Status: RunStatusSucceeded, CompletedAt: "2026-12-19T13:00:00Z", DrillAt: "2026-12-19T13:00:00Z"},
			{ID: "run-active", PolicyID: "gamma-running", Status: RunStatusRunning},
			{ID: "run-dis-1", PolicyID: "zeta-disabled", Status: RunStatusSucceeded, CompletedAt: "2026-12-18T00:00:00Z"},
			{ID: "run-dis-2", PolicyID: "zeta-disabled", Status: RunStatusSucceeded, CompletedAt: "2026-12-17T00:00:00Z"},
		},
	})
	if err != nil {
		t.Fatalf("EvaluateSchedule: %v", err)
	}
	if !resp.OK {
		t.Fatalf("expected OK=true, got %+v", resp)
	}

	wantDueRuns := []DueRun{
		{PolicyID: "alpha-initial", Reason: "initial", DueAt: "2026-12-19T12:00:00Z"},
		{PolicyID: "beta-cutoff", Reason: "interval_elapsed", LastSucceededAt: "2026-12-19T11:00:00Z", DueAt: "2026-12-19T12:00:00Z"},
	}
	if !reflect.DeepEqual(resp.DueRuns, wantDueRuns) {
		t.Fatalf("DueRuns = %+v, want %+v", resp.DueRuns, wantDueRuns)
	}

	wantDueDrills := []DueDrill{
		{
			PolicyID:    "beta-cutoff",
			TargetRunID: "run-a-new",
			Reason:      "interval_elapsed",
			LastDrillAt: "2026-12-19T10:00:00Z",
			DueAt:       "2026-12-19T12:00:00Z",
		},
	}
	if !reflect.DeepEqual(resp.DueDrills, wantDueDrills) {
		t.Fatalf("DueDrills = %+v, want %+v", resp.DueDrills, wantDueDrills)
	}

	wantPrune := []string{"run-d-veryold", "run-z-old"}
	if !reflect.DeepEqual(resp.PruneRunIDs, wantPrune) {
		t.Fatalf("PruneRunIDs = %+v, want %+v", resp.PruneRunIDs, wantPrune)
	}
}

func TestEvaluateScheduleOvernightInitialDrillAndTieBreak(t *testing.T) {
	t.Parallel()

	eng, err := New(Config{})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	resp, err := eng.EvaluateSchedule(ScheduleDueRequest{
		Now: "2026-12-20T00:05:00Z",
		Policies: []SchedulePolicy{
			{ID: "nightly", Enabled: true, IntervalS: 86400, DrillIntervalS: 3600, RetainCount: 1},
			{ID: "policy-last-drill", Enabled: true, IntervalS: 600, DrillIntervalS: 3600, RetainCount: 2, LastDrillAt: "2026-12-19T23:30:00Z"},
		},
		Runs: []ScheduleRun{
			{ID: "r-1", PolicyID: "nightly", Status: RunStatusSucceeded, CompletedAt: "2026-12-19T23:00:00Z"},
			{ID: "r-2", PolicyID: "nightly", Status: RunStatusSucceeded, CompletedAt: "2026-12-19T23:00:00Z"},
			{ID: "p-1", PolicyID: "policy-last-drill", Status: RunStatusSucceeded, CompletedAt: "2026-12-19T23:50:00Z"},
		},
	})
	if err != nil {
		t.Fatalf("EvaluateSchedule: %v", err)
	}
	if len(resp.DueRuns) != 1 || resp.DueRuns[0].PolicyID != "policy-last-drill" {
		t.Fatalf("unexpected DueRuns: %+v", resp.DueRuns)
	}
	if len(resp.DueDrills) != 1 || resp.DueDrills[0].PolicyID != "nightly" || resp.DueDrills[0].TargetRunID != "r-2" || resp.DueDrills[0].Reason != "initial" {
		t.Fatalf("unexpected DueDrills: %+v", resp.DueDrills)
	}
	if !reflect.DeepEqual(resp.PruneRunIDs, []string{"r-1"}) {
		t.Fatalf("PruneRunIDs = %+v, want [r-1]", resp.PruneRunIDs)
	}
}

func TestEvaluateScheduleValidationAndHTTP(t *testing.T) {
	t.Parallel()

	eng, err := New(Config{})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	badCases := []struct {
		name string
		req  ScheduleDueRequest
	}{
		{name: "non-UTC now", req: ScheduleDueRequest{Now: "2026-12-19T12:00:00+02:00"}},
		{name: "invalid policy id", req: ScheduleDueRequest{Policies: []SchedulePolicy{{ID: "../bad", Enabled: true, IntervalS: 60, RetainCount: 1}}}},
		{name: "duplicate policy id", req: ScheduleDueRequest{Policies: []SchedulePolicy{
			{ID: "dup", Enabled: true, IntervalS: 60, RetainCount: 1},
			{ID: "dup", Enabled: true, IntervalS: 60, RetainCount: 1},
		}}},
		{name: "interval too small", req: ScheduleDueRequest{Policies: []SchedulePolicy{{ID: "p1", Enabled: true, IntervalS: 59, RetainCount: 1}}}},
		{name: "drill interval too small", req: ScheduleDueRequest{Policies: []SchedulePolicy{{ID: "p1", Enabled: true, IntervalS: 60, DrillIntervalS: 3599, RetainCount: 1}}}},
		{name: "retain count zero", req: ScheduleDueRequest{Policies: []SchedulePolicy{{ID: "p1", Enabled: true, IntervalS: 60, RetainCount: 0}}}},
		{name: "invalid last drill timestamp", req: ScheduleDueRequest{Policies: []SchedulePolicy{{ID: "p1", Enabled: true, IntervalS: 60, RetainCount: 1, LastDrillAt: "not-a-time"}}}},
		{name: "invalid run id", req: ScheduleDueRequest{Runs: []ScheduleRun{{ID: "bad/id", PolicyID: "p1", Status: RunStatusRunning}}}},
		{name: "duplicate run id", req: ScheduleDueRequest{Runs: []ScheduleRun{
			{ID: "r1", PolicyID: "p1", Status: RunStatusRunning},
			{ID: "r1", PolicyID: "p1", Status: RunStatusRunning},
		}}},
		{name: "invalid run status", req: ScheduleDueRequest{Runs: []ScheduleRun{{ID: "r1", PolicyID: "p1", Status: "queued"}}}},
		{name: "succeeded missing completed_at", req: ScheduleDueRequest{Runs: []ScheduleRun{{ID: "r1", PolicyID: "p1", Status: RunStatusSucceeded}}}},
		{name: "invalid drill_at", req: ScheduleDueRequest{Runs: []ScheduleRun{{ID: "r1", PolicyID: "p1", Status: RunStatusRunning, DrillAt: "2026-12-19T12:00:00+01:00"}}}},
		{name: "invalid policy_id on run", req: ScheduleDueRequest{Runs: []ScheduleRun{{ID: "r1", PolicyID: "bad/pol", Status: RunStatusRunning}}}},
		{name: "running invalid completed_at", req: ScheduleDueRequest{Runs: []ScheduleRun{{ID: "r1", PolicyID: "p1", Status: RunStatusRunning, CompletedAt: "bad"}}}},
		{name: "too many policies", req: ScheduleDueRequest{Policies: make([]SchedulePolicy, MaxSchedulePolicies+1)}},
	}
	for _, tc := range badCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if _, err := eng.EvaluateSchedule(tc.req); err == nil {
				t.Fatalf("expected error for %s", tc.name)
			}
		})
	}

	raw, _ := json.Marshal(ScheduleDueRequest{
		Now:      "2026-12-19T12:00:00Z",
		Policies: []SchedulePolicy{{ID: "core-db", Enabled: true, IntervalS: 3600, RetainCount: 3}},
	})
	rec := httptest.NewRecorder()
	eng.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/schedule-due", bytes.NewReader(raw)))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body = %s", rec.Code, rec.Body.String())
	}
	var httpResp ScheduleDueResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &httpResp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if !httpResp.OK || len(httpResp.DueRuns) != 1 || httpResp.DueDrills == nil || httpResp.PruneRunIDs == nil {
		t.Fatalf("unexpected HTTP response: %+v (raw: %s)", httpResp, rec.Body.String())
	}

	badRaw := []byte(`{"now":"2026-12-19T12:00:00Z","policies":[{"id":"p1","enabled":true,"interval_s":10,"retain_count":1}]}`)
	badRec := httptest.NewRecorder()
	eng.Handler().ServeHTTP(badRec, httptest.NewRequest(http.MethodPost, "/v1/schedule-due", bytes.NewReader(badRaw)))
	if badRec.Code != http.StatusBadRequest {
		t.Fatalf("bad schedule status = %d, want 400", badRec.Code)
	}
}
