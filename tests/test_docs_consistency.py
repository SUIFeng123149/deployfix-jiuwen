"""文档一致性守卫：把「文档漂移」变成红灯，而不是下一轮才发现。

## 为什么要有这一份

`tests/test_docs_map.py` 只保证**每份文档都被登记、都有页眉**，`test_docs_links.py` 只保证
**相对链接不指向不存在的文件**。两者都管不到下面这三类漂移 —— 而它们才是"文档烂掉"的真实形状：

1. **死指针**：正文写 `src/internal/foo`、`src/cmd/bar`、`tests/test_baz.py`，
   而那些东西早就改名 / 归档 / 删掉了。读者照着去找，找不到，也不知道该信哪一句。
2. **Python 时代的命令**：`python -m deployfix.packaging build`、`uv run pytest` 这类
   在 `D72`（Go 模块根搬进 `src/`）之后就**敲不动**的命令，仍以"现行配方"的口吻写在正文里。
3. **硬编码计数**：`76 个金标域` / `66 个验收程序` / `14 个内置工具` —— 这些数每加一个域、
   一个程序、一个工具就会过期，而**没有任何东西会响**。

## 判据对象

**活文档** = `docs/**/*.md`（递归，**排除 `archive/`**）+ 仓库根 `README.md`。

`archive/` 是历史留档（见 `docs/README.md` §5）：里面的路径与命令是**当时**的写法，
按规矩不随分类改写 —— 所以本文件**不看** `archive/`。

## 两类"不算漂移"的写法

- **账本**（`dev/roadmap.md` 版本账 / `dev/go-lessons.md` 教训账）：按设计**不改历史行**
  （两份文档自己的维护段都写了），所以**整份跳过**前两项检查；计数与页眉照查。
- **行内已标明是历史**：命中 `HISTORICAL_MARKERS` 之一的行（连同前后各一行 —— 中文长句会折行）
  视为已标明，不算漂移。`src/internal/xxx` 这类**占位名**也不算。

## 有意保留的例外

真需要保留的写进 `PY_ERA_ALLOWED` 并**带理由**；表里的条目如果已经找不到对应文字，
`test_allowlists_are_not_stale` 会红 —— 例外表不许变成过期账。
"""
from __future__ import annotations

import pathlib
import re

REPO = pathlib.Path(__file__).resolve().parents[1]
DOCS = REPO / "docs"
ARCHIVE = DOCS / "archive"

# 账本类文档：按设计不改历史行 ⇒ 跳过「死指针」与「Python 命令」两项（计数与页眉照查）。
LEDGERS = {"docs/dev/roadmap.md", "docs/dev/go-lessons.md"}

# **历史段落**：文件 → 标题前缀。命中之后（含该标题行）整段按历史处理，不再查死指针 / Python 命令。
# 为什么需要它：`go-architecture.md` 的 §10.1 / §10.5 / §11 / §12 是**迁移期的逐块落地记录**
# （"当时这一块是怎么迁的"），里面提到已退役的 `tests/test_go_golden.py` 是**当时的事实**，
# 改了反而丢掉"当年为什么这么写"；而 §0–§10.4 是现行架构与开工前硬检查清单，必须继续查。
HISTORICAL_SECTIONS: dict[str, tuple[str, ...]] = {
    "docs/dev/go-architecture.md": ("### 10.1", "### 10.5", "### 11.", "### 12."),
}

# 「这一行是在讲历史」的标记词：命中任一即视为**已标明**，不算漂移。
HISTORICAL_MARKERS = (
    "归档", "历史", "退役", "旧写法", "当年", "Python 时代", "python 时代", "参考实现",
    "不再", "已删", "删除", "迁移期", "迁移当时", "换算", "对位", "python-era", "archive",
    "已不存在", "死链", "已归档", "原写", "此前", "改前", "老路径", "旧的", "尚未", "未迁",
    "当时", "对标", "原 `",
)

# 占位名（教程里的假路径），不是真指针。
PLACEHOLDERS = {"xxx", "yyy", "foo", "bar", "a", "b", "x", "y"}
PLACEHOLDER_TESTS = {"test_xxx.py", "test_yyy.py"}

# Python 时代才成立、现在敲不动的命令形状。
PY_ERA_COMMANDS = (
    r"python\s+-m\s+deployfix\.",
    r"uv\s+run\s+pytest",
    r"uv\s+run\s+python\s+-m\s+deployfix",
    r"uv\s+run\s+ruff",
)

# 例外：(文档相对路径, 必须能在文中找到的标记, 理由)
PY_ERA_ALLOWED: list[tuple[str, str, str]] = [
    ("docs/dev/onboarding.md", "python-reference/extract.sh",
     "§8.1 讲的是**归档侧**怎么把参考实现拿回来跑遗留套件，不是现行闸门"),
]


def _live_docs() -> list[pathlib.Path]:
    """活文档：docs/**/*.md（排除 archive/）+ 仓库根 README.md。"""
    out = [p for p in DOCS.rglob("*.md") if ARCHIVE not in p.parents]
    out.append(REPO / "README.md")
    return sorted(out)


