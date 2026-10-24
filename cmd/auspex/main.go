package main

import (
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/deepworx/auspex/internal/config"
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

	_, err := config.Load(*configPath)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	if *validateOnly {
		fmt.Fprintln(stdout, "config is valid")
		return 0
	}
	return 0
}
