# Task archive upgrade and recovery

## Before upgrading

Keep a consistent backup of PostgreSQL, traffic storage, evidence, the task workspaces and the archive packages. Keep the pre-upgrade copy until the restored task and its history have been checked. An older server cannot read task format 4. Existing archives stay in their original format until restored and archived again.

The upgrade preserves report text and notification event bodies. Migration 0043 holds unsent deliveries that predate recipient tracking. Check the held count and original event history after upgrading. Changing a recipient, subscription filter or enabled state holds existing unsent deliveries. Older events awaiting distribution receive no new recipient association. Archiving also closes undistributed task events and holds outstanding deliveries. Restore and permanent archive deletion retain those holds and the original sent receipts. Migration 0051 holds earlier in-flight deliveries with unknown acknowledgements. See [reviewing receipts](security/receipts.md) before removing a channel.

## What can be restored

| Task format | Traffic format | Recovery behavior |
| --- | --- | --- |
| 4 | 3 | Task-owned exchanges include completed stream messages, binary bodies and rewrite history. Finding history includes retests, verification runs, action reports, evidence bindings and references to surviving global records. |
| 1–3 | 1 or 2 when present | Host-based traffic stays unassigned. Version 1 carries no rewrite history. Version 2 records only the applied state and available rule IDs. The original task package determines which history exists. |

Task format 2 introduced separately streamed model records. Task format 3 introduced finding evidence snapshots. Earlier task packages can lack retests, verification runs, reports and external links. A warning identifies missing historical coverage on restore. Recover absent material from an independent backup.

Format 4 preserves live scope approvals in PostgreSQL. Revocations, removed scope owners and changed global associations take precedence over the package. Older packages never supply live authority. Only newly inserted network scopes with evidence of an original grant enter [operator review](security/legacy-scope-review.md). Explicitly withdrawn grants and ordinary proposals stay inactive. References from findings, reports and graph nodes do not grant asset ownership. Restoring one task never reapplies another task's old asset membership.

A restored nonterminal task stays paused. Incomplete initialization remains pending. Task and model configuration revisions advance to invalidate stale work. Goal revisions, revoked proofs, verification decisions and their evidence versions remain historical records.

## Storage and resource planning

The format remains v4 with v3 traffic. A package can be much smaller than its extracted data. Budget space for the uncompressed workspace, traffic, evidence, temporary model history, pending uploads, database writes and recovery copies. Complete a trial restore using synthetic data before assigning capacity.

- `SAFEGUARD_ARCHIVE_MANIFEST_MIB` limits the in-memory JSON metadata in whole MiB. It defaults to 256. The panel checks the combined table budget during the database snapshot, the serialized document during packaging and the manifest header and file length during recovery. A size error leaves the original material available. Large older packages may require a higher setting on a recovery host. With Compose, set the variable on the panel. With Helm, use `panel.env`. Invalid settings fail the archive operation.
- This limit is independent of the workspace exclusion policy and the package safety limits of 1,000,000 entries and 128 TiB of file content. It does not cap process memory. Individual SQL rows, intermediate buffers, decoded metadata, index lookups and the compression window also need memory. Size the limit below the available memory with headroom for concurrent panel work.
- Model records use a separate NDJSON stream. The first 128 KiB can stay in memory. Larger streams spill into a private compressed file under the staging journal, outside the payload. PostgreSQL cleanup compares the ordered stream digest and count. Other database tables are compared with the snapshot row by row. Changes block compaction.
- The writer places matching evidence and traffic blobs next to each other for compression. Both paths still contain ordinary files on extraction. No hard links or shared ownership are required. Higher-entropy, unique data may see little benefit. The compression profile favors lower working memory and can produce larger archives for repeated text.
- Migration 0053 adds a PostgreSQL index on model records by task and record number for task identifiers up to 512 bytes. Longer labels keep exact matching through the original path. Include index creation time, additional writes and WAL in upgrade planning.
- Evidence collection waits 24 hours before retiring unreferenced snapshots, commits metadata removal first and rechecks live references before unlinking old bodies. A restore with evidence installs the bodies under the same database lock and transaction used for its references. A restore without evidence skips this lock. Traffic cleanup checks the affected content hashes, including legacy references. If it cannot establish which bodies are live, keep the files and resolve the read error.

## Handling an interruption

