package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"regexp"
	"sort"
	"strings"

	"github.com/SolidStateNetwork/Synapse/internal/audit"
	"github.com/SolidStateNetwork/Synapse/internal/gatecheck"
	"github.com/SolidStateNetwork/Synapse/internal/store"
)

var cliGateEvalIDRx = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

func runGateSubcommand(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		return errors.New("usage: synapse gate <status|evaluate|export> [flags]")
	}
	sub := strings.TrimSpace(args[0])
	switch sub {
	case "status", "evaluate", "export":
	default:
		return fmt.Errorf("unknown gate subcommand %q (expected status, evaluate, or export)", sub)
	}

	fs := flag.NewFlagSet("synapse gate "+sub, flag.ContinueOnError)
	fs.SetOutput(stderr)
	var (
		format          string
		shadowDays      int
		panicShadowDays int
		standbyDays     int
		persist         bool
		dataDirFlag     string
		limit           int
		evaluationID    string
		jsonOut         bool
	)
	fs.StringVar(&format, "format", "json", "Output format (json|markdown)")
	fs.IntVar(&shadowDays, "shadow-days", 0, "Override advisory shadow days target")
	fs.IntVar(&panicShadowDays, "panic-shadow-days", 0, "Override advisory panic shadow days target")
	fs.IntVar(&standbyDays, "standby-days", 0, "Override advisory standby days target")
	fs.BoolVar(&persist, "persist", false, "Persist evaluation row to replacement_gate_evaluations")
	fs.StringVar(&dataDirFlag, "data-dir", "", "Override SYNAPSE_DATA_DIR path")
	fs.IntVar(&limit, "limit", 20, "Maximum evaluations returned by status (1..200)")
	fs.StringVar(&evaluationID, "evaluation-id", "", "Export a specific persisted evaluation ID")
	fs.BoolVar(&jsonOut, "json", false, "Emit JSON output")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return errors.New("unexpected positional arguments")
	}

	format = strings.ToLower(strings.TrimSpace(format))
	if format != "json" && format != "markdown" {
		return errors.New("--format must be json or markdown")
	}
	if jsonOut {
		format = "json"
	}
	if limit < 1 || limit > 200 {
		return errors.New("--limit must be between 1 and 200")
	}
	evalID := strings.TrimSpace(evaluationID)
	if evalID != "" && (!cliGateEvalIDRx.MatchString(evalID) || strings.Contains(evalID, "..")) {
		return errors.New("invalid --evaluation-id")
	}

	dataDir, err := resolveOrCreateDataDir(dataDirFlag)
	if err != nil {
		return err
	}
	st, err := store.OpenDataDir(ctx, dataDir)
	if err != nil {
		return fmt.Errorf("open store: %w", err)
	}
	defer st.Close()
	aud, err := audit.New(st)
	if err != nil {
		return fmt.Errorf("init audit logger: %w", err)
	}

	switch sub {
	case "status":
		return execGateStatus(ctx, stdout, st, limit)
	case "evaluate":
		rep, evalErr := gatecheck.Evaluate(ctx, st, aud, gatecheck.Config{
			ShadowDaysTarget:      shadowDays,
			PanicShadowDaysTarget: panicShadowDays,
			StandbyDaysTarget:     standbyDays,
			Actor:                 "cli:local",
			Persist:               persist,
		})
		if evalErr != nil {
			return evalErr
		}
		if persist {
			_, _ = aud.Append(ctx, audit.EntryInput{
				Actor:   "cli:local",
				Action:  "gates.evaluate",
				Target:  "replacement_gates",
				Status:  "ok",
				Summary: fmt.Sprintf("Evaluated replacement gates: verdict=%s ready=%d blocked=%d", rep.OverallVerdict, rep.ReadyTracks, rep.BlockedTracks),
				Details: map[string]any{
					"verdict":         rep.OverallVerdict,
					"ready_tracks":    rep.ReadyTracks,
					"blocked_tracks":  rep.BlockedTracks,
					"cutover_allowed": false,
				},
			})
		}
		return writeGateReport(stdout, rep, format)
	default:
		var rep *gatecheck.Report
		if evalID != "" {
			rep, err = loadCLIGateReport(ctx, st, evalID)
			if err != nil {
				return err
			}
		} else {
			rep, err = gatecheck.Evaluate(ctx, st, aud, gatecheck.Config{
				Actor:   "cli:local",
				Persist: false,
			})
			if err != nil {
				return err
			}
		}
		return writeGateReport(stdout, rep, format)
	}
}

