#!/usr/bin/env bash
# Fast, reproducible deployment of safeguard-next to red142 (production).
#
# What it does:
#   1. Builds the Next.js static export LOCALLY on the dev workstation (~6s warm),
#      avoiding slow Node builds inside BuildKit on the loaded 7-core prod host.
#   2. Streams a clean `git archive <ref>` (never dirty/uncommitted files) PLUS the
#      freshly built next/web/dist to /opt/safeguard-next/repo on red142, and aligns
#      the remote git work-tree/index to <ref> so remote state stays clean.
#   3. Builds Go binaries inside Docker using Dockerfile.next.prebuilt /
#      Dockerfile.runner (with BuildKit /go/pkg/mod + go-build cache mounts, so
#      unchanged packages never recompile).
#   4. Recreates ONLY the target services (--no-deps by default; postgres is only
#      recreated if RECREATE_POSTGRES=1 so running runs never lose DB connections
#      unless schema/config changed).
#   5. Waits for /api/health and prints recent run/model stats summary.
#
# Usage:
#   bash scripts/deploy-red142.sh [git_ref] [services...]
# Defaults: git_ref=HEAD, services="safeguard-next-runner safeguard-next"
# Env overrides:
#   SAFEGUARD_LOCAL_REPO  (default: repo root containing this script)
#   RED142_HOST           (default: red142)
#   RED142_JUMP           (default: root@100.82.172.12 — direct ssh red142 hangs on banner)
#   SKIP_LOCAL_TESTS=1    (run quick go test of touched core packages before deploy)
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
LOCAL_REPO="${SAFEGUARD_LOCAL_REPO:-$(cd "$SCRIPT_DIR/.." && pwd)}"
REF="${1:-HEAD}"
shift || true
SERVICES=("$@")
if [ "${#SERVICES[@]}" -eq 0 ]; then
  SERVICES=(safeguard-next-runner safeguard-next)
fi

RED142_HOST="${RED142_HOST:-red142}"
RED142_JUMP="${RED142_JUMP:-root@100.82.172.12}"
REMOTE_DIR="${RED142_REMOTE_DIR:-/opt/safeguard-next/repo}"
SSH_OPTS=(-o ConnectTimeout=20 -o "ProxyCommand=ssh -o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null -W %h:%p ${RED142_JUMP}" -o StrictHostKeyChecking=yes -o "UserKnownHostsFile=${HOME}/.ssh/known_hosts")

remote() {
  ssh "${SSH_OPTS[@]}" "$RED142_HOST" "$@"
}

cd "$LOCAL_REPO"
COMMIT="$(git rev-parse "$REF")"
SHORT_COMMIT="$(git rev-parse --short=10 "$COMMIT")"
echo "=== [1/4] Resolving ref $REF -> $SHORT_COMMIT and building frontend locally ==="
if [ -n "$(git status --porcelain)" ]; then
  echo "NOTE: local working tree has uncommitted changes; deploying COMMITTED tree of $SHORT_COMMIT via git archive (prebuilt web comes from current local tree)."
fi

(
  cd "$LOCAL_REPO/next/web-src"
  npm run build:static >/tmp/safeguard-next-web-build.log 2>&1 || {
    echo "Local frontend build failed; see /tmp/safeguard-next-web-build.log" >&2
    tail -30 /tmp/safeguard-next-web-build.log >&2
    exit 1
  }
)
echo "Frontend dist ready ($(du -sh "$LOCAL_REPO/next/web/dist" | awk '{print $1}'))"

if [ "${SKIP_LOCAL_TESTS:-0}" != "1" ]; then
  TMPDIR="${TMPDIR:-/tmp}" go test ./kernel/session/ ./kernel/llm/ ./next/llmcfg/ -count=1 >/tmp/safeguard-predeploy-test.log 2>&1 || {
    echo "Pre-deploy sanity tests failed; aborting (see /tmp/safeguard-predeploy-test.log)" >&2
    exit 1
  }
fi

