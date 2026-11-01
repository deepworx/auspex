package e2e

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/deepworx/auspex/internal/config"
	"github.com/deepworx/auspex/internal/harness"
)

const (
	cityObject = "GeoLite2-City.mmdb"
	asnObject  = "GeoLite2-ASN.mmdb"

	s3PollInterval = 5 * time.Second
)

// withGeoIPFromS3 sets up the S3 source and nothing else, so the service has
// no MMDB paths and writes no files.
func withGeoIPFromS3(endpoint, secretAccessKey string) harness.Option {
	return harness.WithConfig(func(cfg *config.Config, dir string) {
		s3 := &cfg.GeoIP.S3
		s3.Endpoint = endpoint
		s3.Region = "eu-central-2"
		s3.Bucket = harness.FakeS3Bucket
		s3.CityKey = cityObject
		s3.ASNKey = asnObject
		s3.AccessKeyIDFile = filepath.Join(dir, "access-key-id")
		s3.SecretAccessKeyFile = filepath.Join(dir, "secret-access-key")
		s3.PollInterval = s3PollInterval
		mustWriteSecret(s3.AccessKeyIDFile, harness.S3AccessKeyID)
		mustWriteSecret(s3.SecretAccessKeyFile, secretAccessKey)
	})
}

func mustWriteSecret(path, value string) {
	if err := os.WriteFile(path, []byte(value+"\n"), 0o600); err != nil {
		panic(err)
	}
}

func testMMDB(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "geoip", name))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestBucketReturningAfterStartupEnrichesRowsWithoutRestart(t *testing.T) {
	t.Parallel()
	s3 := harness.NewFakeS3(t)
	s3.Put(cityObject, testMMDB(t, cityTestDB))
	s3.Put(asnObject, testMMDB(t, asnTestDB))
	s3.SetDown(true)

	h := harness.New(t, withGeoIPFromS3(s3.URL(), harness.S3SecretAccessKey))

	if code, _ := h.AdminGet(t, "/readyz"); code != 200 {
		t.Errorf("GET /readyz = %d, want 200 with the bucket down", code)
	}
	stream := h.OpenStream(t, harness.Identifier{NodeID: "gw"})
	sendFromClient(t, stream, "89.160.20.130")
	awaitRowFrom(t, h, "89.160.20.130")
	if got := queryGeo(t, h, "89.160.20.130"); got != (geo{}) {
		t.Errorf("geo with the bucket down = %+v, want type defaults", got)
	}
	if got := metric(t, h, `auspex_geoip_reloads_total{database="city",result="failure"}`); got == 0 {
		t.Error("no failed fetch counted with the bucket down")
	}

	s3.SetDown(false)
	awaitMetric(t, h, `auspex_geoip_database_loaded{database="city"}`, 1)
	awaitMetric(t, h, `auspex_geoip_database_loaded{database="asn"}`, 1)

	sendFromClient(t, stream, "89.160.20.131")
	awaitRowFrom(t, h, "89.160.20.131")
	if got := queryGeo(t, h, "89.160.20.131"); got != linkoping {
		t.Errorf("geo after the bucket returned = %+v, want %+v", got, linkoping)
	}
}

// TestRealS3ServerAcceptsSignedConditionalRequests checks the client settings
// against an S3 server other than AWS. FakeS3 can't tell a valid signature
// from a wrong one.
func TestRealS3ServerAcceptsSignedConditionalRequests(t *testing.T) {
	t.Parallel()
	s3 := harness.StartS3Server(t)
	s3.Put(t, cityObject, testMMDB(t, cityTestDB))
	s3.Put(t, "maxmind/GeoLite2%20ASN%2B1.mmdb", testMMDB(t, asnTestDB))
	keyNeedingEscapes := harness.WithConfig(func(cfg *config.Config, _ string) {
		cfg.GeoIP.S3.ASNKey = "maxmind/GeoLite2 ASN+1.mmdb"
	})

	h := harness.New(t, withGeoIPFromS3(s3.Endpoint, harness.S3SecretAccessKey), keyNeedingEscapes)
	awaitMetric(t, h, `auspex_geoip_database_loaded{database="city"}`, 1)
	awaitMetric(t, h, `auspex_geoip_database_loaded{database="asn"}`, 1)

	stream := h.OpenStream(t, harness.Identifier{NodeID: "gw"})
	sendFromClient(t, stream, "89.160.20.130")
	awaitRowFrom(t, h, "89.160.20.130")
	if got := queryGeo(t, h, "89.160.20.130"); got != linkoping {
		t.Errorf("geo = %+v, want %+v", got, linkoping)
	}

	for range 3 {
		h.Clock.Step(s3PollInterval)
		time.Sleep(200 * time.Millisecond)
	}
	assertMetric(t, h, `auspex_geoip_reloads_total{database="city",result="success"}`, 1)
	assertMetric(t, h, `auspex_geoip_reloads_total{database="city",result="failure"}`, 0)

	s3.Put(t, cityObject, testMMDB(t, countryTestDB))
	awaitMetric(t, h, `auspex_geoip_reloads_total{database="city",result="success"}`, 2)

	wrongSecret := harness.New(t, withGeoIPFromS3(s3.Endpoint, "not-the-secret"))
	wrongSecret.Await(t, func() (bool, string) {
		failures, _ := scrape(t, wrongSecret, `auspex_geoip_reloads_total{database="city",result="failure"}`)
		return failures > 0, "no failed fetch with the wrong secret"
	})
	assertMetric(t, wrongSecret, `auspex_geoip_database_loaded{database="city"}`, 0)
}
