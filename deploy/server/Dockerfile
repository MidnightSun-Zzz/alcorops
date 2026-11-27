# syntax=docker/dockerfile:1

FROM golang:1.26-alpine AS builder
WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

COPY . .
ARG TARGETOS
ARG TARGETARCH
ARG APP_VERSION=0.1.0
ARG BUILD_TIME=unknown
RUN CGO_ENABLED=0 GOOS=${TARGETOS:-linux} GOARCH=${TARGETARCH:-amd64} go build -trimpath \
    -ldflags "-s -w -X github.com/alcorops/alcorops/internal/shared/version.Version=${APP_VERSION} -X github.com/alcorops/alcorops/internal/shared/version.BuildTime=${BUILD_TIME}" \
    -o /out/alcorops-server ./cmd/server

FROM alpine:3.21
RUN apk add --no-cache ca-certificates tzdata
WORKDIR /app

COPY --from=builder /out/alcorops-server /usr/local/bin/alcorops-server
RUN mkdir -p /data

ENV ALCOROPS_LISTEN_ADDR=:8080 \
    ALCOROPS_DB_PATH=/data/alcorops.db \
    TZ=Asia/Shanghai

EXPOSE 8080
VOLUME ["/data"]

HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 \
  CMD wget -qO- http://127.0.0.1:8080/healthz >/dev/null || exit 1

ENTRYPOINT ["/usr/local/bin/alcorops-server"]
