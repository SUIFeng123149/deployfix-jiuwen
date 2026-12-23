#!/usr/bin/env bash
# 远程部署真机验收（一条命令跑完全链路）—— P2 的"真 SSH 目标"验收入口。
#
# 用法：
#   src/scripts/accept-remote.sh --check                     # 只跑本机就绪自检（不需要目标）
#   src/scripts/accept-remote.sh user@host /path/on/server   # 全链路（目标机上的项目路径）
#   src/scripts/accept-remote.sh user@host /path --name prod --identity ~/.ssh/id_ed25519
#   DEPLOYFIX_BIN=/path/to/deployfix src/scripts/accept-remote.sh --check   # 指定已编好的二进制
#
# 为什么要这个脚本：真机验收的每一步都有前提（本机 ssh / 凭据 / 引擎分发包 / 目标机能不能跑），
# 散着手敲容易"跑到一半发现少东西"。这里把前提检查、全链路、证据收集一次做完，
# **每一步的原始输出都进报告文件**，验收结论以报告为准（不靠回忆）。
#
# ⚠ 2026-10-08 改成 Go（布局变更的连带修正）：
#   本脚本原来打的是 `"$PY" -m deployfix …`（Python 参考实现）与
#   `deployfix packaging build --out dist/engine --zip`（那个入口已随归档消失）⇒ **一步都跑不动**。
#   现在：
#     · CLI 一律走 **Go 二进制**（`$DEPLOYFIX_BIN` > 已构建的 `dist/gobuild/deployfix` >
#       `go run ./cmd/deployfix`，后者需要 Go 工具链，见 `_scratch/goenv.sh`）；
#     · 引擎分发包改用 **`_scratch/round_batch16/blockD/build_engine_release.sh`**（Go 形态，落 `dist/gobuild/`）。
#
# 退出码：0 全过；1 有步骤失败；2 用法/前提错误。
set -u

# 脚本在 `src/scripts/` 下 ⇒ 仓库根是往上两层（2026-10-07 起 Go 模块根 = `src/`）。
REPO_ROOT=$(CDPATH= cd -- "$(dirname -- "$0")/../.." && pwd)
MODROOT=$REPO_ROOT/src
cd "$REPO_ROOT" || exit 2

# ── CLI 解析：三级 ────────────────────────────────────────────────────────
# ① `$DEPLOYFIX_BIN` 显式指定；② 已构建产物 `dist/gobuild/deployfix`；③ 开发档 `go run ./cmd/deployfix`。
CLI_MODE=""
DF=()
if [ -n "${DEPLOYFIX_BIN:-}" ] && [ -x "${DEPLOYFIX_BIN}" ]; then
  DF=("$DEPLOYFIX_BIN"); CLI_MODE="二进制（DEPLOYFIX_BIN）"
elif [ -x "$REPO_ROOT/dist/gobuild/deployfix" ]; then
  DF=("$REPO_ROOT/dist/gobuild/deployfix"); CLI_MODE="二进制（dist/gobuild/deployfix）"
else
  # shellcheck disable=SC1091
  source /mnt/d/.new_project/_scratch/goenv.sh >/dev/null 2>&1 || true
  if command -v go >/dev/null 2>&1; then
    DF=(go run ./cmd/deployfix); CLI_MODE="go run ./cmd/deployfix（在 $MODROOT 下跑）"
  else
    echo "✗ 找不到可用的 deployfix：既没有 \$DEPLOYFIX_BIN / dist/gobuild/deployfix，也没有 go 工具链" >&2
    echo "  先构建：bash _scratch/round_batch16/blockD/build_client_release.sh（产 dist/gobuild/）" >&2
    exit 2
  fi
fi

# `go run` 必须在模块根里跑；二进制则任意目录都行。
df() {
  if [ "${DF[0]}" = "go" ]; then
    ( cd "$MODROOT" && "${DF[@]}" "$@" )
  else
    "${DF[@]}" "$@"
  fi
}

NAME=""
IDENTITY=""
MISSION="bringup"
CHECK_ONLY=0
POSITIONAL=()

while [ $# -gt 0 ]; do
  case "$1" in
    --check) CHECK_ONLY=1; shift ;;
    --name) NAME=${2:-}; shift 2 ;;
    --identity|-i) IDENTITY=${2:-}; shift 2 ;;
    --mission) MISSION=${2:-}; shift 2 ;;
    -h|--help) sed -n '2,22p' "$0"; exit 0 ;;
    *) POSITIONAL+=("$1"); shift ;;
  esac
done

TARGET=${POSITIONAL[0]:-}
LOCATION=${POSITIONAL[1]:-}
if [ -z "$NAME" ] && [ -n "$TARGET" ]; then
  NAME=$(printf '%s' "$TARGET" | sed 's/.*@//; s/:.*//; s/\./-/g')
fi

