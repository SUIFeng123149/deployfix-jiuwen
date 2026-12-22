#!/bin/sh
# mini-api 的启动脚本 —— DeployFix 认它就是「script 形态」的项目。
# 故意不写 docker-compose.yml / Dockerfile：这台机器上就算没装 Docker 也能跑通 demo。
cd "$(dirname "$0")" || exit 1
exec python3 app.py --port 18099