- Keep the package, staging directories and journals together. If the commit result is unclear, recovery checks PostgreSQL before deciding whether to roll back staged files or finish cleanup. A pending sandbox teardown can keep the task paused until an explicit retry.
- A missing or changed package, conflicting identity, incomplete record set or inconsistent evidence reference stops the affected operation. A failed restore keeps its recorded package. Startup recovery retains ambiguous staged originals and can disable the archive worker until the inconsistency is resolved. Restore a verified matching backup before retrying.
- An active stream blocks packaging. New or changed traffic after export stays in the traffic store. A complete, newer exchange for the same task can survive restore. Conflicting ownership, missing required live records or broken references block consumption of the package. Do not discard either copy to force a restore.
- Before the first source move the worker flushes the staging journal, its parent chain up to the data directory and the destination directory. Restore applies the same journal barrier before installing files. The local writer synchronizes the temporary package before rename. Failed publication follows the renamed file and leaves its recovery journal if cleanup is uncertain. Directory flushes apply on Unix. Durability depends on storage honoring flushes.
- Restore synchronizes installed files and directories before committing the database. The restore journal binds the package checksum to receipts for the workspace, command output and transcripts. Each receipt covers paths, file types, sizes and regular-file contents. This adds sequential reads of the reference and installed files. The worker keeps the journal until both package removal and database finalization succeed. A cleanup retry rechecks installed files, including same-size changes, without replaying database rows or replacing the workspace.
- If an earlier version committed a restore without keeping a complete receipt, cleanup needs the original verified package. The worker reconstructs the receipt in private scratch space. Allow space for the manifest and another copy of the installed files, plus a compressed download for remote storage. Other streams pass through verification without another extracted copy. If either copy is missing or differs, preserve the task, package and journal. Recover the matching package or files from a verified backup before retrying. If neither a receipt nor the original package is available, leave the pending restore for manual review.
- Rollback checks layout and file contents before moving an installed workspace, output directory or transcript. A modified target stays in place with its journal and package. For a legacy rollback without content receipts, startup uses the verified local package or the download from that restore. Missing proof stops automatic recovery. Preserve the extraction directory, including any `download.tar.zst`, until reconciliation finishes.
- Startup repairs run and output permissions inside a private delete or archive stage before returning the files to the live tree. This includes old executor groups and operator images. The staging parents remain private. Clear unexpected mounts and review any external hard links before trying again.
- A local delete holds the package identity across the database change and refuses to replace a later file. When a package checksum is available, the new staging name includes it so a restart can verify the bytes after the database row is gone. Older reservations without a checksum or database row can only be identified by the exact server filename, matching archive IDs, mount and regular-file checks. Keep the archive volume private.
- Restore checks model records against the task that owns them. Usage rows with both identifiers must match the task and exploration. Rows with conflicting identifiers stay in the original tables. A saved side question must match its parent task, exploration and intent.
- The cleanup transaction compares locked rows with the snapshot and rechecks streamed model records in ID order. A conflicting update or excess deletion rolls back the database cleanup. Retry after outstanding writes finish.
- Workspaces spanning volumes use private temporary directories on the tasks volume. Allow space for a second copy during staging. As in the original writer, symbolic links, pipes, sockets and devices are excluded. Configured workspace exclusions still apply. A regular workspace file with multiple hard links or a changed identity stops packaging and keeps the source.

## Acceptance checks

Use isolated synthetic storage. Never exercise recovery against a production archive.

| Check | Representative regression |
| --- | --- |
| Evidence survives garbage collection and restore | `TestTaskArchiveOwnedTrafficAndFindingHistory` |
| A changed proof, initialization or model record blocks cleanup | `TestTaskArchivePreservesRevisionsAndRejectsLateProof` and `TestTaskArchiveAccountingRejectsConcurrentChanges` |
| No scope or ownership expansion | `TestTaskArchiveScopeRevocationAndLegacyCoverage` and `TestTaskArchiveAssetOwnership` |
| Old events remain closed through restore and deletion | `TestTaskArchiveHoldsOutstandingNotifications` and `TestTaskArchiveDeleteRetainsDeliveryHolds` |
| Missing legacy records retain a retryable package | `TestTaskArchiveLegacyIncompleteKeepsPackage` |
| Unclear commits and corrupt local packages retain staged sources | `TestTaskArchiveConfirmCommitAfterLostAcknowledgement` and `TestTaskArchiveStageRecoveryAfterCommit` |
| Metadata limits reject oversized documents without overwriting existing packages | `TestTaskArchiveManifestLimitAppliesBeforeRestoreOrPublication` and `TestTaskArchiveMetadataCapSpansTables` |
| Incomplete publication and restoration keep the recovery record | `TestTaskArchivePublicationReplacedFileKeepsJournal` and `TestTaskArchiveRestoreKeepsJournalForIncompleteInstall` |
| The first source move waits for its recovery journal and directory flushes | `TestTaskArchiveSyncBarrierBeforeSourceMove` |
| Recovery verifies changed files and legacy packages before rollback | `TestTaskArchiveRollbackChecksEachInstalledEntry` and `TestTaskArchiveRollbackUsesVerifiedLegacyPackage` |
| Cross-volume rollback preserves changed workspaces | `TestTaskArchiveRollbackChecksPublishedVolume` |
| Interrupted deletes respect replacement files and restart checksums | `TestTaskArchiveLocalDeleteRetainsReplacements` and `TestTaskArchiveLocalDeleteDigestSurvivesRestart` |
| Recovery uses the new executor group and retains private stages on failure | `TestPermissionMigrationRecoveryAsRoot` and `TestPermissionMigrationFailedRecoveryAsRoot` |
| Usage rows, model records and side questions retain their actual owners | `TestTaskArchiveUsageOwnershipRoundTrip`, `TestTaskArchiveRecordRestoreOwnership` and `TestTaskArchiveSideCheckpointOwnership` |
| Cleanup retries preserve old and new packages when installed files differ | `TestTaskArchiveReceiptSurvivesConsumptionFailure` |
| Evidence restoration makes progress with one available database connection | `TestTaskArchiveRestoreOneFreeConnection` |
| Traffic cleanup keeps unreadable legacy references and rejects incomplete hot rows | `TestBlobGCLegacyReadFailurePreservesBodies` and `TestTaskTrafficArchiveConflictingLiveData` |
| Volume-local staging handles interruption, rollback and retry | `TestTaskArchiveWorkspaceVolumeCopy` and `TestTaskArchiveRestoreVolumeCopy` |
