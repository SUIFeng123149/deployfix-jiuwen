#!/usr/bin/env bash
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
