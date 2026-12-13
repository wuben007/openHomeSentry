#!/usr/bin/env bash
# HomeSentry 全流程一键部署
# 用法：cd deploy && cp .env.example .env && ./deploy.sh
set -euo pipefail

cd "$(dirname "${BASH_SOURCE[0]}")"

if [ ! -f .env ]; then
  cp .env.example .env
  echo "已生成 deploy/.env，请先修改其中的密码/JWT_SECRET/ZLM_SECRET 等配置，再重新执行 ./deploy.sh" >&2
  exit 1
fi

set -a
. ./.env
set +a

: "${WEB_PORT:=8080}" "${API_PORT:=18080}" "${HOOK_PORT:=18081}" "${AI_PORT:=8000}"
: "${ZLM_HTTP_PORT:=8082}" "${OGA_PORT:=8081}"
: "${JWT_SECRET:=change-me-jwt}" "${ZLM_SECRET:=change-me-zlm}" "${ZLM_HOOK_TOKEN:=change-me-hook}"
: "${POSTGRES_PASSWORD:=change-me-postgres}" "${CAM_STREAM:=cam001}"

for pair in "JWT_SECRET:$JWT_SECRET" "ZLM_SECRET:$ZLM_SECRET" "ZLM_HOOK_TOKEN:$ZLM_HOOK_TOKEN" "POSTGRES_PASSWORD:$POSTGRES_PASSWORD"; do
  name="${pair%%:*}"
  value="${pair#*:}"
  if [[ "$value" == change-me* ]]; then
    echo "请在 .env 中修改 $name（当前仍为示例值）" >&2
    exit 1
  fi
done

sed_escape() { printf '%s' "$1" | sed -e 's/[\\/|&]/\\&/g'; }

echo "==> 1/5 生成 ZLM 配置（注入 secret 与 hook token）"
mkdir -p zlm oga-data
SEC=$(sed_escape "$ZLM_SECRET")
TOK=$(sed_escape "$ZLM_HOOK_TOKEN")
sed -e "s|__ZLM_SECRET__|$SEC|g" -e "s|__ZLM_HOOK_TOKEN__|$TOK|g" \
  zlm/config.ini.template > zlm/config.ini

echo "==> 2/5 启动并构建全部容器"
docker compose -f docker-compose.full.yml up -d --build

echo "==> 3/5 等待后端健康检查"
API_URL="http://127.0.0.1:${API_PORT}/health"
for i in $(seq 1 60); do
  if curl -fsS "$API_URL" >/dev/null 2>&1; then echo "  后端已就绪"; break; fi
  if [ "$i" -eq 60 ]; then echo "  后端启动超时，请查看 docker compose logs vms-api" >&2; exit 1; fi
  sleep 2
done

echo "==> 4/5 等待 ZLM API"
ZLM_URL="http://127.0.0.1:${ZLM_HTTP_PORT}/index/api/getMediaList?secret=${ZLM_SECRET}"
for i in $(seq 1 30); do
  if curl -fsS "$ZLM_URL" >/dev/null 2>&1; then echo "  ZLM 已就绪"; break; fi
  if [ "$i" -eq 30 ]; then echo "  ZLM 启动超时，请查看 docker compose logs zlm" >&2; exit 1; fi
  sleep 2
done

echo "==> 5/5 配置摄像头推流（仅在 .env 填写 CAM_ACCOUNT/CAM_PASSWORD 时执行）"
if [ -n "${CAM_ACCOUNT:-}" ] && [ -n "${CAM_PASSWORD:-}" ]; then
  if [ -z "${CAM_MAC:-}" ]; then
    echo "  已在 .env 填写摄像头账号，但 CAM_MAC 为空；请在 .env 补充设备 MAC 后重新执行 ./deploy.sh" >&2
    exit 1
  fi
  ./oga-setup.sh setup "$CAM_ACCOUNT" "$CAM_PASSWORD" "$CAM_STREAM" "$CAM_MAC"
  echo "  若设备当前离线，等设备上线后执行：./oga-setup.sh online"
else
  echo "  未配置摄像头账号，可稍后执行：./oga-setup.sh setup <账号> <密码> [流名] [MAC]"
fi

cat <<EOF

部署完成，访问地址：
  HomeSentry 监控台   http://localhost:${WEB_PORT}        (admin / 见 .env 中 HS_ADMIN_PASS)
  后端 API            http://localhost:${API_PORT}/health
  ZLM 管理界面        http://localhost:${ZLM_HTTP_PORT}/webassist/?secret=${ZLM_SECRET}
  open-ga 管理面      http://localhost:${OGA_PORT}

后续：
  - 在监控台「存储设置」扫码登录阿里云盘/联通云盘，录像才会落盘归档
  - 在「流管理」确认流已同步；回放时间条可拖动预览
  - 查看链路状态：./oga-setup.sh status
EOF
