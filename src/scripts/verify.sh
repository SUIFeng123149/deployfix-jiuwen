#!/usr/bin/env bash
# verify.sh -- 提交闸门（本仓库版）。
#
# 对应工作区 _scratch/verify_remote.sh 的那一套，但**不依赖仓库外的 _scratch/**：
# 本仓库是独立派生仓库，只有 src/ 与 docs/。
#
# 跑什么（与工作区闸门同口径）：
#   ① gofmt -l（输出必须为空）
#   ② go vet x 两个平台（linux / windows）-- Windows-only 文件在 Linux 上永远不编译，
#      那边的类型错只有 GOOS=windows 才看得见（go-lessons 第 38 条）
#   ③ GOOS=windows go build ./...
#   ④ go test ./... -count=1（Linux 口径，走 WSL；快且接近 CI）
#   ⑤ 金标快照指纹（python3 src/scripts/make_snapshots.py --check）
#
# 用法：
#   bash src/scripts/verify.sh              # 全量
#   bash src/scripts/verify.sh --fast       # 跳过 go test
#   bash src/scripts/verify.sh --no-sandbox # 只跑宿主机能跑的那几段（Windows 口径的 go test 有一批环境性失败）
#
# 依赖：宿主机 Windows 侧有 go（GO_EXE / GOFMT_EXE，默认 /e/go/bin）；
#       WSL 里有 go（走 _scratch/goenv.sh 的沙盒工具链；没有就 --no-sandbox）。
set -u
REPO=$(cd "$(dirname "$0")/../.." && pwd)
FAST=0
SANDBOX=1
for arg in "$@"; do
  case "$arg" in
    --fast) FAST=1 ;;
    --no-sandbox) SANDBOX=0 ;;
  esac
done

GO_EXE=${GO_EXE:-/e/go/bin/go.exe}
GOFMT_EXE=${GOFMT_EXE:-/e/go/bin/gofmt.exe}
WSL_DISTRO=${WSL_DISTRO:-Ubuntu-22.04}
# WSL 里的沙盒副本（sync 由本脚本自己做，见下）。
# 路径按 WSL 里的登录用户推 —— 不是 Windows 的 USERNAME，两者不同名。
if [ -z "${SANDBOX_DIR:-}" ]; then
  wsl_user=$(wsl.exe -d "${WSL_DISTRO:-Ubuntu-22.04}" -e bash -lc 'printf %s "$USER"' 2>/dev/null | tr -d '\r\n')
  SANDBOX_DIR="/home/${wsl_user:-suifeng}/new_project/df-jiuwen"
fi
bad=0

section() { printf '\n== %s\n' "$1"; }

section "0. 同步到 WSL 沙盒（Linux 口径）"
if [ "$SANDBOX" = "1" ]; then
  sync_out=$(wsl.exe -d "$WSL_DISTRO" -e bash -lc "mkdir -p '$SANDBOX_DIR' && rsync -a --delete --exclude '.git' --exclude '.venv' --exclude 'dist' --exclude '__pycache__' --exclude '.pytest_cache' --exclude 'node_modules' /mnt/d/deployfix-jiuwen/ '$SANDBOX_DIR/' && echo SYNC_OK" 2>&1 | tr -d '\0')
  printf '%s\n' "$sync_out" | tail -3
  case "$sync_out" in
    *SYNC_OK*) echo "OK 沙盒已同步：$SANDBOX_DIR" ;;
    *) echo "!! 同步失败（换成 --no-sandbox 或装 WSL 依赖）"; bad=1 ;;
  esac
else
  echo "· --no-sandbox：跳过"
fi

section "1. gofmt -l（输出必须为空）"
out=$(cd "$REPO/src" && "$GOFMT_EXE" -l . 2>&1)
if [ -n "$out" ]; then
  printf '%s\n' "$out" | head -20
  echo "X 有未格式化文件"
  bad=1
else
  echo "OK gofmt 干净"
fi

section "2. go vet（linux + windows）"
if [ "$SANDBOX" = "1" ]; then
  vet_linux=$(wsl.exe -d "$WSL_DISTRO" -e bash -lc "source /mnt/d/.new_project/_scratch/goenv.sh >/dev/null 2>&1; cd '$SANDBOX_DIR/src' && go vet ./... 2>&1" 2>&1 | tr -d '\0')
  if [ -n "$(printf '%s' "$vet_linux" | tr -d '[:space:]')" ]; then
    printf '%s\n' "$vet_linux" | head -20
    echo "X linux vet 有输出"
    bad=1
  else
    echo "OK linux vet 干净"
  fi
fi
vet_windows=$(cd "$REPO/src" && GOOS=windows GOFLAGS=-p=2 "$GO_EXE" vet ./... 2>&1)
if [ -n "$vet_windows" ]; then
  printf '%s\n' "$vet_windows" | head -20
  echo "X windows vet 有输出"
  bad=1
else
  echo "OK windows vet 干净"
fi

section "3. GOOS=windows go build ./..."
# -p=2：Windows 交叉编整树时默认并发会吃满内存（本机 32 GB 也实测 OOM），串行一点更稳。
build_out=$(cd "$REPO/src" && GOOS=windows GOFLAGS=-p=2 "$GO_EXE" build ./... 2>&1 | head -20)
if [ -n "$build_out" ]; then
  printf '%s\n' "$build_out"
  echo "X windows build 失败"
  bad=1
else
  echo "OK windows build 通过"
fi

if [ "$FAST" = "0" ] && [ "$SANDBOX" = "1" ]; then
  section "4. go test ./... -count=1（Linux 口径）"
  test_out=$(wsl.exe -d "$WSL_DISTRO" -e bash -lc "source /mnt/d/.new_project/_scratch/goenv.sh >/dev/null 2>&1; cd '$SANDBOX_DIR/src' && go test ./... -count=1 2>&1" 2>&1 | tr -d '\0')
  printf '%s\n' "$test_out" | grep -E '^(FAIL|---)' | head -15
  fails=$(printf '%s\n' "$test_out" | grep -cE '^FAIL' || true)
  echo "FAIL 行数=$fails"
  if [ "$fails" != "0" ]; then
    echo "X go test 有失败包"
    bad=1
  else
    echo "OK go test 全绿"
  fi
fi

section "5. 金标快照指纹"
py=$(command -v python3 || command -v python || true)
if [ -n "$py" ]; then
  snap_out=$(cd "$REPO" && "$py" src/scripts/make_snapshots.py --check 2>&1)
  printf '%s\n' "$snap_out" | head -6
  case "$snap_out" in
    *SNAPSHOT_VERDICT=OK*) echo "OK 指纹一致" ;;
    *) echo "X 指纹漂移"; bad=1 ;;
  esac
else
  echo "· 没有 python，跳过快照指纹"
fi

printf '\n'
if [ "$bad" = "0" ]; then
  echo "GATE_VERDICT=PASS"
  exit 0
else
  echo "GATE_VERDICT=FAIL"
  exit 1
fi
