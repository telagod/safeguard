# SAFEGUARD sandbox deployment

This guide describes this checkout's production runner and the Docker Compose
layout. The panel retains application data and credentials. A runner manages
disposable workers and egress proxies. A deployment has one administrator.
Task and company selection do not create separate administrator accounts.

## Two independent defaults

| Setting | Default | Explicit alternative |
| --- | --- | --- |
| `SAFEGUARD_SANDBOX` on the panel | `required` routes task commands through the runner | `off` allows degraded local execution on the panel |
| `SAFEGUARD_RUN_ISOLATION` on the panel and runner | `required` restricts direct worker commands to their assigned run directory | `shared` on **both** services allows task-wide directory access |

Helm uses `sandbox.runIsolation` for the second setting. A mismatch or an older
lease protocol blocks execution. Changing the setting requires stopping active
work, reconciling receipts and restarting the panel and runner together. Shared
mode retains runner leases. Neither service silently weakens the selected mode.

### What the default protects

- The main agent and planner use `main`. Each intent uses `i<N>`. The panel
  prepares each directory as `0:10001` with **exactly `02770`**. The root-owned
  task parent permits no group or other writes. A missing assignment, a
  writable parent or a stale directory blocks a command. Old permission
  records trigger a fresh migration on the next panel start.
- The runner checks the task and run directory identities, ownership, modes
  and mount boundaries on reuse. Before a new worker starts, it reads the
  tree in bounded batches using open directory handles. Special files,
  hard links and submounts, including same-device binds, prevent admission.
  It checks symlink metadata without traversing the link. Keep the volume
  trusted and exclude external writers and nested mounts.
- Only `tasks/<id>/<leaf>` is mounted at `/workspace/<leaf>`. Docker uses a
  private non-recursive bind. Kubernetes uses that exact PVC subpath and a
  matching admission rule. The wrapper verifies the parent and run mount
  IDs, refuses sibling entries or nested mounts and pins every component
  of the working directory. The Linux runtime must expose procfs mount
  information and allow Landlock ABI 3 or later. Missing support stops
  execution. System software remains readable. Temporary storage, home and
  caches for commands live under the assigned directory.
- One task keeps at most one active worker assignment. Concurrent commands
  with the same directory and egress policy can run together. Requests for
  another assignment wait in arrival order. A switch retires the old worker
  before starting the new one, so in-memory processes and scratch storage
  disappear. Files under the assigned directory persist. Queueing, startup
  and network checks consume the call's lifetime. A cancelled or revoked
  request cannot restart a retired assignment.
- The task still shares a numeric UID, kernel, resource budget, network
  policy and stop boundary. The main agent and planner can access each
  other's files. A timeout can end other commands on the same worker.
  Landlock has limited coverage of metadata and existing descriptors.
  Panel tools, browsers and external services have separate boundaries.
  Strict mode rejects task-wide stdio MCP. This deployment has a single
  administrator and provides no tenant boundary.

## Components

1. **`safeguard` (panel)**: API, UI, DB-only tools (`report_finding`, `insert_assets`,
   `record_fact`). The supplied Compose configuration keeps the engine socket
   off the panel. Database, file and other panel-side tools retain their own
   trust boundaries.
2. **`safeguard-runner`** listens on `:8789` on the internal `runner-net` in
   the supplied Compose stack. It is the only service mounting the engine
   socket, from `SAFEGUARD_DOCKER_SOCK` on the host to `/var/run/docker.sock`
   in the runner. Every endpoint, including `GET /v1/health`, requires the
   configured bearer token. Deployment, task and component labels identify
   managed workers and proxies.
3. **`safeguard-worker-<owner>-<id>` (`safeguard-worker:local`)**: Runs as `10001:10001`,
   `--read-only`, `--cap-drop ALL`, `--security-opt no-new-privileges:true`,
   `--pids-limit 1024`, `--memory 2g`, `--cpus 2`, bounded `tmpfs` on `/tmp` and
   `/home/exec` and a single writable workspace mount. Strict mode mounts the
   assigned leaf. Explicit shared mode mounts the task at `/workspace`.
   The worker joins only its task's internal network by immutable Engine ID.
