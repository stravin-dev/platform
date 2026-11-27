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
 && CGO_ENABLED=0 go build -trimpath -o /out/stravin-web ./cmd/stravin-web

FROM node:22-alpine AS web-builder
WORKDIR /src/web
RUN corepack enable && corepack prepare pnpm@12.14.0 --activate
COPY web/package.json web/pnpm-lock.yaml web/pnpm-workspace.yaml web/tsconfig.base.json ./
COPY web/apps/shell/package.json ./apps/shell/
COPY web/packages/ui/package.json ./packages/ui/
COPY web/packages/review/package.json ./packages/review/
COPY web/packages/settings/package.json ./packages/settings/
RUN pnpm install --frozen-lockfile
COPY web/ ./
RUN pnpm build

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

FROM base AS web
WORKDIR /app
COPY --from=builder /out/stravin-web /usr/local/bin/stravin-web
COPY --from=web-builder /src/web/apps/shell/dist /app/web/apps/shell/dist
EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/stravin-web"]
