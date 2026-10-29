package ingest

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"time"

	alsv3 "github.com/envoyproxy/go-control-plane/envoy/service/accesslog/v3"
	"github.com/prometheus/client_golang/prometheus"
	"google.golang.org/grpc"
	"google.golang.org/grpc/keepalive"
	"k8s.io/utils/clock"

	"github.com/deepworx/auspex/internal/config"
	"github.com/deepworx/auspex/internal/enrichment"
)

// maxConnectionAge backstops the max stream age for connections. Its grace
// lets the streams on a connection reach their own max age.
const maxConnectionAge = 30 * time.Minute

// FrontEnd is the ALS Front-End: the gRPC listener Log Sources stream their
// Access Log Entries to, plaintext or with a hot-reloaded server
// certificate.
type FrontEnd struct {
	listener net.Listener
	server   *grpc.Server
	handler  *server
	stopTLS  func()
}

// Listen binds cfg.ListenAddress. Each stream then runs through e into
// queue and ends with OK after cfg.MaxStreamAge ±20% on clk. With TLS
// configured, the certificate is reloaded on file changes until Stop.
func Listen(cfg config.ALS, e *enrichment.Enrichment, queue Queue, clk clock.Clock, reg prometheus.Registerer, logger *slog.Logger) (*FrontEnd, error) {
	opts := []grpc.ServerOption{grpc.KeepaliveParams(keepalive.ServerParameters{
		MaxConnectionAge:      maxConnectionAge,
		MaxConnectionAgeGrace: maxJitteredAge(cfg.MaxStreamAge),
	})}
	var cert *reloadingCert
	if cfg.TLS.Enabled() {
		var err error
		if cert, err = newReloadingCert(cfg.TLS, reg, logger); err != nil {
			return nil, err
		}
		opts = append(opts, grpc.Creds(cert.Credentials()))
	}
	listener, err := net.Listen("tcp", cfg.ListenAddress)
	if err != nil {
		err = fmt.Errorf("listen ALS: %w", err)
		if cert != nil {
			err = errors.Join(err, cert.Close())
		}
		return nil, err
	}

	f := &FrontEnd{
		listener: listener,
		server:   grpc.NewServer(opts...),
		handler:  newServer(e, queue, clk, cfg.MaxStreamAge, reg),
		stopTLS:  func() {},
	}
	alsv3.RegisterAccessLogServiceServer(f.server, f.handler)
	if cert != nil {
		ctx, cancel := context.WithCancel(context.Background())
		reloaded := make(chan struct{})
		go func() {
			_ = cert.Run(ctx)
			close(reloaded)
		}()
		f.stopTLS = func() {
			cancel()
			<-reloaded
		}
	}
	return f, nil
}

// Addr is the bound address.
func (f *FrontEnd) Addr() net.Addr { return f.listener.Addr() }

// Serve accepts streams until Stop.
func (f *FrontEnd) Serve() error {
	if err := f.server.Serve(f.listener); err != nil && !errors.Is(err, grpc.ErrServerStopped) {
		return fmt.Errorf("ALS server: %w", err)
	}
	return nil
}

// Stop ends every open stream with OK, accepts no new ones and waits for
// the handlers to return. Once ctx ends, it cuts off those that have not.
func (f *FrontEnd) Stop(ctx context.Context) {
	f.handler.closeStreams()
	stopped := make(chan struct{})
	go func() {
		f.server.GracefulStop()
		close(stopped)
	}()
	select {
	case <-stopped:
	case <-ctx.Done():
		// GracefulStop holds the server's lock while it waits for handlers,
		// and Stop needs that lock, so Stop on its own goroutine closes the
		// connections it still can without waiting for a hung handler.
		go f.server.Stop()
	}
	// Serve closes the listener, unless it never ran.
	_ = f.listener.Close()
	f.stopTLS()
}
