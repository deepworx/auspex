package harness

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	clocktesting "k8s.io/utils/clock/testing"

	"github.com/deepworx/auspex/internal/config"
	"github.com/deepworx/auspex/internal/service"
)

// Epoch is the fake clock's start time. It is recent: the table's TTL is
// relative to the real time, and ClickHouse may drop parts with older
// timestamps while a test still reads them.
var Epoch = time.Now().UTC().Truncate(time.Second)

// Harness is one Auspex instance assembled in-process for a test.
type Harness struct {
	// Cluster is the unique cluster name of this instance. Rows written by
	// it, and only those, carry it, so tests sharing the database stay
	// isolated.
	Cluster string
	// Config is the config the service was built from.
	Config config.Config
	// Clock is the service's clock. Advance it to trigger timers.
	Clock *clocktesting.FakeClock
	// Kubernetes is the fake clientset the service watches. Seed it with
	// WithKubeObjects and mutate it during the test.
	Kubernetes *fake.Clientset
	// ClickHouse is the shared container the service writes to.
	ClickHouse *ClickHouse
	// Dir is a per-test directory for files the config points at (MMDBs,
	// certificates). Tests may replace files in it to exercise hot reloads.
	Dir string

	service     *service.Service
	proxy       *pausableProxy
	kubeWatches *kubeWatches
	lifecycle
}

// Option customises the harness before the service is built.
type Option func(*settings)

type settings struct {
	configure   []func(*config.Config, string)
	kubeObjects []runtime.Object
	kubeGate    <-chan struct{}
}

// WithConfig changes the config before the service is built. dir is the
// per-test Harness.Dir.
func WithConfig(fn func(cfg *config.Config, dir string)) Option {
	return func(s *settings) { s.configure = append(s.configure, fn) }
}

var clusterSeq atomic.Int64

// New builds and starts an Auspex instance against the shared ClickHouse and
// stops it when the test ends.
func New(t testing.TB, opts ...Option) *Harness {
	t.Helper()
	ch := SharedClickHouse(t)

	var s settings
	for _, opt := range opts {
		opt(&s)
	}

	h := &Harness{
		Cluster:    fmt.Sprintf("test-%d-%d", time.Now().UnixNano(), clusterSeq.Add(1)),
		Clock:      clocktesting.NewFakeClock(Epoch),
		Kubernetes: fake.NewClientset(s.kubeObjects...),
		ClickHouse: ch,
		Dir:        t.TempDir(),
	}
	h.kubeWatches = trackKubeWatches(h.Kubernetes)
	if s.kubeGate != nil {
		gateKubeLists(h.Kubernetes, s.kubeGate)
	}

	proxy, err := startProxy(strings.TrimPrefix(ch.URL, "https://"))
	if err != nil {
		t.Fatalf("start ClickHouse proxy: %v", err)
	}
	t.Cleanup(proxy.close)
	h.proxy = proxy

	cfg := config.Default()
	cfg.Cluster = h.Cluster
	cfg.ClickHouse.URL = fmt.Sprintf("https://localhost:%d", proxy.port())
	cfg.ClickHouse.CAFile = ch.CAFile
	cfg.ClickHouse.Username = Username
	cfg.ClickHouse.PasswordFile = ch.PasswordFile
	cfg.ALS.ListenAddress = "127.0.0.1:0"
	cfg.Admin.ListenAddress = "127.0.0.1:0"
	for _, fn := range s.configure {
		fn(&cfg, h.Dir)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("harness config: %v", err)
	}
	h.Config = cfg

	svc, err := service.New(cfg, service.Options{
		Clock:      h.Clock,
		Kubernetes: h.Kubernetes,
	})
	if err != nil {
		t.Fatalf("build service: %v", err)
	}
	h.service = svc

	ctx, cancel := context.WithCancel(context.Background())
	h.cancel = cancel
	h.done = make(chan error, 1)
	go func() { h.done <- svc.Run(ctx) }()
	t.Cleanup(func() {
		proxy.setPaused(false)
		proxy.setHolding(false)
		proxy.setStopped(false)
		h.Shutdown(t)
	})
	if s.kubeGate == nil {
		h.AwaitReady(t)
	}
	return h
}

// AwaitReady waits until /readyz reports ready and every informer watches
// the fake clientset, so the test may mutate it.
func (h *Harness) AwaitReady(t testing.TB) {
	t.Helper()
	h.Await(t, func() (bool, string) {
		code, body := h.AdminGet(t, "/readyz")
		return code == http.StatusOK, fmt.Sprintf("/readyz = %d %s", code, body)
	})
	h.awaitKubeWatches(t)
}

// AdminGet performs a GET against the admin port and returns status and body.
func (h *Harness) AdminGet(t testing.TB, path string) (int, string) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://"+h.service.AdminAddr().String()+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET %s: %v", path, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return resp.StatusCode, string(body)
}
