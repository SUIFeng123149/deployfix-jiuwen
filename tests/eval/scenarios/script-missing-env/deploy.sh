#!/bin/sh
# 演示：脚本部署依赖缺失配置（M5 评测场景 13）
if [ ! -f ./config/app.env ]; then
  echo "缺少 config/app.env，部署中止" >&2
  exit 1
fi
echo "deployed from script"
