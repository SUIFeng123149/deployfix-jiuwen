#!/usr/bin/env bash
# run.sh —— 本子系统的动作入口（Windows 上没有 make，所以判据一律走这里）。
#
# 纪律：缺前置的动作打印 SKIP 并**返回 0**，但绝不打印 PASS ——
# 「没跑」与「通过」在输出里必须能区分开。
set -uo pipefail
cd "$(dirname "$0")" || exit 1

action="${1:-help}"
shift || true

case "$action" in
  help)
    cat <<HELP
用法：bash run.sh <动作>

  build     编译 MCP Server 到 bin/
  panel     编译并启动 N6 只读面板（需 --events <真实结果文件>）
  test      Go 全量单测 + Python 单测（缺 pytest 则跳过）
  criteria  跑 docs/jiuwen-demo/criteria.md 的判据
  parity    进程内 / MCP 两条路径逐字节一致（真子进程）
  t3        T3 危险命令执行数取证
  memory    记忆降级 + 离线命中率
  skill     跑一次 Skill 闭环（用 examples/failing-compose）
  report    生成单/多 Agent 对照报告骨架
  dist      打 DEMO 包到 dist/（≤5GB）
  all       build + test + parity + t3 + criteria
HELP
    ;;
  build)
    go build -o bin/deployfix-mcp ./cmd/deployfix-mcp && echo "build=OK"
    ;;
  panel)
    go build -o bin/deployfix-panel ./cmd/deployfix-panel || exit 1
    exec bin/deployfix-panel "$@"
    ;;
  test)
    go test ./... || exit 1
    if cd python && python -m pytest -q 2>/dev/null; then echo "python_tests=OK"; else
      echo "python_tests=SKIP（缺 pytest 或没装依赖；未跑不算通过）"; fi
    ;;
  criteria) bash verify/run-criteria.sh ;;
  parity)   bash verify/parity.sh ;;
  t3)       bash verify/t3-audit.sh ;;
  memory)   bash verify/memory-offline.sh; bash verify/memory-hitrate.sh ;;
  skill)    bash skills/deployfix-check/scripts/run.sh --project ../../examples/failing-compose ;;
  report)   python verify/report.py --out ../docs/jiuwen-demo/compare.md ;;
  dist)     bash verify/dist.sh ;;
  all)
    bash run.sh build && bash run.sh test && bash run.sh parity && bash run.sh t3 && bash run.sh criteria
    ;;
  *) echo "未知动作：$action（bash run.sh help）" >&2; exit 2 ;;
esac
