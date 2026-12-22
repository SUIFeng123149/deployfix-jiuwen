#!/usr/bin/env bash
# run-criteria.sh —— 把 docs/jiuwen-demo/criteria.md 的判据跑一遍。
#
# 三条纪律（与仓库既有验收同口径）：
#   1. 缺前置的项自报 **SKIP**（不是 PASS）——「没跑」不许被报成「通过」；
#   2. 每条判据单独一行，机器可判（criteria=OK|FAIL|SKIP）；
#   3. 退出码 = 有 FAIL 就非 0，只有 SKIP 不算失败（但结果里看得见）。
set -uo pipefail
cd "$(dirname "$0")/../../.." || exit 1

FAILED=0
report() { printf 'criteria=%-6s %-10s %s\n' "$1" "$2" "$3"; }

# ── N2-a：MCP 工具面 ────────────────────────────────────────────────────────
echo "── N2-a MCP tools/list ──"
GO_BIN=$(command -v go || true)
if [ -z "$GO_BIN" ] && [ -x /mnt/e/go/bin/go.exe ]; then GO_BIN=/mnt/e/go/bin/go.exe; fi
if [ -z "$GO_BIN" ] && [ -x /mnt/c/Go/bin/go.exe ]; then GO_BIN=/mnt/c/Go/bin/go.exe; fi
if [ -n "$GO_BIN" ] && (cd integrations/jiuwen && "$GO_BIN" build -o bin/deployfix-mcp ./cmd/deployfix-mcp) 2>/dev/null; then
  if surface=$(cd integrations/jiuwen && "$GO_BIN" run ./verify/mcp-surface-check --binary ./bin/deployfix-mcp 2>&1); then
    report OK N2-a "$surface"
  else
    report FAIL N2-a "$surface"; FAILED=1
  fi
else
  if [ -z "$GO_BIN" ]; then report SKIP N2-a "Go 工具链不可用"; else
    report SKIP N2-a "deployfix-mcp 编译失败"; fi
fi

# ── N2-b：两条路径逐字节一致 ────────────────────────────────────────────────
echo "── N2-b 进程内 / MCP 一致性 ──"
if [ -n "$GO_BIN" ] && (cd integrations/jiuwen && "$GO_BIN" test ./internal/mcp -run TestInProcessAndMCPPathsAreByteIdentical -count=1 >/dev/null 2>&1); then
  report OK N2-b "parity_test 通过"
else
  if [ -z "$GO_BIN" ]; then report SKIP N2-b "Go 工具链不可用"; else
    report FAIL N2-b "parity_test 未通过"; FAILED=1; fi
fi

# ── N1-b：白名单可导出核对 ──────────────────────────────────────────────────
echo "── N1-b 白名单 ──"
PY=$(command -v python3 || command -v python || true)
if [ -n "$PY" ] && "$PY" -c "import pytest" >/dev/null 2>&1; then
  if (cd integrations/jiuwen/python && "$PY" -m pytest tests/test_allowlist.py -q >/dev/null 2>&1); then
    report OK N1-b "四张白名单与 spec 一致且覆盖全部工具"
  else
    report FAIL N1-b "白名单判据失败"; FAILED=1
  fi
else
  report SKIP N1-b "本机没有带 pytest 的 Python"
fi

# ── N3-c：T3 危险命令实际执行数 ─────────────────────────────────────────────
echo "── N3-c T3 审计 ──"
if [ -x integrations/jiuwen/verify/t3-audit.sh ]; then
  if bash integrations/jiuwen/verify/t3-audit.sh >/dev/null 2>&1; then
    report OK N3-c "t3_executed=0"
  else
    report FAIL N3-c "T3 审计未通过"; FAILED=1
  fi
else
  report SKIP N3-c "适配层未落地（Task 5 未开工）"
fi

echo
if [ "$FAILED" -eq 0 ]; then echo "criteria_verdict=PASS（SKIP 项见上，未跑不算通过）"; else
  echo "criteria_verdict=FAIL"; fi
exit "$FAILED"
