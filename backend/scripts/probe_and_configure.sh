#!/bin/bash
# 联通云盘接口探测 + 生成回放模式配置
set -e
cd "$(dirname "$0")/.."

echo "=== 联通云盘接口探测 ==="
go run ./cmd/probe | tee /tmp/wopan_probe.txt

# 从探测结果提取 Range 支持情况，写入环境变量供 server 使用
if grep -q "直链支持 Range" /tmp/wopan_probe.txt; then
  echo "WOPAN_RANGE_SUPPORTED=true" >> .env
  echo "已配置：直链边下边播（秒开）"
else
  echo "WOPAN_RANGE_SUPPORTED=false" >> .env
  echo "已配置：预拉取回源（首帧几秒等待）"
fi

if grep -q "删除接口可用" /tmp/wopan_probe.txt; then
  echo "云盘删除接口可用，生命周期清理将自动执行"
else
  echo "警告：删除接口不可用，过期录像只能标记 + 手动清理"
fi
