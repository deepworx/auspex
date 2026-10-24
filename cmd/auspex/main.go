package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/deepworx/auspex/internal/config"
	"github.com/deepworx/auspex/internal/service"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("auspex", flag.ContinueOnError)
	flags.SetOutput(stderr)
	configPath := flags.String("config", "/etc/auspex/config.yaml", "path to the YAML config file")
	validateOnly := flags.Bool("validate", false, "validate the config and exit")
	if err := flags.Parse(args); err != nil {
		return 2
	}

	cfg, err := config.Load(*configPath)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	if *validateOnly {
		fmt.Fprintln(stdout, "config is valid")
		return 0
	}

	logger := slog.New(slog.NewJSONHandler(stderr, nil))
	svc, err := service.New(cfg, service.Options{Logger: logger})
	if err != nil {
		logger.Error("start", "error", err)
		return 1
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()
	logger.Info("serving", "als", svc.ALSAddr().String(), "admin", svc.AdminAddr().String())
	if err := svc.Run(ctx); err != nil {
		logger.Error("stopped", "error", err)
		return 1
	}
	return 0
}