4. **`safeguard-egress-<owner>-<id>` (`safeguard-egress-proxy:local`)**: Attached to
   `safeguard-task-<owner>-<id>` and `egress-net`. Enforces the task's exact host, domain suffix and CIDR
   allowlists (deny by default, blocking RFC1918, loopback, link-local, metadata
   endpoints `169.254.169.254`, `fd00:ec2::254`, `168.63.129.16`, `100.100.100.200`,
   and non-public/special-use IPv6 outside global unicast `2000::/3` unless explicitly in `SAFEGUARD_SCOPE_CIDRS`) on both HTTP/HTTPS CONNECT
   (`:3128`) and SOCKS5 (`:1080`) with address pinning at the proxy.
   No scope opens loopback, the unspecified addresses, link-local
   (`169.254.0.0/16`, `fe80::/10`), `168.63.129.16`, `100.100.100.200`,
   `fd00:ec2::254`, `fd20:ce::254`, the subnets of `egress-net` (every task's
   proxy is on it) and of the task network, the gateway of every bridge network
   (an address of the Docker host), or the NAT64 forms of the denied IPv4
   ranges: the runner reads the networks when it creates the proxy and passes
   the list as `SAFEGUARD_NEVER_CIDRS`. The host's other addresses (LAN, public)
   may remain reachable if authorized by the effective policy.
   `SAFEGUARD_TASK_DNS` can pin the proxy's resolver; the worker never resolves
   names. Logs one JSON line per connection to `/app/data/egress-audit/<id>/egress.jsonl` and stdout.

Docker resource names may use a compact hash of the deployment ID and task ID
to keep names unambiguous. Use immutable IDs and labels when inspecting resources.
The [runner and recovery guide](security/runner-leases-and-scope-review.md)
describes deployment identity, storage requirements and upgrade order.

## Running with the sandbox

Use the following commands for a **new installation**. The panel, runner, worker
and proxy need matching builds. On Docker the runner must be able to verify its
actual, separate workspace and audit mounts in strict mode, even when absolute
host paths are configured. On Kubernetes use a dedicated namespace, trusted
volumes, working network policies and matching admission rules.

For a new checkout installation, configure `SAFEGUARD_RUNNER_TOKEN` before building.

```bash
docker compose build safeguard safeguard-runner
docker compose --profile build-only build safeguard-worker safeguard-egress-proxy
docker compose up -d
```

Use a verified compatible image set for a prebuilt deployment. Confirm that
`SAFEGUARD_IMAGE_TAG` and any component overrides refer to matching builds.
Verify the protocol and worker wrapper in the selected build.

```bash
docker compose -f docker-compose.ghcr.yml --profile build-only pull
docker compose -f docker-compose.ghcr.yml up -d
```

`docker-compose.sandbox.yml` is kept as a compatibility overlay; it is no longer
required.

### Startup and upgrade checks

Use one active panel per database and one active runner per deployment.
When privilege dropping is enabled, the panel takes exclusive
`.safeguard-panel.lock` files under the data root and its `tasks` and `sessions`
roots before permission migration. Separately, the production panel holds a
PostgreSQL session advisory lock before schema migration and recovery. Provide
a dedicated session-affine connection. A lost dispatch lock stops admission.

The runner holds `.safeguard-runner.lock` on the trusted audit root before
recovery. All replacements must use that same volume. Preserve the Docker
owner file `.safeguard-deployment`. Do not copy its identity into another
active installation on the same engine. Lock files remain after
exit. Do not delete or replace them. Local locking checks cannot verify
cross-node exclusion or recover an unreachable node. Verify the storage's
cross-node locking behavior, or fence the old node and verify old work has
stopped before failover.

