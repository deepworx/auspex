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

	"github.com/prometheus/client_golang/prometheus"
	"golang.org/x/sync/errgroup"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/clientcmd"
	"k8s.io/utils/clock"

	"github.com/deepworx/auspex/internal/admin"
	"github.com/deepworx/auspex/internal/config"
	"github.com/deepworx/auspex/internal/enrich"
	"github.com/deepworx/auspex/internal/enrichment"
	"github.com/deepworx/auspex/internal/geoip"
	"github.com/deepworx/auspex/internal/ingest"
	"github.com/deepworx/auspex/internal/k8s"
	"github.com/deepworx/auspex/internal/metrics"
	"github.com/deepworx/auspex/internal/pipeline"
	"github.com/deepworx/auspex/internal/sink"
)

// alsStopTimeout caps the share of the Drain Budget the ALS Front-End may
// spend waiting for handlers, so one that does not return leaves the rest
// to the pipeline.
const alsStopTimeout = 5 * time.Second

// adminStopTimeout bounds the admin server's shutdown after the drain.
const adminStopTimeout = 5 * time.Second

// Options carries the dependencies that tests replace. Zero values select
// the production implementation.
type Options struct {
	// Clock drives flush intervals, stream ages and tombstones.
	Clock clock.WithTicker
	// ShutdownClock times the Drain Budget, which must fit into the pod's
	// termination grace period.
	ShutdownClock clock.WithDelayedExecution
	// Kubernetes is the clientset the Kubernetes enricher watches. Tests pass
	// a fake clientset.
	Kubernetes kubernetes.Interface
	Logger     *slog.Logger
}

func (o Options) withDefaults() Options {
	if o.Clock == nil {
		o.Clock = clock.RealClock{}
	}
	if o.ShutdownClock == nil {
		o.ShutdownClock = clock.RealClock{}
	}
	if o.Logger == nil {
		o.Logger = slog.Default()
	}
	return o
}

// Service is an assembled Auspex instance with its listeners bound.
type Service struct {
	cfg      config.Config
	opts     Options
	registry *prometheus.Registry

	sink       *sink.ClickHouse
	pipeline   *pipeline.Pipeline
	geoip      *geoip.Enricher
	kubernetes *k8s.Enricher

	als *ingest.FrontEnd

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
	s.registry = registry
	received := metrics.NewReceived(registry)
	dropped := metrics.NewDropped(registry)

	client, err := kubernetesClient(opts.Kubernetes)
	if err != nil {
		return nil, err
	}
	s.kubernetes = k8s.New(client, cfg.Kubernetes, opts.Clock, registry)

	s.sink, err = sink.Open(cfg.ClickHouse, opts.Clock, registry)
	if err != nil {
		return nil, err
	}
	s.pipeline = pipeline.New(cfg.Pipeline, opts.Clock, s.sink, dropped, opts.Logger, registry)

	s.geoip = geoip.New(cfg.GeoIP, opts.Clock, registry, opts.Logger)
	enrichers := []enrich.Enricher{s.geoip, s.kubernetes}
	enriching := enrichment.New(cfg.Cluster, cfg.DynamicMetadata.FilterNamespaces, enrichers, received, dropped, opts.Logger)

	s.adminListener, err = net.Listen("tcp", cfg.Admin.ListenAddress)
	if err != nil {
		return nil, errors.Join(fmt.Errorf("listen admin: %w", err), s.sink.Close())
	}
	s.als, err = ingest.Listen(cfg.ALS, enriching, s.pipeline, opts.Clock, registry, opts.Logger)
	if err != nil {
		return nil, errors.Join(err, s.adminListener.Close(), s.sink.Close())
	}
	s.adminServer = &http.Server{
		Handler:           admin.Handler(registry, s.notShuttingDown, s.kubernetes.Synced),
		ReadHeaderTimeout: 10 * time.Second,
	}
	return s, nil
}

// kubernetesClient returns client, or one built from the kubeconfig
// environment (falling back to the in-cluster service account).
func kubernetesClient(client kubernetes.Interface) (kubernetes.Interface, error) {
	if client != nil {
		return client, nil
	}
	restConfig, err := clientcmd.NewNonInteractiveDeferredLoadingClientConfig(
		clientcmd.NewDefaultClientConfigLoadingRules(), &clientcmd.ConfigOverrides{},
	).ClientConfig()
	if err != nil {
		return nil, fmt.Errorf("kubernetes config: %w", err)
	}
	return kubernetes.NewForConfig(restConfig)
}

// ALSAddr is the bound address of the ALS gRPC listener.
func (s *Service) ALSAddr() net.Addr { return s.als.Addr() }

// AdminAddr is the bound address of the admin listener.
func (s *Service) AdminAddr() net.Addr { return s.adminListener.Addr() }

// Gatherer serves the metrics also exposed on /metrics.
func (s *Service) Gatherer() prometheus.Gatherer { return s.registry }

func (s *Service) notShuttingDown() bool { return !s.shuttingDown.Load() }

// Run serves until ctx is cancelled, then shuts down.
func (s *Service) Run(ctx context.Context) error {
	defer s.sink.Close()
	g, ctx := errgroup.WithContext(ctx)
	s.kubernetes.Start(ctx)
	defer s.kubernetes.Shutdown()
	pipelineDone := make(chan error, 1)
	go func() { pipelineDone <- s.pipeline.Run(ctx) }()

	g.Go(s.als.Serve)
	g.Go(func() error {
		if err := s.adminServer.Serve(s.adminListener); !errors.Is(err, http.ErrServerClosed) {
			return fmt.Errorf("admin server: %w", err)
		}
		return nil
	})
	g.Go(func() error {
		s.geoip.Run(ctx)
		return nil
	})
	g.Go(func() error {
		<-ctx.Done()
		return s.shutdown(context.WithoutCancel(ctx), pipelineDone)
	})
	return g.Wait()
}

// shutdown turns readiness false, stops the ALS Front-End, which ends the
// streams with OK, and drains the pipeline, all within the Drain Budget
// counted from here. Finally the admin port closes.
func (s *Service) shutdown(ctx context.Context, pipelineDone <-chan error) error {
	budget, cancelBudget := s.deadline(ctx, s.cfg.Pipeline.DrainBudget)
	defer cancelBudget()
	s.shuttingDown.Store(true)

	alsStop, cancelALSStop := s.deadline(budget, alsStopTimeout)
	defer cancelALSStop()
	s.als.Stop(alsStop)

	s.pipeline.Close(budget)
	pipelineErr := <-pipelineDone

	adminStop, cancelAdminStop := s.deadline(ctx, adminStopTimeout)
	defer cancelAdminStop()
	return errors.Join(pipelineErr, s.adminServer.Shutdown(adminStop))
}

// deadline returns a context that ends with parent or after d on the
// shutdown clock, whichever comes first.
func (s *Service) deadline(parent context.Context, d time.Duration) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(parent)
	timer := s.opts.ShutdownClock.AfterFunc(d, cancel)
	return ctx, func() {
		timer.Stop()
		cancel()
	}
}
