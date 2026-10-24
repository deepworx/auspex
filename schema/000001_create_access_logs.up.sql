-- Enriched Access Logs. Assumes the Replicated database `auspex` and the
-- cluster `default` exist. Storage policy and database settings are left to
-- the warehouse operator.

CREATE TABLE auspex.access_logs_local
(
    -- Meta
    cluster                             LowCardinality(String) CODEC(ZSTD(1)),
    entry_type                          Enum8('http' = 1, 'tcp' = 2) CODEC(ZSTD(1)),
    timestamp                           DateTime64(3, 'UTC') CODEC(Delta, ZSTD(1)),
    duration_ms                         UInt32 CODEC(ZSTD(1)),
    upstream_ttfb_ms                    UInt32 CODEC(ZSTD(1)),

    -- Addresses (IPv4 stored IPv4-mapped)
    client_address                      IPv6 CODEC(ZSTD(1)),
    client_port                         UInt16 CODEC(ZSTD(1)),
    peer_address                        IPv6 CODEC(ZSTD(1)),
    peer_port                           UInt16 CODEC(ZSTD(1)),
    local_address                       IPv6 CODEC(ZSTD(1)),
    local_port                          UInt16 CODEC(ZSTD(1)),
    upstream_address                    IPv6 CODEC(ZSTD(1)),
    upstream_port                       UInt16 CODEC(ZSTD(1)),

    -- Geo/ASN (Client Address only)
    client_country                      LowCardinality(String) CODEC(ZSTD(1)),
    client_subdivision                  LowCardinality(String) CODEC(ZSTD(1)),
    client_city                         LowCardinality(String) CODEC(ZSTD(1)),
    client_latitude                     Float32 CODEC(ZSTD(1)),
    client_longitude                    Float32 CODEC(ZSTD(1)),
    client_accuracy_radius              UInt16 CODEC(ZSTD(1)),
    client_asn                          UInt32 CODEC(ZSTD(1)),
    client_as_org                       LowCardinality(String) CODEC(ZSTD(1)),

    -- HTTP
    protocol                            Enum8('' = 0, 'HTTP/1.0' = 1, 'HTTP/1.1' = 2, 'HTTP/2' = 3, 'HTTP/3' = 4, 'tcp' = 5) CODEC(ZSTD(1)),
    method                              LowCardinality(String) CODEC(ZSTD(1)),
    scheme                              LowCardinality(String) CODEC(ZSTD(1)),
    authority                           LowCardinality(String) CODEC(ZSTD(1)),
    path                                String CODEC(ZSTD(1)),
    query                               String CODEC(ZSTD(1)),
    user_agent                          LowCardinality(String) CODEC(ZSTD(1)),
    referer                             String CODEC(ZSTD(1)),
    forwarded_for                       String CODEC(ZSTD(1)),
    request_id                          String CODEC(ZSTD(1)),
    response_code                       UInt16 CODEC(ZSTD(1)),
    response_code_details               LowCardinality(String) CODEC(ZSTD(1)),
    request_headers                     Map(LowCardinality(String), String) CODEC(ZSTD(1)),
    response_headers                    Map(LowCardinality(String), String) CODEC(ZSTD(1)),

    -- Bytes (downstream side)
    bytes_received                      UInt64 CODEC(ZSTD(1)),
    bytes_sent                          UInt64 CODEC(ZSTD(1)),

    -- Outcome
    response_flags                      Array(LowCardinality(String)) CODEC(ZSTD(1)),
    upstream_transport_failure_reason   LowCardinality(String) CODEC(ZSTD(1)),
    downstream_transport_failure_reason LowCardinality(String) CODEC(ZSTD(1)),
    connection_termination_details      LowCardinality(String) CODEC(ZSTD(1)),
    access_log_type                     LowCardinality(String) CODEC(ZSTD(1)),
    upstream_attempts                   UInt8 CODEC(ZSTD(1)),

    -- TLS (downstream)
    tls_version                         LowCardinality(String) CODEC(ZSTD(1)),
    tls_cipher                          LowCardinality(String) CODEC(ZSTD(1)),
    tls_sni                             LowCardinality(String) CODEC(ZSTD(1)),
    tls_ja3                             LowCardinality(String) CODEC(ZSTD(1)),
    tls_peer_subject                    String CODEC(ZSTD(1)),
    tls_peer_issuer                     String CODEC(ZSTD(1)),
    tls_peer_uri_sans                   Array(String) CODEC(ZSTD(1)),

    -- Route and Log Source
    route_name                          LowCardinality(String) CODEC(ZSTD(1)),
    upstream_cluster                    LowCardinality(String) CODEC(ZSTD(1)),
    route_kind                          LowCardinality(String) CODEC(ZSTD(1)),
    route_namespace                     LowCardinality(String) CODEC(ZSTD(1)),
    route_name_short                    LowCardinality(String) CODEC(ZSTD(1)),
    source_node_id                      LowCardinality(String) CODEC(ZSTD(1)),
    source_node_cluster                 LowCardinality(String) CODEC(ZSTD(1)),
    source_log_name                     LowCardinality(String) CODEC(ZSTD(1)),

    -- Dynamic metadata, flattened to <filter>.<key>
    dynamic_metadata                    Map(LowCardinality(String), String) CODEC(ZSTD(1)),

    -- Downstream Workload
    downstream_kind                     Enum8('none' = 1, 'pod' = 2, 'node' = 3, 'unresolved' = 4, 'external' = 5) CODEC(ZSTD(1)),
    downstream_namespace                LowCardinality(String) CODEC(ZSTD(1)),
    downstream_pod                      LowCardinality(String) CODEC(ZSTD(1)),
    downstream_node                     LowCardinality(String) CODEC(ZSTD(1)),
    downstream_owner_kind               LowCardinality(String) CODEC(ZSTD(1)),
    downstream_owner_name               LowCardinality(String) CODEC(ZSTD(1)),
    downstream_pod_labels               Map(LowCardinality(String), String) CODEC(ZSTD(1)),
    downstream_namespace_labels         Map(LowCardinality(String), String) CODEC(ZSTD(1)),

    -- Upstream Workload
    upstream_kind                       Enum8('none' = 1, 'pod' = 2, 'node' = 3, 'unresolved' = 4, 'external' = 5) CODEC(ZSTD(1)),
    upstream_namespace                  LowCardinality(String) CODEC(ZSTD(1)),
    upstream_pod                        LowCardinality(String) CODEC(ZSTD(1)),
    upstream_node                       LowCardinality(String) CODEC(ZSTD(1)),
    upstream_owner_kind                 LowCardinality(String) CODEC(ZSTD(1)),
    upstream_owner_name                 LowCardinality(String) CODEC(ZSTD(1)),
    upstream_pod_labels                 Map(LowCardinality(String), String) CODEC(ZSTD(1)),
    upstream_namespace_labels           Map(LowCardinality(String), String) CODEC(ZSTD(1)),

    -- Gateway Workload
    gateway_kind                        Enum8('none' = 1, 'pod' = 2, 'node' = 3, 'unresolved' = 4, 'external' = 5) CODEC(ZSTD(1)),
    gateway_namespace                   LowCardinality(String) CODEC(ZSTD(1)),
    gateway_pod                         LowCardinality(String) CODEC(ZSTD(1)),
    gateway_node                        LowCardinality(String) CODEC(ZSTD(1)),
    gateway_owner_kind                  LowCardinality(String) CODEC(ZSTD(1)),
    gateway_owner_name                  LowCardinality(String) CODEC(ZSTD(1)),
    gateway_pod_labels                  Map(LowCardinality(String), String) CODEC(ZSTD(1)),
    gateway_namespace_labels            Map(LowCardinality(String), String) CODEC(ZSTD(1)),

    -- Skip index sizes are first guesses, to be tuned against real data.
    INDEX idx_client_address client_address TYPE bloom_filter(0.01) GRANULARITY 1,
    INDEX idx_request_id request_id TYPE bloom_filter(0.01) GRANULARITY 1,
    INDEX idx_authority authority TYPE bloom_filter(0.01) GRANULARITY 1,
    INDEX idx_path path TYPE ngrambf_v1(3, 65536, 2, 0) GRANULARITY 1,
    INDEX idx_user_agent user_agent TYPE ngrambf_v1(3, 65536, 2, 0) GRANULARITY 1
)
ENGINE = ReplicatedMergeTree()
PARTITION BY toDate(timestamp)
ORDER BY (cluster, toStartOfHour(timestamp), client_asn, client_address, timestamp)
TTL toDate(timestamp) + INTERVAL 14 DAY
SETTINGS ttl_only_drop_parts = 1;

CREATE TABLE auspex.access_logs AS auspex.access_logs_local
ENGINE = Distributed('default', 'auspex', 'access_logs_local', cityHash64(client_address, client_port, timestamp));
