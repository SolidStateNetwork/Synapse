package gatecheck

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/audit"
)

func TestHardeningMalformedAndFutureTimestampsAndPanicEmpty(t *testing.T) {
	st, lg := openTestEnv(t)
	ctx := context.Background()
	fixedNow := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	start := fixedNow.Add(-29 * 24 * time.Hour)
	end := fixedNow.Add(-24 * time.Hour)
	seedAllTracksReady(t, st, lg, start, end)

	// F-01: Malformed security_findings.first_seen_at with valid last_seen_at must NOT yield 2.4M days.
	tValid := end.Format(time.RFC3339)
	if _, err := st.WriterDB().ExecContext(ctx,
		`INSERT INTO security_findings (id,category,severity,summary,first_seen_at,last_seen_at) VALUES ('sf-bad','fim','low','bad','not-a-date',?)`,
		tValid,
	); err != nil {
		t.Fatal(err)
	}
	// F-03: Future-dated timestamp beyond nowUTC must be ignored for shadow span.
	futureTS := fixedNow.Add(365 * 24 * time.Hour).Format(time.RFC3339)
	if _, err := st.WriterDB().ExecContext(ctx,
		`INSERT INTO health_probe_samples (monitor_id,ts,state) VALUES ('hm1',?,'up')`,
		futureTS,
	); err != nil {
		t.Fatal(err)
	}

	// F-04: Empty panic_action_log must emit panic_action_chain_empty and block Track 5.
	if _, err := st.WriterDB().ExecContext(ctx, `DELETE FROM panic_action_log`); err != nil {
		t.Fatal(err)
	}

	rep, err := Evaluate(ctx, st, lg, Config{Now: func() time.Time { return fixedNow }})
	if err != nil {
		t.Fatalf("Evaluate: %v", err)
	}
	if rep.Tracks[0].ObservedShadowDays != 28 {
		t.Fatalf("F-03 future timestamp leaked into Track 1 span: got %d days, want 28", rep.Tracks[0].ObservedShadowDays)
	}
	if rep.Tracks[5].ObservedShadowDays != 28 {
		t.Fatalf("F-01 malformed first_seen_at corrupted Track 6 span: got %d days, want 28", rep.Tracks[5].ObservedShadowDays)
	}
	t5 := rep.Tracks[4]
	if t5.Verdict != VerdictBlocked || !strings.Contains(strings.Join(t5.ReasonCodes, ","), "panic_action_chain_empty") {
		t.Fatalf("F-04 expected panic_action_chain_empty on Track 5, got %+v", t5)
	}
	if t5.Criteria[1].Status != StatusBlocked {
		t.Fatalf("F-04 expected Track 5 live_drill blocked when panic_action_log empty, got %+v", t5.Criteria[1])
	}

	// Verify querySpanDays returns 0 cleanly when only hi.Valid is set (lo is NULL).
	days, err := querySpanDays(ctx, st.ReaderDB(), fixedNow, []spanQuery{
		{label: "only_hi", sql: `SELECT NULL, julianday(:now)`},
	})
	if err != nil || days != 0 {
		t.Fatalf("F-01 expected 0 days when min is NULL, got %d (%v)", days, err)
	}
}

