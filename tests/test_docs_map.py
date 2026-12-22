"""文档地图与页眉守卫（v0.56.45）。

守住两件事，让"文档烂掉"变成**测试失败**而不是"下一轮才发现"：

1. `docs/README.md` 是文档地图 —— **每份 `docs/*.md` 都必须在里面登记**
   （新增文档忘了登记 → fail，避免出现"没人知道有这份文档"）；
2. 每份 `docs/*.md` 标题下都要有统一的「状态：」页眉行 —— 读者一眼能看出
   **这份文档最近一次核对到哪个版本、首次落地是哪个版本**。
"""
from __future__ import annotations

import pathlib
import re

DOCS = pathlib.Path(__file__).resolve().parents[1] / "docs"
MAP = DOCS / "README.md"


ARCHIVE = DOCS / "archive"


def _doc_files() -> list[pathlib.Path]:
    """所有**活**文档（2026-09-29 起递归子目录，但**排除 `archive/`**）。

    归档件是历史留档：不要求登记进地图、也不要求「状态：」页眉
    （它们的头注格式是另一套：归档时间 / 来源 / 原因 / 现行文档）。
    """
    return sorted(p for p in DOCS.rglob("*.md")
                  if p.name != MAP.name and ARCHIVE not in p.parents)


def test_every_doc_is_registered_in_the_map():
    """地图必须覆盖每一份文档（这是"找不到文档"的唯一防线）。"""
    text = MAP.read_text(encoding="utf-8")
    missing = [p.relative_to(DOCS).as_posix() for p in _doc_files()
               if p.relative_to(DOCS).as_posix() not in text]
    assert not missing, ("这些文档没在 docs/README.md 里登记（登记要写**相对路径**，"
                         f"如 `use/setup.md`）：{missing}")


def test_map_does_not_advertise_dead_docs():
    """地图里写的 `xxx.md` 必须真的存在（删了文档却留在地图上同样误导人）。"""
    text = MAP.read_text(encoding="utf-8")
    # 2026-09-29 起地图里的登记写成相对路径（`use/setup.md`）⇒ 死链判据要能解析子目录
    linked = {m.group(1) for m in re.finditer(r"\(([A-Za-z0-9_\-/]+\.md)\)", text)}
    dead = sorted(name for name in linked if not (DOCS / name).is_file())
    assert not dead, f"docs/README.md 里指向了不存在的文档：{dead}"


def test_every_doc_has_a_status_header():
    """每份文档都要有统一的状态页眉。

    两种合法写法（都与 git 事实对得上，**不许美化**）：
    - `> 状态：**内容核对到 vX.Y.Z**（首次落地 …）` —— 内容最近一次被逐条核对的版本；
    - `> 状态：**首次落地后未再核对**（首次落地 …）` —— 从没再核过（如实标注）。
    """
    bad: list[str] = []
    ok_re = re.compile(r"^> 状态：\*\*(?:内容核对到 v\d+\.\d+\.\d+|首次落地后未再核对)\*\*",
                       re.MULTILINE)
    for path in _doc_files():
        head = "\n".join(path.read_text(encoding="utf-8").splitlines()[:12])
        if not ok_re.search(head):
            bad.append(path.name)
    assert not bad, (
        f"这些文档缺统一的状态页眉（格式：> 状态：**内容核对到 vX.Y.Z**（首次落地 vA.B.C））：{bad}")


def test_map_lists_the_current_version_group():
    """地图自身也要有状态页眉，且解释"首次落地 / 内容核对到"这两个字段的意思。"""
    text = MAP.read_text(encoding="utf-8")
    assert re.search(r"^> 状态：\*\*内容核对到 v\d+\.\d+\.\d+\*\*", text, re.MULTILINE)
    assert "首次落地" in text, "地图要解释页眉里『首次落地 vX.Y.Z』是什么意思"
    assert "内容核对到" in text, "地图要解释页眉里『内容核对到 vX.Y.Z』是什么意思"
