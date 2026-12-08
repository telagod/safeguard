# syntax=docker/dockerfile:1.7

# Stage 1: Build and embed React/Vite Web Console
FROM oven/bun:1-debian AS console-builder
WORKDIR /src
RUN apt-get update && apt-get install -y --no-install-recommends nodejs ca-certificates \
    && rm -rf /var/lib/apt/lists/*
COPY web/package.json web/bun.lock* ./web/
RUN cd web && bun install --frozen-lockfile
COPY web ./web
RUN mkdir -p crates/safeguard-server/src && node web/build.mjs

# Stage 2: Build Rust single binary
FROM rust:1-bookworm AS rust-builder
WORKDIR /src
COPY Cargo.toml Cargo.lock ./
COPY crates ./crates
COPY verifiers ./verifiers
COPY --from=console-builder /src/crates/safeguard-server/console_dist ./crates/safeguard-server/console_dist
COPY --from=console-builder /src/crates/safeguard-server/src/console_assets.rs ./crates/safeguard-server/src/console_assets.rs
RUN --mount=type=cache,target=/usr/local/cargo/registry \
    --mount=type=cache,target=/src/target \
    cargo build --release --bin safeguard \
    && cp target/release/safeguard /usr/local/bin/safeguard

# Stage 3: Minimal production runtime
FROM debian:bookworm-slim AS runtime
RUN apt-get update && apt-get install -y --no-install-recommends \
      ca-certificates curl tini bubblewrap python3 git tar \
    && rm -rf /var/lib/apt/lists/*

WORKDIR /opt/safeguard
COPY --from=rust-builder /usr/local/bin/safeguard /usr/local/bin/safeguard
COPY skills /skills

RUN mkdir -p /data /skills

ENV SAFEGUARD_ADDR=0.0.0.0:8787 \
    SAFEGUARD_PROXY_ADDR=0.0.0.0:8788 \
    SAFEGUARD_DATA_DIR=/data \
    SAFEGUARD_SKILL_DIR=/skills \
    SAFEGUARD_IN_CONTAINER=1

EXPOSE 8787 8788
VOLUME ["/data", "/skills"]

HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 \
    CMD curl -fsS http://127.0.0.1:8787/api/v1/health || exit 1

ENTRYPOINT ["/usr/bin/tini", "--", "/usr/local/bin/safeguard"]
CMD ["serve"]
