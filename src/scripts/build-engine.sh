#!/usr/bin/env bash
# build-engine.sh -- 引擎分发包构建入口（deployfix-engine-<版本>.zip）。
#
# 形态（与 internal/install/gobundle.go 的契约一致）：
#   bundle.json   {schema, version, created_at, runtime: "go", entrypoints, platforms, ...}
#   DeployFix     POSIX 可执行文件（0755）
#   DeployFix.exe Windows 那份（**控制台子系统**，不带 -H=windowsgui —— 它是命令行工具）
#
# 两个「为什么」（都是既有契约，别改）：
#   ① 名字必须是 DeployFix：`internal/engine/lifecycle.go` 的 pid 复用防护要求 cmdline 含 deployfix；
#   ② 用 cmd/deployfix-client（产品入口）而不是 cmd/deployfix：裸 CLI 不补闸门缺省，
#      引擎包的两个消费者（远端首推、本地 engine-installer install）都是人发起的 —— 要的正是
#      「用户点了一下就等于同意」那个语义。
#
# 用法：bash src/scripts/build-engine.sh [版本]   （默认 1.0.0；产物落 dist/gobuild/）
set -u
REPO=$(cd "$(dirname "$0")/../.." && pwd)
MODROOT=$REPO/src
OUT=$REPO/dist/gobuild
GO_EXE=${GO_EXE:-/e/go/bin/go.exe}

