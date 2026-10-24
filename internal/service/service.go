// Package service assembles Auspex from its modules. main and the tests build
// the service through the same constructor.
package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"sync/atomic"
	"time"

	"golang.org/x/sync/errgroup"
	"k8s.io/client-go/kubernetes"
	"k8s.io/utils/clock"

	"github.com/deepworx/auspex/internal/admin"
	"github.com/deepworx/auspex/internal/config"
	"github.com/deepworx/auspex/internal/metrics"
)

// Options carries the dependencies that tests replace. Zero values select
// the production implementation.
type Options struct {
	// Clock drives flush intervals, stream ages and tombstones.
	Clock clock.WithTicker
	// Kubernetes is the clientset the Kubernetes enricher watches. Tests pass
	// a fake clientset.
	Kubernetes kubernetes.Interface
	Logger     *slog.Logger
}

func (o Options) withDefaults() Options {
	if o.Clock == nil {
		o.Clock = clock.RealClock{}
	}
	if o.Logger == nil {
		o.Logger = slog.Default()
	}
	return o
}

// Service is an assembled Auspex instance with its listeners bound.
type Service struct {
	cfg  config.Config
	opts Options

	adminListener net.Listener
	adminServer   *http.Server

	shuttingDown atomic.Bool
}

// New wires the modules and binds the listeners, so their addresses are
// known before Run.
func New(cfg config.Config, opts Options) (*Service, error) {
	opts = opts.withDefaults()
	s := &Service{cfg: cfg, opts: opts}

	registry := metrics.NewRegistry()

	adminListener, err := net.Listen("tcp", cfg.Admin.ListenAddress)
	if err != nil {
		return nil, fmt.Errorf("listen admin: %w", err)
	}
	s.adminListener = adminListener
	s.adminServer = &http.Server{
		Handler:           admin.Handler(registry, s.notShuttingDown),
		ReadHeaderTimeout: 10 * time.Second,
	}
	return s, nil
}

// AdminAddr is the bound address of the admin listener.
func (s *Service) AdminAddr() net.Addr { return s.adminListener.Addr() }

func (s *Service) notShuttingDown() bool { return !s.shuttingDown.Load() }

// Run serves until ctx is cancelled, then shuts down.
func (s *Service) Run(ctx context.Context) error {
	g, ctx := errgroup.WithContext(ctx)
	g.Go(func() error {
		if err := s.adminServer.Serve(s.adminListener); !errors.Is(err, http.ErrServerClosed) {
			return fmt.Errorf("admin server: %w", err)
		}
		return nil
	})
	g.Go(func() error {
		<-ctx.Done()
		s.shuttingDown.Store(true)
		shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		return s.adminServer.Shutdown(shutdownCtx)
	})
	return g.Wait()
}
