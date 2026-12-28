# Stage 1: Build Static Axon Muscle Binary
FROM golang:1.27.5-alpine AS builder
WORKDIR /src
COPY go.work ./go.work
COPY go.mod go.sum ./
COPY proto ./proto
COPY internal ./internal
COPY agents/axon ./agents/axon
COPY apps/core-gateway ./apps/core-gateway
RUN CGO_ENABLED=0 GOOS=linux go build -C agents/axon -ldflags="-s -w -X main.version=v2.5.1" -o /out/axon ./cmd/axon

# Stage 2: Synapse Muscle Runtime Container
FROM alpine:3.20
RUN apk add --no-cache ca-certificates tzdata bash curl wget git python3 py3-pip sqlite procps psmisc iproute2 && \
    addgroup -g 10001 -S axon && \
    adduser -u 10001 -S -D -H -G axon -h /opt/axon -s /sbin/nologin axon
WORKDIR /opt/axon
ENV HOME=/opt/axon
COPY --from=builder /out/axon /usr/local/bin/axon
COPY containers/muscle/entrypoint.sh /usr/local/bin/entrypoint-muscle.sh
RUN chmod 0755 /usr/local/bin/axon /usr/local/bin/entrypoint-muscle.sh && \
    mkdir -p /etc/axon /opt/axon/workspaces /var/lib/axon/updater && \
    chmod 0700 /etc/axon /opt/axon /opt/axon/workspaces /var/lib/axon /var/lib/axon/updater && \
    chown -R 10001:10001 /etc/axon /opt/axon /var/lib/axon

VOLUME ["/etc/axon", "/opt/axon/workspaces"]
HEALTHCHECK --interval=15s --timeout=5s --start-period=10s --retries=3 \
  CMD /usr/local/bin/axon status --config-dir /etc/axon >/dev/null 2>&1 || exit 1
USER 10001:10001
ENTRYPOINT ["/usr/local/bin/entrypoint-muscle.sh"]
