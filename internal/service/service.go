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

	alsv3 "github.com/envoyproxy/go-control-plane/envoy/service/accesslog/v3"
	"github.com/prometheus/client_golang/prometheus"
	"golang.org/x/sync/errgroup"
	"google.golang.org/grpc"
	"google.golang.org/grpc/keepalive"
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

// maxConnectionAge backstops the max stream age for connections. Its grace
// lets the streams on a connection reach their own max age.
const maxConnectionAge = 30 * time.Minute

// grpcStopTimeout bounds the graceful stop of the ALS server, in case a
// handler does not return.
const grpcStopTimeout = 5 * time.Second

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
	cfg      config.Config
	opts     Options
	registry *prometheus.Registry

	sink       *sink.ClickHouse
	pipeline   *pipeline.Pipeline
	geoip      *geoip.Enricher
	kubernetes *k8s.Enricher

	alsListener net.Listener
	alsServer   *grpc.Server
	ingest      *ingest.Server
	alsTLS      *ingest.TLS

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
	alsOpts := []grpc.ServerOption{grpc.KeepaliveParams(keepalive.ServerParameters{
		MaxConnectionAge:      maxConnectionAge,
		MaxConnectionAgeGrace: ingest.MaxJitteredAge(cfg.ALS.MaxStreamAge),
	})}
	if cfg.ALS.TLS.Enabled() {
		s.alsTLS, err = ingest.NewTLS(cfg.ALS.TLS, registry, opts.Logger)
		if err != nil {
			return nil, errors.Join(err, s.sink.Close())
		}
		alsOpts = append(alsOpts, grpc.Creds(s.alsTLS.Credentials()))
	}
	s.alsServer = grpc.NewServer(alsOpts...)
	enriching := enrichment.New(cfg.Cluster, cfg.DynamicMetadata.FilterNamespaces, enrichers, received, dropped, opts.Logger)
	s.ingest = ingest.New(enriching, s.pipeline, opts.Clock, cfg.ALS.MaxStreamAge, registry)
	alsv3.RegisterAccessLogServiceServer(s.alsServer, s.ingest)

	s.alsListener, err = net.Listen("tcp", cfg.ALS.ListenAddress)
	if err != nil {
		return nil, errors.Join(fmt.Errorf("listen ALS: %w", err), s.closeTLS(), s.sink.Close())
	}
	adminListener, err := net.Listen("tcp", cfg.Admin.ListenAddress)
	if err != nil {
		return nil, errors.Join(fmt.Errorf("listen admin: %w", err), s.alsListener.Close(), s.closeTLS(), s.sink.Close())
	}
	s.adminListener = adminListener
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
func (s *Service) ALSAddr() net.Addr { return s.alsListener.Addr() }

// AdminAddr is the bound address of the admin listener.
func (s *Service) AdminAddr() net.Addr { return s.adminListener.Addr() }

// Gatherer serves the metrics also exposed on /metrics.
func (s *Service) Gatherer() prometheus.Gatherer { return s.registry }

func (s *Service) closeTLS() error {
	if s.alsTLS == nil {
		return nil
	}
	return s.alsTLS.Close()
}

func (s *Service) notShuttingDown() bool { return !s.shuttingDown.Load() }

// Run serves until ctx is cancelled, then shuts down: readiness turns
// false, streams close with OK, the ALS listener stops, the pipeline drains
// and finally the admin port closes. The drain budget counts from the start
// of shutdown and covers all steps up to the drained pipeline.
func (s *Service) Run(ctx context.Context) error {
	defer s.sink.Close()
	g, ctx := errgroup.WithContext(ctx)
	s.kubernetes.Start(ctx)
	defer s.kubernetes.Shutdown()
	pipelineDone := make(chan error, 1)
	go func() { pipelineDone <- s.pipeline.Run(ctx) }()

	g.Go(func() error {
		if err := s.alsServer.Serve(s.alsListener); err != nil {
			return fmt.Errorf("ALS server: %w", err)
		}
		return nil
	})
	if s.alsTLS != nil {
		g.Go(func() error { return s.alsTLS.Run(ctx) })
	}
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
		s.shuttingDown.Store(true)
		s.ingest.CloseStreams()
		stopGRPC(s.alsServer, min(grpcStopTimeout, s.cfg.Pipeline.DrainBudget))
		s.pipeline.Close()
		pipelineErr := <-pipelineDone
		shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		return errors.Join(pipelineErr, s.adminServer.Shutdown(shutdownCtx))
	})
	return g.Wait()
}

// stopGRPC stops gracefully, then forcibly once timeout elapses, in case a
// handler does not return.
func stopGRPC(server *grpc.Server, timeout time.Duration) {
	stopped := make(chan struct{})
	go func() {
		server.GracefulStop()
		close(stopped)
	}()
	select {
	case <-stopped:
	case <-time.After(timeout):
		server.Stop()
	}
}
