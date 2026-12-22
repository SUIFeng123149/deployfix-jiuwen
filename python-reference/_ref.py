"""金标**参考实现**的解析：Python 已归档出 `src/`，这里给出「按需解包」的落点。

## 为什么有这一层

2026-10-07 起 Go 是**唯一实现**，Python 参考实现归档成
`python-reference/deployfix-python-reference-src.tar.gz`（见 `python-reference/README.md`）。

**日常开发完全不需要它。** 冻结快照由 Go 侧守卫钉住
（`internal/golden/snapshot_test.go` 的 `TestGoldenSnapshots`），
刷新入口是 `python3 _scratch/round_src/make_snapshots.py` —— **都不碰 Python**。

本模块只服务一种场景：**要重建某个域的金标**（该域行为要有意变更，或要追查当年语义），
那时才解包参考实现、跑一次 `regen.py`。

## 用法

```bash
bash python-reference/extract.sh /tmp/pyref          # 解一次（会顺手修 venv 的 .pth）
export PYTHONPATH=<repo>/python-reference            # 让 regen.py 能 import 到本模块
export DEPLOYFIX_REF=/tmp/pyref                      # 或依赖 /tmp/deployfix-pyref-current
python3 testdata/golden/<域>/regen.py --out-dir testdata/golden/<域>
python3 _scratch/round_src/make_snapshots.py         # 重算指纹（**把 diff 写进提交**）
```
"""
from __future__ import annotations

import os
import sys
from pathlib import Path

# 约定落点：`extract.sh` 解包后建的那条链接
CONVENTIONAL = Path("/tmp/deployfix-pyref-current/deployfix")


def ref_pkg_dir() -> Path:
    """返回**能 import deployfix 的那个目录**（即包含 `deployfix/` 包的那一层）。

    两种指向都认：
      · `<dir>`             —— 包含 `deployfix/` 包的那一层（推荐）
      · `<dir>/deployfix`   —— 直接指到包目录本身（`extract.sh` 打印的就是这个）

    找不到就抛 `RuntimeError`，消息里带可复制的解包命令 —— **绝不静默降级**。
    """
    env = os.environ.get("DEPLOYFIX_REF", "").strip()
    if env:
        p = _normalize(Path(env))
        if p is not None:
            return p
        raise RuntimeError(
            f"DEPLOYFIX_REF={env} 里找不到 deployfix 包\n"
            "（指到**包含 deployfix/ 的那一层**，或直接指到 deployfix/ 包目录）"
        )

    # 也认"直接指到包目录本身"的环境变量形态
    if (CONVENTIONAL / "__init__.py").is_file():
        return CONVENTIONAL.parent

    # 仓库里还可能存在的解包副本（用户自己放的）
    here = Path(__file__).resolve().parent  # <repo>/src/testdata/golden
    for cand in (
        here.parents[2] / "python-reference" / "src",
        here.parents[2] / "extracted-python-reference" / "deployfix",
        Path("/tmp/pyref-verify/deployfix"),
    ):
        p = _normalize(cand)
        if p is not None:
            return p

    raise RuntimeError(
        "找不到 Python 参考实现 —— 它已归档（Go 是唯一实现，见 python-reference/README.md）。\n"
        "需要重建/核对金标时才解包一次：\n"
        "    bash python-reference/extract.sh /tmp/pyref\n"
        "    export DEPLOYFIX_REF=/tmp/pyref/deployfix\n"
        "（DEPLOYFIX_REF 指到包含 deployfix/ 的那一层，或直接指到 deployfix/ 包目录）\n"
    )


def _normalize(p: Path) -> Path | None:
    """认两种指向，统一成"包含 deployfix/ 的那一层"；都不成立返回 None。"""
    if (p / "deployfix" / "__init__.py").is_file():
        return p
    if p.name == "deployfix" and (p / "__init__.py").is_file():
        return p.parent
    return None


def ensure_on_path() -> Path:
    """把**包目录本身**放进 `sys.path`（这样 `import deployfix` 能命中）。

    ⚠ 注意与 `ref_pkg_dir()` 的区别：那个返回的是**包含 deployfix/ 的那一层**
    （用来做路径计算），而 `sys.path` 里要放的是 **`deployfix/` 本身**
    —— 放错一层就会得到 `ModuleNotFoundError: No module named 'deployfix'`
    （迁移时实测踩到过）。
    """
    parent = ref_pkg_dir()
    pkg = parent / "deployfix"
    if not (pkg / "__init__.py").is_file():
        raise RuntimeError(f"{parent} 下面没有 deployfix 包")
    s = str(pkg)
    if s not in sys.path:
        sys.path.insert(0, s)
    return pkg


def ref_package_dir() -> Path:
    """**参考实现的 `deployfix/` 包目录**（给"从源码上量常量"的判据用）。

    为什么需要它：少数金标域（`session`）不只跑参考实现，还直接从**源码文本**上量
    常量（例："`s{uuid.uuid4().hex[:10]}` 这句话还在不在 `cli/main.py` 里"）。
    归档之后源码不在仓库里了，这类判据必须改从**解包出来的参考实现**读 —— 本函数就是那个落点。

    用法（配合已 import 的 `ensure_on_path()`）：

        ensure_on_path()
        from _ref import ref_package_dir
        src = (ref_package_dir() / "cli" / "main.py").read_text(encoding="utf-8")
    """
    pkg = ref_pkg_dir() / "deployfix"
    if not (pkg / "__init__.py").is_file():
        raise RuntimeError(f"{pkg} 不是 deployfix 包（参考实现没解包好？）")
    return pkg
