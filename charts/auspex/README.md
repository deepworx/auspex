# auspex

Helm chart for Auspex, which receives Envoy access logs over the Access Log
Service (ALS), enriches them and writes them to ClickHouse.

## Install

Create a Secret with the credentials of the ClickHouse user Auspex inserts as:

```sh
kubectl create secret generic auspex-clickhouse \
  --from-literal=username=auspex \
  --from-file=password=./clickhouse-password
```

Then install a released version of the chart from its OCI registry:

```sh
helm install auspex oci://ghcr.io/deepworx/charts/auspex --version <version> \
  --set config.cluster=my-cluster \
  --set config.clickhouse.url=https://clickhouse.example.com:8443 \
  --set clickhouse.existingSecret=auspex-clickhouse
```

Each chart version deploys the image of the same version (`appVersion`). The
published chart pins that image by digest, which the release workflow writes
into `image.digest` when it packages the chart. The `values.yaml` at the
release tag leaves it empty; see [Releasing](../../docs/releasing.md#pinned-image).

Envoy sends access logs to the Service `auspex.<namespace>:8080` (port name
`grpc`). Metrics, liveness and readiness are served on port `8081` (`admin`).
[`examples/`](examples/README.md) has the Envoy Gateway `EnvoyProxy` that
points Envoy at that Service.

## Configuration

`config` is the Auspex config file. Any key the binary accepts can be set
there, and the binary's defaults apply to keys left out. The chart sets these
keys itself and overrides them in `config`:

| Key | Value |
|---|---|
| `clickhouse.username_file` | `/etc/auspex/clickhouse/username` |
| `clickhouse.password_file` | `/etc/auspex/clickhouse/password` |
| `clickhouse.ca_file` | `/etc/auspex/clickhouse-ca/ca.crt`, when `clickhouse.ca` is set |
| `als.listen_address` | `:<service.grpcPort>` |
| `admin.listen_address` | `:<service.adminPort>` |
| `als.tls.cert_file` / `key_file` | `/etc/auspex/als-tls/tls.crt` / `tls.key`, when `als.tls.mode` is not `none` |
| `geoip.city_database` / `asn_database` | `/var/lib/auspex/geoip/<geoip.cityFile>` / `<geoip.asnFile>`, with `geoip.updater` or `geoip.volume` |
| `geoip.s3` | The `geoip.s3` values, with `access_key_id_file` and `secret_access_key_file` under `/etc/auspex/geoip-s3/`, when `geoip.s3.enabled` |

Auspex writes to `<config.clickhouse.database>.<config.clickhouse.table>`,
by default `auspex.access_logs`. A different table name needs a matching copy
of the schema; see the [warehouse operator guide](../../docs/warehouse.md#another-table-name).

A change to `config` rolls the Deployment through the `checksum/config` pod
annotation. Rendering fails without `config.cluster` or
`clickhouse.existingSecret`.

| Value | Default | Description |
|---|---|---|
| `clickhouse.existingSecret` | `""` | Secret with the ClickHouse credentials (required) |
| `clickhouse.usernameKey` / `passwordKey` | `username` / `password` | Keys in that Secret |
| `clickhouse.ca.existingSecret` / `existingConfigMap` | `""` | Optional CA bundle; system roots otherwise |
| `clickhouse.ca.key` | `ca.crt` | Key of the CA bundle |
| `image.repository` | `ghcr.io/deepworx/auspex` | Public image published with each release |
| `image.tag` | chart `appVersion` | |
| `image.digest` | `""`, published charts: the release's image digest | Rendered as `<repository>:<tag>@<digest>`. The digest decides what is pulled, so set `image.digest: ""` when overriding `image.tag` on a published chart |
| `autoscaling.enabled` | `true` | HPA on CPU; `replicaCount` applies when disabled |
| `autoscaling.minReplicas` / `maxReplicas` | `2` / `10` | |
| `autoscaling.targetCPUUtilizationPercentage` | `70` | |
| `replicaCount` | `2` | Fixed replicas without autoscaling |
| `podDisruptionBudget.maxUnavailable` | `1` | |
| `resources` | requests `500m`/`512Mi`, limit `1Gi` memory | No CPU limit |
| `service.name` | `auspex` | Service name, independent of the release name |
| `preStopSleepSeconds` | `5` | Delay before SIGTERM so Envoy stops sending |
| `terminationGracePeriodSeconds` | `30` | Must exceed `preStopSleepSeconds` + `config.pipeline.drain_budget` (`20s`) |
| `serviceAccount.create` / `rbac.create` | `true` | |
| `nodeSelector`, `tolerations`, `affinity`, `topologySpreadConstraints`, `priorityClassName`, `imagePullSecrets`, `podAnnotations`, `podLabels` | empty | Passed through to the pod |

On SIGTERM Auspex closes the ALS streams, stops the gRPC server and drains
the queue, all within `pipeline.drain_budget` counted from SIGTERM, and drops
what is left as `shutdown`. Keep `preStopSleepSeconds` + `drain_budget` below
`terminationGracePeriodSeconds`, so the pod is never killed before that
remainder is counted.

## ALS TLS

The ALS port serves plaintext gRPC by default. `als.tls.mode` turns on
server-only TLS:

| Mode | Certificate source |
|---|---|
| `none` | Plaintext (default) |
| `existingSecret` | The `kubernetes.io/tls` Secret `als.tls.secretName` (keys `tls.crt`, `tls.key`) |
| `certManager` | A cert-manager `Certificate` from `als.tls.certManager.issuerRef` (required), written to `als.tls.secretName` or `<fullname>-als-tls` |

With `certManager`, `dnsNames` default to the Service DNS names
(`<service.name>`, `<service.name>.<namespace>`, `<service.name>.<namespace>.svc`
and `<service.name>.<namespace>.svc.cluster.local`), and `duration` and `renewBefore`
are passed through. The chart never creates a CA or an issuer.

The Secret is mounted as a whole volume, so Auspex hot-reloads the renewed
certificate without a restart. Existing streams move to the new certificate
when they reach their max stream age.

The chart only covers the Auspex side. The operator configures TLS for the
ALS backend in their `EnvoyProxy` themselves, for example with a
`BackendTLSPolicy` on the Auspex Service that trusts the issuing CA. Client
certificates (mTLS) are not supported.

## Geo/ASN data

Auspex enriches client addresses from MaxMind City and ASN databases (MMDB).
Without them it runs without Geo/ASN. Set at most one of these; rendering
fails if more than one is set:

- `geoip.updater.enabled` adds a `geoipupdate` sidecar that downloads
  `geoip.updater.editions` (default `GeoLite2-City GeoLite2-ASN`) into a shared
  `emptyDir`. The MaxMind credentials come from the Secret
  `geoip.updater.existingSecret`, keys `accountID` and `licenseKey`, passed as
  `*_FILE`:

  ```sh
  kubectl create secret generic maxmind \
    --from-literal=accountID=<account id> \
    --from-literal=licenseKey=<license key>
  ```

  A new pod's first run starts immediately. The next run follows
  `geoip.updater.frequencyHours` (default 72) after a success and
  `geoip.updater.retryMinutes` (default 60) after a failure, each with up to
  10% random jitter so that pods started together don't update together. Both
  values must be at least 1.

  A failed run, whatever the cause, is logged and never ends the sidecar, and
  Auspex doesn't need the databases to be Ready: a pod without them serves and
  writes rows with type defaults in the Geo/ASN columns. `geoipupdate` output
  appears in the sidecar's logs.

  Each new database build costs one MaxMind download per pod at any interval up
  to 24h, so only a longer interval saves downloads. A change to
  `frequencyHours` or `retryMinutes` rolls the Deployment, and every new pod
  downloads the databases once.

- `geoip.volume` mounts any pod volume source holding the databases, for
  example `persistentVolumeClaim: {claimName: geoip}`.

- `geoip.s3.enabled` makes Auspex load the databases from an S3-compatible
  bucket that something else fills, so pods need no MaxMind access and a
  rollout costs no MaxMind downloads. It adds no sidecar and no volume: the
  databases are held in memory only. Set `geoip.s3.endpoint`, `region` and
  `bucket`; objects are addressed path-style, as `<endpoint>/<bucket>/<key>`.
  Read-only credentials come from the Secret `geoip.s3.existingSecret`, keys
  `accessKeyId` and `secretAccessKey` (`accessKeyIdKey` and
  `secretAccessKeyKey` change the names), passed as files and read for every
  request, so a rotated Secret takes effect without a restart:

  ```sh
  kubectl create secret generic geoip-bucket \
    --from-literal=accessKeyId=<access key id> \
    --from-literal=secretAccessKey=<secret access key>
  ```

  Auspex checks `geoip.s3.cityKey` and `asnKey` (defaults
  `GeoLite2-City.mmdb` and `GeoLite2-ASN.mmdb`; leave one empty to skip that
  database) every `geoip.s3.pollInterval` (default `1h`) with a conditional
  request, so an unchanged object isn't downloaded again. Each database is
  fetched on its own. A new version is loaded into memory, validated and then
  swapped in without a restart. Old and new are both held in memory during the
  swap, and the download's buffers add to that for a moment, so leave room in
  `resources.limits.memory` for about three times the size of the databases. A
  corrupt object keeps the last good database and is counted once in
  `auspex_geoip_reloads_total{result="failure"}`.

  Auspex never waits for the bucket. If it can't be reached, a running pod
  keeps its last good databases, a new pod serves and writes rows with type
  defaults in the Geo/ASN columns, and failed checks are retried within a
  minute and counted as `result="failure"`. Each request is bounded by
  `config.geoip.s3.request_timeout` (default `5m`). Pods need egress to the
  endpoint.

`geoip.cityFile` and `geoip.asnFile` name the database files in the volume
(defaults `GeoLite2-City.mmdb` and `GeoLite2-ASN.mmdb`, which match the
default editions). Leave one empty to skip that database. Auspex picks up
replaced files without a restart.

## NetworkPolicy

`networkPolicy.enabled` (default `false`) renders an ingress-only
NetworkPolicy for the Auspex pods. The ALS port accepts traffic only from
`networkPolicy.als.from`, a list of `NetworkPolicyPeer`s, typically the Envoy
proxy pods; rendering fails if it is empty. The admin port is reachable from
`networkPolicy.admin.from`, or from anywhere when that is empty (the default).

```yaml
networkPolicy:
  enabled: true
  als:
    from:
      - namespaceSelector:
          matchLabels:
            kubernetes.io/metadata.name: envoy-gateway-system
        podSelector:
          matchLabels:
            app.kubernetes.io/component: proxy
```

## Monitoring

Auspex serves its metrics on the `admin` port at `/metrics`. All options are
off by default:

- `metrics.podMonitor.enabled` renders a prometheus-operator `PodMonitor` for
  that port. `labels`, `interval` and `scrapeTimeout` are optional.
- `metrics.scrapeAnnotations.enabled` adds `prometheus.io/scrape`, `/port` and
  `/path` annotations to the pod, for scrapers that discover by annotation.
- `metrics.prometheusRule.enabled` renders a `PrometheusRule` with the alerts
  below. `labels` go on the `PrometheusRule` object (e.g. to match a
  `ruleSelector`) and `alertLabels` on every alert.

The alerts evaluate per scraped series and use only Auspex's own labels
(`reason`, `resource`, `database`), so they carry whatever target labels the
scraper adds, such as `cluster` or `pod`, and thresholds apply per pod. Each
alert under `metrics.prometheusRule.rules` has `enabled` and `severity`:

| Alert | Fires when | Thresholds (default) |
|---|---|---|
| `AuspexEntriesDropped` | Entries are dropped for a reason other than `sink_rejected` | `entriesDropped.perSecond` (`1`), `for` (`10m`) |
| `AuspexSinkRejected` | ClickHouse rejected a batch (e.g. schema mismatch) | none, any rejection |
| `AuspexNoRecentInsert` | Entries arrive but no insert succeeded | `noRecentInsert.seconds` (`300`) |
| `AuspexQueueNearlyFull` | Queue depth over capacity | `queueNearlyFull.ratio` (`0.8`), `for` (`5m`) |
| `AuspexKubernetesInformerNotSynced` | An informer has not synced | `kubernetesInformerNotSynced.for` (`10m`) |
| `AuspexGeoIPDatabaseStale` | A configured MMDB is not loaded or too old; only with Geo/ASN data set up | `geoipDatabaseStale.maxAgeDays` (`14`), `for` (`30m`) |

## Sizing

Auspex buffers entries in a queue sized by entry count before inserting them.
As a rule of thumb, set the memory limit to about

    2 KiB × queue size + 256 MiB

The chart sets `GOMEMLIMIT` to 90% of the memory limit, so the Go runtime
collects garbage harder before the container reaches the limit. It computes
the value when rendering, from `resources.limits.memory`; without a memory
limit `GOMEMLIMIT` stays unset.

## Permissions

With `rbac.create`, the chart binds a ClusterRole with read-only
`get`/`list`/`watch` on `pods`, `nodes`, `namespaces`, `apps/replicasets` and
`batch/jobs`, which Kubernetes Enrichment watches.

The pod runs as a non-root user with a read-only root filesystem, all
capabilities dropped and the `RuntimeDefault` seccomp profile.
