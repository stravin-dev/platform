# Production Transport & HNDL Hardening Posture

## 1. Pod-to-Pod HNDL Defense

Classical kernel WireGuard (`X25519`) alone does not protect against Harvest-Now, Decrypt-Later (HNDL) attacks on recorded pod-to-pod traffic. Production deployments must protect sensitive internal links (`stravin-edge <-> stravin-node`, `stravin-review`/`stravin-run`/`stravin-index`/`stravin-web` -> `stravin-node`, `stravin-auth`, `stravin-webhooks`, and OTLP collectors) with either:

1. **Application-layer SPIFFE TLS 1.3 mTLS with `X25519MLKEM768` (recommended):** All Stravin Go 1.26 services enforce `MinVersion: tls.VersionTLS13` and leave `CurvePreferences` at Go's default, which negotiates hybrid post-quantum `X25519MLKEM768` first.
2. **Post-Quantum Pre-Shared Key (PQ-PSK) WireGuard** when available in the cluster CNI, layered alongside TLS 1.3 mTLS for sensitive RPCs.

### Required Production Environment Variables

Never set `STRAVIN_GRPC_ALLOW_INSECURE=true` or `OTEL_EXPORTER_OTLP_INSECURE=true` in production. Both transports fail closed when TLS credentials are missing.

| Transport | Variables | Default / Behavior |
| :--- | :--- | :--- |
| Internal gRPC (`stravin-review`, `stravin-run`, `stravin-index`, `stravin-web` -> `stravin-node`) | `STRAVIN_GRPC_TLS_CA`, `STRAVIN_GRPC_TLS_CERT`, `STRAVIN_GRPC_TLS_KEY`, `STRAVIN_GRPC_TLS_SERVER_NAME` | Fails closed unless TLS 1.3 credentials are configured (or `STRAVIN_GRPC_ALLOW_INSECURE=true` in local dev). |
| OTLP Telemetry (`pkg/telemetry`) | `OTEL_EXPORTER_OTLP_ENDPOINT=https://...`, `OTEL_EXPORTER_OTLP_CERTIFICATE`, `OTEL_EXPORTER_OTLP_CLIENT_CERTIFICATE`, `OTEL_EXPORTER_OTLP_CLIENT_KEY`, `STRAVIN_OTLP_TLS_SERVER_NAME` | Uses TLS 1.3 (`X25519MLKEM768`) by default; rejects `http://` unless `OTEL_EXPORTER_OTLP_INSECURE=true` in local dev. |
| HTTP Server Header Buffers (all platform services) | `STRAVIN_HTTP_MAX_HEADER_BYTES` | Defaults to `65536` (64 KiB); enforces a hard floor of `>= 32768` (32 KiB) for ML-DSA-65/87 tokens. |

## 2. Production Ingress Verification

- **Hybrid PQC KEX:** Configure the L7 ingress / edge proxy (`deploy/production/ingress-pqc.yaml`) for TLS 1.3 with `X25519MLKEM768` preferred first, and verify live with `openssl s_client -connect <host>:443 -tls1_3 -groups X25519MLKEM768`.
- **Header Buffers (`>= 32 KB`):** Keep L7 ingress/proxy client and upstream header buffers at `>= 32 KB` (`32k`–`64k`) so ML-DSA-65/87 `Authorization: Bearer` headers and Gate Merge Tokens (~5–11 KB) are never rejected with `431 Request Header Fields Too Large` or `400 Bad Request`.
- **OTLP Collector:** Deploy `deploy/production/platform-otel-collector.yaml` with `tls.min_version: "1.3"` and `tls.insecure: false` on both receivers and exporters.
