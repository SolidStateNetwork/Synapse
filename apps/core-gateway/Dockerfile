FROM golang:1.27.5-alpine AS builder
WORKDIR /src
COPY go.work ./go.work
COPY go.mod go.sum ./
COPY proto ./proto
COPY internal ./internal
COPY agents/axon ./agents/axon
COPY apps/core-gateway ./apps/core-gateway
RUN CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -C agents/axon -ldflags="-s -w" -o /out/axon-linux-amd64 ./cmd/axon
RUN CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -C agents/axon -ldflags="-s -w" -o /out/axon-linux-arm64 ./cmd/axon
RUN CGO_ENABLED=0 GOOS=linux go build -C apps/core-gateway -ldflags="-s -w" -o /out/core-gateway .

FROM alpine:3.20
RUN apk add --no-cache ca-certificates tzdata wget curl && \
    addgroup -g 10001 -S synapse && \
    adduser -u 10001 -S -D -H -G synapse -h /var/lib/synapse -s /sbin/nologin synapse
WORKDIR /app
ENV HOME=/var/lib/synapse
COPY --from=builder /out/core-gateway /usr/local/bin/core-gateway
COPY --from=builder /out/axon-linux-amd64 /usr/local/bin/axon-linux-amd64
COPY --from=builder /out/axon-linux-arm64 /usr/local/bin/axon-linux-arm64
RUN mkdir -p /var/lib/synapse/projects /app/bin && \
    cp /usr/local/bin/axon-linux-amd64 /app/bin/axon-linux-amd64 && \
    cp /usr/local/bin/axon-linux-arm64 /app/bin/axon-linux-arm64 && \
    chmod 0755 /usr/local/bin/core-gateway /usr/local/bin/axon-linux-amd64 /usr/local/bin/axon-linux-arm64 /app/bin/axon-linux-amd64 /app/bin/axon-linux-arm64 && \
    chmod 0700 /var/lib/synapse /var/lib/synapse/projects && \
    chown -R 10001:10001 /var/lib/synapse
VOLUME ["/var/lib/synapse"]
EXPOSE 8081 8082 8443
HEALTHCHECK --interval=10s --timeout=5s --start-period=5s --retries=3 \
  CMD wget -qO- http://127.0.0.1:8081/healthz || exit 1
USER 10001:10001
ENTRYPOINT ["/usr/local/bin/core-gateway"]
