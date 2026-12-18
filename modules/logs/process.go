package logs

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

// WorkspaceRootEnvVar optionally supplies the read-only workspace root directory to a logs child process.
const WorkspaceRootEnvVar = "SYNAPSE_LOGS_WORKSPACE_ROOT"

// RunProcess serves the isolated logs engine over a 0600 Unix socket or loopback HTTP endpoint.
func RunProcess(ctx context.Context, args []string, version string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("synapse-module-logs", flag.ContinueOnError)
	fs.SetOutput(stderr)
	socketPath := fs.String("socket", "", "Unix domain socket path")
	listenAddr := fs.String("listen", "", "Loopback HTTP fallback address (127.0.0.1:port)")
	workspaceRoot := fs.String("workspace-root", "", "Optional read-only workspace root directory")
	if err := fs.Parse(args); err != nil {
		return err
	}

	root := strings.TrimSpace(*workspaceRoot)
	if root == "" {
		root = strings.TrimSpace(os.Getenv(WorkspaceRootEnvVar))
	}

	eng, err := New(Config{
		Version:       version,
		ModuleToken:   os.Getenv(modulecontract.ModuleTokenEnvVar),
		WorkspaceRoot: root,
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
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      15 * time.Second,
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
