# Security Policy

## Supported Versions

SAFEGUARD is an autonomous assessment tool. Security fixes are provided only for the latest official release line. The `main` branch is not considered a stable release and may change at any time.

Only the latest release line receives security fixes. Older releases do not receive fixes; please upgrade to the latest release.

Notes:
- Please upgrade to the latest release before reporting a weakness.
- Forks, custom builds from arbitrary commits, and modified versions are not covered by official support.

## Reporting a Weakness

**Do not open a public issue for a security weakness.**

Sign in to GitHub and use the [private weakness report form](https://github.com/telagod/safeguard/security/advisories/new). You can also reach it from the repository's **Security and quality** tab under **Advisories** → **Report a weakness**. This is the only reporting channel.

Please include:
- A description of the weakness and its expected impact.
- The SAFEGUARD version and/or commit hash.
- Runtime environment (OS, Docker/local, PostgreSQL, LLM provider, etc.).
- Minimal reproduction steps (PoC).
- Logs, screenshots, or sample traffic with **sensitive data removed**.
- Suggested remediation, if available.

**Do not send** real third-party data, credentials, tokens, customer data, or unredacted sensitive content.

## Scope and Authorized Testing

SAFEGUARD is an security-assessment tool. Test only against:
- Your own SAFEGUARD deployment in a lab or local environment;
- Systems you own;
- Endpoints explicitly authorized in writing (bug bounty, assessment contract, etc.).

Testing, enumeration, or exploiting third-party systems without explicit authorization is strictly prohibited. Reports that violate this principle may be closed without action.

## Trusted Inputs and Scope Enforcement

SAFEGUARD trusts the scanner output file (`output.json`) that `ingest_bbot` reads. The `scope_distance` field carried on scope-relevant events is the scanner's own verdict and is ingested as-is: an event the scanner marks in scope (per its own `-s`/`--no-scope` configuration) is treated as in scope without being re-checked against SAFEGUARD's rule set.

The enforced trust boundary for asset insertion is `insert_assets`, which runs every candidate through `EvaluateAssetGate`: block rules always apply, and a task allow-list is enforced when one is configured. A rejected candidate returns an `insertion forbidden` error for that write. Asset membership and worker network authorization are separate decisions. `in_scope_not_asset` in the `ingest_bbot` result is a different count: in-scope events that are not asset types (findings and the like).

Accepted gap: when a task has no allow-list, there is no allow rule to apply (block rules still run), and any host carried on an in-scope event that is not blocked enters the graph as an asset. Operators who rely on the scanner's scope rules alone should configure an allow-list per task, or review `output.json` before feeding it to SAFEGUARD. Cross-checking ingested events against SAFEGUARD's own rule set would change what existing scanner configurations mean for those operators, so it is treated as a deliberate design question (see #317), not an accepted weakness.

### Historical scope and authorization

A tool approval, a model suggestion, a finding or an imported asset does not by
itself authorize worker network access. Review active task grants, explicit allow
and deny rules and any separate public-access setting. Migration `0047` suspends
affected historical network grants. [Review them on the source task](docs/security/legacy-scope-review.md)
before reuse. Approving a historic company or collection restores only eligible
members of the frozen snapshot. A later, explicit new grant uses current membership.

## Outbound Model Listing (`POST /api/llm/models`)

`POST /api/llm/models` fetches model lists from the provider endpoint and optional HTTP proxy supplied in the request. By default, SAFEGUARD allows only `http` and `https` URLs whose hosts resolve exclusively to public IP addresses (blocking loopback, RFC1918 private networks, IPv6 unique-local `fc00::/7`, link-local/cloud metadata such as `169.254.169.254`, unspecified, and multicast addresses, carrier-grade NAT `100.64.0.0/10`, the benchmarking range `198.18.0.0/15`, `192.0.0.0/24` and the reserved block `240.0.0.0/4`; a NAT64 `64:ff9b::/96` or 6to4 `2002::/16` address is judged by the IPv4 address it embeds), and enforces the same checks on redirects and at dial time. A non-200 answer from the endpoint is reported by its status only; its body is not returned. The built-in local Ollama default (`http://127.0.0.1:11434/v1`) is permitted only when the request leaves `base_url` empty for the `ollama` provider.

Operators running self-hosted LLM gateways or Ollama on a LAN or Docker bridge can allow specific endpoints with `SAFEGUARD_LLM_PRIVATE_ENDPOINTS`, a comma-separated list of exact `host:port` entries (for example, `127.0.0.1:11434,host.docker.internal:11434,192.168.1.10:11434`). A URL whose `host:port` matches an entry may resolve to a loopback or private address, or to an address in `100.64.0.0/10` or `198.18.0.0/15` (an overlay network, a fake-IP resolver), while scheme restrictions, link-local/cloud-metadata blocks, the other reserved ranges above, and redirect validation still apply; everything else stays refused. Leaving `SAFEGUARD_LLM_PRIVATE_ENDPOINTS` unset or empty keeps the strict public-only policy.

## Agent Process Isolation

### Worker commands

With `SAFEGUARD_SANDBOX=required`, task commands use a runner-managed worker.
A missing or incompatible runner does not cause a local retry.
`SAFEGUARD_RUN_ISOLATION=required` is a separate default on both the panel
and runner. Direct worker commands and their descendants require Linux
Landlock ABI 3 or later and an assigned, prepared directory. The main agent
and planner share `main`, and intents use `i<N>`. Each worker mounts only its
assigned leaf. The wrapper verifies mount IDs, rejects sibling entries and
nested mounts and restricts the command's filesystem access. System software
remains readable. Strict mode rejects task-wide stdio MCP.

A change of directory or egress policy retires the previous worker and its
processes before handoff. Commands in the same assignment may overlap. Each
task still shares a numeric UID, kernel, network policy, limits and cleanup. Landlock has limited coverage of
metadata and already-open descriptors. Browser services, external tools and
code on the panel have separate boundaries. Setting both services explicitly
to `shared` gives commands task-wide directory access. Execution leases still
apply. `SAFEGUARD_SANDBOX=off` instead enables degraded local execution.

### Panel-side files and local execution

When the panel runs as root with executor privilege dropping enabled, local
executor processes use the configured UID and GID (defaults `10001:10001`).
The panel prepares separate work directories under `tasks/<id>/main`,
`tasks/<id>/i<N>` and `sessions/<id>` and a local home under `<data>/exec-home`.
Parents are root-owned. Run directories require mode `02770`. Operator
screenshots staged for transcript previews use mode `0600`, including when
the panel restores or migrates legacy uploads. Existing
artifacts directly under a task root stay there. Permission migration removes
other-user access from legacy top-level files and directories. Public hard links
require manual review to avoid changing an unrelated alias. Group permissions can permit
other processes with the same identity to access such files. A strict worker
command has no general grant to those legacy files.

The panel keeps `keys/` (`jwt.key`, `secret.key`), configuration and the MITM
CA key under restricted permissions with privilege dropping active. On Linux
it removes configured database and model secrets from the server environment.
Protect host mounts and inherited descriptors separately.

A worker's panel file tools check its scheduled intent and working directory
and open paths relative to a confined `os.Root`. This limits access
to the assigned directory even when a pathname contains `..` or a link. The
same confinement applies to `ingest_bbot`. Other processes with write access to
the directory may change a file between inspection and use.

With privilege dropping active, the panel stores local custom-tool scripts
under the root-owned `<data>/exec-scripts`. It stores command output spills in
`<data>/spill/tasks/<id>` or `<data>/spill/sessions/<id>` outside the run
directory. New worker spills use `spill/tasks/<id>/i<N>/`. A worker file tool
may read its own intent's spills. Main and planner tools retain task-wide
review access. Parent directories use mode `0755` and spill directories use `0750`
with the executor group. Norma writes a file as `0600` and the panel updates
it to root with the executor group and `0640` after return. A local executor
may read that file by group permission. This does not grant worker commands
access to the panel's spill tree. Without privilege dropping, scripts and
spills use `.tools/` and `cmd-output/` within the run directory.

### Server-side files

With the executor privilege drop active and a configured work base,
`ingest_scan_output` opens a regular file through a confined work root with the
executor's file identity. The fallback without a work base resolves the configured
working directory as the server. Keep that root under operator control.

Chat and draft uploads check each directory component and use exclusive creation
under a pinned directory. Repeated names receive a new name. A file-manager upload
to an existing name returns HTTP 409. Workspace downloads and preview reads check
the opened regular file and reject multiple hard links on Unix and Windows.
Existing workspace edit and delete actions retain their own permission checks.
A process that can write the same leaf may still change its contents.

New `ask_operator` image references carry a digest computed when the image is
staged. The server checks the buffered bytes against that reference before
serving them. Old references lack this check. A matching digest establishes
which bytes were staged. It says nothing about the truth of the image.

Archive packaging opens workspace files beneath a directory handle, checks
regular files against the entries it enumerated and rejects multiple hard links.
A live workspace remains mutable. Stop writers before making a backup or
reconciling an interrupted move between volumes.

### Remaining boundaries

Norma writes background output under `<tmp>/norma/<session>/tasks/` inside the
server. When dropping privileges, the server creates `<tmp>/norma` as root:root
0755 before starting any agent. Startup fails if that path is a symlink, is
not a directory or is writable by the executor. A pre-existing directory under
another owner is used as found with a warning. The server leaves that directory
in place. Move it aside after reviewing its contents or configure `TMPDIR` to
point to a trusted location. Use a root-controlled path including its ancestors.
Startup follows `TMPDIR`, checks only `<tmp>/norma` and its immediate parent,
and does not check POSIX ACLs.

### Ownership and stop evidence

Use one active panel and one active runner per deployment. The production
panel holds a PostgreSQL session advisory lock before schema migration and
dispatch recovery. It also locks the data, task and session roots when
executor privilege dropping is active. The runner locks its trusted audit
root. These controls depend on cooperating processes and reliable shared
storage. They cannot exclude an independent storage copy, fence a partitioned
node or undo external actions. Isolate an uncertain node before replacement.

On Kubernetes the runner records managed UIDs and pending creations under
`.runner-kube/` on its audit volume. Preserve this directory and its migration
marker across restarts. On Docker the runner connects proxies by the verified
egress bridge ID. Incomplete inventories or unconfirmed replacements require
reconciliation before affected work resumes.

Each runner call uses a versioned, single-use ticket. The panel checks current
authority before renewing. The runner cancels expired work after the 45-second
lease and attempts cleanup. Timeouts, conflicting responses or backend errors
can leave a stop unconfirmed. Check the matching receipt and reconcile external
work before resuming. See [leases and recovery](docs/security/runner-leases-and-scope-review.md)
and [deployment notes](docs/security/upgrade-notes.md).

The Docker image has no setuid programs and `docker-compose.yml` sets `no-new-privileges`. An executor in the panel can still read world-readable files under the data directory, reach the loopback API and database if the network allows it, and use any credential it was given through the platform. Persistence tools (custom tools, MCP servers, skills) need operator approval by default.

## What to Expect

This is an open-source project maintained on a best-effort basis. We aim to acknowledge a report within about a week and keep you updated, but we cannot guarantee specific response or fix timeframes.

## If a Report Is Accepted

- We will open a private **GitHub Security Advisory** for coordination.
- We will identify the release containing the fix when it is published.
- We may request a **CVE** if the weakness qualifies.
- We will credit you or your organization in the advisory if you wish.
- Default disclosure timing: **90 days** after a fix is available, or earlier by mutual agreement. If the weakness is being proven in the wild, we may disclose earlier.

## If a Report Is Declined

We will explain the reason, for example:
- It is not a security weakness but intended behavior.
- It is outside SAFEGUARD’s scope (e.g., an issue in an LLM provider, PostgreSQL, Docker, or a browser).
- There is insufficient information to reproduce it.
- The report only states that “the tool can be misused” without identifying a specific technical flaw in SAFEGUARD.

Where appropriate, we may convert the report into a public hardening issue or feature request.

## Out of Scope

The following are generally **not** considered SAFEGUARD security weaknesses:
- Assessments or checks against systems you do not own or are not authorized to test.
- Self-XSS, spam, or brute-force without real impact.
- Large-scale DoS/DDoS or resource-exhaustion assessments.
- Social engineering targeting maintainers or users.
- Issues that exist only in third-party dependencies and do not affect SAFEGUARD.
- Reports that “SAFEGUARD can be used to assess systems” when the user has valid authorization — this is the nature of a assessment tool, not a weakness.
- Missing headers or hardening configuration without a concrete security impact.

## Safe Harbor

We welcome ethical security research. If you follow this policy and test only within authorized scope, we will not pursue legal action against you for good-faith research. This does not exempt you from applicable laws in your jurisdiction.

## Disclosure Policy

- Do not publicly disclose weakness details before a fix is available or before the coordinated disclosure period ends.
- Do not publish a public PoC without maintainer consent.
- If you do not receive a response within a reasonable time, please ping the contact channel above before disclosing.

Thank you for helping make SAFEGUARD safer.

## Key rotation & fail-closed startup

- **Fail-closed startup**: SAFEGUARD tightens the key directory to `0700` on startup
  (counteracting host bind mounts that mask the image's `0700`), verifies in
  `IsolationSelfTest` that `keys/`, `jwt.key`, `secret.key`, and `config.json`
  are unreadable by the executor UID, and refuses to start if isolation checks
  fail unless `SAFEGUARD_ALLOW_UNISOLATED=1` is explicitly set.
- **Secret rotation**: Use `scripts/rotate-secrets.sh` (see `docs/OPS.md`) to
  atomically rotate `jwt.key` and `secret.key`, re-encrypt all database secrets
  at rest in one transaction, and invalidate all active JWT sessions.
