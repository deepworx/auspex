# Contributing

Auspex is maintained by a small team at deep worx. Bug reports and feature requests are welcome as [GitHub issues](https://github.com/deepworx/auspex/issues/new/choose). Report vulnerabilities privately as described in [SECURITY.md](SECURITY.md).

## Pull requests

We accept pull requests by arrangement. Open an issue first and describe the change; once we agree on it, a pull request is welcome. Unannounced pull requests may be closed without review.

Every commit must carry a [Developer Certificate of Origin](https://developercertificate.org/) sign-off (`git commit -s`), certifying that you may contribute it under the [MIT License](LICENSE).

Commit messages and pull request titles follow [Conventional Commits](https://www.conventionalcommits.org/) (`<type>(<scope>): <subject>`); release-please builds the changelog from them.

## Development

Requires the Go version in `go.mod` and Docker; the tests start a ClickHouse container per test binary, and one S3 test starts a SeaweedFS container.

```sh
go vet ./...
go test -race -count=1 ./...
```

The chart, example and alert rule tests also need `helm`, `kubeconform` and `promtool` on the `PATH` and skip without them. The GeoIP updater tests run the sidecar on its image through `docker` and skip without it. The container image test runs with `AUSPEX_IMAGE_TEST=1 go test -count=1 ./internal/image/`.

## Conduct

This project follows the [Code of Conduct](CODE_OF_CONDUCT.md).
