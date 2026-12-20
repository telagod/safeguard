#!/usr/bin/env bash
# Only for a disposable Linux VM. Supply the directory of prebuilt test binaries.
set -euo pipefail
if [[ $OSTYPE != linux* || ${SAFEGUARD_ISOLATED_MOUNT_TEST:-} != 1 || $# != 1 ]]; then
  echo 'Requires a disposable Linux VM, SAFEGUARD_ISOLATED_MOUNT_TEST=1 and a test binary directory.' >&2
  exit 2
fi
bins=$(realpath -- "$1")
for binary in "$bins"/{server,agent,sandbox,safeguard-exec-wrap}.test; do
  if [[ ! -f $binary || -L $binary || ! -r $binary ]]; then
    echo 'Expected four readable, regular test binaries without symlinks.' >&2
    exit 2
  fi
done
jail=$(mktemp -d)
trap 'rmdir -- "$jail"' EXIT
elevate=()
if (( EUID != 0 )); then
  elevate=(sudo -n)
fi

# Start with no CI, database or proxy environment. A new network namespace
# gives the synthetic database fixture loopback without an external interface.
"${elevate[@]}" env -i PATH=/usr/sbin:/usr/bin:/sbin:/bin HOME=/root \
  unshare --mount --propagation private --pid --fork --net \
  bash -euo pipefail -s -- "$bins" "$jail" <<'NAMESPACE'
bins=$1
jail=$2
# Dropped UIDs must be able to traverse the synthetic system directories
# even if the caller or sudo used a private umask.
umask 022
ip link set lo up
mount -t tmpfs -o mode=0755,nosuid,nodev tmpfs "$jail"
mkdir -p "$jail"/{dev,etc,proc,root,tests,tmp,usr}
chmod 1777 "$jail/tmp"
for path in /usr/bin /usr/lib /usr/lib64 /usr/sbin /usr/share /bin /lib /lib64 /sbin; do
  if [[ -L $path ]]; then
    cp -P "$path" "$jail$path"
  elif [[ -d $path ]]; then
    mkdir "$jail$path"
    mount --bind "$path" "$jail$path"
    mount -o remount,bind,ro,nosuid,nodev "$jail$path"
  fi
done
mount -t proc -o ro,nosuid,nodev,noexec proc "$jail/proc"
for device in null zero random urandom; do
  : > "$jail/dev/$device"
  mount --bind "/dev/$device" "$jail/dev/$device"
done
ln -s /proc/self/fd "$jail/dev/fd"
printf 'root:x:0:0:root:/root:/bin/sh\n' > "$jail/etc/passwd"
printf 'root:x:0:\n' > "$jail/etc/group"
printf '127.0.0.1 localhost\n' > "$jail/etc/hosts"
install -m 0600 /dev/null "$jail/etc/shadow"
install -m 0755 "$bins"/{server,agent,sandbox,safeguard-exec-wrap}.test "$jail/tests/"

exec chroot "$jail" /bin/bash -euo pipefail -s <<'TESTS'
run_group() {
  local package=$1 pattern=$2 output
  shift 2
  if ! output=$("/tests/$package.test" -test.v -test.timeout=5m -test.run "$pattern" 2>&1); then
    printf '%s\n' "$output" >&2
    return 1
  fi
  printf '%s\n' "$output"
  # A binary exiting early with status zero can still have partial PASS lines.
  if [[ $output == *'--- SKIP:'* || $output != *$'\nPASS' ]]; then
    echo "Incomplete or skipped isolated tests in $package" >&2
    return 1
  fi
  for required; do
    if [[ $output != *$'\n--- PASS: '"$required ("* ]]; then
      echo "Missing isolated test $required" >&2
      return 1
    fi
  done
}

# The pre-shared hard-link compatibility case requires a non-root owner
# and runs in the ordinary Go job. Select only root-capable tests here.
export SAFEGUARD_ISOLATED_MOUNT_TEST=1
server_groups='PermissionMigration|RunDir|ShareTask|ShareRun|ShareWith|TaskArchiveRestoreRunDirOwnership|TaskArchiveCleanupMountBoundaries|TaskArchiveLocalDeleteMounts|PrepareExecPrivilege|IsolationSelf|Exec|NormaTaskDir|SpillDir|ResolveExecPrivilege|RecoverTaskFileStages'
server_other='LockDown.*|PrepareExecPrivilegeTightensConfigFileWithoutExecDrop|IsolationSelfTestUnavailableWithoutDrop|StageTaskFilesAcrossMounts|TaskArchiveAcrossSeparateMounts|PrepareNormaTaskDirAlreadyThere|PermissionMigrationPreservesPanelAndLegacyBytes'
# Both checks need a fresh process where the irreversible flag starts clear.
run_group server '^TestExecDropShimInheritsNoNewPrivs$' TestExecDropShimInheritsNoNewPrivs
run_group server '^TestSetNoNewPrivilegesSetsTheFlag$' TestSetNoNewPrivilegesSetsTheFlag
run_group server "^Test(($server_groups).*AsRoot|$server_other)$" \
  TestPermissionMigrationOldRunModeRecordAsRoot TestTaskArchiveRestoreRunDirOwnershipAsRoot \
  TestExecCredentialNoNewPrivsAndFilteredDefaultEnvironmentAsRoot TestStageTaskFilesAcrossMounts \
  TestTaskArchiveAcrossSeparateMounts TestPrepareNormaTaskDirAlreadyThere \
  TestPermissionMigrationPreservesPanelAndLegacyBytes TestPermissionMigrationLegacyAndSessionDirectoriesAsRoot \
  TestPermissionMigrationKeepsOperatorImagesPrivateAsRoot TestExecPrivateDirectoriesRejectMountsAsRoot \
  TestPermissionMigrationRecoveryAsRoot TestPermissionMigrationFailedRecoveryAsRoot \
  TestPermissionMigrationMountBoundariesAsRoot TestPermissionMigrationSpillGroupChangeAsRoot \
  TestTaskArchiveCleanupMountBoundariesAsRoot TestTaskArchiveLocalDeleteMountsAsRoot \
  TestRecoverTaskFileStagesRefusesSubmountsAsRoot
run_group agent '^Test(ConfinedFileTools|FileToolIdentity|FileToolsRunAsExecutor|IngestOpenRunsAsExecutor|WorkerFileIsolation).*AsRoot$' \
  TestWorkerFileIsolationAsRoot TestFileToolIdentityConcurrentSwitchAsRoot TestWorkerFileIsolationMountsAsRoot
run_group sandbox '^Test(TaskSubmountsAsRoot|RunRestriction.*|ExecutionLeaseStrictWorkspaceCheck|LiveRunFixtureWithChownOnly)$' \
  TestTaskSubmountsAsRoot TestLiveRunFixtureWithChownOnly TestRunRestrictionReceiptSwitch \
  TestRunRestrictionRejectsHardLinkedSymlink
run_group safeguard-exec-wrap '^Test(RunRestriction.*|IncompleteProcessEvidenceCannotConfirmStop)$' \
  TestRunRestrictionAssignedMountAsRoot TestRunRestrictionDeniesSiblingAccess \
  TestRunRestrictionUnknownProtocolNeverExecutes
TESTS
NAMESPACE