STAMP=$(date +%Y%m%d-%H%M%S)
REPORT=${DEPLOYFIX_ACCEPT_REPORT:-"dist/remote-accept-${STAMP}.txt"}
mkdir -p "$(dirname -- "$REPORT")"
: > "$REPORT"

PASS=0
FAIL=0
say()  { printf '%s\n' "$*" | tee -a "$REPORT" >&2; }
run()  {                                  # run <标题> <命令…>
  local title=$1; shift
  say ""
  say "=============================================================="
  say "[$title] \$ $*"
  say "=============================================================="
  local out rc
  out=$("$@" 2>&1); rc=$?
  printf '%s\n' "$out" >> "$REPORT"
  printf '%s\n' "$out" | tail -25 >&2
  if [ $rc -eq 0 ]; then PASS=$((PASS+1)); say "→ 退出码 0（通过）";
  else FAIL=$((FAIL+1)); say "→ 退出码 $rc（**失败**）"; fi
  return $rc
}

say "妙手（DeployFix）远程部署真机验收"
say "时间：$STAMP"
say "仓库：$REPO_ROOT"
say "CLI ：$CLI_MODE"
say "报告：$REPORT"
say "目标：${TARGET:-（无，只做本机检查）}　项目路径：${LOCATION:-（未给）}　连接名：${NAME:-（未定）}"

# ── 1. 本机就绪自检（不需要目标） ─────────────────────────────────────────
run "1/6 本机就绪自检（ssh / 凭据库 / askpass / 分发包）" df remote doctor || true

if [ "$CHECK_ONLY" -eq 1 ]; then
  say ""
  say "（--check 模式：只做本机检查）通过 $PASS / 失败 $FAIL"
  exit 0
fi

if [ -z "$TARGET" ] || [ -z "$LOCATION" ]; then
  say ""
  say "用法：src/scripts/accept-remote.sh user@host /目标机上的项目路径 [--name 名字] [--identity 私钥]"
  say "（或只查本机：src/scripts/accept-remote.sh --check）"
  exit 2
fi

# ── 2. 引擎分发包（bootstrap 要用；没有就现做一个） ───────────────────────
# Go 形态：产物名 `deployfix-engine-<版本>.zip`，落 `dist/gobuild/`（不是当年的 `dist/engine/`）。
BUNDLE=$(ls -1 "$REPO_ROOT"/dist/gobuild/deployfix-engine-*.zip 2>/dev/null | head -1 || true)
if [ -z "$BUNDLE" ]; then
  run "2/6 构建引擎分发包（bootstrap 用；Go 形态）" \
      bash /mnt/d/.new_project/_scratch/round_batch16/blockD/build_engine_release.sh || true
  BUNDLE=$(ls -1 "$REPO_ROOT"/dist/gobuild/deployfix-engine-*.zip 2>/dev/null | head -1 || true)
fi
say ""
say "分发包：${BUNDLE:-（没做出来 → bootstrap 会跳过）}"

# ── 3. 登记 + 体检 ────────────────────────────────────────────────────────
if ! df remote list --json 2>/dev/null | grep -q "\"name\": \"$NAME\""; then
  if [ -n "$IDENTITY" ]; then
    run "3/6 登记目标（私钥凭据）" df remote add "$TARGET" --name "$NAME" --identity "$IDENTITY" || true
  else
    run "3/6 登记目标（ssh-agent/已有密钥）" df remote add "$TARGET" --name "$NAME" || true
  fi
else
  say ""
  say "（目标 $NAME 已登记，跳过 add）"
fi
run "3/6 体检（能不能连 / 远端什么系统 / 有没有装 agent）" df remote probe "$NAME" || true

# ── 4. 能力矩阵 ───────────────────────────────────────────────────────────
run "4/6 能力矩阵（本机 + 远端按维度对齐）" df remote capabilities --json || true

# ── 5. 远程部署（真链路：会话 + 事件流 + 审批走本地策略） ─────────────────
if [ -n "$BUNDLE" ]; then
  run "5/6 远程部署（--bootstrap：远端没装就先推分发包）" df remote deploy "$NAME" "$LOCATION" \
      --mission "$MISSION" --bootstrap --bundle "$BUNDLE" --idle-timeout 600 --json || true
else
  run "5/6 远程部署（远端需已装引擎）" df remote deploy "$NAME" "$LOCATION" \
      --mission "$MISSION" --idle-timeout 600 --json || true
fi

# ── 6. 证据包 ─────────────────────────────────────────────────────────────
run "6/6 诊断包（脱敏后的本机证据）" df diag --out "dist/diag-remote-accept-${STAMP}.zip" || true

say ""
say "=============================================================="
say "结论：通过 $PASS 步 / 失败 $FAIL 步"
say "报告：$REPORT"
say "（报告里是每一步的**原始输出**；验收结论以它为准）"
say "=============================================================="
[ "$FAIL" -eq 0 ]
