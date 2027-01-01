#!/usr/bin/env bash
set -uo pipefail
cd "$(dirname "$0")/../../.." || exit 1   # → 仓库根

OUT_DIR="dist"
OUT="$OUT_DIR/deployfix-demo.zip"
LIMIT_BYTES=$((5 * 1024 * 1024 * 1024))

mkdir -p "$OUT_DIR" || { echo "dist=FAIL（无法创建 $OUT_DIR）"; exit 1; }
rm -f "$OUT"

items=""
for path in integrations/jiuwen docs/jiuwen-demo examples/failing-compose; do
  [ -e "$path" ] && items="$items $path"
done
[ -z "$items" ] && { echo "dist=FAIL（没有可打包的路径）"; exit 1; }

packed=no
if command -v zip >/dev/null 2>&1; then
  if zip -qr "$OUT" $items \
      -x '*/python/.venv/*' -x '*/.venv/*' \
      -x '*/__pycache__/*' -x '*.pyc' \
      -x '*/bin/*' -x '*/.pytest_cache/*' -x '*/.deployfix/*'; then
    packed=zip
  fi
fi

if [ "$packed" = "no" ]; then
  PY="${PYTHON:-python}"
  if ! command -v "$PY" >/dev/null 2>&1; then
    echo "dist=SKIP（既没有 zip 也没有 python；未跑不算通过）"
    exit 0
  fi
  if ! "$PY" - "$OUT" $items <<'PYCODE'
import pathlib, sys, zipfile

out = pathlib.Path(sys.argv[1])
roots = [pathlib.Path(p) for p in sys.argv[2:]]
EXCLUDE_DIRS = {".venv", "__pycache__", "bin", ".pytest_cache", ".deployfix"}

count = 0
with zipfile.ZipFile(out, "w", zipfile.ZIP_DEFLATED) as zf:
    for root in roots:
        if root.is_file():
            zf.write(root, root.as_posix())
            count += 1
            continue
        for path in root.rglob("*"):
            if not path.is_file():
                continue
            if EXCLUDE_DIRS & set(path.parts):
                continue
            if path.suffix == ".pyc":
                continue
            zf.write(path, path.as_posix())
            count += 1
if count == 0:
    sys.exit("没有打包进任何文件")
print(f"packed_files={count}")
PYCODE
  then
    echo "dist=FAIL（Python 打包失败）"
    exit 1
  fi
  packed=python
fi

# ── 产物必须真的存在且非空 ─────────────────────────────────────────────────
[ -f "$OUT" ] || { echo "dist=FAIL（$OUT 不存在）"; exit 1; }
size=$(wc -c < "$OUT" | tr -d ' ')
case "$size" in
  ''|*[!0-9]*) echo "dist=FAIL（读不出包大小：'$size'）"; exit 1 ;;
esac
[ "$size" -gt 0 ] || { echo "dist=FAIL（包是空的）"; exit 1; }

human=$(awk -v b="$size" 'BEGIN { printf "%.1f MB", b/1024/1024 }')

# ── 5GB 上限（Q32） ────────────────────────────────────────────────────────
if [ "$size" -ge "$LIMIT_BYTES" ]; then
  echo "dist=FAIL size=$human 超过 5GB 上限"
  exit 1
fi

# ── 包里不该有本机产物（打了就该现形，而不是等评审解压时发现） ──────────────
if command -v unzip >/dev/null 2>&1; then
  entries=$(unzip -l "$OUT" 2>/dev/null | tail -1 | awk '{print $2}')
  leaks=$(unzip -l "$OUT" 2>/dev/null | grep -cE '\.venv/|__pycache__/|\.pyc$' || true)
else
  entries="未知"
  leaks=$("$(command -v python || command -v python3)" - "$OUT" <<'PYCODE' 2>/dev/null || echo 0
import sys, zipfile
with zipfile.ZipFile(sys.argv[1]) as zf:
    names = zf.namelist()
print(sum(1 for n in names if ".venv/" in n or "__pycache__/" in n or n.endswith(".pyc")))
PYCODE
)
fi
if [ "${leaks:-0}" != "0" ]; then
  echo "dist=FAIL（包里混进了本机产物：$leaks 个）"
  exit 1
fi

echo "dist=$human（${entries:-未知} 个文件，打包器=$packed）"
echo "dist_path=$OUT"
echo "dist_verdict=PASS（≤5GB，无本机产物）"
