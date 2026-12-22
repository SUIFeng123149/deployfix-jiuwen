"""验收程序分级守卫（架构审查 R2，v0.56.124）。

为什么要这个守卫：65 个验收程序过去只有「跑全量」一档，而全量里有真 docker / 真 ssh /
真出网 / 预构建产物 / 真起引擎的那几条（`handoff/DECISIONS.md` D50 因此把它们整体拆出提交闸门）。
R2 把它们分两档：**hermetic**（只碰临时目录与进程内假件）进闸门，**host** 仍只单独跑。

守卫守的是「分档本身不会烂掉」，三条：

1. **覆盖**：`src/acceptance/**` 里每个含 `main.go` 的目录都必须有且只有一条档位声明
   —— 新增验收程序忘了声明 => 这里红（而不是悄悄默认成某一档）；
2. **取值**：只能是 `hermetic` 或 `host`（拼错 => 红，避免 runner 静默漏跑）；
3. **hermetic 的硬约束**：不得引用 `DEPLOYFIX_ACCEPT_ALLOW_*`、不得读 `_scratch/build` /
   `dist/gobuild`。这三样一旦出现，它就不再是「任意干净仓库里都能跑」——
   那正是 D50 把它们拆出去的理由，不能让一条 `const` 把它偷偷放回闸门。
"""
from __future__ import annotations

import pathlib
import re

ROOT = pathlib.Path(__file__).resolve().parents[1]
ACC = ROOT / "src" / "acceptance"

DECL = re.compile(r'^const acceptTier = "(hermetic|host)"\s*$', re.MULTILINE)
REQ = re.compile(r'^const acceptRequires = "(.*)"\s*$', re.MULTILINE)
REQ_TOKEN = re.compile(r'^(platform:windows|artifact:.+|env:[A-Za-z_][A-Za-z0-9_]*)$')
# hermetic 不许出现的东西：真闸门、预构建产物。
FORBIDDEN = [
    ("DEPLOYFIX_ACCEPT_ALLOW_", "真网络 / 真 docker 的闸门变量"),
    ("_scratch/build", "runner 侧预构建产物"),
    ("dist/gobuild", "发行/开发产物目录"),
]


def _program_dirs() -> list[pathlib.Path]:
    """每个含 `main.go` 的目录 = 一个验收程序（`diag/probe` 这类嵌套也算）。"""
    return sorted({p.parent for p in ACC.rglob("main.go")})


def test_every_program_declares_exactly_one_tier():
    problems: list[str] = []
    for d in _program_dirs():
        rel = d.relative_to(ACC).as_posix()
        tier = d / "tier.go"
        if not tier.is_file():
            problems.append(f"{rel}: 缺 tier.go（新程序必须声明 hermetic/host）")
            continue
        found = DECL.findall(tier.read_text(encoding="utf-8"))
        if len(found) != 1:
            problems.append(f"{rel}: tier.go 里 `const acceptTier = '...'` 出现 {len(found)} 次（要恰好 1 次）")
    assert not problems, "验收程序分档声明不完整：\n" + "\n".join(problems)


def test_hermetic_programs_do_not_touch_the_host():
    problems: list[str] = []
    for d in _program_dirs():
        rel = d.relative_to(ACC).as_posix()
        tier = d / "tier.go"
        if not tier.is_file():
            continue
        if DECL.findall(tier.read_text(encoding="utf-8")) != ["hermetic"]:
            continue
        for src in sorted(d.rglob("*.go")):
            if src.name == "tier.go":
                # 声明文件自己会**提到**这些字（注释里解释约束），不是引用 —— 跳过它。
                continue
            text = src.read_text(encoding="utf-8")
            # 只看**代码**：注释里提到 `_scratch/build_<n>.sh`（构建说明）不算依赖。
            text = re.sub(r"//[^\n]*", "", text)
            for needle, why in FORBIDDEN:
                if needle in text:
                    problems.append(f"{rel} 标了 hermetic，但 {src.name} 里出现 {needle}（{why}）")
    assert not problems, (
        "这些程序声明了 hermetic，却引用了只能在 host 档出现的东西：\n" + "\n".join(problems))


