#!/usr/bin/env bash
#
# vendor_release.sh — vendor ONE platform's native lib from a tari-ootle release asset.
#
# Unlike build_native.sh (which compiles the crate from a monorepo checkout with Rust),
# this downloads the prebuilt zip that tari-ootle's `ffi_libs.yml` attaches to a release,
# verifies its checksum, and vendors:
#   - the shared C header  -> internal/cffi/lib/ootle_sdk.h
#   - the static library   -> internal/cffi/lib/<goos>_<goarch>/libootle_sdk_ffi_c.a
# then records provenance. The release libs are already release-built + stripped, so no
# Rust toolchain and no monorepo checkout are needed. See docs/native-lib.md.
#
# Requires: gh (authenticated), jq, unzip. Run from anywhere.
#
# Usage:
#   vendor_release.sh --tari-platform macos-arm64 --goos darwin --goarch arm64 \
#                     --tag v0.1.0 --repo tari-project/tari-ootle
#
# A tag can carry more than one build of the same version (the asset name embeds the short
# commit: ootle_sdk_ffi_c-<version>-<short-sha>-<platform>.zip), e.g. when the release line
# is re-cut before the tag is published. The commit the tag itself points at is the one
# vendored; override with --commit <sha> to pin a different build.
#
set -euo pipefail

CRATE="ootle_sdk_ffi_c"
TARI_PLATFORM="" GOOS="" GOARCH="" TAG="" REPO="tari-project/tari-ootle" COMMIT=""

while [[ $# -gt 0 ]]; do
  case "$1" in
    --tari-platform) TARI_PLATFORM="$2"; shift 2 ;;
    --goos)          GOOS="$2"; shift 2 ;;
    --goarch)        GOARCH="$2"; shift 2 ;;
    --tag)           TAG="$2"; shift 2 ;;
    --repo)          REPO="$2"; shift 2 ;;
    --commit)        COMMIT="$2"; shift 2 ;;
    *) echo "error: unknown arg: $1" >&2; exit 1 ;;
  esac
done
for v in TARI_PLATFORM GOOS GOARCH TAG; do
  [[ -n "${!v}" ]] || { echo "error: --${v,,} is required" >&2; exit 1; }
done

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_DIR="$(cd "${SCRIPT_DIR}/.." && pwd)"
VENDOR_DIR="${REPO_DIR}/internal/cffi/lib"
PLAT="${GOOS}_${GOARCH}"
PLAT_DIR="${VENDOR_DIR}/${PLAT}"

sha256_of() {
  if command -v sha256sum >/dev/null 2>&1; then sha256sum "$1" | awk '{print $1}';
  else shasum -a 256 "$1" | awk '{print $1}'; fi
}
check_sha() {  # check_sha <sha256-file> (run in the dir holding both files)
  if command -v sha256sum >/dev/null 2>&1; then sha256sum --check "$1";
  else shasum -a 256 --check "$1"; fi
}

WORK="$(mktemp -d)"
trap 'rm -rf "${WORK}"' EXIT

# Resolve the commit whose build to vendor. A release can hold assets from several commits,
# so the asset glob is narrowed to one — the tag's own target commit unless --commit pins
# another. The short sha in the asset name may be longer than the 7 chars matched here, hence
# the trailing wildcard.
if [[ -z "${COMMIT}" ]]; then
  # gh's own stderr is left alone: an expired token or a network blip must not read as
  # "this tag has no commit", which would send the maintainer looking for --commit.
  COMMIT="$(gh api "repos/${REPO}/commits/${TAG}" --jq '.sha' || true)"
  [[ -n "${COMMIT}" ]] || { echo "error: could not resolve the commit for ${REPO}@${TAG} (see the gh error above); pass --commit to pin one" >&2; exit 1; }
fi
SHORT_SHA="${COMMIT:0:7}"

echo "==> Downloading ${CRATE} ${TARI_PLATFORM} from ${REPO}@${TAG} (${SHORT_SHA})"
# The non-musl linux-x86_64 pattern intentionally excludes the *-linux-x86_64-musl.zip asset
# (different suffix). Includes prereleases/drafts via --pattern on the resolved tag.
gh release download "${TAG}" --repo "${REPO}" --dir "${WORK}" \
  --pattern "${CRATE}-*-${SHORT_SHA}*-${TARI_PLATFORM}.zip" \
  --pattern "${CRATE}-*-${SHORT_SHA}*-${TARI_PLATFORM}.zip.sha256"

