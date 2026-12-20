// Command nomad-descheduler spreads the allocations of Nomad service groups
// that share a node when other nodes could run them. It runs once and exits,
// for a periodic job to run it again. Without -dry-run=false it only logs what
// it would do.
//
// It reaches Nomad as the nomad CLI does, through NOMAD_ADDR, NOMAD_TOKEN,
// NOMAD_REGION and the NOMAD_CACERT family.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"runtime/debug"
	"syscall"
	"time"

	"github.com/hashicorp/nomad/api"

	"github.com/pbd916/nomad-descheduler/internal/descheduler"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("nomad-descheduler", flag.ContinueOnError)
	flags.SetOutput(stderr)
	var cfg descheduler.Config
	flags.BoolVar(&cfg.DryRun, "dry-run", true, "log the moves without stopping anything")
	flags.IntVar(&cfg.MaxMoves, "max-moves", 5, "most allocations to stop in one run")
	flags.DurationVar(&cfg.MinAge, "min-age", 15*time.Minute, "leave a group alone until all its allocations are this old")
	flags.DurationVar(&cfg.Timeout, "timeout", 5*time.Minute, "how long a replacement may take to run")
	// Not NOMAD_NAMESPACE: Nomad sets it in every task, to the job's own.
	flags.StringVar(&cfg.Namespace, "namespace", "*", "namespace to look in, or * for all of them")
	printVersion := flags.Bool("version", false, "print the version and exit")
	if err := flags.Parse(args); err != nil {
		// As flag.ExitOnError does: -h asks for the usage, and is no error.
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}

	if *printVersion {
		// go build stamps the Git tag of the commit into the binary, or a
		// pseudo-version when the commit has none.
		if info, ok := debug.ReadBuildInfo(); ok {
			fmt.Fprintln(stdout, info.Main.Version)
		}
		return 0
	}

	log := slog.New(slog.NewTextHandler(stderr, nil))
	if flags.NArg() > 0 || cfg.MaxMoves < 0 || cfg.MinAge < 0 || cfg.Timeout <= 0 || cfg.Namespace == "" {
		fmt.Fprintln(stderr, "usage: nomad-descheduler [flags]; -max-moves and -min-age take no negative value, -timeout must be positive, -namespace cannot be empty")
		flags.PrintDefaults()
		return 2
	}
	apiCfg := api.DefaultConfig()
	// Nomad sets NOMAD_NAMESPACE in every task; -namespace is the only source.
	apiCfg.Namespace = ""
	client, err := api.NewClient(apiCfg)
	if err != nil {
		log.Error("cannot configure the Nomad client", "err", err)
		return 1
	}
	defer client.Close()

	// Nomad stops a task with SIGINT or SIGTERM. The run then ends without
	// waiting: Nomad still places the replacement of what it stopped.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	r, err := descheduler.Run(ctx, descheduler.NewNomad(client), cfg, log)
	log.Info("run over", "stacked", r.Stacked, "planned", r.Planned, "moved", r.Moved, "dry_run", cfg.DryRun)
	if err != nil {
		log.Error("run failed", "err", err)
		return 1
	}
	return 0
}
