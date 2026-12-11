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
   - `sandbox/custom_metrics.go` (1-line route hook in `sandbox/runner.go` for `GET /v1/metrics` via optional `MetricsBackend`) exposes live runner-managed Docker container CPU/memory/PID telemetry using `one-shot=true` stats and a weak-keyed CPU delta cache.
   - `server/custom_perf_monitor.go`, `server/custom_perf_linux.go`, `server/custom_perf_other.go` collect host CPU/load/memory/swap/disk/cgroup metrics, Go runtime stats, and runner container stats on a 5s loop with a 60-sample (5-minute) ring buffer, exposed via `GET /api/system/metrics`.
   - `server/custom_worker_autoscaler.go` (minimal hooks in `server/engine.go`, `server/server.go`, and `server/task_llm.go`) provides default-on dynamic per-task worker autoscaling (`worker_scale_mode="auto"`, bounds `1..8`, configurable cap up to `128`, `CPU < 80%`, `Mem < 85%`) driven by LLM `rate_per_second`/`rate_per_minute`, 429/circuit-breaker backoff, and host pressure with I/O-bound concurrency budgets (`20 × cores` / `availMB / 48`), adaptive burst ramp, graceful scale-down (never cancelling in-flight intents), `PidsLimit=1024`/`256`, and a `fixed` fallback toggle in System Settings.
   - `web/src/custom/server-perf-panel.tsx` (mounted in `web/src/app/(main)/dashboard/page.tsx`) renders live server resource telemetry, 5-minute trend charts, per-task worker autoscaling state, and sandbox container metrics.
   - `db/custom_token_usage.go`, `server/custom_token_usage.go` (`GET /api/tokens/usage/overview` with 10s bounded cache via 1-line hook in `server/server.go`), and `web/src/custom/token-usage-panel.tsx` replace the legacy dashboard token dual-source view (`activity` vs `llm_usage`) with a unified `llm_usage`-only analytics panel featuring 4 KPI tiles (total tokens, active spend, prompt cache efficiency, call volume & latency), hourly/daily stacked charts (`24h`/`7d`/`30d`/`3mo`/`1y`/`All`, incl./excl. cache), and role/model/profile breakdown tabs.
   - `web/public/logo.{svg,png,webp}`, `web/src/app/{icon.png,favicon.ico}` replace the brand logo and favicon with the custom geometric blue-cyan SAFEGUARD shield+S emblem.
   - `traffic/traffic.go` (`SetUpstreamProxyPicker` / `resolveUpstreamProxy`), `db/custom_proxy_pool_check.go` (`RecordProxyPoolCheck`), and `server/custom_proxy_rotation.go` (minimal hooks in `server/server.go` and `server/proxy_pool.go`) add multi-IP proxy pool health checks (`POST /api/proxy-pool/{id}/check`, `POST /api/proxy-pool/check-all`), manual rotation (`POST /api/proxy-pool/rotate`), timed interval rotation (`proxy_pool_rotate_mode="interval"`), and per-request MITM round-robin upstream rotation (`proxy_pool_rotate_mode="per_request"`), exposed alongside categorized settings in `web/src/app/(main)/system/settings/{page,proxy-network-section}.tsx`.
   - `sandbox/custom_upstream_proxy.go`, `agent/custom_proxy_guard.go`, and `enrich/custom_proxy_isolation.go` (with coordinated fail-closed hooks in `traffic/{traffic,socks5,transparent}.go`, `sandbox/{proxy,runner,client,docker}.go`, `cmd/safeguard-egress-proxy/main.go`, `agent/{cancelcause,sandbox,webfetch}.go`, `enrich/enrich.go`, and `server/{custom_proxy_rotation,proxy_pool,customtool,manager,engine,task_control,workspace,server}.go`) enforce strict proxy IP isolation across both sandbox containers and panel tools: per-task `safeguard-egress-proxy` routes outbound HTTP/CONNECT/SOCKS5 traffic through `global_proxy` / `proxy_pool` via runner-synced `upstream-proxy.json` (while preserving `EgressPolicy` allowlists and denying `/app/data/egress-audit` in `server/workspace.go`), and whenever all configured proxies are unavailable (including HTTP 407), all outbound requests, `enrich`, `WebFetch`, `Bash`, task creation/resume, and rotation fail closed and pause active tasks with zero direct-connection fallback.
   - Performance & resource efficiency layer (`cmd/safeguard-exec-wrap/main.go`, `Dockerfile.slim`, `Dockerfile.worker`, `Dockerfile.runner`, `Dockerfile.egress-proxy`, `db/custom_agent_cache.go`, `sandbox/{custom_perf_tuning,custom_metrics,custom_dns_cache,policy,custom_upstream_proxy}.go`, `db/db.go`, `server/{custom_perf_monitor,custom_worker_autoscaler,custom_artifact_gc,custom_db_maintenance}.go`, `agent/custom_worker_efficiency.go`): cleans up orphaned process groups on normal exec exit, switches the default sandbox panel build in `docker-compose.yml` (`SAFEGUARD_DOCKERFILE:-Dockerfile.slim`) to `Dockerfile.slim` (retaining `safeguard`, `bash`, `ripgrep`, Node 22, and pinned `@playwright/mcp` + Chromium while dropping ~6.3 GB of non-sandbox host tools), moves `Dockerfile.runner` and `Dockerfile.egress-proxy` onto pinned `alpine:3.21`, ships `ripgrep` (`rg`) + `python3-requests` + `python3-urllib3` + pinned `ffuf`/`httpx` in `safeguard-worker` (omitting shadowed stock apt `nmap`), caches hot `agents`/`settings` rows with write invalidation and skips DB resolution for paused/terminal tasks, adds 30s bounded DNS caching (`EgressPolicy`) and pooled upstream HTTP proxy transports alongside 10 MiB rotating `egress.jsonl` logs (`SAFEGUARD_EGRESS_LOG_MAX_MB`), caches verified sandbox container/proxy state and `/info` metadata, supports `SAFEGUARD_WORKER_CPUS` / `SAFEGUARD_PROXY_CPUS` and idle worker reaping (`SAFEGUARD_WORKER_IDLE_SEC`), bounds PostgreSQL pool idle connections (`SAFEGUARD_PG_MAX_OPEN_CONNS` / `SAFEGUARD_PG_MAX_IDLE_CONNS`), throttles runner metrics polling (15s), allocates worker capacity dynamically by `open+running` intent demand with instant planner-to-worker wakeup, prunes settled `intercept_pending` history (`SAFEGUARD_DB_RETENTION_DAYS`) and oversized disposable temp artifacts (`SAFEGUARD_INTENT_CLEANUP_MB`), and enables `SAFEGUARD_CACHE_PREFIX=1` by default in `docker-compose.yml`.

## Privacy & Hardening Deployment Defaults

- **Source-only builds**: Build all 4 container images (`safeguard`, `safeguard-runner`, `safeguard-worker`, `safeguard-egress-proxy`) locally from source; do not pull third-party prebuilt registry images.
- **No optional `Dockerfile.mcp-rea`**: Do not build or attach `Dockerfile.mcp-rea` unless explicitly required.
- **No outbound update checks**: Keep `SAFEGUARD_UPDATE_CHECK` unset/empty.
- **Prompt-injection boundary on**: Keep `SAFEGUARD_UNTRUSTED_BOUNDARY` enabled (default).
- **Local context telemetry off**: Set `SAFEGUARD_CONTEXT_TELEMETRY=0` unless profiling prompt sizes locally.
- **Loopback binding**: Bind `SAFEGUARD_BIND_ADDR=127.0.0.1` behind a reverse proxy (Caddy) with `SAFEGUARD_TRUSTED_PROXIES=127.0.0.1/32,::1/128`.
