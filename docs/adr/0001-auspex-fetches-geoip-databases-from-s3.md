# Auspex fetches GeoIP databases from an S3 bucket itself

The [provider research](../research/geo-asn-provider.md) concluded that "Auspex does not download or bundle any data". We reversed the first half: Auspex can now fetch City and ASN from an S3-compatible bucket, as a third GeoIP Source next to `geoip.updater` and `geoip.volume`. A per-pod `geoipupdate` spends one download per pod and database against MaxMind's daily limit, while a bucket filled by one central job takes MaxMind out of the pod's dependencies altogether.

## Considered Options

- **A sync sidecar writing into an `emptyDir`.** It would have kept Auspex free of network code, but it adds a container to every pod that can fail, needs a volume, and duplicates the conditional fetch, the atomic swap and the metrics Auspex needs anyway.
- **An image volume holding the databases.** It needs no chart change, but a failed pull stops the pod from starting, which makes optional Enrichment a startup dependency of the log pipeline, and every update needs new pods.
- **Keeping `geoipupdate` and making its failures harmless.** That stops a failed update from taking pods out of service, but rollouts keep spending downloads.

## Consequences

- Auspex still bundles no data and never talks to a data provider. It holds only read access to the operator's bucket, and whether a database may be kept there is between the operator and the provider.
- Fetching fails open. Nothing waits for the bucket at startup or for readiness, so a pod started while the bucket is down serves rows without Geo/ASN until a retry succeeds. Retries run at least once a minute, whatever `poll_interval` says, so a brief outage doesn't cost a pod its Enrichment for a whole interval.
- Databases live only in memory. The old and the new version are both held during a swap, which memory limits have to allow for. A restarted pod starts empty and fetches again, which costs nothing at the provider.
- Each object is polled on its own, so City and ASN can't delay or fail each other.
- Requests go through the AWS SDK's S3 client, not code of our own, at the cost of its modules in a supply chain we sign and attest. We use it without its `config` module and configure static keys from files, path-style addressing and no SDK retries, so `request_timeout` bounds one attempt and the poll loop owns retrying. A test against a real S3 server covers compatibility beyond AWS.
- `endpoint` accepts plain `http`, unlike `clickhouse.url`, for S3 servers inside the cluster. The secret never goes over the wire, but only `https` protects the objects.
