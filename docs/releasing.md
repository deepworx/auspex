# Releasing

Releases are cut by [Release Please](https://github.com/googleapis/release-please) (`.github/workflows/release-please.yml`).

1. Every push to `main` updates an open release PR. It proposes the next version from the conventional commits since the last release (`feat` bumps the minor version, `fix` the patch version, while below 1.0.0 a breaking change bumps the minor version), adds an entry to `CHANGELOG.md` and sets `version` and `appVersion` in `charts/auspex/Chart.yaml` to that version.
2. Merging the release PR tags `vX.Y.Z` and creates the GitHub release. The same workflow run then publishes:
   - the image `ghcr.io/deepworx/auspex:X.Y.Z` (linux/amd64 and linux/arm64, with provenance and SBOM),
   - the chart `oci://ghcr.io/deepworx/charts/auspex`, version `X.Y.Z`, whose default image is the image above.

The tag is pushed with `GITHUB_TOKEN`, which does not trigger other workflows, so publishing has to happen in that same run. A failed publish job can be re-run from the Actions tab.

## Minimum schema version

Release Please can't know the minimum schema version, so it is kept by hand:

- A change that adds a `schema/` file lists it under `### Schema` in the `## Unreleased` section of `CHANGELOG.md` and raises `Minimum schema version` there.
- Right before merging a release PR, edit `CHANGELOG.md` on the release branch: move the `Minimum schema version: N` line and the `### Schema` list from `## Unreleased` into the new entry, directly below its heading. Leave `## Unreleased` with `Minimum schema version: N` and `### Schema` / `- None.`. Add the same lines to the release notes in the PR description, since the GitHub release is created from it.

Release Please rewrites the release PR on every push to `main` and drops manual edits, so edit it last.

The first release PR finds no earlier entry in `CHANGELOG.md`, so it puts the new entry at the top and demotes the old content, including the `# Changelog` heading, below it. Restore the layout when making the edit above: `# Changelog` and its introduction first, then `## Unreleased`, then the new entry. Later releases insert their entry below `## Unreleased`, above the previous release.
