# Stravin Platform

Unified monorepo for Stravin upper-platform services (`stravin-auth`, `stravin-review`, `stravin-web`), canonical `buf` Protobuf/ConnectRPC contracts, Geo-Ready PostgreSQL migrations, and the React 19 + Tailwind CSS web workspace.

## Layout

- `proto/`: Canonical Protobuf + ConnectRPC schemas (`stravin/common/v1`, `stravin/auth/v1`, `stravin/review/v1`).
- `pkg/`: Shared Go libraries (`id`, `tenant`, `db`, `events`, `telemetry`).
- `cmd/`: Platform service entrypoints (`stravin-auth`, `stravin-review`, `stravin-web`, `stravin-migrate`).
- `migrations/`: Per-service Geo-Ready PostgreSQL migrations (`auth/`, `review/`).
- `web/`: `pnpm` + Vite + React 19 + TypeScript + Tailwind CSS workspace (`apps/shell`, `packages/ui`, `packages/review`, `packages/settings`).
- `docker-compose.yml`: Local stack (PostgreSQL 17 + platform services) linking to `stravin-dev/core` (`core_stravin-net`).

## Common Commands

```sh
make test          # go test -race -cover ./... (includes Geo-Ready SQL guardrails)
make lint          # golangci-lint run ./...
make web-typecheck # pnpm --dir web typecheck
make web-build     # pnpm --dir web build
make up            # docker compose up -d --build
```
