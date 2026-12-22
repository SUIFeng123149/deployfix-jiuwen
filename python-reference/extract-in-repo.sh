#!/usr/bin/env bash
# 把参考实现解包到**仓库内**的约定落点 `python-reference/src/`。
#
# 为什么是仓库内（而不是 /tmp）：
#   少数**验收程序**按**仓库根相对路径**读参考实现（例 `49` 读
#   `python-reference/src/deployfix/win_setup.py`）—— 它们不知道 `/tmp` 那个解包位。
#   放在仓库内，程序、regen、pytest **三条路都指向同一份**，不会出现"某一条路能跑、
#   另一条报 FileNotFound"的错位（实测踩到：49 与 65 各挂一次）。
#
# ⚠ 解包结果**不进版本控制**（`.gitignore` 已忽略 `python-reference/src/`）：
#   要还原就跑本脚本（或 `extract.sh`）。
set -euo pipefail

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO="$(cd "$HERE/.." && pwd)"
DEST="$REPO/python-reference"

echo "== 解包到仓库内：$DEST/src/deployfix =="
rm -rf "$DEST/src"
# ⚠ 不能直接把 `$DEST` 交给 `extract.sh`：那个脚本会**拒绝非空目标**（防覆盖），
#   而 `$DEST` 正是本脚本所在的 `python-reference/`（放着 tar 与文档）。
#   所以这里自己解（目标目录 `$DEST` 已存在是预期内的事）：
tar -xzf "$HERE/deployfix-python-reference-src.tar.gz" -C "$DEST" --transform 's,^deployfix,src/deployfix,'
[ -f "$DEST/src/deployfix/__init__.py" ] || { echo "解包结果不对" >&2; exit 1; }
echo "  文件数：$(find "$DEST/src/deployfix" -type f | wc -l)"

echo
echo "== 让 venv 也能 import（仓库 venv + 沙盒 venv 都指一次）=="
for V in "$REPO/.venv" "$HOME/new_project/deployfix/.venv"; do
  [ -d "$V" ] || continue
  for SP in "$V"/lib/python*/site-packages "$V"/Lib/site-packages; do
    [ -d "$SP" ] || continue
    for PTH in "$SP"/_editable_impl_deployfix.pth "$SP"/__editable__.deployfix*.pth; do
      [ -f "$PTH" ] || continue
      [ -f "$PTH.bak-prearchive" ] || cp -f "$PTH" "$PTH.bak-prearchive" 2>/dev/null || true
      printf '%s' "$DEST/src" > "$PTH"
      echo "  set $PTH -> $DEST/src"
    done
  done
done

echo
echo "== 自检 =="
for V in "$REPO/.venv" "$HOME/new_project/deployfix/.venv"; do
  PY="$V/bin/python"
  [ -x "$PY" ] || continue
  "$PY" -c "import deployfix; print('  ok', '$V', deployfix.__file__)" 2>&1 | tail -1
done
