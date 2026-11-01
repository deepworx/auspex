package geoip_test

import (
	"bytes"
	"context"
	"log/slog"
	"net/netip"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	clocktesting "k8s.io/utils/clock/testing"

	"github.com/deepworx/auspex/internal/config"
	"github.com/deepworx/auspex/internal/geoip"
	"github.com/deepworx/auspex/internal/harness"
	"github.com/deepworx/auspex/internal/row"
)

const (
	cityKey = "GeoLite2-City.mmdb"
	asnKey  = "GeoLite2-ASN.mmdb"

	// clientIP is in the City, Country and ASN test MMDBs.
	clientIP = "89.160.20.130"

	pollInterval = 6 * time.Hour
	awaitTimeout = 10 * time.Second
)

func mmdb(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "e2e", "testdata", "geoip", name))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func cityDB(t *testing.T) []byte    { return mmdb(t, "GeoIP2-City-Test.mmdb") }
func countryDB(t *testing.T) []byte { return mmdb(t, "GeoIP2-Country-Test.mmdb") }
func asnDB(t *testing.T) []byte     { return mmdb(t, "GeoLite2-ASN-Test.mmdb") }

// bucketWithDatabases is a FakeS3 holding valid City and ASN objects.
func bucketWithDatabases(t *testing.T) *harness.FakeS3 {
	t.Helper()
	s3 := harness.NewFakeS3(t)
	s3.Put(cityKey, cityDB(t))
	s3.Put(asnKey, asnDB(t))
	return s3
}

type fixture struct {
	t        *testing.T
	s3       *harness.FakeS3
	clock    *clocktesting.FakeClock
	registry *prometheus.Registry
	enricher *geoip.Enricher
	cfg      config.GeoIPS3

	stop    context.CancelFunc
	stopped chan struct{}
}

// newFixture builds an Enricher on s3 without running it.
func newFixture(t *testing.T, s3 *harness.FakeS3, configure ...func(*config.GeoIPS3)) *fixture {
	t.Helper()
	dir := t.TempDir()
	cfg := config.Default().GeoIP
	cfg.S3.Endpoint = s3.URL()
	cfg.S3.Region = "eu-central-2"
	cfg.S3.Bucket = harness.FakeS3Bucket
	cfg.S3.CityKey = cityKey
	cfg.S3.ASNKey = asnKey
	cfg.S3.AccessKeyIDFile = filepath.Join(dir, "access-key-id")
	cfg.S3.SecretAccessKeyFile = filepath.Join(dir, "secret-access-key")
	cfg.S3.PollInterval = pollInterval
	writeSecret(t, cfg.S3.AccessKeyIDFile, "access-key\n")
	writeSecret(t, cfg.S3.SecretAccessKeyFile, "secret-key\n")
	for _, fn := range configure {
		fn(&cfg.S3)
	}
	f := &fixture{
		t:        t,
		s3:       s3,
		clock:    clocktesting.NewFakeClock(time.Now()),
		registry: prometheus.NewRegistry(),
		cfg:      cfg.S3,
	}
	f.enricher = geoip.New(cfg, f.clock, f.registry, slog.New(slog.DiscardHandler))
	return f
}

// running is newFixture with the Enricher running until the test ends.
func running(t *testing.T, s3 *harness.FakeS3, configure ...func(*config.GeoIPS3)) *fixture {
	t.Helper()
	f := newFixture(t, s3, configure...)
	f.run()
	t.Cleanup(f.shutdown)
	return f
}

func (f *fixture) run() {
	ctx, cancel := context.WithCancel(context.Background())
	f.stop = cancel
	f.stopped = make(chan struct{})
	go func() {
		defer close(f.stopped)
		f.enricher.Run(ctx)
	}()
}

func (f *fixture) shutdown() {
	f.t.Helper()
	f.stop()
	select {
	case <-f.stopped:
	case <-time.After(awaitTimeout):
		f.t.Fatal("Run did not return after shutdown")
	}
}

func (f *fixture) enrich() row.Row {
	r := row.New()
	r.ClientAddress = netip.MustParseAddr(clientIP)
	f.enricher.Enrich(&r)
	return r
}

func (f *fixture) reloads(database, result string) int {
	return int(f.metric("auspex_geoip_reloads_total", "database", database, "result", result))
}

func (f *fixture) loaded(database string) bool {
	return f.metric("auspex_geoip_database_loaded", "database", database) == 1
}

func (f *fixture) metric(name string, labels ...string) float64 {
	f.t.Helper()
	families, err := f.registry.Gather()
	if err != nil {
		f.t.Fatal(err)
	}
	metrics := harness.Metrics{}
	for _, family := range families {
		metrics[family.GetName()] = family
	}
	return metrics.Value(name, labels...)
}

