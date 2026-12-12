#!/usr/bin/env bash
# open-ga → ZLM → HomeSentry 一键配置脚本（已实测验证）
# 用法：
#   ./oga-setup.sh setup <和目账号> <和目密码> [流名] [MAC]  首次配置（建流+推流）
#   ./oga-setup.sh online <和目账号> <和目密码>               设备上线后恢复采集
#   ./oga-setup.sh status                                     查看链路状态
# 依赖：open-ga 管理面已初始化（账号密码见部署文档），映射 8081；ZLM secret 见下。
# 注意：本脚本示例中的账号/密码/MAC 均为占位符，请按自己的设备替换，切勿提交真实凭据。
set -euo pipefail

OGA="http://127.0.0.1:8081"
BRIDGE_IN="http://127.0.0.1:8081"
ZLM_API="http://127.0.0.1:8082/index/api/getMediaList?secret=${ZLM_SECRET:-ohsdemo-fixed-secret-2026}"
API="http://127.0.0.1:18080/api/v1"
ACTION="${1:-status}"
ACCOUNT="${2:-YOUR_CAMERA_ACCOUNT}"
PASSWORD="${3:-YOUR_CAMERA_PASSWORD}"
STREAM="${4:-cam001}"
MAC="${5:-YOUR_CAMERA_MAC}"

if [[ "$ACTION" != "status" && ( "$ACCOUNT" == "YOUR_CAMERA_ACCOUNT" || "$PASSWORD" == "YOUR_CAMERA_PASSWORD" ) ]]; then
  echo "请传入和目账号与密码：./oga-setup.sh $ACTION <账号> <密码> [流名] [MAC]" >&2
  exit 1
fi

OGA_TOKEN_FILE="/d/tmp/oga-token.txt"
HS_TOKEN_FILE="/d/tmp/hs-token.txt"

oga_token() {
  if [ -f "$OGA_TOKEN_FILE" ] && [ -s "$OGA_TOKEN_FILE" ]; then
    cat "$OGA_TOKEN_FILE"
  else
    curl -s -X POST -H 'Content-Type: application/json' \
      -d "{\"username\":\"${OGA_ADMIN_USER:-admin}\",\"password\":\"${OGA_ADMIN_PASS:-hs-admin-2026}\"}" "$OGA/api/login" \
      | tee "$OGA_TOKEN_FILE" \
      | python3 -c "import sys,json;print(json.load(sys.stdin)['token'])"
  fi
}

hs_token() {
  curl -s -X POST -H 'Content-Type: application/json' \
    -d "{\"username\":\"${HS_ADMIN_USER:-admin}\",\"password\":\"${HS_ADMIN_PASS:-admin123}\"}" "$API/auth/login" \
    | python3 -c "import sys,json;print(json.load(sys.stdin)['token'])"
}

case "$ACTION" in
  setup)
    echo "==> 1. open-ga 登录"
    TOK=$(oga_token); H=(-H "X-RG-Token: $TOK")
    echo "==> 2. 持久化凭据到 bridge 配置 + 建 cmcc-v1 流"
    docker exec ohs-demo-oga sh -c "python3 -c 'import json;p=\"/data/andmu-bridge.json\";d=json.load(open(p));d[\"account\"]=\"$ACCOUNT\";d[\"password\"]=\"$PASSWORD\";d[\"streams\"]=[{\"name\":\"$STREAM\",\"mac\":\"$MAC\",\"cam_id\":\"\",\"account\":\"$ACCOUNT\",\"password\":\"$PASSWORD\"}];json.dump(d,open(p,\"w\"),ensure_ascii=False,indent=2)'" 2>/dev/null \
      || echo "  (容器内无 python，请手动写 /data/andmu-bridge.json 的 account/password/streams)"
    curl -s -X POST "${H[@]}" -H 'Content-Type: application/json' \
      -d "{\"name\":\"$STREAM\",\"plugin_type\":\"cmcc-v1\",\"fields\":{\"mac\":\"$MAC\",\"account\":\"$ACCOUNT\",\"password\":\"$PASSWORD\"},\"group_id\":\"hemu\",\"transcode\":false}" \
      "$OGA/api/streams" | python3 -m json.tool | head -20
    echo "==> 3. 设备上线后刷新(discover)+采集(refresh) —— 见 online 子命令"
    echo "==> 4. 配置推流到 ZLM"
    curl -s -X POST "${H[@]}" -H 'Content-Type: application/json' \
      -d "{\"url\":\"rtmp://zlm:1935/live/$STREAM\"}" "$OGA/api/streams/$STREAM/push" | head -c 300; echo
    echo "==> 5. HomeSentry 同步流"
    HT=$(hs_token)
    curl -s -X POST -H "Authorization: Bearer $HT" "$API/streams/sync" | python3 -m json.tool
    ;;

  online)
    echo "==> 1. 强制 discover 刷新设备在线状态（bridge 会缓存旧状态）"
    docker exec ohs-demo-oga sh -c "wget -q -O - --timeout=45 --header='Content-Type: application/json' --post-data='{\"account\":\"$ACCOUNT\",\"password\":\"$PASSWORD\"}' http://127.0.0.1:1985/discover" | head -c 800; echo
    echo "==> 2. 触发 bridge 重新采集（关键：设备上线后必须 /refresh）"
    docker exec ohs-demo-oga sh -c 'wget -q -O - --timeout=60 http://127.0.0.1:1985/refresh'; echo
    echo "==> 3. 等待推流建立并查看 ZLM"
    sleep 15
    curl -s "$ZLM_API" | python3 -c "import sys,json;d=json.load(sys.stdin);print([(x['app'],x['stream'],x.get('originTypeStr')) for x in d.get('data',[])])"
    ;;

  status)
    echo "==> bridge 状态"
    docker exec ohs-demo-oga sh -c 'wget -q -O - --timeout=5 http://127.0.0.1:1985/health 2>/dev/null' | head -c 500; echo
    echo "==> 设备在线状态"
    docker exec ohs-demo-oga sh -c 'wget -q -O - --timeout=5 http://127.0.0.1:1985/devices 2>/dev/null' \
      | python3 -c "import sys,json;print([(d['name'],d['mac'],'online' if d['online'] else 'OFFLINE') for d in json.load(sys.stdin)])" 2>/dev/null || echo "  (无设备)"
    echo "==> ZLM 流"
    curl -s "$ZLM_API" | python3 -c "import sys,json;d=json.load(sys.stdin);print([(x['app'],x['stream'],x['schema']) for x in d.get('data',[])])"
    echo "==> HomeSentry 播放地址"
    HT=$(hs_token)
    curl -s -H "Authorization: Bearer $HT" "$API/streams/play-url?app=live&stream=cam001&schema=flv" | head -c 300; echo
    ;;

  *)
    echo "用法: $0 {setup|online|status} [账号] [密码] [流名] [MAC]"
    exit 1
    ;;
esac
