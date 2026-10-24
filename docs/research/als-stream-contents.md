# What an ALS stream from Envoy Gateway carries

Research for DWX-355. Question: what does Auspex receive on
`envoy.service.accesslog.v3.AccessLogService/StreamAccessLogs` when the Log Source
is an Envoy Gateway (EG) managed proxy?

Sources read at these tags:

- Envoy `v1.39.5` (EG v1.9.2 ships `envoyproxy/envoy:distroless-v1.39.1`; EG v1.8.2 ships `v1.38.3`).
  The access log proto and the field-population code are identical across 1.38.3, 1.39.1 and 1.39.5.
  The only change is that 1.39 adds the `grpc_entries_flushed` and `grpc_entries_flush_failed` counters.
- Envoy Gateway `v1.9.2`. The ALS translation code is functionally identical in `v1.8.2`.

Default images: [EG v1.9.2 shared_types.go#L30](https://github.com/envoyproxy/gateway/blob/v1.9.2/api/v1alpha1/shared_types.go#L30),
[EG v1.8.2 shared_types.go#L29](https://github.com/envoyproxy/gateway/blob/v1.8.2/api/v1alpha1/shared_types.go#L29).

## 1. Wire protocol

Source: [`api/envoy/service/accesslog/v3/als.proto`](https://github.com/envoyproxy/envoy/blob/v1.39.5/api/envoy/service/accesslog/v3/als.proto)

- The RPC is client-streaming. Envoy sends `StreamAccessLogsMessage` "forever" and never expects a response, and the server never sends one. The API is documented as "designed for high throughput with the expectation that it might be lossy". There is no ACK and no retry of entries.
- `StreamAccessLogsMessage` has these fields:
  - `identifier` (`Node node`, `string log_name`). It is "only sent in the first message on the stream".
  - `oneof log_entries`, which is either `http_logs.log_entry[]` (`HTTPAccessLogEntry`) or `tcp_logs.log_entry[]` (`TCPAccessLogEntry`). One message is a batch of entries of a single type.
- The server ends a stream by closing it. Envoy opens a new stream on its next flush (see section 5).

## 2. Access Log Entry contents

Proto: [`api/envoy/data/accesslog/v3/accesslog.proto`](https://github.com/envoyproxy/envoy/blob/v1.39.5/api/envoy/data/accesslog/v3/accesslog.proto).
Population code:
[`grpc_access_log_utils.cc`](https://github.com/envoyproxy/envoy/blob/v1.39.5/source/extensions/access_loggers/grpc/grpc_access_log_utils.cc) (common),
[`http_grpc_access_log_impl.cc`](https://github.com/envoyproxy/envoy/blob/v1.39.5/source/extensions/access_loggers/grpc/http_grpc_access_log_impl.cc),
[`tcp_grpc_access_log_impl.cc`](https://github.com/envoyproxy/envoy/blob/v1.39.5/source/extensions/access_loggers/grpc/tcp_grpc_access_log_impl.cc).

- `HTTPAccessLogEntry` contains `common_properties`, `protocol_version` (HTTP10/11/2/3), `request` and `response`.
- `TCPAccessLogEntry` contains `common_properties` and `connection_properties` (`received_bytes`, `sent_bytes`).

All fields describe the *downstream* side unless the field name contains `upstream`.

### `AccessLogCommon`: what is filled by default

| Field | Populated | Notes |
|---|---|---|
| `downstream_remote_address` | always (if known) | **Client Address**: may come from XFF, a custom header or PROXY protocol (see section 4) |
| `downstream_direct_remote_address` | always | **Peer Address**: "always the physical peer" |
| `downstream_local_address` | always | Gateway listener IP:port, i.e. the pod IP and the container port |
| `start_time`, `duration` | always / when the request completed | `duration` is absent on intermediate entries |
| `time_to_*` (8 timing durations) | when the event happened | absent when the event did not happen, e.g. no upstream |
| `upstream_remote_address`, `upstream_cluster` | when an upstream host was selected | **Upstream Workload** address (endpoint IP:port). Excludes retries |
| `upstream_local_address` | when connected upstream | |
| `upstream_transport_failure_reason`, `downstream_transport_failure_reason` | on TLS/transport failure | |
| `route_name` | when a route matched | EG format (see section 3) |
| `upstream_request_attempt_count` | when attempted upstream | |
| `connection_termination_details` | when set | |
| `response_flags` | always (struct of bools) | all 28 Envoy core flags are mapped, e.g. `no_route_found`, `unauthorized_details`, `rate_limited` |
| `metadata` | only if dynamic metadata exists | stream **dynamic** metadata, e.g. ext_authz or JWT. Route/cluster config metadata is not included |
| `tls_properties` | on TLS connections | see below |
| `stream_id` | when a stream id provider exists | for HTTP, this is the `x-request-id`-based id |
| `downstream_wire_bytes_*`, `upstream_wire_bytes_*` | when byte meters exist | |
| `access_log_type` | always | e.g. `DownstreamEnd`, `TcpConnectionEnd` |
| `intermediate_log_entry` | set if the stream is incomplete | deprecated |
| `filter_state_objects` | **config only** (`filter_state_objects_to_log`) | not exposed by EG |
| `custom_tags` | **config only** (`custom_tags`) | not exposed by EG |
| `sample_rate` | never | TODO in the code |

### `TLSProperties` (downstream connection only)

- Always set on TLS connections: `tls_version`, `tls_cipher_suite` (IANA integer), `tls_sni_hostname`, `tls_session_id`, and the local certificate's `subject` and URI SANs.
- Peer certificate (mTLS): `subject`, `issuer` and URI SANs. **DNS SANs are never populated** (the proto marks them `not-implemented`). The local certificate issuer is not set.
- `ja3_fingerprint` is set only when JA3 is enabled. In EG that means `ClientTrafficPolicy.spec.tls.fingerprints: [JA3]`, which enables `tls_inspector.enable_ja3_fingerprinting`. **JA4 has no field in the ALS proto**, so enabling JA4 does not put it in the entry.
  Sources: [tls_types.go#L125-L137](https://github.com/envoyproxy/gateway/blob/v1.9.2/api/v1alpha1/tls_types.go#L125-L137), [listener.go#L853-L870](https://github.com/envoyproxy/gateway/blob/v1.9.2/internal/xds/translator/listener.go#L853-L870).

### `HTTPRequestProperties`

- Always set when the header is present: `request_method`, `scheme`, `authority`, `path` (full path including the query string), `user_agent`, `referer`, `forwarded_for` (the raw `X-Forwarded-For` value), `request_id`, `original_path`.
- Always set: `request_headers_bytes`, `request_body_bytes`, `downstream_header_bytes_received` and `upstream_header_bytes_sent`.
- `port` is never set (TODO in the code).
- `request_headers` is filled only with the configured `additional_request_headers_to_log`. Keys are the lower-case header names. Multiple values are joined with `,`.

### `HTTPResponseProperties`

- `response_code`, `response_code_details`, `response_headers_bytes`, `response_body_bytes`, `downstream_header_bytes_sent` and `upstream_header_bytes_received` are set by default.
- `response_headers` and `response_trailers` are filled only from the configured lists.

## 3. Stream `Identifier`: what EG puts there

The `Node` is Envoy's bootstrap node ([`server.cc`](https://github.com/envoyproxy/envoy/blob/v1.39.5/source/server/server.cc#L599-L630), [`local_info_impl.h`](https://github.com/envoyproxy/envoy/blob/v1.39.5/source/common/local_info/local_info_impl.h)). EG sets it as follows:

| Node field | EG value | Source |
|---|---|---|
| `id` | `--service-node $(ENVOY_POD_NAME)`, i.e. the **Gateway Workload pod name** | [resource.go#L125](https://github.com/envoyproxy/gateway/blob/v1.9.2/internal/infrastructure/kubernetes/proxy/resource.go#L125), [proxy_args.go#L69-L70](https://github.com/envoyproxy/gateway/blob/v1.9.2/internal/infrastructure/common/proxy_args.go#L69-L70) |
| `cluster` | `--service-cluster`: `<gateway-ns>/<gateway-name>` by default, or the **GatewayClass name** when `mergeGateways: true` | [translator.go#L757-L790](https://github.com/envoyproxy/gateway/blob/v1.9.2/internal/gatewayapi/translator.go#L757-L790), [translator.go#L882-L887](https://github.com/envoyproxy/gateway/blob/v1.9.2/internal/gatewayapi/translator.go#L882-L887), [proxy_args.go#L33-L36](https://github.com/envoyproxy/gateway/blob/v1.9.2/internal/infrastructure/common/proxy_args.go#L33-L36) |
| `locality.zone` | `$(ENVOY_SERVICE_ZONE)`, taken from the pod annotation `topology.kubernetes.io/zone`; often empty | [bootstrap.yaml.tpl#L15-L17](https://github.com/envoyproxy/gateway/blob/v1.9.2/internal/xds/bootstrap/bootstrap.yaml.tpl#L15-L17), [resource.go#L459-L465](https://github.com/envoyproxy/gateway/blob/v1.9.2/internal/infrastructure/kubernetes/proxy/resource.go#L459-L465) |
| `metadata` | **empty** unless the user patches it via `EnvoyProxy.spec.bootstrap` | bootstrap template |
| `user_agent_name`, `user_agent_build_version` | `envoy` and the Envoy build version | server.cc |
| `extensions[]` | the full list of compiled-in extensions (hundreds of entries) | server.cc |
| `log_name` | `ALS.logName`, defaulting to `<envoyproxy-ns>/<envoyproxy-name>` | [listener.go#L950-L956](https://github.com/envoyproxy/gateway/blob/v1.9.2/internal/gatewayapi/listener.go#L950-L956) |

Implications for Auspex:

- The Identifier carries the pod name and the Gateway (or GatewayClass) name. It does **not** carry the pod namespace. EG sets `ENVOY_POD_NAMESPACE` but does not put it in the Node.
  - By default, proxies run in the EG controller namespace (`gwInfraIR.Proxy.Namespace = t.ControllerNamespace`).
  - In GatewayNamespaceMode, proxies run in the Gateway's namespace.
  - To resolve the Gateway Workload reliably, you need one of: (pod name + known controller namespace), the Kubernetes lookup by `downstream_local_address` (pod IP), or a bootstrap patch that adds `node.metadata`.
- The first message on every stream is large because of `extensions[]`. Later messages on the same stream have no identifier, so the server must cache the identifier per stream.
- `route_name` has the format `<kind>/<ns>/<name>/rule/<i>/match/<j>/<host_with_underscores>`, and `upstream_cluster` has the format `<kind>/<ns>/<name>/rule/<i>`. From these the HTTPRoute (or other route) can be derived without config metadata.
  Sources: [helpers.go#L546-L566](https://github.com/envoyproxy/gateway/blob/v1.9.2/internal/gatewayapi/helpers.go#L546-L566), [route.go#L1926](https://github.com/envoyproxy/gateway/blob/v1.9.2/internal/gatewayapi/route.go#L1926).

## 4. Configuring the ALS sink in EG

API: [`envoyproxy_accesslogging_types.go`](https://github.com/envoyproxy/gateway/blob/v1.9.2/api/v1alpha1/envoyproxy_accesslogging_types.go).
Translation: [`internal/gatewayapi/listener.go#L840-L1000`](https://github.com/envoyproxy/gateway/blob/v1.9.2/internal/gatewayapi/listener.go#L840-L1000) and [`internal/xds/translator/accesslog.go`](https://github.com/envoyproxy/gateway/blob/v1.9.2/internal/xds/translator/accesslog.go).

```yaml
spec:
  telemetry:
    accessLog:
      settings:
      - type: Route            # Listener | Route | Upstream; optional
        matches: ["..."]       # CEL; up to 10
        sinks:
        - type: ALS
          als:
            backendRefs: [{name: auspex, port: 9000}]   # BackendCluster (+ backendSettings)
            logName: auspex                              # optional
            type: HTTP                                   # HTTP | TCP (required)
            http:
              requestHeaders: [...]
              responseHeaders: [...]
              responseTrailers: [...]
```

- `backendRefs`: EG creates a cluster named `accesslog_als_<i>_<j>` and forces its protocol to gRPC (HTTP/2). Envoy reaches it through `envoy_grpc`. `format` is ignored for ALS.
- `type: HTTP` produces `envoy.access_loggers.http_grpc` with `additional_*_to_log` taken from `http.*`. `type: TCP` produces `envoy.access_loggers.tcp_grpc`.
  - EG attaches the *same* logger to every component of the selected kind, regardless of protocol. An HTTP sink on a TCPRoute's `tcp_proxy` therefore emits `HTTPAccessLogEntry` with empty request and response. A TCP sink on an HCM emits one `TCPAccessLogEntry` per HTTP request.
  - To receive both shapes, configure two sinks.
- Where each `type` is attached:
  - `Route` goes on the HCM, `tcp_proxy` and `udp_proxy` access logs.
  - `Listener` goes on the listener access log.
  - `Upstream` goes on the router upstream log.
  - When `type` is unset, the sink is attached to all Routes, and to Listeners only for `NR` (no route / no filter chain match) via an added `ResponseFlagFilter`.
  - To see connection-level failures such as TLS handshake errors (`downstream_transport_failure_reason`), configure an explicit `type: Listener`.
  - Sources: [accesslog.go#L67-L71](https://github.com/envoyproxy/gateway/blob/v1.9.2/internal/xds/translator/accesslog.go#L67-L71), [accesslog.go#L209-L280](https://github.com/envoyproxy/gateway/blob/v1.9.2/internal/xds/translator/accesslog.go#L209-L280), [accesslog.go#L353-L366](https://github.com/envoyproxy/gateway/blob/v1.9.2/internal/xds/translator/accesslog.go#L353-L366).
- `matches`: these become `envoy.access_loggers.extension_filters.cel` filters, AND-ed together (and AND-ed with the NR filter when it applies). Note that the API comment says "one or more", but the code builds an `AndFilter`.
- **Not exposed by EG** (Envoy defaults apply): `buffer_flush_interval` (1 s), `buffer_size_bytes` (16384), `filter_state_objects_to_log`, `custom_tags`, `grpc_stream_retry_policy`. Changing them requires an `EnvoyPatchPolicy` or extension.
  Source: [accesslog.go#L219-L229](https://github.com/envoyproxy/gateway/blob/v1.9.2/internal/xds/translator/accesslog.go#L219-L229).

### Client Address vs Peer Address

- `downstream_direct_remote_address` is always the TCP peer (the **Peer Address**).
- `downstream_remote_address` is the **Client Address** after trusted-proxy handling:
  - By default EG sets HCM `use_remote_address: true` with no detection extensions, so the Client Address equals the Peer Address.
  - With `ClientTrafficPolicy.spec.clientIPDetection` (`xForwardedFor.numTrustedHops` / `trustedCIDRs`, or `customHeader`), EG sets `use_remote_address: false` and installs an original-IP-detection extension. The Client Address is then derived from the header.
  - With `ClientTrafficPolicy.spec.proxyProtocol`, the Client Address comes from the PROXY header, and this also applies to TCP entries.
  - Sources: [listener.go#L152-L210, L369-L395](https://github.com/envoyproxy/gateway/blob/v1.9.2/internal/xds/translator/listener.go#L369-L395), [clienttrafficpolicy_types.go#L54-L77, L287-L352](https://github.com/envoyproxy/gateway/blob/v1.9.2/api/v1alpha1/clienttrafficpolicy_types.go#L287-L352).
- `request.forwarded_for` always carries the raw XFF header. Auspex can store it for audit, but should not re-derive the client from it.

## 5. Stream, batching and drop behaviour (Envoy side)

Sources: [`common/grpc_access_logger.h`](https://github.com/envoyproxy/envoy/blob/v1.39.5/source/extensions/access_loggers/common/grpc_access_logger.h), [`common/grpc_access_logger_clients.h`](https://github.com/envoyproxy/envoy/blob/v1.39.5/source/extensions/access_loggers/common/grpc_access_logger_clients.h), [`grpc/grpc_access_log_impl.cc`](https://github.com/envoyproxy/envoy/blob/v1.39.5/source/extensions/access_loggers/grpc/grpc_access_log_impl.cc).

- **One stream per worker thread per distinct logger config.** Loggers are cached thread-locally by `(hash(CommonGrpcAccessLogConfig), HTTP|TCP)`.
  - A proxy with N workers (`--concurrency`, which defaults to the number of CPUs; EG passes `--cpuset-threads`) opens about N long-lived streams per sink.
  - The streams are opened lazily on the first flush.
- **Batching.** Entries are appended to one pending message.
  - A flush happens when the approximate size reaches `buffer_size_bytes` (16 KiB) or when the `buffer_flush_interval` timer fires (1 s), whichever comes first.
  - With `buffer_size_bytes: 0`, each entry is sent alone.
- **Identifier.** `initMessage()` sets `identifier` whenever the client is not connected. In practice this means the first message of every new stream, including after a reconnect.
- **Reconnect and backoff.**
  - When the server closes the stream (`onRemoteClose`), Envoy drops the stream object.
  - The next flush (no later than one interval later) starts a new stream.
  - There is no exponential backoff in the logger. It retries on every flush tick.
  - `grpc_stream_retry_policy` (not exposed by EG) only retries stream *establishment* with Envoy gRPC.
- **Drops.**
  - If the HTTP/2 stream is above its write-buffer high watermark, or the stream cannot be created, the flush fails and the pending message is kept.
  - For **HTTP** entries, new entries are dropped once the pending buffer reaches `buffer_size_bytes` (`logs_dropped` counter).
  - **TCP** entries skip this check, so their pending buffer is not capped by the logger.
  - Entries already written to a stream that is then reset are lost. No ACK exists.
- **Stats.** Counters are emitted under `access_logs.grpc_access_log.`: `logs_written`, `logs_dropped`, `grpc_entries_flushed` and `grpc_entries_flush_failed` (the last two are new in 1.39). They can be scraped from the proxy to measure loss.
- **Entry timing.** HTTP entries are emitted at stream end (`DownstreamEnd`). EG does not configure periodic or on-new-request flushing (no `access_log_options`), so entries arrive with a delay of up to request duration + 1 s.

## Open points / not verified here

- Exact `stream_id` format for HTTP when `x-request-id` is absent or untrusted.
- Behaviour of the `type: Listener` log on recent Envoy (whether it fires for every connection close or only for listener-level failures) was not checked against the listener source. This needs a live test.
