#!/usr/bin/env bash
# build-client.sh -- 客户端产物构建入口（多平台）。M4 · B1（macOS）/ B2（arm64）落地。
#
# 产物命名走 `src/internal/artifacts` 的统一词表（platform: windows|linux|macos；arch: x86_64|arm64）：
#   dist/gobuild/deployfix-client-<平台>-<架构>-<版本>.zip   （zip 里一层 `DeployFix/DeployFix.exe`）
#
# ⚠ 诚实边界（卡里点名，别改）：**没有对应真机就不许说「验过」**。
#   本脚本只保证「能交叉编译 + 产物形状对」，真机验证那是另一件事：
#     macOS  —— 需要一台 mac 解包跑 `./DeployFix client`（浏览器档）
#     arm64  —— 需要 arm 设备（或 qemu）跑 `./DeployFix version`
#   没有机器时在本仓库 `docs/dev/deploy-coverage-plan.md` §9 的 B1/B2 行写「能编，未验」。
#
# 用法：
#   bash src/scripts/build-client.sh                   # 全部平台（版本取 pyproject.toml）
#   bash src/scripts/build-client.sh windows-x86_64    # 只出一个
#   bash src/scripts/build-client.sh --list            # 列出支持的目标
#   DEPLOYFIX_VERSION=1.0.0 bash src/scripts/build-client.sh windows-x86_64
set -u
REPO=$(cd "$(dirname "$0")/../.." && pwd)
MODROOT=$REPO/src
OUT=$REPO/dist/gobuild
GO_EXE=${GO_EXE:-/e/go/bin/go.exe}

VER=${DEPLOYFIX_VERSION:-$(sed -n 's/^version *= *"\(.*\)"/\1/p' "$REPO/pyproject.toml" 2>/dev/null | head -1 | tr -d '\r')}
[ -n "$VER" ] || { echo "✗ 读不到版本号（可用 DEPLOYFIX_VERSION 指定）"; exit 1; }

# 目标矩阵：<goos>/<goarch>  <产物平台> <产物架构>
targets() {
  cat <<'EOF'
windows amd64 windows x86_64
linux amd64 linux x86_64
linux arm64 linux arm64
darwin amd64 macos x86_64
darwin arm64 macos arm64
EOF
}

list_targets() {
  targets | awk '{print $3"-"$4}'
}

build_one() {
  local want="$1"
  local found=0
  while read -r goos goarch plat arch; do
    [ "$plat-$arch" = "$want" ] || continue
    found=1
    local name="deployfix-client-$plat-$arch-$VER.zip"
    mkdir -p "$OUT/.build"
    local stage
    stage=$(mktemp -d "$OUT/.build/client-XXXXXX")
    local exe="DeployFix"
    [ "$plat" = "windows" ] && exe="DeployFix.exe"
    local ldflags='-X main.version='"$VER"
    local tags=""
    [ "$plat" = "windows" ] && { ldflags="-H=windowsgui $ldflags"; tags="clientgui"; }
    echo "-- $name（GOOS=$goos GOARCH=$goarch）"
    local output="$stage/DeployFix/$exe"
    case "$GO_EXE" in
      /mnt/*) output=$(wslpath -w "$output") ;;
    esac
    if ! (cd "$MODROOT" && GOOS=$goos GOARCH=$goarch "$GO_EXE" build -trimpath ${tags:+-tags "$tags"} \
          -ldflags "$ldflags" -o "$output" ./cmd/deployfix-client) ||
       [ ! -s "$stage/DeployFix/$exe" ]; then
      echo "   ✗ 编不出来"; rm -rf "$stage"; return 1
    fi
    mkdir -p "$OUT"
    if ! PY=$(command -v python3 || command -v python); then
      echo "   ✗ 没有 python，打不了 zip"; rm -rf "$stage"; return 1
    fi
    "$PY" - "$stage" "$OUT/$name" <<'PY'
import os, sys, zipfile
stage, dst = sys.argv[1], sys.argv[2]
entries = []
for root, _, files in os.walk(stage):
    for fn in files:
        full = os.path.join(root, fn)
        entries.append((os.path.relpath(full, stage).replace(os.sep, '/'), full))
entries.sort()
with zipfile.ZipFile(dst, 'w', zipfile.ZIP_DEFLATED) as zf:
    for rel, full in entries:
        zf.write(full, rel)
print('   条目 =', [rel for rel, _ in entries])
PY
    local size
    size=$(stat -c %s "$OUT/$name" 2>/dev/null || echo 0)
    echo "   ✓ $OUT/$name（$size 字节）"
    rm -rf "$stage"
  done < <(targets)
  [ "$found" = "1" ] || { echo "✗ 不认识的目标：$want（可用：$(list_targets | tr '\n' ' ')）"; return 1; }
}

case "${1:-}" in
  --list) list_targets; exit 0 ;;
  "")
    bad=0
    while read -r t; do build_one "$t" || bad=1; done < <(list_targets)
    echo ""
    if [ "$bad" = "0" ]; then echo "BUILD_CLIENT_OK（产物在 $OUT/）"; else echo "BUILD_CLIENT_FAIL"; exit 1; fi
    echo ""
    echo "⚠ 这些产物只证明「能交叉编」：macOS 与 arm64 的**真机验证**各自需要一台机器"
    echo "  （mac 上跑 ./DeployFix client；arm 设备上跑 ./DeployFix version）——没验就照实写「未验」。"
    ;;
  *) build_one "$1" && { [ "$1" != "windows-x86_64" ] || echo BUILD_CLIENT_OK; } ;;
esac
