"""UI 主题化守卫（v0.40.0）：浅/深两套主题必须"齐、干净、够清楚、能切"。

**为什么值得一份测试**：主题最容易出的三种事故都不报错、只是"看着不对"：
① 有人图省事在组件里直接写颜色 → 浅色模式下变成一片糊（而 CI 不会响）；
② 两套主题的 token 名漂移（深色有 `--danger-line`、浅色没有）→ 某个组件在浅色下失去描边；
③ 对比度不达标 → 字看不清（这是算出来的事，不该靠眼睛）。
所以这里把三条都钉住，外加"切换机制真的接着"。
"""

from __future__ import annotations

import re
from pathlib import Path

import pytest

# v0.56.56 换锚（`DECISIONS` D66）：主题的判据以**产品界面源**（Go 那份）为准。
UI = Path(__file__).resolve().parents[1] / "src" / "internal" / "webstatic" / "static" / "index.html"

# 主题块之外允许出现的"颜色词"：transparent/currentColor 不是配色决策
ALLOWED_WORDS = {"transparent", "currentcolor", "inherit"}
# 注意：`white` 后面必须不是 `-`（否则会误伤 `white-space` 这个属性名）
COLOR_RE = re.compile(r"#[0-9a-fA-F]{3,8}\b|rgba?\([^)]*\)|\b(?:white|black)(?![\w-])")

REQUIRED_TOKENS = [
    "--bg", "--bg-soft", "--panel", "--panel-2", "--inset", "--overlay", "--glass",
    "--border", "--border-soft", "--border-strong",
    "--text", "--dim", "--faint", "--on-accent",
    "--accent", "--accent-2", "--accent-fill", "--accent-2-fill", "--accent-hover",
    "--accent-soft", "--accent-line", "--accent-text",
    "--ok", "--ok-soft", "--ok-line",
    "--warn", "--warn-soft", "--warn-line",
    "--err", "--err-soft", "--err-line",
    "--danger", "--danger-soft", "--danger-line", "--danger-text",
]

# 必须达标的配对（前景, 背景, 最低比值, 说明）—— 与 _scratch/theme_schemes.py 同一套口径
CONTRAST_PAIRS = [
    ("--text", "--bg", 4.5, "正文/背景"),
    ("--text", "--panel", 4.5, "正文/面板"),
    ("--dim", "--panel", 4.5, "次要文字/面板"),
    ("--faint", "--panel", 3.0, "弱化文字/面板"),
    ("--accent", "--panel", 3.0, "主色文字/面板"),
    ("--on-accent", "--accent-fill", 4.5, "按钮文字/按钮底"),
    ("--accent-text", "--accent-soft", 4.5, "chip 文字/chip 底"),
    ("--danger-text", "--danger-soft", 4.5, "危险文字/危险底"),
    ("--text", "--inset", 4.5, "正文/代码块底"),
    ("--ok", "--panel", 3.0, "成功色/面板"),
    ("--warn", "--panel", 3.0, "警告色/面板"),
    ("--err", "--panel", 3.0, "错误色/面板"),
]


def _ui() -> str:
    return UI.read_text(encoding="utf-8")


def _css() -> str:
    text = _ui()
    return text[text.index("<style>"):text.index("</style>")]


def _theme_blocks() -> dict[str, dict[str, str]]:
    """解析出 `{主题名: {token: 值}}`（深色来自 `:root`，浅色来自 `:root[data-theme="light"]`）。"""
    css = _css()
    blocks: dict[str, dict[str, str]] = {}
    for marker, name in ((":root {", "dark"), (':root[data-theme="light"] {', "light")):
        index = css.index(marker)
        end = css.index("\n  }\n", index)
        body = css[index:end]
        blocks[name] = {m.group(1): m.group(2).strip()
                        for m in re.finditer(r"(--[a-z0-9-]+)\s*:\s*([^;]+);", body)}
    return blocks


def strip_theme_blocks(css: str) -> str:
    out = css
    for marker in (":root {", ':root[data-theme="light"] {'):
        index = out.index(marker)
        end = out.index("\n  }\n", index) + len("\n  }\n")
        out = out[:index] + out[end:]
    return out


