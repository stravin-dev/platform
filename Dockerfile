# syntax=docker/dockerfile:1

FROM golang:1.26-alpine AS builder
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd/ ./cmd/
COPY internal/ ./internal/
COPY pkg/ ./pkg/
COPY migrations/ ./migrations/

RUN CGO_ENABLED=0 go build -trimpath -o /out/stravin-auth ./cmd/stravin-auth \
 && CGO_ENABLED=0 go build -trimpath -o /out/stravin-review ./cmd/stravin-review \
 && CGO_ENABLED=0 go build -trimpath -o /out/stravin-run ./cmd/stravin-run \
 && CGO_ENABLED=0 go build -trimpath -o /out/stravin-gate ./cmd/stravin-gate \
 && CGO_ENABLED=0 go build -trimpath -o /out/stravin-runner ./cmd/stravin-runner \
 && CGO_ENABLED=0 go build -trimpath -o /out/stravin-webhooks ./cmd/stravin-webhooks \
 && CGO_ENABLED=0 go build -trimpath -o /out/stravin-notify ./cmd/stravin-notify \
 && CGO_ENABLED=0 go build -trimpath -o /out/stravin-index ./cmd/stravin-index \
 && CGO_ENABLED=0 go build -trimpath -o /out/stravin-web ./cmd/stravin-web

FROM alpine:3.21 AS base
RUN apk add --no-cache ca-certificates wget

FROM base AS auth
COPY --from=builder /out/stravin-auth /usr/local/bin/stravin-auth
EXPOSE 8081
ENTRYPOINT ["/usr/local/bin/stravin-auth"]

FROM base AS review
COPY --from=builder /out/stravin-review /usr/local/bin/stravin-review
EXPOSE 8082
ENTRYPOINT ["/usr/local/bin/stravin-review"]

FROM base AS run
COPY --from=builder /out/stravin-run /usr/local/bin/stravin-run
EXPOSE 8083
ENTRYPOINT ["/usr/local/bin/stravin-run"]

FROM base AS gate
COPY --from=builder /out/stravin-gate /usr/local/bin/stravin-gate
EXPOSE 8084
ENTRYPOINT ["/usr/local/bin/stravin-gate"]

FROM base AS runner
RUN apk add --no-cache git docker-cli
COPY --from=builder /out/stravin-runner /usr/local/bin/stravin-runner
ENTRYPOINT ["/usr/local/bin/stravin-runner"]

FROM base AS runner-job
RUN apk add --no-cache git bash python3 py3-pip \
 && pip3 install --no-cache-dir --break-system-packages pre-commit \
 && pre-commit --version \
 && mkdir -p /workspace
WORKDIR /workspace

FROM base AS webhooks
COPY --from=builder /out/stravin-webhooks /usr/local/bin/stravin-webhooks
EXPOSE 8085
ENTRYPOINT ["/usr/local/bin/stravin-webhooks"]

FROM base AS notify
COPY --from=builder /out/stravin-notify /usr/local/bin/stravin-notify
EXPOSE 8086
ENTRYPOINT ["/usr/local/bin/stravin-notify"]

FROM base AS index
COPY --from=builder /out/stravin-index /usr/local/bin/stravin-index
EXPOSE 8087
ENTRYPOINT ["/usr/local/bin/stravin-index"]

FROM node:22-slim AS web-builder
WORKDIR /src/web
RUN npm install -g pnpm@12.14.0 && pnpm --version
COPY web/package.json web/pnpm-lock.yaml web/pnpm-workspace.yaml web/tsconfig.base.json ./
COPY web/apps/shell/package.json ./apps/shell/
COPY web/packages/ui/package.json ./packages/ui/
COPY web/packages/review/package.json ./packages/review/
COPY web/packages/run/package.json ./packages/run/
COPY web/packages/gate/package.json ./packages/gate/
COPY web/packages/index-client/package.json ./packages/index-client/
COPY web/packages/settings/package.json ./packages/settings/
COPY web/packages/profiles/package.json ./packages/profiles/
COPY web/packages/code/package.json ./packages/code/
RUN pnpm install --frozen-lockfile
COPY web/ ./
RUN pnpm build

FROM base AS web
WORKDIR /app
COPY --from=builder /out/stravin-web /usr/local/bin/stravin-web
COPY --from=web-builder /src/web/apps/shell/dist /app/web/apps/shell/dist
EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/stravin-web"]
