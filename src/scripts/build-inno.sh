#!/usr/bin/env bash
set -u
REPO=$(cd "$(dirname "$0")/../.." && pwd)
to_win() {
  if command -v cygpath >/dev/null 2>&1; then
    cygpath -w "$1"
  elif command -v wslpath >/dev/null 2>&1; then
    wslpath -w "$1"
  else
    printf '%s' "$1"
  fi
}
REPO_WIN=$(to_win "$REPO")
OUT=$REPO/dist/gobuild
SRC=$REPO/src
INNO=$SRC/packaging/inno
PAY=$OUT/payload
JIUWEN_RUNTIME=$OUT/jiuwen-runtime
if [ -n "${INNO_ISCC:-}" ]; then
  ISCC=$INNO_ISCC
elif [ -f "/c/Program Files (x86)/Inno Setup 6/ISCC.exe" ]; then
  ISCC="/c/Program Files (x86)/Inno Setup 6/ISCC.exe"
else
  ISCC="/mnt/c/Program Files (x86)/Inno Setup 6/ISCC.exe"
fi
ICO=$SRC/assets/deployfix.ico

# ── 变体：只决定「用哪份 .iss」与「产物叫什么」，安装动作一处不另写 ──────────────
VARIANT=normal
POSITIONAL=()
while [ $# -gt 0 ]; do
  case "$1" in
    --variant|-v)
      [ $# -ge 2 ] || { echo "✗ --variant 后面要跟 normal 或 jiuwen"; exit 2; }
      VARIANT=$2; shift 2; continue ;;
    --variant=*)
      VARIANT=${1#--variant=}; shift; continue ;;
    -h|--help)
      sed -n '2,26p' "$0" | sed 's/^# \{0,1\}//'; exit 0 ;;
    *)
      POSITIONAL+=("$1"); shift ;;
  esac
done
case "$VARIANT" in
  normal)
    ISS=$INNO/deployfix.iss
    BASENAME=deployfix-inno-windows-x86_64 ;;
  jiuwen)
    ISS=$INNO/deployfix-jiuwen.iss
    BASENAME=deployfix-jiuwen-windows-x86_64 ;;
  *)
    echo "✗ 不认识的变体：$VARIANT（可用：normal / jiuwen）"; exit 2 ;;
esac

if [ "$VARIANT" = "jiuwen" ]; then
  DEFAULT_VER=1.0.0
else
  DEFAULT_VER=$(sed -n 's/^version *= *"\(.*\)"/\1/p' "$REPO/pyproject.toml" 2>/dev/null | head -1 | tr -d '\r')
fi
VER=${POSITIONAL[0]:-${DEPLOYFIX_VERSION:-$DEFAULT_VER}}
[ -n "$VER" ] || { echo "✗ 读不到版本号（可用 DEPLOYFIX_VERSION 指定）"; exit 1; }
echo "变体：$VARIANT（$(basename "$ISS")）"
echo "版本：$VER"

SETUP_SRC=${DEPLOYFIX_SETUP_EXE:-$OUT/DeployFix-Setup.exe}
ENGINE_SRC=${DEPLOYFIX_ENGINE_ZIP:-$OUT/deployfix-engine-$VER.zip}
[ -f "$SETUP_SRC" ] || { echo "✗ 缺内层载荷：$SETUP_SRC"; exit 1; }
[ -f "$ICO" ] || { echo "✗ 缺图标：$ICO"; exit 1; }
[ -f "$ISCC" ] || { echo "✗ 找不到 Inno Setup 6：$ISCC（可用 INNO_ISCC 指定）"; exit 1; }
[ -f "$INNO/ChineseSimplified.isl" ] || { echo "✗ 缺简体中文语言文件：$INNO/ChineseSimplified.isl"; exit 1; }
[ -f "$ISS" ] || { echo "✗ 缺安装脚本：$ISS"; exit 1; }

