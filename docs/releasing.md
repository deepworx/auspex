# Releasing

Releases are cut by [Release Please](https://github.com/googleapis/release-please) (`.github/workflows/release-please.yml`).

1. Every push to `main` updates an open release PR. It proposes the next version from the conventional commits since the last release (`feat` bumps the minor version, `fix` the patch version, while below 1.0.0 a breaking change bumps the minor version), adds an entry to `CHANGELOG.md` and sets `version` and `appVersion` in `charts/auspex/Chart.yaml` to that version.
2. Merging the release PR tags `vX.Y.Z` and creates the GitHub release. The same workflow run then publishes:
   - the image `ghcr.io/deepworx/auspex:X.Y.Z` (linux/amd64 and linux/arm64), signed, with signed provenance and SBOMs (see [Signing](#signing)),
   - the chart `oci://ghcr.io/deepworx/charts/auspex`, version `X.Y.Z`, signed, with signed provenance, whose default image is the image above, pinned by digest (see [Pinned image](#pinned-image)),
   - the SBOMs as assets of the GitHub release.

The tag is pushed with `GITHUB_TOKEN`, which does not trigger other workflows, so publishing has to happen in that same run. A failed publish job can be re-run from the Actions tab.

## Signing

The publish jobs sign with [cosign](https://docs.sigstore.dev/cosign/) keyless: each job exchanges its GitHub OIDC token for a short-lived Fulcio certificate and records the signature in the public Rekor log. There are no keys to manage. The certificate names the workflow file and the ref the run was triggered on:

- identity: `https://github.com/deepworx/auspex/.github/workflows/release-please.yml@refs/heads/main`
- issuer: `https://token.actions.githubusercontent.com`

Renaming the workflow file or releasing from another branch changes the identity, and the verify commands in the [README](../README.md#verifying-releases) stop matching. `internal/release` tests that the workflow and both documents agree. Rekor is public, so every release publishes the repository name and the workflow path.

All signing and verification addresses artifacts by digest, never by tag. In order:

1. **image** builds and pushes the multi-platform image, keeping BuildKit's own (unsigned) SBOM and provenance in the index. It then signs the index digest, attests SLSA v1 provenance (`slsaprovenance1`) to it, generates an SPDX and a CycloneDX SBOM per platform image with syft, and attests each to its platform digest (`spdxjson`, `cyclonedx`). Last, it runs `cosign verify` and `cosign verify-attestation` against the identity above for every signature and attestation it created; any mismatch fails the job.
2. **chart** starts only after **image** has succeeded, so a published chart never points at an unsigned image. It writes the image digest into the chart, packages and pushes it, takes the OCI digest from `helm push`, signs it, attests provenance and verifies both the same way. The chart is pushed before it can be signed: if signing fails, that chart version is published unsigned and the job fails.
3. **sboms** extracts the SBOMs from the verified attestations and uploads them to the GitHub release as `auspex-<version>-linux-<arch>.{spdx,cdx}.json`. It is the only publish job with `contents: write`.

The provenance predicate is written by `.github/scripts/slsa-provenance.sh`: the builder id is the signing identity, the source is the release tag and its commit, and the invocation id links to the workflow run. The image index is signed but its platform manifests are not: tags and the chart's default image resolve to the index, which is what admission policies check.

Re-running a publish job signs and attests again. That is harmless: verification accepts any valid signature or attestation from the identity.

## Pinned image

The image digest doesn't exist until the image is built, after the tag, so it can't be committed. The **chart** job writes it into `image.digest` in `charts/auspex/values.yaml` before `helm package`, using `.github/scripts/pin-chart-image.sh`, and fails if it can't.

The packaged chart therefore differs from the tag's `values.yaml`: `image.digest` is empty in Git and in a chart installed from a checkout, and set in the published chart. To read the published value, run `helm show values oci://ghcr.io/deepworx/charts/auspex --version X.Y.Z`. The chart's signature covers the packaged chart, digest included. Its provenance names the tag and its commit as the source, which don't contain the digest: that comes from the **image** job of the same run.

## Minimum schema version

Release Please can't know the minimum schema version, so it is kept by hand:

- A change that adds a `schema/` file lists it under `### Schema` in the `## Unreleased` section of `CHANGELOG.md` and raises `Minimum schema version` there.
- Right before merging a release PR, edit `CHANGELOG.md` on the release branch: move the `Minimum schema version: N` line and the `### Schema` list from `## Unreleased` into the new entry, directly below its heading. Leave `## Unreleased` with `Minimum schema version: N` and `### Schema` / `- None.`. Add the same lines to the release notes in the PR description, since the GitHub release is created from it.

Release Please rewrites the release PR on every push to `main` and drops manual edits, so edit it last.

The first release PR finds no earlier entry in `CHANGELOG.md`, so it puts the new entry at the top and demotes the old content, including the `# Changelog` heading, below it. Restore the layout when making the edit above: `# Changelog` and its introduction first, then `## Unreleased`, then the new entry. Later releases insert their entry below `## Unreleased`, above the previous release.
