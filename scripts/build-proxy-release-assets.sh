#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/.." && pwd)"

require_cmd() {
  local cmd="$1"
  if ! command -v "$cmd" >/dev/null 2>&1; then
    echo "Missing command: $cmd" >&2
    exit 1
  fi
}

read_version() {
  python3 - "$REPO_ROOT/CHANGELOG.json" <<'PY'
import json
import sys
with open(sys.argv[1], 'r', encoding='utf-8') as f:
    data = json.load(f)
print(str((data.get('history') or [{}])[0].get('version', '')).strip())
PY
}

sha256_of() {
  local file="$1"
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$file" | awk '{print $1}'
    return 0
  fi
  python3 - "$file" <<'PY'
import hashlib
import sys
path = sys.argv[1]
h = hashlib.sha256()
with open(path, 'rb') as f:
    for chunk in iter(lambda: f.read(1024 * 1024), b''):
        h.update(chunk)
print(h.hexdigest())
PY
}

require_cmd go
require_cmd python3
require_cmd zip

VERSION="${VERSION:-$(read_version)}"
if [[ -z "$VERSION" ]]; then
  echo "Failed to resolve version from CHANGELOG.json" >&2
  exit 1
fi

ARCHES="${ARCHES:-amd64 arm64}"
OUT_DIR="${OUT_DIR:-${REPO_ROOT}/dist/proxy/${VERSION}}"
PROXY_ROOT="${REPO_ROOT}/proxy"
WINDOWS_STAGE_DIR="${OUT_DIR}/pt-nexus-box-proxy-windows-amd64"

rm -rf "$OUT_DIR"
mkdir -p "$OUT_DIR"

for arch in $ARCHES; do
  case "$arch" in
    amd64|arm64)
      ;;
    *)
      echo "Unsupported proxy arch: $arch" >&2
      exit 1
      ;;
  esac

  out_file="${OUT_DIR}/pt-nexus-box-proxy-${arch}"
  echo "[proxy/release] building linux/${arch} -> ${out_file}"
  (
    cd "$PROXY_ROOT"
    CGO_ENABLED=0 GOOS=linux GOARCH="$arch" go build -buildvcs=false -ldflags="-s -w" -o "$out_file" .
  )
  chmod +x "$out_file"
done

install -m 0755 "$PROXY_ROOT/install-pt-nexus-box-proxy.sh" "${OUT_DIR}/install-pt-nexus-box-proxy.sh"

# --- BDInfo 附件 ---
# install-pt-nexus-box-proxy.sh 会优先从 releases/latest/download/ 拉这三个附件
# （和代理二进制同一 CDN，国内可直连；raw.githubusercontent.com 常被墙），
# 附件名带架构后缀，避免 amd64 / arm64 互相覆盖。仓库 raw 只作为回退。
for arch in $ARCHES; do
  bdinfo_dir="${REPO_ROOT}/server/bdinfo/linux-${arch}"
  if [[ ! -d "$bdinfo_dir" ]]; then
    echo "[proxy/release] missing bdinfo dir: $bdinfo_dir" >&2
    exit 1
  fi
  install -m 0755 "$bdinfo_dir/BDInfo" "${OUT_DIR}/BDInfo-${arch}"
  install -m 0755 "$bdinfo_dir/BDInfoDataSubstractor" "${OUT_DIR}/BDInfoDataSubstractor-${arch}"
  install -m 0644 "$bdinfo_dir/liblzfse.so" "${OUT_DIR}/liblzfse-${arch}.so"
done

echo "[proxy/release] building windows/amd64 standalone package"
mkdir -p "${WINDOWS_STAGE_DIR}/bdinfo/windows"
mkdir -p "${WINDOWS_STAGE_DIR}/runtime/logs"
mkdir -p "${WINDOWS_STAGE_DIR}/runtime/pid"

(
  cd "$PROXY_ROOT"
  CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -buildvcs=false -ldflags="-s -w" -o "${WINDOWS_STAGE_DIR}/pt-nexus-box-proxy.exe" .
)

install -m 0644 "$PROXY_ROOT/start.ps1" "${WINDOWS_STAGE_DIR}/start.ps1"
install -m 0644 "$PROXY_ROOT/stop.ps1" "${WINDOWS_STAGE_DIR}/stop.ps1"
install -m 0644 "$PROXY_ROOT/start.cmd" "${WINDOWS_STAGE_DIR}/start.cmd"
install -m 0644 "$PROXY_ROOT/stop.cmd" "${WINDOWS_STAGE_DIR}/stop.cmd"
install -m 0644 "$PROXY_ROOT/bdinfo/windows/BDInfo.exe" "${WINDOWS_STAGE_DIR}/bdinfo/windows/BDInfo.exe"
install -m 0644 "$PROXY_ROOT/bdinfo/windows/BDInfoDataSubstractor.exe" "${WINDOWS_STAGE_DIR}/bdinfo/windows/BDInfoDataSubstractor.exe"
install -m 0644 "$PROXY_ROOT/bdinfo/windows/lzfse.dll" "${WINDOWS_STAGE_DIR}/bdinfo/windows/lzfse.dll"

if [[ -f "$PROXY_ROOT/runtime/logs/.gitkeep" ]]; then
  install -m 0644 "$PROXY_ROOT/runtime/logs/.gitkeep" "${WINDOWS_STAGE_DIR}/runtime/logs/.gitkeep"
fi
if [[ -f "$PROXY_ROOT/runtime/pid/.gitkeep" ]]; then
  install -m 0644 "$PROXY_ROOT/runtime/pid/.gitkeep" "${WINDOWS_STAGE_DIR}/runtime/pid/.gitkeep"
fi

windows_zip="${OUT_DIR}/pt-nexus-box-proxy-windows-amd64.zip"
(
  cd "$OUT_DIR"
  zip -qr "$(basename "$windows_zip")" "$(basename "$WINDOWS_STAGE_DIR")"
)

checksum_file="${OUT_DIR}/pt-nexus-box-proxy-sha256sums-${VERSION}.txt"
: > "$checksum_file"
while IFS= read -r -d '' file; do
  name="$(basename "$file")"
  printf '%s  %s\n' "$(sha256_of "$file")" "$name" >> "$checksum_file"
done < <(find "$OUT_DIR" -maxdepth 1 -type f ! -name "$(basename "$checksum_file")" -print0 | sort -z)

echo "[proxy/release] assets ready: $OUT_DIR"
ls -lh "$OUT_DIR"