# The local glob deliberately drops ${SHORT_SHA}: it inspects what actually landed in WORK
# rather than re-asserting the download pattern, so an asset the pattern let through for a
# different commit is still caught by the == 1 check below.
# The "no asset" arm is defence in depth — `gh release download` already exits non-zero when
# no --pattern matches, so under `set -e` a wrong commit dies above, not here.
ZIPS=()  # bash 3.2 (macOS) has no mapfile
for z in "${WORK}"/${CRATE}-*-${TARI_PLATFORM}.zip; do [[ -e "$z" ]] && ZIPS+=("$z"); done
(( ${#ZIPS[@]} > 0 )) || { echo "error: no ${TARI_PLATFORM} asset for ${SHORT_SHA} in ${REPO}@${TAG}" >&2; exit 1; }
(( ${#ZIPS[@]} == 1 )) || { echo "error: ${#ZIPS[@]} ${TARI_PLATFORM} assets matched ${SHORT_SHA}: ${ZIPS[*]}" >&2; exit 1; }
ZIP="${ZIPS[0]}"
BASE="$(basename "${ZIP}")"

echo "==> Verifying checksum"
( cd "${WORK}" && check_sha "${BASE}.sha256" )

echo "==> Extracting ${BASE}"
EXTRACT="${WORK}/extract"
mkdir -p "${EXTRACT}"
unzip -q "${ZIP}" -d "${EXTRACT}"
if [[ -n "$(find "${EXTRACT}" -type l -print -quit)" ]]; then
  echo "error: refusing archive containing symlinks: ${BASE}" >&2
  exit 1
fi

LIB_SRC="$(find "${EXTRACT}" -type f -name 'libootle_sdk_ffi_c.a' -print -quit)"
HEADER_SRC="$(find "${EXTRACT}" -type f -name 'ootle_sdk.h' -print -quit)"
[[ -f "${LIB_SRC}" ]]    || { echo "error: libootle_sdk_ffi_c.a not in ${BASE}" >&2; exit 1; }
[[ -f "${HEADER_SRC}" ]] || { echo "error: ootle_sdk.h not in ${BASE}" >&2; exit 1; }

mkdir -p "${PLAT_DIR}"
echo "==> Vendoring header    -> ${VENDOR_DIR}/ootle_sdk.h"
# Normalise to LF: the header is byte-identical across platforms EXCEPT that the Windows
# runner packages it with CRLF, so whichever platform is vendored last would otherwise decide
# the committed line endings and churn the file on every re-vendor.
tr -d '\r' < "${HEADER_SRC}" > "${VENDOR_DIR}/ootle_sdk.h"
LIB_DEST="${PLAT_DIR}/libootle_sdk_ffi_c.a"
echo "==> Vendoring staticlib -> ${LIB_DEST}"
cp "${LIB_SRC}" "${LIB_DEST}"

# Asset name is ootle_sdk_ffi_c-<version>-<short-sha>-<platform>.zip. Recover version + the
# monorepo short commit as the asset spells it (platform may contain hyphens, so peel from
# both ends).
MIDDLE="${BASE#${CRATE}-}"; MIDDLE="${MIDDLE%-${TARI_PLATFORM}.zip}"
CRATE_VERSION="${MIDDLE%-*}"
SHORT_SHA="${MIDDLE##*-}"

json_escape() {
  local s="$1"
  local esc=$'\033'
  s="$(printf '%s' "${s}" | tr -d '\r' | sed -E "s/${esc}\\[[0-9;]*[A-Za-z]//g" | tr '\n\t' '  ' | LC_ALL=C tr -d '\000-\037')"
  s="${s//\\/\\\\}"
  s="${s//\"/\\\"}"
  printf '%s' "${s}"
}

# The upstream zip's own provenance.json records the linker's real native-lib needs
# (`cargo rustc -- --print native-static-libs`). Carry it through: it is the source the cgo
# LDFLAGS in internal/cffi/cffi.go are derived from when a platform fails to link with
# undefined symbols (see docs/native-lib.md). Strip CR + any ANSI colour the build captured.
UPSTREAM_PROV="$(find "${EXTRACT}" -type f -name 'provenance.json' -print -quit)"
NATIVE_LIBS=""
if [[ -f "${UPSTREAM_PROV}" ]]; then
  NATIVE_LIBS_RAW="$(sed -nE 's/.*"native_static_libs"[[:space:]]*:[[:space:]]*"([^"]*)".*/\1/p' "${UPSTREAM_PROV}" | head -n1)"
  # Unescape already-escaped JSON backslashes once before re-escaping so round-tripping
  # an upstream provenance.json does not double backslashes.
  NATIVE_LIBS_RAW="${NATIVE_LIBS_RAW//\\\\/\\}"
  NATIVE_LIBS="$(json_escape "${NATIVE_LIBS_RAW}")"
fi

ABI="$(sed -nE 's/^[[:space:]]*const[[:space:]]+ExpectedABIVersion[[:space:]]*=[[:space:]]*"([^"]+)".*/\1/p' "${REPO_DIR}/internal/cffi/cffi.go" | head -n1)"
[[ -n "${ABI}" ]] || { echo "error: could not extract ExpectedABIVersion from cffi.go" >&2; exit 1; }
ABI="$(json_escape "${ABI}")"
PLAT_JSON="$(json_escape "${PLAT}")"
REPO_JSON="$(json_escape "${REPO}")"
SHORT_SHA_JSON="$(json_escape "${SHORT_SHA}")"
TAG_JSON="$(json_escape "${TAG}")"
BASE_JSON="$(json_escape "${BASE}")"
CRATE_VERSION_JSON="$(json_escape "${CRATE_VERSION}")"
SIZE="$(wc -c < "${LIB_DEST}" | tr -d ' ')"
SHA="$(sha256_of "${LIB_DEST}")"

cat > "${PLAT_DIR}/provenance.json" <<EOF
{
  "platform": "${PLAT_JSON}",
  "source": "release-asset",
  "monorepo_remote": "https://github.com/${REPO_JSON}",
  "monorepo_commit": "${SHORT_SHA_JSON}",
  "release_tag": "${TAG_JSON}",
  "asset": "${BASE_JSON}",
  "crate_version": "${CRATE_VERSION_JSON}",
  "abi": "${ABI}",
  "profile": "release",
  "strip": "(stripped upstream by tari-ootle ffi_libs.yml)",
  "native_static_libs": "${NATIVE_LIBS}",
  "size_bytes": ${SIZE},
  "sha256": "${SHA}"
}
EOF
echo "==> Wrote ${PLAT_DIR}/provenance.json"
echo "==> Done. Vendored ${PLAT} from ${REPO}@${TAG} (${BASE})."
