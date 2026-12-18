package logs

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestDetectBurst_BoundariesScrubbingAndIdempotency(t *testing.T) {
	t.Parallel()

	fixedNow := time.Date(2026, 12, 18, 9, 5, 0, 0, time.UTC)
	eng, err := New(Config{
		Clock: func() time.Time { return fixedNow },
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	handler := eng.Handler()

	vaultSecret := "burst-vault-secret-xyz987"
	longTail := strings.Repeat("retry-failed-", 25)

	entries := []BurstInputEntry{
		// Outside window (1 second before window start 09:00:00Z): ignored.
		{TS: "2026-12-18T08:59:59Z", Level: "error", Message: "too old error"},
		// Exact lower boundary (now - 300s == 09:00:00Z): counted (1).
		{TS: "2026-12-18T09:00:00Z", Level: "error", Message: "lower boundary error"},
		// Non-error inside window: ignored.
		{TS: "2026-12-18T09:01:00Z", Level: "warn", Message: "warning only"},
		{TS: "2026-12-18T09:01:30Z", Level: "info", Message: "info only"},
		// Fatal & critical normalized to error: counted (2, 3).
		{TS: "2026-12-18T09:02:00Z", Level: "fatal", Message: "fatal worker crash"},
		{TS: "2026-12-18T09:03:00Z", Level: "CRITICAL", Message: "critical storage stall"},
		// Exact upper boundary (now == 09:05:00Z) with secrets + >240 chars: counted (4).
		{
			TS:      "2026-12-18T09:05:00Z",
			Level:   "error",
			Message: "db auth failed secret=" + vaultSecret + " token=syn_sess_99887766 " + longTail,
		},
		// Future entry (1 second after now): ignored.
		{TS: "2026-12-18T09:05:01Z", Level: "error", Message: "future clock skew error"},
	}

	callBurst := func(t *testing.T, threshold int) DetectBurstResponse {
		t.Helper()
		raw, err := json.Marshal(DetectBurstRequest{
			Source:        SourceJournald,
			Target:        "synapse.service",
			Now:           "2026-12-18T09:05:00Z",
			WindowSeconds: 300,
			Threshold:     threshold,
			Entries:       entries,
			RedactSecrets: []string{vaultSecret},
		})
		if err != nil {
			t.Fatalf("Marshal: %v", err)
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/detect-burst", bytes.NewReader(raw)))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
		}
		if strings.Contains(rec.Body.String(), vaultSecret) || strings.Contains(rec.Body.String(), "99887766") {
			t.Fatalf("detect-burst leaked secret: %s", rec.Body.String())
		}
		var resp DetectBurstResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("Unmarshal: %v", err)
		}
		return resp
	}

	// Below threshold (4 < 5): no burst event emitted.
	below := callBurst(t, 5)
	if !below.OK || below.BurstDetected || below.ErrorCount != 4 || below.Event != nil {
		t.Fatalf("expected burst_detected=false with 4 errors < threshold 5, got %+v", below)
	}

	// At threshold (4 >= 4): burst detected with scrubbed, <=240-char sample_message.
	hit1 := callBurst(t, 4)
	hit2 := callBurst(t, 4)
	if !hit1.OK || !hit1.BurstDetected || hit1.ErrorCount != 4 || hit1.Event == nil {
		t.Fatalf("expected burst_detected=true at threshold 4, got %+v", hit1)
	}
	ev := hit1.Event
	if ev.Topic != TopicErrorBurstDetected || ev.Source != SourceJournald || ev.Target != "synapse.service" {
		t.Fatalf("unexpected burst event metadata: %+v", ev)
	}
	if ev.ErrorCount != 4 || ev.WindowSeconds != 300 || ev.DetectedAt != "2026-12-18T09:05:00Z" {
		t.Fatalf("unexpected burst event counts/timestamps: %+v", ev)
	}
	if len(ev.SampleMessage) == 0 || len(ev.SampleMessage) > MaxBurstSampleLen || !utf8.ValidString(ev.SampleMessage) {
		t.Fatalf("sample_message len = %d (max %d), valid=%v: %q", len(ev.SampleMessage), MaxBurstSampleLen, utf8.ValidString(ev.SampleMessage), ev.SampleMessage)
	}
	if !strings.Contains(ev.SampleMessage, RedactedPlaceholder) {
		t.Fatalf("expected scrubbed placeholder in sample_message: %q", ev.SampleMessage)
	}
	if ev.IdempotencyKey == "" || ev.IdempotencyKey != hit2.Event.IdempotencyKey {
		t.Fatalf("idempotency_key not deterministic: %q vs %q", ev.IdempotencyKey, hit2.Event.IdempotencyKey)
	}

	// Different threshold / window produces a distinct idempotency_key.
	hit3 := callBurst(t, 3)
	if hit3.Event == nil || hit3.Event.IdempotencyKey == ev.IdempotencyKey {
		t.Fatalf("expected distinct idempotency_key for different threshold: %+v", hit3.Event)
	}
}

func TestDetectBurst_ValidationErrors(t *testing.T) {
	t.Parallel()

	eng, err := New(Config{})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	handler := eng.Handler()

	cases := []struct {
		name string
		body string
	}{
		{name: "invalid source", body: `{"source":"bad","target":"synapse.service"}`},
		{name: "invalid target", body: `{"source":"journald","target":"--flag"}`},
		{name: "invalid now timestamp", body: `{"source":"journald","target":"synapse.service","now":"yesterday"}`},
		{name: "negative window_seconds", body: `{"source":"journald","target":"synapse.service","window_seconds":-5}`},
		{name: "excessive window_seconds", body: `{"source":"journald","target":"synapse.service","window_seconds":90000}`},
		{name: "negative threshold", body: `{"source":"journald","target":"synapse.service","threshold":-1}`},
		{name: "excessive threshold", body: `{"source":"journald","target":"synapse.service","threshold":501}`},
		{name: "malformed entry timestamp", body: `{"source":"journald","target":"synapse.service","entries":[{"ts":"bad-ts","level":"error","message":"boom"}]}`},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/detect-burst", strings.NewReader(tc.body)))
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400; body = %s", rec.Code, rec.Body.String())
			}
		})
	}

	// Direct Engine.DetectBurst call with defaults (clock now, default window 300s, default threshold 5) + batch size cap.
	directResp, err := eng.DetectBurst(DetectBurstRequest{
		Source:  SourceDocker,
		Target:  "synapse-core",
		Entries: nil,
	})
	if err != nil || !directResp.OK || directResp.BurstDetected || directResp.WindowSeconds != DefaultBurstWindowSeconds || directResp.Threshold != DefaultBurstThreshold {
		t.Fatalf("unexpected direct DetectBurst defaults: (%+v, %v)", directResp, err)
	}
	tooMany := make([]BurstInputEntry, MaxBurstEntries+1)
	if _, err := eng.DetectBurst(DetectBurstRequest{
		Source:  SourceDocker,
		Target:  "synapse-core",
		Entries: tooMany,
	}); err == nil {
		t.Fatal("expected error when entries exceed MaxBurstEntries")
	}
}
