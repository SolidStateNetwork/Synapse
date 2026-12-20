package panicmod

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/modulecontract"
)

// RunProcess serves the isolated panic engine over a 0600 Unix socket or loopback HTTP endpoint.
func RunProcess(ctx context.Context, args []string, version string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("synapse-module-panic", flag.ContinueOnError)
	fs.SetOutput(stderr)
	socketPath := fs.String("socket", "", "Unix domain socket path")
	listenAddr := fs.String("listen", "", "Loopback HTTP fallback address (127.0.0.1:port)")
	if err := fs.Parse(args); err != nil {
		return err
	}

	eng, err := New(Config{
		Version:     version,
		ModuleToken: os.Getenv(modulecontract.ModuleTokenEnvVar),
	})
	if err != nil {
		return err
	}

	ln, transport, endpoint, cleanup, err := modulecontract.ListenEndpoint(*socketPath, *listenAddr)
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
