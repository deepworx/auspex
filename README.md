# Auspex

Auspex receives access logs from Envoy and Envoy Gateway over the Access Log Service (ALS) gRPC protocol, enriches them with GeoIP/ASN and Kubernetes metadata, and writes them to ClickHouse for security analytics.

Auspex is early software: deep worx runs it in production, but configuration and schema can still change between minor releases until 1.0.

## Install

Each release publishes the image `ghcr.io/deepworx/auspex:<version>` and a Helm chart of the same version:

```sh
helm install auspex oci://ghcr.io/deepworx/charts/auspex --version <version> \
  --set config.cluster=my-cluster \
  --set config.clickhouse.url=https://clickhouse.example.com:8443 \
  --set clickhouse.existingSecret=auspex-clickhouse
```

Before installing, apply the schema ([docs/warehouse.md](docs/warehouse.md)) and create the ClickHouse credentials Secret ([chart README](charts/auspex/README.md#install)). Apply new schema files before each upgrade.

## Verifying releases

From 0.2.0 on, the release workflow signs the image and the chart with [cosign](https://docs.sigstore.dev/cosign/) keyless signing and attaches signed attestations: SLSA v1 provenance for the image and the chart, and SPDX and CycloneDX SBOMs for each platform image. 0.1.0 is unsigned. Verify with cosign v3:

```sh
VERSION=<version>
IDENTITY=https://github.com/deepworx/auspex/.github/workflows/release-please.yml@refs/heads/main
ISSUER=https://token.actions.githubusercontent.com

# Image: signature and provenance
cosign verify --certificate-identity "$IDENTITY" --certificate-oidc-issuer "$ISSUER" \
  ghcr.io/deepworx/auspex:$VERSION
cosign verify-attestation --type slsaprovenance1 \
  --certificate-identity "$IDENTITY" --certificate-oidc-issuer "$ISSUER" \
  ghcr.io/deepworx/auspex:$VERSION > /dev/null

# Chart: signature and provenance
cosign verify --certificate-identity "$IDENTITY" --certificate-oidc-issuer "$ISSUER" \
  ghcr.io/deepworx/charts/auspex:$VERSION
cosign verify-attestation --type slsaprovenance1 \
  --certificate-identity "$IDENTITY" --certificate-oidc-issuer "$ISSUER" \
  ghcr.io/deepworx/charts/auspex:$VERSION > /dev/null
```

Pin the digest that `cosign verify` prints (`ghcr.io/deepworx/auspex@sha256:…`) rather than the tag in deployments and policies.

The SBOMs are attested to the platform images, not to the index. Resolve the platform digest first, then verify the SBOM and extract it (`--type cyclonedx` for CycloneDX):

```sh
DIGEST=$(docker buildx imagetools inspect ghcr.io/deepworx/auspex:$VERSION --raw |
  jq -r '.manifests[] | select(.platform.os == "linux" and .platform.architecture == "amd64") | .digest')
cosign verify-attestation --type spdxjson \
  --certificate-identity "$IDENTITY" --certificate-oidc-issuer "$ISSUER" \
  ghcr.io/deepworx/auspex@$DIGEST |
  jq --slurp '.[0].payload | @base64d | fromjson | .predicate' > auspex.spdx.json
```

The same SBOMs are attached to each GitHub release. `cosign download attestation --predicate-type spdxjson ghcr.io/deepworx/auspex@$DIGEST` fetches the attestation without verifying it.

Signing records the certificate, including the repository name and the workflow path, in the public [Rekor](https://docs.sigstore.dev/logging/overview/) transparency log.

## Documentation

- [Chart](charts/auspex/README.md): install, values and configuration
- [Envoy Gateway examples](charts/auspex/examples/README.md)
- [Warehouse](docs/warehouse.md): schema, retention, grants and upgrades
- [Changelog](CHANGELOG.md), with the minimum schema version of each release
- [Releasing](docs/releasing.md)

## Contributing

Issues are welcome; pull requests by arrangement. See [CONTRIBUTING.md](CONTRIBUTING.md), and report vulnerabilities as described in [SECURITY.md](SECURITY.md).

## License

[MIT](LICENSE)
