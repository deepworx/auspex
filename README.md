# Auspex

Auspex receives access logs from Envoy and Envoy Gateway over the Access Log Service (ALS) gRPC protocol, enriches them with GeoIP/ASN and Kubernetes metadata, and writes them to ClickHouse for security analytics.

## Install

Each release publishes the image `ghcr.io/deepworx/auspex:<version>` and a Helm chart of the same version:

```sh
helm install auspex oci://ghcr.io/deepworx/charts/auspex --version <version> \
  --set config.cluster=my-cluster \
  --set config.clickhouse.url=https://clickhouse.example.com:8443 \
  --set clickhouse.existingSecret=auspex-clickhouse
```

Before installing, apply the schema ([docs/warehouse.md](docs/warehouse.md)) and create the ClickHouse credentials Secret ([chart README](charts/auspex/README.md#install)). Apply new schema files before each upgrade.

## Documentation

- [Chart](charts/auspex/README.md): install, values and configuration
- [Envoy Gateway examples](charts/auspex/examples/README.md)
- [Warehouse](docs/warehouse.md): schema, retention, grants and upgrades
- [Changelog](CHANGELOG.md), with the minimum schema version of each release
- [Releasing](docs/releasing.md)
