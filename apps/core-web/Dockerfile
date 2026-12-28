FROM node:22-alpine AS builder
WORKDIR /workspace
COPY proto ./proto
COPY cartridges ./cartridges
COPY apps/core-web ./apps/core-web
WORKDIR /workspace/apps/core-web
ENV NEXT_TELEMETRY_DISABLED=1
RUN npm ci && npm run build

FROM node:22-alpine AS runner
RUN apk add --no-cache git curl wget ca-certificates tzdata && \
    addgroup -g 10001 -S synapse && \
    adduser -u 10001 -S -D -H -G synapse -h /var/lib/synapse -s /sbin/nologin synapse
WORKDIR /app
ENV HOME=/var/lib/synapse
ENV NODE_ENV=production
ENV NEXT_TELEMETRY_DISABLED=1
ENV PORT=3000
ENV HOSTNAME=0.0.0.0
ENV SYNAPSE_DATA_DIR=/var/lib/synapse
ENV SYNAPSE_VAULT_DIR=/var/lib/synapse/projects
ENV SYNAPSE_CARTRIDGES_DIR=/app/cartridges
COPY --from=builder /workspace/cartridges ./cartridges
COPY --from=builder /workspace/apps/core-web/.next/standalone ./
COPY --from=builder /workspace/apps/core-web/.next/static ./.next/static
RUN mkdir -p /var/lib/synapse/projects /app/.next/cache && \
    chmod 0755 /app/.next && \
    chmod 0700 /var/lib/synapse /var/lib/synapse/projects /app/cartridges /app/.next/cache && \
    chown -R 10001:10001 /var/lib/synapse /app/cartridges /app/.next/cache
VOLUME ["/var/lib/synapse"]
EXPOSE 3000
HEALTHCHECK --interval=15s --timeout=5s --start-period=10s --retries=3 \
  CMD wget -qO- http://127.0.0.1:3000/api/health || exit 1
USER 10001:10001
CMD ["node", "server.js"]
