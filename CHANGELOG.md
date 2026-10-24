# Changelog

Every release has an entry, newest first. Each entry states the **minimum schema version**: the highest `schema/` file number that must be applied before rolling out that release. Roll out by applying the schema first, then the writers (see [docs/warehouse.md](docs/warehouse.md#upgrading)).

Template for a release:

```markdown
## vX.Y.Z (YYYY-MM-DD)

Minimum schema version: N

### Schema
- `00000N_<description>.up.sql`: what it adds. "None" when the release ships no new file.

### Changes
- ...
```

## Unreleased

Minimum schema version: 1

### Schema
- `000001_create_access_logs.up.sql`: creates `access_logs_local` and `access_logs`.