// await waits for cond, moving the clock on by step per check so polls run.
func (f *fixture) await(step time.Duration, what string, cond func() bool) {
	f.t.Helper()
	deadline := time.Now().Add(awaitTimeout)
	for !cond() {
		if time.Now().After(deadline) {
			f.t.Fatalf("timed out waiting for %s", what)
		}
		f.clock.Step(step)
		time.Sleep(time.Millisecond)
	}
}

func (f *fixture) awaitLoaded() {
	f.t.Helper()
	f.await(pollInterval, "both databases", func() bool { return f.loaded("city") && f.loaded("asn") })
}

func writeSecret(t *testing.T, path, value string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(value), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestDatabasesLoadFromS3(t *testing.T) {
	t.Parallel()
	f := running(t, bucketWithDatabases(t))

	f.awaitLoaded()

	got := f.enrich()
	if got.ClientCity != "Linköping" || got.ClientASN != 29518 {
		t.Errorf("city, asn = %q, %d, want Linköping, 29518", got.ClientCity, got.ClientASN)
	}
	for _, database := range []string{"city", "asn"} {
		if n := f.reloads(database, "success"); n != 1 {
			t.Errorf("%s reloads = %d, want 1", database, n)
		}
	}
	if got := f.metric("auspex_geoip_database_build_timestamp_seconds", "database", "city"); got == 0 {
		t.Error("city build timestamp = 0")
	}
}

func TestNewDoesNotWaitForTheBucket(t *testing.T) {
	t.Parallel()
	s3 := harness.NewFakeS3(t)
	s3.Hang(cityKey)
	s3.Hang(asnKey)

	f := running(t, s3, func(cfg *config.GeoIPS3) { cfg.RequestTimeout = time.Hour })

	if got := f.enrich(); got.ClientCountry != "" || got.ClientASN != 0 {
		t.Errorf("country, asn = %q, %d, want type defaults", got.ClientCountry, got.ClientASN)
	}
}

func TestUnreachableBucketIsRetriedWellBeforeThePollInterval(t *testing.T) {
	t.Parallel()
	s3 := bucketWithDatabases(t)
	s3.SetDown(true)
	f := running(t, s3, func(cfg *config.GeoIPS3) { cfg.ASNKey = "" })
	f.await(0, "a failed fetch", func() bool { return f.reloads("city", "failure") == 1 })
	if f.loaded("city") {
		t.Error("city loaded while the bucket is down")
	}
	if got := f.enrich(); got.ClientCountry != "" {
		t.Errorf("country = %q, want the type default", got.ClientCountry)
	}

	s3.SetDown(false)
	f.await(0, "the poll loop to wait", f.clock.HasWaiters)
	f.clock.Step(time.Minute)

	f.await(0, "the retry", func() bool { return f.loaded("city") })
	if got := f.enrich(); got.ClientCountry != "SE" {
		t.Errorf("country after the retry = %q, want SE", got.ClientCountry)
	}
}

func TestBucketFailureKeepsTheLastGoodDatabase(t *testing.T) {
	t.Parallel()
	s3 := bucketWithDatabases(t)
	f := running(t, s3)
	f.awaitLoaded()

	s3.SetDown(true)
	f.await(pollInterval, "failed fetches", func() bool { return f.reloads("city", "failure") >= 2 })

	if !f.loaded("city") {
		t.Error("city unloaded by a failed fetch")
	}
	if got := f.enrich(); got.ClientCity != "Linköping" {
		t.Errorf("city = %q, want the last good data", got.ClientCity)
	}
}

func TestCorruptObjectIsRejectedOnce(t *testing.T) {
	t.Parallel()
	s3 := bucketWithDatabases(t)
	f := running(t, s3)
	f.awaitLoaded()

	s3.Put(cityKey, []byte("not an mmdb"))
	f.await(pollInterval, "the rejection", func() bool { return f.reloads("city", "failure") == 1 })
	before := s3.NotModified(cityKey)
	f.await(pollInterval, "later polls", func() bool { return s3.NotModified(cityKey) >= before+3 })

	if n := f.reloads("city", "failure"); n != 1 {
		t.Errorf("failures = %d, want 1", n)
	}
	if n := s3.Downloads(cityKey); n != 2 {
		t.Errorf("downloads = %d, want the first version and the corrupt one", n)
	}
	if got := f.enrich(); got.ClientCity != "Linköping" {
		t.Errorf("city = %q, want the last good data", got.ClientCity)
	}
}

func TestObjectDamagedBehindIntactMetadataIsRejected(t *testing.T) {
	t.Parallel()
	s3 := bucketWithDatabases(t)
	f := running(t, s3)
	f.awaitLoaded()

	damaged := bytes.Clone(cityDB(t))
	for i := range len(damaged) / 2 {
		damaged[i] = 0xff
	}
	s3.Put(cityKey, damaged)
	f.await(pollInterval, "the rejection", func() bool { return f.reloads("city", "failure") == 1 })

	if got := f.enrich(); got.ClientCity != "Linköping" {
		t.Errorf("city = %q, want the last good data", got.ClientCity)
	}
}

func TestUnchangedObjectIsNotDownloadedAgain(t *testing.T) {
	t.Parallel()
	s3 := bucketWithDatabases(t)
	f := running(t, s3)
	f.awaitLoaded()

	f.await(pollInterval, "later polls", func() bool { return s3.NotModified(cityKey) >= 3 && s3.NotModified(asnKey) >= 3 })

	for _, key := range []string{cityKey, asnKey} {
		if n := s3.Downloads(key); n != 1 {
			t.Errorf("%s downloads = %d, want 1", key, n)
		}
	}
	if n := f.reloads("city", "success"); n != 1 {
		t.Errorf("reloads = %d, want 1", n)
	}
}

func TestNewObjectVersionReplacesTheDatabase(t *testing.T) {
	t.Parallel()
	s3 := bucketWithDatabases(t)
	f := running(t, s3)
	f.awaitLoaded()

	s3.Put(cityKey, countryDB(t))
	f.await(pollInterval, "the new version", func() bool { return f.reloads("city", "success") == 2 })

	if got := f.enrich(); got.ClientCountry != "SE" || got.ClientCity != "" {
		t.Errorf("country, city = %q, %q, want the Country MMDB's SE, none", got.ClientCountry, got.ClientCity)
	}
}

func TestCityAndASNFailIndependently(t *testing.T) {
	t.Parallel()
	missing := harness.NewFakeS3(t)
	missing.Put(asnKey, asnDB(t))
	hanging := harness.NewFakeS3(t)
	hanging.Put(asnKey, asnDB(t))
	hanging.Hang(cityKey)

	for name, s3 := range map[string]*harness.FakeS3{"missing": missing, "hanging": hanging} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := running(t, s3, func(cfg *config.GeoIPS3) { cfg.RequestTimeout = time.Hour })

			f.await(0, "the ASN database", func() bool { return f.loaded("asn") })

			if f.loaded("city") {
				t.Error("city loaded")
			}
			if got := f.enrich(); got.ClientASN != 29518 {
				t.Errorf("asn = %d, want 29518", got.ClientASN)
			}
		})
	}
}

