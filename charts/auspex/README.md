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

Then install the chart:

```sh
helm install auspex ./charts/auspex \
  --set config.cluster=my-cluster \
  --set config.clickhouse.url=https://clickhouse.example.com:8443 \
  --set clickhouse.existingSecret=auspex-clickhouse \
  --set image.repository=<registry>/auspex
```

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

A change to `config` rolls the Deployment through the `checksum/config` pod
annotation. Rendering fails without `config.cluster` or
`clickhouse.existingSecret`.

| Value | Default | Description |
|---|---|---|
| `clickhouse.existingSecret` | `""` | Secret with the ClickHouse credentials (required) |
| `clickhouse.usernameKey` / `passwordKey` | `username` / `password` | Keys in that Secret |
| `clickhouse.ca.existingSecret` / `existingConfigMap` | `""` | Optional CA bundle; system roots otherwise |
| `clickhouse.ca.key` | `ca.crt` | Key of the CA bundle |
| `image.repository` | `registry.example.com/auspex` | Placeholder; set it per install |
| `image.tag` | chart `appVersion` | |
| `autoscaling.enabled` | `true` | HPA on CPU; `replicaCount` applies when disabled |
| `autoscaling.minReplicas` / `maxReplicas` | `2` / `10` | |
| `autoscaling.targetCPUUtilizationPercentage` | `70` | |
| `replicaCount` | `2` | Fixed replicas without autoscaling |
| `podDisruptionBudget.maxUnavailable` | `1` | |
| `resources` | requests `500m`/`512Mi`, limit `1Gi` memory | No CPU limit |
| `preStopSleepSeconds` | `5` | Delay before SIGTERM so Envoy stops sending |
| `terminationGracePeriodSeconds` | `30` | |
| `serviceAccount.create` / `rbac.create` | `true` | |
| `nodeSelector`, `tolerations`, `affinity`, `topologySpreadConstraints`, `priorityClassName`, `imagePullSecrets`, `podAnnotations`, `podLabels` | empty | Passed through to the pod |

## Sizing

Auspex buffers entries in a queue sized by entry count before inserting them.
As a rule of thumb, set the memory limit to about

    2 KiB × queue size + 256 MiB

The chart sets `GOMEMLIMIT` to 90% of the memory limit, so the Go runtime
collects garbage harder before the container reaches the limit.

## Permissions

With `rbac.create`, the chart binds a ClusterRole with read-only
`get`/`list`/`watch` on `pods`, `nodes`, `namespaces`, `apps/replicasets` and
`batch/jobs`, which Kubernetes Enrichment watches.

The pod runs as a non-root user with a read-only root filesystem, all
capabilities dropped and the `RuntimeDefault` seccomp profile.