# ── ① 干净：组件里不许再写颜色 ─────────────────────────────────────────────

def test_no_hardcoded_colors_outside_theme_blocks():
    """**最要紧的一条**：组件样式里出现颜色字面量，就等于"这套主题在另一模式下必糊"。

    所有配色决策都必须落在两套主题块的 token 上（`transparent` 这类除外）。
    """
    leftovers: list[str] = []
    for line in strip_theme_blocks(_css()).splitlines():
        for found in COLOR_RE.findall(line):
            if found.lower() in ALLOWED_WORDS:
                continue
            leftovers.append(f"{found} @ {line.strip()[:90]}")
    assert not leftovers, "组件里还有写死的颜色（浅/深切换时会出错）：\n" + "\n".join(leftovers[:10])


# ── ② 齐：两套主题的 token 集合必须一致且完整 ──────────────────────────────

def test_both_themes_define_the_same_tokens():
    blocks = _theme_blocks()
    assert set(blocks) == {"dark", "light"}
    dark, light = set(blocks["dark"]), set(blocks["light"])
    assert dark == light, f"两套主题 token 不一致：深色独有 {dark - light}；浅色独有 {light - dark}"
    missing = [name for name in REQUIRED_TOKENS if name not in dark]
    assert not missing, f"缺 token：{missing}"


def test_theme_css_wiring_is_present():
    """切换机制必须"接着"：首屏引导（防闪）、按钮、切换函数、跟随系统。"""
    text = _ui()
    head = text[:text.index("<style>")]
    assert 'setAttribute(\'data-theme\'' in head, "首屏引导脚本缺失（会闪一下白/黑）"
    assert head.index("data-theme") < head.index("<title>"), "引导脚本必须在渲染前执行"
    assert 'id="themeBtn"' in text and "toggleTheme()" in text, "切换按钮没接上"
    assert "function applyTheme(" in text and "localStorage.setItem('deployfix-theme'" in text, \
        "记忆用户选择（localStorage）没接上"
    assert "prefers-color-scheme: light" in text, "跟随系统没接上"


# ── ③ 够清楚：对比度逐对真算 ───────────────────────────────────────────────

def _srgb(channel: float) -> float:
    return channel / 12.92 if channel <= 0.04045 else ((channel + 0.055) / 1.055) ** 2.4


def _luminance(color: str) -> float:
    value = color.lstrip("#")
    if len(value) == 3:
        value = "".join(c * 2 for c in value)
    r, g, b = (int(value[i:i + 2], 16) / 255 for i in (0, 2, 4))
    return 0.2126 * _srgb(r) + 0.7152 * _srgb(g) + 0.0722 * _srgb(b)


def contrast(fg: str, bg: str) -> float:
    a, b = _luminance(fg), _luminance(bg)
    high, low = max(a, b), min(a, b)
    return (high + 0.05) / (low + 0.05)


@pytest.mark.parametrize("mode", ["dark", "light"])
def test_contrast_pairs_meet_wcag(mode: str):
    tokens = _theme_blocks()[mode]
    failures: list[str] = []
    for fg, bg, need, label in CONTRAST_PAIRS:
        pair = f"{label}（{fg} on {bg}）"
        if fg not in tokens or bg not in tokens:
            failures.append(f"{pair}：token 缺失")
            continue
        if not tokens[fg].startswith("#") or not tokens[bg].startswith("#"):
            failures.append(f"{pair}：不是纯色（算不了对比度）")
            continue
        ratio = contrast(tokens[fg], tokens[bg])
        if ratio < need:
            failures.append(f"{pair} = {ratio:.2f} < {need}")
    assert not failures, f"{mode} 主题对比度不达标：\n" + "\n".join(failures)


def test_theme_is_dark_by_default_and_light_override_is_complete():
    """`:root` 给深色（无 JS 也能看），浅色整体覆盖 —— 不能只覆盖一半。"""
    blocks = _theme_blocks()
    assert set(REQUIRED_TOKENS) <= set(blocks["dark"])
    assert set(REQUIRED_TOKENS) <= set(blocks["light"])
    assert blocks["dark"]["--bg"] != blocks["light"]["--bg"], "两套主题的背景色不该一样"