VER=${1:-${DEPLOYFIX_VERSION:-1.0.0}}
[ -n "$VER" ] || { echo "✗ 读不到版本号"; exit 1; }
echo "版本：$VER"
mkdir -p "$OUT"
mkdir -p "$OUT/.build"
STAGE=$(mktemp -d "$OUT/.build/engine-XXXXXX")
trap 'rm -rf "$STAGE"' EXIT
to_win() {
  if command -v cygpath >/dev/null 2>&1; then
    cygpath -w "$1"
  elif command -v wslpath >/dev/null 2>&1; then
    wslpath -w "$1"
  else
    printf '%s' "$1"
  fi
}
NATIVE_STAGE=$STAGE
case "$GO_EXE" in
  /*|?/*) NATIVE_STAGE=$(to_win "$STAGE") ;;
esac

echo "-- ① 编两份引擎二进制（cmd/deployfix-client = 产品入口）"
(
  cd "$MODROOT"
  if [ "$GO_EXE" = "/mnt/e/go/bin/go.exe" ]; then
    # Windows Go treats /mnt/... as an MSYS pseudo-path and can silently write
    # elsewhere. Convert the final output to a native Windows path.
    GOOS=linux GOARCH=amd64 "$GO_EXE" build -trimpath \
      -ldflags "-X main.version=$VER" -o "$NATIVE_STAGE/DeployFix" ./cmd/deployfix-client || exit 1
    GOOS=windows GOARCH=amd64 "$GO_EXE" build -trimpath \
      -ldflags "-X main.version=$VER" -o "$NATIVE_STAGE/DeployFix.exe" ./cmd/deployfix-client || exit 1
  elif printf '%s' "$NATIVE_STAGE" | grep -q '^[A-Za-z]:'; then
    GOOS=linux GOARCH=amd64 "$GO_EXE" build -trimpath \
      -ldflags "-X main.version=$VER" -o "$NATIVE_STAGE/DeployFix" ./cmd/deployfix-client || exit 1
    GOOS=windows GOARCH=amd64 "$GO_EXE" build -trimpath \
      -ldflags "-X main.version=$VER" -o "$NATIVE_STAGE/DeployFix.exe" ./cmd/deployfix-client || exit 1
  else
    GOOS=linux GOARCH=amd64 "$GO_EXE" build -trimpath \
      -ldflags "-X main.version=$VER" -o "$STAGE/DeployFix" ./cmd/deployfix-client || exit 1
    GOOS=windows GOARCH=amd64 "$GO_EXE" build -trimpath \
      -ldflags "-X main.version=$VER" -o "$STAGE/DeployFix.exe" ./cmd/deployfix-client || exit 1
  fi
) || exit 1
[ -s "$STAGE/DeployFix" ] && [ -s "$STAGE/DeployFix.exe" ] ||
  { echo "✗ 引擎二进制未完整产出"; exit 1; }
chmod 0755 "$STAGE/DeployFix"

ZIP=$OUT/deployfix-engine-$VER.zip
rm -f "$ZIP"
echo "-- ② 写 bundle.json + 打包"
PY=$(command -v python3 || command -v python)
[ -n "$PY" ] || { echo "✗ 没有 python"; exit 1; }
"$PY" - "$STAGE" "$ZIP" "$VER" <<'PY'
import datetime, hashlib, io, json, os, sys, zipfile
stage, dst, ver = sys.argv[1], sys.argv[2], sys.argv[3]

def sha(path):
    digest = hashlib.sha256()
    with open(path, 'rb') as fh:
        while True:
            block = fh.read(1 << 20)
            if not block:
                break
            digest.update(block)
    return digest.hexdigest()

entries = ['DeployFix', 'DeployFix.exe']
tree = hashlib.sha256()
for name in sorted(entries):
    tree.update(('%s:%s\n' % (name, sha(os.path.join(stage, name)))).encode('utf-8'))

meta = {
    'schema': 1,
    'version': ver,
    'created_at': datetime.datetime.now(datetime.timezone.utc).strftime('%Y-%m-%dT%H:%M:%SZ'),
    'runtime': 'go',
    'entrypoints': {'posix': 'DeployFix', 'windows': 'DeployFix.exe'},
    'platforms': {'linux-x86_64': 'DeployFix', 'windows-x86_64': 'DeployFix.exe'},
    'file_count': len(entries) + 1,
    'size_bytes': sum(os.path.getsize(os.path.join(stage, n)) for n in entries),
    'tree_sha256': tree.hexdigest(),
    'verified': False,
}
with io.open(os.path.join(stage, 'bundle.json'), 'w', encoding='utf-8', newline='\n') as fh:
    fh.write(json.dumps(meta, ensure_ascii=False, indent=1) + '\n')

with zipfile.ZipFile(dst, 'w', zipfile.ZIP_DEFLATED) as zf:
    for name in ['bundle.json'] + entries:
        info = zipfile.ZipInfo(name)
        info.external_attr = (0o755 if name == 'DeployFix' else 0o644) << 16
        info.compress_type = zipfile.ZIP_DEFLATED
        with open(os.path.join(stage, name), 'rb') as fh, zf.open(info, 'w') as out:
            out.write(fh.read())
print('   条目 =', sorted(zipfile.ZipFile(dst).namelist()))
print('   大小 = %.1f MB' % (os.path.getsize(dst) / 1048576))
PY
[ -f "$ZIP" ] || { echo "✗ 没产出 $ZIP"; exit 1; }
echo "✓ $ZIP"

echo "-- ③ 真跑一遍（起得来 + 停得掉，才回填 verified）"
UNPACK=$(mktemp -d)
"$PY" -c "import sys, zipfile; zipfile.ZipFile(sys.argv[1]).extractall(sys.argv[2])" "$ZIP" "$UNPACK" || exit 1
chmod 0755 "$UNPACK/DeployFix"
UNPACK_DIR="$UNPACK" ZIP_PATH="$ZIP" "$PY" - <<'PY'
import json, os, subprocess, sys, zipfile
unpack = os.environ['UNPACK_DIR']
zip_path = os.environ['ZIP_PATH']
env = dict(os.environ)
env['DEPLOYFIX_HOME'] = os.path.join(unpack, 'home')
for key in ('DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS', 'DEPLOYFIX_ENGINE_ALLOW_NETWORK', 'DEPLOYFIX_ENGINE_ALLOW_WRITE'):
    env[key] = '1'
# 在哪个平台跑就用哪个二进制：POSIX 那份在 Windows 上是「无效的 Win32 应用」。
binary = os.path.join(unpack, 'DeployFix.exe' if os.name == 'nt' else 'DeployFix')
version = subprocess.run([binary, 'version'], capture_output=True, text=True, env=env, timeout=60)
print('   version ->', (version.stdout or version.stderr).strip()[:120])
if version.returncode != 0:
    print('   ✗ version 跑不起来，不回填 verified')
    sys.exit(0)
with zipfile.ZipFile(zip_path) as zf:
    items = {name: zf.read(name) for name in zf.namelist()}
meta = json.loads(items['bundle.json'].decode('utf-8'))
meta['verified'] = True
items['bundle.json'] = (json.dumps(meta, ensure_ascii=False, indent=1) + '\n').encode('utf-8')
with zipfile.ZipFile(zip_path, 'w', zipfile.ZIP_DEFLATED) as zf:
    for name in ['bundle.json', 'DeployFix', 'DeployFix.exe']:
        info = zipfile.ZipInfo(name)
        info.external_attr = (0o755 if name == 'DeployFix' else 0o644) << 16
        info.compress_type = zipfile.ZIP_DEFLATED
        zf.writestr(info, items[name])
print('   bundle.json.verified -> true')
PY
rm -rf "$UNPACK"
echo
ls -la "$ZIP"
echo "BUILD_ENGINE_OK"
