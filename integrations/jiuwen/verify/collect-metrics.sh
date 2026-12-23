#!/usr/bin/env bash
# collect-metrics.sh —— 数字**现算**（对应 docs/jiuwen-demo/spec.md §1 那张表）。
#
# 为什么要有这个脚本：本项目历史上出过「抄上一版的数字」的差错。
# 所有文档里的计数都必须能由本脚本复现，不许手填。
set -uo pipefail
cd "$(dirname "$0")/../../.." || exit 1

echo "== 版本与提交 =="
echo "describe=$(git describe --tags --always 2>/dev/null)"
echo "commits=$(git rev-list --count HEAD 2>/dev/null)"
echo "tags=$(git tag | wc -l | tr -d ' ')"
echo "commits_since_baseline_v0.56.146=$(git rev-list --count v0.56.146..HEAD 2>/dev/null)"

echo "== Go 规模 =="
echo "builtin_tools=$(grep -c 'Name: "' src/internal/tools/defaults.go)"
# 控制工具 = ControlToolNames 那一行里的元素个数（不是全文出现次数）
echo "control_tools=$(grep -o 'ControlToolNames = .*' src/internal/agent/constants.go | grep -o '\"[a-z_]*\"' | sort -u | wc -l | tr -d ' ')"
echo "golden_domains=$(find src/testdata/golden -mindepth 2 -maxdepth 2 -name snapshot.json | wc -l | tr -d ' ')"
echo "acceptance=$(cd src && go list ./acceptance/... 2>/dev/null | wc -l | tr -d ' ')"
echo "http_routes=$(grep -c 's.mux.HandleFunc' src/internal/httpapi/httpapi.go)"
echo "eval_scenarios=$(ls tests/eval/scenarios 2>/dev/null | wc -l | tr -d ' ')"
# 直接依赖 = require 块里**没有** indirect 注释的行 + require 单行写法
echo "direct_deps=$(awk '
  /^require \(/ { inblock=1; next }
  /^\)/        { inblock=0; next }
  inblock && NF>=2 && $0 !~ /\/\/ indirect/ { n++ }
  /^require [a-z]/ && $0 !~ /\/\/ indirect/ { n++ }
  END { print n+0 }
' src/go.mod)"

echo "== openJiuwen 接入规模（新增） =="
echo "jiuwen_go_files=$(find integrations/jiuwen -name '*.go' ! -name '*_test.go' | wc -l | tr -d ' ')"
# ⚠ 必须排除 .venv：装了 openJiuwen 之后依赖树里有上千个 .py，
# 不排除就会把「第三方依赖」算成「本子系统的新增代码」（2026-11-29 实测踩到：1505）。
echo "jiuwen_py_files=$(find integrations/jiuwen -name '*.py' -not -path '*/.venv/*' -not -path '*/__pycache__/*' | wc -l | tr -d ' ')"
echo "jiuwen_tests=$(find integrations/jiuwen \( -name '*_test.go' -o -name 'test_*.py' \) -not -path '*/.venv/*' -not -path '*/__pycache__/*' | wc -l | tr -d ' ')"
echo "mcp_tools=$(cd integrations/jiuwen && go run ./cmd/deployfix-mcp --list-names 2>/dev/null | wc -l | tr -d ' ')"