func TestHardeningActorTypedNilNegativeAuditAndCompanionReasons(t *testing.T) {
	st, lg := openTestEnv(t)
	ctx := context.Background()

	// F-08: Reject control chars, unsafe symbols, and whitespace-only Actor values.
	for _, badActor := range []string{"   ", "admin\nline", "admin|pipe", "admin`tick`", "admin<script>"} {
		if _, err := Evaluate(ctx, st, lg, Config{Actor: badActor}); !errors.Is(err, ErrInvalidConfig) {
			t.Errorf("Actor %q: want ErrInvalidConfig, got %v", badActor, err)
		}
	}

	// F-09: Guard typed-nil *audit.Logger and negative TotalEntries.
	var typedNil *audit.Logger
	if _, err := Evaluate(ctx, st, typedNil, Config{}); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("typed-nil *audit.Logger: want ErrInvalidConfig, got %v", err)
	}
	repNeg, err := Evaluate(ctx, st, stubAuditVerifier{report: &audit.VerifyReport{Valid: true, TotalEntries: -1}}, Config{})
	if err != nil || repNeg.OverallVerdict != VerdictBlocked || repNeg.AuditReason != "audit_verify_error" {
		t.Fatalf("negative TotalEntries: expected audit_verify_error, got %+v (%v)", repNeg, err)
	}

	// F-10: Empty store must report system_update_plan_missing on Track 7 and compliance_report_missing on Track 8.
	repEmpty, err := Evaluate(ctx, st, lg, Config{})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(repEmpty.Tracks[6].ReasonCodes, ","), "system_update_plan_missing") {
		t.Fatalf("Track 7 missing system_update_plan_missing: %+v", repEmpty.Tracks[6].ReasonCodes)
	}
	if !strings.Contains(strings.Join(repEmpty.Tracks[7].ReasonCodes, ","), "compliance_report_missing") {
		t.Fatalf("Track 8 missing compliance_report_missing: %+v", repEmpty.Tracks[7].ReasonCodes)
	}
}

func TestHardeningRenderMarkdownEscapingAndMetadata(t *testing.T) {
	rep := &Report{
		SchemaVersion:         SchemaVersion,
		OverallVerdict:        VerdictBlocked,
		ShadowDaysTarget:      21,
		PanicShadowDaysTarget: 42,
		StandbyDaysTarget:     60,
		AdvisoryEstimateE16:   true,
		OwnerSignoffRequired:  true,
		CutoverAllowed:        false,
		AuditChainValid:       false,
		AuditEntryCount:       0,
		AuditReason:           "bad|<reason>\n`x`",
		ReportSHA256:          strings.Repeat("a", 64),
		Actor:                 "ops@host",
		EvaluatedAt:           "2026-12-26T12:00:00Z",
		Tracks: []TrackReport{
			{
				ID:                 "t1|<script>",
				Phase:              "P3",
				Verdict:            VerdictBlocked,
				ObservedShadowDays: 1,
				ShadowDaysTarget:   21,
				ReasonCodes:        []string{"r1|r2\n`tick`"},
				RollbackAnchor:     "anchor\\path",
				Notes:              []string{"note <tag> `code`"},
			},
		},
	}
	md, err := RenderMarkdown(rep)
	if err != nil {
		t.Fatalf("RenderMarkdown: %v", err)
	}
	for _, forbidden := range []string{"<script>", "<reason>", "<tag>", "`tick`", "`code`"} {
		if strings.Contains(md, forbidden) {
			t.Errorf("RenderMarkdown leaked unescaped %q", forbidden)
		}
	}
	for _, want := range []string{
		"- actor: `ops@host`",
		"- advisory_estimate_e16: `true`",
		"Thresholds (`21`, `42`, and `60` days)",
		`r1\|r2 'tick'`,
		`t1\|&lt;script&gt;`,
		`anchor\\path`,
	} {
		if !strings.Contains(md, want) {
			t.Errorf("RenderMarkdown missing %q in:\n%s", want, md)
		}
	}
}

func TestHardeningTracksPayloadTooLarge(t *testing.T) {
	tracks := []TrackReport{{ID: "oversized", Notes: []string{strings.Repeat("x", MaxTracksJSONBytes+1)}}}
	if _, err := marshalTracksJSON(tracks, MaxTracksJSONBytes); !errors.Is(err, ErrTracksPayloadTooLarge) {
		t.Fatalf("expected ErrTracksPayloadTooLarge, got %v", err)
	}
	if _, err := marshalTracksJSON([]TrackReport{{ID: "ok"}}, MaxTracksJSONBytes); err != nil {
		t.Fatalf("expected small payload to succeed, got %v", err)
	}
}
