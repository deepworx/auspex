# Warehouse operator guide

Auspex ships its ClickHouse schema as plain SQL files and never runs DDL itself. There is no migrate subcommand, no Helm hook and no schema check at startup. Applying the schema, choosing a storage policy and changing retention are up to whoever runs the warehouse (see DWX-367).

## What ships

`schema/` holds versioned, forward-only migrations named the way [golang-migrate](https://github.com/golang-migrate/migrate) expects (`NNNNNN_<description>.up.sql`). There are no down files. The version of a file is its number, so `000001_create_access_logs.up.sql` is schema version 1.

The files assume:

- a database `auspex` with the `Replicated` engine, created by you and **not** part of the files
- a cluster `default`, which the `Distributed` table `auspex.access_logs` uses to reach the shards

Version 1 creates `auspex.access_logs_local` (`ReplicatedMergeTree`, the data) and `auspex.access_logs` (`Distributed`, the table Auspex writes to by default and analysts query).

If your database or cluster has a different name, replace `auspex.` and the first two `Distributed` arguments in your copy of the files before applying them.

### Another table name

Auspex inserts into `<clickhouse.database>.<clickhouse.table>`, by default `auspex.access_logs`. Set `clickhouse.table` to write somewhere else, e.g. to keep a test deployment apart from production in the same database. Auspex never creates the table, so apply a copy of the schema files with every `access_logs` replaced by your name. With `access_logs_test` that renames:

- the `Distributed` table to `access_logs_test` (the value of `clickhouse.table`)
- the local table to `access_logs_test_local`
- the third `Distributed` argument to `'access_logs_test_local'`

Apply later schema files to those tables the same way. The storage policy, retention and grant statements below then name your tables instead of `access_logs` and `access_logs_local`.

golang-migrate records the applied version in one `schema_migrations` table per database. If the renamed copy lives in the same database as another copy, give it its own version table, e.g. `x-migrations-table=access_logs_test_schema_migrations`, or golang-migrate treats it as already applied.

## Applying the schema

Create the database once, on every node:

```sql
CREATE DATABASE auspex ON CLUSTER 'default'
ENGINE = Replicated('/clickhouse/databases/auspex', '{shard}', '{replica}');
```

Statements on tables inside a `Replicated` database replicate on their own, so the schema files carry no `ON CLUSTER` and you shouldn't add one.

### With golang-migrate

Point golang-migrate at `schema/` and at the `auspex` database over the native protocol:

```sh
migrate \
  -source file://schema \
  -database 'clickhouse://warehouse.example.com:9440?secure=true&username=migrator&password=...&database=auspex&x-multi-statement=true&x-migrations-table-engine=ReplicatedMergeTree' \
  up
```

- `x-multi-statement=true` is required because a file may hold several statements.
- `x-migrations-table-engine=ReplicatedMergeTree` keeps the applied version on every replica of a shard. A `Replicated` database replicates DDL, not rows: with the default `TinyLog` or with `MergeTree`, `schema_migrations` exists on every replica, but its rows stay on the replica that wrote them, so a run against another replica sees nothing applied. Rows don't cross shards either, so on a cluster with several shards, always point golang-migrate at the same shard.
- Don't set `x-cluster-name`. It adds `ON CLUSTER`, which a `Replicated` database doesn't need.

The migrating user needs DDL rights on `auspex`. It's your user, not Auspex's.

### By hand

Run each file not yet applied, in version order, against one node:

```sh
clickhouse-client --host warehouse.example.com --secure --multiquery \
  < schema/000001_create_access_logs.up.sql
```

Record which version you applied (for example in your infra repo), since release notes refer to schema versions.

## Storage policy and settings

The files set no storage policy and no database settings. Add them in your copy before applying a file:

- **Storage policy**: append it to the `SETTINGS` line of the `CREATE TABLE auspex.access_logs_local` statement, e.g. `SETTINGS ttl_only_drop_parts = 1, storage_policy = 'encrypted'`. Set it at creation: `ALTER TABLE … MODIFY SETTING storage_policy` only accepts a policy that contains all disks of the current one.
- **Database settings**: add a `SETTINGS` clause to your `CREATE DATABASE` statement.

Keep `ttl_only_drop_parts = 1`. Partitions are daily, so expired data is dropped as whole parts instead of being rewritten.

## Changing retention

Version 1 keeps 14 days (`TTL toDate(timestamp) + INTERVAL 14 DAY`). Auspex has no retention config key. To change retention, alter the local table. This changes it to 30 days:

<!-- recipe: ttl -->
```sql
ALTER TABLE auspex.access_logs_local
    MODIFY TTL toDate(timestamp) + INTERVAL 30 DAY;
```

Run it once, without `ON CLUSTER`; the `Replicated` database applies it on every replica. The `Distributed` table holds no data and needs no change.

By default ClickHouse then recalculates TTL for existing parts (`materialize_ttl_after_modify = 1`), which runs as a mutation. Shortening retention drops the parts that are now expired. To apply the new TTL only to new parts, append `SETTINGS materialize_ttl_after_modify = 0` to the statement.

## The Auspex user

Auspex only inserts into `auspex.access_logs` (or the table set in `clickhouse.table`). Give each Auspex deployment its own user with nothing but `INSERT`:

<!-- recipe: grants -->
```sql
CREATE USER auspex_writer IDENTIFIED WITH sha256_password BY '<password>';
GRANT INSERT ON auspex.access_logs TO auspex_writer;
GRANT INSERT ON auspex.access_logs_local TO auspex_writer;
```

The grant on `access_logs_local` is only needed when the cluster uses an inter-server `<secret>`: then the shards run the insert as the initial user. With `<user>`/`<password>` in `remote_servers` the grant on `access_logs` is enough. Add `ON CLUSTER 'default'` to the statements unless your access entities are stored replicated.

Auspex looks up the table's columns (`DESCRIBE TABLE`) before its first batch and again after a rejected one. ClickHouse allows that implicitly to any user with a privilege on the table, so no `SELECT` or `SHOW COLUMNS` grant is needed.

Auspex reads the password from the file at `clickhouse.password_file` and connects with `clickhouse.username`. It re-reads the file for every request, so a rotated password takes effect on the next insert without a restart. Rotate it in ClickHouse and in the file at about the same time: a batch sent with a stale password fails authentication and is retried like an unreachable warehouse, so a short gap costs only retries; a batch still failing after `clickhouse.retries` is dropped as `sink_unavailable`.

## Compatibility rules

- **Forward-only**: there are no down migrations. Undo a change with a new migration.
- **Additive only**: a migration adds columns (with defaults), indexes or settings. It doesn't change existing columns.
- **Released files are never edited**: a fix is a new file with the next number.
- **Removing or renaming a column takes two releases**: the first stops writing the column, the second (with a new schema version) drops or renames it once no writer older than the first release remains.
- **A newer schema is safe for older writers**: Auspex lists its columns explicitly in every `INSERT`, and new columns have defaults. So you can apply a schema before rolling out the Auspex version that needs it.
- **A too-old schema shows up as rejected inserts**: if Auspex writes a column the table doesn't have, ClickHouse rejects the batch. Auspex drops it with reason `sink_rejected` and logs the error. Readiness doesn't depend on the schema version.

## Upgrading

Each release states its **minimum schema version** in [`CHANGELOG.md`](../CHANGELOG.md). Roll out in this order:

1. Apply every schema file up to the minimum schema version of the new release, in every warehouse Auspex writes to.
2. Roll out the new Auspex version.
