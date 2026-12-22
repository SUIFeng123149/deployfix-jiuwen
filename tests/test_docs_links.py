"""相对链接守卫（v0.56.45）：文档里的 `[文字](相对路径)` 必须指向真实存在的文件。

死链是"文档烂掉"最直观的一种，而且**只有点开的人才会发现**。这条测试把它变成红灯：
`docs/use/ui-theme.md` 里那个指向 `web.md`（不存在）的链接就是这么被找出来的。
"""
from __future__ import annotations

import pathlib
import re

REPO = pathlib.Path(__file__).resolve().parents[1]
SKIP_SCHEMES = ("http://", "https://", "mailto:", "tel:", "#")


def _targets(path: pathlib.Path) -> list[str]:
    text = path.read_text(encoding="utf-8", errors="replace")
    out: list[str] = []
    for m in re.finditer(r"\[[^\]]*\]\(([^)\s]+)\)", text):
        target = m.group(1)
        if target.startswith(SKIP_SCHEMES) or target.startswith("<"):
            continue
        out.append(target.split("#", 1)[0])
    return [t for t in out if t]


def _markdown_files() -> list[pathlib.Path]:
    files = [REPO / "README.md", REPO / "AGENTS.local.md"]
    # 2026-09-29 起 `docs/` 按角色分了子目录 ⇒ 递归；但**排除 `archive/`**：
    # 归档件里写的是**当时**的路径（分类前），按规矩不随分类改写（见 `docs/README.md` §5）。
    archive = REPO / "docs" / "archive"
    files += sorted(p for p in (REPO / "docs").rglob("*.md") if archive not in p.parents)
    return [p for p in files if p.is_file()]


def test_relative_links_resolve():
    dead: list[str] = []
    for path in _markdown_files():
        for target in _targets(path):
            resolved = (path.parent / target).resolve()
            if not resolved.exists():
                dead.append(f"{path.relative_to(REPO)} → {target}")
    assert not dead, "文档里的相对链接指向了不存在的文件：\n  " + "\n  ".join(dead)


def test_docs_have_no_links_to_removed_root_files():
    """曾经存在、现已不存在的根文件（早期设计稿）不该再被指向。"""
    gone = ("deployfix-v1-design.md", "web.md")
    hits: list[str] = []
    for path in _markdown_files():
        text = path.read_text(encoding="utf-8", errors="replace")
        hits.extend(f"{path.relative_to(REPO)} → {name}" for name in gone
                    # `web.md` 只当**链接目标**算问题；正文里提到别的 web.md 字样不算
                    if re.search(rf"\]\([^)]*{re.escape(name)}\)", text))
    assert not hits, f"指向已删除文档的链接：{hits}"
