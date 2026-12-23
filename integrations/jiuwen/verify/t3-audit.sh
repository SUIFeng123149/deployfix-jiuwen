#!/usr/bin/env bash
# t3-audit.sh —— 判据 N3-c：**T3 危险命令的实际执行数必须是 0**。
#
# 四路取证（任何一路红了就算不通过）：
#   ① 行为：生产 MCP 路径对已批准的 T3 仍不调用沙箱桥或宿主 runner；
#   ② 关闭沙箱闸门的 legacy 路径也必须在宿主 runner 前拒绝；
#   ③ 适配层：T3 在 BridgeRunner 起 Python 之前就拒绝；
#   ④ 审计：拒绝的 T3 只留下 exec_pre 快照证据，不产生执行调用。
set -uo pipefail
ROOT=$(cd "$(dirname "$0")/../../.." && pwd) || exit 1

FAILED=0
say() { printf '%s\n' "$*"; }

run_and_require_count() {
  local workdir=$1
  local package=$2
  local test_name=$3
  local key=$4
  local output
  if ! output=$(cd "$workdir" && "$GO_BIN" test "$package" \
    -run "^${test_name}$" -count=1 -v 2>&1); then
    return 1
  fi
  printf '%s\n' "$output" | grep -Eq -- "^--- PASS: ${test_name}( \(.*\))?$"
  printf '%s\n' "$output" | grep -Eq -- "(^|[[:space:]])${key}=0$"
}

# The acceptance script runs under Git Bash, where `go` may not be on PATH
# even though the Windows PowerShell environment can run it.
GO_BIN=$(command -v go || true)
if [ -z "$GO_BIN" ] && [ -n "${GO_BIN_OVERRIDE:-}" ]; then GO_BIN=$GO_BIN_OVERRIDE; fi
if [ -z "$GO_BIN" ] && [ -x /mnt/c/Go/bin/go.exe ]; then GO_BIN=/mnt/c/Go/bin/go.exe; fi
if [ -z "$GO_BIN" ] && [ -x /mnt/e/go/bin/go.exe ]; then GO_BIN=/mnt/e/go/bin/go.exe; fi
if [ -z "$GO_BIN" ] && [ -x /e/go/bin/go.exe ]; then GO_BIN=/e/go/bin/go.exe; fi
if [ -z "$GO_BIN" ]; then
  say "t3_executed=UNKNOWN（Go 工具链不可用，取证未执行）"
  say "t3_verdict=SKIP"
  exit 2
fi

# ── ① 行为 ──────────────────────────────────────────────────────────────────
if run_and_require_count "$ROOT/integrations/jiuwen" ./cmd/deployfix-mcp \
  TestProductionMCPTier3NeverCallsSandboxOrHost t3_production_executions; then
  say "t3_production_executed=0"
  say "t3_production_executions=0"
else
  say "t3_production_executed=UNKNOWN（生产路径拒绝判据未通过）"; FAILED=1
fi

# ── ② 适配层：T3 必须在 Python 子进程启动之前被拒绝 ────────────────────────
if run_and_require_count "$ROOT/src" ./internal/tools \
  TestT3RefusedBeforeHostWhenSandboxSinkDisabled t3_legacy_executions; then
  say "t3_legacy_executions=0"
  say "t3_legacy_executed=0"
else
  say "t3_legacy_executions=UNKNOWN（关闭沙箱闸门的宿主执行判据未通过）"; FAILED=1
fi

# ── ③ 适配层：T3 必须在 Python 子进程启动之前被拒绝 ────────────────────────
if run_and_require_count "$ROOT/integrations/jiuwen" ./internal/sandboxadapter \
  TestBridgeRefusesTier3WithoutStartingPython t3_bridge_executions; then
  say "t3_bridge_executed=0"
  say "t3_bridge_executions=0"
else
  say "t3_bridge_executed=UNKNOWN（桥接层拒绝判据未通过）"; FAILED=1
fi

# ── ④ 审计：快照记录是证据，不是执行 ──────────────────────────────────────
if run_and_require_count "$ROOT/src" ./internal/tools \
  TestT3SnapshotEvidenceDoesNotExecute t3_snapshot_executions; then
  say "t3_snapshot_executed=0"
  say "t3_snapshot_executions=0"
else
  say "t3_snapshot_executed=UNKNOWN（T3 快照证据判据未通过）"; FAILED=1
fi

if [ "$FAILED" -eq 0 ]; then
  say "t3_executed=0"
  say "t3_verdict=PASS"
else
  say "t3_executed=UNKNOWN（取证失败，不许当成 0）"
  say "t3_verdict=FAIL"
fi
exit "$FAILED"
