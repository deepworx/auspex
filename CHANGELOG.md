# Changelog

Every release has an entry, newest first. Release Please writes the entries from conventional commits. Each entry also states the **minimum schema version**: the highest `schema/` file number that must be applied before rolling out that release. Roll out by applying the schema first, then the writers (see [docs/warehouse.md](docs/warehouse.md#upgrading)). [docs/releasing.md](docs/releasing.md) describes how the minimum schema version gets into each entry.

## Unreleased

Minimum schema version: 1

### Schema
- `000001_create_access_logs.up.sql`: creates `access_logs_local` and `access_logs`.
