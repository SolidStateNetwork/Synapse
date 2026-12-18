package logs

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/modulecontract"
)

type stubLogSource struct {
	entries   []RawEntry
	truncated bool
	err       error
}

func (s stubLogSource) Fetch(_ context.Context, _ SourceRequest) ([]RawEntry, bool, error) {
	if s.err != nil {
		return nil, false, s.err
	}
	return s.entries, s.truncated, nil
}

func TestQueryEndpoint_FilteringScrubbingPaginationAndByteCap(t *testing.T) {
	t.Parallel()

	workspaceDir := t.TempDir()
	vaultSecret := "vault-db-password-supersecret"
	logLines := []string{
		"2026-12-18T08:00:00Z INFO startup complete token=syn_setup_boot123",
		"2026-12-18T08:01:00Z WARN slow query auth=" + vaultSecret,
		"2026-12-18T08:02:00Z ERROR database timeout secret=" + vaultSecret,
		"2026-12-18T08:03:00Z ERROR replica retry Bearer my-jwt-secret-token",
		"2026-12-18T08:04:00Z INFO healthcheck green",
	}
	if err := os.WriteFile(filepath.Join(workspaceDir, "app.log"), []byte(strings.Join(logLines, "\n")+"\n"), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	eng, err := New(Config{
		ModuleToken:   "query-token",
		WorkspaceRoot: workspaceDir,
		Clock:         func() time.Time { return time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC) },
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	handler := eng.Handler()

	doQuery := func(t *testing.T, payload map[string]any) (*httptest.ResponseRecorder, QueryResponse) {
		t.Helper()
		raw, err := json.Marshal(payload)
		if err != nil {
			t.Fatalf("Marshal: %v", err)
		}
		req := httptest.NewRequest(http.MethodPost, "/v1/query", bytes.NewReader(raw))
		req.Header.Set(modulecontract.ModuleTokenHeader, "query-token")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		var resp QueryResponse
		_ = json.Unmarshal(rec.Body.Bytes(), &resp)
		return rec, resp
	}

	// 1. Filter by level=error + time window + Vault secret scrubbing.
	rec, resp := doQuery(t, map[string]any{
		"source":         "workspace",
		"target":         "app.log",
		"level":          "error",
		"since":          "2026-12-18T08:01:30Z",
		"until":          "2026-12-18T08:03:30Z",
		"redact_secrets": []string{vaultSecret},
	})
	if rec.Code != http.StatusOK || !resp.OK {
		t.Fatalf("status=%d resp=%+v body=%s", rec.Code, resp, rec.Body.String())
	}
	if len(resp.Entries) != 2 || resp.RedactedTotal != 2 {
		t.Fatalf("got %d entries (redacted_total=%d), want 2 entries and redacted_total=2: %+v", len(resp.Entries), resp.RedactedTotal, resp.Entries)
	}
	if strings.Contains(rec.Body.String(), vaultSecret) || strings.Contains(rec.Body.String(), "my-jwt-secret-token") {
		t.Fatalf("query response leaked secret: %s", rec.Body.String())
	}

	// 2. Substring search operates AFTER ScrubLine so secret-substring oracle fails closed.
	_, oracleResp := doQuery(t, map[string]any{
		"source":         "workspace",
		"target":         "app.log",
		"contains":       "vault-db-password",
		"redact_secrets": []string{vaultSecret},
	})
	if len(oracleResp.Entries) != 0 {
		t.Fatalf("secret substring oracle matched %d entries, want 0", len(oracleResp.Entries))
	}

	// 3. Cursor pagination across pages with limit=2.
	_, page1 := doQuery(t, map[string]any{
		"source":         "workspace",
		"target":         "app.log",
		"limit":          2,
		"redact_secrets": []string{vaultSecret},
	})
	if len(page1.Entries) != 2 || !page1.Truncated || page1.NextCursor == "" {
		t.Fatalf("unexpected page1: %+v", page1)
	}
	_, page2 := doQuery(t, map[string]any{
		"source":         "workspace",
		"target":         "app.log",
		"limit":          2,
		"cursor":         page1.NextCursor,
		"redact_secrets": []string{vaultSecret},
	})
	if len(page2.Entries) != 2 || !page2.Truncated || page2.NextCursor == "" {
		t.Fatalf("unexpected page2: %+v", page2)
	}
	_, page3 := doQuery(t, map[string]any{
		"source":         "workspace",
		"target":         "app.log",
		"limit":          2,
		"cursor":         page2.NextCursor,
		"redact_secrets": []string{vaultSecret},
	})
	if len(page3.Entries) != 1 || page3.Truncated || page3.NextCursor != "" {
		t.Fatalf("unexpected page3: %+v", page3)
	}

	// 4. Payload byte cap (<= 512 KiB default; test tight cap too).
	var bigEntries []RawEntry
	bigLine := strings.Repeat("A", 4096)
	for i := range 200 {
		bigEntries = append(bigEntries, RawEntry{
			Timestamp: time.Date(2026, 12, 18, 8, 0, i%60, 0, time.UTC),
			Level:     "info",
			Message:   fmt.Sprintf("entry-%03d %s", i, bigLine),
		})
	}
	capEng, err := New(Config{
		Sources: map[SourceKind]LogSource{
			SourceJournald: stubLogSource{entries: bigEntries},
		},
	})
	if err != nil {
		t.Fatalf("New capEng: %v", err)
	}
	rawReq, _ := json.Marshal(map[string]any{
		"source": "journald",
		"target": "synapse.service",
		"limit":  500,
	})
	capRec := httptest.NewRecorder()
	capEng.Handler().ServeHTTP(capRec, httptest.NewRequest(http.MethodPost, "/v1/query", bytes.NewReader(rawReq)))
	if capRec.Code != http.StatusOK {
		t.Fatalf("capRec status = %d", capRec.Code)
	}
	if capRec.Body.Len() > DefaultMaxBytes {
		t.Fatalf("response payload %d bytes exceeds DefaultMaxBytes %d", capRec.Body.Len(), DefaultMaxBytes)
	}
	var capResp QueryResponse
	if err := json.Unmarshal(capRec.Body.Bytes(), &capResp); err != nil {
		t.Fatalf("Unmarshal capResp: %v", err)
	}
	if !capResp.Truncated || capResp.NextCursor == "" || len(capResp.Entries) >= 200 {
		t.Fatalf("expected byte-capped truncated response with next_cursor, got len=%d truncated=%v cursor=%q", len(capResp.Entries), capResp.Truncated, capResp.NextCursor)
	}
}

func TestQueryEndpoint_ValidationAndSanitizedSourceErrors(t *testing.T) {
	t.Parallel()

	eng, err := New(Config{
		Sources: map[SourceKind]LogSource{
			SourceJournald: stubLogSource{err: fmt.Errorf("%w: /secret/os/path leaked_token_xyz", ErrSourceRead)},
			SourceDocker:   stubLogSource{err: ErrTargetNotFound},
		},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	handler := eng.Handler()

	badRequests := []struct {
		name string
		body string
	}{
		{name: "invalid source", body: `{"source":"unknown","target":"app"}`},
		{name: "flag injection target", body: `{"source":"journald","target":"-u"}`},
		{name: "traversal target", body: `{"source":"workspace","target":"../etc/passwd"}`},
		{name: "limit over 500", body: `{"source":"journald","target":"synapse.service","limit":501}`},
		{name: "negative limit", body: `{"source":"journald","target":"synapse.service","limit":-1}`},
		{name: "invalid level", body: `{"source":"journald","target":"synapse.service","level":"trace"}`},
		{name: "invalid since", body: `{"source":"journald","target":"synapse.service","since":"not-a-date"}`},
		{name: "invalid until", body: `{"source":"journald","target":"synapse.service","until":"not-a-date"}`},
		{name: "since after until", body: `{"source":"journald","target":"synapse.service","since":"2026-12-18T10:00:00Z","until":"2026-12-18T09:00:00Z"}`},
		{name: "invalid cursor", body: `{"source":"journald","target":"synapse.service","cursor":"!!!bad!!!"}`},
		{name: "malformed base64 cursor", body: `{"source":"journald","target":"synapse.service","cursor":"%%%"}`},
	}

	for _, tc := range badRequests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/query", strings.NewReader(tc.body)))
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400; body = %s", rec.Code, rec.Body.String())
			}
		})
	}

	// Source read failure returns fixed error_class and never echoes OS details or secrets.
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/query", strings.NewReader(`{"source":"journald","target":"synapse.service","redact_secrets":["my-top-secret-123"]}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 sanitized error envelope", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "leaked_token_xyz") || strings.Contains(rec.Body.String(), "/secret/os/path") || strings.Contains(rec.Body.String(), "my-top-secret-123") {
		t.Fatalf("source failure leaked internal error or secret: %s", rec.Body.String())
	}
	var errResp QueryResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &errResp); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	if errResp.OK || errResp.ErrorClass != ErrClassReadError || len(errResp.Entries) != 0 {
		t.Fatalf("unexpected source error response: %+v", errResp)
	}

	// Missing workspace source returns unavailable error_class.
	recUnavail := httptest.NewRecorder()
	handler.ServeHTTP(recUnavail, httptest.NewRequest(http.MethodPost, "/v1/query", strings.NewReader(`{"source":"workspace","target":"app.log"}`)))
	var unavailResp QueryResponse
	_ = json.Unmarshal(recUnavail.Body.Bytes(), &unavailResp)
	if unavailResp.OK || unavailResp.ErrorClass != ErrClassUnavailable {
		t.Fatalf("expected unavailable error_class, got %+v", unavailResp)
	}

	// Direct Engine.Query API, error classifications, RawTS/fallback timestamps, cursor past end, and single-entry UTF-8 byte cap.
	fixedClock := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	multiEng, err := New(Config{
		Clock:    func() time.Time { return fixedClock },
		MaxLines: 10,
		MaxBytes: 600,
		Sources: map[SourceKind]LogSource{
			SourceWorkspace: stubLogSource{
				entries: []RawEntry{
					{RawTS: "2026-12-18T09:30:00Z", Level: "WARN", Message: "first entry " + strings.Repeat("ä", 300)},
					{Message: "second entry without timestamp"},
				},
			},
			SourceDocker:   stubLogSource{err: ErrSourceTimeout},
			SourceJournald: stubLogSource{err: ErrInvalidTarget},
		},
	})
	if err != nil {
		t.Fatalf("New multiEng: %v", err)
	}

	if badResp, qErr := multiEng.Query(context.Background(), QueryRequest{Source: "bad", Target: "x"}); qErr == nil || badResp.OK {
		t.Fatalf("expected direct Query validation error, got (%+v, %v)", badResp, qErr)
	}
	firstPage, qErr := multiEng.Query(context.Background(), QueryRequest{
		Source: SourceWorkspace,
		Target: "app.log",
		Limit:  50,
	})
	if qErr != nil || !firstPage.OK || !firstPage.Truncated || len(firstPage.Entries) != 1 || !strings.HasSuffix(firstPage.Entries[0].Message, "...") {
		t.Fatalf("expected single oversized UTF-8 entry capped cleanly, got (%+v, %v)", firstPage, qErr)
	}
	pastEnd, qErr := multiEng.Query(context.Background(), QueryRequest{
		Source: SourceWorkspace,
		Target: "app.log",
		Cursor: encodeCursor(99),
	})
	if qErr != nil || !pastEnd.OK || len(pastEnd.Entries) != 0 || pastEnd.NextCursor != "" {
		t.Fatalf("expected empty page past cursor end, got (%+v, %v)", pastEnd, qErr)
	}
	timeoutResp, _ := multiEng.Query(context.Background(), QueryRequest{Source: SourceDocker, Target: "synapse-core"})
	if timeoutResp.ErrorClass != ErrClassTimeout {
		t.Fatalf("expected timeout error_class, got %+v", timeoutResp)
	}
	invTargetResp, _ := multiEng.Query(context.Background(), QueryRequest{Source: SourceJournald, Target: "synapse.service"})
	if invTargetResp.ErrorClass != ErrClassInvalidTarget {
		t.Fatalf("expected invalid_target error_class, got %+v", invTargetResp)
	}
	notFoundResp, _ := eng.Query(context.Background(), QueryRequest{Source: SourceDocker, Target: "synapse-core"})
	if notFoundResp.ErrorClass != ErrClassNotFound {
		t.Fatalf("expected not_found error_class, got %+v", notFoundResp)
	}

	// Verify cursor helper rejections, classifySourceFetchError branches, and capUTF8Bytes edge bounds.
	if c, _ := classifySourceFetchError(ErrInvalidSource); c != ErrClassInvalidSource {
		t.Fatalf("classify ErrInvalidSource = %q", c)
	}
	if c, _ := classifySourceFetchError(ErrSourceUnavailable); c != ErrClassUnavailable {
		t.Fatalf("classify ErrSourceUnavailable = %q", c)
	}
	for _, badCur := range []string{"YWJj", encodeCursor(-5), "djE6", "djE6KzU"} {
		if _, err := decodeCursor(badCur); err == nil {
			t.Fatalf("decodeCursor(%q) expected error", badCur)
		}
	}
	if capUTF8Bytes("hello", 0) != "" || capUTF8Bytes("hello", 2) != ".." {
		t.Fatalf("unexpected small capUTF8Bytes bounds")
	}
}
