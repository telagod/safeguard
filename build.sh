#!/usr/bin/env bash
# SAFEGUARD cross-platform release builder.
#
# The default mode builds one destination and embeds the already-exported frontend.
# `./build.sh --release` builds and packages all supported desktop/server endpoints.
#
# Environment variables:
#   SAFEGUARD_TARGET_OS=linux             One destination OS in single-destination mode.
#   SAFEGUARD_TARGET_ARCH=amd64           One destination arch in single-destination mode.
#   SAFEGUARD_TARGETS=linux/amd64,...     Comma-separated endpoints for multi-destination mode.
#   SAFEGUARD_BUILD_VERSION=vX.Y.Z        Version embedded in the binary and archive name.
#   SAFEGUARD_OUTPUT=/path/to/safeguard       Explicit binary path in single-destination mode.
#   SAFEGUARD_OUTPUT_DIR=dist             Directory for default binary paths.
#   SAFEGUARD_PACKAGE=1                   Create a zip archive for each destination.
#   SAFEGUARD_PACKAGE_DIR=dist            Directory for release archives.
#   SAFEGUARD_COMPRESS=off                UPX mode: off, auto, or required.
#   SAFEGUARD_UPX_ARGS="--best --lzma"    Arguments passed to UPX.
#   SAFEGUARD_SKIP_FRONTEND=1             Reuse server/webui/dist (for CI artifact builds).
#   SAFEGUARD_SKIP_NPM_CI=1               Skip npm ci while rebuilding the frontend.
#   SAFEGUARD_GOSUMDB=sum.golang.org      Go checksum database.
set -euo pipefail

cd "$(cd "$(dirname "$0")" && pwd)"

info() { printf '\033[36m[*]\033[0m %s\n' "$*"; }
ok() { printf '\033[32m[+]\033[0m %s\n' "$*"; }
warn() { printf '\033[33m[!]\033[0m %s\n' "$*" >&2; }
die() { printf '\033[31m[x]\033[0m %s\n' "$*" >&2; exit 1; }

usage() {
  cat <<'EOF'
Usage:
  ./build.sh                         Build for the current OS and architecture
  ./build.sh --destination linux/amd64   Build one specific destination
  ./build.sh --release               Build and package all supported endpoints

Options:
  --release              Build the amd64/arm64 endpoints for Linux, macOS, and Windows, and generate zips
  --destination OS/ARCH       Set a single destination, e.g. windows/amd64
  --upx                  Force UPX compression of the binary (may affect compatibility on some Linux environments)
  --no-compress          No UPX; use only Go linker trimming and zip compression
  --help                 Show this help

The multi-destination list can be overridden via SAFEGUARD_TARGETS, e.g.:
  SAFEGUARD_TARGETS=linux/amd64,windows/amd64 ./build.sh --release
EOF
}

RELEASE_TARGETS_DEFAULT="linux/amd64,linux/arm64,darwin/amd64,darwin/arm64,windows/amd64"
SAFEGUARD_RELEASE="${SAFEGUARD_RELEASE:-0}"
SAFEGUARD_COMPRESS="${SAFEGUARD_COMPRESS:-off}"
SAFEGUARD_PACKAGE="${SAFEGUARD_PACKAGE:-0}"

while [ "$#" -gt 0 ]; do
  case "$1" in
    --release)
      SAFEGUARD_RELEASE=1
      SAFEGUARD_PACKAGE=1
      shift
      ;;
    --destination)
      [ "$#" -ge 2 ] || die "--destination requires an OS/ARCH argument"
      target_arg="$2"
      case "$target_arg" in
        */*)
          SAFEGUARD_TARGET_OS="${target_arg%%/*}"
          SAFEGUARD_TARGET_ARCH="${target_arg##*/}"
          SAFEGUARD_TARGETS="$target_arg"
          ;;
        *) die "destination must be OS/ARCH, e.g. linux/amd64" ;;
      esac
      shift 2
      ;;
    --no-compress)
      SAFEGUARD_COMPRESS=0
      shift
      ;;
    --upx)
      SAFEGUARD_COMPRESS=required
      shift
      ;;
    --help|-h)
      usage
      exit 0
      ;;
    *) die "unknown argument: $1 (use --help for usage)" ;;
  esac
done

command -v go >/dev/null 2>&1 || die "Go not detected (the project requires Go 1.26 or newer)"

SAFEGUARD_GOSUMDB="${SAFEGUARD_GOSUMDB:-sum.golang.org}"
if [ -z "${SAFEGUARD_BUILD_VERSION:-}" ]; then
  if command -v git >/dev/null 2>&1 && git rev-parse --is-inside-work-tree >/dev/null 2>&1; then
    SAFEGUARD_BUILD_VERSION="$(git describe --tags --always --dirty)"
  else
    SAFEGUARD_BUILD_VERSION="dev"
  fi