func execGateStatus(ctx context.Context, stdout io.Writer, st *store.Store, limit int) error {
	evals, err := st.ListReplacementGateEvaluations(ctx, "", limit)
	if err != nil {
		return err
	}
	if evals == nil {
		evals = []store.ReplacementGateEvaluation{}
	}
	var latest *store.ReplacementGateEvaluation
	if len(evals) > 0 {
		l := evals[0]
		latest = &l
	}
	return writeCLIJSON(stdout, map[string]any{
		"ok":                     true,
		"cutover_allowed":        false,
		"advisory_estimate_e16":  true,
		"owner_signoff_required": true,
		"defaults": map[string]int{
			"shadow_days_target":       gatecheck.DefaultShadowDaysTarget,
			"panic_shadow_days_target": gatecheck.DefaultPanicShadowDaysTarget,
			"standby_days_target":      gatecheck.DefaultStandbyDaysTarget,
		},
		"latest":      latest,
		"evaluations": evals,
	})
}

func loadCLIGateReport(ctx context.Context, st *store.Store, evalID string) (*gatecheck.Report, error) {
	row, err := st.GetReplacementGateEvaluation(ctx, evalID)
	if err != nil {
		return nil, err
	}
	var tracks []gatecheck.TrackReport
	if err := json.Unmarshal([]byte(row.TracksJSON), &tracks); err != nil {
		return nil, err
	}
	reasonSet := make(map[string]struct{})
	auditReason := ""
	if !row.AuditChainValid {
		auditReason = "audit_chain_invalid"
		reasonSet[auditReason] = struct{}{}
	} else if row.AuditEntryCount == 0 {
		auditReason = "audit_chain_empty"
		reasonSet[auditReason] = struct{}{}
	}
	for _, tr := range tracks {
		if tr.Verdict != gatecheck.VerdictReadyForOwnerReview {
			for _, rc := range tr.ReasonCodes {
				reasonSet[rc] = struct{}{}
			}
		}
	}
	reasons := make([]string, 0, len(reasonSet))
	for rc := range reasonSet {
		reasons = append(reasons, rc)
	}
	sort.Strings(reasons)
	return &gatecheck.Report{
		SchemaVersion:         gatecheck.SchemaVersion,
		OverallVerdict:        row.OverallVerdict,
		ReadyTracks:           row.ReadyTracks,
		BlockedTracks:         row.BlockedTracks,
		ShadowDaysTarget:      row.ShadowDaysTarget,
		PanicShadowDaysTarget: row.PanicShadowDaysTarget,
		StandbyDaysTarget:     row.StandbyDaysTarget,
		AdvisoryEstimateE16:   true,
		OwnerSignoffRequired:  true,
		CutoverAllowed:        false,
		AuditChainValid:       row.AuditChainValid,
		AuditEntryCount:       row.AuditEntryCount,
		AuditReason:           auditReason,
		ReasonCodes:           reasons,
		Tracks:                tracks,
		ReportSHA256:          row.ReportSHA256,
		Actor:                 row.Actor,
		EvaluatedAt:           row.EvaluatedAt,
	}, nil
}

func writeGateReport(stdout io.Writer, rep *gatecheck.Report, format string) error {
	if format == "markdown" {
		md, err := gatecheck.RenderMarkdown(rep)
		if err != nil {
			return err
		}
		_, err = io.WriteString(stdout, md)
		return err
	}
	raw, err := gatecheck.RenderJSON(rep)
	if err != nil {
		return err
	}
	_, err = stdout.Write(raw)
	return err
}
