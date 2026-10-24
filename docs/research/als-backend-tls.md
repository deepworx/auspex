# TLS and mTLS from an Envoy Gateway ALS sink

Question: how can an `EnvoyProxy` resource make its ALS sink
(`spec.telemetry.accessLog.settings[].sinks[].als.backendRefs`) connect to the ALS server over TLS,
and also present a client certificate (mTLS)?

Sources read at Envoy Gateway (EG) tags `v1.8.2` and `v1.9.2`. The telemetry TLS code path is the same in both
versions. The only differences are the v1.9.2 additions listed in section 2 and the CA deduplication
refactor (`shareCACertificate`), which telemetry clusters bypass.

Both versions were also checked empirically. `egctl x translate` was built from each tag and run on test inputs.
A local debug patch made it print the xDS `Secret` resources it produces (section 3).

## Summary

| | v1.8.2 | v1.9.2 |
|---|---|---|
| Server-auth TLS via `BackendTLSPolicy` on the ALS Service | works | works |
| Server-auth TLS via `Backend.spec.tls` | works | works |
| Client cert from `Backend.spec.tls.clientCertificateRef` | **referenced but not delivered** | **referenced but not delivered** |
| Client cert from `EnvoyProxy.spec.backendTLS.clientCertificateRef` | **referenced but not delivered** | **referenced but not delivered** |
| Per-sink TLS field | none | none |

Server-side TLS works on both versions. mTLS does **not** work cleanly on either version. EG writes the client
certificate into the ALS cluster's `UpstreamTlsContext` as an ADS SDS reference, but it never adds the matching
`Secret` resource to the xDS snapshot. The only exception is when some route cluster in the same Gateway happens to
use the same client cert Secret. Section 7 has the details and workarounds.

## 1. Translation path for telemetry backendRefs

