package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/audit"
	"github.com/SolidStateNetwork/Synapse/internal/cockpitsvc"
	"github.com/SolidStateNetwork/Synapse/internal/events"
	"github.com/SolidStateNetwork/Synapse/internal/store"
)

func runUsageSubcommand(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 || strings.TrimSpace(args[0]) != "export" {
		return errors.New("usage: synapse usage export [--data-dir <path>] [--tenant-id <id>] --from <RFC3339> --to <RFC3339> [--format json|csv] [--json] [--persist]")
	}
	fs := flag.NewFlagSet("synapse usage export", flag.ContinueOnError)
	fs.SetOutput(stderr)

	var (
		dataDirFlag string
		tenantID    string
		fromFlag    string
		periodStart string
		toFlag      string
		periodEnd   string
		format      string
		jsonOut     bool
		persist     bool
	)
	fs.StringVar(&dataDirFlag, "data-dir", "", "Override SYNAPSE_DATA_DIR path")
	fs.StringVar(&tenantID, "tenant-id", "default", "Tenant ID for clean-room N2 usage export")
	fs.StringVar(&fromFlag, "from", "", "Start of UTC export window (RFC3339/RFC3339Nano, alias of --period-start)")
	fs.StringVar(&periodStart, "period-start", "", "Start of UTC export window (RFC3339/RFC3339Nano)")
	fs.StringVar(&toFlag, "to", "", "Exclusive end of UTC export window (RFC3339/RFC3339Nano, alias of --period-end)")
	fs.StringVar(&periodEnd, "period-end", "", "Exclusive end of UTC export window (RFC3339/RFC3339Nano)")
	fs.StringVar(&format, "format", cockpitsvc.FormatJSON, "Output format (json|csv)")
	fs.BoolVar(&jsonOut, "json", false, "Emit deterministic JSON output")
	fs.BoolVar(&persist, "persist", false, "Persist export metadata row in SQLite erp_usage_exports")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return errors.New("unexpected positional arguments")
	}

	rawStart, err := resolveTimeAlias("--from", fromFlag, "--period-start", periodStart)
	if err != nil {
		return err
	}
	rawEnd, err := resolveTimeAlias("--to", toFlag, "--period-end", periodEnd)
	if err != nil {
		return err
	}
	pStart, err := parseUsageCLITimestamp(rawStart)
	if err != nil {
		return fmt.Errorf("invalid period start: %w", err)
	}
	pEnd, err := parseUsageCLITimestamp(rawEnd)
	if err != nil {
		return fmt.Errorf("invalid period end: %w", err)
	}
	formatSet := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "format" {
			formatSet = true
		}
	})
	fmtVal := strings.ToLower(strings.TrimSpace(format))
	if fmtVal != cockpitsvc.FormatJSON && fmtVal != cockpitsvc.FormatCSV {
		return errors.New("--format must be json or csv")
	}
	if jsonOut {
		if formatSet && fmtVal != cockpitsvc.FormatJSON {
			return errors.New("conflicting --json and --format flags")
		}
		fmtVal = cockpitsvc.FormatJSON
	}

	var dataDir string
	if persist {
		dataDir, err = resolveOrCreateDataDir(dataDirFlag)
		if err != nil {
			return err
		}
	} else {
		dataDir = strings.TrimSpace(dataDirFlag)
		if dataDir == "" {
			dataDir, err = store.ResolveDataDir()
			if err != nil {
				return err
			}
		}
		if fi, sErr := os.Stat(filepath.Join(dataDir, store.DefaultDBFilename)); sErr != nil || fi.IsDir() {
			return fmt.Errorf("existing database not found in %s (use --persist or valid --data-dir)", dataDir)
		}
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
	outbox, err := events.New(st, events.Config{})
	if err != nil {
		return fmt.Errorf("init outbox: %w", err)
	}
	svc, err := cockpitsvc.New(cockpitsvc.Config{
		Store:  st,
		Audit:  aud,
		Outbox: outbox,
	})
	if err != nil {
		return err
	}

	req := cockpitsvc.UsageExportRequest{
		TenantID:    strings.TrimSpace(tenantID),
		PeriodStart: pStart,
		PeriodEnd:   pEnd,
		Format:      fmtVal,
	}
	var res *cockpitsvc.UsageExportResult
	if persist {
		persisted, pErr := svc.GenerateUsageExport(ctx, "cli:local", req)
		if pErr != nil {
			return pErr
		}
		res = persisted.Result
	} else {
		res, err = svc.DownloadUsageExport(ctx, req)
		if err != nil {
			return err
		}
	}
	if _, err := stdout.Write(res.Payload); err != nil {
		return err
	}
	if len(res.Payload) == 0 || res.Payload[len(res.Payload)-1] != '\n' {
		_, err = stdout.Write([]byte("\n"))
		return err
	}
	return nil
}

func resolveTimeAlias(nameA, valA, nameB, valB string) (string, error) {
	a := strings.TrimSpace(valA)
	b := strings.TrimSpace(valB)
	if a != "" && b != "" && a != b {
		return "", fmt.Errorf("conflicting %s and %s flags", nameA, nameB)
	}
	if a != "" {
		return a, nil
	}
	if b != "" {
		return b, nil
	}
	return "", fmt.Errorf("%s (or %s) is required", nameA, nameB)
}

func parseUsageCLITimestamp(raw string) (time.Time, error) {
	if raw == "" {
		return time.Time{}, errors.New("empty timestamp")
	}
	if t, err := time.Parse(time.RFC3339Nano, raw); err == nil {
		return t.UTC(), nil
	}
	if t, err := time.Parse(time.RFC3339, raw); err == nil {
		return t.UTC(), nil
	}
	return time.Time{}, errors.New("expected RFC3339 UTC timestamp")
}