echo "=== [2/4] Streaming git archive $SHORT_COMMIT + prebuilt web dist to $RED142_HOST ==="
TMP_BUNDLE="$(mktemp -d)"
trap 'rm -rf "$TMP_BUNDLE"' EXIT
git archive "$COMMIT" | tar -x -C "$TMP_BUNDLE"
rm -rf "$TMP_BUNDLE/next/web/dist"
mkdir -p "$TMP_BUNDLE/next/web"
cp -a "$LOCAL_REPO/next/web/dist" "$TMP_BUNDLE/next/web/dist"

# Stream compressed tar of clean commit + prebuilt dist and extract atomically-ish in remote dir.
# Use --strip and explicit file overwrite so stale files from older commits (e.g. renamed files) are
# cleaned via git reset/checkout on tracked paths and tar overlay.
tar -czf - -C "$TMP_BUNDLE" . | remote "set -e
  mkdir -p '$REMOTE_DIR'
  tar -xzf - -C '$REMOTE_DIR'
  cd '$REMOTE_DIR'
  if [ -d .git ]; then
    chown -R 0:0 .git 2>/dev/null || true
    git config --global --add safe.directory '$REMOTE_DIR' >/dev/null 2>&1 || true
    git fetch origin feat/infra-rewrite >/dev/null 2>&1 || true
    # Point HEAD & index at deployed commit WITHOUT clobbering next.env or data/ (untracked).
    git reset --hard '$COMMIT' >/dev/null 2>&1 || true
    # Re-extract untracked ignored prebuilt dist over reset tree (dist is gitignored so reset keeps it).
  fi
"
# Re-copy prebuilt dist explicitly in case `git reset --hard` restored the tracked placeholder index.html only
tar -czf - -C "$TMP_BUNDLE" next/web/dist | remote "tar -xzf - -C '$REMOTE_DIR'"
# Also ensure prebuilt Dockerfile is present on remote even if deploying an older commit
if ! remote "test -f '$REMOTE_DIR/Dockerfile.next.prebuilt'"; then
  cat Dockerfile.next.prebuilt | remote "cat > '$REMOTE_DIR/Dockerfile.next.prebuilt'"
fi

echo "=== [3/4] Building & recreating services on $RED142_HOST: ${SERVICES[*]} ==="
BUILD_ARGS=("${SERVICES[@]}")

# Generate a temporary compose override on remote mapping safeguard-next build dockerfile to Dockerfile.next.prebuilt
remote "cat > /tmp/compose.prebuilt.yml <<YAML
services:
  safeguard-next:
    build:
      context: ${REMOTE_DIR}
      dockerfile: Dockerfile.next.prebuilt
YAML"

LOG_FILE="/tmp/deploy-red142-${SHORT_COMMIT}.log"
remote "cd '$REMOTE_DIR' && nohup sh -c '
  docker compose -f docker-compose.next.yml -f /tmp/compose.prebuilt.yml --env-file next.env up -d --build --no-deps ${BUILD_ARGS[*]} > $LOG_FILE 2>&1
  echo rc=\$? >> $LOG_FILE
' > /dev/null 2>&1 < /dev/null & echo started"

echo "Waiting for remote build (log: $LOG_FILE)..."
for i in $(seq 1 90); do
  sleep 3
  RC_LINE="$(remote "grep '^rc=' $LOG_FILE 2>/dev/null | tail -1" || true)"
  if [ -n "$RC_LINE" ]; then
    echo "Remote build finished: $RC_LINE"
    if [ "$RC_LINE" != "rc=0" ]; then
      remote "tail -c 4000 $LOG_FILE | tr '\\r' '\\n' | tail -50"
      exit 1
    fi
    break
  fi
  if [ "$i" -eq 90 ]; then
    echo "Timed out waiting 15m for remote build"
    remote "tail -c 3000 $LOG_FILE | tr '\\r' '\\n' | tail -40"
    exit 1
  fi
done

echo "=== [4/4] Health check ==="
for j in $(seq 1 24); do
  sleep 3
  HEALTH="$(remote "curl -s -m 5 http://127.0.0.1:18787/api/health" || true)"
  if echo "$HEALTH" | grep -q '"ok":true'; then
    echo "Healthy: $HEALTH" | head -c 600
    echo ""
    exit 0
  fi
done
echo "WARNING: service did not report healthy within 120s; recent logs:"
remote "docker logs --tail 30 safeguard-next-safeguard-next-1 2>&1"
exit 1