Source: [`internal/gatewayapi/listener.go` v1.9.2 `processBackendRefsForTelemetry`](https://github.com/envoyproxy/gateway/blob/v1.9.2/internal/gatewayapi/listener.go#L1338)
([v1.8.2 L1184](https://github.com/envoyproxy/gateway/blob/v1.8.2/internal/gatewayapi/listener.go#L1184)).
The ALS call site is at [v1.9.2 L963](https://github.com/envoyproxy/gateway/blob/v1.9.2/internal/gatewayapi/listener.go#L963) and [v1.8.2 L872](https://github.com/envoyproxy/gateway/blob/v1.8.2/internal/gatewayapi/listener.go#L872).

- For each backendRef (kind `Service` or `Backend`), EG builds a `DestinationSetting` and then calls
  `applyBackendTLSSetting(ref, ns, parent=EnvoyProxy, resources, gwCtx)`. This is the same function that route backends use.
- After that, ALS forces `Protocol = GRPC` on every setting.
- If kind is `Backend`, `ds.TLS.SNI` is unset, and the Backend has exactly one FQDN endpoint, SNI defaults to that hostname.
- No ReferenceGrant check is made for telemetry backendRefs. Upstream fixture
  [`envoyproxy-otel-backendtlspolicy.in.yaml`](https://github.com/envoyproxy/gateway/blob/v1.9.2/internal/gatewayapi/testdata/envoyproxy-otel-backendtlspolicy.in.yaml)
  references a Backend in another namespace (EnvoyProxy in `envoy-gateway-system`, Backend in `envoy-gateway`) without a ReferenceGrant.
- If translation fails (for example, a missing CA or a Secret in the wrong namespace), the Gateway is set to `Accepted=False` with the reason
  `InvalidParameters` and the message "Invalid access log backendRefs in the referenced EnvoyProxy" ([v1.9.2 L771](https://github.com/envoyproxy/gateway/blob/v1.9.2/internal/gatewayapi/listener.go#L771)).

`applyBackendTLSSetting` ([v1.9.2 backendtlspolicy.go#L85](https://github.com/envoyproxy/gateway/blob/v1.9.2/internal/gatewayapi/backendtlspolicy.go#L85),
[v1.8.2 #L83](https://github.com/envoyproxy/gateway/blob/v1.8.2/internal/gatewayapi/backendtlspolicy.go#L83)) works in this order:

1. If the ref is a `Backend` with `spec.tls`, it reads server validation (CA, SNI, insecureSkipVerify) and the client TLS config (client cert, versions, ciphers, ALPN).
2. It looks up a `BackendTLSPolicy` that targets the ref (Service or Backend, with optional `sectionName`). The policy must be in the same namespace as the target.
3. It merges server validation, and the BTLSP wins for identical fields. **If neither source exists, it returns `nil`, so the connection is plaintext.**
   In that case `EnvoyProxy.spec.backendTLS` is not consulted at all.
4. If `insecureSkipVerify` is false and no CA was found, it returns the error `CACertificate must be specified when InsecureSkipVerify is false`.
5. It merges in the client TLS config from `gwCtx.GetBackendTLSConfig()`. This is `Gateway.spec.tls.backend` if that is set, otherwise
   `EnvoyProxy.spec.backendTLS` ([contexts.go v1.9.2 #L50](https://github.com/envoyproxy/gateway/blob/v1.9.2/internal/gatewayapi/contexts.go#L50)).
   A client cert set on the Backend overrides the EnvoyProxy one.

Release notes: TLS for telemetry gRPC backends was added in v1.7.0 ([PR #7904](https://github.com/envoyproxy/gateway/pull/7904)).
"BackendTLSPolicy was ignored when configuring TLS for telemetry backends" was fixed in v1.7.2 / v1.8.0
([release-notes/v1.8.0.yaml](https://github.com/envoyproxy/gateway/blob/v1.9.2/release-notes/v1.8.0.yaml)).

## 2. Answers per question

### Q1. Does a BackendTLSPolicy on the ALS Service apply to the ALS cluster?

Yes, in both versions. Its CA, `hostname` (used as SNI and as an exact DNS SAN match) and `subjectAltNames` are applied.
The policy status gets the `EnvoyProxy` as an ancestor. The BTLSP must be in the Service's namespace, and its
`caCertificateRefs` (ConfigMap or Secret with key `ca.crt`) must be in the BTLSP's namespace.
EG lists all BackendTLSPolicies cluster-wide ([controller.go v1.9.2 #L2258](https://github.com/envoyproxy/gateway/blob/v1.9.2/internal/provider/kubernetes/controller.go#L2258)).

Verified output (both versions): the cluster `accesslog_als_0_0` has a `transportSocketMatch` with
`validationContextSdsSecretConfig: <btlsp>/<ns>-ca`, `sni: <hostname>` and `tlsParams` TLSv1_2..TLSv1_3. The CA `Secret` is
present in the xDS snapshot.

### Q2. Does `als.backendRefs` support a `Backend` with `spec.tls`?

Yes. A CEL rule on `ALSEnvoyProxyAccessLog` allows only `kind: Service | Backend` and group `"" | gateway.envoyproxy.io`
([envoyproxy_accesslogging_types.go v1.9.2 #L145-157](https://github.com/envoyproxy/gateway/blob/v1.9.2/api/v1alpha1/envoyproxy_accesslogging_types.go#L145)).
It requires `extensionApis.enableBackend: true` in the EnvoyGateway config. Without it, translation fails with "Backend is disabled in Envoy Gateway configuration"
([validate.go v1.9.2 #L267](https://github.com/envoyproxy/gateway/blob/v1.9.2/internal/gatewayapi/validate.go#L267)).
Dynamic-resolver Backends are rejected for telemetry, and Unix socket endpoints are allowed.

`Backend.spec.tls` (`BackendTLSSettings`):
[v1.8.2 backend_types.go#L176](https://github.com/envoyproxy/gateway/blob/v1.8.2/api/v1alpha1/backend_types.go#L176),
[v1.9.2 #L179](https://github.com/envoyproxy/gateway/blob/v1.9.2/api/v1alpha1/backend_types.go#L179).

| Field | v1.8.2 | v1.9.2 |
|---|---|---|
| `caCertificateRefs` (LocalObjectReference, ConfigMap/Secret, key `ca.crt`, max 8) | yes | yes |
| `wellKnownCACertificates: System` | yes | yes |
| `insecureSkipVerify` | yes | yes |
| `sni` | yes | yes |
| `autoSNIFromEndpointHostname` | no | yes (mutually exclusive with `sni`) |
| inlined `BackendTLSConfig`: `clientCertificateRef`, `minVersion`, `maxVersion`, `ciphers`, `ecdhCurves`, `signatureAlgorithms`, `alpnProtocols` | yes | yes |

CEL rules: `caCertificateRefs` and `wellKnownCACertificates` are mutually exclusive, and neither may be set together with `insecureSkipVerify: true`.

### Q3. Does `EnvoyProxy.spec.backendTLS.clientCertificateRef` apply to the ALS cluster?

The intent is yes. The API doc says the cert is used for "backend services and external services, such as ExtAuth, ALS, OpenTelemetry"
([envoyproxy_types.go v1.9.2 #L290-298](https://github.com/envoyproxy/gateway/blob/v1.9.2/api/v1alpha1/envoyproxy_types.go#L290)).
The translator does merge it into the ALS cluster's TLS context, but only when server-side TLS is enabled by a BTLSP or by
`Backend.spec.tls`. In practice it is **broken**: the SDS `Secret` is never emitted for telemetry clusters (section 3).

### Q4. Is there a per-sink TLS / `backendSettings` field?

No. `als` inlines `BackendCluster`, which has `backendRefs` and `backendSettings` (`ClusterSettings`).
`ClusterSettings` contains only `loadBalancer`, `retry`, `proxyProtocol`, `tcpKeepalive`, `healthCheck`, `circuitBreaker`, `timeout`,
`connection`, `dns` and `http2`. It has no TLS
([shared_types.go v1.9.2 #L632-708](https://github.com/envoyproxy/gateway/blob/v1.9.2/api/v1alpha1/shared_types.go#L632)).
TLS comes only from a BTLSP, `Backend.spec.tls`, or `EnvoyProxy.spec.backendTLS` / `Gateway.spec.tls.backend`.

### Q5. Where must Secrets and ConfigMaps live?

| Reference | Namespace | ReferenceGrant |
|---|---|---|
| `als.backendRefs[]` → Service/Backend | any (defaults to the EnvoyProxy namespace) | not checked |
| BTLSP | same namespace as the target Service/Backend | n/a |
| BTLSP `validation.caCertificateRefs` | BTLSP namespace | not possible (local ref) |
| `Backend.spec.tls.caCertificateRefs` | Backend namespace | not possible (local ref) |
| `Backend.spec.tls.clientCertificateRef` | Backend namespace (enforced, otherwise an error) | not honoured |
| `EnvoyProxy.spec.backendTLS.clientCertificateRef` | EnvoyProxy namespace (enforced, otherwise an error) | not honoured |

The namespace check is in `processClientTLSSettings`. Any owner except a Gateway must reference a Secret in its own namespace
([backendtlspolicy.go v1.9.2 #L423-433](https://github.com/envoyproxy/gateway/blob/v1.9.2/internal/gatewayapi/backendtlspolicy.go#L423)).
The docs were clarified in [#9999](https://github.com/envoyproxy/gateway/issues/9999) / [#10006](https://github.com/envoyproxy/gateway/pull/10006).
For an EnvoyProxy referenced by a GatewayClass, the namespace is the one in `parametersRef.namespace` (for example `envoy-gateway-system`).
For one referenced by `Gateway.spec.infrastructure.parametersRef`, it is the Gateway's namespace.
Only `Gateway.spec.tls.backend.clientCertificateRef` supports a cross-namespace Secret with a ReferenceGrant.

Known gap: a client cert configured only through the EnvoyGateway default `envoyProxy` spec (Helm `config.envoyGateway.envoyProxy`) cannot be
resolved ([#10103](https://github.com/envoyproxy/gateway/issues/10103), fix open in [#10160](https://github.com/envoyproxy/gateway/pull/10160)).

### Q6. Hot reload

- EG watches Secrets and ConfigMaps referenced by EnvoyProxy, Backend and BTLSP, and re-translates when they change
  ([predicates.go v1.9.2 `validateSecretForReconcile`](https://github.com/envoyproxy/gateway/blob/v1.9.2/internal/provider/kubernetes/predicates.go#L212),
  `validateConfigMapForReconcile` with the `configMapBtlsIndex` and `configMapBackendIndex` indexes).
- EG sends cert material inline as xDS `Secret` resources over ADS (`sdsConfig: {ads: {}}`), so a changed Secret becomes a new
  SDS push and Envoy needs no restart. Envoy applies an updated SDS secret to new connections. The ALS gRPC stream runs on a
  long-lived HTTP/2 connection, which keeps its original handshake until it reconnects. This last point is general Envoy SDS behaviour
  ([Envoy SDS docs](https://www.envoyproxy.io/docs/envoy/latest/configuration/security/secret)) and was not tested live here.
- For the client cert this only matters once the secret is actually delivered (see section 3).

### Q7. Known issues

- **Client-cert SDS secret missing for telemetry clusters** (both versions and current `main`). No upstream issue was found for telemetry.
  The same bug class for ext_proc/ext_authz is reported in [#9726](https://github.com/envoyproxy/gateway/issues/9726) (open).
- [#4629](https://github.com/envoyproxy/gateway/issues/4629): about EG's own control-plane OTel metrics exporter, not proxy telemetry sinks.
- [#10360](https://github.com/envoyproxy/gateway/issues/10360): `ProxyMetrics` settings are silently dropped for ALS clusters (unrelated to TLS).
- [#10103](https://github.com/envoyproxy/gateway/issues/10103): default-spec `backendTLS.clientCertificateRef` is not resolved.

## 3. Why mTLS breaks: the client cert Secret is never emitted

xDS side ([`internal/xds/translator/accesslog.go` v1.9.2 `processClusterForAccessLog`](https://github.com/envoyproxy/gateway/blob/v1.9.2/internal/xds/translator/accesslog.go#L526)):

- ALS clusters are built with `addXdsCluster`. It emits the **CA** secret (`buildXdsUpstreamTLSCASecret`) for each destination,
  and the transport socket references client certs by name (`TlsCertificateSdsSecretConfigs: <ns>/<secret>`, ADS)
  ([translator.go v1.9.2 #L1307-1345, #L1521-1533](https://github.com/envoyproxy/gateway/blob/v1.9.2/internal/xds/translator/translator.go#L1307)).
- The client-cert `Secret` resource is created only by `processClientCertificates`. That function is called for HTTP/TCP routes,
  merged backend clusters (v1.9.2), ext_auth, JWT JWKS and OIDC. It is **not** called for access log, tracing or metrics clusters
  ([v1.9.2 call sites](https://github.com/envoyproxy/gateway/blob/v1.9.2/internal/xds/translator/translator.go#L1548), same in v1.8.2 and on `main`).
- `processSDSClusters` likewise does not scan telemetry destinations, so an `gateway.envoyproxy.io/sds` type Secret
  (external SDS) has no SDS cluster created for it either.

Empirical check. `egctl` was built from each tag and patched locally to print the emitted xDS secrets:

| Input | Cluster references | Secrets emitted (both versions) |
|---|---|---|
| A: `Backend` with `tls.caCertificateRefs` + `tls.clientCertificateRef` | `auspex-als/auspex-ca`, `auspex/als-client` | `auspex-als/auspex-ca` only |
| B: Service + BTLSP + `EnvoyProxy.spec.backendTLS.clientCertificateRef` | `auspex-als/auspex-ca`, `envoy-gateway-system/als-client` | `auspex-als/auspex-ca` only |
| C: B plus an unrelated HTTPRoute to a Service with its own BTLSP | same as B | `envoy-gateway-system/als-client`, both CAs |

Envoy therefore waits for an SDS resource that never arrives, so the ALS cluster's TLS context never becomes ready
and upstream connects fail. #9726 observed this as `upstream_cx_connect_fail` for ext_proc, which has the same mechanism.
Case C works only by coincidence: the route path emits a Secret with the same name (`<ns>/<name>`), and the ALS cluster picks it up.

## Recommended config

### TLS (server auth only): works on v1.8.2 and v1.9.2

The Service route needs no `enableBackend`:

```yaml
apiVersion: gateway.envoyproxy.io/v1alpha1
kind: EnvoyProxy
metadata:
  name: proxy
  namespace: envoy-gateway-system
spec:
  telemetry:
    accessLog:
      settings:
        - sinks:
            - type: ALS
              als:
                type: HTTP
                backendRefs:
                  - name: auspex-als
                    namespace: auspex
                    port: 9000
---
apiVersion: gateway.networking.k8s.io/v1
kind: BackendTLSPolicy
metadata:
  name: auspex-als
  namespace: auspex            # same namespace as the Service
spec:
  targetRefs:
    - group: ""
      kind: Service
      name: auspex-als
  validation:
    caCertificateRefs:
      - group: ""
        kind: ConfigMap        # key ca.crt, in namespace auspex
        name: auspex-als-ca
    hostname: auspex-als.auspex.svc.cluster.local   # SNI + SAN check
```

An equivalent alternative uses a `Backend` (`fqdn: auspex-als.auspex.svc.cluster.local:9000`) with `spec.tls.caCertificateRefs`.
This requires `extensionApis.enableBackend: true`.

### mTLS: no clean config works on either version

If mTLS is required, the options are:

1. **Shared-Secret workaround (fragile).** Use `EnvoyProxy.spec.backendTLS.clientCertificateRef` (Secret in the EnvoyProxy namespace) together with the
   BTLSP above, and make sure that at least one route backend of **every** Gateway using this EnvoyProxy also has TLS (BTLSP or `Backend.spec.tls`).
   The route path then emits `<ns>/<name>` and the ALS cluster can use it. Side effect: every TLS route backend is offered that client cert.
   This was verified only at translation level (case C).
2. **EnvoyPatchPolicy** (`enableEnvoyPatchPolicy: true`). Add the missing `type.googleapis.com/envoy.extensions.transport_sockets.tls.v3.Secret`
   named `<ns>/<name>` with an `add` operation and an empty path. EnvoyPatchPolicy supports whole-resource `add` for the Secret type
   ([jsonpatch.go v1.9.2 #L86-131](https://github.com/envoyproxy/gateway/blob/v1.9.2/internal/xds/translator/jsonpatch.go#L86)).
   The key material then lives inline in the policy or in mounted files, outside EG's Secret watch. Not tested.
3. Terminate mTLS in a sidecar or collector next to the proxy, or use network-level identity (for example a mesh) instead of EG-managed client certs.
4. Fix upstream: call `processClientCertificates` (and include telemetry destinations in `processSDSClusters`) in
   `processClusterForAccessLog`, `processClusterForTracing` and the metrics sink path, mirroring the change proposed in #9726.

## Open points / not verified here

- Live Envoy behaviour with the missing SDS secret (warming timeout, then failed handshakes) is inferred from Envoy SDS semantics and #9726, not reproduced.
- Rotation behaviour of an already-open ALS stream after a CA or cert update was not tested.
- The EnvoyPatchPolicy workaround was not tested.
