# Which Geo/ASN data provider fits Auspex?

Research for [DWX-356](https://linear.app/deepworx/issue/DWX-356). Date: 2026-10-24.

Question: which MMDB-format provider should Auspex use for Enrichment of the Client Address (location + network owner), for internal use at deepworx now and a possible open-source release later, at 10–100k lookups/s?

## Comparison

| | MaxMind GeoLite (City + ASN) | MaxMind GeoIP (commercial) | IPinfo Lite | IPinfo paid download | DB-IP Lite (City + ASN) | DB-IP commercial |
|---|---|---|---|---|---|---|
| License | GeoLite EULA, which uses CC BY-SA 4.0 for copyrightable parts [1] | Commercial, "Internal Restricted Business purposes" [4] | CC BY-SA 4.0, commercial use allowed [6] | Commercial (terms not public) | CC BY 4.0 [8] | Not stated publicly [10] |
| Account / auth | Account + license key required [2] | Account ID + license key [3] | Token required, including for the MMDB [7] | Token [11] | **None**, only accept a checkbox [9] | Customer account [10] |
| Attribution | Required [1] | No | Required ("powered by IPinfo" / link) [6] | No | Required (link to DB-IP.com) [8] | No [8] |
| Redistribution | Only with MaxMind's written consent or as CC allows. Shipping it in a product needs a paid Commercial Redistribution License [1][12] | No | Allowed under CC BY-SA (share-alike) | No | Allowed under CC BY | Unknown |
| Other obligations | Delete old copies within 30 days of a new release. Must not be used to identify individuals or households [1] | Same kind of use restrictions | — | — | — | — |
| Country / subdivision / city | Yes / yes / yes (MaxMind says City is "considerably less accurate" than GeoIP) [2] | Yes / yes / yes [5] | Country only [6] | City [11] | Yes / yes / yes (accuracy index 77 vs 96 commercial) [9] | Yes / yes / yes [10] |
| Lat/lon, accuracy radius | Yes, yes [5] | Yes, yes [5] | No | Yes | Lat/lon only, **no accuracy radius** (checked in the file) | Yes |
| ASN number + org | Yes (GeoLite ASN) | Yes (ISP DB) [4] | ASN, AS name, AS domain [7] | Yes | Yes (`compat=GeoLite2-ASN`, checked in the file) | Via ISP DB (€199.90/yr) |
| Anonymizer / hosting flags | No. `is_anycast` is empty, `is_anonymous_proxy` is deprecated [5] | Anonymous IP DB: VPN, hosting, public proxy, residential proxy, Tor exit [13] (price on request) | No | Core/Max plans: VPN, Tor, proxy, relay, residential proxy [11] | No | No |
| Update cadence | City Tue+Fri, ASN Mon–Fri [14] | City/ISP Mon–Fri, Anonymous IP daily [14] | Daily [6] | Not stated | **Monthly** [8] | Daily (€499.90/yr tier) or monthly [10] |
| Distribution | `geoipupdate` (also as Docker image `maxmindinc/geoipupdate`) or a permalink with HTTP Basic auth. 30 downloads/day [2][3] | Same, 1,000 downloads/day [15] | `https://ipinfo.io/data/ipinfo_lite.mmdb?token=…` [7] | `https://ipinfo.io/data/<file>?token=…`, 10 downloads/day [11] | Public URL `download.db-ip.com/free/dbip-city-lite-YYYY-MM.mmdb.gz` [9] | Customer area |
| MMDB schema | GeoIP2 | GeoIP2 | Flat, IPinfo-specific | IPinfo-specific | GeoIP2-compatible (checked) | GeoIP2-compatible |
| Cost | Free | City $1,628/yr, ISP $539/yr, Anonymous IP on request [4][13] | Free | Downloads from $1,000/month [11] | Free | Location €299.90/yr, Location+ISP €399.90/yr [10] |

## Value for security analytics

- **ASN number + org** is the field with the most signal. It separates cloud, hosting and residential origins and makes grouping by network owner cheap. Every free option provides it.
- **Country** is reliable across all providers. **City and lat/lon** from free data are coarse, and DB-IP Lite has no accuracy radius to tell how coarse. Treat them as rough hints, not evidence.
- **Anonymizer/hosting flags** (VPN, Tor, residential proxy) are the most valuable security fields, and no free tier has them. In MMDB form they cost money: MaxMind Anonymous IP, or IPinfo starting at $1,000/month.

## Go library and lookup cost

- [`oschwald/maxminddb-golang/v2`](https://github.com/oschwald/maxminddb-golang) (ISC). Lookups take `netip.Addr`. "Lookups, decoding, and iteration are safe to run concurrently." Files are memory-mapped (`mmap_unix.go`). It reads any MMDB, including IPinfo's schema. Requires Go 1.26 or later [16].
- [`oschwald/geoip2-golang/v2`](https://github.com/oschwald/geoip2-golang) (ISC) adds typed GeoIP2 structs on top. For the lowest overhead, its README suggests decoding into a small custom struct through maxminddb [17].
- **Hot reload is not built in.** The README warns that `Close` invalidates outstanding results and that an mmapped file must not be rewritten in place [16]. The usual pattern: write the new file, then rename it into place (`geoipupdate` does this). Open a new `Reader`, swap it in through an `atomic.Pointer`, and close the old one only after in-flight lookups finish (refcount or grace period).
- **Measured** with maxminddb-golang v2.8.0 against the DB-IP Lite files on an Apple M4 Pro, using random IPv4 addresses and decoding into small structs:

  | DB | 1 goroutine | 14 goroutines | allocs |
  |---|---|---|---|
  | City (country, city, subdivision, lat/lon) | 591 ns/op | 76 ns/op | 2 (116 B) |
  | ASN (number + org) | 166 ns/op | 20 ns/op | 1 (24 B) |

  City + ASN costs about 0.76 µs per lookup, so 100k lookups/s use about 8% of one core. Lookup cost does not decide the provider. A per-IP cache would be an optimisation, not a requirement. GeoLite/GeoIP files share the same format and tree structure, so expected costs are similar (not measured).

## Licensing implications for an open-source Auspex

- **Auspex should never bundle data files.** Bundling GeoLite breaks the EULA without a paid redistribution license [1][12]. CC BY-SA (IPinfo) and CC BY (DB-IP) would allow bundling, but would pull attribution and share-alike obligations into the release.
- **Downloading on the user's behalf:**
  - DB-IP Lite needs no credentials, so Auspex could fetch it directly. Users still have to show the attribution.
  - MaxMind and IPinfo need each user's own account and key or token. A self-built downloader would hold the user's credentials, so it is simpler to point users to `geoipupdate` (sidecar/init container) and only read the file path.
- **Choosing the GeoIP2 schema** lets the same code read GeoLite, GeoIP and DB-IP (Lite or commercial). Users then pick their own provider and carry the license for it.

## Open points

- The GeoLite EULA grants a license for "internal business purposes" [1]. The marketing page also offers a separate "Commercial GeoLite license" that covers "web traffic insights and analytics" [15]. It is unclear whether deepworx's internal security analytics needs the commercial license. Confirm with MaxMind (sales@maxmind.com) before relying on GeoLite in production.
- Not found publicly: DB-IP commercial license terms, MaxMind Anonymous IP pricing, and IPinfo's paid MMDB field list.

## Recommendation

> Partly superseded: [ADR 0001](../adr/0001-auspex-fetches-geoip-databases-from-s3.md) lets Auspex fetch the databases from an operator's bucket. It still bundles no data.

Build Enrichment against the **GeoIP2 MMDB schema**, with two configurable file paths (City, ASN) and atomic hot reload. Auspex does not download or bundle any data.

- **deepworx internal (v1):** **MaxMind GeoLite City + ASN**, delivered by `geoipupdate` as a sidecar with a deepworx license key. It updates more often (ASN on every weekday) and includes accuracy radius. If anonymizer flags are needed later, **GeoIP City + Anonymous IP** works with the same schema, the same tooling and no code change. Settle the open licensing point above first.
- **Open-source default:** document GeoLite (bring your own key) and **DB-IP Lite** (no account) as supported sources.
- **Not recommended:** IPinfo. Lite is country-only and uses a different schema, and paid downloads start at $1,000/month.

**Trade-off:** GeoLite brings account/EULA overhead: a license key to manage, the 30-day deletion rule, and no redistribution. In return it updates more often and has accuracy radius, plus a clean upgrade path to paid flags. DB-IP Lite has no license friction and suits open source well, but updates only monthly, is less accurate and has no accuracy radius. Neither free option provides the anonymizer/VPN flags that matter most for security analytics. Those need a paid MaxMind product.

## Sources

1. MaxMind GeoLite EULA — https://www.maxmind.com/en/geolite2/eula
2. MaxMind GeoLite free data (dev docs) — https://dev.maxmind.com/geoip/geolite2-free-geolocation-data/
3. MaxMind, Updating databases — https://dev.maxmind.com/geoip/updating-databases/
4. MaxMind GeoIP databases and pricing — https://www.maxmind.com/en/geoip-databases
5. MaxMind City and Country database fields — https://dev.maxmind.com/geoip/docs/databases/city-and-country/
6. IPinfo Lite — https://ipinfo.io/lite
7. IPinfo Lite database docs — https://ipinfo.io/developers/ipinfo-lite-database
8. DB-IP Lite databases — https://db-ip.com/db/lite.php
9. DB-IP IP to City Lite — https://db-ip.com/db/download/ip-to-city-lite
10. DB-IP commercial databases — https://db-ip.com/db/ and https://db-ip.com/db/ip-to-location
11. IPinfo pricing — https://ipinfo.io/pricing ; database download docs — https://ipinfo.io/developers/database-download
12. MaxMind Commercial Redistribution License for GeoLite — https://support.maxmind.com/hc/en-us/articles/4408928143643
13. MaxMind Anonymous IP database — https://dev.maxmind.com/geoip/docs/databases/anonymous-ip/
14. MaxMind release schedule — https://support.maxmind.com/hc/en-us/articles/4408216129947-Download-and-Update-Databases
15. MaxMind GeoLite vs GeoIP — https://www.maxmind.com/en/geolite-free-ip-geolocation-data
16. maxminddb-golang — https://github.com/oschwald/maxminddb-golang
17. geoip2-golang — https://github.com/oschwald/geoip2-golang