mkdir -p "$PAY"
rm -f "$PAY"/*.exe "$PAY"/*.ico "$PAY"/*.zip 2>/dev/null
if [ "$VARIANT" = "jiuwen" ]; then
  # The prior (aborted) copy may have seeded a tree when the staging directory
  # was still present. Delete only this generated payload subtree.
  rm -rf "$PAY/jiuwen"
fi
cp "$SETUP_SRC" "$PAY/DeployFix-Setup.exe" || exit 1
cp "$ICO" "$PAY/deployfix.ico" || exit 1
HAVE_ENGINE=0
if [ -f "$ENGINE_SRC" ]; then
  cp "$ENGINE_SRC" "$PAY/deployfix-engine.zip"
  HAVE_ENGINE=1
else
  echo "⚠ 没有引擎载荷（$ENGINE_SRC）：这次装出来的安装根里不会有 engine.zip"
fi
# 参赛版的两件启动器由 .iss 从 variant/ 里取（相对 .iss 所在目录），这里只断言它们在。
if [ "$VARIANT" = "jiuwen" ]; then
  for extra in variant/DeployFix-Jiuwen.vbs variant/DeployFix-Jiuwen.cmd variant/DeployFix-Jiuwen-Setup.cmd; do
    [ -f "$INNO/$extra" ] || { echo "✗ 参赛版缺启动器：$INNO/$extra"; exit 1; }
  done
  [ -f "$JIUWEN_RUNTIME/jiuwen-runtime.zip" ] ||
    { echo "✗ 缺 openJiuwen 运行时归档：$JIUWEN_RUNTIME/jiuwen-runtime.zip（先跑 build-jiuwen-runtime.sh）"; exit 1; }
  rm -rf "$PAY/jiuwen"
  mkdir -p "$PAY/jiuwen"
  # Inno embeds exactly one archive. Do not traverse or copy the staging tree:
  # it no longer exists after build-jiuwen-runtime.sh publishes its ZIP.
  cp "$JIUWEN_RUNTIME/jiuwen-runtime.zip" "$PAY/jiuwen/jiuwen-runtime.zip" || exit 1
  echo "── 参赛版启动器：variant/DeployFix-Jiuwen.vbs + .cmd + 引导脚本（数据隔离：安装盘\\DeployFix-Jiuwen-data）"
  echo "── openJiuwen 运行时归档：$JIUWEN_RUNTIME/jiuwen-runtime.zip"
fi
echo "── ① 载荷：$(basename "$SETUP_SRC")（$(( $(stat -c %s "$SETUP_SRC") / 1048576 )) MB）+ deployfix.ico + 引擎 $([ $HAVE_ENGINE -eq 1 ] && echo yes || echo no)"

echo "── ② 内层载荷自证（肚子空了双击就「响亮回 2 却看不见」）"
SELFTEST_JSON=$("$PAY/DeployFix-Setup.exe" --selftest --json 2>/dev/null)
if printf '%s' "$SELFTEST_JSON" | grep -q '"payload.embedded"'; then
  printf '%s' "$SELFTEST_JSON" | grep -A2 '"payload.embedded"' | head -6
  printf '%s' "$SELFTEST_JSON" | grep -A2 '"payload.embedded"' | grep -q '"state": "ok"' || { echo "✗ payload.embedded 不是 ok —— 这个 Setup.exe 装不了东西"; exit 1; }
else
  echo "✗ 内层载荷自检里没有 payload.embedded —— 这个 Setup.exe 装不了东西"; exit 1
fi

echo "── ③ ISCC 编译"
if ! MSYS2_ARG_CONV_EXCL="*" "$ISCC" /Qp /O"$(to_win "$OUT")" /DAppVersion="$VER" \
     /DPayloadDir="$(to_win "$PAY")" "$(to_win "$ISS")"; then
  echo BUILD_FAILED; exit 1
fi
EXE=$OUT/$BASENAME-$VER.exe
[ -f "$EXE" ] || { echo "✗ 没产出 $EXE"; exit 1; }
if [ "$VARIANT" = "jiuwen" ]; then
  rm -rf "$PAY/jiuwen"
fi
echo "✓ 产物：$EXE（$(( $(stat -c %s "$EXE") / 1048576 )) MB）"

echo ""
echo "静默装：\"$EXE\" /VERYSILENT /SUPPRESSMSGBOXES /NORESTART /LOG=\"D:\\df-inno-install.log\""
echo "  （运行前先设 TEMP/TMP 到与安装盘同容量的目录：Inno 的自解包目录跟随这两个变量。）"
echo "静默卸：安装目录里的 unins000.exe /VERYSILENT"
sha256sum "$EXE"
echo "BUILD_INNO_RELEASE_DONE"