def test_both_tiers_stay_occupied():
    """两档都不能空：空档意味着有人把声明抄错了，或者所有程序都被改成了同一档。"""
    tiers: dict[str, list[str]] = {"hermetic": [], "host": []}
    for d in _program_dirs():
        tier = d / "tier.go"
        if not tier.is_file():
            continue
        found = DECL.findall(tier.read_text(encoding="utf-8"))
        if len(found) == 1:
            tiers[found[0]].append(d.relative_to(ACC).as_posix())
    assert tiers["hermetic"], "一个 hermetic 程序都没有 —— 提交闸门里的验收会变成空跑"
    assert tiers["host"], "一个 host 程序都没有 —— 声明多半被抄成了同一个值"
    # hermetic 至少要有两位数：只剩一两个说明分档被改坏（那几条本身不会红）
    assert len(tiers["hermetic"]) >= 10, (
        f"hermetic 只有 {len(tiers['hermetic'])} 个，像是被改坏了：{tiers['hermetic']}")

def test_skipping_programs_declare_their_preconditions():
    """会自报 SKIP 的程序，必须把「缺什么」写成**声明**（v0.56.129 收尾）。

    为什么：过去 `71/72/73/winlocal` 各自在内部 grep 产物、判平台，缺了就打印
    `ACCEPT_RESULT=SKIP` —— runner 只有**跑完**才知道，汇总里只剩一句「自报 SKIP 的：…」，
    说不出缺的是安装器还是平台。声明搬到 `requires.go` 之后 runner 跑之前就能写
    `SKIP(缺前置) <name> 缺产物 dist/gobuild/*setup*.exe`。

    守两条：① 凡是源码里会出现 `ACCEPT_RESULT=SKIP` 的程序，必须有非空的 `acceptRequires`；
    ② 每条 token 必须是 `platform:windows` / `artifact:<glob>` / `env:<NAME>` 之一
    （runner 只认这三种，写错就静默不判 —— 那是最坏的一种）。
    """
    problems: list[str] = []
    for d in _program_dirs():
        rel = d.relative_to(ACC).as_posix()
        prints_skip = False
        for src in sorted(d.rglob("*.go")):
            if "ACCEPT_RESULT=SKIP" in src.read_text(encoding="utf-8"):
                prints_skip = True
                break
        requires = d / "requires.go"
        declared = REQ.findall(requires.read_text(encoding="utf-8")) if requires.is_file() else []
        if prints_skip and not declared:
            problems.append(f"{rel}: 会自报 SKIP，但没有 requires.go 的 `const acceptRequires`")
            continue
        for value in declared:
            unknown = [t.strip() for t in value.split(",")
                       if t.strip() and not REQ_TOKEN.match(t.strip())]
            problems.extend(f"{rel}: 前置声明里有 runner 不认识的 token {t!r}" for t in unknown)
    assert not problems, "验收程序的前置声明不完整：\n" + "\n".join(problems)


def test_hermetic_programs_do_not_need_prebuilt_artifacts():
    """hermetic 不许声明产物/平台前置 —— 那自相矛盾（它本来就该在任意干净仓库里跑）。"""
    problems: list[str] = []
    for d in _program_dirs():
        tier = d / "tier.go"
        requires = d / "requires.go"
        if not tier.is_file() or not requires.is_file():
            continue
        if DECL.findall(tier.read_text(encoding="utf-8")) != ["hermetic"]:
            continue
        rel = d.relative_to(ACC).as_posix()
        for value in REQ.findall(requires.read_text(encoding="utf-8")):
            wrong = [t.strip() for t in value.split(",")
                     if t.strip().startswith(("artifact:", "platform:"))]
            problems.extend(f"{rel}: hermetic 却声明了 {t!r}" for t in wrong)
    assert not problems, "hermetic 与前置声明互相矛盾：\n" + "\n".join(problems)
