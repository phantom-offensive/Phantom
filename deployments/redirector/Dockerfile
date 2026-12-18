# Phantom C2 — Redirector image
# Stock caddy:alpine has no rate limiter; build Caddy with the
# caddy-ratelimit plugin so the redirector can throttle per client IP.

FROM caddy:2.11.2-builder-alpine AS builder
RUN xcaddy build --with github.com/mholt/caddy-ratelimit

FROM caddy:2.11.2-alpine
COPY --from=builder /usr/bin/caddy /usr/bin/caddy