On Kubernetes preserve `.runner-kube/` on that same audit volume. The first
leased recovery records verified legacy object UIDs once. It can resume an
interrupted migration from `.initialized`. After migration, a matching name,
label or task annotation alone cannot authorize cleanup. Keep the marker and
all task records, including pending creates. Unknown or changed objects block
recovery. If a creation response was completely lost, reconcile the named
object independently. Retry cleanup after confirming absence. The runner
requires a named 404 before clearing an unconfirmed creation intent.

Docker requires an external bridge for the egress proxy and an internal
bridge for the task. The runner checks both IDs and their subnets before
attaching a new proxy. An unavailable network inventory blocks allocation.
Inventory responses are limited to 32 MiB and 16,384 entries on either
backend. Individual object responses are limited to 4 MiB.

Follow the [offline upgrade checklist](../INSTALL.md#update-and-back-up).
Stop the old panel, runner and associated resources before migration. Preserve
the deployment identity, workspaces, audit volume, keys, archives and database.
Unlabelled legacy resources need manual ownership checks. A newly started
runner retires managed resources that cannot renew. A successful restart
does not certify resources outside its deployment.

Check authenticated `GET /v1/health` for backend availability and a matching
pair of `run_isolation` and `lease_protocol`. Required mode uses protocol 3
and `--restrict-run-v3`. Explicit shared mode uses protocol 2. Both use
the existing `/v2/tasks/...` HTTP routes. This checks configuration and
connectivity. A disposable execution with synthetic inputs checks the worker
kernel and prepared directory. When runner service is unavailable, required
sandbox mode blocks task admission and can pause affected tasks. It has no
automatic local fallback.

### Tool availability in required mode

Task commands use the tools installed in the worker image. The stock worker
includes Bash, curl, DNS utilities, Git, jq, Nmap, Python, and the pinned web
scanner toolchain: `nuclei` (with the baked template set at
`/opt/nuclei-templates`), `sqlmap`, `katana`, `dalfox`, `subfinder`, `httpx`,
`ffuf`, and the bundled wordlists at `/opt/wordlists`. The panel and worker have
separate package lists in [the panel Dockerfile](../Dockerfile) and [the worker
Dockerfile](../Dockerfile.worker). The task egress policy also applies to any
runtime dependency downloads initiated inside the worker; scanners must use the
worker's `HTTP_PROXY`/`HTTPS_PROXY`/`ALL_PROXY` and CA environment rather than
bypassing the recording proxy. `bbot`, Node/npm, `playwright-cli`, Impacket,
Hashcat, Hydra, John, and other heavier post-exploitation tools are not in the
stock worker image; they remain available in the full panel image or in the
optional full worker image described below, and a skill that needs one should
check `command -v` and record a capability gap instead of assuming it is
present.

### Optional full worker image

The stock worker is intentionally lean. For engagements that need the heavier
toolchain inside the strict per-task sandbox, build the optional full worker:

```bash
docker compose --profile worker-full build safeguard-worker-full
# then point the runner at it in .env:
SAFEGUARD_WORKER_IMAGE=safeguard-worker-full:local
docker compose up -d safeguard-runner
```

With the prebuilt GHCR images:

```bash
docker compose -f docker-compose.ghcr.yml --profile worker-full pull
# .env: SAFEGUARD_WORKER_IMAGE=ghcr.io/telagod/safeguard-worker-full:<tag>
```

The full worker keeps the same isolation contract (uid/gid 10001, read-only
rootfs, `cap_drop ALL`, `no-new-privileges`, per-task internal network and
egress proxy) and adds:

- `bbot` 3.0.2 in a Python 3.12 venv with module dependencies and a seeded
  cache/tools directory, so `bbot -y --no-deps ...` works as uid 10001;
- Impacket (pip 0.13.1, with both `GetUserSPNs.py` and `impacket-GetUserSPNs`
  names), Paramiko, Scapy, Certipy, BloodHound Python (`bloodhound-python`),
  `ldapsearch`, `smbclient`, `rpcclient`, and `kinit`;
- Hashcat, Hydra, John, Ncrack, ssh-audit, sshpass, whois, arp-scan, arping,
  fping, netdiscover, net-tools, nfs-common, rpcbind, sqlite3, xxd;
- `jadx` 1.5.0 with a headless JRE;
- Node 22, `playwright-cli`, `playwright-mcp`, and Chromium.

The image is much larger (about 4.6 GB) and takes longer to build. The task
egress proxy still enforces scope: tools that do not honor `HTTP_PROXY`/SOCKS5
(for example Impacket and Hydra) cannot reach an external target through the
strict proxy; use them for offline/local work or an explicitly authorized
deployment. Chromium runs with `--no-sandbox` in this image because the worker
has no setuid helper, same as the panel image. `bbot`'s cache is copied into
the writable `/home/exec` tmpfs on first use; its tools directory is a writable
directory of symlinks into the read-only `/opt/bbot-home/tools`. `bbot`'s HTTP
modules honor the worker proxy, while DNS/raw-socket modules may be blocked by
the strict egress proxy.

`nmap` on the worker PATH is a TCP connect scan through the task proxy
([cmd/safeguard-nmap](../cmd/safeguard-nmap), installed as `/usr/local/bin/nmap`). The
worker has no default route and stock nmap ignores `ALL_PROXY`, so
`/usr/bin/nmap` reports every port of an approved destination `filtered
(net-unreach)`. The shim makes one SOCKS5 CONNECT through the task proxy per
destination and port, so the proxy's scope, never-list and audit log decide every
connection. A port is `open` only when the proxy made the connection. Every
other port is `inconclusive`, because the proxy refuses an out-of-scope or
denylisted address, a closed port, a filtered port and an unreachable host
alike; a scan with no usable proxy says so and exits 1. It takes `-sT -Pn -n
-6 -p -oN -oX --open --reason -v -d -T --max-rate --max-retries
--unprivileged` and single IP address or host name endpoints, refuses raw SYN,
UDP, ICMP and other raw-packet modes, and is bounded to 1024 connections per
run, 16 in flight (1 at `-T0` to `-T2`), 10 seconds per connection and 5
minutes per run. Version detection (`-sV`), default scripts (`-sC`) and other
script options (`--script`) are not supported and are refused with the list of
supported options; OS detection (`-O`) and `-A` are refused as raw-packet
modes. Results of the stock `/usr/bin/nmap` in the worker, `filtered` or
`net-unreach`, are inconclusive, not evidence that a port is closed or
filtered. Without `-p` it checks
the 1000 most frequent ports of nmap's services file. The proxy resolves a host
name destination, so the `-oX` output of such a scan has no address and
`ingest_scan_output` skips it: scan the address to ingest the result.

### Retests and other derived sessions

A sandboxed finding retest uses a separate consumer and workspace under
`tasks/retest-<conversation-id>`. It can inherit current source-task policy.
Evidence, retest notes and conversation approvals alone grant no egress.
The workspace name alone cannot establish command access. Lease registration,
an active grant and, in strict mode, the assigned leaf are prerequisites.
Review the transcript and any cleanup receipt after a failed or cancelled
retest. Missing runner access, an unsupported workspace or denied egress
can leave a result unconfirmed.

## Startup permission migration

With a root server and executor privilege dropping enabled, the first start
repairs existing task/session workspace permissions recursively. Successful
directory migrations are recorded in `<data>/.exec-permissions-v1` (root-owned,
0700, outside task archives). Later starts check task/session/run directory
metadata without opening the contents of unchanged, migrated workspaces.
The migration also updates existing task, worker and session spill directories
when the executor group changes. On Linux, cache hits still check for nested
mounts. Dedicated storage volumes can be mounted at the designated layout
roots, such as `tasks` and `spill/tasks`. A bind mount inside an individual
workspace or on an individual file blocks the affected operation.

The v4 record invalidates older migrations once. Historical files and
directories directly under a task lose permissions for other users while
keeping executor group access. Inner file modes follow the existing migration
rules. Operator screenshots under `uploads/` remain private to the panel.
A legacy top-level file with multiple hard links and access for other users
requires manual review. Migration refuses to change a file with an external
alias. Existing plaintext stays byte-for-byte intact.

Missing records, a changed executor UID/GID, replaced directories, changed root
permissions or direct additions/removals trigger another migration of that
directory. Archive restores always repair the extracted tree. Records are
published only after successful migration of a stable directory snapshot; an
interrupted pass or additions/removals during the walk are retried. Replacing
the directory during migration fails startup rather than certifying a different tree.
Without a cache (including archive restores), concurrent writes do not add a
new failure condition; ordinary I/O and hard-link errors still fail the repair.

This is a **first-start migration**, not a recurring permission repair. Unlike
previous releases, a restart does not repair files or directories newly created
below an already-migrated root: nested 0600/0700 entries stay that way, and may
be inaccessible to the executor. After an external restore or manual changes **inside** an
existing workspace, remove `<data>/.exec-permissions-v1` while SAFEGUARD is stopped
to force a complete repair at the next start. Preserve file permissions when
copying data. A data directory writable by other users cannot safely hold these
records, so it retains the full startup walk.

Isolation self-tests, key protection and recursive repair's symlink/hard-link
checks remain enabled. Traffic blob permission enumeration is unchanged. Startup
logs report reused/migrated directory counts and elapsed permission-setup time.

The permission cache does not replace the runner's first-use directory checks.
Inspect older shared workspaces on an offline copy before changing modes.

## Execution leases and recovery

Each call uses a single-use ticket bound to a consumer, operation and policy
revision. Strict tickets also bind the digest of the decoded execution request,
including the assigned run, arguments, environment, directory and egress policy. The panel checks dispatch ownership and current authorization before
renewing every 15 seconds. The runner measures the 45-second lease from the
last successful grant or renewal using a local monotonic clock. A renewal in
transit can arrive after disconnection. Expiry cancels the request and starts
cleanup. Storage and backend response times affect when a stop can be confirmed.

Idle workers also enter cleanup after 45 seconds. Worker rotation begins after
50 minutes of use and allows in-flight calls to drain. The command timeout
ceiling is 60 minutes, with a separate allowance for preparation and cleanup.
A submitted command is never automatically replayed by the lease client.
The independent worker lifetime limit is two hours and depends on a functioning
runtime and kernel. These time limits cannot undo actions already sent externally.

| Task status | Operator action |
| --- | --- |
| `stopping` | Work is still exiting. Wait for an updated status. |
| `stop_unconfirmed` | Keep the task paused. Check backend and audit storage. |

Retry the pause once the cause has been corrected. Retry a pending delete or
archive through its original operation. For revocation the panel checks both
the consumer and the revision on the receipt. The runner checks resource removal and persists
completion before confirming revocation. Keep the journal intact when cleanup
fails. See [recovery details](security/runner-leases-and-scope-review.md).

### Worker cleanup after execution errors

The runner attempts worker removal after timeout, cancellation or stream
failure, including when Docker cannot confirm that an execution ended. Removing
the worker can terminate **other concurrent commands in the same task**.
A later authorized call can create a replacement. Workspace files persist.
Successful commands may leave services running until the worker is reclaimed.

Cleanup targets the captured worker ID. Failure keeps a hold for retry and
requires separate confirmation of the remaining proxy and network resources.

Run the sandbox's unit and simulated Engine checks on a disposable source
copy with real integration tests disabled. Tests against real Docker or
Kubernetes deployments have separate prerequisites. Check the [current compatibility notes](security/runner-leases-and-scope-review.md)
before interpreting older integration fixtures. Synthetic results alone do
not establish production kernel or storage behavior.

### Scope, browser and audit boundaries

- The proxy writes to its audit mount and stdout. The worker has no audit
  mount. Treat the records as proxy observations. They cannot grant approval
  and are mutable by administrators of the storage.
- A successful stop requires unambiguous backend evidence. Uncertain process
  inspection can require removal of the pinned worker. Reconcile outstanding
  holds using the [pause recovery notes](security/upgrade-notes.md#stopping-and-revocation).
- In required sandbox mode the panel skips local stdio MCP servers, including
  the default private browser MCP. Panel-side `WebFetch` and shared browser
  navigation have separate policy checks. Navigation checks alone do not
  cover all browser subrequests. Review the browser's own network containment.
- Operator grants and explicit task allow rules can authorize worker egress.
  Agent suggestions, findings and model reviews do not grant lasting operator
  approval. Separate public-access settings remain subject to deny rules.

### Operator Scope Writers & Archive Restore Semantics

| Write path | Sets `approved_by_operator` | Notes |
|---|---|---|
| `POST /api/tasks` (`TaskCreateOptions.CompanyIDs`, operator API) | `true` | Operator-selected companies at task creation |
| `POST /api/tasks/{id}/scope` (`AddOperatorScope`) | `true` | Ordinary grants may promote coverage rows. Pending or rejected historical grants require the separate versioned workflows below. |
| `POST /api/tasks/{id}/retarget` (`db.RetargetTask`) | `true` on success | Operator retarget to a new destination. A pending review cannot be bypassed by retargeting. |
| `add_task_scope` (`AddAgentScope`) | `false` | Agent coverage-only (even if `source="manual"` is passed) |
| `insert_assets` (`AddAutoScope`) | `false` | Auto-discovered coverage-only |
| `spawn_task` (`CompanyScopeByAgent: true`) | Conditional | Company inheritance requires a fully approved company inventory and an approved caller link. Only still-eligible addresses in the caller's frozen snapshot can transfer. Without a task caller, new company links remain coverage-only. |
| Archive restore | No new grants | Version 4 keeps live authorization state. Older packages restore historical scope without reviving withdrawn or unconfirmed access. |

### Tool approval and network authorization

A destination-gate decision clears the tool approval step only. The API can
include `sandbox_egress_note` to remind the operator of this distinction.
Worker network access is evaluated separately. Check operator-approved scope,
task allow and deny rules and any explicit public-access setting. Independent
grant paths may still cover a destination after one grant is withdrawn.
A worker proxy receipt does not establish how another browser or service
handled the same destination.

The panel loads approval settings in one database snapshot and saves related
changes atomically. If the snapshot fails, tool review blocks execution and
network scope review asks the operator. Each cache holds up to 512 successful
approvals. Tool reviews expire after ten minutes. They require a matching
task or conversation, worker, run directory, selected human background, policy
and complete serialized arguments. Truncated context and review payloads over
32 KiB bypass caching. Network scope decisions expire after fifteen minutes
and bind the task, reason, model generation, language and authorized scope.
Invalidating a model profile retires previous approvals.

Only a completed text stream may supply a model verdict. Missing completion,
tool calls, refusal, truncation and streams over 64 KiB or 16,384 events count
as failures. Closed review asks for human confirmation on model failure.
Freeform and network scope review retain the configured failure action,
including an explicit `allow`. Failure decisions never seed the allow caches.

### Reading the egress view

`GET /api/tasks/{id}/egress` returns the configured scope and a bounded tail of the proxy log. `exact_domains` contains single hosts. `domains` contains suffixes. `revocation_pending` means removal of an older policy still needs a receipt. `revocation_confirmed_at` records removal of old consumers. A new proxy may not have started yet. If `scope_error` is set, treat the displayed scope as incomplete.

### Historical scope review

Migration `0023` originally backfilled manual-source approvals. Earlier
automatic paths could also create those records. Migration `0047` stores
the original scope and frozen members, disables affected grants and marks
them `pending_operator_review`. Check the [source task's review record](security/legacy-scope-review.md)
and its version. An ordinary scope add cannot replace the review.

Approval can restore only unchanged members of a frozen company or collection.
If no eligible members remain, approval returns 409 and the decision remains
pending. A different 409 with `saved: true` and `revocation_pending: true`
means the decision was stored but old policy removal is still unconfirmed.
Keep the task paused and reconcile that removal before resuming. A rejected
entry requires a separate, explicit new decision against the reviewed version.
Such a new group grant takes a fresh snapshot of current members.
