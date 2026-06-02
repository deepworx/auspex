# Auspex
A high-throughput Envoy ALS access log pipeline with Geo, ASN, and Kubernetes enrichment, writing to ClickHouse for security analytics.

Auspex ingests access logs from Envoy and Envoy Gateway via the ALS gRPC protocol, enriches them with geographic, ASN, threat intelligence, and Kubernetes metadata, and ships them to ClickHouse and Loki for analytics and investigation.
