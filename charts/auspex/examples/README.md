# Wiring Envoy Gateway to Auspex

These manifests configure an Envoy Gateway proxy to stream its access logs to
Auspex over the Access Log Service (ALS). They are validated against the
Envoy Gateway v1.9 CRD schemas.

| File | Purpose |
|---|---|
| `envoyproxy.yaml` | ALS sinks for HTTP and TCP access logs |
| `clienttrafficpolicy-ja3.yaml` | Opt-in JA3 fingerprints for TLS clients |

## EnvoyProxy

`envoyproxy.yaml` is a complete `EnvoyProxy` that contains only
`spec.telemetry.accessLog`. Merge that block into the `EnvoyProxy` your
GatewayClass or Gateway already references through `parametersRef`. If there
is none, create it and reference it from the GatewayClass
(`spec.parametersRef`) or the Gateway (`spec.infrastructure.parametersRef`).
Set `namespace` in both `backendRefs` to the namespace Auspex is installed in.

The example defines two ALS sinks, both pointing at the Auspex Service
`auspex.<namespace>:8080` over plaintext gRPC:

- **HTTP sink** (`als.type: HTTP`) for routes whose `xds.route_name` starts
  with `httproute/` or `grpcroute/`. It logs the request headers
  `traceparent`, `origin` and `content-type`, and the response headers
  `content-type` and `location`.
- **TCP sink** (`als.type: TCP`) for filter chains whose
  `xds.filter_chain_name` starts with `tlsroute/` or `tcproute/`. `tcp_proxy`
  has no routes, so `xds.route_name` is empty on these entries.

Envoy Gateway attaches a sink to every component of its kind regardless of
protocol, so the CEL `matches` keep HTTP entries off TCP routes and the other
way round. The setting `type` is left unset, which attaches the sinks to all
routes. `logName` keeps the Envoy Gateway default
(`<envoyproxy-namespace>/<envoyproxy-name>`); Auspex stores it as the source
log name and does not interpret it.

### Excluding a route

All entries in `matches` must hold for an entry to be logged. To stop logging
one HTTP or gRPC route, add a negated prefix on its route name, which has the form
`<kind>/<namespace>/<name>/rule/<i>/...`:

```yaml
- matches:
    - "xds.route_name.startsWith('httproute/') || xds.route_name.startsWith('grpcroute/')"
    - "!xds.route_name.startsWith('httproute/my-namespace/my-route/')"
```

A setting holds at most 10 `matches`.

### Headers that must never be logged

Never add `authorization`, `cookie` or `set-cookie` to `requestHeaders` or
`responseHeaders`. They carry credentials and session tokens, and Auspex
stores logged headers as they arrive.

### Buffering

Envoy Gateway does not expose the ALS buffer settings, so the Envoy defaults
apply: each Envoy worker buffers up to 16 KiB of entries or 1 s before it
sends them. Entries Envoy cannot send are dropped and counted in Envoy's
`logs_dropped` access log stat.

## JA3 fingerprints

Envoy records a TLS client's JA3 fingerprint only when fingerprinting is
enabled on the listener. `clienttrafficpolicy-ja3.yaml` enables it with
`spec.tls.fingerprints: [JA3]`. Envoy Gateway applies only the oldest
`ClientTrafficPolicy` that targets a Gateway and marks later ones as
conflicted, so if one already targets your Gateway, merge `spec.tls` into it
instead of applying a second policy. Set `targetRefs` to your Gateway.
