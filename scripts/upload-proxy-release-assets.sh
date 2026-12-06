#!/usr/bin/env bash
# 覆盖上传盒子代理产物到已有 GitHub Release（B 方案：不发新版本，只替换同名附件）。
# 之所以需要它：install-pt-nexus-box-proxy.sh 固定从 releases/latest/download/ 取二进制，
# 只有把附件换新，原来那条 curl 命令才会装到新代理。
#
# 用法：
#   GITHUB_TOKEN=ghp_xxx bash scripts/upload-proxy-release-assets.sh              # 覆盖 latest release
#   GITHUB_TOKEN=ghp_xxx bash scripts/upload-proxy-release-assets.sh v4.0.23      # 指定 tag
#   ASSETS="pt-nexus-box-proxy-amd64" GITHUB_TOKEN=... bash scripts/...           # 只传部分
#
# 依赖：curl、python3。PAT 需要 repo（或 public_repo）权限。
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/.." && pwd)"

REPO="${REPO:-weishouxian/PTNexus}"
TAG="${1:-}"
TOKEN="${GITHUB_TOKEN:-${GH_TOKEN:-}}"

if [[ -z "$TOKEN" ]]; then
  echo "缺少 GITHUB_TOKEN（需要 repo 权限的 PAT）" >&2
  exit 1
fi

read_version() {
  python3 - "$REPO_ROOT/CHANGELOG.json" <<'PY'
import json
import sys
with open(sys.argv[1], 'r', encoding='utf-8') as f:
    data = json.load(f)
print(str((data.get('history') or [{}])[0].get('version', '')).strip())
PY
}

VERSION="${VERSION:-$(read_version)}"
ASSET_DIR="${ASSET_DIR:-${REPO_ROOT}/dist/proxy/${VERSION}}"
ASSETS="${ASSETS:-pt-nexus-box-proxy-amd64 pt-nexus-box-proxy-arm64}"

api() {
  curl -sS -H "Authorization: Bearer ${TOKEN}" \
    -H "Accept: application/vnd.github+json" \
    -H "X-GitHub-Api-Version: 2022-11-28" "$@"
}

if [[ -z "$TAG" ]]; then
  TAG="$(api "https://api.github.com/repos/${REPO}/releases/latest" \
    | python3 -c 'import json,sys; print(json.load(sys.stdin)["tag_name"])')"
fi
if [[ -z "$TAG" ]]; then
  echo "无法解析目标 release tag" >&2
  exit 1
fi

RELEASE_ID="$(api "https://api.github.com/repos/${REPO}/releases/tags/${TAG}" \
  | python3 -c 'import json,sys; print(json.load(sys.stdin)["id"])')"
if [[ -z "$RELEASE_ID" ]]; then
  echo "找不到 tag=${TAG} 的 release" >&2
  exit 1
fi

echo "目标仓库: ${REPO}"
echo "目标 release: ${TAG} (id=${RELEASE_ID})"
echo "产物目录: ${ASSET_DIR}"
echo "待上传: ${ASSETS}"
echo

for name in ${ASSETS}; do
  file="${ASSET_DIR}/${name}"
  if [[ ! -f "$file" ]]; then
    echo "缺少文件: ${file}（先跑 bash scripts/build-proxy-release-assets.sh）" >&2
    exit 1
  fi

  existing_id="$(api "https://api.github.com/repos/${REPO}/releases/${RELEASE_ID}/assets?per_page=100" \
    | python3 -c '
import json, sys
target = sys.argv[1]
for asset in json.load(sys.stdin):
    if asset.get("name") == target:
        print(asset.get("id"))
        break
' "$name")"

  if [[ -n "$existing_id" ]]; then
    code="$(api -X DELETE "https://api.github.com/repos/${REPO}/releases/assets/${existing_id}" \
      -o /dev/null -w '%{http_code}')"
    echo "[删除] ${name} (id=${existing_id}) -> HTTP ${code}"
    if [[ "$code" != "204" ]]; then
      echo "删除失败，中止" >&2
      exit 1
    fi
  fi

  size="$(wc -c < "$file" | tr -d ' ')"
  code="$(curl -sS -X POST \
    -H "Authorization: Bearer ${TOKEN}" \
    -H "Accept: application/vnd.github+json" \
    -H "Content-Type: application/octet-stream" \
    --data-binary "@${file}" \
    "https://uploads.github.com/repos/${REPO}/releases/${RELEASE_ID}/assets?name=${name}" \
    -o /dev/null -w '%{http_code}')"
  echo "[上传] ${name} (${size} bytes) -> HTTP ${code}"
  if [[ "$code" != "201" ]]; then
    echo "上传失败，中止" >&2
    exit 1
  fi
done

echo
echo "完成。校验（GitHub CDN 可能有几秒缓存）："
for name in ${ASSETS}; do
  local_sum="$(sha256sum "${ASSET_DIR}/${name}" | awk '{print $1}')"
  echo "  ${name} 本地 sha256=${local_sum}"
done
