# Safeguard Customization Guide

This repository tracks its upstream baseline as `upstream/main` (the pre-rename upstream repository).
The prior Rust implementation is archived on branch `archive/rust-v1` and tag `rust-v1-final`.

## Upstream Sync Workflow

Keep `main` cleanly mergeable with upstream security patches:

```bash
git fetch upstream main
git merge upstream/main
```

Never directly rewrite `agent/`, `sandbox/`, `intercept/`, or core server files unless strictly required.

## Three-Tier Customization Boundary

1. **L1 — Zero-Code Extensions (Preferred)**
   - Custom skills live under `skills/<name>/SKILL.md` (currently 21 custom skills alongside 14 upstream built-in skills).
   - Single-step tools/scripts belong in the SAFEGUARD Web UI (**Tools** / **Custom Tools**) rather than core Go code.
2. **L2 — External MCP Services**
   - Deterministic verification (such as the V2 YAML/Rust credential & service verifiers from `archive/rust-v1`) and asset-mapping integrations (FOFA / Shodan) should be exposed as standalone MCP servers registered in **System → MCP**, keeping core SAFEGUARD untouched.
3. **L3 — Minimal Isolated Core Patches (Last Resort)**
   - Any unavoidable backend/frontend customizations must live in dedicated files (e.g., `server/custom_*.go`, `web/src/custom/*`) with minimal hooks into upstream files.
   - `server/custom_scope_judge.go` (controlled independently via UI **Model fallback approval → Auto-review outbound scope** / `llm_judge_scope_review`, default `true`, with optional `SAFEGUARD_SCOPE_AI_REVIEW=0` kill-switch) synchronously reviews out-of-scope `network_access` requests through the configured `judge` model while keeping hard-deny IPs and operator block rules ahead of AI review, allowing general tool fallback (`llm_judge_enabled`) to stay off.
   - `server/custom_execpriv_hardlink_unix.go` (3-line hook in `server/execpriv_unix.go`) skips already-executor-group-owned non-root hardlinks during the startup permission walk while preserving root-owned and cross-group hardlink refusal.
   - `sandbox` / `cmd/safeguard-runner` support `SAFEGUARD_WORKER_MEMORY_MB` (default `2048`, clamped `256..65536`) to tune per-task worker container memory limits without modifying core execution logic.
   - `server/custom_archive_filter.go` (enabled via `SAFEGUARD_ARCHIVE_SKIP_LARGE_ARTIFACTS=1`, size cap `SAFEGUARD_ARCHIVE_MAX_WORKSPACE_FILE_MB`, default `20`) excludes re-downloadable packages/archives/binaries, cloned `.git/objects` stores, and oversized files from task workspace archives while preserving DB snapshots, transcripts, spills, scripts, and reports.

## Privacy & Hardening Deployment Defaults

- **Source-only builds**: Build all 4 container images (`safeguard`, `safeguard-runner`, `safeguard-worker`, `safeguard-egress-proxy`) locally from source; do not pull third-party prebuilt registry images.
- **No optional `Dockerfile.mcp-rea`**: Do not build or attach `Dockerfile.mcp-rea` unless explicitly required.
- **No outbound update checks**: Keep `SAFEGUARD_UPDATE_CHECK` unset/empty.
- **Prompt-injection boundary on**: Keep `SAFEGUARD_UNTRUSTED_BOUNDARY` enabled (default).
- **Local context telemetry off**: Set `SAFEGUARD_CONTEXT_TELEMETRY=0` unless profiling prompt sizes locally.
- **Loopback binding**: Bind `SAFEGUARD_BIND_ADDR=127.0.0.1` behind a reverse proxy (Caddy) with `SAFEGUARD_TRUSTED_PROXIES=127.0.0.1/32,::1/128`.
