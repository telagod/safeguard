# Upgrade and recovery notes

This release changes the panel, browser client, database, runner, worker wrapper
and egress proxy together. Plan an offline upgrade. Use the same revision for all
components. Do not leave an older runner or panel serving requests during migration.

## Before upgrading

1. Pause new work and schedules. Check for active processes and unfinished
   deliveries. Save a consistent backup of PostgreSQL, the capture database,
   data, keys, skills, archived packages, the audit volume and any external
   object store used for archives. Preserve permissions and the existing Compose
   project name. Test a restore using disposable copies.
2. Inventory the old runner's workers, sidecars, proxies and networks with the
   deployment operator. Stop old execution resources before switching. Older
   Docker resources can lack deployment labels. The new runner leaves them
   alone and cannot certify their ownership. Do not delete objects by a shared
   name prefix. Keep the original workspace and audit data.
3. For Docker Desktop, follow the [Desktop volume instructions](../../README.md#docker-desktop-on-windows-and-macos)
   before startup. Empty volume checks protect against silently selecting a new,
   empty workspace when older data exists in a different location.
4. Apply the application upgrade once using the panel's normal database startup.
   Keep all writers on this version. Review migrations 0041–0055 before
   starting. Published migrations through 0040 retain their checksums.
   Allow downtime for the scope snapshot in 0047, the new history index in
   0053 and the new writer triggers. Size the maintenance window and free
   space using a disposable copy, including WAL and backups. Review old
   [operator scope grants](legacy-scope-review.md) separately.
5. Before admitting work, verify the deployment owner, the runner's access to the
   correct volumes and the updated UI. Review paused tasks, inactive schedules,
   held notifications, outstanding receipts and incomplete archives. Check the
   previous concurrency limits against your backup. A missing group in a legacy
   database is indistinguishable from a group never configured. For rollback,
   restore the matching application and pre-upgrade storage snapshot together.

## Trust and execution boundaries

One panel grants one administrator access across all companies. A company filter
only changes what is displayed or selected. The asset pool and parts of the
history are shared. A short session tag in human approval details correlates
actions by a validated login. It cannot distinguish people sharing a login.
There is no independent second-reviewer role. Separate unrelated customers into
independent installations with separate databases, storage, keys, execution
resources and external recipients.

Use one active panel and one active runner per installation. The panel
requires a dedicated session in its PostgreSQL pool. Transaction pooling is
incompatible with this session lock. A second panel cannot become active.
Changing owners advances a database epoch after prior admission transactions
finish. Loss of the original session blocks new work and stops the panel.
[Review dispatch and accounting](dispatch-accounting.md) before resolving
unfinished reservations. For Kubernetes, dedicate a namespace and storage
claim to the installation.
Keep the deployment's audit directory persistent across restarts. The workspace
and audit roots must be separate trusted directories owned by root or the
runner, with no group or other write permission. The revocation journal must be
private to the runner. Check these permissions on a copy before restoring an
older volume.

| Setting or file | Effect |
| --- | --- |
| `SAFEGUARD_DEPLOYMENT_ID` | Optional stable Docker owner, 1–32 lowercase letters, digits or hyphens, starting with a letter or digit. The runner generates one if unset. |
| `<audit-root>/.safeguard-deployment` | Persistent Docker owner. A conflicting configured ID fails startup. Cloning this file into another live installation on the same engine duplicates ownership. |
| `<audit-root>/.runner-revocations` | Private runner state for pending and confirmed revocation versions. Keep it with the corresponding database. A mismatched or damaged copy needs operator reconciliation. |
| `SAFEGUARD_REQUIRE_MOUNT_INSPECTION=true` | Require exact, writable, separate workspace and audit mounts visible to Docker. Strict mode always requires this inspection, even for absolute host paths. The Desktop overlay enables it explicitly. |
| `SAFEGUARD_SANDBOX=required` | Route task commands through the runner. Keep the panel, runner, egress proxy and worker images in sync. |
| `SAFEGUARD_RUN_ISOLATION=required` | Default for both the panel and runner. Direct worker commands require the Landlock controls below. The Helm setting is `sandbox.runIsolation: required`. |
| `SAFEGUARD_RUN_ISOLATION=shared` | Explicit compatibility setting on both sides. Commands in one task share the worker's UID and filesystem access. Directory names alone provide no access control. |

### Per-run filesystem controls

In required mode the panel assigns `main` to the planner and main agent and
`i<N>` to an intent. The panel creates each leaf as `0:10001` with mode `02770`. Old permission
cache entries are invalidated once. Schedule time for the first permission
walk. Migration records use version 4 in the existing `.exec-permissions-v1`
directory. The first pass removes access by other users from legacy task
entries and keeps operator screenshots private. Review legacy top-level
hard links with public access before starting. The migration refuses to
change permissions through an alias. The runner refuses missing identities and working directories outside
the assigned leaf. The wrapper opens the assigned directory without
following a symlink, requires Landlock ABI 3 or newer, confines filesystem
access and launches the command from the restricted thread. A missing leaf,
incompatible worker image, blocked syscall or unsupported kernel stops the
command. There is no retry in shared mode. A freshly started strict runner
retires older managed workers before accepting traffic.

The command can read and write its own leaf. System directories remain readable
as permitted by the image. Home, cache and temporary directory variables point
to the leaf. Programs that require the shared temporary directories may fail.
Task-wide stdio MCP sidecars are disabled in this mode. Derived workflows
without an assigned, prepared run directory cannot execute commands.

This control covers direct worker commands and descendants. The planner and
main agent share `main`. Only the assigned leaf is mounted. Each task
keeps a single worker assignment. A change of leaf or policy waits for
earlier calls and retires the old worker. Files persist and processes exit.
Budget for new container startup and policy checks. The task still shares a
numeric UID, kernel, network policy, resource limits and task-wide cleanup. Metadata operations, previously
open descriptors, pre-existing hard links and channels outside the worker
filesystem require separate controls. The setting does not isolate local
panel tools, browser services or independent customers. Start with clean,
reviewed workspaces when switching modes.

### Resource identity during upgrades

Keep the trusted audit volume and its hidden `.runner-kube/` directory
across all Kubernetes runner replacements. The first leased startup
records a verified inventory of legacy objects. Subsequent starts check
the recorded namespace and object UIDs. An interrupted migration continues
from the recorded inventory. Preserve `.initialized` even when the namespace
has no active tasks. Status and labels alone are insufficient to replace
lost ownership evidence. Before retrying recovery, independently reconcile
unknown objects with the cluster administrator. A fully lost creation
response requires confirmed absence of that name.

The Docker runner pins the task and shared egress bridges by ID. Check that
the configured egress bridge exists or the runner can create it. Incomplete
or conflicting network inventories stop provisioning. Plan for a maximum of
16,384 objects and 32 MiB in a single inventory, with a 4 MiB limit per
object response.

## Stopping and revocation

Upgrade the panel, runner, worker and Helm admission rules together. The
`/v2/tasks/...` routes carry protocol 3 tickets in required mode and protocol
2 tickets in explicit shared mode. Strict mode binds the whole decoded request
to the ticket and requires `--restrict-run-v3` in the worker image. The panel rechecks authorization
on each 15 second renewal. A worker loses its lease after 45 seconds without
renewal. The runner must verify cleanup. Expiry alone does not certify that
a process has exited. Keep its audit volume and exclusive file lock available
across restarts. Recovery retires prior execution resources. See the
[runner lifecycle and historical review procedure](runner-leases-and-scope-review.md).

A pause records the hold before waiting for execution to stop. `stopping`
indicates outstanding work. `stop_unconfirmed` means the panel lacks a
trustworthy receipt. Restore runner availability and retry the pause. If a
delete or archive was interrupted, retry that operation so its persistent hold
can be retired. Failed cleanup keeps the underlying task data available.

Policy narrowing records the affected consumers and versions in PostgreSQL.
New dispatches are blocked while an earlier version needs confirmation. The
panel requests cleanup immediately on covered edits and periodically checks
outstanding records. Successful cleanup is not instantaneous when a runner
is unreachable. An old acknowledgement cannot release a newer hold. Confirm
the result in the egress view before manually resuming the task.

Single-host approvals and domain suffixes are separate. The runner protocol
uses a leading `=` for an exact host. A suffix-only export omits exact hosts
and reports that limitation. The task proxy's DNS exemption belongs to the
current task only. Dynamic addresses from the proxy audit directory cannot
grant a global exemption.

A persistent allow rule created from a pending request requires the quoted
`review_revision` in `If-Match`. The browser supplies it. A missing version
returns HTTP 428. Reread changed or expired requests. Creating the rule
leaves the original request pending.

## Scheduling and completion

The task detail response includes `work_revision` as a decimal string. Pausing,
adding work or editing a goal can invalidate a previous decision. The revision
is a version of the work being reviewed. It can change several times per run.
An unavailable read or a legacy response may omit this field. The detail view
keeps earlier control responses separate from this version. It also distinguishes
pending initialization from an interrupted partial initialization and a
settlement that needs review.

- A new task with incomplete initialization cannot start its ordinary loops.
  If no goal was written, a paused task can be reviewed and explicitly resumed.
  When partial goals or constraints exist, inspect the activity and goal list.
  Keep the task paused and archive or recreate it when its intent is unclear.
  Do not mark it initialized by hand in the database.
- A settlement conflict preserves a pause or queue owned by another operation.
  A task marked `[settlement_unconfirmed]` requires review of activity, goals
  and metered usage. Keep it paused or archive it after review. A database
  failure can prevent durable recording of the hold.
- Fixed intervals are expressed in whole minutes from 1 to 525600. The API
  accepts a limited set of unambiguous legacy interval shorthands. Calendar
  and timezone requests are rejected. Review schedules disabled with `invalid_interval`,
  `scope_lost` or `unsupported_policy` before editing. Only the
  default agent and global verification policy are supported. Each automatic
  claim consumes one due slot and records the number of earlier missed slots.
  Future dates keep their original phase. An independent cooldown of one
  period, a pending result or the task queue may delay the next start.
- Browser actions on a schedule send its exact quoted `updated_at` value as
  `If-Match`. Keep all fractional digits. A stale version returns HTTP 412.
  Omitting this header returns HTTP 428 on update, delete and manual run.
  A concurrent conflict or pending run can prevent deletion (HTTP 409).
  Deleting a settled schedule deletes its run history.
- A launch remains pending until a complete result exists. Older launch-time
  counts remain historical. Missing observations and explicit fixes are
  separate. A scope change or a completed task reopened before its observations
  were frozen cannot provide a comparable baseline.
- Trigger edits and deletions require the original quoted subscription
  revision. A recorded input links to a committed conversation and message.
  It says nothing about completion. Interrupted handoffs and events that
  commit behind a cursor cannot be replayed from the history. New merge
  settings default to `by_task`. Every merge mode observes task boundaries.
  Trigger policy updates now require the complete policy, its current
  version and confirmation before switching to unlimited concurrency.
- Channel edits, deletion and test sends use the channel's exact quoted
  `updated_at`. Keep test messages separate from delivery review. They
  always use the reviewed, saved recipient.
- Read all notification settings from `GET /api/notify/meta`. Send its
  `settings_revision` as `notify_revision` in a notification-only update to
  `PUT /api/settings` to detect stale changes. Clients omitting the field
  retain unversioned partial updates. The five notification fields are
  committed as a group. Backlink addresses must be empty or HTTP(S) URLs
  with a host and no user info, query or fragment. Review existing settings
  before resaving them.
- Review the eight concurrency fields at `GET /api/settings?dispatch=1`.
  On normal settings updates, include the returned `dispatch_revision` in
  the JSON body. Send other categories separately. An older unversioned
  client can overwrite a concurrent edit. Fixed workers must be in the
  range 1–128. Invalid limits or missing fields can block new admissions.
  To correct an invalid value, open **System settings → Runtime & Scaling →
  Check concurrency settings**. Confirm all limits before saving. Queued
  work can resume immediately. The [repair protocol](dispatch-accounting.md)
  uses a separate snapshot and a quoted `If-Match` on
  `PUT /api/settings?dispatch=repair`. If the service cannot read the
  snapshot, resolve that failure first.
- Critical pressure can reduce new dispatches to zero. Reservations use
  estimates. An in-flight call may cost more than its reservation. Unconfirmed
  accounting survives restarts. Review obligations before readmission.
- Check the [receipt and compatibility guide](receipts.md) for stale
  browser actions, unresolved notifications and history pagination.
- Coverage reports count registered assets and disclose omitted details.
  Older lesson supports need verified source versions before reuse. See
  [coverage and lesson provenance](coverage-and-lesson-provenance.md).

## Plaintext and recipients

Plaintext is part of the product. URLs, payloads, task material, findings,
reports, exports, provider requests, debug records and backups can contain
the original values. Field encryption protects selected stored configuration
and header fields. It does not cover every representation. Keep access to
these files and recipients within the same trust boundary.

Automatic action-briefing refresh uses local templates. Single-finding and
living-briefing HTTP requests use the global model only on explicit
`use_llm: true`. Single-finding model localization is limited to non-English
output. The UI asks for a one-time choice when an explicit non-English
language is selected. A failed provider request may already have sent data.
This choice applies to report generation. Other configured workflows, including
ordinary model conversations, can still receive plaintext.

Unsent deliveries from before recipient binding and pre-upgrade sends without
a receipt are held. Review them before deleting a channel. An ambiguous
external result stays on hold. Check the provider's history, record a decision
and keep the original delivery separate from any manual replacement. A review
cannot retry a message or manufacture a delivery timestamp.

Keep older archive packages until a recovery check confirms the required
history. New packages use version 4. Restore uses present-day grants and keeps
historical material separate from authority. A failed readback, changed data or
an unconfirmed commit requires reconciliation before cleanup. Allow extra time
for a second read during verification and sufficient space for a temporary copy
on separate workspace volumes. See [archive upgrade and recovery](../task-archive-integrity.md)
for the exact format limits and handling of interrupted operations. The
default archive metadata limit is 256 MiB. Larger legacy packages can require
a higher `SAFEGUARD_ARCHIVE_MANIFEST_MIB` on the recovery host. Verify available
memory and staging space in a trial restore before changing it.
