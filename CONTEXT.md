# Auspex

Auspex ingests access logs from Envoy proxies, enriches them with geographic, network-ownership, and Kubernetes workload metadata, and stores them in ClickHouse for security analytics and investigation.

## Language

**Access Log Entry**:
One record emitted by an Envoy proxy describing a single request or connection it handled.
_Avoid_: event, log line, record

**Log Source**:
An Envoy proxy (standalone or managed by Envoy Gateway) that streams Access Log Entries to Auspex.
_Avoid_: client, sender, agent

**Enrichment**:
Attaching metadata to an Access Log Entry that Envoy itself did not emit (location, network owner, Kubernetes workload).
_Avoid_: decoration, annotation

**Enrichment Stream**:
The processing of one Log Source's stream into Enriched Access Logs: each Access Log Entry is mapped, dropped if invalid, and otherwise given Enrichment, tagged with the Log Source identifier from the stream's first message.

**Entry Ledger**:
The account of every Access Log Entry from being received until it is inserted into the warehouse or dropped for a reason; an entry received but neither inserted nor dropped yet is in flight.
_Avoid_: accounting, counters

**GeoIP Source**:
Where a pod gets its City and ASN databases: an updater sidecar, a volume, or an S3-compatible bucket Auspex fetches them from.

**Client Address**:
The address of the party that originated the request, as determined by the Log Source after trusted-proxy handling.
_Avoid_: source IP, remote IP

**Peer Address**:
The address of the directly connected party on the Log Source's downstream connection; differs from the Client Address when proxies sit in between.

**Downstream Workload**:
The in-cluster party that sent the request to the Log Source: its pod, namespace, node and Workload Owner, or only its node for host-network callers.

**Upstream Workload**:
The in-cluster party the Log Source forwarded the request to, described like the Downstream Workload.

**Gateway Workload**:
The Log Source's own pod, described like the Downstream Workload.

**Workload Owner**:
The top-most controller in a pod's ownership chain (e.g. a Deployment, StatefulSet, DaemonSet, CronJob, or an operator resource), or the node for static pods.
_Avoid_: workload (on its own), controller, app

**Workload Directory**:
The in-memory record of the cluster's pods, nodes, namespaces and controllers, fed by object events, that resolves an address at an Access Log Entry's start time to the Downstream, Upstream or Gateway Workload behind it, including its Workload Owner.
_Avoid_: cache, informer, resolver

**Enriched Access Log**:
An Access Log Entry after Enrichment, in the shape stored for analytics.
_Avoid_: event, document

**ALS Front-End**:
The endpoint Log Sources stream Access Log Entries to over gRPC (plaintext or TLS). It ends each stream with OK at its max age or at shutdown, and cuts off streams whose handling does not end in time.
_Avoid_: ALS server, gRPC server

**Drain Budget**:
The time shutdown may take, counted from its start: stopping the ALS Front-End and inserting what is queued must fit into it; what is left afterwards is dropped.
_Avoid_: grace period, shutdown timeout
