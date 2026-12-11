# Changelog

Every release has an entry, newest first. Release Please writes the entries from conventional commits. Each entry also states the **minimum schema version**: the highest `schema/` file number that must be applied before rolling out that release. Roll out by applying the schema first, then the writers (see [docs/warehouse.md](docs/warehouse.md#upgrading)). [docs/releasing.md](docs/releasing.md) describes how the minimum schema version gets into each entry.

## Unreleased

Minimum schema version: 1

### Schema
- None.

## [0.4.1](https://github.com/deepworx/auspex/compare/v0.4.0...v0.4.1) (2026-12-11)


### Bug Fixes

* **deps:** update dependencies ([#31](https://github.com/deepworx/auspex/issues/31)) ([a7d8377](https://github.com/deepworx/auspex/commit/a7d8377a0a873b6672634f25457e1ee1ba045dfc))

## [0.4.0](https://github.com/deepworx/auspex/compare/v0.3.0...v0.4.0) (2026-11-01)


### Features

* **geoip:** load databases from S3 (DWX-548) ([#13](https://github.com/deepworx/auspex/issues/13)) ([0022e45](https://github.com/deepworx/auspex/commit/0022e45403b8f74e42fffe882961961abd73ee34))


### Bug Fixes

* **chart:** survive failed GeoIP updates (DWX-547) ([#11](https://github.com/deepworx/auspex/issues/11)) ([e55eb95](https://github.com/deepworx/auspex/commit/e55eb95b493b5f0552f3f06a0adae82dfd2b3be7))

## [0.3.0](https://github.com/deepworx/auspex/compare/v0.2.0...v0.3.0) (2026-10-30)

Minimum schema version: 1

### Schema
- None.

### Features

* **chart:** pin image by digest (DWX-476) ([#9](https://github.com/deepworx/auspex/issues/9)) ([7858a9a](https://github.com/deepworx/auspex/commit/7858a9a3067139f2159f8d09a90dba2626597b15))
* **config:** make the ClickHouse table configurable ([dbdf604](https://github.com/deepworx/auspex/commit/dbdf604502a57684691f84e0ce48846ae9190450))

## [0.2.0](https://github.com/deepworx/auspex/compare/v0.1.0...v0.2.0) (2026-10-24)

Minimum schema version: 1

### Schema
- None.

### Features

* **release:** sign image and chart with cosign (DWX-387) ([1f4ecc6](https://github.com/deepworx/auspex/commit/1f4ecc624aeb595f0324756146ef741b7330dd87))

## 0.1.0 (2026-10-24)

Minimum schema version: 1

### Schema
- `000001_create_access_logs.up.sql`: creates `access_logs_local` and `access_logs`.

### Features

* add Auspex v1 (DWX-370) ([40878ea](https://github.com/deepworx/auspex/commit/40878ea06522f7a7a590532ae75752ae428a1692))
* **admin:** serve metrics, healthz and readyz ([15c6d5c](https://github.com/deepworx/auspex/commit/15c6d5c392736f10260f3bba4d25d57841e30b1a))
* **chart:** add ALS TLS modes ([3417e08](https://github.com/deepworx/auspex/commit/3417e08793e1c5f733417cea55009ae9e9bb7d78))
* **chart:** add GeoIP updater sidecar and volume ([0ef4a26](https://github.com/deepworx/auspex/commit/0ef4a26d0c8cffe779666146ed66b39e7255ba12))
* **chart:** add HPA, PDB and rollout settings ([c6a429a](https://github.com/deepworx/auspex/commit/c6a429abb6784ad88c4588235101a3a453c5ea54))
* **chart:** add opt-in ingress NetworkPolicy ([87fad3f](https://github.com/deepworx/auspex/commit/87fad3f5196e53bae8fa650ece2ae57b915ed632))
* **chart:** add PodMonitor, scrape hints and alerts ([3007bf9](https://github.com/deepworx/auspex/commit/3007bf92805a2db3f36589733c0317cf2b206fae))
* **chart:** add Service, ServiceAccount and RBAC ([d6c0ad7](https://github.com/deepworx/auspex/commit/d6c0ad722d68f9f0a1c5e862660d8024fec8ff40))
* **chart:** default to the published GHCR image ([643c958](https://github.com/deepworx/auspex/commit/643c9585b6f4c9f3d3f7e95c0bd35b038ecfa89c))
* **chart:** harden pod and set resources and probes ([83b995a](https://github.com/deepworx/auspex/commit/83b995acdf29a58f7852ac046c4ae3fe5ef93427))
* **chart:** pass scheduling values through and document ([07b82b7](https://github.com/deepworx/auspex/commit/07b82b7d1f1aa0400bfcf3229209b4f875760bc0))
* **chart:** render config and mount ClickHouse secrets ([96b895d](https://github.com/deepworx/auspex/commit/96b895da4b5ae5a77e7b424b60dbd3fd7995dc5a))
* **config:** load YAML config and add --validate ([9edb36c](https://github.com/deepworx/auspex/commit/9edb36ce212be3d3e22e41d004082e0fbe8af0f5))
* **config:** read ClickHouse username from a file ([d90bc88](https://github.com/deepworx/auspex/commit/d90bc88897239d2237225a6f409f0e51af657c97))
* **examples:** add Envoy Gateway telemetry example ([608ada3](https://github.com/deepworx/auspex/commit/608ada345127fe141cc928d893cf1057b6cfe9ca))
* **geoip:** enrich Client Address with Geo/ASN ([26882f1](https://github.com/deepworx/auspex/commit/26882f1a7e2966e403b713938d952a02123c06cc))
* **image:** add distroless non-root container image ([767c86e](https://github.com/deepworx/auspex/commit/767c86e2228ca89d2ec9eb715bc75c6890c09b22))
* **ingest:** add server-only TLS on ALS ingest ([15f94ed](https://github.com/deepworx/auspex/commit/15f94ed335d27da79856b6e40e2d9104cb7e2375))
* **ingest:** add stream max age and drain budget ([60e36c2](https://github.com/deepworx/auspex/commit/60e36c2d9759da6dbad3c0f3a6635ed7da96a771))
* **ingest:** write HTTP entries from ALS to ClickHouse ([59d26c9](https://github.com/deepworx/auspex/commit/59d26c95078edc25c8969d35b05c724d868793a6))
* **k8s:** record allowlisted pod and namespace labels ([965b2bc](https://github.com/deepworx/auspex/commit/965b2bcaf85c84bea8c70b8f9da2077f1d5bd1de))
* **k8s:** resolve pods by IP history and start time ([07252bb](https://github.com/deepworx/auspex/commit/07252bb7ce74fb68c86ef715630fb5fd07307421))
* **k8s:** resolve the Workload Owner per role ([7f055e2](https://github.com/deepworx/auspex/commit/7f055e233212a812ab533fcdab8fbf8f99fa956c))
* **k8s:** resolve workload kind per role ([293c129](https://github.com/deepworx/auspex/commit/293c129fa26318e891db52840b372bc58329ddbd))
* **mapper:** map every HTTP and TCP entry field ([fa9994d](https://github.com/deepworx/auspex/commit/fa9994d8bd64133faad1e3b5a6d3d62ecef722b5))
* **pipeline:** add batch bytes histogram ([db28bdc](https://github.com/deepworx/auspex/commit/db28bdc1e119ec7ded21149fbf960e70f14ebb54))
* **pipeline:** add inserter pool and flush triggers ([e664486](https://github.com/deepworx/auspex/commit/e664486c90f2996181e831fbf26c5726bfd79b25))
* **schema:** add access_logs migration and harness ([c639211](https://github.com/deepworx/auspex/commit/c639211821dffb8ecdd47a6fd274305d62b03b06))
* **sink:** retry batches with dedup token ([b029f11](https://github.com/deepworx/auspex/commit/b029f11f5e348d1bd04dab53016142d101faf6f7))


### Bug Fixes

* **chart:** name the Service auspex by default ([9ff5636](https://github.com/deepworx/auspex/commit/9ff56369ca4fc862e7b4cd2a882271b912a562c8))
* **geoip:** count undecodable records as error ([d4543bc](https://github.com/deepworx/auspex/commit/d4543bcbb2df173659f229047ad22550df38f737))
* **ingest:** handle messages received at stream end ([c5dbb9a](https://github.com/deepworx/auspex/commit/c5dbb9a44f681e0e30314d48a9d587cb9ffda10d))
* **k8s:** keep resolved kind for gateway fallback ([20d2dab](https://github.com/deepworx/auspex/commit/20d2dab7789a56bcd3fe0621f16959183d737889))
* **service:** count drain budget from shutdown start ([ab2e3cf](https://github.com/deepworx/auspex/commit/ab2e3cfa0bcc25ba4b66746756c677356df2a593))
* **sink:** classify errors by ClickHouse code first ([cd24993](https://github.com/deepworx/auspex/commit/cd2499333e365089780be7e4449c29ffb5315034))