fi
# Release tags are commonly passed with a v prefix; keep the binary version consistent.
SAFEGUARD_BUILD_VERSION="${SAFEGUARD_BUILD_VERSION#v}"
# Source revision, shown by /health and the UI next to the version. Docker builds
# pass it explicitly because the build context has no .git; a local build derives
# it from the checkout.
SAFEGUARD_REVISION="${SAFEGUARD_REVISION:-}"
if [ -z "$SAFEGUARD_REVISION" ] && command -v git >/dev/null 2>&1 \
   && git rev-parse --is-inside-work-tree >/dev/null 2>&1; then
  SAFEGUARD_REVISION="$(git rev-parse HEAD 2>/dev/null || true)"
fi
SAFEGUARD_OUTPUT_DIR="${SAFEGUARD_OUTPUT_DIR:-dist}"
SAFEGUARD_PACKAGE_DIR="${SAFEGUARD_PACKAGE_DIR:-$SAFEGUARD_OUTPUT_DIR}"
SAFEGUARD_UPX_ARGS="${SAFEGUARD_UPX_ARGS:---best --lzma}"

if [ "${SAFEGUARD_RELEASE}" = "1" ]; then
  SAFEGUARD_TARGETS="${SAFEGUARD_TARGETS:-$RELEASE_TARGETS_DEFAULT}"
else
  SAFEGUARD_TARGET_OS="${SAFEGUARD_TARGET_OS:-$(GOSUMDB="$SAFEGUARD_GOSUMDB" go env GOOS)}"
  SAFEGUARD_TARGET_ARCH="${SAFEGUARD_TARGET_ARCH:-$(GOSUMDB="$SAFEGUARD_GOSUMDB" go env GOARCH)}"
  SAFEGUARD_TARGETS="${SAFEGUARD_TARGETS:-${SAFEGUARD_TARGET_OS}/${SAFEGUARD_TARGET_ARCH}}"
fi

if [ "${SAFEGUARD_SKIP_FRONTEND:-0}" = "1" ]; then
  [ -d server/webui/dist ] || die "SAFEGUARD_SKIP_FRONTEND=1 but server/webui/dist does not exist"
else
  command -v npm >/dev/null 2>&1 || die "npm not detected (building the frontend static assets requires Node.js/npm)"
  # Next.js 16 requires Node >= 20.9; CI and the Dockerfile use Node 22.
  node_ver="$(node --version 2>/dev/null | sed 's/^v//')"
  node_major="${node_ver%%.*}"; node_rest="${node_ver#*.}"; node_minor="${node_rest%%.*}"
  if [ -z "$node_major" ] || [ "$node_major" -lt 20 ] || { [ "$node_major" -eq 20 ] && [ "${node_minor:-0}" -lt 9 ]; }; then
    die "Node.js >= 20.9 is required to build the frontend (found ${node_ver:-none}); Node 22 LTS recommended. Install via nvm/fnm/NodeSource, or set SAFEGUARD_SKIP_FRONTEND=1 to reuse server/webui/dist."
  fi
  command -v rsync >/dev/null 2>&1 || die "rsync not detected"
  info "Building frontend static assets"
  if [ "${SAFEGUARD_SKIP_NPM_CI:-0}" != "1" ]; then
    (cd web && npm ci --ignore-scripts)
  fi
  (cd web && npm run build:static)
  info "Syncing frontend assets to server/webui/dist"
  mkdir -p server/webui/dist
  rsync -a --delete web/out/ server/webui/dist/
fi

compress_binary() {
  binary="$1"
  goos="$2"
  case "$SAFEGUARD_COMPRESS" in
    0|off|false|none)
      info "Skipping UPX: $binary"
      return 0
      ;;
    auto|required|true|1) ;;
    *) die "SAFEGUARD_COMPRESS must be off, auto, or required" ;;
  esac

  if ! command -v upx >/dev/null 2>&1; then
    if [ "$SAFEGUARD_COMPRESS" = "required" ]; then
      die "SAFEGUARD_COMPRESS=required but upx was not detected"
    fi
    warn "upx not detected; keeping the linker-compressed result: $binary"
    return 0
  fi

  before=$(wc -c < "$binary" | tr -d ' ')
  upx_args="$SAFEGUARD_UPX_ARGS"
  [ "$goos" = "darwin" ] && upx_args="$upx_args --force-macos"
  # shellcheck disable=SC2086
  if ! upx $upx_args -- "$binary"; then
    if [ "$SAFEGUARD_COMPRESS" = "required" ]; then
      die "UPX compression failed: $binary"
    fi
    warn "UPX does not support this destination format; keeping the uncompressed binary: $binary"
    return 0
  fi
  after=$(wc -c < "$binary" | tr -d ' ')
  ok "UPX compression done: $binary (${before} -> ${after} bytes)"
}