# ── ④ 算的是"CSS 实际用了哪对"，不是"我们以为用了哪对"（v0.41.0） ──────────

def _rules_with_text_and_background() -> list[tuple[str, str, str, str]]:
    """扫出所有"同一条规则里既有文字色又有底色"的规则 → (选择器, 文字 token, 底色, 声明)。"""
    css = strip_theme_blocks(_css())
    found: list[tuple[str, str, str, str]] = []
    for m in re.finditer(r"([^{}]+)\{([^{}]*)\}", css):
        selector = " ".join(m.group(1).split())
        if not selector or selector.startswith("@"):
            continue
        decls = m.group(2)
        fg = re.search(r"(?<!-)color:\s*var\((--[\w-]+)\)", decls)
        bg = re.search(r"background(?:-color)?:\s*var\((--[\w-]+)\)", decls)
        grad = re.search(r"background:\s*linear-gradient\(([^;]*)\)", decls)
        if fg and bg:
            found.append((selector, fg.group(1), bg.group(1), decls))
        elif fg and grad:
            found.extend((selector, fg.group(1), token, decls)
                         for token in re.findall(r"var\((--[\w-]+)\)", grad.group(1)))
    return found


@pytest.mark.parametrize("mode", ["dark", "light"])
def test_actual_text_on_background_combinations_are_readable(mode: str):
    """v0.40.0 漏掉的那一类：token 配对算过了，但**按钮实际用的是另一个 token**。

    实测：`button.primary` 写的是 `background: var(--accent)`，深色主题下白字压在
    `--accent`(#7c7cf5) 上只有 **3.47:1**（AA 正文要 4.5）；而 `--accent-fill`（#4b3fd6，
    7.04:1）虽然定义了却**一次都没被引用**。眼睛看不出来，算一下就知道。
    所以这条不再逐对声明，而是**从 CSS 里扫出真实用到的组合**逐条算。
    """
    tokens = _theme_blocks()[mode]
    failures: list[str] = []
    checked = 0
    for selector, fg_token, bg_token, _decls in _rules_with_text_and_background():
        if fg_token not in tokens or bg_token not in tokens:
            failures.append(f"{selector}：token 缺失（{fg_token} / {bg_token}）")
            continue
        fg, bg = tokens[fg_token], tokens[bg_token]
        if not fg.startswith("#") or not bg.startswith("#"):
            continue
        checked += 1
        ratio = contrast(fg, bg)
        if ratio < 4.5:
            failures.append(f"{selector}：{fg_token}({fg}) on {bg_token}({bg}) = {ratio:.2f}:1 < 4.5")
    assert checked >= 15, f"扫描到的规则太少（{checked}），CSS 结构变了？"
    assert not failures, f"{mode} 主题下这些真实组合不达标：\n" + "\n".join(failures)


def test_primary_button_uses_the_aa_fill_token():
    """主按钮/发送按钮必须用"给白字专用"的 fill token（`--accent` 是给文字/图标的亮色）。"""
    css = _css()
    primary = re.search(r"button\.primary\s*\{([^}]*)\}", css).group(1)
    assert "var(--accent-fill)" in primary, "主按钮底又回到 --accent 了（深色下白字只有 3.47:1）"
    send = re.search(r"#send\s*\{([^}]*)\}", css).group(1)
    # v0.56.179（黑白纯色重设计，DESIGN.md §1 第 2 条）：发送按钮不再是渐变 ——
    # **渐变本身就是被删掉的那类装饰**。判据从"两端都是 fill"改成"底必须是 fill 色、
    # 字必须是 on-accent"，对比度仍然由 CONTRAST_PAIRS 的 (--on-accent, --accent-fill) 那一对算。
    assert "var(--accent-fill)" in send, "发送按钮底必须是 fill token（--accent 是给文字/图标的）"
    assert "var(--on-accent)" in send, "发送按钮文字必须用 --on-accent（否则不随主题反色）"
