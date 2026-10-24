package e2e

import (
	"bufio"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	datav3 "github.com/envoyproxy/go-control-plane/envoy/data/accesslog/v3"
	alsv3 "github.com/envoyproxy/go-control-plane/envoy/service/accesslog/v3"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/deepworx/auspex/internal/config"
	"github.com/deepworx/auspex/internal/harness"
)

func TestTLSClientDeliversEntries(t *testing.T) {
	t.Parallel()
	h, certs := newTLSHarness(t)

	stream := h.OpenStream(t, harness.Identifier{NodeID: "gateway-pod-1"}, tlsDialOption(t, certs.CAFile))
	stream.SendHTTP(t, &datav3.HTTPAccessLogEntry{
		CommonProperties: &datav3.AccessLogCommon{StartTime: timestamppb.New(harness.Epoch)},
	})

	h.AwaitCount(t, 1, "SELECT count() FROM auspex.access_logs WHERE cluster = ?", h.Cluster)
}

func TestPlaintextClientFailsAgainstTLSListener(t *testing.T) {
	t.Parallel()
	h, _ := newTLSHarness(t)

	conn, err := grpc.NewClient(h.ALSAddr(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	stream, err := alsv3.NewAccessLogServiceClient(conn).StreamAccessLogs(t.Context())
	if err == nil {
		_, err = stream.CloseAndRecv()
	}
	if err == nil {
		t.Fatal("plaintext stream succeeded against the TLS listener")
	}

	h.Await(t, func() (bool, string) {
		got := tlsMetric(t, h, "auspex_als_tls_handshake_failures_total")
		return got >= 1, "auspex_als_tls_handshake_failures_total = " + strconv.FormatFloat(got, 'f', -1, 64)
	})
}

func TestSecretVolumeSwapSwitchesServedCertificate(t *testing.T) {
	t.Parallel()
	volume := &secretVolume{dir: t.TempDir()}
	first := volume.update(t)
	h := harness.New(t, harness.WithConfig(func(cfg *config.Config, _ string) {
		cfg.ALS.TLS = config.ALSTLS{CertFile: volume.path("tls.crt"), KeyFile: volume.path("tls.key")}
	}))
	if err := tlsHandshake(t, h, first.CAFile); err != nil {
		t.Fatalf("handshake with the initial certificate: %v", err)
	}

	second := volume.update(t)

	h.Await(t, func() (bool, string) {
		err := tlsHandshake(t, h, second.CAFile)
		return err == nil, fmt.Sprintf("handshake trusting only the new CA: %v", err)
	})
	if got := tlsMetric(t, h, "auspex_als_tls_cert_reload_failures_total"); got != 0 {
		t.Errorf("auspex_als_tls_cert_reload_failures_total = %v, want 0", got)
	}
}

func TestInvalidReplacementKeepsPreviousCertificate(t *testing.T) {
	t.Parallel()
	h, certs := newTLSHarness(t)

	if err := os.WriteFile(certs.CertFile, []byte("not a certificate"), 0o644); err != nil {
		t.Fatal(err)
	}

	h.Await(t, func() (bool, string) {
		got := tlsMetric(t, h, "auspex_als_tls_cert_reload_failures_total")
		return got == 1, fmt.Sprintf("auspex_als_tls_cert_reload_failures_total = %v, want 1", got)
	})
	if err := tlsHandshake(t, h, certs.CAFile); err != nil {
		t.Errorf("handshake with the previous certificate: %v", err)
	}
}

func newTLSHarness(t *testing.T) (*harness.Harness, harness.CertFiles) {
	t.Helper()
	var certs harness.CertFiles
	h := harness.New(t, harness.WithConfig(func(cfg *config.Config, dir string) {
		var err error
		certs, err = harness.WriteCerts(dir)
		if err != nil {
			t.Fatal(err)
		}
		cfg.ALS.TLS = config.ALSTLS{CertFile: certs.CertFile, KeyFile: certs.KeyFile}
	}))
	return h, certs
}

func tlsDialOption(t *testing.T, caFile string) grpc.DialOption {
	t.Helper()
	return grpc.WithTransportCredentials(credentials.NewTLS(&tls.Config{RootCAs: certPool(t, caFile)}))
}

func certPool(t *testing.T, caFile string) *x509.CertPool {
	t.Helper()
	pem, err := os.ReadFile(caFile)
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(pem) {
		t.Fatalf("no certificates in %s", caFile)
	}
	return pool
}

// secretVolume lays out files the way the kubelet does for a Secret
// volume: each update is a new hidden directory that the ..data symlink is
// atomically swapped to, and the visible files link through ..data.
type secretVolume struct {
	dir     string
	version int
}

func (v *secretVolume) path(name string) string { return filepath.Join(v.dir, name) }

// update writes a fresh CA and server certificate into the volume.
func (v *secretVolume) update(t *testing.T) harness.CertFiles {
	t.Helper()
	v.version++
	versionDir := fmt.Sprintf("..v%d", v.version)
	if err := os.Mkdir(v.path(versionDir), 0o755); err != nil {
		t.Fatal(err)
	}
	certs, err := harness.WriteCerts(v.path(versionDir))
	if err != nil {
		t.Fatal(err)
	}
	links := map[string]string{"tls.crt": certs.CertFile, "tls.key": certs.KeyFile}
	for name, target := range links {
		if err := os.Rename(target, v.path(filepath.Join(versionDir, name))); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(versionDir, v.path("..data_tmp")); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(v.path("..data_tmp"), v.path("..data")); err != nil {
		t.Fatal(err)
	}
	for name := range links {
		if _, err := os.Lstat(v.path(name)); err == nil {
			continue
		}
		if err := os.Symlink(filepath.Join("..data", name), v.path(name)); err != nil {
			t.Fatal(err)
		}
	}
	return certs
}

// tlsHandshake completes a TLS handshake with the ALS listener, trusting
// only the CA in caFile.
func tlsHandshake(t *testing.T, h *harness.Harness, caFile string) error {
	t.Helper()
	conn, err := tls.Dial("tcp", h.ALSAddr(), &tls.Config{
		RootCAs:    certPool(t, caFile),
		ServerName: "localhost",
		NextProtos: []string{"h2"},
	})
	if err != nil {
		return err
	}
	return conn.Close()
}

// tlsMetric returns the value of an unlabelled metric from /metrics, or 0
// when it is absent.
func tlsMetric(t *testing.T, h *harness.Harness, name string) float64 {
	t.Helper()
	_, body := h.AdminGet(t, "/metrics")
	scanner := bufio.NewScanner(strings.NewReader(body))
	for scanner.Scan() {
		value, ok := strings.CutPrefix(scanner.Text(), name+" ")
		if !ok {
			continue
		}
		v, err := strconv.ParseFloat(value, 64)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		return v
	}
	return 0
}
