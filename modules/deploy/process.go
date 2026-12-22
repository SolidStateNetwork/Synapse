package deploy

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/modulecontract"
)

// RunProcess serves the isolated deploy engine over a 0600 Unix socket or loopback HTTP endpoint.
func RunProcess(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	return RunProcessWithVersion(ctx, args, ModuleVersion, stdout, stderr)
}

// RunProcessWithVersion serves the isolated deploy engine with an explicit semantic version string.
func RunProcessWithVersion(ctx context.Context, args []string, version string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("synapse-module-deploy", flag.ContinueOnError)
	fs.SetOutput(stderr)

	var socketPath string
	var listenAddr string
	var versionFlag string

	fs.StringVar(&socketPath, "listen-unix", "", "Unix domain socket path (0600)")
	fs.StringVar(&socketPath, "socket", "", "Alias for --listen-unix")
	fs.StringVar(&listenAddr, "listen-tcp", "", "Loopback HTTP fallback address (127.0.0.1:port)")
	fs.StringVar(&listenAddr, "listen", "", "Alias for --listen-tcp")
	fs.StringVar(&versionFlag, "version", "", "Optional semantic version override")
	if err := fs.Parse(args); err != nil {
		return err
	}

	resolvedVersion := strings.TrimSpace(versionFlag)
	if resolvedVersion == "" {
		resolvedVersion = version
	}

	eng, err := New(Config{
		Version:     resolvedVersion,
		ModuleToken: os.Getenv(modulecontract.ModuleTokenEnvVar),
	})
	if err != nil {
		return err
	}

	ln, transport, endpoint, cleanup, err := modulecontract.ListenEndpoint(socketPath, listenAddr)
	if err != nil {
		return err
	}
	defer cleanup()

	srv := &http.Server{
		Handler:           eng.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	readyMsg, _ := json.Marshal(map[string]string{
		"module":    ModuleName,
		"transport": transport,
		"endpoint":  endpoint,
		"status":    "listening",
	})
	_, _ = fmt.Fprintf(stdout, "%s\n", readyMsg)

	done := make(chan error, 1)
	go func() {
		serveErr := srv.Serve(ln)
		if errors.Is(serveErr, http.ErrServerClosed) {
			serveErr = nil
		}
		done <- serveErr
	}()

	select {
	case <-ctx.Done():
		shutCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if shutErr := srv.Shutdown(shutCtx); shutErr != nil {
			_ = srv.Close()
		}
		return <-done
	case serveErr := <-done:
		return serveErr
	}
}
