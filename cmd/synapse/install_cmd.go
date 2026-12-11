package main

import (
	"context"
	"flag"
	"io"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/install"
)

func runInstallSubcommand(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	return runInstallWithRunner(ctx, args, install.OSRunner{}, stdout, stderr)
}

func runInstallWithRunner(
	ctx context.Context,
	args []string,
	runner install.Runner,
	stdout, stderr io.Writer,
) error {
	fs := flag.NewFlagSet("synapse install", flag.ContinueOnError)
	fs.SetOutput(stderr)

	var opts install.Options
	fs.BoolVar(&opts.DryRun, "dry-run", false, "Print planned installation/uninstallation actions without modifying the host")
	fs.StringVar(&opts.RootDir, "root", "", "Optional filesystem root prefix for non-root staging and testing")
	fs.BoolVar(&opts.NoStart, "no-start", false, "Create user, directories, env, and systemd unit without starting the service")
	fs.BoolVar(&opts.Uninstall, "uninstall", false, "Stop/disable synapse.service and remove systemd unit and /etc/synapse/synapse.env")
	fs.BoolVar(&opts.Purge, "purge", false, "Delete /var/lib/synapse data directory during --uninstall")
	fs.StringVar(&opts.BinaryPath, "binary", install.DefaultBinaryPath, "Installed synapse binary path for systemd ExecStart")
	fs.StringVar(&opts.ListenAddr, "listen", install.DefaultListenAddr, "Default SYNAPSE_CORE_HTTP_ADDR written to synapse.env")
	fs.StringVar(&opts.HealthURL, "health-url", "", "Optional /healthz readiness URL override")
	fs.DurationVar(&opts.HealthTimeout, "health-timeout", 60*time.Second, "Maximum wait duration for /healthz readiness")

	if err := fs.Parse(args); err != nil {
		return err
	}
	ins := install.New(runner, nil)
	return ins.Execute(ctx, opts, stdout)
}
