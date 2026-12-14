package health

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

// RunProcess serves the isolated engine on a restricted local endpoint.
func RunProcess(ctx context.Context, args []string, version string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("synapse-module-health", flag.ContinueOnError)
	fs.SetOutput(stderr)
	socket := fs.String("socket", "", "Unix domain socket path")
	listen := fs.String("listen", "", "Loopback HTTP fallback address")
	if err := fs.Parse(args); err != nil {
		return err
	}
	ln, transport, endpoint, cleanup, err := modulecontract.ListenEndpoint(*socket, *listen)
	if err != nil {
		return err
	}
	defer cleanup()
	m := New(Config{Version: version, ModuleToken: os.Getenv(modulecontract.ModuleTokenEnvVar)})
	srv := &http.Server{Handler: m.Handler(), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, WriteTimeout: 15 * time.Second, IdleTimeout: 60 * time.Second}
	ready, _ := json.Marshal(map[string]string{"module": ModuleName, "transport": transport, "endpoint": endpoint, "status": "listening"})
	_, _ = fmt.Fprintf(stdout, "%s\n", ready)
	done := make(chan error, 1)
	go func() {
		err := srv.Serve(ln)
		if errors.Is(err, http.ErrServerClosed) {
			err = nil
		}
		done <- err
	}()
	select {
	case <-ctx.Done():
		shutdown, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if err := srv.Shutdown(shutdown); err != nil {
			_ = srv.Close()
		}
		return <-done
	case err := <-done:
		return err
	}
}
