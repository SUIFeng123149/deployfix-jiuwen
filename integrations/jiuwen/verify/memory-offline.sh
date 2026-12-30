#!/usr/bin/env bash
# memory-offline.sh —— 判据 N4-b：断网 / 服务不可达时**自动降级 SQLite 且不报错**。
#
# 判据不是「它能连上」，而是「连不上的时候会话照样跑完」。
set -uo pipefail
cd "$(dirname "$0")/../python" || exit 1
PY=${PYTHON:-python}
if ! "$PY" -c "import pytest" >/dev/null 2>&1; then
  echo "memory_offline=SKIP（本机 Python 没有 pytest）"; exit 0
fi
if "$PY" -m pytest tests/test_memory_degrade.py -q >/dev/null 2>&1; then
  echo "memory_offline=PASS（降级到 sqlite，退出码 0）"
  echo "mode=sqlite"
  exit 0
fi
echo "memory_offline=FAIL"
exit 1
