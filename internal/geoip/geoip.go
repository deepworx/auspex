// Package geoip enriches the Client Address with location and network owner
// from operator-supplied GeoIP2-schema City and ASN MMDBs, read from local
// files or fetched from an S3-compatible bucket.
package geoip

import (
	"context"
	"log/slog"
	"net/netip"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"k8s.io/utils/clock"

	"github.com/deepworx/auspex/internal/config"
	"github.com/deepworx/auspex/internal/enrich"
	"github.com/deepworx/auspex/internal/row"
)

// filePollInterval is how often local MMDB files are checked for changes.
const filePollInterval = 10 * time.Second

// Database names (label database).
const (
	databaseCity = "city"
	databaseASN  = "asn"
)

// Lookup results (label result).
const (
	resultFound     = "found"
	resultNotFound  = "not_found"
	resultNotPublic = "not_public"
	resultError     = "error"
)

var cgnat = netip.MustParsePrefix("100.64.0.0/10")

// Enricher fills the Geo/ASN columns of each row from its Client Address.
// It needs no per-stream state, so it is its own StreamEnricher.
type Enricher struct {
	clock     clock.WithTicker
	city, asn *database
	lookups   *prometheus.CounterVec
}

// New loads whichever local MMDBs exist now. Missing or unreadable files
// leave that database unloaded until Run picks up a good file. S3 objects are
// left to Run, so the bucket can never delay startup.
func New(cfg config.GeoIP, clk clock.WithTicker, reg prometheus.Registerer, logger *slog.Logger) *Enricher {
	m := newMetrics(reg)
	e := &Enricher{clock: clk, lookups: m.lookups}
	if cfg.S3.Enabled() {
		e.city = newDatabase(databaseCity, newS3Source(cfg.S3, cfg.S3.CityKey), cfg.S3.PollInterval, m, logger.With("key", cfg.S3.CityKey))
		e.asn = newDatabase(databaseASN, newS3Source(cfg.S3, cfg.S3.ASNKey), cfg.S3.PollInterval, m, logger.With("key", cfg.S3.ASNKey))
		return e
	}
	cityLogger, asnLogger := logger.With("path", cfg.CityDatabase), logger.With("path", cfg.ASNDatabase)
	e.city = newDatabase(databaseCity, newFileSource(cfg.CityDatabase, cityLogger), filePollInterval, m, cityLogger)
	e.asn = newDatabase(databaseASN, newFileSource(cfg.ASNDatabase, asnLogger), filePollInterval, m, asnLogger)
	_ = e.city.refresh(context.Background())
	_ = e.asn.refresh(context.Background())
	return e
}

// Run keeps the MMDBs current until ctx is cancelled. Each database polls on
// its own, so a slow or failing one does not hold up the other.
func (e *Enricher) Run(ctx context.Context) {
	var running sync.WaitGroup
	running.Go(func() { e.city.watch(ctx, e.clock) })
	running.Go(func() { e.asn.watch(ctx, e.clock) })
	running.Wait()
}

// ForStream implements enrich.Enricher.
func (e *Enricher) ForStream(enrich.Stream) enrich.StreamEnricher { return e }

// Enrich implements enrich.StreamEnricher. Non-public addresses skip the
// lookup and keep the type defaults.
func (e *Enricher) Enrich(r *row.Row) {
	addr := r.ClientAddress.Unmap()
	if !isPublic(addr) {
		e.count(e.city, resultNotPublic)
		e.count(e.asn, resultNotPublic)
		return
	}
	e.lookupCity(addr, r)
	e.lookupASN(addr, r)
}

func (e *Enricher) lookupCity(addr netip.Addr, r *row.Row) {
	var rec cityRecord
	if !e.lookup(e.city, addr, &rec) {
		return
	}
	r.ClientCountry = rec.Country.ISOCode
	if len(rec.Subdivisions) > 0 {
		r.ClientSubdivision = rec.Subdivisions[0].Names.English
	}
	r.ClientCity = rec.City.Names.English
	r.ClientLatitude = float32(rec.Location.Latitude)
	r.ClientLongitude = float32(rec.Location.Longitude)
	r.ClientAccuracyRadius = rec.Location.AccuracyRadius
}

func (e *Enricher) lookupASN(addr netip.Addr, r *row.Row) {
	var rec asnRecord
	if !e.lookup(e.asn, addr, &rec) {
		return
	}
	r.ClientASN = rec.Number
	r.ClientASOrg = rec.Organization
}

// lookup decodes the record for addr into rec and counts the result. It
// reports false when db is not loaded or has no usable record.
func (e *Enricher) lookup(db *database, addr netip.Addr, rec any) bool {
	reader := db.reader.Load()
	if reader == nil {
		return false
	}
	res := reader.Lookup(addr)
	result := resultFound
	switch {
	case res.Err() != nil:
		result = resultError
	case !res.Found():
		result = resultNotFound
	case res.Decode(rec) != nil:
		result = resultError
	}
	e.lookups.WithLabelValues(db.name, result).Inc()
	return result == resultFound
}

// count records a lookup result for a loaded database only.
func (e *Enricher) count(db *database, result string) {
	if db.reader.Load() != nil {
		e.lookups.WithLabelValues(db.name, result).Inc()
	}
}

// isPublic excludes unspecified, loopback, link-local, multicast, RFC 1918,
// ULA and CGNAT addresses.
func isPublic(addr netip.Addr) bool {
	return addr.IsGlobalUnicast() && !addr.IsPrivate() && !cgnat.Contains(addr)
}

type names struct {
	English string `maxminddb:"en"`
}

type cityRecord struct {
	Country struct {
		ISOCode string `maxminddb:"iso_code"`
	} `maxminddb:"country"`
	Subdivisions []struct {
		Names names `maxminddb:"names"`
	} `maxminddb:"subdivisions"`
	City struct {
		Names names `maxminddb:"names"`
	} `maxminddb:"city"`
	Location struct {
		Latitude       float64 `maxminddb:"latitude"`
		Longitude      float64 `maxminddb:"longitude"`
		AccuracyRadius uint16  `maxminddb:"accuracy_radius"`
	} `maxminddb:"location"`
}

type asnRecord struct {
	Number       uint32 `maxminddb:"autonomous_system_number"`
	Organization string `maxminddb:"autonomous_system_organization"`
}
