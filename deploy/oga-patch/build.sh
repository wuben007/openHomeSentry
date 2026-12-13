#!/usr/bin/env bash
# 从 open-ga 源码构建带修复的取流网关镜像（薄镜像：只覆盖桥接脚本，不重编 Go）。
#
# 背景：部署默认用 wufei2019/open-ga:latest，该镜像只在打 v* 标签时由 CI 重新构建，
# main 上的修复不会自动进镜像。本脚本把指定 ref 的桥接脚本叠到基础镜像上，
# 保证“代码里有修复”和“跑着的容器有修复”是一回事。
#
# 用法：./build.sh [git-ref]        默认 main，可传 tag/分支
# 产物：openhome-sentry/open-ga:<短sha>，并自动写回 ../.env 的 OGA_IMAGE
# 生效：docker compose --env-file ../.env -f ../docker-compose.full.yml up -d --force-recreate oga
set -euo pipefail

REF="${1:-main}"
HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO="${OGA_REPO:-https://github.com/wuben007/open-ga.git}"
BASE_IMAGE="${OGA_BASE_IMAGE:-wufei2019/open-ga:latest}"

WORK="$(mktemp -d)"
trap 'rm -rf "$WORK"' EXIT

echo "==> 克隆 $REPO ($REF)"
git clone --depth 1 --branch "$REF" "$REPO" "$WORK/src" >/dev/null 2>&1
SHA="$(git -C "$WORK/src" rev-parse --short HEAD)"
TAG="openhome-sentry/open-ga:${SHA}"

mkdir -p "$WORK/ctx/lib"
cp "$WORK/src/bridge/andmu-bridge/index.js" "$WORK/ctx/index.js"
cp "$WORK/src/bridge/andmu-bridge/lib/hls.js" "$WORK/ctx/lib/hls.js"
cat > "$WORK/ctx/Dockerfile" <<EOF
FROM ${BASE_IMAGE}
COPY index.js /opt/rg/andmu-bridge/index.js
COPY lib/hls.js /opt/rg/andmu-bridge/lib/hls.js
EOF

echo "==> 构建 $TAG（基础镜像 ${BASE_IMAGE}，源码提交 ${SHA}）"
docker build -q -t "$TAG" "$WORK/ctx" >/dev/null

ENV_FILE="$HERE/../.env"
if [ -f "$ENV_FILE" ]; then
  sed -i.bak -E "s#^OGA_IMAGE=.*#OGA_IMAGE=${TAG}#" "$ENV_FILE"
  rm -f "$ENV_FILE.bak"
  echo "==> 已写入 $ENV_FILE：OGA_IMAGE=${TAG}"
  echo "    重建容器生效：docker compose --env-file .env -f docker-compose.full.yml up -d --force-recreate oga"
else
  echo "==> 未找到 $ENV_FILE，请手动设置 OGA_IMAGE=${TAG}"
fi
