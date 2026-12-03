# syntax=docker/dockerfile:1

FROM --platform=$BUILDPLATFORM node:22-alpine AS web-builder
WORKDIR /web

RUN npm install -g pnpm@10
COPY web/package.json web/pnpm-lock.yaml ./
RUN pnpm install --frozen-lockfile

COPY web/ ./
RUN pnpm build

FROM --platform=$BUILDPLATFORM golang:1.26-alpine AS go-builder
WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

COPY . .
COPY --from=web-builder /web/dist ./web/dist

ARG TARGETOS
ARG TARGETARCH
ARG APP_VERSION=0.1.0
ARG AGENT_VERSION=v0.1.1
ARG BUILD_TIME=unknown
RUN CGO_ENABLED=0 GOOS=${TARGETOS:-linux} GOARCH=${TARGETARCH:-amd64} go build -tags embedweb -trimpath \
    -ldflags "-s -w -X github.com/alcorops/alcorops/internal/shared/version.Version=${APP_VERSION} -X github.com/alcorops/alcorops/internal/shared/version.BuildTime=${BUILD_TIME}" \
    -o /out/alcorops-server ./cmd/server && \
    CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath \
    -ldflags "-s -w -X github.com/alcorops/alcorops/internal/shared/version.Version=${AGENT_VERSION} -X github.com/alcorops/alcorops/internal/shared/version.BuildTime=${BUILD_TIME}" \
    -o /out/alcorops-agent-linux-amd64 ./cmd/agent && \
    CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath \
    -ldflags "-s -w -X github.com/alcorops/alcorops/internal/shared/version.Version=${AGENT_VERSION} -X github.com/alcorops/alcorops/internal/shared/version.BuildTime=${BUILD_TIME}" \
    -o /out/alcorops-agent-linux-arm64 ./cmd/agent && \
    for arch in amd64 arm64; do \
      printf '%s\n%s\n' "${AGENT_VERSION}" "${BUILD_TIME}" > "/out/alcorops-agent-linux-${arch}.version"; \
    done

FROM alpine:3.21
ARG TARGETARCH
RUN apk add --no-cache ca-certificates tzdata
WORKDIR /app

COPY --from=go-builder /out/alcorops-server /usr/local/bin/alcorops-server
COPY --from=go-builder /out/alcorops-agent-linux-amd64 /usr/local/share/alcorops/alcorops-agent-linux-amd64
COPY --from=go-builder /out/alcorops-agent-linux-arm64 /usr/local/share/alcorops/alcorops-agent-linux-arm64
COPY --from=go-builder /out/alcorops-agent-linux-*.version /usr/local/share/alcorops/
RUN ln -sf "/usr/local/share/alcorops/alcorops-agent-linux-${TARGETARCH:-amd64}" /usr/local/share/alcorops/alcorops-agent && \
    mkdir -p /data

ENV ALCOROPS_LISTEN_ADDR=:8080 \
    ALCOROPS_DB_PATH=/data/alcorops.db \
    ALCOROPS_AGENT_BINARY=/usr/local/share/alcorops/alcorops-agent \
    TZ=Asia/Shanghai

EXPOSE 8080
VOLUME ["/data"]

HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 \
  CMD wget -qO- http://127.0.0.1:8080/healthz >/dev/null || exit 1

ENTRYPOINT ["/usr/local/bin/alcorops-server"]
