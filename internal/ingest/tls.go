package ingest

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"sync/atomic"
	"time"

	"github.com/fsnotify/fsnotify"
	"github.com/prometheus/client_golang/prometheus"
	"google.golang.org/grpc/credentials"

	"github.com/deepworx/auspex/internal/config"
	"github.com/deepworx/auspex/internal/metrics"
)

// reloadDelay lets a burst of file events settle (a Secret volume update, or
// cert and key written one after the other) before the pair is reloaded.
const reloadDelay = 200 * time.Millisecond

// reloadingCert serves the ALS server certificate from PEM files and reloads
// it when the files change. A failed reload keeps the last good pair.
type reloadingCert struct {
	certFile string
	keyFile  string
	logger   *slog.Logger
	watcher  *fsnotify.Watcher

	current           atomic.Pointer[tls.Certificate]
	lastCert, lastKey []byte

	handshakeFailures prometheus.Counter
	reloadFailures    prometheus.Counter
}

// newReloadingCert loads the certificate and key and starts watching their
// directories. Watching the directories, not the files, also catches the
// symlink swap a Kubernetes Secret volume performs. Run consumes the events.
func newReloadingCert(cfg config.ALSTLS, reg prometheus.Registerer, logger *slog.Logger) (*reloadingCert, error) {
	t := &reloadingCert{
		certFile: cfg.CertFile,
		keyFile:  cfg.KeyFile,
		logger:   logger,
		handshakeFailures: prometheus.NewCounter(prometheus.CounterOpts{
			Namespace: metrics.Namespace,
			Name:      "als_tls_handshake_failures_total",
			Help:      "TLS handshakes on the ALS listener that failed.",
		}),
		reloadFailures: prometheus.NewCounter(prometheus.CounterOpts{
			Namespace: metrics.Namespace,
			Name:      "als_tls_cert_reload_failures_total",
			Help:      "Changed ALS TLS certificate or key files that could not be loaded; the previous pair stays in use.",
		}),
	}
	if err := t.load(); err != nil {
		return nil, fmt.Errorf("load ALS TLS certificate: %w", err)
	}

	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		return nil, fmt.Errorf("watch ALS TLS certificate: %w", err)
	}
	for _, dir := range uniqueDirs(t.certFile, t.keyFile) {
		if err := watcher.Add(dir); err != nil {
			return nil, errors.Join(fmt.Errorf("watch %s: %w", dir, err), watcher.Close())
		}
	}
	t.watcher = watcher
	reg.MustRegister(t.handshakeFailures, t.reloadFailures)
	return t, nil
}

// Credentials returns server-only TLS credentials serving the current
// certificate and counting failed handshakes.
func (t *reloadingCert) Credentials() credentials.TransportCredentials {
	return countingCredentials{
		TransportCredentials: credentials.NewTLS(&tls.Config{
			MinVersion: tls.VersionTLS12,
			GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) {
				return t.current.Load(), nil
			},
		}),
		failures: t.handshakeFailures,
	}
}

// Run reloads the pair after file changes until ctx is cancelled.
func (t *reloadingCert) Run(ctx context.Context) error {
	defer t.watcher.Close()
	var settled <-chan time.Time
	for {
		select {
		case <-ctx.Done():
			return nil
		case _, ok := <-t.watcher.Events:
			if !ok {
				return nil
			}
			settled = time.After(reloadDelay)
		case err, ok := <-t.watcher.Errors:
			if !ok {
				return nil
			}
			t.logger.Warn("watching ALS TLS certificate", "error", err)
		case <-settled:
			settled = nil
			if err := t.load(); err != nil {
				t.reloadFailures.Inc()
				t.logger.Error("reloading ALS TLS certificate, keeping the previous one", "error", err)
			}
		}
	}
}

// Close stops watching. Run closes the watcher itself; Close is for a
// reloadingCert whose Run never starts.
func (t *reloadingCert) Close() error { return t.watcher.Close() }

// load swaps in the pair from disk unless the files are unchanged since the
// last attempt, so unrelated events in the directories never count as
// failures.
func (t *reloadingCert) load() error {
	certPEM, err := os.ReadFile(t.certFile)
	if err != nil {
		return err
	}
	keyPEM, err := os.ReadFile(t.keyFile)
	if err != nil {
		return err
	}
	if bytes.Equal(certPEM, t.lastCert) && bytes.Equal(keyPEM, t.lastKey) {
		return nil
	}
	t.lastCert, t.lastKey = certPEM, keyPEM
	cert, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		return err
	}
	t.current.Store(&cert)
	return nil
}

func uniqueDirs(paths ...string) []string {
	var dirs []string
	seen := map[string]bool{}
	for _, p := range paths {
		dir := filepath.Dir(p)
		if !seen[dir] {
			seen[dir] = true
			dirs = append(dirs, dir)
		}
	}
	return dirs
}

type countingCredentials struct {
	credentials.TransportCredentials
	failures prometheus.Counter
}

func (c countingCredentials) ServerHandshake(conn net.Conn) (net.Conn, credentials.AuthInfo, error) {
	secure, info, err := c.TransportCredentials.ServerHandshake(conn)
	if err != nil {
		c.failures.Inc()
	}
	return secure, info, err
}

func (c countingCredentials) Clone() credentials.TransportCredentials {
	return countingCredentials{TransportCredentials: c.TransportCredentials.Clone(), failures: c.failures}
}