def _rel(path: pathlib.Path) -> str:
    """仓库根 README 用 `README.md`；docs/ 下的用 `docs/<相对路径>`（与例外表写法一致）。"""
    if path == REPO / "README.md":
        return "README.md"
    return "docs/" + path.relative_to(DOCS).as_posix()


def _lines(path: pathlib.Path) -> list[str]:
    return path.read_text(encoding="utf-8", errors="replace").splitlines()


def _fence_context(lines: list[str], idx: int) -> list[str]:
    """若第 idx 行在围栏代码块里，返回**块前一段**与**块后一段**（各到空行为止）；否则返回空。

    为什么需要它：文档里常见的写法是

        # Python 参考实现（已归档，仅作对照；跑之前先解包）
        bash python-reference/extract.sh
        python -m deployfix.release publish ...

    或

        python -m deployfix.client_installer install ...
        （代码块结束）
        > **（v0.56.85 复核）上面这组命令已是历史口径** ...

    —— 标记词离命令行隔着两三行，逐行 ±1 的窗口抓不到，于是把整个代码块连同它的
    上下文段落当成一个单元来判断。
    """
    fences = [i for i, line in enumerate(lines) if line.lstrip().startswith("```")]
    if not fences:
        return []
    start = None
    for i, pos in enumerate(fences):
        if i % 2 == 0 and pos <= idx:
            start = pos
        elif i % 2 == 1 and start is not None and start <= idx <= pos:
            # idx 在 [start, pos] 这个围栏块内：整块 + 前后段落（跳过空行）都算上下文
            block = lines[start: pos + 1]
            before: list[str] = []
            j = start - 1
            while j >= 0 and not lines[j].strip():
                j -= 1
            while j >= 0 and lines[j].strip():
                before.append(lines[j])
                j -= 1
            after: list[str] = []
            j = pos + 1
            while j < len(lines) and not lines[j].strip():
                j += 1
            while j < len(lines) and lines[j].strip():
                after.append(lines[j])
                j += 1
            return block + before + after
    return []


def _is_historical(lines: list[str], idx: int) -> bool:
    """第 idx 行连同前后各一行、以及所在代码块的上下文段落里，有没有"这是历史"的标记。"""
    window = lines[max(0, idx - 1): idx + 2] + _fence_context(lines, idx)
    return any(marker in line for line in window for marker in HISTORICAL_MARKERS)


def _in_historical_section(rel: str, lines: list[str], idx: int) -> bool:
    """第 idx 行是否落在 `HISTORICAL_SECTIONS` 声明的历史段落里（按标题前缀判定）。"""
    prefixes = HISTORICAL_SECTIONS.get(rel)
    if not prefixes:
        return False
    for line in reversed(lines[: idx + 1]):
        if line.startswith("#"):
            return line.startswith(prefixes)
    return False


def _skip(rel: str, lines: list[str], idx: int) -> bool:
    """这一行要不要跳过（账本整份跳过；历史段落与行内历史标记逐行跳过）。"""
    return rel in LEDGERS or _in_historical_section(rel, lines, idx) or _is_historical(lines, idx)


# ── ① 死指针 ────────────────────────────────────────────────────────────────

def _dead_pointers_in(rel: str, lines: list[str], idx: int, line: str) -> list[str]:
    """这一行里指向不存在代码的指针（空列表 = 没问题）。"""
    if _skip(rel, lines, idx):
        return []
    out: list[str] = []
    out.extend(
        f"{rel}:{idx + 1} → {m.group(0)}"
        for m in re.finditer(r"src/internal/([a-z][a-z0-9_]*)", line)
        if m.group(1) not in PLACEHOLDERS
        and not (REPO / "src" / "internal" / m.group(1)).is_dir()
    )
    out.extend(
        f"{rel}:{idx + 1} → {m.group(0)}"
        for m in re.finditer(r"src/cmd/([a-z][a-z0-9\-]*)", line)
        if not (REPO / "src" / "cmd" / m.group(1)).is_dir()
    )
    out.extend(
        f"{rel}:{idx + 1} → {m.group(0)}"
        for m in re.finditer(r"tests/(test_[a-z0-9_]+\.py)", line)
        if m.group(1) not in PLACEHOLDER_TESTS
        and not (REPO / "tests" / m.group(1)).is_file()
    )
    return out


def test_no_dead_code_pointers():
    """正文里的 `src/internal/<包>` / `src/cmd/<入口>` / `tests/<文件>.py` 必须真的存在。"""
    dead: list[str] = []
    for path in _live_docs():
        rel = _rel(path)
        if rel in LEDGERS:
            continue
        lines = _lines(path)
        for idx, line in enumerate(lines):
            dead.extend(_dead_pointers_in(rel, lines, idx, line))
    assert not dead, (
        "文档里有指向不存在代码的指针（改名/归档/删除后没同步）；"
        "若是历史叙述，请在行内标明（如「已删除」「归档」「当时」）：\n  " + "\n  ".join(dead))


# ── ② Python 时代的命令 ─────────────────────────────────────────────────────

