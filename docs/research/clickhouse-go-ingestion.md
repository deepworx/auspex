# How should Auspex insert 10–100k rows/s into a sharded ClickHouse?

Research for [DWX-357](https://linear.app/deepworx/issue/DWX-357). Date: 2026-10-24.

Question: how should a Go service write 10–100k Enriched Access Logs per second into ClickHouse 26.9 (cluster `observability-warehouse`, 3 shards × 3 replicas, 3-node Keeper, official `clickhouse-operator` v0.0.8) with best-effort delivery? Up to 3 Auspex deployments (one per Kubernetes cluster), each with several replicas, write to it.

Server defaults below were read from the `v26.9.9.28-stable` source, not from the docs, because the two disagree in places (noted inline). Client facts come from `clickhouse-go` `main` (latest tag v2.49.0, 2026-10-08) [5].

## 1. Insert mechanism

### What ClickHouse wants

- Batch "at least 1,000 rows, and ideally between 10,000–100,000 rows", and keep it to "around one insert query per second". Async inserts allow a higher query rate [1].
- Every insert creates at least one part per partition. When a partition reaches `parts_to_delay_insert` = **1000** active parts, inserts are slowed down. At `parts_to_throw_insert` = **3000** they fail with `Too many parts (N). Merges are processing significantly slower than inserts`. `max_parts_in_total` = 100000 [3].
- Rows per insert block: `max_insert_block_size` = `min_insert_block_size_rows` = 1,048,449 rows, and `min_insert_block_size_bytes` is 256× that [3]. A 100k-row batch becomes a single block.

### Async inserts are on by default in 26.x

In 26.9, `async_insert` = **true** and `wait_for_async_insert` = **true** by default [3]. A buffer is flushed when the first of these is reached:

| Setting | 26.9 default |
|---|---|
| `async_insert_max_data_size` | 10 MiB (10485760). The docs page says 100 MiB, but that is the Cloud default [2][3] |
| `async_insert_busy_timeout_max_ms` / `_min_ms` | 200 / 50 ms, adaptive (`async_insert_use_adaptive_busy_timeout` = true) [3] |
| `async_insert_max_query_number` | 450 [3] |

- If one insert carries more than `async_insert_max_data_size`, the server skips the queue and runs it synchronously ("executed synchronously because it has too much data"). This applies to native TCP and HTTP alike [4].
- With `wait_for_async_insert=1`, the client gets its ack only after the flush. Flush errors come back to the client, and the client gets backpressure. With `wait_for_async_insert=0` (fire-and-forget), errors show up only in server logs and `system.asynchronous_inserts`, data can be lost, and clients can overload the server. The docs strongly recommend `async_insert=1, wait_for_async_insert=1` [2].
- Buffers are kept per node and per (query shape, settings) [2]. The queue coalesces small inserts from the many Auspex replicas into fewer parts on the server side.

Consequence: client-side batching and async inserts work together. Auspex replicas send batches of 10k–100k rows, and the server coalesces them further if they are small. That matters here because 3 deployments × N replicas each produce their own batches.

### clickhouse-go v2: native vs HTTP

- Use the native `clickhouse.Open` API, not `database/sql`. The README's write benchmark: 368 ms (native API) vs 605 ms (`database/sql`) [5]. The ClickHouse docs recommend the lower-level `ch-go` only for "millions of inserts per second" [6], which is far above 100k rows/s.
- The batch API is `PrepareBatch` → `Append`/`AppendStruct` → `Send`. `Flush()` streams the buffered block and keeps the batch open on native, and is a no-op on HTTP. After `Send()` a batch can't be reused [5][7].
- `clickhouse.WithAsync(wait bool)` as a context option sets the async insert settings for `Exec` and also for `PrepareBatch` (`applyBatchAsyncInsertSettings`) [7]. Because the 26.9 server default is already async with wait, setting it explicitly mainly documents intent.
- Both protocols send data in ClickHouse's Native binary format, so "HTTP adds no serialization overhead" [6]. Compression: LZ4, LZ4HC or ZSTD on native. LZ4 or ZSTD block compression, or gzip/deflate/br, on HTTP. Compression is off unless you configure it [5].
- The practical difference is how load is spread. Native connections are long-lived pooled TCP connections. HTTP requests can be balanced per request by an L7 proxy. See section 3.

## 2. `Distributed` table vs direct inserts into local shards

| | Insert into `Distributed` | Client-side sharding into local `ReplicatedMergeTree` |
|---|---|---|
| Docs verdict | Convenient. Needs a sharding key when there is more than one shard [8] | "most flexible" and "most efficient", since shards are written independently [8] |
| Write path | Initiator writes the block to local disk, then sends it to the shards in the background (default `distributed_foreground_insert` = false) [3][8] | One hop. Replication goes through Keeper |
| Durability | Rows already acked can be lost if the initiator dies before the background send [8]. With `distributed_foreground_insert=1`, the insert succeeds only after every shard (one replica each with `internal_replication`) has the data. ClickHouse Cloud uses 1 by default [3] | Ack means the row is in a part on one replica of the shard |
| Batch size per shard | Each batch is split across 3 shards, so each part is about 1/3 of the batch. Background sends can be merged with `distributed_background_insert_batch=1` (default false) [3][8] | Auspex must buffer per shard, so per-shard batches are smaller or take longer to fill |
| Topology coupling | None in the client. Adding shards only changes the cluster config [11] | Auspex has to know the shard → hosts mapping and change when shards are added |
| Reachability | One endpoint (any node) | Needs per-shard addresses, i.e. pod DNS names (see section 3) |

The operator generates one `remote_servers` cluster named **`default`** containing all nodes, with `internal_replication: true` on every shard [12]. That is the right setting for a `Distributed` table over `ReplicatedMergeTree` [8]. The `Replicated` database engine also registers a cluster named after the database, but its `internal_replication` defaults to **false** [13]. A `Distributed` table pointed at that cluster would write every row to all 3 replicas on top of replication, so point `Distributed` at `default` (or `{cluster}`).

At 100k rows/s × a few hundred bytes, the extra hop through the initiator costs little. The coupling and reachability costs of client-side sharding are larger, especially across Kubernetes clusters.

## 3. Connections, retries, deduplication

### Connections (operator v0.0.8)

- Clients connect through the headless Service `<name>-clickhouse-headless`, which lists all ClickHouse pods. Ports: 9000 native, 8123 HTTP, and 9440/8443 with TLS [11]. A pod joins that Service only after the `clickhouse.com/ReplicaInitialized` readiness gate passes [11].
- Per-pod DNS name: `<name>-clickhouse-<shard>-<replica>-0.<name>-clickhouse-headless.<ns>.svc.cluster.local` [14]. The per-replica `-internal-<shard>-<idx>` Services also publish unready pods and are meant for internal traffic, not clients [11].
- The operator docs describe **no LoadBalancer or external Service** [11]. Auspex deployments in other Kubernetes clusters need a Service, LB or ingress that you create yourself. With direct shard writes they would need one per pod or per shard, which is another argument for `Distributed`.
- clickhouse-go: `Addr []string` with `ConnOpenStrategy` `in_order` (default), `round_robin` or `random`. The strategy applies only when **dialing a new connection** (`DefaultDialStrategy`) [7]. Pool defaults: `MaxIdleConns` 5, `MaxOpenConns` = idle + 5, `ConnMaxLifetime` 1 h, `DialTimeout` 30 s, `ReadTimeout` 300 s [7]. With one headless Service name, kube DNS returns all pod IPs. Listing the pod hostnames with `round_robin`, or a shorter `ConnMaxLifetime` such as 5–10 min, spreads the long-lived native connections more evenly.

### Retries

- clickhouse-go has **no built-in insert retry**. If `Flush`/`Send` fails with EPIPE or ECONNRESET, the connection is released (code comment: "broken pipe/conn reset aren't generally recoverable on retry") [7]. To retry, Auspex keeps the rows, opens a new batch and appends them again.
- Without server feedback there is no safe retry. With `wait_for_async_insert=0` or background `Distributed` sends, an ack does not mean the data was written [2][8].

### Deduplication (26.9)

- `deduplicate_insert` = `enable` by default (since 26.2). It covers sync and async inserts and replaces `insert_deduplicate` / `async_insert_deduplicate`. Setting `insert_deduplicate=0` alone no longer turns it off [3][9].
- ReplicatedMergeTree keeps block hashes in Keeper. 26.9 defaults: `replicated_deduplication_window` = **10000** blocks, `replicated_deduplication_window_seconds` = **3600** [3]. The `insert_deduplication_token` description still says "100 most recent inserts", which is out of date.
- Without a token, the hash covers the whole inserted block. A retry is deduplicated only if it sends the same rows split into the same blocks [3][9]. With `insert_deduplication_token`, the token alone decides and is tracked per partition [3]. In async mode, deduplication is per user query, not per flushed batch [9].
- Through `Distributed`, a non-deterministic sharding key (`rand()`) splits a retried batch differently, so content-hash deduplication can't match. Use a deterministic key, for example `cityHash64(<request id or other row-unique fields>)`. The sources don't say whether `insert_deduplication_token` survives the `Distributed` fan-out combined with async coalescing. **Check this in an integration test** before relying on it.

Practical recipe for best-effort delivery: give every batch an ID and send it as `insert_deduplication_token` via `clickhouse.WithSettings`. Retry the identical batch with bounded backoff (1–3 attempts, total well under 1 h). After that, drop it and count it in a metric. Duplicates are rare and acceptable. Lost batches are visible in the metric.

## 4. Schema migrations with `ON CLUSTER`

- **Operator:** with `spec.settings.enableDatabaseSync` (default true), the operator syncs `Replicated` databases and integration engines to new replicas and drops replica registrations on scale-down. It doesn't sync non-replicated databases or move data. It converts `default` to `Replicated` [11][15]. The docs recommend: "Always use the Replicated database engine", created via `CREATE DATABASE db ON CLUSTER 'default' ENGINE = Replicated` [15].
- **Replicated database:** DDL runs on the initiator first and then on every other replica, across all shards. `ON CLUSTER` is not needed for table DDL inside the database. It is needed only for `CREATE DATABASE` when the path contains `{uuid}` [13]. `ignore_on_cluster_for_replicated_database` (default false) makes the server drop stray `ON CLUSTER` clauses [3]. Table engines are written without arguments (`ReplicatedMergeTree()`), because explicit Keeper paths are rejected by default (`database_replicated_allow_replicated_engine_arguments` = 0) [3][13]. Set `distributed_ddl_output_mode = null_status_on_timeout` for these databases [13]. Its default is `throw` [3].
- **Tools:**
  - **golang-migrate** (clickhouse driver): `x-cluster-name` only replicates its own `schema_migrations` table, and cluster mode is "not officially supported or tested". `x-multi-statement` splits on `;` and does not run in a transaction [16].
  - **goose**: its ClickHouse version table is a plain `MergeTree` without `ON CLUSTER` [17]. Created inside a Replicated database, the table definition reaches every node but its rows don't replicate. Workable only if migrations always run against one fixed node.
  - **Atlas**: ClickHouse support is Pro/Trial only [18].
- The operator provides no schema-migration tool itself. The simplest fit is to put all Auspex tables in one `Replicated` database and apply plain DDL (no `ON CLUSTER`) with golang-migrate, using `x-migrations-table-engine=ReplicatedMergeTree` so the version table is shared. Version tracking can also be kept in a table inside the Replicated database.

## 5. Compression and storage sizing

- ClickHouse's nginx access-log study (66.7 M rows, 20 GB raw): 9.0 B/row with raw lines in one `String` column (35×). With LowCardinality and codecs: **3.4 B/row** (93×). Sorted by low-cardinality columns: 1.8 B/row (178×). Time-first key `toStartOfDay(time), …`: **6.0 B/row** (53×) [10]. Per column with typed storage: `IPv4` about 0.17 B/row, `LowCardinality(String)` user agent about 0.01 B/row, the high-cardinality `request_path` with `ZSTD(6)` about 2 B/row [10]. The article contradicts itself in places, so use the summary table [10].
- Guidance: `ZSTD(1)` is the default recommendation for logs. Higher levels rarely pay off. `Delta` + `ZSTD` for timestamps. Avoid `Nullable`. Use 4–5 ordering-key columns in ascending order of cardinality. Partition by day [19][20].
- Extrapolation for Auspex (estimate, not measured): an Enriched Access Log has about 4–6× as many columns as the nginx table, but most of them (geo, ASN, namespace, workload, method, status) are LowCardinality or numeric. The expensive columns are path, user agent, request ID and IPv6 addresses. **~15–40 B/row compressed** is a plausible planning range. At 100k rows/s that is 8.64 G rows/day ≈ **130–350 GB/day per replica**, ×3 replicas for disk. Validate with the `system.columns` compression query on real data [19].

## Recommendation

1. **Client:** `clickhouse-go` v2 native API (`clickhouse.Open`), LZ4 compression, one `PrepareBatch` per flush. Flush at **50k rows or 1 s**, whichever comes first, per Auspex replica. Keep the server defaults `async_insert=1, wait_for_async_insert=1` (explicitly via `WithAsync(true)`) so small batches from many replicas are coalesced server-side and errors still reach the client.
2. **Target:** insert into a **`Distributed` table on cluster `default`** with a **deterministic sharding key** (hash of a row-unique field) over `ReplicatedMergeTree` tables. Set **`distributed_foreground_insert=1`** so an ack means the data is on every shard (the Cloud default), and so retries and deduplication behave. Don't use client-side sharding: the operator exposes only in-cluster pod DNS, and Auspex runs in 3 clusters.
3. **Connectivity:** one Service/LB per ClickHouse cluster for remote Auspex deployments, created by us. `ConnOpenStrategy=round_robin` over the endpoints and `ConnMaxLifetime` around 10 min to rebalance.
4. **Retries:** a per-batch `insert_deduplication_token`, 1–3 bounded retries of the identical batch, then drop and count it. Verify in an integration test that the token is honored through `Distributed`.
5. **Schema:** one `Replicated` database, DDL without `ON CLUSTER`, applied by golang-migrate (version table on `ReplicatedMergeTree`). Let the operator's `enableDatabaseSync` handle new replicas.
6. **Guardrails:** daily partitions, alert on `system.parts` active parts per partition well below 1000, and alert on `system.asynchronous_inserts` / `system.distribution_queue` backlog.

## Sources

1. ClickHouse docs, Bulk inserts: https://clickhouse.com/docs/optimize/bulk-inserts
2. ClickHouse docs, Asynchronous inserts: https://clickhouse.com/docs/optimize/asynchronous-inserts
3. ClickHouse source v26.9.9.28-stable, `src/Core/Settings.cpp`, `src/Storages/MergeTree/MergeTreeSettings.cpp`, `src/Core/Defines.h`: https://github.com/ClickHouse/ClickHouse/tree/v26.9.9.28-stable/src
4. ClickHouse source v26.9.9.28-stable, `src/Interpreters/executeQuery.cpp`, `src/Server/TCPHandler.cpp` (`TOO_MUCH_DATA` fallback): https://github.com/ClickHouse/ClickHouse/blob/v26.9.9.28-stable/src/Server/TCPHandler.cpp
5. clickhouse-go README and CHANGELOG: https://github.com/ClickHouse/clickhouse-go
6. ClickHouse docs, Go client: https://clickhouse.com/docs/integrations/go
7. clickhouse-go source: `context.go` (`WithAsync`, `applyBatchAsyncInsertSettings`), `clickhouse.go` (`DefaultDialStrategy`), `clickhouse_options.go` (pool defaults), `conn_batch.go`, `lib/driver/driver.go`: https://github.com/ClickHouse/clickhouse-go/tree/main
8. ClickHouse docs, Distributed table engine: https://clickhouse.com/docs/engines/table-engines/special/distributed
9. ClickHouse docs, Deduplicating inserts on retries: https://clickhouse.com/docs/guides/developer/deduplicating-inserts-on-retries
10. ClickHouse blog, Compressing nginx logs 170x with column storage: https://clickhouse.com/blog/log-compression-170x
11. clickhouse-operator v0.0.8 docs, `docs/guides/configuration.mdx`, `docs/guides/scaling.mdx`: https://github.com/ClickHouse/clickhouse-operator/tree/v0.0.8/docs/guides
12. clickhouse-operator v0.0.8, `internal/controller/clickhouse/templates/cluster.yaml.tmpl`: https://github.com/ClickHouse/clickhouse-operator/blob/v0.0.8/internal/controller/clickhouse/templates/cluster.yaml.tmpl
13. ClickHouse docs, Replicated database engine: https://clickhouse.com/docs/engines/database-engines/replicated
14. clickhouse-operator v0.0.8, `api/v1alpha1/clickhousecluster_types.go`, `api/v1alpha1/common.go` (hostname format): https://github.com/ClickHouse/clickhouse-operator/tree/v0.0.8/api/v1alpha1
15. clickhouse-operator v0.0.8 docs, `docs/guides/introduction.mdx` (Schema Replication): https://github.com/ClickHouse/clickhouse-operator/blob/v0.0.8/docs/guides/introduction.mdx
16. golang-migrate ClickHouse driver README: https://github.com/golang-migrate/migrate/blob/master/database/clickhouse/README.md
17. goose ClickHouse dialect: https://github.com/pressly/goose/blob/main/internal/dialects/clickhouse.go
18. Atlas ClickHouse guide: https://atlasgo.io/guides/clickhouse
19. ClickHouse docs, Compression in ClickHouse: https://clickhouse.com/docs/data-compression/compression-in-clickhouse
20. ClickHouse docs, Designing a schema for observability: https://clickhouse.com/docs/use-cases/observability/schema-design
