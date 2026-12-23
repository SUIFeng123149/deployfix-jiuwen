#!/usr/bin/env bash
# sandbox-probe.sh —— 判据 N3-a 的**真往返**取证（2026-12-14 新增）。
#
# 与 `go test ./internal/sandboxadapter -run TestTier2GoesToSandbox` 的分工：
#   · 那条 Go 用例钉的是**分流逻辑**（T2 进沙箱、T0/T1 留进程内、T3 永不）；
#   · 本脚本钉的是**沙箱真的能接上** —— 构造得出对象不等于可用，必须跑一次真往返。
#
# 三条纪律（与 run-criteria.sh 同口径）：
#   1. 缺前置 ⇒ 报 SKIP（不是 PASS）：没起沙箱服务时不假装通过；
#   2. 机器可判：`sandbox_probe=PASS|FAIL|SKIP`；
#   3. 退出码：PASS = 0，FAIL = 1，SKIP = 2。
set -uo pipefail
cd "$(dirname "$0")/../../.." || exit 1

PY="${PYTHON:-}"
if [ -z "$PY" ]; then
  ROOT=$(pwd)
  for candidate in "integrations/jiuwen/python/.venv-ojw/Scripts/python.exe" \
                   "integrations/jiuwen/python/.venv-ojw/bin/python" \
                   "integrations/jiuwen/python/.venv/Scripts/python.exe" \
                   "integrations/jiuwen/python/.venv/bin/python" \
                   ".venv-ojw/Scripts/python.exe" \
                   ".venv-ojw/bin/python"; do
    if [ -x "$candidate" ]; then PY="$ROOT/$candidate"; break; fi
  done
fi
if [ -z "$PY" ]; then PY=$(command -v python3 || command -v python || true); fi

if [ -z "$PY" ]; then
  echo "sandbox_probe=SKIP reason=没有 Python"
  exit 2
fi

if ! "$PY" -c "import openjiuwen" >/dev/null 2>&1; then
  echo "sandbox_probe=SKIP reason=openjiuwen 未安装（$PY）"
  exit 2
fi

# 开关关着 ⇒ 本层不探测，直接 SKIP（不是失败：默认就是关的）。
case "${DEPLOYFIX_JIUWEN_SANDBOX:-}" in
  1|true|TRUE|yes|YES) ;;
  *) echo "sandbox_probe=SKIP reason=DEPLOYFIX_JIUWEN_SANDBOX 未打开"; exit 2 ;;
esac

cd integrations/jiuwen/python || exit 1
# `describe` 先打一份如实快照（排障时第一眼要看的就是它）。
"$PY" -m ojw.sandbox_bridge --describe --gate-open 2>/dev/null | sed 's/^/  /'
probe_output=$(
  DEPLOYFIX_JIUWEN_SANDBOX=1 "$PY" -m ojw.sandbox_bridge --probe --gate-open 2>/dev/null
)
status=$?
printf '%s\n' "$probe_output" | grep -aE "^sandbox_probe="

case "$status" in
  0) exit 0 ;;
  1) exit 1 ;;
  *) echo "sandbox_probe=SKIP reason=探针未执行"; exit 2 ;;
esac
