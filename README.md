<div align="center">

<img src="web/public/logo.svg" width="84" alt="SAFEGUARD logo" />

# SAFEGUARD

**Autonomous assessment that keeps its receipts.**


Self-hosted multi-agent security assessment. A planner explores, workers run real tools,
and every finding stays bound to the assets and HTTP traffic that prove it.

[![Release](https://badgen.net/github/release/telagod/safeguard?label=release&color=6b34db)](https://github.com/telagod/safeguard/releases)
[![License](https://img.shields.io/github/license/telagod/safeguard?color=6b34db)](LICENSE)
[![X](web/public/x-badge.svg)](https://x.com/racem_m3lm)
[![CI](https://github.com/telagod/safeguard/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/telagod/safeguard/actions/workflows/ci.yml)
[![Go](https://img.shields.io/github/go-mod/go-version/telagod/safeguard?color=6b34db)](go.mod)
[![Discord](https://img.shields.io/badge/Discord-join%20the%20server-5865F2?logo=discord&logoColor=white)](https://discord.gg/VKyvMTcgXh)

[Quick start](#quick-start) · [Install guide](INSTALL.md) · [Screenshots](#screenshots) · [How it works](#how-it-works) · [Installation](#installation) · [Configuration](#configuration) · [Security](SECURITY.md)

[![Join us on Discord](https://img.shields.io/badge/JOIN%20US%20ON-DISCORD-5865F2?style=for-the-badge&logo=discord&logoColor=white)](https://discord.gg/VKyvMTcgXh) [![Follow me on X](web/public/x-badge-big.svg)](https://x.com/racem_m3lm)

</div>

---

SAFEGUARD is a self-hosted, LLM-driven assessment platform. It is not a chat wrapper around
a scanner: a planner splits a goal into intents, workers execute them with real tools, and the
results are written back into **two linked graphs**: one for what you know about the destination, one
for how the test is progressing. Every finding can carry the captured request and response that
justify it, and every autonomous action passes through scope rules, approval gates and budgets.

- **It explores, it doesn't chat.** Goal decomposition, intent dispatch, worker execution and
  write-back form a closed loop that keeps advancing until the goal is proven.
- **Two graphs, one audit trail.** The shared asset graph says *what exists*; the per-task
  exploration graph says *what was tried, what it produced, and why*. Anchors link the two.
- **Findings with evidence.** A recording MITM proxy and a browser extension capture real traffic;
  findings, evidence quotes and retests are tied to the exact request/response.
- **Autonomy with brakes.** Human-in-the-loop approvals, argv-prefix rules, scope/deny gates,
  token and turn budgets, a destination noise governor, and prompt-injection framing on tool output.
- **Self-hosted and model-agnostic.** A Go panel with the Next.js UI embedded, PostgreSQL,
  a runner for task execution and your choice of model provider.

---

> **Installing SAFEGUARD for the first time?** [INSTALL.md](INSTALL.md) has the three-command Docker
> setup, the first login with the setup token, and fixes for the most common installation errors.

## Quick start

Use these steps for a **new installation**. For an existing deployment, follow
[Updating and upgrading](#updating-and-upgrading) first. This checkout defaults to a
single active panel and runner. Strict workers need protocol 3, Linux Landlock
ABI 3 or later and procfs mount information.
Read the [sandbox requirements](docs/SANDBOX.md) before choosing a host.

```bash
git clone https://github.com/telagod/safeguard.git
cd SAFEGUARD
cp .env.example .env            # set POSTGRES_PASSWORD, SAFEGUARD_RUNNER_TOKEN (and optionally an LLM key)
docker compose build safeguard safeguard-runner
docker compose --profile build-only build safeguard-worker safeguard-egress-proxy
docker compose up -d            # starts PostgreSQL, the panel and the runner
```

The `safeguard-worker` and `safeguard-egress-proxy` images are build-only services: the runner
instantiates them per task from the Docker socket, and a plain `docker compose up -d --build`
does not build them, so the first task of a fresh install would fail with
`No such image: safeguard-egress-proxy:local` (#900).

Open **http://localhost:8787**. On the first visit `/setup` asks for the one-time setup token
printed at startup:

```bash
docker compose logs safeguard | grep "Setup token"
```

> **On Docker Desktop for Windows or macOS**, use the Desktop overlay for workspace ownership checks.
> Run the two build commands above, then start with
> `docker compose -f docker-compose.yml -f docker-compose.desktop.yml up -d`. Without it the
> `safeguard` container crash-loops on the isolation self-test. See
> [Docker Desktop on Windows and macOS](#docker-desktop-on-windows-and-macos).

> Multi-arch release images (`linux/amd64`, `linux/arm64`) are published to GitHub Container
> Registry at `ghcr.io/telagod/safeguard`; `0.7.1` and later pull anonymously. For pulling the
> prebuilt image and all other installation paths (script, binaries, source, release archives),
> see [Installation](#installation).

---

## Multi-provider workers

In **System → LLM**, configure the profiles you want to use. In **System → Settings**,
set the concurrent worker count to at least **2** before starting a task (the count
applies to subsequently started tasks). In **System → Agents → Worker**, leave the
model set to follow the task; a fixed Worker model takes precedence over rotation.

When creating a task, select both profiles in **LLM config chain**, arrange their
order, and enable **Enable multi-LLM worker rotation**. For an existing task, open
its LLM config control, change the switch or profile order, and save.

Rotation assigns successive worker intents A, B, A, B, regardless of completion
order. Separate intents can run concurrently on different providers; each intent
keeps its selected provider unless it fails over. Planner and other unbound roles
continue using the task's current profile. Turning rotation off restores ordered
task-level failover. An excluded provider is skipped, so an intent pinned to an
exhausted profile falls back to the task's current profile instead of retrying it;
rotation keeps cycling the whole list and does not rebalance around a dead provider.
Saving the chain resets their failure state. Changes do not interrupt in-flight
calls. The rotation cursor starts again after a server restart and saving the chain
does not reset it; the profile order and switch remain persisted.

The task creation and `PUT /api/tasks/{id}/llm` APIs accept `llm_rotate: true` alongside
the ordered `llm_profile_ids`. Omitting `llm_rotate` on an update preserves its value.

## Screenshots

| Tasks | Findings |
| :---: | :---: |
| ![Tasks](screenshots/tasks.png) | ![Findings](screenshots/findings.png) |

| Task execution: sessions and tool calls | Exploration graph |
| :---: | :---: |
| ![Execution](screenshots/sessions.png) | ![Exploration graph](screenshots/graph.png) |

| Asset coverage graph | Traffic recording |
| :---: | :---: |
| ![Asset coverage graph](screenshots/assets_test.png) | ![Traffic](screenshots/traffic.png) |

| Human-in-the-loop chat | Interception approvals |
| :---: | :---: |
| ![Chat](screenshots/chat.png) | ![Interception](screenshots/intercept.png) |

<details>
<summary>More screenshots (assets, agents, LLM, logs)</summary>

| Assets | Agent management |
| :---: | :---: |
| ![Assets](screenshots/assets.png) | ![Agent](screenshots/agents.png) |

| LLM configuration | Backend logs |
| :---: | :---: |
| ![LLM](screenshots/llm.png) | ![Logs](screenshots/logs.png) |

</details>

---

## How it works

### Dual-graph architecture: exploration graph + asset graph

SAFEGUARD separates *what the goals are* from *how far testing has progressed* into two independent
graphs linked by anchors:

- **Asset graph (shared across tasks).** One source of truth for `root_domain / subdomain / ip /
  service / app / endpoint`, owned by companies. Parent-child relationships and deduplication keys
  are computed by the program; agents only submit raw observations.
- **Exploration graph (per task).** The task's reasoning and progress: `goal / intent / fact /
  finding / hint` nodes connected by `spawns / derived_from / yields / proves` edges into a lineage
  chain.
- **Anchors link them.** `exploration_anchors(node_id, asset_id)` ties intents, facts and findings
  to concrete assets: which assets a direction touched, and which intents tested a given asset.
  This also powers **asset test coverage** and the coverage graph.

```mermaid
flowchart LR
  subgraph EG["Exploration graph (per-task · advance chain)"]
    direction TB
    G["goal"]
    I1["intent A"]
    F1["fact"]
    I2["intent B"]
    FD["finding (weakness)"]
    G -->|spawns| I1
    I1 -->|yields| F1
    F1 -->|derived_from| I2
    I2 -->|proves| FD
  end
  subgraph AG["Asset graph (globally shared · source of truth)"]
    direction TB
    RD["root_domain"]
    SD["subdomain"]
    SV["service"]
    EP["endpoint"]
    RD --> SD --> SV --> EP
  end
  I1 -. anchor .-> SD
  F1 -. anchor .-> SV
  I2 -. anchor .-> EP
  FD -. anchor .-> EP
```

The **planner** reads the exploration graph, judges goals, and dispatches intents only when there
is an uncovered direction; a **worker** claims one intent, executes it, writes assets/facts/findings
back into both graphs, then stops.

### The engine loop

The engine is event-driven: any graph change wakes the planner, workers claim and execute intents,
write-back triggers the next round, until `prove_goal` closes the task.

```mermaid
sequenceDiagram
  autonumber
  participant EV as graph-change debounce
  participant P as planner
  participant FR as frontier intent queue
  participant W as worker
  participant PX as recording proxy
  participant DB as dual graphs + activity

  EV-->>P: wake up
  P->>DB: read situation (graph_overview prefetch + coverage/scope)
  P->>FR: dispatch 0..N intents (with asset_ids)
  Note over P,FR: most wake-ups dispatch 0 (no new direction means done)
  W->>FR: claimNext claims one intent
  W->>DB: fetch the raw assets of the intent's asset_ids
  W->>PX: real tool execution (Kali / Bash / HTTP)
  PX-->>W: response (fully traced + CA verified)
  W->>DB: write back fact / asset / finding + per-step activity
  DB-->>EV: graph change
  EV-->>P: wake again (closed loop)
```

### Durable probe chains, shared worker memory

Real probe chains are multi-step and ordered (find an injection → get credentials → move
laterally). The planner keeps a **todolist retained per task across wake-ups**: it records the
chain once, then dispatches the next step only when its prerequisites are satisfied by facts.

Workers can also **search each other's execution traces** (`search_all_worker_traces`,
`list_worker_traces`, `get_worker_trace`). Observations that never became formal facts (an error
message, a response snippet, a hidden parameter) are still reusable by the next worker, while each
worker remains confined to the intent it claimed.

---

## Features

### Evidence, not chat logs

- **Recording MITM proxy** (`:8788`) with a generated CA: every Bash/HTTP tool call is traced, and
  request/response evidence can be bound to a finding.
- **Browser extension** (`extension/`) for authenticated targets: log in once (captcha, email OTP,
  2FA included), capture the session, and the requests/responses land in the same traffic store.

  <details>
  <summary>Using the traffic capture extension</summary>

  - Load the unpacked extension from `extension/` (Chrome/Edge: Developer Mode → Load unpacked);
  - In the popup, set your SAFEGUARD URL and token, then press **Start capture** on the tab you are
    browsing;
  - Use the site normally; text requests/responses are batched to `POST /api/traffic/ingest`
    (authenticated). Binary bodies (images, fonts) are skipped, bodies are truncated at 256 KiB,
    batches are capped at 50 entries;
  - Press **Stop** when done. Everything stays in your local traffic store.

  </details>
- **Opt-in shared browser with live view and take-over** (Function → Browser): disabled by default
  (the private stdio browser is skipped in required sandbox mode). Opt in with `-shared-browser` or
  `SAFEGUARD_SHARED_BROWSER=true` to view the browser live and intervene on CAPTCHAs, email/SMS codes, 2FA,
  or logins. No anti-bot stealth flags (`AutomationControlled` or `HeadlessChrome` user-agent rewriting)
  are applied: when a human verification challenge appears, acting tools are refused and the agent hands
  off via `ask_operator`; press **Take over**, complete it in the view, and **Hand back** so the agent
  continues in the same tab (an idle operator lock or `ask_operator` hold expires automatically after
  `-shared-browser-lock-timeout` / `SAFEGUARD_SHARED_BROWSER_LOCK_TIMEOUT`, default `15m`). Profiles are
  isolated per task or chat session under `<data>/browser-profiles/<scope>`, CDP is isolated over
  `--remote-debugging-pipe` (Unix) behind a per-run token-authenticated server proxy so agent `Bash`
  cannot drive Chromium directly, and traffic capture trusts only SAFEGUARD's recording CA SPKI pin rather
  than disabling certificate verification. Residual risk: because Playwright MCP runs under the same
  executor UID as agent `Bash`, the per-run token in Playwright MCP's `--cdp-endpoint` argv is readable
  by same-UID agent processes while the run is active; the token is revoked immediately when the run
  ends, Chromium binds no TCP port on Unix, and the server CDP proxy enforces the operator hold and
  active lease on every HTTP request and WebSocket message so operator take-over cannot be bypassed.
  Known limitation: on Linux the shared browser, like Playwright MCP and `playwright-cli`, runs
  Chromium with `--no-sandbox`. The image has no setuid sandbox helper (setuid bits are stripped and
  the panel runs with `no-new-privileges`), and Docker's default seccomp profile gives the executor no
  user namespaces. A renderer probe is therefore contained only by the container and the executor
  uid, which can read every task's transcripts and workspaces: open only pages you are prepared to
  expose to that, and keep the image current with Chromium security releases.
- **Verified findings**: findings carry a POE level, a verification status and a note; a finding is
  `verified` only when a bound proof/response and verbatim evidence quotes support it. Gzip/deflate
  bodies are decoded before the quote check. The findings table supports bulk status updates, and
  the report and export show each finding's proof strength next to its status.
- **Traffic replay**: open a captured exchange and replay the recorded request (method, URL,
  headers and stored body) from the traffic detail; replay stays disabled while only the body
  preview is loaded.
- **Weakness retest loop**: a dedicated `retester` agent re-runs a finding with optional fixed
  version/conditions, records `Still reproducible / Fixed / Cannot confirm`, and can move the
  finding to `Fixed` automatically. Original evidence and reports are preserved.
- **Multi-level value validation**: a credential counts as usable loot only when
  it is live, a real model call succeeds, and observed spend capacity exceeds
  $5 USD; other vulnerabilities need reproducible proof and high value. Anything
  below the bar is sealed (`status=sealed`) and kept out of usable loot,
  briefings and goal proof.
- **Same-source aggregation**: repeat reports of the same secret, resource or
  finding fingerprint merge into one canonical finding with `sources`,
  `occurrence_count` and first/last seen timestamps instead of creating
  duplicate rows.
- **Report revisions** stay together for each scope and audience. A refresh with
  unchanged content keeps the current version and read status. Briefings use the
  newest active finding for each task, result type and matching fingerprint.
  Archived reports and manually edited copies stay separate from automatic updates.
- **Reports and exports** preserve the original material. URLs, request and response
  bodies, evidence files, report text and archive contents can include plaintext.
  See [storage and disclosure boundaries](docs/security/upgrade-notes.md#plaintext-and-recipients).

### Control without slowing down

- **Interception gate**: every tool call can require human approval, with rules by `string`,
  `regex` or **argv prefix**. An argv rule is a JSON array of 1 to 8 tokens (Bash only, for
  example `["git","push"]`); it matches only a single simple command whose parsed prefix equals
  the pattern exactly. Pipes, lists, redirections, prefix assignments, subshells, background jobs,
  wrapper programs and command/parameter substitutions do not match; flags are ignored by
  construction (`["git","push"]` covers `git push --force`, but `git -C /repo push` matches
  nothing). Each approval records who decided: `human`, `rule`, `model` or `system`.
- **Scope and target gate**: scope rows define the coverage denominator; assets outside the
  declared scope are not explored. The target gate (on by default for a task with a linked company
  or asset rules, off otherwise; set at creation or from the task overview) can refuse declared
  endpoints that were not approved. It governs the endpoints a tool call declares, not a sandboxed
  worker's sockets, which the sandbox egress list decides. Each flip is recorded in the task's
  activity history with the operator, the client address, and the previous and new setting.
- **Budgets**: `SAFEGUARD_TASK_BUDGET_TOKENS` / `SAFEGUARD_TASK_BUDGET_TURNS` cap a whole task (planner and
  workers); `SAFEGUARD_INTENT_BUDGET_TOKENS` / `SAFEGUARD_INTENT_BUDGET_TURNS` cap one worker run. Near the
  limit the task enters a forced wrap-up; a worker is not started when the remaining budget cannot
  cover it. A normal planner round is only started when the remaining budget covers the planner
  estimate and the next worker; past the task budget plus the reserve the final goal judgment is
  skipped, so an over-budget task cannot spend more. Spend already in `llm_usage` is restored
  after a restart. A task that is already inside
  the wrap-up reserve only has that reserve left, so the revived run wraps up instead of starting
  another worker. The per-worker cost estimate starts again from the defaults (50,000 tokens and
  10 turns) until a worker finishes in this process.
- **Noise governor**: `SAFEGUARD_NOISE_PROFILE=quiet|balanced|aggressive` paces requests SAFEGUARD sends to
  endpoints (per-host rate, burst, in-flight limit, jitter, backoff on 429/503, short GET caching).
  With a profile set, agents also receive low-and-slow flags for the installed scanners.
- **Untrusted-output boundary (on by default)**: tool results are framed between nonce-tagged
  markers so the model treats them as data, not instructions. Disable with
  `SAFEGUARD_UNTRUSTED_BOUNDARY=0`.

### Assets and coverage

- **Coverage ledger and force-directed coverage graph**: in-scope assets are highlighted as tested
  or untested, with linked intents, facts and findings per node.
- **Company-scoped asset graph**: shared across tasks, deduplicated by the program, with
  domain → subdomain → service → endpoint containment.
- **ScopeSentry sync**: pull asset data from a
  [ScopeSentry](https://github.com/Autumn-27/ScopeSentry) instance by project or task, merged by
  company scope into the asset graph for agents to explore.

  <details>
  <summary>Syncing from ScopeSentry</summary>

  - On the **Asset Sync** page, enter the ScopeSentry address and API key;
  - Choose the endpoints and asset types by **project** or **task** (domains / subdomains / IPs /
    ports / sites / endpoints…);
  - Import: rows are merged by company asset scope and become part of the asset graph.

  </details>
- **Task categories, templates, relations and archives** for repeatable engagements.

### Platform

- **LLM profiles with failover**: Anthropic, OpenAI, OpenAI-compatible relays and keyless Ollama;
  multiple profiles per task with automatic failover.
- **Token accounting**: per-task and per-session usage, cache reads/writes, and an LLM record view
  for every call.
- **MCP servers, skills, memory and a workspace**: extend the agent with remote tools and reusable
  prompt/playbook material. The worker image ships the pinned web-scanner toolchain (`nuclei` with
  baked templates, `sqlmap`, `katana`, `dalfox`, `subfinder`, `httpx`, `ffuf`); the shipped skills
  cover Active Directory, cloud, Kubernetes/containers, browser exploitation, mobile, exploit
  development, C2/pivoting, CI/CD supply chain, and code-informed pentesting. An optional
  `safeguard-worker-full` image adds `bbot`, Impacket, Hashcat/Hydra/John, Node/Playwright and
  Chromium for engagements that need them inside the strict sandbox; see
  [`docs/SANDBOX.md`](docs/SANDBOX.md#optional-full-worker-image).
- **Evidence-backed attack paths and cross-task memory**: `record_attack_edge` / `list_attack_paths`
  (and `GET /api/tasks/{id}/attack-paths`) derive kill-chain paths whose `evidence_backed` flag is
  true only when every edge cites evidence; `memory_search` / `memory_record` share reusable
  techniques and target notes within the task's company scope.
- **PoC runtime and CI/CD**: `poc_run` executes deterministic Python/Bash proofs inside the worker
  sandbox; `scripts/ci/safeguard_ci.py` creates a task, waits, exports SARIF, and gates a pipeline
  on severity.
- **Tracing**: `SAFEGUARD_TRACE=1` records planner/worker/tool/LLM spans (ring buffer,
  `GET /api/system/traces`), with optional JSONL (`SAFEGUARD_TRACE_FILE`) and OTLP/HTTP JSON
  (`SAFEGUARD_OTEL_ENDPOINT`) export.
- **Optional Ghidra static analysis**: a self-hosted sidecar gives the agent `ghidra_*` tools to
  decompile functions, extract strings and rank surface area in native binaries; see
  [`docs/ghidra.md`](docs/ghidra.md).
- **Web search**: the agent's search tool uses Brave, Tavily or the opt-in Keenable backend,
  configured in **System → Settings** with the key encrypted at rest; search can also egress
  through its own proxy.
- **Embedded panel.** The Next.js UI ships in the Go binary. The default task execution
  mode also requires a compatible runner and worker images.

---

## Installation

> The panel needs **PostgreSQL**. Default task execution requires the
> [sandbox services](docs/SANDBOX.md). Exploration also needs an **LLM**
> (`ANTHROPIC_API_KEY` or `OPENAI_API_KEY`, also configurable in the UI).

### Option 1: one-click install script (recommended)

```bash
git clone https://github.com/telagod/safeguard.git
cd SAFEGUARD
./install.sh
```

The script detects or installs Docker, then offers **① all-Docker** (writes `.env`, builds the
panel, runner and sandbox images, starts the stack) or **② local build and run** (generates
`config.json`, builds the embedded binary, starts it).

Open **http://localhost:8787**; `/setup` asks for the one-time setup token printed at startup
(`docker compose logs safeguard | grep "Setup token"`).

The UI listens on `127.0.0.1` by default. To reach it from another machine (or from Windows when
SAFEGUARD runs inside WSL), set `SAFEGUARD_BIND_ADDR=0.0.0.0` in `.env` (the setup token still protects the
first-run claim), or keep loopback and use a reverse proxy or SSH tunnel.

### Option 2: Docker (Compose checkout build or prebuilt GHCR image)

Build from a checkout with Docker Compose:

```bash
git clone https://github.com/telagod/safeguard.git
cd SAFEGUARD
cp .env.example .env            # set POSTGRES_PASSWORD, optionally ANTHROPIC_API_KEY
docker compose build safeguard safeguard-runner
docker compose --profile build-only build safeguard-worker safeguard-egress-proxy
docker compose up -d
# → http://localhost:8787
```

The two build commands are both needed: `safeguard-worker` and `safeguard-egress-proxy` are build-only
services the runner instantiates per task, and a plain `docker compose up -d --build` skips them
(the first task then fails with `No such image: safeguard-egress-proxy:local`, #900).

The checkout build needs the Docker **buildx** plugin (BuildKit). Docker Desktop and
get.docker.com include it; distro packages and Homebrew's docker CLI (Colima) may not. If
`docker buildx version` fails, install `docker-buildx-plugin` or `docker-buildx`, or on macOS
`brew install docker-buildx`. Without it the build stops at the first stage with
`failed to parse platform`.

The release workflow publishes a multi-arch image (`linux/amd64`, `linux/arm64`) to GitHub
Container Registry on each `v*` tag, with tags `:latest`, `:v<version>`, and `:<version>`.
The `0.8.0` images are public. The release workflow checks anonymous access to each image.

The standalone example starts the panel only. With the defaults in this checkout,
task commands also need a compatible runner, worker and proxy. The panel and
runner must see the same storage. Each strict worker mounts one run directory. Use the matching Compose stack for those services.

The standalone container requires an existing PostgreSQL database reachable from the container.
Set the `SAFEGUARD_PG_*` variables below. The example uses Docker Desktop's
`host.docker.internal` to reach PostgreSQL on the host. On native Linux Docker Engine, add
`--add-host=host.docker.internal:host-gateway` to `docker run` for a host database, or use
the reachable hostname of your database server.

```bash
docker pull ghcr.io/telagod/safeguard:0.8.0

mkdir -p data keys
docker run -d --name safeguard \
  --security-opt no-new-privileges:true \
  -p 127.0.0.1:8787:8787 \
  -p 127.0.0.1:8788:8788 \
  -e SAFEGUARD_PG_HOST=host.docker.internal \
  -e SAFEGUARD_PG_PORT=5432 \
  -e SAFEGUARD_PG_USER=safeguard \
  -e SAFEGUARD_PG_PASSWORD='yourpass' \
  -e SAFEGUARD_PG_DBNAME=safeguard \
  -e SAFEGUARD_PG_SSLMODE=disable \
  -e SAFEGUARD_JWT_KEY_DIR=/app/keys \
  -v "$PWD/data:/app/data" \
  -v "$PWD/keys:/app/keys" \
  ghcr.io/telagod/safeguard:0.8.0
# → http://localhost:8787  (docker logs safeguard | grep "Setup token")
```

In `docker-compose.yml` and `docker-compose.ghcr.yml`, `POSTGRES_PASSWORD` is passed to SAFEGUARD as
its own variable. The server percent-encodes it into the connection URL, so a password may contain
`/`, `?`, `%`, `@`, `:` or spaces. In `.env`, quote a value that contains `#`, and write `$$` for a
literal `$`. The `SAFEGUARD_PG_*` variables take the password raw; quote it in a shell.

The image includes a scanner toolchain (`nmap`, `nuclei`, `httpx`, `katana`, `ffuf`, `dalfox`,
`sqlmap`, `ripgrep`, `curl`, `npm`, …), baked nuclei templates
(`$NUCLEI_TEMPLATES_DIR=/opt/nuclei-templates`), bundled ffuf wordlists
(`$WORDLISTS_DIR=/opt/wordlists`: `common.txt`, `api.txt`, `subdomains.txt`,
`params.txt` — see `wordlists/README.md`; bigger upstream sets via
`wordlists/fetch-seclists.sh`) and built-in `/app/skills`. The GHCR Compose file below
persists `./keys` and `./data`; it does not mount a host `skills/` directory, so the image's
built-in skills are used.

#### Compose stack from the prebuilt image

`docker-compose.ghcr.yml` defaults to image tag `0.8.0`. A tag or a running console
alone gives no assurance of strict lease protocol 3 support. Use one verified compatible
release for the panel, runner, worker and proxy, including any image overrides.
If compatibility is uncertain, build the complete set from the same checkout.

```bash
curl -fsSLO https://raw.githubusercontent.com/telagod/safeguard/main/docker-compose.ghcr.yml
curl -fsSLO https://raw.githubusercontent.com/telagod/safeguard/main/.env.example
cp .env.example .env            # set POSTGRES_PASSWORD and SAFEGUARD_RUNNER_TOKEN
docker compose -f docker-compose.ghcr.yml --profile build-only pull
# --profile build-only also pulls safeguard-worker and safeguard-egress-proxy. The runner
# starts them per task; without them the stack looks healthy but the first task fails.
docker compose -f docker-compose.ghcr.yml up -d
# → http://localhost:8787  (docker compose -f docker-compose.ghcr.yml logs safeguard | grep "Setup token")
```

For an existing stack, follow the [offline upgrade sequence](#updating-and-upgrading)
and select the matching image tag before replacing the stopped services.

```bash
docker compose -f docker-compose.ghcr.yml --profile build-only pull
# --profile build-only also updates safeguard-worker and safeguard-egress-proxy, which the
# runner starts per task; a plain pull leaves the old sandbox images in place.
docker compose -f docker-compose.ghcr.yml up -d
```

Keep a record of the exact image versions used for recovery. To use
custom skills, copy them into a host directory and add `- ./skills:/app/skills` to the `safeguard`
volumes, which overrides the built-in `/app/skills`.

#### Docker Desktop on Windows and macOS

Docker Desktop runs containers inside a Linux VM and serves the project's `./data`, `./keys` and
`./skills` host directories into the container as bind mounts the server cannot lock down. The
agent-isolation self-test (the fail-closed privilege drop) then refuses to start, so the `safeguard`
container crash-loops at startup with `self-test failed ... Bash can create files in /app/data`. At
startup the server runs as root and `chown`/`chmod`s those paths so the uid-10001 agent executor
cannot write to them; on Docker Desktop it cannot: Windows/WSL forces the bind mount world-writable
(`0777`) and ignores `chown`/`chmod`, while macOS serves it as a `fakeowner` filesystem that reports
`root:root 0755` inside the container but does not enforce it, so uid 10001 can still create files.
(That is also why the `chmod -R go-w` workaround helps on WSL but does nothing on a Mac.)

Layer `docker-compose.desktop.yml` over the base file. Use Docker Compose v2 with
`depends_on.condition: service_completed_successfully` support and matching panel and runner
images. Always include dependencies during startup. The panel keeps its `data`, `keys` and
`skills` volumes. The panel and runner share three dedicated named volumes. The router can
read the audit volume and update its own configuration volume.

| Directory below `/app/data` | Desktop named volume |
| --- | --- |
| `tasks` | `desktop-tasks` |
| `egress-audit` | `desktop-egress-audit` |
| `egress-router` | `desktop-egress-router` |

**Before upgrading an existing installation**, stop the stack and back up PostgreSQL, the
volumes and the old host directories. Keep the same Compose project name. Earlier Desktop
releases could store different copies under the `data` volume and the host's `./data`.
The read-only `desktop-storage-check` service blocks startup if any of the three directories
in either location is nonempty or inaccessible. `/legacy-volume` identifies the original
`data` volume and `/legacy-host` identifies the old host paths. New deployments may have
empty host directories created during this check.

1. Compare both histories offline. Resolve conflicting files before moving anything. Keep a
   separate backup of each original. No automatic migration runs.
2. Create the project volumes with the same pair of Compose files using `docker compose
   -f docker-compose.yml -f docker-compose.desktop.yml create`. Restore each verified
   directory's **contents** to its own named volume from the table, preserving ownership
   and modes. Use a volume-aware backup tool and check any existing destination first.
3. For a bind-mount migration, restore the remaining data to `data` and the original keys to
   `keys` before startup. A database with sealed secrets needs the matching key.
4. Verify the copies, then move the original three directories from both legacy locations
   to separate offline storage. Leave the two sets of legacy paths empty. Retry startup
   with both Compose files. Avoid `--no-deps`, which skips the storage check.

Use both Compose files when starting the stack.

```bash
# From this checkout — the build-only sandbox images need an explicit build (#900):
docker compose build safeguard safeguard-runner
docker compose --profile build-only build safeguard-worker safeguard-egress-proxy
docker compose -f docker-compose.yml -f docker-compose.desktop.yml up -d
# or, from the prebuilt image (use -f docker-compose.ghcr.yml in the migration commands above too):
docker compose -f docker-compose.ghcr.yml -f docker-compose.desktop.yml up -d
```

Keep the same `-f` pair for every later `docker compose` command (`logs`, `up -d safeguard`, `down`,
`cp`): `-f docker-compose.yml -f docker-compose.desktop.yml` for local builds, or
`-f docker-compose.ghcr.yml -f docker-compose.desktop.yml` when running the prebuilt GHCR image. The
named volumes persist across rebuilds. Store backups outside the project’s legacy `./data`
directories, which must stay empty at the three shared paths. Include all four data volumes
and the separate `keys` volume in the backup. `/app/skills` is seeded
from the image's baked skills the first time the volume is created; with a local checkout you can
refresh it with
`docker compose -f docker-compose.yml -f docker-compose.desktop.yml cp ./skills/. safeguard:/app/skills`,
while GHCR-only installs without a checkout can either stop the stack (`down`) and remove the
`skills` volume so the next start re-seeds built-in skills from the new image, or bind-mount a host
directory of custom skills. **Native-Linux installs on a Linux filesystem do not need this overlay**
— there host bind mounts enforce POSIX ownership and modes, so the default `docker-compose.yml`
already passes the self-test and keeps `./data`, `./keys` and `./skills` on the host. (Note: Docker
Engine inside WSL2 with the repository under `/mnt/c` hits the same `0777` bind-mount limitation as
Docker Desktop — either use this overlay or move the repository onto WSL2's native Linux ext4
filesystem.)

For remote MCP you can choose `http` (Streamable HTTP) or `sse` (legacy SSE) in system settings.
Legacy SSE servers usually establish the event stream with `GET /sse` and receive JSON-RPC over
`/message?sessionId=...`; configure the URL as `/sse` and send `Authorization: Bearer <token>`.

### Optional: Ghidra static binary analysis

An optional sidecar adds Ghidra's `analyzeHeadless` behind the built-in `ghidra_*` tools and the
`ghidra` skill: upload a binary from the run directory, poll the analysis, then decompile functions,
list strings and rank the surface area. Binaries are analyzed, never executed.

```bash
docker compose -f docker-compose.yml -f docker-compose.ghidra.yml up -d
```

The opt-in overlay starts the digest-pinned `ghidra-headless-rest` image on an isolated
`internal: true` Compose network (no host port, no outbound egress, `read_only`, `cap_drop: ALL`,
`no-new-privileges`, `pids_limit`/`mem_limit`/`cpus`) and attaches `safeguard` to both `default` and
`ghidra-internal` (`SAFEGUARD_GHIDRA_URL=http://ghidra:9090`). Without the overlay nothing changes and
the tools report that the service is not configured. See [`docs/ghidra.md`](docs/ghidra.md) for the
trust boundary, tool list, resource use and troubleshooting.

### Option 3: prebuilt binaries (Releases)

Download the zip for your platform from [Releases](https://github.com/telagod/safeguard/releases). It
contains `safeguard`, `start.sh` (`start.bat` on Windows), `skills/` and `config.example.json`:

```bash
cp config.example.json config.json   # fill in the database connection
./start.sh                           # → http://localhost:8787
```

Start with `start.sh` / `start.bat`, not `./safeguard`: it is a daemon script that restarts the process
after a backoff. To keep it in the background: `nohup ./start.sh >safeguard.log 2>&1 &`.

#### Verifying a release

Each release attaches `SHA256SUMS` and a CycloneDX SBOM, `safeguard-<tag>.cdx.json` (Go modules in the
linux/amd64 binary, the frontend `package-lock.json`, `go.mod`/`go.sum`), next to the zips. The zips
also carry a GitHub build provenance attestation. Releases published before this was added have
neither.

```bash
sha256sum -c SHA256SUMS                           # add --ignore-missing if you downloaded only some zips
gh attestation verify <zip> --repo telagod/safeguard   # built by this repository's release workflow
```

### Option 4: build the single binary from source

Requires Node.js >= 20.9 (Node 22 LTS recommended; the frontend uses Next.js 16) and Go. `./build.sh` checks the Node version up front.

```bash
cd web && npm ci && npm run build:static && cd ..
cp -r web/out server/webui/dist
CGO_ENABLED=0 go build -tags embedui -o safeguard ./cmd/safeguard
./start.sh
```

Only `-tags embedui` embeds the frontend into the binary.

### Option 5: cross-platform release archives

`build.sh` builds and embeds the frontend, strips debug info, and writes zips for Linux
amd64/arm64, macOS amd64/arm64 and Windows amd64 by default:

```bash
./build.sh --release
# output: dist/safeguard-<version>-*.zip

SAFEGUARD_TARGETS=linux/amd64,windows/amd64 ./build.sh --release
./build.sh --destination linux/amd64 --upx
```

UPX is disabled by default: self-extracting binaries may be incompatible with some kernels,
virtualization environments or security policies. Pass `--upx` only after confirming the destination
runtime supports it.

---

## Configuration

**Database** (`config.json`, `SAFEGUARD_PG_DSN`, or `SAFEGUARD_PG_*` environment variables — see [External PostgreSQL](#external-postgresql)):

```json
{
  "database": {
    "host": "127.0.0.1", "port": 5432,
    "user": "safeguard", "password": "yourpass",
    "dbname": "safeguard", "sslmode": "disable"
  }
}
```

**LLM**: `export ANTHROPIC_API_KEY=sk-...` (or `OPENAI_API_KEY`), or configure it in the UI's
"LLM Configuration" page, which can also add a local Ollama server as a keyless provider (format
"Ollama", default base URL `http://127.0.0.1:11434/v1`). Optional:
`SAFEGUARD_LLM_PROVIDER` (`anthropic | openai | openai-responses | ollama | bedrock-gateway`), `SAFEGUARD_LLM_MODEL`,
`SAFEGUARD_LLM_BASE_URL`, `SAFEGUARD_LLM_PROXY`. The model list and the connection test only reach public addresses; to test a local server, add its exact `host:port` to `SAFEGUARD_LLM_PRIVATE_ENDPOINTS` (comma-separated, for example `host.docker.internal:11434`).

**Base URL gotcha**: for the Anthropic format, enter the host **without** `/v1` (for example
`https://api.anthropic.com`); SAFEGUARD appends `/v1/messages`. OpenAI-format providers append
`/chat/completions` (or `/responses` for `openai-responses`), so their base **does** end in `/v1`
(for example `https://api.openai.com/v1`).

**OpenAI-compatible gateways**: any provider that serves an OpenAI-style
`/v1/chat/completions` endpoint works through the **OpenAI** format — no dedicated format
needed. Create a profile with format **OpenAI**, set **Base URL** to the gateway's `/v1`
root, paste the key, then click the **↻** button next to *Model* to load the provider's
catalog (`GET /v1/models`) and pick a model; models the provider adds later appear on the
next refresh. For example, a gateway at `https://api.example.com/v1` uses an API key from its
console.

**Bedrock gateway**: select **Bedrock gateway** in System → LLM for a gateway that
exposes the Bedrock `InvokeModel` and `InvokeModelWithResponseStream` paths and accepts
bearer-token authentication. Enter the gateway's base URL (for example,
`https://gateway.example.com/bedrock`), the full Bedrock model ID, and the token
in **Bearer token**. If required, enter static headers as one `Name: Value` per line
in **Custom gateway headers**. SAFEGUARD adds `/model/{model}/invoke` (or
`/invoke-with-response-stream`), sends `anthropic_version: bedrock-2023-05-31`,
and decodes Bedrock's binary event stream. InvokeModel may return either an
Anthropic message or an OpenAI chat completion (`choices[].message.content`,
with reasoning in `message.reasoning`); SAFEGUARD adapts the chat completion into
the same message shape, including when it arrives as `chat.completion.chunk`
frames. If the gateway rejects the Anthropic request body with HTTP 400, SAFEGUARD
retries once with an OpenAI chat-completion body and keeps that format for later
requests. Enter the model ID manually; this
gateway format does not have a model-list operation. The token and custom header
values are encrypted in the database and are write-only in the UI. Editing the
gateway URL requires re-entering the token, so saved credentials cannot be sent
to a different host by changing the URL. This format is for bearer-authenticated
gateways; direct AWS Bedrock with SigV4 credentials is not supported.

For environment-based setup, set `SAFEGUARD_LLM_PROVIDER=bedrock-gateway`,
`SAFEGUARD_LLM_BASE_URL`, `SAFEGUARD_LLM_MODEL`, and `SAFEGUARD_LLM_API_KEY`. Optional
`SAFEGUARD_LLM_CUSTOM_HEADERS` uses the same newline-separated `Name: Value` format.

**Task archive storage**: local disk by default. Set `SAFEGUARD_ARCHIVE_STORAGE=s3` to
store cold task packages in an S3-compatible bucket and release their local
package space after verification. Existing local archives remain usable. See
[Task archive storage](docs/task-archive-storage.md) for configuration, permissions,
integrity checks, temporary disk requirements and recovery.

**Concurrency**: work agents per task, in "System Settings" (default 3).

**Untrusted-output boundary (on by default)**: tool results for the worker, planner, chat and main
agent are framed between nonce-tagged markers so the model treats them as data, not instructions.
Unset or empty, the boundary is on; set `SAFEGUARD_UNTRUSTED_BOUNDARY=0` (or `false` / `off` / `no`) to
disable it. Cost: about 154 bytes per tool result plus one system note.

**Noise profile (off by default)**: `SAFEGUARD_NOISE_PROFILE` paces the requests SAFEGUARD sends to endpoints
(WebFetch, HTTP custom tools, the enrich probe). Unset or `off` keeps today's behaviour: no limit,
no cache. `quiet` = 2 req/s per host (burst 4, 1 in flight), `balanced` = 5 req/s (burst 10, 2 in
flight), `aggressive` = 20 req/s (burst 40, 4 in flight). A profile adds jitter, backs off on
429/503 (honours `Retry-After`, bounded retries, GET/HEAD/OPTIONS only), deduplicates identical
in-flight GETs and caches them briefly (60/30/10 s; never POST/PUT/PATCH/DELETE), and logs a
per-host noise line each minute. `SAFEGUARD_TARGET_USER_AGENT` sets a User-Agent on destination requests
that carry none. With traffic capture on, Bash commands that use the proxy (curl, wget,
python-requests) are paced too, per host by the same rate and jitter, and counted in the same
per-host lines. The in-flight caps, retries and cache apply only to SAFEGUARD's own requests. This is
best effort, not a security boundary. Raw scanners such as nmap are not paced, and neither is a
command that bypasses the proxy (`--noproxy`, a removed proxy variable). With capture off,
nothing launched from Bash is paced. The low-and-slow prompt block supplies the rate flags in
every case.
The **Destination noise** card in System settings sets the profile at runtime (no restart) and shows the
per-host counters; once saved, that setting takes precedence over `SAFEGUARD_NOISE_PROFILE`.

**DNS enrichment egress (own boundary)**: the async enrichment engine queries DNS directly, not
through the recording proxy, so a configured HTTP proxy neither carries nor hides those lookups.
`SAFEGUARD_DNS_RESOLVERS` selects the resolvers: unset uses the deployment's `/etc/resolv.conf`,
`off` disables DNS enrichment, and a comma-separated list of `IP`, `IP:port` or `host:port`
entries restricts it to those resolvers. Without a usable resolver, enrichment stays disabled
instead of falling back to a public resolver.

**Scanner User-Agent (opt-in per task)** adds a stable SAFEGUARD User-Agent to supported
destination requests so defenders can correlate them with an approved assessment. See the
[configuration and WAF triage guide](docs/scanner-user-agent.md).

**Low-and-slow agent guidance (off by default)**: when a noise profile is set, the planner, worker,
main agent and chat agents receive a code-owned prompt block with the profile's per-host limits and
exact rate/delay flags for the installed scanners. It tells them to test one host at a time, back
off on 429/503 and never raise the rate to meet a deadline.

**Run budgets (off by default)**: `SAFEGUARD_TASK_BUDGET_TOKENS` / `SAFEGUARD_TASK_BUDGET_TURNS` cap a
task's total spend (planner rounds and workers); `SAFEGUARD_INTENT_BUDGET_TOKENS` /
`SAFEGUARD_INTENT_BUDGET_TURNS` cap one worker run. Unset or `0` means unlimited. Without any
configured limit, tasks do not create budget ledgers or checkpoints; ordinary usage remains
in `llm_usage`. Existing checkpoints remain available if budgets are enabled again.
A worker is not
started when the remaining task budget cannot cover its estimated cost (the average of finished
workers, else 50,000 tokens and 10 turns). Near the wrap-up reserve (the larger of 5% and 20,000
tokens, and 2 turns) the task enters a forced wrap-up: the planner writes a summary and final goal
judgment, and workers may only write back. The task then ends `done` if its goals are met, else
`timeout`. A normal planner round is only started when the remaining budget covers the planner
estimate and the next worker's; once spend exceeds the task budget plus the reserve, the final
planner round is skipped and the task settles without a final goal judgment (`timeout`).
Practical floor: below 50,000 tokens no worker starts; 50,000-70,000 typically gives one
worker then wrap-up; pick well above 70,000 for real exploration. Planner, worker, judge, and
historical compactor rows in `llm_usage` are counted back into the cap when a ledger is created, including
after a restart and after a revived run drops its ledger. A restored task already inside the
wrap-up reserve does not get another worker: only that reserve remains, and the run wraps up.
Automatic revival from agent tools (`set_goals`, `add_intent`) refuses timed-out, settling and
budget-exhausted tasks; an operator resume from the console or the chat still works while no run
budget is exhausted.
Chat, goal decomposition, and side questions are stored on the same task and are not counted.
The per-worker average is not restored (usage rows have no run boundary), so the estimate starts
from the defaults until a worker finishes in this process.

Planner rounds run background cold-node compaction: once enough cold, inactive nodes
accumulate (or active digests reach the merge threshold), the compactor folds them into
graph digests with a separate LLM call (per-task cooldown 60s). Digests are shown in
`graph_overview` and remain expandable alongside their source evidence through graph tools.

**Common flags**: `./start.sh -addr :8787 -proxy :8788` (`-addr` frontend/API, `-proxy` traffic
recording proxy).

### External PostgreSQL

SAFEGUARD already supports an external PostgreSQL 16+ instance — the `postgres` service in
`docker-compose.yml` is only the bundled default. Because the database is startup configuration and
the system's single source of truth, there is no runtime database switcher in the UI: change the
environment variables and restart the server to point at another instance.

Configure the connection with either a full connection string or individual parts:

- **`SAFEGUARD_PG_DSN`**: full PostgreSQL connection URL (for example
  `postgres://safeguard:pass@db.example.internal:5432/safeguard?sslmode=require`). When set, it takes
  precedence over the `SAFEGUARD_PG_*` variables and you are responsible for percent-encoding any
  URL-special characters in the username or password.
- **`SAFEGUARD_PG_*` parts** (recommended when passwords contain `/`, `?`, `%`, `@`, `:`, or spaces —
  SAFEGUARD percent-encodes the user and password and removes `SAFEGUARD_PG_PASSWORD` from the environment
  at startup):
  - `SAFEGUARD_PG_HOST` — PostgreSQL host
  - `SAFEGUARD_PG_PORT` — PostgreSQL port (default `5432`)
  - `SAFEGUARD_PG_USER` — database user
  - `SAFEGUARD_PG_PASSWORD` — database password (raw, not URL-encoded)
  - `SAFEGUARD_PG_DBNAME` — database name
  - `SAFEGUARD_PG_SSLMODE` — TLS mode (`disable`, `require`, `verify-ca`, `verify-full`)

#### Compose without the bundled `postgres` service

To run SAFEGUARD against an external PostgreSQL server with Docker Compose, remove the `postgres`
service, the `depends_on` block, and the `pgdata` volume from `docker-compose.yml`, and point
`safeguard` at your database:

```yaml
services:
  safeguard:
    image: ghcr.io/telagod/safeguard:0.8.0
    security_opt:
      - "no-new-privileges:true"
    environment:
      # Option A: individual parts (recommended; percent-encodes special characters)
      SAFEGUARD_PG_HOST: ${SAFEGUARD_PG_HOST:?Set SAFEGUARD_PG_HOST in .env}
      SAFEGUARD_PG_PORT: ${SAFEGUARD_PG_PORT:-5432}
      SAFEGUARD_PG_USER: ${SAFEGUARD_PG_USER:-safeguard}
      SAFEGUARD_PG_PASSWORD: ${SAFEGUARD_PG_PASSWORD:?Set SAFEGUARD_PG_PASSWORD in .env}
      SAFEGUARD_PG_DBNAME: ${SAFEGUARD_PG_DBNAME:-safeguard}
      SAFEGUARD_PG_SSLMODE: ${SAFEGUARD_PG_SSLMODE:-require}
      # Option B: full DSN (overrides SAFEGUARD_PG_* when set)
      # SAFEGUARD_PG_DSN: ${SAFEGUARD_PG_DSN}
      SAFEGUARD_JWT_KEY_DIR: /app/keys
    ports:
      - "${SAFEGUARD_BIND_ADDR:-127.0.0.1}:8787:8787"
      - "127.0.0.1:8788:8788"
    volumes:
      - ./data:/app/data
      - ./keys:/app/keys
    restart: unless-stopped
```

#### Local disk usage (`data/`)

Moving PostgreSQL to an external host does **not** move the runtime `data/` directory off local
disk. `data/` still stores spilled HTTP/TCP traffic blobs (`data/traffic/_blobs`), LLM
transcripts, task working files, and local task archives, so heavy workloads can still fill the
host disk if `data/` is on a small volume. Mount `data/` on a suitably sized volume, and consider
setting `SAFEGUARD_ARCHIVE_STORAGE=s3` (see [Task archive storage](docs/task-archive-storage.md)) to
offload cold task archives to object storage.

### Reverse proxy deployment (HTTPS / exposing only 443)

The frontend, API and SSE stream share port 8787 (the binary listens on `127.0.0.1:8787` by
default; the Docker container publishes on `127.0.0.1`), and the activity stream is same-origin by
default, so **no `NEXT_PUBLIC_SSE_BASE` is needed**: expose 443 and keep 8787 internal.

SSE keeps a long-lived connection with continuous pushes, so the proxy **must disable buffering**;
otherwise the browser connects but never receives events.

Redirect plain HTTP first, so a bookmarked `http://` URL never reaches the app unencrypted:

```nginx
server {
    listen 80;
    server_name your.domain.com;
    return 301 https://$host$request_uri;
}
```

Then the TLS server:

```nginx
server {
    listen 443 ssl;
    server_name your.domain.com;
    # ssl_certificate / ssl_certificate_key ...

    location / {
        # 512 MiB combined file limit plus 1 MiB of multipart metadata.
        client_max_body_size 513m;
        proxy_request_buffering off;

        proxy_pass http://127.0.0.1:8787;
        proxy_set_header Host $host;
        proxy_set_header X-Forwarded-Proto $scheme;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;

        # SSE essentials: buffering off, long timeouts, HTTP/1.1
        proxy_buffering off;
        proxy_cache off;
        proxy_read_timeout 3600s;
        proxy_http_version 1.1;
        proxy_set_header Connection "";
    }
}
```

**Login rate limit behind a proxy**: login allows 10 attempts per minute per client IP. Behind a
proxy every request comes from the proxy's address, so without further setup all users share one
budget and an external actor who fails 10 logins blocks everyone, admin included, for up to 15 minutes.
Keep the `X-Forwarded-For` line and set `SAFEGUARD_TRUSTED_PROXIES` (comma-separated CIDRs, empty by
default) to the address SAFEGUARD sees the proxy connect from:

- **nginx and SAFEGUARD both on the host** (binary, `./start.sh`): the peer is `127.0.0.1`; start SAFEGUARD
  with `SAFEGUARD_TRUSTED_PROXIES=127.0.0.1/32`.
- **nginx on the host, SAFEGUARD in Docker** (`docker-compose.yml`): the connection reaches the
  container from the Docker bridge gateway (a `172.x` address), not from `127.0.0.1`. Find it with
  `docker network inspect safeguard_default --format '{{(index .IPAM.Config 0).Gateway}}'` (the network
  is `<project directory>_default`), put `SAFEGUARD_TRUSTED_PROXIES=<gateway>/32` in `.env`, then
  `docker compose up -d`.

For a peer in that list, SAFEGUARD reads `X-Forwarded-For` from the right and takes the first address
that is not a trusted proxy; from any other peer the header is ignored. Trust only proxies you run:
a trusted peer can claim any client address.

**Security headers**: every response carries `X-Content-Type-Options: nosniff`, a same-origin
referrer policy and a `frame-ancestors 'self'` CSP; console documents additionally get a
`Permissions-Policy` and COOP/CORP. `Strict-Transport-Security` is sent only when the request is
known to be HTTPS: directly over TLS, or via `X-Forwarded-Proto: https` from a trusted proxy. The
same list above enables it, so with nginx in front, the 443 server answers with HSTS after you set
`SAFEGUARD_TRUSTED_PROXIES`.

> Only when SSE needs a different origin from the page (e.g. a dedicated subdomain) should you set
> `NEXT_PUBLIC_SSE_BASE` **at build time** (it is baked into the static bundle during `next build`;
> setting it at container runtime has no effect).

---

## Operations

### Troubleshooting an empty tool call

In the task's session transcript, expand the affected tool call and compare **Command** and
**Output**. The `UNTRUSTED_OUTPUT` markers identify the boundary around tool output. They are
expected and should stay enabled while troubleshooting.

- **Command shows `{}`.** The recorded tool input is an empty JSON object. For a tool that
  requires a command, this means its command argument was missing. Check which model and version
  produced the call.
- **Command shows `(empty)` or `(failed to load)`.** The transcript has no input detail to display
  or could not fetch it. If the session record contains a command, include that discrepancy in a
  report.
- **Output shows `[]`.** This is the recorded result body. Check the row's success or failure
  indicator and its input separately before drawing conclusions about what ran.

For a recurring problem, share the SAFEGUARD version or commit, the model and version, and a sanitized
excerpt of the affected input and result. Remove credentials, destination data, and other sensitive
content before sharing.

### Reviewing a published weakness advisory

See [Reviewing a published weakness advisory](docs/operator-advisory-review.md) for the
CVE and GHSA review workflow.

### Backups

`scripts/backup.sh` dumps the Postgres database (and optionally the data directory) with
timestamped output and rotation:

```bash
scripts/backup.sh --with-data          # db dump + host data/ archive, keep 14
scripts/backup.sh --keep 7             # db only, keep 7
```

> **Docker Desktop backups** need the Compose project's `data`, `desktop-tasks`,
> `desktop-egress-audit` and `desktop-egress-router` volumes. `--with-data` reads only
> the host's `./data` directory. Stop writes and back up all four volumes separately.
> Save `keys` securely alongside the database backup and include `skills` if customized.
> Use `docker compose -f docker-compose.yml -f docker-compose.desktop.yml config --volumes`
> to list the project volumes. Substitute `docker-compose.ghcr.yml` for the prebuilt images.

Keep the panel, runner and other writers stopped during a deployment restore.
Use the matching pre-upgrade snapshot of the audit volume, workspace, archive
packages and deployment identity. A separate recovery rehearsal needs an isolated
storage copy and must not contact the original deployment.

Restore the dump with only `postgres` running and an empty destination database.

```bash
gunzip -c backups/safeguard-db-<timestamp>.sql.gz | docker compose exec -T postgres \
  sh -c 'exec psql -U "$POSTGRES_USER" -d "$POSTGRES_DB"'
```

Stored secrets (LLM API keys, proxies and gateway custom headers, MCP env, task credentials, notification channel config,
the chat bot token,
Brave/Tavily search keys, web search and global proxies, the execution spec of custom tools, the
capture-proxy rewrite rules) are
encrypted in the database with the key in `keys/secret.key` (generated at first start, mode 0600,
next to `jwt.key`). **A database backup without that key cannot restore those secrets**: back up
`keys/` with the dump, separately. Deployments without a persistent disk set
`SAFEGUARD_SECRET_KEY` (32 bytes, base64 or hex, e.g. `openssl rand -base64 32`). SAFEGUARD refuses to start
when the database holds encrypted secrets and no key is available.

Daily cron example (03:20, operator crontab):

```
20 3 * * * cd /path/to/SAFEGUARD && scripts/backup.sh --with-data >> backups/backup.log 2>&1
```

### Updating and upgrading

**Plan downtime to upgrade the panel, runner, worker and admission policy together.** Startup can change
workspace permissions, database contents and active authorizations. Before using the
commands below, follow the [installation checklist](INSTALL.md#update-and-back-up)
and [runner upgrade guide](docs/security/runner-leases-and-scope-review.md) first.

1. Pause schedules and new work. Check outstanding operations. Stop the old panel,
   then its runner and execution resources. Verify ownership of any older resources
   without deployment labels. Preserve a consistent backup of the database, data,
   keys, audit storage, deployment identity, archives and matching images.
2. Upgrade related components together. Start one panel to apply migrations. Keep
   PostgreSQL connections session-affine. Migration `0047` disables affected
   historical grants pending [operator review](docs/security/legacy-scope-review.md).
   Reserve time and storage for table locks, frozen membership and transaction logs.
3. Check the runner's `run_isolation` and `lease_protocol` together. Required
   mode needs protocol 3. Explicit shared mode uses protocol 2. Verify a
   disposable task with synthetic inputs and reconcile any unconfirmed stop. Recovery to the prior release requires the corresponding
   pre-upgrade storage and database snapshot as well as the old binaries.

> **On the [Docker Desktop overlay](#docker-desktop-on-windows-and-macos) (Windows/macOS)**, `data`,
> `keys` and `skills` are named volumes rather than host directories. `data` and `keys` carry across
> upgrades the same way, but the `skills` volume is seeded from the image only when it is first
> created, so a newer image's updated built-in skills do not reach an existing volume. After
> upgrading, either refresh it from a local checkout with `docker compose -f docker-compose.yml -f
> docker-compose.desktop.yml cp ./skills/. safeguard:/app/skills`, or — for GHCR installs without a
> checkout — stop the stack first (`docker compose -f docker-compose.ghcr.yml -f
> docker-compose.desktop.yml down`, or `-f docker-compose.yml` for local builds) before removing the
> volume (`docker volume rm <project>_skills`, checking the project's volume name via `docker compose ... config --volumes` / `docker volume ls`) so the next start re-seeds built-in skills from the new
> image (alternatively, bind-mount a host directory of custom skills).

**Update banner (opt-in, off by default)**: start SAFEGUARD with `SAFEGUARD_UPDATE_CHECK=1` to ask the
public GitHub releases API for the latest tag, at most once per 24 hours (cached in memory; a
failed check is not retried within that window). When the release is newer, the web UI shows a
dismissible strip linking to Releases. The request sends only `User-Agent: safeguard-update-check`.
Unset, SAFEGUARD makes no update request and shows no banner.

#### Upgrading from a clone made before 2026-10-23

The repository history was rewritten that day to drop a personal email address from the commit
metadata. A clone made before then cannot fast-forward, and `./update.sh` now stops instead of
silently rebuilding stale code. Recover once, then upgrade normally:

```bash
git stash                 # only if you have local changes
git fetch origin
git reset --hard origin/main
git stash pop             # only if you stashed
```

Your data is unaffected: `./data`, the `pgdata` volume and `./skills` are not part of git history.

#### Option 1: one-click update script

```bash
cd SAFEGUARD
./update.sh
```

The script optionally `git pull`s, then offers **① Docker update** (rebuilds the panel, runner and
sandbox images, then recreates `safeguard` and `safeguard-runner`) or **② local build update** (rebuild the
frontend static assets, then recompile `./safeguard`; restart the process for it to take effect).

#### Option 2: Docker (Compose or GHCR image)

```bash
cd SAFEGUARD
git pull
docker compose build safeguard safeguard-runner
docker compose --profile build-only build safeguard-worker safeguard-egress-proxy
docker compose up -d safeguard safeguard-runner
```

The `--profile build-only` build keeps the per-task sandbox images current with the checkout, the
same as `./update.sh` does; without it a pull that changed `Dockerfile.worker` or
`Dockerfile.egress-proxy` would leave the running stack on the old images (#900).

For a standalone panel, restore the same data and key mounts and pair it with
the matching execution services before admitting work. For the prebuilt Compose
stack, select one verified compatible tag, then update the stopped stack.

```bash
docker compose -f docker-compose.ghcr.yml --profile build-only pull
docker compose -f docker-compose.ghcr.yml up -d
```

#### Option 3: prebuilt binaries

Download the new zip, stop the old process, overwrite `safeguard` and `skills/` (keep `config.json` and
`data/`), then restart:

```bash
cp -r <extracted dir>/skills ./ && cp <extracted dir>/safeguard ./
./start.sh
```

#### Option 4: build from source

```bash
git pull
cd web && npm ci && npm run build:static && cd ..
cp -r web/out server/webui/dist
CGO_ENABLED=0 go build -tags embedui -o safeguard ./cmd/safeguard
# restart ./start.sh
```

---

## Development

```bash
./dev.sh    # backend(:8787) + traffic proxy(:8788) + frontend next dev(:5173) → http://localhost:5173
```

- Backend: `go run ./cmd/safeguard` (without `-tags embedui`, the frontend is not embedded)
- Frontend: `cd web && npm run dev` (`/api` is reverse-proxied to the backend, with hot reload)
- Tests: `go test ./...`
- Reproduce the fast CI checks locally: `./scripts/verify.sh` (add `--full` for `-race` and the static web build; add `--security` for `govulncheck`)
- Security scan: install `govulncheck` and run `./scripts/verify.sh --security` (CI runs this on every push and pull request)
- Mock preview (no backend): `cd web && NEXT_PUBLIC_MOCK=1 npm run dev`

---

## Architecture

SAFEGUARD is an **LLM multi-agent-driven autonomous assessment system**: a Go monolithic
backend (with the Next.js UI embedded) + PostgreSQL. Agent capabilities come from the
[`norma`](https://github.com/Autumn-27/norma) SDK (`agentcore` / `tool` / `permission` / `harness` /
`memory` / `transcript`). At its core is the **dual-graph architecture**, plus two autonomy
mechanisms: **process-level information exchange between workers** and the **planner's multi-round
shared todolist**.

```mermaid
flowchart TB
  subgraph FE["Frontend Next.js (go:embed embedded single binary)"]
    UI["Dashboard · Tasks · Assets · Coverage graph · Traffic · Workspace · System settings"]
  end
  subgraph SRV["server (Go net/http)"]
    API["REST /api/*  JWT auth  SSE"]
    ENG["engine scheduling loop"]
    MGR["Manager  task/engine/store lifecycle"]
  end
  subgraph AG["agent (norma SDK)"]
    GO["goals  goal decomposition + scope extraction"]
    PL["planner  the planner (sole intent generator)"]
    WK["worker  executor ×N"]
    MA["mainagent  human-in-the-loop"]
  end
  subgraph DB["PostgreSQL"]
    AGRAPH["Asset graph  assets / companies / task_scope"]
    EGRAPH["Exploration graph  exploration_nodes / anchors / activity"]
  end
  subgraph SUB["Supporting subsystems"]
    PROXY["Traffic recording proxy  MITM + CA tracing"]
    GUARD["guard / intercept  tool approval gate"]
    ENR["enrich  DNS / HTTP async enrichment"]
    EXT["MCP · skills · memory · report"]
  end

  UI -->|HTTP| API
  API --> MGR --> ENG
  ENG --> PL
  ENG --> WK
  API --> MA
  API --> GO
  PL --> DB
  WK --> DB
  MA --> DB
  GO --> DB
  WK -->|"Bash / HTTP fully traced"| PROXY
  WK --> GUARD
  WK --> ENR
  PL -.-> EXT
  WK -.-> EXT
  MA -.-> EXT
```

| Layer | Responsibility |
| --- | --- |
| **Frontend** | Next.js static export embedded via `go:embed`; tasks, assets, exploration and coverage graphs, traffic, human-in-the-loop chat |
| **server** | `net/http` routing, JWT auth, SSE; `Manager` owns tasks, engines and DB stores |
| **engine** | One `plannerLoop` + N worker goroutines per task; intent claiming, timeout/pause/drain |
| **agent** | goals / planner / worker / mainagent; `ToolSet` exposes the dual graphs as LLM tools |
| **db** | PostgreSQL persistence (pgx); embedded schema and numbered migrations applied at startup |
| **Supporting** | Recording MITM proxy, approval gate, async enrichment, MCP/skills/memory/report |

For the code-level map (execution flow, trust boundaries, decisions) see
[docs/ARCHITECTURE.md](docs/ARCHITECTURE.md); for startup, configuration precedence,
backup and key rotation see [docs/OPS.md](docs/OPS.md).

---

## Security

Please report weaknesses privately through GitHub Security Advisories; see
[SECURITY.md](SECURITY.md).

Each installation has one administrative trust boundary. Company selection filters
the view. Separate deployments, databases, credentials, storage and execution
resources are required for independent customers. See the
[upgrade and recovery notes](docs/security/upgrade-notes.md) for changes to
authorization, archives and scheduling. The [runner guide](docs/security/runner-leases-and-scope-review.md)
covers the default per-run filesystem controls and the limits of shared mode.

Operational security properties:

- **Secrets at rest**: LLM keys/proxies/gateway headers, MCP environment, task credentials, notification config,
  the chat bot token,
  search keys, proxies, custom-tool execution specs, capture-proxy rewrite rules and
  the protected header fields of traffic snapshots are encrypted
  with AES-256-GCM using `keys/secret.key` (or `SAFEGUARD_SECRET_KEY`). SAFEGUARD refuses to start when
  encrypted data exists and no usable key is available.
- **First-run claim**: `/setup` requires a one-time token printed at startup; the UI binds to
  `127.0.0.1` by default.
- **Login protection**: 10 attempts per minute per client IP, with `SAFEGUARD_TRUSTED_PROXIES` for
  correct client attribution behind a reverse proxy.
- **Untrusted tool output**: framed as data for every agent by default (prompt-injection boundary).
- **Release integrity**: SHA-256 sums, CycloneDX SBOM and GitHub build provenance attestations for
  release archives.

---

## About this project

This repository is the actively maintained community continuation of the original upstream project, originally by [Autumn-27](https://github.com/Autumn-27). It diverges from the original with its own features and fixes, tracked in [CHANGELOG.md](CHANGELOG.md), under the same AGPL-3.0 license. The original repository is no longer public, so the link points to the author profile.

---

## References and prior art

- [Cairn](https://github.com/oritera/Cairn)
- Approval-details UI inspired by [AegisHook](https://github.com/RuoJi6/AegisHook)

---

## License and disclaimer

### Open source license

This project is licensed under the **GNU Affero General Public License v3.0 (AGPL-3.0)**; see the
[LICENSE](LICENSE) file for the full terms.

Anyone may use, modify and distribute this project, but **derivative works must also be open-sourced
under AGPL-3.0**; in particular, **if you modify this project and provide it to users over a
network (for example as an online service), you must make the corresponding complete source code
available to those users**.

> **Important**: the open source license does not restrict how the software is used. The usage
> restrictions and disclaimer below are additional terms from the maintainers.

**SAFEGUARD is an security-assessment tool. Use it only against systems you own, or that you are
explicitly authorized to test (your own lab, your organization's assets, or a bug bounty /
weakness disclosure program's endpoints within its published scope and rules of engagement).
Any use without authorization violates these terms.**

### Permitted use

- Read, learn and study this project's source code;
- Run it against systems you own or in isolated lab environments;
- Run it against authorized bug bounty / weakness disclosure endpoints, within their published
  scope and rules of engagement;
- Academic research and code review.

### Prohibited actions

- Enumeration, probing, exploiting or attacking any website, online service or networked system
  without the explicit authorization of its owner;
- Testing outside a program's published scope, or in violation of its rules of engagement;
- Unauthorized access, data theft, extortion, denial of service, or any destructive or criminal
  activity;
- Any use that violates the laws and regulations of your country or region.

### Compliance responsibility

Users must comply with all laws and regulations of their country or region regarding cybersecurity,
data protection and computer crime. **All legal liability and consequences arising from the use of
this tool are borne by the user.**

### Disclaimer

This project is provided "as is", without any express or implied warranty. The authors and
contributors are not liable for any direct or indirect loss, data loss, system damage or legal
dispute caused by the use of this tool (whether used properly or not). **Downloading, installing or
using this project means you have read, understood and agreed to all of the above terms.**

## Container Sandbox (`SAFEGUARD_SANDBOX=required` default)

The panel defaults to `SAFEGUARD_SANDBOX=required`. Task commands go through
the runner. Missing or incompatible runner service blocks task admission and
command failures can pause a task. There is no automatic local fallback.
`SAFEGUARD_SANDBOX=off` explicitly selects degraded local execution: Bash, the
interactive shell, `poc_run` and script tools then run in the panel process's
own image (no worker container), and `network_access` reports that there is no
enforced egress policy to approve. Deploy without the runner with the overlay:

```bash
docker compose -f docker-compose.yml -f docker-compose.sandbox-off.yml up -d --build
```

That overlay gates `safeguard-runner` and `safeguard-egress-router` off, makes
the runner dependency optional, and builds the panel from the full `Dockerfile`
(nmap, sqlmap, nuclei + templates, ffuf + wordlists, bbot, Playwright) instead
of `Dockerfile.slim`, so an off-mode container still has the agent toolchain.
Set `SAFEGUARD_SANDBOX_OFF_DOCKERFILE` to choose another image, or use
`SAFEGUARD_DOCKERFILE` in the default mode.

Both the panel and runner default to `SAFEGUARD_RUN_ISOLATION=required`.
Direct worker commands need a prepared run directory and Linux Landlock ABI 3
or later. Each worker mounts one run directory. Switching to another directory
retires the old worker and its processes. The main agent and planner share
`main`. Task-wide network policy and numeric identity still apply. Browsers and
panel tools have separate controls. Task-wide stdio MCP is unavailable in this mode. The compatibility setting `shared`
requires an explicit choice on **both** services. It shares task directory
access while retaining runner leases.

Use one active panel per database and one active runner per deployment. On
an upgrade, stop the prior instances and reconcile outstanding work before
starting replacements. See [Updating and upgrading](#updating-and-upgrading).

For a new installation from a source checkout, build both image groups.

```bash
# Put SAFEGUARD_RUNNER_TOKEN=$(openssl rand -hex 32) in .env once.
docker compose build safeguard safeguard-runner
docker compose --profile build-only build safeguard-worker safeguard-egress-proxy
docker compose up -d
```

For a new prebuilt deployment, use a verified matching set of images.

```bash
# Set POSTGRES_PASSWORD and SAFEGUARD_RUNNER_TOKEN in .env.
# Override SAFEGUARD_IMAGE_TAG only when selecting a different release.
docker compose -f docker-compose.ghcr.yml --profile build-only pull
docker compose -f docker-compose.ghcr.yml up -d
```

`docker-compose.sandbox.yml` remains as a compatibility overlay for existing
commands; it is no longer required.

See [`docs/SANDBOX.md`](docs/SANDBOX.md) for the runner API, per-task internal
network, HTTP/SOCKS5 egress allowlist proxy, and security boundary.
