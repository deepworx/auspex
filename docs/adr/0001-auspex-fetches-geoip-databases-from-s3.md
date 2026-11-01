# Auspex fetches GeoIP databases from an S3 bucket itself

The [provider research](../research/geo-asn-provider.md) concluded that "Auspex does not download or bundle any data": operators supply MMDB files and Auspex only reads paths. We reversed the first half of that. Auspex can now fetch City and ASN from an S3-compatible bucket, as a third source next to `geoip.updater` and `geoip.volume`. A per-pod `geoipupdate` spends one download per pod and database, so with MaxMind's daily limit a rollout could exhaust the account, and a bucket filled by one central job takes MaxMind out of the pod's dependencies altogether.

Auspex still bundles no data and never talks to a data provider. It holds no provider credentials, only read access to the operator's bucket. Whether a database may be kept in that bucket is between the operator and the provider.

## Considered Options

- **A sync sidecar writing into an `emptyDir`.** It would have kept Auspex free of network code, but it adds a container to every pod that can fail, needs a volume, and duplicates the conditional fetch, the atomic swap and the metrics Auspex needs anyway.
- **An image volume holding the databases.** It needs no chart change, but a failed pull stops the pod from starting, which makes optional Enrichment a startup dependency of the log pipeline, and every update needs new pods.
- **Keeping `geoipupdate` and making its failures harmless.** That stops a failed update from taking pods out of service, but rollouts keep spending downloads.

## Consequences

- Fetching fails open. Nothing waits for the bucket at startup or for readiness, so a pod started while the bucket is down serves rows without Geo/ASN until a retry succeeds. Retries run at least once a minute, whatever `poll_interval` says, so a brief outage doesn't cost a pod its enrichment for a whole interval.
- Databases live only in memory. The old and the new version are both held during a swap, which memory limits have to allow for. A restarted pod starts empty and fetches again, which costs nothing at the provider.
- Each object is polled on its own, so City and ASN can't delay or fail each other.
- Requests are signed by a small AWS Signature Version 4 implementation on the standard library, not by an S3 SDK. Auspex needs exactly one request, a conditional GET, and each SDK would add its own tree of modules to a supply chain we sign and attest. The cost is that this code is ours: the AWS example signature and a test against a real S3 server keep it honest. Only static keys and path-style addressing are supported. Needing temporary credentials or virtual-hosted buckets would be the time to switch to a client library.
- `endpoint` accepts plain `http`, unlike `clickhouse.url`, for S3 servers inside the cluster. The secret never goes over the wire, but only `https` protects the objects.