def test_no_python_era_commands_in_live_docs():
    """现行文档里不许把 Python 时代的命令当**现行配方**写（要么删、要么标明是历史）。"""
    allowed = {rel: marker for rel, marker, _reason in PY_ERA_ALLOWED}
    bad: list[str] = []
    for path in _live_docs():
        rel = _rel(path)
        if rel in LEDGERS:
            continue
        if rel in allowed and allowed[rel] in path.read_text(encoding="utf-8", errors="replace"):
            continue
        lines = _lines(path)
        for idx, line in enumerate(lines):
            if _skip(rel, lines, idx):
                continue
            if any(re.search(pattern, line) for pattern in PY_ERA_COMMANDS):
                bad.append(f"{rel}:{idx + 1} → {line.strip()[:100]}")
    assert not bad, (
        "这些行把 Python 时代的命令当现行配方写（`D72` 之后敲不动）；"
        "要么改成 Go 命令，要么在行内标明是历史：\n  " + "\n  ".join(bad))


# ── ③ 硬编码计数 ───────────────────────────────────────────────────────────

def _golden_domains() -> int:
    """金标域 = `src/testdata/golden/<域>/snapshot.json` 的个数（`__pycache__` 不算）。"""
    root = REPO / "src" / "testdata" / "golden"
    return sum(1 for d in root.iterdir() if d.is_dir() and (d / "snapshot.json").is_file())


def _acceptance_programs() -> int:
    """验收程序 = `src/acceptance/**` 里含 .go 文件的包目录数（= `go list ./acceptance/...`）。"""
    root = REPO / "src" / "acceptance"
    return sum(1 for d in root.rglob("*") if d.is_dir() and any(d.glob("*.go")))


def _builtin_tools() -> int:
    """内置工具数 = `src/internal/tools/defaults.go` 里 `Name: "..."` 的个数。"""
    text = (REPO / "src" / "internal" / "tools" / "defaults.go").read_text(encoding="utf-8")
    return len(re.findall(r'Name:\s*"([a-z_]+)"', text))


# (正则, 现算函数, 说明)。只收**单一语义**的写法，避免误伤「一轮 7 个工具调用」这类叙述。
COUNT_RULES = [
    (r"(\d+)\s*个金标域", _golden_domains, "金标域"),
    (r"(\d+)\s*个验收程序", _acceptance_programs, "验收程序"),
    (r"(\d+)\s*个内置工具", _builtin_tools, "内置工具"),
]


def _count_mismatches_in(rel: str, lines: list[str], idx: int, line: str) -> list[str]:
    """这一行里与实测不符的计数（空列表 = 没问题）。"""
    if _skip(rel, lines, idx):
        return []
    out: list[str] = []
    for pattern, fn, label in COUNT_RULES:
        want = fn()
        out.extend(
            f"{rel}:{idx + 1} 写 {m.group(1)}，实测 {want}（{label}）"
            for m in re.finditer(pattern, line)
            if int(m.group(1)) != want
        )
    return out


def test_hardcoded_counts_match_repo():
    """文档里写死的计数必须与仓库实测一致（加一个域/程序/工具就红）。"""
    bad: list[str] = []
    for path in _live_docs():
        rel = _rel(path)
        lines = _lines(path)
        for idx, line in enumerate(lines):
            bad.extend(_count_mismatches_in(rel, lines, idx, line))
    assert not bad, "文档里的计数与仓库实测不一致：\n  " + "\n  ".join(bad)


# ── ④ 例外表不许过期 ───────────────────────────────────────────────────────

def test_allowlists_are_not_stale():
    """例外表里的每一行都得真的还命中 —— 否则摘掉它（过期例外 = 下一份漂移的温床）。"""
    stale: list[str] = []
    for rel, marker, reason in PY_ERA_ALLOWED:
        path = REPO / rel
        if not path.is_file():
            stale.append(f"{rel}：文件不存在了（{reason}）")
            continue
        if marker not in path.read_text(encoding="utf-8", errors="replace"):
            stale.append(f"{rel}：找不到标记 {marker!r} ⇒ 摘掉这条例外（{reason}）")
    assert not stale, "例外表过期：\n  " + "\n  ".join(stale)


# ── ⑤ 页眉版本不许比内容新 ─────────────────────────────────────────────────

def test_status_headers_are_not_ahead_of_the_product():
    """页眉的「内容核对到 vX.Y.Z」不许**高于** `pyproject.toml` 的版本（那是在许愿，不是记录）。"""
    version = re.search(r'(?m)^version = "([\d.]+)"',
                        (REPO / "pyproject.toml").read_text(encoding="utf-8")).group(1)
    want = tuple(int(x) for x in version.split("."))
    ahead: list[str] = []
    for path in _live_docs():
        head = "\n".join(_lines(path)[:14])
        m = re.search(r"内容核对到 v(\d+\.\d+\.\d+)", head)
        if not m:
            continue
        got = tuple(int(x) for x in m.group(1).split("."))
        if got > want:
            ahead.append(f"{_rel(path)}：页眉 {m.group(1)} > 产品 {version}")
    assert not ahead, "页眉版本比产品版本还新：\n  " + "\n  ".join(ahead)
