#!/usr/bin/env bash
# 本仓库（N3 独立派生仓库）的内层 Setup 构建：与 _scratch/build_setup_release.sh 同步骤，
# 但 REPO 指向本仓库（那份脚本写死了老仓库 /mnt/d/.new_project/deployfix，跑错树比编不出来更坏）。
set -u
REPO=$(cd "$(dirname "$0")/../.." && pwd)
MODROOT=$REPO/src
OUT=$REPO/dist/gobuild
PAY=$MODROOT/cmd/deployfix-setup/payload
GO_EXE=${GO_EXE:-/e/go/bin/go.exe}

VER=${DEPLOYFIX_VERSION:-1.0.0}
[ -n "$VER" ] || { echo "✗ 读不到版本号（可用 DEPLOYFIX_VERSION 指定）"; exit 1; }
echo "版本：$VER"

CLIENT_SRC=${DEPLOYFIX_CLIENT_ZIP:-$OUT/deployfix-client-windows-x86_64-$VER.zip}
ENGINE_SRC=${DEPLOYFIX_ENGINE_ZIP:-$OUT/deployfix-engine-$VER.zip}
CLIENT_ZIP=$(basename "$CLIENT_SRC")
ENGINE_ZIP=$(basename "$ENGINE_SRC")
[ -f "$CLIENT_SRC" ] || { echo "✗ 缺客户端载荷：$CLIENT_SRC（先跑 build-client.sh windows-x86_64）"; exit 1; }
[ -f "$ENGINE_SRC" ] || { echo "✗ 缺引擎载荷：$ENGINE_SRC（先跑 build-engine.sh）"; exit 1; }

# 没有新的内外层材料就复用 Setup 时，把旧载荷原样再包一遍是构建成功、
# 产品未更新。嵌入的客户端和引擎必须晚于源码里的界面/引擎，且彼此不早于客户端。
CLIENT_MTIME=$(stat -c %Y "$CLIENT_SRC")
ENGINE_MTIME=$(stat -c %Y "$ENGINE_SRC")
STATIC_MTIME=$(stat -c %Y "$MODROOT/internal/webstatic/static/index.html")
[ "$CLIENT_MTIME" -ge "$STATIC_MTIME" ] ||
  { echo "✗ $CLIENT_ZIP 早于界面源码，请先重建客户端载荷（DEPLOYFIX_CLIENT_ZIP）"; exit 1; }
[ "$ENGINE_MTIME" -ge "$CLIENT_MTIME" ] ||
  { echo "✗ $ENGINE_ZIP 不晚于客户端载荷，请按客户端后再引擎的顺序重建"; exit 1; }

PY=$(command -v python3 || command -v python)
[ -n "$PY" ] || { echo "✗ 没有 python"; exit 1; }
# Git Bash may inherit a GBK console encoding on Chinese Windows. Keep status
# glyphs portable in that environment.
export PYTHONIOENCODING=utf-8

# ── 载荷形态守卫（**装不出来的东西不许编进安装器**）──────────────────────────────
# zip 里的条目必须恰好是 `DeployFix/DeployFix.exe`：更新器 `release.FindArtifactExe` 的兜底
# `filepath.Glob("**/DeployFix.exe")` 在生产实现里只当一层用 ⇒ 两层布局在更新那条路上找不到 exe。
"$PY" - "$CLIENT_SRC" <<'PY' || exit 1
import sys, zipfile
path = sys.argv[1]
with zipfile.ZipFile(path) as zf:
    entries = sorted(zf.namelist())
want = ['DeployFix/DeployFix.exe']
if entries != want:
    print(f'✗ 客户端 zip 的条目不对：{entries}')
    print(f'  必须恰好是 {want}')
    sys.exit(1)
print(f'✓ 载荷布局：{entries}')
PY
echo "载荷：$CLIENT_ZIP ($(( $(stat -c %s "$CLIENT_SRC") / 1048576 )) MB) + $ENGINE_ZIP"

cleanup() { rm -f "$PAY/$CLIENT_ZIP" "$PAY/$ENGINE_ZIP"; }
trap cleanup EXIT
mkdir -p "$OUT" "$PAY"
cp "$CLIENT_SRC" "$PAY/$CLIENT_ZIP"
cp "$ENGINE_SRC" "$PAY/$ENGINE_ZIP"

LDFLAGS="-H=windowsgui -X main.version=$VER"

echo "── ⓪ 重生成图标资源段（go run ./scripts/mkwinres）"
(cd "$MODROOT" && "$GO_EXE" run ./scripts/mkwinres) || exit 1

echo "── ① DeployFix-Setup.exe（GOOS=windows + -H=windowsgui + 真载荷）"
(cd "$MODROOT" && GOOS=windows GOARCH=amd64 "$GO_EXE" build -trimpath -ldflags "$LDFLAGS" \
  -o "$OUT/DeployFix-Setup.exe" ./cmd/deployfix-setup) || exit 1

echo "── ② deployfix-setup-linux（原生孪生，同样嵌真载荷）"
(cd "$MODROOT" && GOOS=linux GOARCH=amd64 "$GO_EXE" build -trimpath -ldflags "-X main.version=$VER" \
  -o "$OUT/deployfix-setup-linux" ./cmd/deployfix-setup) || exit 1

echo
echo "── ③ PE 子系统自证（2 = GUI）与大小"
"$PY" - "$OUT" <<'PY'
import os, struct, sys
out = sys.argv[1]
problems = 0
for name in ('DeployFix-Setup.exe', 'deployfix-setup-linux'):
    path = os.path.join(out, name)
    size = os.path.getsize(path) if os.path.isfile(path) else -1
    if name.endswith('.exe') and size > 0:
        with open(path, 'rb') as fh:
            data = fh.read(0x400)
        off = struct.unpack_from('<I', data, 0x3C)[0]
        sub = struct.unpack_from('<H', data, off + 24 + 68)[0]
        ok = sub == 2
        problems += 0 if ok else 1
        print(f'  {name}: {size:,} bytes  subsystem={sub} ({"GUI OK" if ok else "NOT GUI"})')
    else:
        print(f'  {name}: {size:,} bytes')
sys.exit(1 if problems else 0)
PY
[ $? -eq 0 ] || exit 1

echo
echo "── ④ 内层载荷自证（payload.embedded 必须是 ok）"
SELFTEST_JSON=$("$OUT/DeployFix-Setup.exe" --selftest --json 2>/dev/null)
printf '%s' "$SELFTEST_JSON" | grep -A2 '"payload.embedded"' | head -6
printf '%s' "$SELFTEST_JSON" | grep -A2 '"payload.embedded"' | grep -q '"state": "ok"' || { echo "✗ payload.embedded 不是 ok"; exit 1; }

echo
echo "── ⑤ 编完即清：payload/ 里不许留 zip"
cleanup
trap - EXIT
ls -1 "$PAY" | sed 's/^/  /'
if ls -1 "$PAY"/*.zip >/dev/null 2>&1; then
  echo "✗ payload/ 里还留着 zip：下一个编这个产物的人会把别人的载荷编进去" >&2
  exit 1
fi
echo "  ✓ 没有残留 zip（go:embed 的输入目录是干净的）"
echo "BUILD_SETUP_OK"
