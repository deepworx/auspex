// Package harness assembles Auspex in-process for tests: a real gRPC ALS
// client, a real ClickHouse in a container, an injectable clock, and seams
// for the fake Kubernetes clientset and test MMDBs.
package harness

import (
	"context"
	"flag"
	"fmt"
	"os"
	"testing"

	"github.com/deepworx/auspex/schema"
)

var shared *ClickHouse

// Main starts one ClickHouse container for the test binary, creates the
// `auspex` database with the shipped schema, runs the tests and exits.
// Call it from TestMain. With -short no container starts and tests that need
// ClickHouse are skipped.
func Main(m *testing.M) {
	flag.Parse()
	if testing.Short() {
		os.Exit(m.Run())
	}
	os.Exit(runWithClickHouse(m))
}

func runWithClickHouse(m *testing.M) int {
	ctx := context.Background()
	dir, err := os.MkdirTemp("", "auspex-harness-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer os.RemoveAll(dir)

	ch, err := StartClickHouse(ctx, dir)
	if err != nil {
		fmt.Fprintln(os.Stderr, "harness:", err)
		return 1
	}
	defer ch.Terminate(ctx)

	if err := ch.CreateReplicatedDatabase(ctx, schema.Database); err != nil {
		fmt.Fprintln(os.Stderr, "harness: create database:", err)
		return 1
	}
	if err := ch.ApplySchema(schema.Database); err != nil {
		fmt.Fprintln(os.Stderr, "harness: apply schema:", err)
		return 1
	}
	shared = ch
	return m.Run()
}

// SharedClickHouse returns the container started by Main. It skips the test
// in -short mode.
func SharedClickHouse(t testing.TB) *ClickHouse {
	t.Helper()
	if shared == nil {
		t.Skip("ClickHouse not started (-short or harness.Main not called from TestMain)")
	}
	return shared
}
