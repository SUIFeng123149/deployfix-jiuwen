#!/usr/bin/env bash
# 把归档的 Python 参考实现解包出来（默认解到仓库外的临时目录）。
#
# 什么时候需要它：
#   ① 要**重建某个冻结金标**（某个域的行为要有意变更、或要把历史语义再算一遍）；
#   ② 要**追查"当年参考实现是怎么写的"**（`regen.py` 里的语义细节）；
#   ③ 要跑 Python 时代的测试（`tests/` 里那批，见仓库根 `python-reference/README.md`）。
#
# 平时**不需要**它 —— 金标已是冻结快照，Go 是唯一实现。
#
# 用法：
#   bash python-reference/extract.sh                 # → /tmp/deployfix-pyref-<随机>
#   bash python-reference/extract.sh /path/to/dir    # 解到指定目录（必须不存在或为空）
set -euo pipefail

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
TAR="$HERE/deployfix-python-reference-src.tar.gz"
REPO_ROOT="$(cd "$HERE/.." && pwd)"

if [ ! -f "$TAR" ]; then
  echo "找不到归档件：$TAR" >&2
  exit 1
fi

DEST="${1:-}"
if [ -z "$DEST" ]; then
  DEST="$(mktemp -d /tmp/deployfix-pyref-XXXXXX)"
else
  if [ -e "$DEST" ] && [ -n "$(ls -A "$DEST" 2>/dev/null || true)" ]; then
    echo "目标目录已存在且非空，拒绝覆盖：$DEST" >&2
    exit 1
  fi
  mkdir -p "$DEST"
fi

echo "== 校验归档指纹 =="
if [ -f "$HERE/SHA256SUMS.txt" ]; then
  # manifest 里的路径是**相对仓库根**写的（例 `python-reference/xxx.tar.gz`），
  # 所以校验要在仓库根跑 —— 不能在 $HERE 里跑（会找不到文件而误报"被改过"）。
  if ( cd "$REPO_ROOT" && grep -v '^#' "$HERE/SHA256SUMS.txt" | sha256sum -c - ); then
    echo "指纹 OK"
  else
    echo "归档件 sha256 与 manifest 不符 —— 归档被改过或被损坏" >&2
    exit 1
  fi
else
  echo "（没有 SHA256SUMS.txt，跳过指纹核对）"
fi

echo "== 解包 =="
# ⚠ 解到 `$DEST/src/deployfix` 而**不是** `$DEST/deployfix` —— 这是**几何保真**，不是随手放的。
#
# 参考实现里有一批判据（`http` 域的产物候选、`session` 域读源码量常量）按"从包位置往上数"
# 推导路径：老布局里 `<repo>/src/deployfix/__init__.py` 的 `parents[1]` 就是"仓库根"。
# 放成 `$DEST/src/deployfix` ⇒ 它的 `parents[1]` 天然等于 `$DEST`，于是"`parents[1]/dist`"
# 这类推导在新布局下仍然指向**模块根**（产物本来就落那儿），不必去改参考实现本身。
tar -xzf "$TAR" -C "$DEST" --transform 's,^deployfix,src/deployfix,'

REF="$DEST/src/deployfix"
if [ ! -f "$REF/__init__.py" ]; then
  echo "解包结果不对：$REF/__init__.py 不在" >&2
  exit 1
fi

echo
echo "已解包到：$REF（几何保真：parents[1] == $DEST）"
echo "文件数：$(find "$REF" -type f | wc -l)"

# 让"仓库里的脚本"自动找到它。
#
# ⚠ 这里**故意不建仓库内的 `python-reference/current` 链接**：解包目在 `/tmp`（仓库外），
#   而这条链接会被 rsync 同步进 WSL 沙盒 —— 临时目录一被清掉，沙盒里就变成悬空链接，
#   连锁反应是 regen / 跨实现判据全部 `ModuleNotFoundError`（迁移时实测踩到）。
#   改为：**主路径 = venv 的 editable `.pth`**（下一条），另一条路是 `DEPLOYFIX_REF`。
#   两者都不涉及仓库内文件，因此同步/清理都不会把它弄坏。
#
# 为什么非改 `.pth` 不可：旧的 editable `.pth` 指向仓库根 `src/`，而 `src/` 现在装的是
# **Go 源码**（里面没有 `deployfix/`）⇒ `import deployfix` 会命中一个**空命名空间包**，
# 表现为 `ModuleNotFoundError`，甚至更难的"导入成功但 `__file__` 是 None"。
#
# ⚠ **写进去的是"包含 deployfix/ 的那一层"（= `$DEST/src`），不是包目录本身**。
#   写包目录会让 `import deployfix` 去找 `<pkg>/deployfix/`，于是又命中一个空命名空间包
#   （迁移时实测踩到第二次：`.pth` 内容对了才不报错）。
for SP in "$REPO_ROOT"/.venv/lib/python*/site-packages; do
  [ -d "$SP" ] || continue
  for PTH in "$SP"/_editable_impl_deployfix.pth "$SP"/__editable__.deployfix*.pth; do
    [ -f "$PTH" ] || continue
    [ -f "$PTH.bak-prearchive" ] || cp -f "$PTH" "$PTH.bak-prearchive" 2>/dev/null || true
    printf '%s' "$DEST/src" > "$PTH"
    echo "已把 $PTH 指向 $DEST/src（含 deployfix/ 的那一层）"
  done
done
echo "（沙盒里的 venv 同样要指一次：在沙盒根跑一次本脚本，或用 DEPLOYFIX_REF 显式指定）"

echo
echo "用法（按需）："
echo "  export DEPLOYFIX_REF=$DEST/src"
echo "  export PYTHONPATH=$REPO_ROOT/python-reference   # 让 regen.py 能 import 到 _ref"
echo "  python3 testdata/golden/<域>/regen.py --check --out-dir testdata/golden/<域>"
echo "  python3 _scratch/round_src/make_snapshots.py    # 有意变更后重算指纹"