package_binary() {
  binary="$1"
  goos="$2"
  goarch="$3"
  package_name="safeguard-${SAFEGUARD_BUILD_VERSION}-${goos}-${goarch}"
  package_root="${SAFEGUARD_PACKAGE_DIR}/${package_name}"
  archive="${SAFEGUARD_PACKAGE_DIR}/${package_name}.zip"

  command -v zip >/dev/null 2>&1 || die "packaging requires zip"
  rm -rf "$package_root" "$archive"
  mkdir -p "$package_root"
  cp "$binary" "$package_root/"
  # The guardian start script is the official entry point: the page's one-click
  # update relies on it to relaunch the process after it exits; running the safeguard
  # binary directly means it never comes back up after an update. Ship only the one
  # matching the destination OS.
  if [ "$goos" = "windows" ]; then
    cp start.bat "$package_root/"
  else
    cp start.sh "$package_root/"
    chmod +x "$package_root/start.sh"
  fi
  cp -R skills "$package_root/"
  cp -R wordlists "$package_root/"
  rm -rf "$package_root/wordlists/seclists" "$package_root/wordlists/upstream" "$package_root/wordlists/.cache"
  cp config.example.json "$package_root/"
  if [ -f README.md ]; then cp README.md "$package_root/"; fi
  (cd "$SAFEGUARD_PACKAGE_DIR" && zip -q -r -9 "$(basename "$archive")" "$(basename "$package_root")")
  rm -rf "$package_root"
  ok "Release archive: $archive"
}

build_target() {
  destination="$1"
  case "$destination" in
    */*) ;;
    *) die "invalid target: $destination (must be OS/ARCH)" ;;
  esac
  goos="${destination%%/*}"
  goarch="${destination##*/}"
  case "$goos" in
    linux|darwin|windows) ;;
    *) die "unsupported OS: $goos (supported: linux, darwin, windows)" ;;
  esac

  binary_name="safeguard"
  [ "$goos" = "windows" ] && binary_name="safeguard.exe"
  if [ -n "${SAFEGUARD_OUTPUT:-}" ] && [ "$SAFEGUARD_RELEASE" != "1" ]; then
    output="$SAFEGUARD_OUTPUT"
  else
    output="${SAFEGUARD_OUTPUT_DIR}/safeguard-${goos}-${goarch}/${binary_name}"
  fi
  mkdir -p "$(dirname "$output")"

  info "Compiling ${goos}/${goarch}, version ${SAFEGUARD_BUILD_VERSION}${SAFEGUARD_REVISION:+ (${SAFEGUARD_REVISION:0:12})}"
  LDFLAGS="-s -w -buildid= -X main.version=${SAFEGUARD_BUILD_VERSION}"
  [ -n "${SAFEGUARD_REVISION:-}" ] && LDFLAGS="${LDFLAGS} -X main.revision=${SAFEGUARD_REVISION}"
  GOSUMDB="$SAFEGUARD_GOSUMDB" \
  CGO_ENABLED=0 \
  GOOS="$goos" \
  GOARCH="$goarch" \
  go build \
    -tags embedui \
    -trimpath \
    -ldflags "${LDFLAGS}" \
    -o "$output" \
    ./cmd/safeguard

  compress_binary "$output" "$goos"
  if command -v file >/dev/null 2>&1; then file "$output"; fi
  if [ "$SAFEGUARD_PACKAGE" = "1" ]; then package_binary "$output" "$goos" "$goarch"; fi
  ok "Build complete: $output"
}

write_checksums() {
  [ "$SAFEGUARD_PACKAGE" = "1" ] || return 0
  checksum_file="$SAFEGUARD_PACKAGE_DIR/SHA256SUMS"
  if command -v sha256sum >/dev/null 2>&1; then
    (cd "$SAFEGUARD_PACKAGE_DIR" && for archive in *.zip; do sha256sum "$archive"; done > "$(basename "$checksum_file")")
  elif command -v shasum >/dev/null 2>&1; then
    (cd "$SAFEGUARD_PACKAGE_DIR" && for archive in *.zip; do shasum -a 256 "$archive"; done > "$(basename "$checksum_file")")
  else
    warn "Neither sha256sum nor shasum detected; skipping SHA256SUMS"
    return 0
  fi
  ok "Checksum file: $checksum_file"
}

mkdir -p "$SAFEGUARD_OUTPUT_DIR"
if [ "$SAFEGUARD_PACKAGE" = "1" ]; then mkdir -p "$SAFEGUARD_PACKAGE_DIR"; fi

old_ifs="$IFS"
IFS=','
read -r -a endpoints <<< "$SAFEGUARD_TARGETS"
IFS="$old_ifs"
[ "${#endpoints[@]}" -gt 0 ] || die "SAFEGUARD_TARGETS must not be empty"
for destination in "${endpoints[@]}"; do
  destination="${destination//[[:space:]]/}"
  [ -n "$destination" ] || continue
  build_target "$destination"
done

if [ "$SAFEGUARD_PACKAGE" = "1" ]; then
  write_checksums
  info "Release packages generated in: $SAFEGUARD_PACKAGE_DIR"
fi
