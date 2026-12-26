package archive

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

// RunProcess serves the isolated archive engine over a 0600 Unix socket or loopback HTTP endpoint.
func RunProcess(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	return RunProcessWithVersion(ctx, args, ModuleVersion, stdout, stderr)
}

// RunProcessWithVersion serves the isolated archive engine with an explicit semantic version string.
func RunProcessWithVersion(ctx context.Context, args []string, version string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("synapse-module-archive", flag.ContinueOnError)
	fs.SetOutput(stderr)

	var listenUnix string
	var socketAlias string
	var listenTCP string
	var listenAlias string
	var tokenFlag string
	var versionFlag string

	fs.StringVar(&listenUnix, "listen-unix", "", "Unix domain socket path (0600)")
	fs.StringVar(&socketAlias, "socket", "", "Alias for --listen-unix")
	fs.StringVar(&listenTCP, "listen-tcp", "", "Loopback HTTP fallback address (127.0.0.1:port)")
	fs.StringVar(&listenAlias, "listen", "", "Alias for --listen-tcp")
	fs.StringVar(&tokenFlag, "token", "", "Fallback module token when SYNAPSE_MODULE_TOKEN is empty")
	fs.StringVar(&versionFlag, "version", "", "Optional semantic version override")
	if err := fs.Parse(args); err != nil {
		return err
	}

	socketPath, err := resolveAlias(listenUnix, socketAlias, "--listen-unix", "--socket")
	if err != nil {
		return err
	}
	listenAddr, err := resolveAlias(listenTCP, listenAlias, "--listen-tcp", "--listen")
	if err != nil {
		return err
	}
	if socketPath != "" && listenAddr != "" {
		return errors.New("archive: cannot specify both unix socket and tcp listener")
	}
	if socketPath == "" && listenAddr == "" {
		return errors.New("archive: must specify either --listen-unix or --listen-tcp")
	}

	resolvedVersion := strings.TrimSpace(versionFlag)
	if resolvedVersion == "" {
		resolvedVersion = version
	}
	resolvedToken := strings.TrimSpace(os.Getenv(modulecontract.ModuleTokenEnvVar))
	if resolvedToken == "" {
		resolvedToken = strings.TrimSpace(tokenFlag)
	}

	eng, err := New(Config{
		Version:     resolvedVersion,
		ModuleToken: resolvedToken,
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

func resolveAlias(primary, alias, primaryName, aliasName string) (string, error) {
	p := strings.TrimSpace(primary)
	a := strings.TrimSpace(alias)
	if p != "" && a != "" && p != a {
		return "", fmt.Errorf("archive: conflicting values for %s and %s", primaryName, aliasName)
	}
	if p != "" {
		return p, nil
	}
	return a, nil
}
