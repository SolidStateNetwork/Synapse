package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/api"
	"github.com/SolidStateNetwork/Synapse/internal/audit"
	"github.com/SolidStateNetwork/Synapse/internal/auth"
	"github.com/SolidStateNetwork/Synapse/internal/gateway/hub"
	"github.com/SolidStateNetwork/Synapse/internal/store"
	"github.com/SolidStateNetwork/Synapse/internal/vault"
)

const ListenAddrEnvVar = "SYNAPSE_CORE_HTTP_ADDR"

var (
	version = api.CoreVersion
	commit  = "dev"
	exitFn  = os.Exit
)

func main() {
	exitFn(runMain(os.Args[1:], os.Stdout, os.Stderr))
}

func runMain(args []string, stdout, stderr io.Writer) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, args, stdout, stderr); err != nil {
		log.New(stderr, "", log.LstdFlags).Printf("[synapse] %v", err)
		return 1
	}
	return 0
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("synapse", flag.ContinueOnError)
	fs.SetOutput(stderr)

	defaultAddr := strings.TrimSpace(os.Getenv(ListenAddrEnvVar))
	if defaultAddr == "" {
		defaultAddr = api.DefaultListenAddr
	}
	listenAddr := fs.String("listen", defaultAddr, "HTTP listen address (default loopback 127.0.0.1:8090)")
	dataDirFlag := fs.String("data-dir", "", "Override SYNAPSE_DATA_DIR path")
	verifyAuditOnly := fs.Bool("verify-audit", false, "Verify SQLite SHA-256 audit log integrity and exit")
	showVersion := fs.Bool("version", false, "Print version information and exit")

	if err := fs.Parse(args); err != nil {
		return err
	}
	if *showVersion {
		_, _ = fmt.Fprintf(stdout, "synapse %s (%s)\n", version, commit)
		return nil
	}

	dataDir := strings.TrimSpace(*dataDirFlag)
	if dataDir == "" {
		var err error
		dataDir, err = store.ResolveDataDir()
		if err != nil {
			return err
		}
	} else if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return fmt.Errorf("create data-dir %s: %w", dataDir, err)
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

	if *verifyAuditOnly {
		rep, verErr := aud.Verify(ctx)
		if verErr != nil {
			return verErr
		}
		enc, _ := json.Marshal(rep)
		_, _ = fmt.Fprintf(stdout, "%s\n", string(enc))
		if !rep.Valid {
			return fmt.Errorf("audit chain verification failed: %s", rep.ErrorReason)
		}
		return nil
	}

	v, err := vault.NewFromDataDir(dataDir, st)
	if err != nil {
		return fmt.Errorf("init vault: %w", err)
	}

	if impReport, impErr := v.ImportLegacyV251DataDir(ctx, dataDir); impErr == nil && impReport.SecretsImported > 0 {
		_, _ = aud.Append(ctx, audit.EntryInput{
			Actor:   "system",
			Action:  "vault.import_v251",
			Status:  "ok",
			Summary: fmt.Sprintf("Read-only imported %d v2.5.1 secret(s) across %d file(s)", impReport.SecretsImported, impReport.FilesImported),
		})
	}

	authSvc, err := auth.NewService(ctx, st, v, aud, auth.Config{DataDir: dataDir})
	if err != nil {
		return fmt.Errorf("init auth service: %w", err)
	}
	if _, setupNeeded, setupErr := authSvc.EnsureSetupToken(ctx); setupErr == nil && setupNeeded {
		_, _ = fmt.Fprintf(stderr, "[synapse] initial admin setup required; read one-time 0600 token at %s\n", authSvc.SetupTokenPath())
	}

	nodeHub := hub.NewHub(filepath.Join(dataDir, "projects"))
	srvAPI, err := api.NewServer(api.Dependencies{
		Store:     st,
		Audit:     aud,
		Auth:      authSvc,
		NodeHub:   nodeHub,
		Version:   version,
		StartedAt: time.Now().UTC(),
	})
	if err != nil {
		return err
	}

	ln, err := net.Listen("tcp", *listenAddr)
	if err != nil {
		return fmt.Errorf("listen %s: %w", *listenAddr, err)
	}
	httpSrv := &http.Server{
		Addr:              ln.Addr().String(),
		Handler:           srvAPI.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	_, _ = fmt.Fprintf(stderr, "[synapse] Go Core foundation listening on http://%s (data_dir=%s)\n", ln.Addr().String(), dataDir)

	errCh := make(chan error, 1)
	go func() {
		if serveErr := httpSrv.Serve(ln); serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			errCh <- serveErr
			return
		}
		errCh <- nil
	}()

	select {
	case <-ctx.Done():
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = httpSrv.Shutdown(shutCtx)
		return <-errCh
	case serveErr := <-errCh:
		return serveErr
	}
}
