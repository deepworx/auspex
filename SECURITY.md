# Security policy

## Reporting a vulnerability

Report vulnerabilities privately through [GitHub private vulnerability reporting](https://github.com/deepworx/auspex/security/advisories/new). If you cannot use GitHub, email [security@deepworx.de](mailto:security@deepworx.de).

Do not open a public issue for a vulnerability. We acknowledge reports within five working days and coordinate disclosure with you once a fix is available.

## Supported versions

Only the latest release receives security fixes. Auspex is pre-1.0, so a fix may ship in a release that also contains breaking changes; the [changelog](CHANGELOG.md) lists them.

## Verifying releases

Images and charts are signed with cosign and carry SLSA provenance and SBOMs. See [Verifying releases](README.md#verifying-releases).
