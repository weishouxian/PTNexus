#!/usr/bin/env bash
# 创建/更新 GitHub Release 并上传 dist/release-assets/<tag>/ 下的全部附件。
# 用途：GitHub Actions 因账单问题不可用时，用本地构建产物直接发版。
#
# 用法：
#   GITHUB_TOKEN=ghp_xxx bash scripts/publish-github-release.sh                # 发 CHANGELOG 顶部版本
#   GITHUB_TOKEN=ghp_xxx bash scripts/publish-github-release.sh v4.0.24        # 指定 tag
#   ASSETS="pt-nexus-box-proxy-amd64" GITHUB_TOKEN=... bash scripts/...        # 只传指定附件
#   DRY_RUN=true GITHUB_TOKEN=... bash scripts/...                             # 只打印计划
#
# 依赖：curl、python3。PAT 需要 repo（或 public_repo）权限。
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/.." && pwd)"

REPO="${REPO:-weishouxian/PTNexus}"
TAG="${1:-}"
TOKEN="${GITHUB_TOKEN:-${GH_TOKEN:-}}"
DRY_RUN="${DRY_RUN:-false}"

if [[ -z "$TOKEN" && "$DRY_RUN" != "true" ]]; then
  echo "缺少 GITHUB_TOKEN（需要 repo 权限的 PAT）" >&2
  exit 1
fi

read_changelog() {
  python3 - "$REPO_ROOT/CHANGELOG.json" "$@" <<'PY'
import json, sys
path = sys.argv[1]
mode = sys.argv[2] if len(sys.argv) > 2 else 'version'
with open(path, 'r', encoding='utf-8') as f:
    data = json.load(f)
entry = (data.get('history') or [{}])[0]
if mode == 'version':
    print(str(entry.get('version', '')).strip())
elif mode == 'date':
    print(str(entry.get('date', '')).strip())
elif mode == 'body':
    print('\n'.join(f"- {c}" for c in (entry.get('changes') or [])))
PY
}

if [[ -z "$TAG" ]]; then
  TAG="$(read_changelog version)"
fi
if [[ -z "$TAG" ]]; then
  echo "无法解析版本号" >&2
  exit 1
fi

ASSET_DIR="${ASSET_DIR:-${REPO_ROOT}/dist/release-assets/${TAG}}"
if [[ ! -d "$ASSET_DIR" ]]; then
  echo "附件目录不存在: ${ASSET_DIR}" >&2
  exit 1
fi

if [[ -n "${ASSETS:-}" ]]; then
  ASSET_FILES=()
  for name in ${ASSETS}; do
    ASSET_FILES+=("${ASSET_DIR}/${name}")
  done
else
  ASSET_FILES=("${ASSET_DIR}"/*)
fi

BODY="$(read_changelog body)"
RELEASE_DATE="$(read_changelog date)"

api() {
  curl -sS -H "Authorization: Bearer ${TOKEN}" \
    -H "Accept: application/vnd.github+json" \
    -H "X-GitHub-Api-Version: 2022-11-28" "$@"
}

echo "仓库     : ${REPO}"
echo "版本     : ${TAG}（${RELEASE_DATE}）"
echo "附件目录 : ${ASSET_DIR}"
echo "附件数量 : ${#ASSET_FILES[@]}"
echo

# 1) 找到或创建 release
RELEASE_JSON="$(api "https://api.github.com/repos/${REPO}/releases/tags/${TAG}")"
RELEASE_ID="$(printf '%s' "$RELEASE_JSON" | python3 -c '
import json, sys
try:
    print(json.load(sys.stdin).get("id", ""))
except Exception:
    print("")
')"

if [[ -z "$RELEASE_ID" ]]; then
  echo "[release] 创建 ${TAG}"
  if [[ "$DRY_RUN" == "true" ]]; then
    echo "  (dry-run) 跳过实际创建"
  else
    PAYLOAD="$(python3 - "${TAG}" "${BODY}" <<'PY'
import json, sys
tag, body = sys.argv[1], sys.argv[2]
print(json.dumps({"tag_name": tag, "name": tag, "body": body or tag, "draft": False, "prerelease": False}, ensure_ascii=False))
PY
)"
    RELEASE_JSON="$(printf '%s' "$PAYLOAD" | api -X POST \
      -H "Content-Type: application/json" --data-binary @- \
      "https://api.github.com/repos/${REPO}/releases")"
    RELEASE_ID="$(printf '%s' "$RELEASE_JSON" | python3 -c 'import json,sys; print(json.load(sys.stdin).get("id",""))')"
    if [[ -z "$RELEASE_ID" ]]; then
      echo "创建 release 失败: ${RELEASE_JSON}" >&2
      exit 1
    fi
  fi
else
  echo "[release] 已存在 ${TAG} (id=${RELEASE_ID})"
  if [[ "$DRY_RUN" != "true" ]]; then
    python3 - "${TAG}" "${BODY}" <<'PY' > /tmp/release-body.json
import json, sys
tag, body = sys.argv[1], sys.argv[2]
print(json.dumps({"body": body or tag}, ensure_ascii=False))
PY
    api -X PATCH -H "Content-Type: application/json" --data-binary @/tmp/release-body.json \
      "https://api.github.com/repos/${REPO}/releases/${RELEASE_ID}" -o /dev/null -w '[release] 更新说明 -> HTTP %{http_code}\n'
  fi
fi

# 2) 逐个上传（同名先删）
for file in "${ASSET_FILES[@]}"; do
  if [[ ! -f "$file" ]]; then
    echo "缺少文件: ${file}" >&2
    exit 1
  fi
  name="$(basename "$file")"
  size="$(wc -c < "$file" | tr -d ' ')"

  if [[ "$DRY_RUN" == "true" ]]; then
    echo "[dry-run] ${name} (${size} bytes)"
    continue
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
  fi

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
echo "完成。release 地址："
echo "  https://github.com/${REPO}/releases/tag/${TAG}"
echo "latest 下载地址（CDN 可能有几秒缓存）："
echo "  https://github.com/${REPO}/releases/latest/download/install-pt-nexus-box-proxy.sh"