func TestRequestTimeoutCountsAsAFailure(t *testing.T) {
	t.Parallel()
	s3 := harness.NewFakeS3(t)
	s3.Hang(cityKey)
	f := running(t, s3, func(cfg *config.GeoIPS3) { cfg.RequestTimeout = 10 * time.Millisecond })

	f.await(0, "the timeout", func() bool { return f.reloads("city", "failure") == 1 })
}

func TestShutdownCancelsAFetchInProgress(t *testing.T) {
	t.Parallel()
	s3 := harness.NewFakeS3(t)
	s3.Hang(cityKey)
	s3.Put(asnKey, asnDB(t))
	f := newFixture(t, s3, func(cfg *config.GeoIPS3) { cfg.RequestTimeout = time.Hour })
	f.run()
	f.await(0, "the ASN database", func() bool { return f.loaded("asn") })

	f.shutdown()

	if n := f.reloads("city", "failure"); n != 0 {
		t.Errorf("failures = %d, want a cancelled fetch not to count", n)
	}
}

func TestRotatedCredentialsAreUsedWithoutRestart(t *testing.T) {
	t.Parallel()
	s3 := bucketWithDatabases(t)
	f := running(t, s3)
	f.awaitLoaded()
	if got := s3.AccessKeyID(); got != "access-key" {
		t.Fatalf("access key = %q, want the file's without its newline", got)
	}

	writeSecret(t, f.cfg.AccessKeyIDFile, "rotated-key\n")

	f.await(pollInterval, "a request with the new key", func() bool { return s3.AccessKeyID() == "rotated-key" })
}

func TestMissingCredentialsFailOpen(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	secret := filepath.Join(dir, "secret-access-key")
	f := running(t, bucketWithDatabases(t), func(cfg *config.GeoIPS3) { cfg.SecretAccessKeyFile = secret })
	f.await(0, "a failed fetch", func() bool { return f.reloads("city", "failure") >= 1 })

	writeSecret(t, secret, "secret-key")

	f.awaitLoaded()
}
