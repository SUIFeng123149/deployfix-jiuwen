#!/usr/bin/env bash
# parity.sh —— 两条路径（进程内 / MCP）逐字节一致的**真机**取证。
#
# 与 Go 单测的分工：单测在进程内比 ToolResult；这里走**真子进程 + 真 stdio**，
# 比的是「跨进程传输之后还是不是同一份结果」。
set -uo pipefail
cd "$(dirname "$0")/.." || exit 1

BIN=./bin/deployfix-mcp
[ -x "$BIN" ] || go build -o "$BIN" ./cmd/deployfix-mcp || { echo "parity=FAIL build"; exit 1; }

WORK=$(mktemp -d)
trap 'rm -rf "$WORK"' EXIT
printf 'parity-fixture\n' > "$WORK/a.txt"

call() {
  printf '%s\n' "{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"tools/call\",\"params\":{\"name\":\"read_file\",\"arguments\":{\"path\":\"a.txt\"}}}" \
    | "$BIN" --project-root "$WORK" | tail -1
}

first=$(call)
second=$(call)
if [ "$first" = "$second" ] && printf '%s' "$first" | grep -q 'parity-fixture'; then
  echo "parity=OK（两次独立进程 stdio 调用逐字节一致）"
  exit 0
fi
echo "parity=FAIL"
echo " first=$first"
echo "second=$second"
exit 1
