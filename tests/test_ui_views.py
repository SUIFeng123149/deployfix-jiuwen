"""UI 视图切换与模板库头部遮盖守卫（v0.44.1）。

用户报的两条：
1. **点左侧各类选项页面重叠**（远程目标的页面出现在自然语言页面里）——
   根因是五个视图各自手工设 `hidden`，而且每处只隐藏"它想到的那几个"；
2. **模板库顶部搜索条不遮盖滑上去的模板** ——
   根因是头部背景是半透明的 `--glass`（14% 透明）+ blur，且间距留在透明留白里。

这份测试是纯源码守卫（前端无构建、无 DOM 测试），钉住两件事：
- 视图可见性**只能**由 `showView()` 改（任何组件里再出现手写 `hidden = ` 就算回归）；
- `showView` 的视图表必须覆盖全部五个视图，且模板库头部必须是**不透明**背景 + 压住内容。
"""

from __future__ import annotations

import re
from pathlib import Path

import pytest

# v0.56.56 换锚（`DECISIONS` D66）：这份守卫读的是**产品界面源**（Go 侧 `go:embed` 的那一份）。
# Python 备份里的 `src/deployfix/web/static/index.html` 冻在 v0.56.55，不再作为界面判据的对象。
UI = Path(__file__).resolve().parents[1] / "src" / "internal" / "webstatic" / "static" / "index.html"


def _html() -> str:
    return UI.read_text(encoding="utf-8")


def _go_source(relative: str) -> str:
    """取 `src/` 下某个 Go 文件的源码（接线守卫用它钉「哪一行真的接上了」）。

    为什么要有：有几条判据的落点**不在界面里**而在接线处 —— 例如「勾选后真的接进来」这件事，
    用户看得见的效果全在 `Workers.AttachScopeUnits` 里跑真临时目录的那条 Go 判据
    （`attach_scope_internal_test.go`），而「有没有真的接上」只在 `scopewatch.go` / `run.go`
    的几行里看得出来。纯源码守卫一样能钉死回潮。
    """
    root = Path(__file__).resolve().parents[1] / "src"
    return (root / relative).read_text(encoding="utf-8")


def _css() -> str:
    text = _html()
    return text[text.index("<style>"):text.index("</style>")]


# ── ① 视图互斥：只能有一个入口改 hidden ───────────────────────────────────
# v0.48.0：`llmcfg`（左侧「模型配置」独立视图）已删除——设置页的「模型供应商」是同一份
# spec，两处维护必然漂移（用户报的重复入口）。旧深链 #llm 重定向到设置页。
VIEW_IDS = ["thread", "composer", "library", "remotes", "settings"]


def test_every_view_element_exists_in_html():
    html = _html()
    for view_id in VIEW_IDS:
        assert f'id="{view_id}"' in html, f"缺少视图元素 {view_id}"


def test_show_view_owns_all_visibility_toggles():
    """核心守卫：除 `showView` 内部，任何地方不许再写 `hidden = `。

    以前每个 openX/closeX 各写一遍，清单不全 → 页面叠加（用户报的 bug 就是这么来的）。
    """
    offenders: list[str] = []
    allowed_read = re.compile(r"(if|===|!==|!)\s*\(?\$\([^)]*\)\.hidden")
    for lineno, line in enumerate(_html().splitlines(), start=1):
        if ".hidden" not in line:
            continue
        # 注释行不是代码：注释里提到 `.hidden`（解释"为什么走 showView"）不该算违规。
        # 这个误报已经咬过两次 —— 注释改不了可见性，跳过是安全的。
        stripped = line.strip()
        if stripped.startswith(("//", "/*", "*", "<!--")):
            continue
        writes = re.search(r"\.hidden\s*=", line)
        is_view_write = bool(writes) and "el.hidden = (key !== want)" not in line
        is_stray_read = (not writes and not allowed_read.search(line)
                         and "el.hidden" not in line)
        if is_view_write or is_stray_read:
            offenders.append(f"L{lineno}: {line.strip()[:100]}")
    assert not offenders, "视图可见性必须走 showView()：\n" + "\n".join(offenders)


def test_show_view_covers_all_views():
    html = _html()
    block = html[html.index("const VIEWS = {"):html.index("function showView(")]
    for key in ("chat", "library", "remotes", "settings"):
        assert f"{key}:" in block, f"VIEWS 少了 {key}"
    assert "llm:" not in block, "模型配置不该再有独立视图（已并入设置页）"
    for view_id in VIEW_IDS:
        assert f'"{view_id}"' in block, f"VIEWS 里没有 {view_id}"
    show = html[html.index("function showView("):]
    show = show[:show.index("\n}") + 2]
    assert "el.hidden = (key !== want)" in show, "showView 必须把非目标视图全部隐藏"


@pytest.mark.parametrize("fn", ["openLibrary", "closeLibrary", "openSettings", "closeSettings",
                                "openLlmConfig", "closeLlmConfig", "openRemotes", "closeRemotes"])
# 注：openLlmConfig 保留为**重定向**（老深链 #llm / 老调用点不落空），仍必须走 showView()
def test_open_close_functions_go_through_show_view(fn: str):
    html = _html()
    start = html.index(f"function {fn}(")
    body = html[start:start + html[start:].index("\n}")]
    assert "showView(" in body, f"{fn} 没有走 showView()"


def test_entry_click_and_thread_reset_return_to_chat():
    html = _html()
    clear = html[html.index("function clearThread("):]
    clear = clear[:clear.index("\n}")]
    assert 'showView("chat")' in clear, "clearThread 必须把视图切回对话（否则别的页面留着）"
    attach = html[html.index("function attachSession("):]
    attach = attach[:attach.index("\n}")]
    assert 'showView("chat")' in attach, "会话开始必须显示对话视图"


def test_deep_link_uses_the_same_openers():
    html = _html()
    block = html[html.index("function applyHashView("):]
    block = block[:block.index("\n}")]
    for opener in ("openLibrary", "openSettings", "openRemotes", "openLlmConfig"):
        assert opener in block, f"深链缺少 {opener}"


# ── ② 模板库头部必须真的遮住内容 ─────────────────────────────────────────
def _lib_head_rule() -> str:
    css = _css()
    start = css.index(".lib-head {")
    return css[start:css.index("}", start)]


def test_lib_head_is_sticky_and_above_content():
    rule = _lib_head_rule()
    assert "position: sticky" in rule and "top: 0" in rule
    z = re.search(r"z-index:\s*(\d+)", rule)
    assert z and int(z.group(1)) >= 5, "头部要压在滚动内容之上（z-index 太低会被卡片盖住）"


def test_lib_head_background_is_opaque():
    """**用户报的 bug 本体**：半透明背景 + blur 只做到"糊"，卡片文字照样透出来。"""
    rule = _lib_head_rule()
    bg = re.search(r"background:\s*([^;]+);", rule)
    assert bg, "头部没有背景，滑上去的卡片会直接穿过去"
    value = bg.group(1).strip()
    assert value.startswith("var(--"), f"背景必须是主题 token（收到 {value}）"
    assert "--glass" not in value, "半透明 token 不能用作遮盖背景（要纯色 --bg）"
    assert "rgba" not in value and "transparent" not in value


def test_lib_head_pulls_over_the_scroller_padding():
    """滚动容器顶部**不能**有 padding：sticky 会被钳在内容盒顶部（实测 headTop=22px），
    那一条永远露出滑上来的卡片 —— 这正是用户看到的现象。间距要交给头部自己的 padding。"""
    library = _css()
    start = library.index(".library {")
    rule = library[start:library.index("}", start)]
    pad = re.search(r"padding:\s*([^;]+);", rule)
    assert pad, "找不到 .library 的 padding"
    value = pad.group(1).strip()
    assert value.startswith("0 "), f"滚动容器顶部不能留 padding（现在是 {value}，会让 sticky 停在下边）"
    head = _lib_head_rule()
    assert re.search(r"padding:\s*\d+px", head), "头部要自己带 padding（间距从容器挪过来）"
    assert "-22px" in head, "头部要用负的水平边距做满宽（否则左右留缝）"


def test_theme_guard_still_sees_no_hardcoded_colors():
    """顺带回归：新加的 CSS 注释里不许出现颜色字面量（test_web_theme 会拦）。"""
    css = _css()
    stripped = re.sub(r":root\s*\{.*?\n  \}", "", css, flags=re.DOTALL)
    stripped = re.sub(r':root\[data-theme="light"\]\s*\{.*?\n  \}', "", stripped, flags=re.DOTALL)
    leftovers = [m.group(0) for m in re.finditer(r"rgba?\([^)]*\)|#[0-9a-fA-F]{3,8}\b", stripped)]
    assert not leftovers, f"主题块之外出现颜色字面量：{leftovers[:5]}"


# ── ③ 工具输出：默认缩略块 + 跟随最后一条（v0.48.0，用户报的）────────────────
def test_tool_output_is_collapsed_by_default():
    """用户报：下载/长输出会**强制**弹出展开页。根因是 running 卡片被硬编码 open、
    appendLog 又强加 open。现在默认折叠，只有点「详情」才展开。"""
    html = _html()
    assert 'wrap.className = "tool" + (running ? " running" : "");' in html, \
        "运行中的工具卡不许默认展开"
    # 注意：注释里会提到旧写法，这里断言"带分号的真实调用"不存在
    assert 'wrap.classList.add("open");' not in html, \
        "appendLog 不许强制展开（长输出会顶开整页）"


def test_tool_output_detail_follows_latest():
    """详情面板要有自己的跟随：滚到底跟随，用户上滚则暂停并可一键回到最新。"""
    html = _html()
    assert "const outAtBottom = () => out.scrollHeight - out.scrollTop - out.clientHeight < 24;" in html
    assert 'out.addEventListener("scroll"' in html
    assert "if (open && followOut) out.scrollTop = out.scrollHeight;" in html, \
        "面板内要跟到最新"
    assert "↓ 回到最新" in html and ".tool.paused .follow-hint" in html, \
        "暂停跟随时要有回到最新的入口"
    assert "// 只管这张卡片自己的面板" in html and \
        "out.scrollTop = out.scrollHeight;          // 只管这张卡片自己的面板" in html, \
        "打开详情要直接定位到最后一条（用户报的\"不会自动跟踪最后一条\"）"


def test_expanding_a_tool_card_does_not_jump_the_thread():
    """v0.56.48（用户报的）：点**单个**工具块的「详情」不该把会话流拉到最新输出。

    根因：`.head` 的 onclick 展开后调了 `scrollBottom(true)` → 点上面任意一条，页面都被
    拽到最底部，用户"找不到自己刚点的那条"。现在只滚**卡片内部**的面板；回到最新仍然由
    `.follow-hint`（明确的用户动作）负责。
    """
    html = _html()
    head = html.split('wrap.querySelector(".head").onclick = async () => {', 1)[1]
    handler = head.split("\n  };", 1)[0]
    # 注释里会**提到** scrollBottom（说明为什么不能调），所以只检查真正的调用语句
    code = "\n".join(line for line in handler.splitlines()
                     if not line.strip().startswith("//"))
    assert "scrollBottom" not in code, "展开详情不许动会话流的滚动位置"
    assert "不要** scrollBottom()" in handler, \
        "要留一条注释钉住为什么不能调它（防下次又被加回来）"
    assert "out.scrollTop = out.scrollHeight" in code, "只滚卡片自己的面板"
    # 「回到最新」仍然是显式动作，保留
    assert "hint.onclick = (ev) => {" in html and "scrollBottom(true);" in html


def test_tool_detail_is_honest_when_no_full_output():
    """详情拿不到全文时要**说清为什么**（旧会话 / 只回摘要的工具），不再是误导的"(无输出)"。"""
    html = _html()
    assert 'out.textContent = data.text || payload.output_tail || "（这次调用确实没有输出）"' in html
    assert "data.detail" in html and "事件里的尾部输出" in html, \
        "服务端 detail 与事件尾部输出都要展示"
    assert 'const index = payload.log_index || payload.tool_index;' in html, \
        "优先用落盘编号（log_index），它才与文件名同源"
    assert "await fetch(`/api/sessions/${S.session}/tool-output/${index}`)" in html


# ── ③ 环境自检：点一下就直接跑（v0.56.192，用户 m03617）────────────────────
def test_selfcheck_runs_on_click_without_asking_location():
    """用户 m03617：「环境自检还是改回点击就直接进入自检程序吧，不需要用户手动输入部署地址」。

    v0.51.0 曾把它改成「填进输入框、回车才执行」（当时用户报的是误点就跳进去）；现在入口只剩
    欢迎页那张卡（左侧四档里没有它），多那一步反而成了负担 ⇒ 改回直接执行。
    """
    html = _html()
    assert '"selfcheck"' not in html.split("const KNOWN_ENTRIES")[1].split(";")[0], \
        "左侧入口白名单不该再有 selfcheck"
    assert "function prefillSelfcheck()" not in html, "预填那条路要整个删掉"
    assert "回车才执行" not in html, "别再让用户回车"
    assert 'onclick: () => { runSelfcheck(); }' in html, "欢迎页卡片点了就直接跑"
    assert 'if (key === "selfcheck") { closeLibrary(); runSelfcheck(); return; }' in html, \
        "旧入口点击也要直接跑"
    assert 'if (key === "selfcheck") { runSelfcheck(); return true; }' in html, \
        "旧深链 #selfcheck 也直接跑"


def test_selfcheck_never_asks_for_a_deploy_location():
    """自检的入参里不许再出现 location —— 它本来就是可选的系统级体检。"""
    html = _html()
    body = html.split("async function runSelfcheck()")[1].split("function progressFinished")[0]
    # 注释里会说明"location 是可选的"，判据只看代码行（注释一律剔除）
    code = "\n".join(line for line in body.splitlines()
                     if not line.strip().startswith(("//", "*", "/*")))
    assert "location" not in code, "自检这条路上不该再出现 location"
    assert "body: JSON.stringify({})" in code, "请求体不带部署地址"
    assert 'raw: "环境自检（系统级）"' in code


def test_selfcheck_phrase_still_reaches_preflight():
    """自检能力本身不能丢：那句话要能被意图判定成 preflight。"""
    from deployfix.intake.intent import classify_intent

    decision = classify_intent("先帮我检查环境：docker / WSL / 端口 / 资源 / 镜像 / LLM（部署前预检）")
    assert decision.intent == "preflight", f"应判为 preflight，实际 {decision.intent}"


# ── v0.55.0：审批卡说人话（用户报的"看不懂每个命令是什么意思"）────────────────
def test_approval_card_speaks_plain_language():
    html = _html()
    assert "function plainApproval(a)" in html, "要有「人话翻译」"
    for label in ("要做什么", "会改动什么", "风险"):
        assert label in html, f"审批卡缺「{label}」"
    assert "T0 只读" in html and "T1 项目内写（本会话同类命令只问一次）" in html
    assert "T2 系统级（每次都会问）" in html and "T3 危险" in html
    assert "不可逆" in html, "危险级别要说清后果"
    assert "本会话内同族命令（命令+一级子命令）不再逐个询问" in html, "要与族记忆口径一致"


# ── v0.56.67：部署计划卡（用户第 5 条）──────────────────────────────────────
# 用户原话：「部署过程中列出的计划应该叫部署计划且不应该确认后就隐藏」。
# 这份守卫钉住五件事（都是**反证式**：改回旧样子必须红）。
def test_deploy_plan_card_is_named_and_stays_visible():
    html = _html()
    # ① 名字
    assert "部署计划" in html, "计划要叫「部署计划」（用户第 5 条原话）"
    assert 'a.kind === "plan" ? "修复计划"' not in html, "计划卡的标题不许再叫「修复计划」"
    assert "执行你确认过的部署计划（按步骤来）" in html, "「要做什么」那行也要同口径"
    # ② 确认后**不删卡**：plan 分支就地状态化
    assert "function markPlanAnswered(el, approved)" in html, "要有「就地状态化」的实现"
    assert "el.dataset.kind" in html, "卡片要记住自己的 kind（否则分不出计划卡与命令/文件卡）"
    answer = html[html.index("async function answerApproval"):]
    answer = answer[:answer.index("function removeApproval")]
    assert "markPlanAnswered" in answer, "`answerApproval` 的 plan 分支要就地状态化"
    # 计划分支**先返回**，`removeApproval`（别的卡的路）必须排在它后面
    assert answer.index("markPlanAnswered") < answer.index("removeApproval"), \
        "计划分支要在 removeApproval 之前返回（否则确认后照样消失）"
    # ③ 接住 `plan_approved`（引擎 `internal/agent/actions.go:44` 一直在发，原先被静默吞掉 = B3）
    assert 'case "plan_approved"' in html, "前端要有 `plan_approved` 分支"
    assert "setPlan(p.steps" in html, "`plan_approved` 的 steps 要进常驻卡"
    # ④ 右栏常驻卡 + 换会话收掉
    assert 'id="planBox"' in html and 'id="planSteps"' in html, "右栏要有常驻的部署计划卡"
    assert 'setPlan(null, "")' in html, "换会话/回首页要把常驻卡收掉"
    # ⑤ handleEvent 要有 default（新事件不许再被静默吞掉）
    handler = html[html.index("function handleEvent"):]
    assert "default:" in handler[:handler.index("\n}")], "`handleEvent` 要加 `default:`"


def test_budget_card_has_no_round_limit():
    """预算卡只服务排障会话；部署会话不显示比例、上限或预算卡。"""
    html = _html()
    budget = html[html.index("async function answerBudget"):]
    assert "removeApproval(reqId)" in budget[:600], \
        "预算卡作答后仍要收掉（它是一次性询问，不是计划）"
    card = html[html.index("function budgetCard(p)"):html.index("async function answerBudget")]
    for removed in ("max_iterations", "continuations_used", "max_continuations",
                    "continuation_rounds", "已续期"):
        assert removed not in card, f"预算卡仍在展示已移除的轮次额度：{removed}"
    assert "function isBringupSession()" in html
    assert "if (!p || isBringupSession()) return;" in card
    assert "isBringupSession() || typeof p.used_tokens !== \"number\" ? \"\" : `token ${p.used_tokens}`" in html
    assert "!isBringupSession() && !S.pendingApprovals[b.req_id]" in html
    assert "预算百分比和 token 上限只在排障会话中展示" in html
    event = html[html.index('case "budget_checkpoint":'):html.index('case "milestone":')]
    assert "if (isBringupSession()) return;" in event
    assert "addNotice(`预算" in event, "排障会话仍要收到预算检查点"


def test_deploy_missions_never_render_budget_text():
    """bringup 与 deploy 都属于部署使命：主会话和远程会话都不能露出预算字样。"""
    html = _html()
    assert 'return ["bringup", "deploy"].includes(String(mission || "bringup"));' in html
    assert "S.mission = mission || \"\";" in html, "attachSession 必须清掉上一条会话的 mission"
    assert 'S.mission = p.mission || "";' in html, "project_ready 要恢复会话使命"
    assert "attachSession(row.id, row.mission || \"\");" in html, "侧栏切回实时会话要带上 mission"
    sessions_go = (__import__("pathlib").Path(__file__).resolve().parents[1]
                   / "src" / "internal" / "web" / "sessions.go").read_text(encoding="utf-8")
    assert 'item["mission"] = session.Mission' in sessions_go
    rs_event = _fn_body(html, "rsEventLine")
    assert 'if (type.startsWith("budget_") && isDeployMission(_rsState.mission)) return;' in rs_event
    rs_start = _fn_body(html, "rsStart")
    assert '_rsState.mission = $("rsMission").value;' in rs_start
    assert "mission: _rsState.mission" in rs_start
    transcript = _fn_body(html, "renderFullTranscript")
    assert 'String(rec.kind || "").startsWith("budget_")' in transcript, \
        "部署会话的旧 transcript 也不能把预算记录展开出来"


# ── v0.56.3：远程目标页 401（用户报的）────────────────────────────────────
def test_remote_view_uses_token_scoped_fetch():
    """`/api/v1/*` 除 health 外都要 token；裸 fetch 必然 401（用户看到的"401 代码"）。"""
    html = _html()
    for endpoint in ("/connections/capabilities", "/connections", "/remote/sessions"):
        assert f'fetch("/api/v1{endpoint}"' not in html, \
            f"{endpoint} 走了裸 fetch（无 token → 401），必须用 v1()"
    assert 'await v1("/connections/capabilities")' in html
    assert 'await v1("/connections")' in html
    assert 'await v1("/remote/sessions"' in html
    assert 'o.headers = Object.assign({"X-DeployFix-Token": TOKEN' in html, "v1 要带 token 头"


def test_no_bare_fetch_on_v1_api_anywhere():
    """**全量**扫描（v0.56.46）：不许再出现任何一个手写的 `/api/v1` 裸 fetch。

    为什么把"点名的三个端点"改成"整文件扫"：v0.56.43 又新写了三处裸 fetch
    （`/open-folder`、`/pick-folder`、`/detect`），于是「存储位置」下面那几个按钮
    点了等于没点（用户报的「按钮全部是无效的」）—— 点名式守卫挡不住**新加**的调用。
    """
    html = _html()
    # 只认"完整的字面量"：`fetch("/api/v1" + path, o)`（v1 自身的实现）不算裸 fetch
    bare = re.findall(r'fetch\(\s*([`"])(/api/v1[^`"]*)\1\s*[,)]', html)
    assert not bare, (
        "这些位置在 `/api/v1` 上走了裸 fetch（无 token → 必然 401），必须改用 v1()："
        + "；".join(b[1] for b in bare))
    # v1() 自身是唯一允许直接 fetch 的地方（v0.56.136：它把结果交给 .then 做 401 翻译，
    # 所以这里不再要求以分号收尾 —— 只要求「只此一处」且确实做了令牌失效的翻译）
    assert html.count('fetch("/api/v1" + path, o)') == 1, \
        "v1() 之外又有人手写 /api/v1 的 fetch（那会绕开 token 与 401 翻译）"
    assert 'r.status === 401' in html, \
        "v1 要把 401 翻译成「页面令牌已失效」并给出下一步，不许原样抛给用户"


def test_v1_endpoints_used_by_storage_card_are_token_scoped():
    """v0.56.46（用户报的 #6）：「设置 → 存储位置」下面的按钮全部无效。

    根因：`openDeployedPath`（「打开目录」）与 `pickFolder`（「搬到别的盘…」/「只改位置」）
    都用裸 fetch 打 `/api/v1/open-folder` / `/api/v1/pick-folder` → 401 → 点了没反应。
    """
    html = _html()
    assert 'await v1("/open-folder"' in html
    assert 'await v1("/pick-folder"' in html
    for fn in ("function openDeployedPath(", "async function pickFolder("):
        assert fn in html
    assert 'body: JSON.stringify({ location: path })' in html, "open-folder 的请求体形状不变"
    assert '"remote: !!remote"' in html or "remote: !!remote" in html, "远程目标仍然如实拒绝"


def test_storage_card_buttons_are_wired():
    """存储位置卡片的三个开关必须真的接上（不是摆着好看的按钮）。"""
    html = _html()
    assert "function renderStorageCard(" in html
    assert "renderStorageCard(body)" in html, "设置页要真的渲染这张卡"
    for token in ('mk(find("data"), "打开目录"', '"搬到别的盘…"', '"只改位置（不搬）"',
                  "cleanupStorage()"):
        assert token in html, f"存储位置卡片缺 {token}"
    assert "migrateStorage(\"data\")" in html
    assert 'await v1("/storage"' in html
    assert 'v1("/storage/cleanup"' in html
    assert 'v1("/storage/data-dir"' in html
    # 老毛病：卡片说明里混进 Markdown 星号，界面上原样显示
    assert "**部署本身**" not in html


def test_deployed_card_knows_all_start_commands_and_bad_roots():
    """v0.56.46（用户报的 #1/#4）：界面要说清"启动会起几条"、"工程目录"是不是仓库地址。"""
    html = _html()
    assert "function startCommands(row)" in html, "读取侧要与后端 start_commands() 同口径"
    assert "startCommands(it)" in html, "抽屉「启动方式」要列全部命令"
    assert "这是仓库地址、不是本机目录" in html, "老登记（root=git 地址）要当面说清"
    assert "登记有误" in html


def test_deployed_drawer_shows_env_patches():
    """v0.56.49（环境经验沉淀）：登记表里记的环境补丁要在详情里看得见。

    用户现场：JDK21 的 `JAVA_HOME` / Node22 的 `NODE_OPTIONS` 每条会话都要重新发现 ——
    记下来之后必须让用户能核对"下次会照用哪几条"，不能只存在于后端字段里。
    """
    html = _html()
    assert "function envPatchText(row)" in html, "补丁渲染要有单独的口径（与后端 env_patches 对齐）"
    assert '["环境补丁", envPatchText(it)]' in html, "抽屉要把环境补丁列出来"
    assert "row.env_patches" in html, "读的是后端 Deployed.env_patches 字段"


def test_ask_result_reports_incremental_reuse():
    """v0.56.49：这次是增量部署就说出来（用户才知道为什么没再 clone/构建/装依赖）。"""
    html = _html()
    assert "data.reuse && data.reuse.reuse" in html
    assert "复用上次的成果" in html


# ── v0.56.6：远程目标界面登记（用户报的"WebUI 上也没有终端"）────────────────
def test_remote_view_can_register_connections():
    html = _html()
    for token in ('id="rmName"', 'id="rmHost"', 'id="rmPort"', 'id="rmUser"',
                  'id="rmAddBtn"', 'id="rmDelSel"', 'id="rmDelBtn"',
                  "function addRemoteFromUi()", "function deleteRemoteFromUi("):
        assert token in html, f"远程目标页缺 {token}"
    # 走 v1()（带 token）且用刚补的写接口
    assert 'await v1("/connections", { method: "POST"' in html, "登记要 POST /api/v1/connections"
    assert 'method: "DELETE"' in html, "删除要 DELETE"
    # 空列表不是死路：给出等价命令
    assert "deployfix remote add" in html, "要给可复制的终端命令（两条路都给）"


def test_remote_form_has_three_auth_methods():
    """用户要的表单：名称/主机/端口/用户名/认证方式（三选一）/跳板机 + 2FA 如实提示。"""
    html = _html()
    for token in ('id="rmHost"', 'id="rmPort"', 'id="rmUser"', 'id="rmAuth"',
                  'id="rmPwd"', 'id="rmKeyName"', 'id="rmKeyFile"', 'id="rmPass"',
                  'id="rmJump"', "function syncRemoteAuthFields()"):
        assert token in html, f"远程表单缺 {token}"
    assert "keyboard-interactive" in html and "ssh-agent" in html and "公钥（导入 .pem）" in html
    assert "2FA" in html and "不绕过" in html, "堡垒机 2FA 要如实提示（不假装能自动化）"
    assert "key_pem" in html and "key_passphrase" in html and "proxy_jump" in html, "提交体要带这些字段"


def test_remote_auth_fields_actually_hide():
    """用户报的"三种认证方式的输入框全放开了"：`display:grid` 压过了 UA 的 `[hidden]`。

    v0.56.13：字段显隐改用 class（`.hidden =` 是视图可见性的手法，由 showView() 独占），
    所以这条守卫改成查那两条 CSS 规则 + 参与显隐的四个 row。
    """
    html = _html()
    for rule in (".rm-form .row[hidden] { display: none; }", ".rm-form .row.off { display: none; }"):
        assert rule in html, f"缺 {rule} 时，hidden/off 会被 display:grid 覆盖（用户报的现象）"
    assert "function syncRemoteAuthFields()" in html
    assert 'row.classList.toggle("off", !show)' in html, "用 class 切换而不是 .hidden ="
    for row in ("rmPwdRow", "rmKeyRow", "rmKeyFileRow", "rmPassRow"):
        assert f'["{row}"' in html, f"{row} 要参与显隐"


def test_remotes_use_list_primary_drawer_layout():
    """方案A 布局（用户审核通过）：列表为主，新增表单从右侧抽屉滑出，不再挤占页面。"""
    html = _html()
    assert 'id="rmDrawer"' in html and 'class="rm-drawer"' in html, "要有抽屉容器"
    assert html.count("<aside") == html.count("</aside>"), "aside 必须闭合（否则列表被吞进去）"
    assert "position: fixed" in html and "translateX(104%)" in html, "抽屉默认在屏幕外"
    assert ".rm-drawer.open { transform: none; }" in html, "打开时滑入"
    assert 'id="rmAddOpen"' in html, "要有「+ 新增连接」按钮（列表标题区）"
    assert "function openRemoteDrawer()" in html and "function closeRemoteDrawer()" in html


def test_remotes_offer_connection_test_with_identity():
    """v0.56.13（用户报的"无法确定是否连上/是否目标机器"）：每台目标要有「测试连接」，
    结论要摆出**远端身份**与**主机指纹**（供与已知指纹比对），指纹变了要显式告警。"""
    html = _html()
    assert 'class="ghost rm-test"' in html or "rm-test" in html, "卡片上要有测试连接按钮"
    assert "function testConnection(" in html
    assert "/probe`" in html or "/probe" in html, "要走探针接口"
    for token in ("主机指纹", "host_key_changed", "指纹与上次不同"):
        assert token in html, f"结论里缺 {token}"
    # 指纹变化必须留痕（写回登记表，列表才标得出来）
    assert "host_key" in html and "上次可达" in html


def test_remote_drawer_is_complete_not_just_markup():
    """抽屉不只是 markup：CSS（屏幕外 + 滑入）、遮罩、开关函数、绑定都要在
    —— v0.56.12 只落了 markup，界面看起来"新增连接还是挤在页面里"，这里钉死。"""
    html = _html()
    for token in ("transform: translateX(104%)", ".rm-drawer.open { transform: none; }",
                  'id="rmBackdrop"', "function openRemoteDrawer()",
                  "function closeRemoteDrawer()"):
        assert token in html, f"抽屉缺 {token}"
    assert '$("rmAddOpen").onclick' in html and '$("rmAddClose").onclick' in html, "按钮要绑定"
    assert "closeRemoteDrawer();" in html.split("function closeRemotes()")[1][:200], "离开视图要收起"

def test_remote_session_view_is_a_real_window():
    """v0.56.15（用户报的「连上之后没有正经的会话窗口、看不到远端状态」）：
    远程会话必须是**独立一页**：目标机状态 + 远端能力 + 本次任务 + 实时日志 + 审批。"""
    html = _html()
    assert 'id="rsess"' in html and "rsess: { ids:" in html, "要有独立视图并进 VIEWS"
    for token in ('id="rsKv"', 'id="rsCaps"', 'id="rsLocation"', 'id="rsMission"', 'id="rsAuto"',
                  'id="rsLog"', 'id="rsApprovals"', 'id="rsProgress"', 'id="rsStop"'):
        assert token in html, f"远程会话页缺 {token}"
    for fn in ("function openRemoteSession(", "function closeRemoteSession(",
               "function rsLoadTarget(", "function rsRenderTarget(", "function rsLoadCaps(",
               "function rsEventLine(", "function rsStart(", "function rsStop(",
               "function rsApproval("):
        assert fn in html, f"缺 {fn}"
    assert "事件流断开" in html and "原始事件" in html, "日志要给原始 JSON 的展开入口"
    # 事件流必须带 token（EventSource 不能设请求头）
    assert "events?token=" in html, "SSE 要带 ?token=，否则永远 401"


def test_remote_session_log_translates_events():
    """日志要把事件翻成人话，而不是只印 `事件 #N：tool_call`。"""
    html = _html()
    for token in ("工具返回", "里程碑", "预算：", "远端请求审批"):
        assert token in html, f"事件翻译缺 {token}"


def test_remote_auth_key_fields_are_reachable():
    """用户报的「选公钥认证方式没有导入私钥的位置」：那三行带 `hidden` 属性 → 永远不出现。

    显隐既然走 class（`.rm-form .row.off`），markup 里就不能再挂 `hidden`。
    """
    html = _html()
    for row in ("rmKeyRow", "rmKeyFileRow", "rmPassRow"):
        assert f'id="{row}" hidden' not in html, f"{row} 还挂着 hidden 属性（永远显示不出来）"
        assert f'class="row off" id="{row}"' in html, f"{row} 要默认 off class"
    assert ".rm-form .row.off { display: none; }" in html
    assert '$("rmAuth").onchange = syncRemoteAuthFields' in html


def test_template_param_panel_collapses_others():
    """用户报的：点了第二个模板，第一个的参数面板还摊着。"""
    html = _html()
    assert 'querySelectorAll(".lib-card.filling")' in html, "要遍历别的卡片收起"
    assert "other.classList.remove(\"filling\")" in html

def test_remote_session_can_bootstrap_engine():
    """v0.56.16（用户要的）：界面里就能"首次把引擎推到远端"，不用回命令行。

    同时钉死：引导进度必须出现在会话日志里（桥接层原来 `say=lambda _m: None` 把进度全丢了，
    推 20MB 期间屏幕上什么都不动，看着就是卡死）。

    ⚠ 2026-10-07：原来这里还断言**归档 Python 实现**里的两句
    （`say=self._say` / `def _say(self, message: str)`）。Python 已归档出 `src/`，
    而"桥接层把编排进度接进事件流"这条判据在 Go 侧有自己的面
    （`src/internal/web/` 的 connections / remote 相关测试 + `src/testdata/golden/remotedeploy`）。
    ⇒ 这里只保留**前端**那几条（上面那些 token），不再对着归档实现断言。
    """
    html = _html()
    for token in ('id="rsBootstrap"', 'id="rsBundle"', 'id="rsBundleHint"',
                  "function rsLoadBundle(", 'v1("/remote/bundle")'):
        assert token in html, f"缺 {token}"
    assert "bootstrap: !!" in html and "bundle:" in html, "开始会话时要真的把这两个字段发出去"
    assert 'type === "step"' in html, "引导进度事件要有渲染分支"

# ── v0.56.17：用户报的/要的四件事 ────────────────────────────────────────────

def test_timestamps_render_in_local_timezone():
    """用户报的"日期解析和时区问题"：后端全存 UTC ISO，界面直接切片 = 把 UTC 当本地时间。

    修法：统一走 `fmtLocal()`（解析后按本机时区渲染）；发现裸切片/裸 replace 会fail。
    """
    html = _html()
    assert "function fmtLocal(iso, opts)" in html, "要有本地时区渲染助手"
    assert "isNaN(d.getTime())" in html, "解析不了要原样返回，不能编时间"
    for bad in ('row.last_seen_at || "").replace("T", " ")',
                '(row.created_at || "").slice(5, 16)',
                'esc(row.created_at || "")'):
        assert bad not in html, f"还在用裸切片显示 UTC：{bad}"
    assert "fmtLocal(row.last_seen_at)" in html
    assert "fmtLocal(row.created_at, { short: true })" in html
    assert "fmtLocal(row.created_at)" in html


def test_inspector_hidden_until_session_starts():
    """用户要的：没进部署/排障会话时，右侧会话状态栏应当隐藏。"""
    html = _html()
    assert '<div class="app no-session">' in html, "默认就是「没有会话」状态"
    assert ".app.no-session .inspector { display: none; }" in html
    assert ".app.no-session { grid-template-columns: 264px minmax(0, 1fr); }" in html, \
        "收掉右栏后主区要变宽"
    assert "function setSessionChrome(on)" in html
    assert "setSessionChrome(false);" in html and "setSessionChrome(true);" in html


def test_live_token_meter_is_removed_but_usage_events_remain():
    """用户要求移除部署界面的 token 计量条，同时保留真实 usage 数据。"""
    html = _html()
    for token in ('id="tokenCard"', 'id="tkUsed"', 'id="tkBudget"', 'id="tkPct"',
                  'id="tkBar"', 'id="tkSplit"', "function setTokenCard(p)",
                  "function resetTokenCard()", 'case "usage":'):
        assert token not in html, f"token 计量条已要求移除，但仍残留 {token}"
    # 只移除视觉计量，不让后端 usage 事件和预算保护一起消失。
    code = (__import__("pathlib").Path(__file__).resolve().parents[1]
            / "src" / "internal" / "agent" / "agent.go").read_text(encoding="utf-8")
    assert 'pyjson.F("usage"' in code, "后端仍要记录真实 usage"
    actions = (__import__("pathlib").Path(__file__).resolve().parents[1]
               / "src" / "internal" / "agent" / "actions.go").read_text(encoding="utf-8")
    assert '"prompt_tokens"' in actions and '"completion_tokens"' in actions, (
        "usage 要拆出 prompt/completion 两个数")


def test_template_deploy_lets_user_choose_path():
    """用户问的"模板部署能不能自己选路径"：能 —— 卡片上给目录输入，并真的提交出去。"""
    html = _html()
    assert 'id="tplDir"' in html, "模板部署卡要有目录输入"
    assert "t.default_root" in html, "要预填默认工作区"
    assert "deploy_dir: pickedDir," in html, "要把用户选的目录提交给后端"
    # `/api/templates` 要给每个模板算默认目录 —— 锚点是 **Go 实现**
    # （handler 把 `deps.Templates()` 的行原样发出 ⇒ 判据打在装配侧的 `default_root` 键上）。
    root = __import__("pathlib").Path(__file__).resolve().parents[1]
    code = (root / "src" / "internal" / "httpapi" / "httpapi.go").read_text(encoding="utf-8")
    assert "default_root" in code, "/api/templates 的每一行要带 default_root"

# ── v0.56.30：用户报的两条界面问题 ──────────────────────────────────────────

def test_list_setting_is_a_real_list_editor():
    """「容器镜像加速源只显示一个」：后端本来就是 list（多个源会按顺序尝试），
    界面却把它渲染成**一个逗号分隔的文本框** —— 用户看不出能填多个、也不知道分隔符。

    这条钉死：list 类型必须走**列表编辑器**（每行一项 + 增删 + 调序 + 自带 collect）。
    """
    html = _html()
    # 断言要对齐**代码里的写法**（这些是 JS 里赋的 className，不是 HTML 属性）
    for token in ("function _listEditor(", 'wrap.className = "list-editor"',
                  'row.className = "list-row"', '"list-rows"', "添加一项",
                  "collect = () => Array.from(new Set(read()))",
                  ".list-editor .list-row input"):
        assert token in html, f"列表编辑器缺 {token}"
    assert 'item.kind === "list" && S.setEditors[item.path]' in html, \
        "采集时要走编辑器自己的 collect（否则又会退化成逗号拆分）"
    assert 'el.value.split(",").map(s => s.trim())' not in html, "旧的逗号拆分必须删掉"
    # 顺序有意义：镜像源是按顺序尝试的，编辑器要能调序
    assert "上移（越靠前越优先）" in html and "insertBefore(row, prev)" in html


def test_delete_confirmations_use_anchored_bubbles_not_page_dialogs():
    """删除配置项与会话时要贴着触发按钮确认，不占主界面，也不能退回归属不明的原生弹窗。"""
    html = _html()
    css = _css()
    for token in ("function showConfirmPop(", 'className = "confirm-pop"',
                  'pop.setAttribute("role", "dialog")',
                  'document.addEventListener("keydown", _confirmKey, true)',
                  "const rect = anchor.getBoundingClientRect()"):
        assert token in html, f"确认气泡缺 {token}"
    assert ".confirm-pop {" in css and "position: fixed" in css
    assert "right: var(--arrow-right, 18px)" in css, \
        "尖角要按气泡右边界到按钮中心的距离定位"
    assert "const anchorCenter = rect.left + rect.width / 2;" in html, \
        "先算触发按钮中心的视口坐标"
    assert "const arrowRight = Math.max(0, Math.min(box.width - 10, " \
           "box.width - (anchorCenter - left) - 5));" in html, \
        "最右侧按钮的尖角要能贴到气泡边缘，同时不越界"
    assert 'pop.style.setProperty("--arrow-right", arrowRight + "px");' in html
    assert "top: auto; bottom: -6px; transform: rotate(225deg);" in css, \
        "气泡在按钮上方时，尖角要向下指向按钮"
    assert "top: -6px; bottom: auto; transform: rotate(45deg);" in css, \
        "气泡在按钮下方时，尖角要向上指向按钮"
    assert 'showConfirmPop(del, {' in html
    assert 'showConfirmPop(anchor, {' in html
    assert "if (!confirm(`删除会话记录" not in html


def test_history_actions_report_through_sidebar_not_the_deployment_thread():
    """删除/清理会话属于侧栏操作，结果不能写成部署对话里的常驻提示。"""
    html = _html()
    css = _css()
    assert ".side-feedback {" in css and "position: fixed" in css and "left: 14px" in css
    feedback = _fn_body(html, "showSideFeedback")
    for token in ('className = "side-feedback"', 'setAttribute("role", "status")',
                  "setTimeout(() => box.remove(), 3200)"):
        assert token in feedback, f"侧栏反馈缺少 {token}"
    for fn in ("deleteSession", "gcSessions"):
        body = _fn_body(html, fn)
        assert "showSideFeedback(" in body, f"{fn} 要用侧栏反馈"
        assert "addNotice(" not in body, f"{fn} 不许把操作结果写进部署对话"
    assert "onError: message => showSideFeedback(message, \"err\")" in html, \
        "会话删除失败时也不许回落到部署对话提示"


def test_deploy_report_is_structured_not_one_blob():
    """「部署成功后的内容需要好好排版而不是直接摞列到一个卡片中」：
    结果卡要分区 —— 状态头 + 关键事实表 + 可折叠证据 + 动作按钮组。"""
    html = _html()
    assert 'class="facts"' in html and ".report .facts {" in html, "要有「关键事实」两列表格"
    assert 'details class="evidence"' in html or 'details.evidence' in html, "证据区要可折叠"
    assert "验证证据（" in html
    # v0.56.52：按钮文字随端点数变（多服务时"打开 后端 / 打开 前端"），单端点仍是「打开应用」
    # v0.56.83（用户报的「成功卡会同时显示两个『打开 yudao』」）：多入口时文字**必须带端口**。
    # 成因（一手现场）：`sessions/s01f46761e7/access_points.json` 两条入口的 `label` 都是空串 ⇒
    # `endpointLabel` 双双回落成项目名 ⇒ 两个按钮都叫「打开 yudao」。
    assert "openButtonText(point, info.name, info.points.length)" in html, \
        "成功且有可访问端点时要给「打开应用」（多入口时文字要带端口）"
    assert 'return suffix ? `打开 ${suffix}` : "打开应用"' in html, "单端点仍是「打开应用」"
    assert "[named, port > 0 ? String(port) : \"\"]" in html, \
        "多入口时按钮文字必须带端口（否则两条空 label 的入口会长得一模一样）"
    # 同一个 url/端口不许画两个按钮（"两个同名按钮"不管成因是什么都不该出现）
    assert "function dedupeEndpoints(points)" in html, "入口必须去重（同一 url/端口只留一个）"
    assert "return dedupeEndpoints(orderAccessPoints(list))" in html, \
        "`accessPoints` 的返回值要去重"
    assert "return dedupeEndpoints(fallback)" in html, "老记录（只有 ports）那一路也要去重"
    # 事实表里不许编数据：缺的项要被过滤掉
    assert ".filter(([, v]) => v)" in html, "没有值的行不该显示"


def test_report_card_uses_real_urls_not_service_labels():
    """**用户报的**：「本地部署成功后的卡片访问地址不正确 —— 后端 localhost:8080、前端
    localhost:9527，卡片里却是 local:8080、frontend:9527，打开应用也点不开」。

    `health_targets` 是 `<服务标签>:<端口>`（compose 服务名 / 本地形态下的子目录名），
    **不是地址** —— 界面必须用后端给的 `endpoints`（带真 url），老会话退回主端口 + localhost。
    """
    html = _html()
    assert "function accessPoints(proj)" in html, "地址要有单独口径（后端 endpoints 优先）"
    assert '["访问地址", urls.join("、")]' in html, "访问地址必须是真 URL 列表"
    assert "http://localhost:${port}" in html, "老会话（没 endpoints）退回主端口 + localhost"
    assert '"http://" + info.targets[0]' not in html, \
        "不许再把服务标签当主机名拼 http://（这正是 local:8080 的来源）"
    assert '["健康目标", targets.join("、")]' in html, \
        "没有宿主地址时（k8s/systemd）如实列「健康目标」，不伪装成地址"


def test_my_projects_shows_port_conflicts():
    """**用户报的**：「两个项目端口重合的冲突问题需要解决，在我的项目页面能明显发现」。

    真机现场：`test`（8080/9527）与 `test2`（8080/5173）都登记了 8080，界面上一个字都不提。
    """
    html = _html()
    assert "function conflictText(row)" in html, "冲突要有单独口径（后端 conflicts）"
    assert '["⚠ 端口冲突", conflictText(it)]' in html, "抽屉要有一行红字冲突"
    assert "dep-conflict" in html and ".dep-conflict {" in html, "列表行要有明显的冲突样式"
    assert "⚠ 端口冲突</span>" in html, "列表行标题上要有冲突标签"
    assert "看谁占着端口" in html, "要能接着看「谁占着」（复用 blockers/stop-holders）"
    assert "function deployedEndpoints(row)" in html, "多端口项目的「访问地址」要列全"
    # v0.56.53（用户报的「起了 test，test2 也显示运行中、按钮变成停止」）：
    # "端口被别的项目占着"必须是独立状态（按钮才不会变成「停止」）
    assert 'conflict: { dot: "⚠", cls: "block", text: "端口被占用" }' in html, \
        "冲突要独立成一种状态，不能混进「运行中」"
    assert 'const running = (row.status || {}).state === "running";' in html, \
        "冲突行的主按钮必须是「启动」（它没在跑）"


def test_project_facts_retracts_stale_intake_warning():
    """**用户问的**：「会话开头那句『未识别到 docker-compose.yml…』是残留还是设计」。

    它是**接入那一刻的实况**（真机会话里目录当时还是空的，代码是会话中才 clone 进去的），
    项目就位后必须能被撤掉 —— 以前 `facts_of` 不带 warnings，那句就永远挂着。
    """
    html = _html()
    assert "merged.warnings" in html or "p.warnings" in html, "刷新后的事实要带 warnings"
    assert "已不成立" in html, "要明确告诉用户那句旧话不再成立"
    assert ".notice.ok {" in html, "更正用绿字（不是又一条 ⚠）"

def test_remote_card_offers_bootstrap_toggle():
    """v0.56.33：远端没装引擎时，**目标卡片上**就要能看到「首次推送」开关与分发包。

    原来只有远程会话页里有这个开关（`#rsBootstrap`），要"部署到这台"进去才发现 ——
    用户要求把它摆到目标卡片上。
    """
    html = _html()
    for token in ('class="rm-push off"', "rm-push-ck", "远端还没装引擎：进入会话时先推送分发包",
                  ".rm-push.off { display: none; }",
                  '_rmState.bundle = rb.ok ? await rb.json() : {}'):
        assert token in html, f"目标卡片缺 {token}"
    # 勾选状态要带进会话页（否则卡片上勾了、会话里没勾）
    assert "startRemoteDeploy(row.name, location, { bootstrap: ck ? ck.checked : true })" in html
    assert "function openRemoteSession(name, location, opts)" in html
    assert 'if ($("rsBootstrap")) $("rsBootstrap").checked = !(opts && opts.bootstrap === false);' \
        in html

def test_my_projects_view_is_wired():
    """v0.56.34（用户要的）：「我的项目」独立一页 —— 部署过的项目要能持久化并在界面里管理。

    要点：侧栏有入口、视图进 VIEWS、走 v1() 调 `/deployed`、列表带**现算状态**、
    行内能启动/停止/重启/看日志/移除登记（移除只摘登记，说明里写清不动容器）。
    """
    html = _html()
    for token in ('id="deployed"', "deployed: { ids:", 'id="navDeployed"',
                  "function openDeployed()", "function loadDeployed()",
                  "function deployedAction(", "function deployedLogs(",
                  'v1("/deployed")', "/deployed/${encodeURIComponent(row.id)}/"):
        assert token in html, f"我的项目页缺 {token}"
    for label in ("启动", "停止", "重启", "日志", "移除登记"):
        assert f'"{label}"' in html or f"mk(\"{label}\"" in html, f"缺操作按钮 {label}"
    assert "只从「我的项目」里移除登记（不动容器与文件）" in html, "移除要说明只摘登记"
    assert "DEP_STATUS" in html and "state" in html, "状态要按现算结果渲染"

def test_my_projects_detail_drawer_and_redeploy():
    """v0.56.40（第 4 件下半）：列表之外要有**详情抽屉**与**重新部署**。

    设计取舍要钉住：重新部署**不新造后端接口** —— 复用 `/api/ask`（把工程目录当 location
    再走一遍部署流程）；远程目标上的项目**不代发** start/stop（本页不假装能操作远端），
    详情里如实说明。这些都是"别让人点了没反应/以为做了"的具体体现。
    """
    html = _html()
    for token in ('id="depDrawer"', 'id="depBackdrop"', "function openDeployedDrawer(",
                  "function closeDeployedDrawer(", "function redeploy(",
                  'mk("详情", "ghost"', 'mk(proj, "重新部署", "primary"',
                  'id="depDrawerTitle"'):
        assert token in html, f"缺 {token}"
    assert "await submitAsk(text, {})" in html, "重新部署要走既有部署流程（/api/ask）"
    assert "沿用上次的方式" in html
    assert "远程目标" in html and "本页不代发" in html, "远程目标不许假装能代操作"
    assert 'if (!it.target) {' in html, "远程目标不显示本地 start/stop 按钮"
    assert "closeDeployedDrawer(); showView(\"chat\");" in html, "离开页面要收起抽屉"


def test_my_projects_can_stop_and_delete_the_folder():
    """v0.56.42（用户报的「项目文件夹除非重启否则删不掉」）：界面必须真的给得出这两步。

    根因：后台服务以工程目录为 cwd 一直在跑（Windows 不允许删除任何进程的当前目录），
    而以前的界面只有「移除登记」（不动文件、不停进程）。所以钉住：

    - 「停干净」走 `down`（compose down + 停登记的后台进程），不是只 `stop`；
    - 「停止并删除目录」= 先查占用者（`/blockers`）→ 明确确认 → `?purge=1` 才动文件；
    - 删不掉时把占用者念出来（不许只甩 `WinError 32`）；
    - 会话结束时告知"后台服务仍在跑"（否则用户永远不知道是谁占着目录）。
    """
    html = _html()
    for token in ("function deployedPurge(", 'mk(svc, "停干净"', 'mk(danger, "停止并删除目录"',
                  "/blockers", "?purge=1", "holders", "无需重启"):
        assert token in html, f"缺 {token}"
    assert 'action === "down"' in html or '"down"' in html, "停干净要用 down"
    assert "只从「我的项目」里移除登记（不动容器与文件）" in html, "移除登记的语义不能被改掉"
    assert "background_pids" in html, "会话结束要提示仍在跑的后台服务"
    assert "删除工程目录" in html and "不可恢复" in html, "破坏性操作必须说清后果"


def test_success_card_is_one_section_per_line_and_selectable():
    """v0.56.42（用户要的排版 + 选择复制）：成功卡必须是「【键】：值」一段一行。

    为什么换掉两列 grid：grid 的 DOM 顺序是 k1,k2,k3…v1,v2,v3，鼠标跨行选中复制出来是
    "标签一堆 + 值一堆"，读不成句；用户要的是能**原生选中/复制**的整段文本。
    同时钉住"别再识别不出来"：取值链要有终局事实（p.project）与「重新识别」兜底。
    """
    html = _html()
    css = _css()
    for token in ("function reportFacts(", "function _repLine(", "【${label}】：",
                  "复制这一行", "复制全部", "重新识别", "/api/v1/detect",
                  "user-select: text", 'case "project_facts":'):
        assert token in html, f"成功卡缺 {token}"
    assert ".report .facts .k" not in css, "旧的 k/v 两列样式要清掉"
    facts_rule = css[css.index(".report .facts {"):css.index(".report details.evidence")]
    assert "grid" not in facts_rule, "事实区不许再用 grid（跨行选中复制会错乱）"
    assert "user-select: text" in facts_rule, "事实区必须允许原生选择"
    assert "const proj = Object.assign({}, S.project || {}, (p && p.project) || {})" in html, \
        "事实取值链必须优先用终局回报里的 project（刷新/历史打开才有得显示）"
    assert '"unknown"' in html, "缺值要显示占位而不是整行消失"


# ── v0.56.196（用户 m02385 第 2 条 · 方案 A）：成功卡重排 ──────────────────
# 用户原话：「截图中的最终部署成功卡需不需要重新排版，我个人认为需要重新设计，某些功能仍存在
# 其意义但是表现形式之类的需要重新设计」。一手现场（会话 s9f05720ef3）那张卡上：8080
# (phpMyAdmin) / 8081 (Redis Commander) / 13306 (MySQL) 三个「打开…」并排，**三个都不该长一样**
# —— 前两个是网页，第三个点开是乱码；下面还平铺 9 行【键】：值 + 9 个 ⧉ 复制按钮。


def test_protocol_ports_never_become_open_buttons():
    """协议端口（MySQL / Redis）**绝不做成按钮** —— 点开是乱码，用户会以为产品坏了。

    分层判据必须同时认两件事（缺一条就会漏）：
    ① 引擎给的 `kind === "infra"`；
    ② 服务标签命中基础设施表（`isInfraService`）—— 但**前端类例外**：
       phpMyAdmin 的 8080 标签不命中基础设施表，Redis Commander 的 8081 在 `frontendPorts` 里，
       把它们误判成协议端口等于把唯一能点的入口拿掉。
    标签还要能从 `health_targets` 按端口**补回来**：`access_points` 是"真探通过"才进来的，
    那一层可能没有 label（根因 A：项目起跑时目录是空的，采集器没有种子）。
    """
    html = _html()
    split = _fn_body(html, "splitAccessPoints")
    assert 'String((point && point.kind) || "") === "infra"' in split, \
        "引擎判成基础设施的端口必须是协议端口"
    assert "isInfraService(label)" in split, "标签命中基础设施表也要判成协议端口"
    assert "!isFrontendPoint(point)" in split, \
        "前端类端口不许被标签判据抢走（8080 的 phpMyAdmin 是唯一能点的入口）"
    assert "labelForPort(point && point.port, targets)" in split, \
        "标签缺失时要按端口从 health_targets 反查（否则 13306 认不出是 mysql）"
    # 按钮只从 openPoints 来；协议端口只出文本
    card = _fn_body(html, "reportCard")
    assert "for (const point of openable)" in card, "按钮只能来自 openPoints（且只在成功档）"
    assert "const openable = ok ? info.openPoints : [];" in card, \
        "失败档不许把没探通过的端点做成按钮（那是在承诺一个可能打不开的地址）"
    assert "for (const point of info.points)" not in card, \
        "不许再对 info.points 全量画按钮（那正是 13306 变成「打开 API 13306」的那一行）"
    assert "protocolPortsText(protocolOnly)" in card, "协议端口要出一行文字"
    assert "协议端口，不能在浏览器里打开" in card, "那行文字要说明为什么不能点"


def test_success_card_is_layered_not_a_wall_of_key_value_lines():
    """成功卡分三层：**入口 → 事实 chips → 全量事实折叠**；摘要默认 3 行。

    为什么：9 行平级文本让"能不能打开"和"镜像是什么"同等重要，用户得自己找重点。
    但**一行都不许丢** —— 全部事实仍在折叠里（`_repLine` / 「复制这一行」照旧），
    因为那是排查时唯一能整段复制走的东西。
    """
    html = _html()
    card = _fn_body(html, "reportCard")
    # 头部一行：状态点 + 结论 + 项目名；第二行一句人话
    assert 'head.className = "head"' in card and '<span class="dot"></span>' in card, \
        "头部要有一个状态点（成功/失败靠颜色区分，不再只靠字）"
    assert "subBits.join" in card and "用时 ${info.elapsed}" in card, \
        "第二行要是一句人话（N 个服务 · 用时），不是又一行【键】：值"
    # 事实区：屏幕上两行 chips，全量折叠
    assert "_repChips(info)" in card, "屏幕上只露两行 chips"
    assert 'all.className = "facts-all"' in card, "9 行事实要收进「全部事实」折叠"
    assert "for (const [label, value] of info.list)" in card, \
        "折叠里必须是**完整**的 info.list（一行都不许丢）"
    chips = _fn_body(html, "_repChips")
    assert '[["技术栈", info.stackText], ["镜像", info.imageText]]' in chips, \
        "第 1 行 chips 是技术栈 / 镜像"
    assert '[["部署目录", info.root], ["会话", sessionId || S.session || ""]]' in chips, \
        "第 2 行 chips 是目录 / 会话（历史卡要能传自己的 id）"
    # 摘要折叠 3 行
    assert 'sum.className = "summary clamp"' in card, "摘要默认折叠到 3 行"
    assert "展开全部摘要" in card and "收起摘要" in card, "要有展开/收起"
    assert ".report .summary.clamp {" in _css() and "-webkit-line-clamp: 3" in _css(), \
        "折叠靠 line-clamp（纯 CSS 截断，不改 DOM）"
    # ⚠ 摘要没超过 3 行时按钮不许露（否则是一个点了没反应的按钮）
    assert "sum.scrollHeight > sum.clientHeight" in card, \
        "画完要量一次：不溢出就不露「展开」按钮"


def test_history_card_wears_the_same_layers_as_the_live_card():
    """历史卡与实时成功卡**长得一样**（同一套 chips / 全量事实折叠）。

    以前两张卡是两套写法：实时的 9 行、历史的 7 行（还各自 filter 掉不同的键），
    同一份事实在两个地方长得不一样。现在结构共用，只有"会话"那一格要传历史行自己的 id。
    """
    html = _html()
    assert "_repChips(histInfo, row.id)" in html, \
        "历史卡的「会话」必须是这一行的 id，不是当前会话 S.session"
    assert 'allFacts.className = "facts-all"' in html, "历史卡也要有「全部事实」折叠"


def test_human_elapsed_reads_as_minutes_not_seconds():
    """「用时」要是人话：一次真部署跑 4 分多钟，以前头部写「252 秒」。"""
    html = _html()
    body = _fn_body(html, "_humanElapsed")
    assert "if (total < 60) return total + \" 秒\";" in body
    assert "分 \" + sec + \" 秒\"" in body, "超过 1 分钟要写成「N 分 M 秒」"
    assert "小时" in body, "超过 1 小时要写成「N 小时 M 分」"
    assert "_humanElapsed(S.startedAt)" in html, "卡片那一行读的就是它"

def test_history_session_renders_facts_too():
    """从历史打开也要有事实（服务端 /api/sessions/{id} 会读落库事实或现场重识别）。"""
    html = _html()
    assert "d.result && d.result.project" in html, "历史会话要拉取项目事实"
    assert 'factsBox.className = "facts"' in html, "历史卡也要用同一套【键】：值"


# ── v0.56.57：侧栏分「进行中 / 历史」+ 点进行中的会话=切回实时 + 回放不再被当成"在跑" ──
# 用户原话（两条）：
# ① 「当前会话进行时点到其他页面，再点回自然语言页面会显示停止当前会话或后台运行当前会话
#    开新会话，我认为不如侧边栏改为正在进行中的会话和历史会话两种，然后历史会话折叠起来
#    不浪费空间，想查看则手动展开，正在进行中的会话即可做成支持多会话并行运行的，并且点击
#    返回时不再是像历史会话那样只能看回放，而且显示与当前正在运行中的会话相同的页面
#    （即可以实时展开查看调用的工具的输出内容）」；
# ② 「点击历史会话再点进自然语言也会误弹出当前有会话正在运行的问题」。

def _visible_text(chunk: str) -> str:
    """剥掉 JS / HTML 注释，只留**用户看得见的字**。

    v0.56.190 起有几处文案判据（"这句冗余话删了没有"）：旧句子会原样出现在解释"为什么删"
    的注释里，直接 `in html` 会假红。这里只做一件事：把 `/* … */` 与行尾 `// …` 去掉。
    （不追求严格解析 —— 断言的目标句里都不含引号里的斜杠。）
    """
    out = []
    for line in chunk.splitlines():
        text = line.split("//")[0] if line.lstrip().startswith("//") else line
        out.append(text)
    joined = "\n".join(out)
    while "/*" in joined and "*/" in joined:
        head, _, rest = joined.partition("/*")
        _, _, tail = rest.partition("*/")
        joined = head + tail
    # ⚠ v0.56.193：HTML 注释（`<!-- … -->`）同样看不见 —— 删掉的 markup 会在那里
    # 留下一段"为什么删"的说明（那是纪律）。不剥它，任何"这个按钮没了"的断言都假红。
    while "<!--" in joined and "-->" in joined:
        head, _, rest = joined.partition("<!--")
        _, _, tail = rest.partition("-->")
        joined = head + tail
    return joined


def _fn_body(html: str, name: str) -> str:
    """取一个函数的函数体源码切片（从这个 `function <name>(` 到下一个顶层 `function `）。

    ⚠ v0.56.71：结尾锚点必须**同时**认 `\\nfunction ` 与 `\\nasync function ` ——
    否则 `async function` 那一行不算边界，切片会一直吃到下一个**同步**函数里
    （P4 的 `runHealthCheck` 就是这么把 `attachAnotherRepo` 的 `/api/sessions` 卷进来的 ⇒ 假红）。
    """
    start = html.index("function " + name + "(")
    ends = [pos for pos in (html.find("\nfunction ", start + 1),
                            html.find("\nasync function ", start + 1)) if pos != -1]
    return html[start:min(ends) if ends else len(html)]


def test_sidebar_splits_live_and_history():
    """侧栏必须分两栏：进行中（点进去是实时视图）+ 历史（默认折叠、class 折叠）。"""
    html = _html()
    for token in ('id="liveSec"', 'id="live"', 'id="liveCount"', 'id="histToggle"',
                  "function renderSessionLists(", "function sessionItem(",
                  "function resumeLive(", "function toggleHistory(",
                  "function setHistoryCollapsed("):
        assert token in html, f"侧栏分栏缺 {token}"
    # 分类依据是后端给的 `running`（`internal/web/sessions.go` 现算），不是前端猜的
    assert "const list = rows || [];" in html, "行数组要先归一化（v0.56.68：本地占位行要并进来）"
    assert "list.filter(r => r.running)" in html, "进行中一栏要按 running 过滤"
    assert "list.filter(r => !r.running)" in html, "历史一栏要按 !running 过滤"
    # 折叠用 class（视图互斥守卫禁止在 showView 之外写 `.hidden =`）
    assert 'class="history collapsed" id="history"' in html, "历史默认折叠（class，不是 hidden）"
    assert 'classList.toggle("collapsed"' in html, "折叠要切 class"
    assert ".history.collapsed { display: none; }" in _css(), "缺 .history.collapsed 样式"
    assert ".side-sec.empty { display: none; }" in _css(), "进行中为空时要把整栏收掉"


def test_sidebar_version_stays_at_the_bottom_when_history_changes_height():
    """版本号是侧栏锚点，不能随进行中/历史列表的展开折叠上下漂移。"""
    html = _html()
    css = _css()
    sidebar = html[html.index('<aside class="sidebar"'):html.index("</aside>", html.index('<aside class="sidebar"'))]
    scroll = sidebar.index('class="side-scroll"')
    version = sidebar.index('<div class="side-foot">v<span id="verText">')
    assert scroll < version, "可滚动的会话区必须在版本号之前"
    assert "</div>\n    <div class=\"side-foot\">v<span id=\"verText\">" in sidebar, \
        "版本号要留在会话滚动区之外"
    assert ".side-scroll { flex: 1; overflow-y: auto;" in css, "会话区要独立滚动"
    assert ".sidebar > .side-foot { flex: none; margin-top: auto; }" in css, \
        "版本号要固定在侧栏底部"


def test_live_session_click_reconnects_realtime():
    """点「进行中」的行 = 重连它的**实时**视图（不是回放）。

    ⚠ v0.56.73 **改口径**（用户要的「点回来一模一样」）：这条守卫原来把"先 `clearThread` 再
    `attachSession`"冻成契约 —— 实测那正是"切回来一片空白 / 要等很久才出内容"的病根
    （`clearThread` 把对话区扔掉，切回来只能靠事件队列重放重建，而准备阶段引擎一帧都不推）。
    现在：**不许 clearThread**，`attachSession` 会用本地视图快照把内容**原样贴回**、游标续传。
    """
    html = _html()
    body = _fn_body(html, "resumeLive")
    assert "clearThread({" not in body, \
        "resumeLive 不许再 clearThread（v0.56.73 起改成「贴回快照」，见 test_switch_back_restores_the_view_verbatim）"
    assert "attachSession(row.id" in body, "resumeLive 要复用 attachSession（贴回快照 + 续游标 + 重连）"
    # 行点击的分派：live → resumeLive；历史 → openHistory（只读）
    item = _fn_body(html, "sessionItem")
    assert "if (live) resumeLive(row); else openHistory(row);" in item, "两类的点击语义要分开"
    # ⚠ v0.56.68：原来这里只钉了"attachSession 里有 loadHistory()"——**假绿源**：
    # 那句在 v0.56.57 就已经存在，可"新会话立刻出现在进行中"仍然不成立，因为
    # ① 引擎落库前 `/api/sessions` 压根没有这条会话（库行要等 Agent 循环进门）；
    # ② 刷新只在若干离散时点发生。真正的判据移到下面那条（钉**顺序与时机**）。
    attach = _fn_body(html, "attachSession")
    assert "loadHistory()" in attach, "attachSession 之后要刷侧栏"


def test_live_session_is_pinned_locally_before_engine_writes_row():
    """v0.56.68（用户第 1 条）：「进行中的会话立刻可见 + 点进历史还能回来」。

    用户原话：「在部署过程中，左侧历史对话上边并没有出现进行中的会话，这导致如果我点进
    历史会话中就再也找不到目前正在进行中的会话了」。

    根因不是"少调一次 loadHistory"（v0.56.57 已经调了 —— 上面那条守卫当时只钉了"调用存在"，
    所以是**假绿**），而是：`/api/sessions` 的「进行中」是在**库行之上**现算的
    （`internal/web/sessions.go:250-280`），而库行要等 Agent 循环进门才写
    （`internal/agent/agent.go:267`）——它前面压着 `PrepareProject`/环境采集/依赖编排/bringup 自检
    （`internal/web/run.go:151-229`），**可能几十秒**。这段时间服务端列表里没有它，
    而 `openHistory()` 会把 `S.session` 换成历史 id ⇒ 回程入口（侧栏「进行中」那一行）不存在。

    所以这一条钉死的是**时机与顺序**，不是"有没有这句调用"：
    ① 三条创建路径都汇到 `attachSession` ⇒ 它必须**先**本地钉一行、再刷列表；
    ② 本地占位行必须真的并进「进行中」那一栏，并且**按 session_id 去重**（不许出现两行）；
    ③ `session_created`（引擎落库之后发的）要触发一次刷新；
    ④ 会话期间有轻节拍兜底、结束后停表并摘掉占位行。
    """
    html = _html()
    attach = _fn_body(html, "attachSession")
    assert "markLocalSession(sessionId, location)" in attach, \
        "attachSession 必须把刚建的会话本地钉住（三条创建路径都汇到这里）"
    assert "startSessionListWatch()" in attach, "会话期间要有轻节拍兜底"
    assert attach.index("markLocalSession") < attach.index("loadHistory()"), \
        "顺序不能反：先钉住、再刷列表（否则第一次刷还是看不到它）"
    # v0.56.193：**只剩一条创建路径**（/api/ask）。高级区那条直调 POST /api/sessions 的旁路
    # 连同输入框上面那两档一起删了 ⇒ 这里只钉剩下这条，并反过来把老形状钉死。
    assert "attachSession(data.session_id, data.mission," in html, "自然语言那条路要带 location"
    assert "forced ===" not in html, \
        "高级档（对话/直接部署）在 v0.56.193 已删：代码里不该再有 forced 这个档位判断"

    # ② 占位行并进「进行中」+ 去重（同一个 session_id 只出现一行）
    render = _fn_body(html, "renderSessionLists")
    assert "S.localSessions = S.localSessions.filter(r => !byId[r.id])" in render, \
        "落库之后要让位给服务端那行（按 session_id 去重）"
    assert "S.localSessions.concat(list.filter(r => r.running))" in render, \
        "本地占位行必须并进「进行中」那一栏"
    assert 'sec.classList.toggle("empty", liveRows.length === 0)' in render, \
        "占位行也算数：进行中非空时不许把整栏收掉"
    item = _fn_body(html, "sessionItem")
    assert "当前" in item, "要标出'哪一个是我此刻正在看的'（§5 Q6）"
    assert "正在启动…" in item, "占位行要如实写'正在启动…'，不许假装成某个状态"

    # ③④ 事件与节拍
    ev = _fn_body(html, "handleEvent")
    assert 'case "session_created":' in ev, "引擎落库后那条事件要接住"
    created = ev[ev.index('case "session_created":'):ev.index('case "session_done":')]
    assert "loadHistory()" in created, "session_created 要刷一次侧栏"
    done = ev[ev.index('case "session_done":'):]
    assert "dropLocalSession(S.session)" in done, "结束后占位行要摘掉（不许留个幽灵'进行中'）"
    assert "stopSessionListWatch()" in done, "结束后要停表"
    tick = _fn_body(html, "startSessionListWatch")
    assert "if (!S.session || S.done) { stopSessionListWatch(); return; }" in tick, \
        "轻节拍要'就绪即停'（照 startContainerEnvWatch）"
    assert "SESSION_LIST_POLL_MS = 4000" in html, "间隔取 3–5 s（自检可能几十秒）"


def test_history_replay_is_not_mistaken_for_running():
    """问题 7 根因：`replay()` 先 `clearThread()`（把 browse/done 清成 false）再赋 session
    ⇒ 一个**已结束**的会话被 `runningSession()` 当成在跑，下次点「自然语言」就误弹对话框。"""
    html = _html()
    body = _fn_body(html, "replay")
    assert "S.browse = true" in body, "回放要标成只读浏览（browse）"
    assert "S.done = true" in body, "回放的是已结束会话，done 必须为真"
    assert body.index("clearThread()") < body.index("S.browse = true"), \
        "顺序：clearThread 会清掉这两个标志，所以必须在它**之后**补"
    # 同一条文案的第二个触发点：点历史会话时不该再拦
    hist = _fn_body(html, "openHistory")
    assert "guardRunning(" not in hist, "看历史会话不许再弹「当前有会话正在运行」"
    assert "runningSession()" in hist, "改成不打断的一句提示（另一个会话在跑时告诉用户去哪切回）"


def test_natural_language_entry_returns_to_live_session():
    """点「自然语言」= 回来看这个会话 ⇒ 在跑就直接切回实时视图，不再弹对话框。"""
    html = _html()
    body = _fn_body(html, "onEntryClick")
    assert 'guardRunning("开始新对话")' not in body, \
        "点自然语言不该再弹「停止当前会话 / 后台继续」"
    assert 'showView("chat")' in body, "有会话在跑时要切回对话视图（不 clearThread）"
    # 但"起新任务"那条路仍然要问（在跑时用户还能选"后台继续、同时开始"）
    send = _fn_body(html, "send")
    assert 'guardRunning("新任务")' in send, "send() 仍要守（那条路才是「起新任务」）"


# ── v0.56.58：提示 vs 警告（用户报的第 5 条）────────────────────────────────
# 用户原话：「部署前的两个提示（1.项目目录为空 2.接入时无法识别部署形态）是属于提示类的，
# 并不属于警告，那个标志是警告的」。

_WARN_SOURCES = ("src/internal/intake/discover.go", "src/internal/web/askhelpers.go", "src/internal/web/ask.go")

# 后端 `warnings` 里**确实是警告**的那些（按"独特片段"匹配，不是整句）。
# 依据：`handoff/PLAN-8-issues-2026-09-24.md` §3.3 的分级表（逐条读过语义）。
_MUST_WARN = (
    "未识别到 docker-compose.yml",
    "内置模板都是容器形态",
    "容器环境未就绪",
    "我的项目」登记失败",
    "疑似纯库项目",
    "检测到 systemd 部署目录但未发现",
    "检测到 helm/k8s 部署但未解析出工作负载",
    "目录无法读取",
)

_CJK = re.compile(r"[\u4e00-\u9fff]")


def _info_prefixes(html: str) -> list:
    """从界面里抠出 `NOTICE_INFO_PREFIXES` 那张表（它是分级判据的**唯一**来源）。"""
    start = html.index("const NOTICE_INFO_PREFIXES = [")
    end = html.index("];", start)
    return re.findall(r'"([^"]+)"', html[start:end])


def _warn_groups() -> list:
    """扫出"往 warnings 里塞文案"的语句组 → [(文件:行, 该组里所有中文字面量拼起来)]。

    取"这一行 + 后两行"：Go 侧常见多行拼接（`append(warnings, "…"+` 换行继续）。
    """
    root = Path(__file__).resolve().parents[1]
    groups = []
    for rel in _WARN_SOURCES:
        lines = (root / rel).read_text(encoding="utf-8").splitlines()
        for index, line in enumerate(lines):
            if line.lstrip().startswith("//"):        # 注释里的"不像项目"不是文案
                continue
            if "warn" not in line.lower() or '"' not in line:
                continue
            piece = " ".join(lines[index:index + 3])
            literals = [lit for lit in re.findall(r'"([^"]*)"', piece) if _CJK.search(lit)]
            if literals:
                groups.append((f"{rel}:{index + 1}", " ".join(literals)))
    return groups


def _notice_kind(prefixes: list, text: str) -> str:
    """界面 `noticeKind()` 的 Python 对位（判据同源：**包含**即算）。"""
    return "" if any(p in text for p in prefixes) else "warn"


def test_notice_severity_table_matches_backend_warnings():
    """分级表与 Go 侧 warning 文案**两侧对账**（改文案忘了分级 / 表里留孤儿前缀，都要红）。"""
    html = _html()
    prefixes = _info_prefixes(html)
    assert len(prefixes) >= 8, f"分级表太小了（{len(prefixes)} 条）—— 是不是被误删了？"
    # 用户点名的两条必须是"提示"
    for text in ("项目目录为空（还没有项目文件）",
                 "目录还是空的（还没有项目文件）：接入时无法识别部署形态，代码就位后会自动重新识别"):
        assert _notice_kind(prefixes, text) == "", f"这两条用户点名是**提示**：{text}"
    # 方向 A：每个 warning 语句组都必须被分过级（要么在表里、要么在 _MUST_WARN 里）
    unclassified = []
    for where, text in _warn_groups():
        if _notice_kind(prefixes, text) == "":
            continue
        if any(marker in text for marker in _MUST_WARN):
            continue
        unclassified.append(f"{where}: {text[:90]}")
    assert not unclassified, (
        "这些 warning 文案既不在界面分级表里、也不在测试的 _MUST_WARN 表里"
        "（**新增一条 warning 时要显式选一边**）：\n  " + "\n  ".join(unclassified))
    # 方向 B：表里每条前缀都得在 Go 源码里有出处（防"改了文案、表里留孤儿"）
    root = Path(__file__).resolve().parents[1]
    backend = "\n".join((root / rel).read_text(encoding="utf-8") for rel in _WARN_SOURCES)
    orphans = [p for p in prefixes if p not in backend]
    assert not orphans, f"分级表里有 Go 源码里已经找不到的前缀（改名了？）：{orphans}"


def test_tool_card_has_liveness_and_truthful_running_text():
    """v0.56.58（第 1 条）：运行中的卡片要能看出"还在动"，且**不许说假话**。

    ① 本地"已跑 N 秒"秒表（不依赖任何事件）；② 心跳不算事件（否则顶栏"最近事件"永远
    0–10 秒，那条"90 秒变黄"是死判据）；③ 运行期点「详情」保留实时输出。
    """
    html = _html()
    assert "function stopElapsed()" in html, "缺「已耗时」秒表"
    assert "elapsedBox.textContent" in html, "秒表要真的画到卡片上"
    assert "慢？可给 timeout_s" in html, "慢命令要提示可以自己给 timeout_s（默认值不动）"
    body = _fn_body(html, "onEvent")
    # 注意：找**调用点**（带分号）—— 注释里也提到了 `noteEvent()`，按名字找会命中注释。
    assert body.index('type === "_hb"') < body.index("noteEvent();"), \
        "`_hb` 必须先早退 —— 否则每 10 秒把「最近事件」归零"
    assert "out.dataset.liveHint" in html, "运行中打开详情要保留实时输出"
    assert "命令还在跑：上面是实时追加的输出" in html, "运行中要说清「输出在实时追加」"


# ── v0.56.59：入口端口（用户报的第 8 条）────────────────────────────────────
# 一手现场（芋道 yudao，会话 s69fe71c9e7）：compose 声明序 `mysql → redis → server` ⇒
# 主端口取了 mysql 的 13306，「访问地址」写成 `http://localhost:13306`（指向数据库）。

def test_entry_port_table_matches_backend():
    """界面那张"基础设施服务"表和 Go 的 `InfraServiceHints()` **两侧对账**。"""
    html = _html()
    start = html.index("const INFRA_SERVICE_HINTS = [")
    end = html.index("];", start)
    js_hints = set(re.findall(r'"([^"]+)"', html[start:end]))
    assert js_hints, "界面里没抠到 INFRA_SERVICE_HINTS"
    backend = (Path(__file__).resolve().parents[1]
               / "src" / "internal" / "intake" / "entryport.go").read_text(encoding="utf-8")
    go_start = backend.index("func infraServiceHints() []string {")
    go_end = backend.index("}", backend.index("return []string{", go_start))
    go_hints = set(re.findall(r'"([^"]+)"', backend[go_start:go_end]))
    assert go_hints, "Go 侧没抠到 infraServiceHints 的表"
    assert js_hints == go_hints, (
        "两侧的基础设施表不一致（改了 Go 那份忘了界面、或反过来）：\n"
        f"  Go 独有：{sorted(go_hints - js_hints)}\n  界面独有：{sorted(js_hints - go_hints)}")


def test_entry_port_orders_the_app_first():
    """入口端口那一套：业务服务排前面、我的项目按 `row.port` 排序。"""
    html = _html()
    assert "function isInfraService(" in html, "缺基础设施判定"
    assert "function orderEndpoints(" in html, "缺端点排序"
    # 成功卡的访问地址走排序函数（mysql 那种不占第一眼）
    # v0.56.78：整条口径收敛到 `orderAccessPoints`（前端类第一、基础设施最后），
    # `orderEndpoints` 留作 v0.56.59 起调用点的兼容名并**必须**转发过去。
    points = _fn_body(html, "accessPoints")
    assert "orderAccessPoints(list)" in points, "访问地址要先把前端/业务服务排前面"
    assert "return orderAccessPoints(points);" in _fn_body(html, "orderEndpoints"), \
        "orderEndpoints 必须转发到唯一那份排序口径（别留两份）"
    # 我的项目的按钮：`row.port`（= 后端判定的入口）排第一
    dep = _fn_body(html, "deployedEndpoints")
    assert "row && row.port" in dep and "first" in dep, "我的项目要按 row.port 优先排序"
    # 后端那一半也得在（窄口径：只在主端口落在基础设施上时才换）
    backend = (Path(__file__).resolve().parents[1]
               / "src" / "internal" / "web" / "backfill.go").read_text(encoding="utf-8")
    assert "intake.EntryPortFor(" in backend, "登记表的 port/url 要走入口端口判定"
    assert "factsInt(facts, \"port\")" in backend, "facts.port 那条老口径仍要留着（判不出来时用它）"


# ── v0.56.78：「打开应用」指向前端（用户报的：点开是后端 API 48080）─────────────
# 成因：`accessPoints()` 只读 `endpoints`，而 `endpoints` 来自
# `intake.accessPoints`（只遍历 `HealthTargets`）—— 这次会话 agent 只
# `wait_service_ready(48080)`，前端 8080 只出现在 `http_probe` 里。
# 引擎新增顶层键 `access_points`（同形 + `kind` 粗分类，见
# `internal/web/accesspoints.go`），界面优先读它。


def _js_port_list(html: str, name: str) -> list[int]:
    """抠 `<const|let|var> <name> = [ ... ];` 里的整数表（用来对账两侧的前端端口表）。"""
    start = html.index(name)
    start = html.index("[", start)
    end = html.index("]", start)
    return [int(x) for x in re.findall(r"\d+", html[start:end])]


def test_ui_frontend_ports_match_backend_table():
    """界面那份「前端类端口」表与 Go 侧 `frontendPorts` **两侧对账**。

    抄第二份而不对账 = 迟早漂移（`INFRA_SERVICE_HINTS` 那条守卫就是这么立起来的）。
    """
    html = _html()
    js_ports = _js_port_list(html, "const FRONTEND_PORTS = [")
    assert js_ports, "界面里没抠到 FRONTEND_PORTS"
    backend = (Path(__file__).resolve().parents[1]
               / "src" / "internal" / "web" / "accesspoints.go").read_text(encoding="utf-8")
    go_start = backend.index("var frontendPorts = map[int]bool{")
    go_ports = [int(x) for x in re.findall(r"(\d+):", backend[go_start:backend.index("}", go_start)])]
    assert go_ports, "Go 侧没抠到 frontendPorts 的表"
    assert sorted(js_ports) == sorted(go_ports), (
        f"两侧的前端类端口表不一致：Go={sorted(go_ports)} 界面={sorted(js_ports)}")


def test_ui_open_app_prefers_access_points_then_endpoints():
    """`accessPoints(proj)` 的**读取优先级**：`access_points` → `endpoints` → 主端口。

    没有它时（老会话 / 引擎没给）必须**逐级退回** —— 退回链断了，老会话的
    「访问地址」会整个空掉（v0.56.52 修的那个坑会回来）。
    """
    html = _html()
    body = _fn_body(html, "accessPoints")
    assert "(proj && proj.access_points) || (proj && proj.endpoints)" in body, \
        "新键 `access_points` 优先，没有时必须退回 `endpoints`"
    assert "proj.port) || 0" in body and "http://localhost:${port}" in body, \
        "两者都没有时退回主端口 + localhost（老会话那条路）"
    # 终局 payload 把 `access_points` 放**顶层**（照 stack_evidence 的先例）——
    # 成功卡那一层必须把它并进 proj，否则读到的还是 project_ready 那一刻的旧 endpoints。
    facts = _fn_body(html, "reportFacts")
    assert "p.access_points" in facts and "proj.access_points = p.access_points" in facts, \
        "reportFacts 必须把本轮顶层的 access_points 并进去"


def test_ui_frontend_ports_rank_before_api_and_infra():
    """「打开应用」当主按钮的必须是**前端类**端口：前端 → 普通 → 基础设施。

    v0.56.105（用户报的「项目卡的打开项仍然默认是后端的端口」）：判据**反过来**了 ——
    引擎给的 `kind` 说了算，`api` / `infra` **不许**端口号翻案（`ruoyi` 的后端就在 8080，
    按端口号会被骗成前端）；`FRONTEND_PORTS` 只在 `kind` 缺失（老 sidecar）时兜底。
    """
    html = _html()
    for token in ("function isFrontendPoint(", "function accessPointRank(",
                  "function orderAccessPoints("):
        assert token in html, f"缺 {token}"
    rank = _fn_body(html, "accessPointRank")
    assert "isFrontendPoint(point)" in rank and "return 0;" in rank, \
        "前端类（kind=frontend 或前端端口号）排到最前"
    check = _fn_body(html, "isFrontendPoint")
    assert 'kind === "frontend"' in check, "引擎给的 kind=frontend 说了算"
    assert 'kind === "api" || kind === "infra"' in check, \
        "引擎判成后端 / 基础设施的，**不许端口号翻案**（8080 后端那条根因）"
    assert "FRONTEND_PORTS.includes(port)" in check, \
        "没有 kind（老会话 / 已登记记录）时才按端口号判前端类"
    assert '=== "infra"' in rank and "isInfraService" in rank, "基础设施排最后"
    assert "return 0;" in rank and "return 2;" in rank, "前端类 0 / 基础设施 2 两档要在"
    # v0.56.105：同级时**前端类内部按端口升序**（80 < 8080）—— 最后一道兜底
    order = _fn_body(html, "orderAccessPoints")
    assert "pointPortOrder" in order, "同级前端类要按端口升序兜底（80 < 8080）"
    # 「我的项目」那条路（登记记录**没有** kind，只有 ports/port）也要把前端类排前面
    dep = _fn_body(html, "deployedEndpoints")
    assert "accessPointRank({ port: p })" in dep, \
        "deployedEndpoints 要按端口号判前端类（登记表没有 kind 字段）"
    assert "a.rank !== b.rank" in dep, "先按前端类/基础设施分档，再按 row.port 定第一顺位"


def test_my_projects_local_actions_and_log_card():
    """v0.56.43（用户报的三件事 + 连点日志堆内容）：

    ① 本地部署的项目看不了日志 → UI 要有「看日志/刷新日志」并真的调 `/logs`；
    ② 启动/停止按钮失效 → 按钮文案按现算状态给，且真的 POST `start`/`stop`；
    ③ 打开目录调不起文件管理器 → 必须调 `/api/v1/open-folder`（不是在界面上打印路径）；
    ④ 连点日志会堆满卡片 → 日志只允许**一个容器**（`.depLogs`），点第二次是刷新。

    v0.56.46：`/api/v1/*` 要 token，所以现在写作 `v1("/open-folder", …)` —— 老写法
    `"/api/v1/open-folder"` 字面量不再出现，守卫跟着改（裸 fetch 由全量扫描那条守）。
    """
    html = _html()
    for token in ("function showDeployedLogs(", "function openDeployedPath(",
                  "function deployedKillHolders(", 'await v1("/open-folder"',
                  'className = key', "dep-logs-head", "stop-holders"):
        assert token in html, f"缺 {token}"
    assert 'querySelector(`.${key}`)' in html, "日志要复用同一个容器（不许每次 append）"
    assert "收起" in html, "日志块要能收起"
    assert "confirm(`以下进程占着" in html, "结束非登记进程必须让用户看着命令行确认"


def test_my_projects_buttons_are_grouped_not_crowded():
    """v0.56.43（#5）：详情抽屉/列表行的按钮要**分组**，不再一坨平铺。"""
    html = _html()
    css = _css()
    for token in ('className = "dep-group"', "g-label", "g-actions", "危险操作"):
        assert token in html, f"缺 {token}"
    assert ".dep-group .g-actions" in css and "flex-wrap: wrap" in css
    assert ".dep-group.danger" in css, "危险操作要有独立的视觉分区"
    assert ".dep-actions { display: flex; flex-wrap: wrap" in css, "列表行按钮也要换行"


def test_remote_connections_are_editable_from_ui():
    """v0.56.43（#1）：远程目标卡片要有「编辑」—— 回填表单、保存走 PATCH、能取消。"""
    html = _html()
    for token in ('class="ghost rm-edit"', "function openRemoteEdit(",
                  "function saveRemoteEdit(", "function resetRemoteForm(",
                  'class="ghost off" id="rmCancelEdit"', 'id="rmRoot"', 'id="rmPython"'):
        assert token in html, f"缺 {token}"
    assert "method: \"PATCH\"" in html, "编辑要真的 PATCH 到后端"
    assert "if (S.editingRemote) return saveRemoteEdit();" in html, \
        "同一张表单兼作编辑：编辑态不能又走 POST 新建"
    assert "editingRemote: \"\"" in html, "要有编辑态标记"
    assert "keep_password" in html, "密码留空 = 不改密码（不能把已存的密码清掉）"


def test_deploy_dir_has_browse_button():
    """v0.56.43（#2）：部署地址要有「浏览…」= 系统目录选择器；远程目标如实禁用。

    v0.56.46：接口调用改成带 token 的 `v1("/pick-folder", …)`；并且**仓库地址不算远程目标**
    （`data.remote` 现在恒为"真正的另一台机器"，由后端 `source_kind` 区分来源）。
    """
    html = _html()
    for token in ("function pickFolder(", 'await v1("/pick-folder"', 'class="ghost browse"',
                  'class="q-row"', 'id="tplDirBrowse"', "按钮"):
        assert token in html, f"缺 {token}"
    assert "!!data.remote" in html, "远程要按 data.remote 判断"
    assert "请直接输入对方机器上的路径" in html, "远程目标要说清为什么不能选"
    # v0.56.190（用户第 4 条："这两句文案去掉"）：卡片上**不再有** `source_note` 那一句。
    # 用户已经能从「浏览…」可用、默认目录是本机路径看出"克隆到本机"，再说一遍就是噪音。
    assert "data.source_note" not in html, "`source_note` 那句已删，别再长回来"


def test_deploy_dir_can_name_a_subfolder():
    """v0.56.58（用户报的第 4 条）：目录非空时**让用户命名文件夹**，不是赶他去换目录。

    用户原话：「在部署新项目时，如果选择的目录存在文件则提示用户命名文件夹，这个文件夹中装的
    就是要部署的项目中的内容，而不是一发现有其他文件就让用户更换目录重新部署」。
    """
    html = _html()
    css = _css()
    body = _fn_body(html, "confirmCard")
    # ① 目录那一问下面有个**可选**的名字输入框（`data-subof` 指回它属于哪一问）
    assert 'data-subof="' in body, "目录类字段要配「子文件夹名」输入框"
    assert ".q-sub" in css and ".confirm.need-sub" in css, "要有对应样式（含「该起个名字」的高亮）"
    # ② 它**不是第三个问题**：`acceptance/311` 冻着"确认卡只有 deploy_dir / port 两问"
    assert 'data-subof="${esc(q.id)}" placeholder' in body, "子文件夹名输入框不许带 data-qid"
    assert body.count('data-qid="${esc(q.id)}"') == 1, \
        "确认卡的问题输入框仍然只由后端 questions 生成（别偷偷多一个）"
    # ③ 提交时合成 `<父目录>/<名字>`（HTTP 与后端字段面零改动）
    assert "deployDir = deployDir.replace(/[\\\\/]+$/, \"\")" in body, "要能把父目录与名字拼起来"
    # ④ 后端回「已存在且非空」时**就地请他起名**，不把人推去换目录
    assert "/已存在且非空/.test(" in body, "要认「已存在且非空」这一档"
    assert "不用换目录" in body, "那句提示必须明说不用换目录"
    assert 'classList.add("need-sub")' in body, "要点亮那个输入框"
    # ⑤ 别的失败不许被这条盖住（只有"目录非空"这一档才转成起名）
    assert "S.lastAskError" in html, "失败原因要留下来给调用方判档"
    assert "box.focus()" in body, "把光标送到该填的地方"
    # ⑥ v0.56.185：那一行**平时不渲染**（只在后端说目录非空时出现），所以 409 这一档
    # 必须能**就地补出来** —— 否则用户看到"让我起名字"但界面上没有那个输入框。
    assert "(wantBrowse && q.nonempty)" in body, \
        "子文件夹行只在「目录已存在且非空」时出现（后端 nonempty 现探）"
    assert "q.nonempty" in body, "判据要来自后端给的事实，不是前端猜"


def test_settings_has_storage_locations_card():
    """v0.56.43（#3）：设置页要有「存储位置」——列清楚写到哪、占多大，并能改/搬/清。"""
    html = _html()
    css = _css()
    for token in ("function renderStorageCard(", 'v1("/storage")', "function cleanupStorage(",
                  "function migrateStorage(", "function setStorageDirOnly(", "fmtBytes(",
                  "/storage/data-dir", "/storage/cleanup", "搬到别的盘", "临时残留"):
        assert token in html, f"缺 {token}"
    # v0.56.191（去 AI 味）：行标题（「引擎数据目录（可改）」等）**只有后端一份**
    # （`internal/storage` 的 rows[].title）；页面上原来除了标题之外还有一段自己再解释一遍的
    # 说明与一枚「妙手写的」药丸，都删了。判据改成钉"标题来自后端 payload"。
    assert "esc(row.title)" in html, "行标题要用后端给的 title（界面不自己再写一份）"
    assert ".st-row" in css and ".st-actions" in css, "存储卡片要有自己的排版"
    assert "不搬旧数据" in html, "只改位置要说清后果"
    assert "重启" in html, "改/搬完要提示重启才生效"


def test_closure_hang_is_observable_and_non_blocking():
    """v0.56.42（用户报的「进入收口段后有时卡住半天不动」）：界面必须让"卡住"可观测，
    且预算询问不能阻塞会话。

    根因：`request_budget` 旧实现干等 300 秒且等待期间零事件；询问卡片只活在当前视图的
    DOM 里（切走/刷新就没人能回答）。所以钉住：
    - 预算卡明说"已按继续推进、不会因为没人点而停"（非阻塞语义）；
    - 审批桥仍接收周期检查事件，但不显示等待倒计时；
    - 顶栏有「最近事件 N 秒前」与「待确认」徽标（超 90 秒变黄）；
    - 未决询问能重建（`/pending` + `refreshPendingCards`）；
    - `guardRunning` 在有待确认时**明说后果**（断开就没人能回答，会空等到超时）。
    """
    html = _html()
    for token in ("function waitingTick(", "function refreshPendingCards(",
                  "function refreshWaitPill(", 'id="sinceEvent"', 'id="waitPill"',
                  "noteEvent()", "/pending", "待确认", "最近事件",
                  'case "waiting":', 'case "stage_progress":'):
        assert token in html, f"缺 {token}"
    assert "已等你" not in html and "按「跳过」处理" not in html, \
        "审批不受时限约束，不许再显示等待倒计时"
    assert "旧会话轨迹里可能还留着审批倒计时提示" in html, \
        "旧会话记录也不能把已移除的审批倒计时重新画出来"
    assert 'id="tkTurns"' not in html, \
        "token 卡不再展示模型工具调用轮数"
    assert "不会因为没人点而停" in html, "预算卡要说清非阻塞语义"
    assert "已在按「继续」推进" in html or "已按「继续」推进" in html
    assert "会话会一直等到你回来确认" in html, "guardRunning 要如实说明断开后的后果"
    assert 'row.waiting ?' in html, "左侧历史行要打「待确认」徽标"
    assert "first.allowBtn && !first.allowBtn.disabled" in html, \
        "预算卡没有 allowBtn —— 快捷键处理要判空（老 bug）"


# ── v0.56.60：前后端分离两仓（用户报的第 2 条）──────────────────────────────
# 用户原话：「碰到那种前后端分离的项目，意思就是前端是一个仓库，后端在另一个仓库，这种情况
# 需要能在一个会话中继续输入项目地址进行部署，且能在我的项目页面进行合并归纳，即启动的时候
# 前后端一起启动，且前后端的端口能连通，也就是能正常运行起来」。


def test_component_role_table_matches_backend():
    """界面那张组件角色表与 Go 的 `componentRolePair`（`internal/llm/prompts.go`）**两侧对账**。

    同一张表被三处用：Go 拼首条上下文消息、Go 拼 attach 那条用户消息（`web.AttachMessage`
    调 `llm.ComponentRolePair`）、界面标角色 + 定启动顺序。所以"改了 Go 忘了界面"必须当场红。
    """
    html = _html()
    start = html.index("const COMPONENT_ROLES = [")
    end = html.index("];", start)
    js_table = {row[0]: (row[1], int(row[2])) for row in re.findall(
        r'\{ id: "([a-z]+)", label: "([^"]+)", rank: (\d+) \}', html[start:end])}
    assert len(js_table) >= 2, f"界面里没抠到组件角色表：{html[start:end]!r}"

    backend = (Path(__file__).resolve().parents[1]
               / "src" / "internal" / "llm" / "prompts.go").read_text(encoding="utf-8")
    fn_start = backend.index("func componentRolePair(")
    fn_end = backend.index("\n}", fn_start)
    # Go 那侧是 `return "<标签>", "<规范 id>"` ⇒ 折成 {id: 标签} 再对账。
    go_table = {row[1]: row[0] for row in re.findall(
        r'return "([^"]+)", "([^"]+)"', backend[fn_start:fn_end])}
    assert go_table, "Go 侧没抠到 componentRolePair 的表"
    # Go 那侧多一格 `component`（角色为空时的兜底），界面把兜底写在 `componentRoleLabel`
    # 里（`|| "组件"`）—— 两边都要有，且**字面一致**。
    assert go_table.get("component") == "组件", "Go 的兜底标签变了"
    assert '|| "组件"' in html, "界面的兜底标签要与 Go 那份一致（组件）"
    named = {key: value for key, value in go_table.items() if key != "component"}
    assert {key: value[0] for key, value in js_table.items()} == named, (
        "组件角色表两侧不一致（改了 Go 那份忘了界面、或反过来）：\n"
        f"  界面：{js_table}\n  Go  ：{named}")
    # 启动顺序的依据也要在：后端 rank 0（先起）、前端 rank 2（后起）。
    assert js_table.get("backend", ("", -1))[1] == 0, \
        "后端必须排在最前面（前端要连的就是它）"
    assert js_table.get("frontend", ("", -1))[1] > 0, "前端不许排在后端前面"


def test_deployed_page_folds_components_of_one_session():
    """「我的项目」：同一个项目的多条登记 → **一张卡**；一键启动按依赖序。"""
    html = _html()
    for token in ("function groupDeployedRows(", "function deployedRowEl(",
                  "function orderedComponents(", "function startClusterComponents(",
                  "function loadComponentRoles(", "function componentOf("):
        assert token in html, f"「我的项目」的组件折叠缺 {token}"
    # v0.56.95（用户 m14867 场景 · 缺陷③）：折叠键**优先项目级分组键 `group`**（由侧车
    # `deployed_groups.json` 按**目录**给出），没有才回落 `session_id`。
    # 为什么必须优先 group：用户单独重新部署其中一个组件（新会话 ⇒ 新 session_id）时，
    # 只认 session_id 的话那一行会裂成第二张卡 —— 这正是用户报的那个场景。
    group_fn = _fn_body(html, "groupDeployedRows")
    assert "row.group" in group_fn, \
        "折叠键要优先用项目级分组键 group（跨会话仍归一张卡）"
    assert "row.session_id" in group_fn, \
        "没有 group 时（老登记）要回落 session_id 折叠 —— 老行为逐字节不变"
    assert group_fn.index("row.group") < group_fn.index("row.session_id"), \
        "group 必须**优先于** session_id 判（顺序反了就退化成老口径）"
    # 两个键加前缀：group 的值是一个根目录字符串，理论上可能与某个会话号撞车
    assert '"g:"' in group_fn and '"s:"' in group_fn, \
        "两个折叠键要加前缀区分，否则 group 值与会话号可能撞车"
    # 单条登记的渲染必须还是老样子（一个组件一行），不许被折叠逻辑改掉
    body = _fn_body(html, "renderDeployed")
    assert "groupDeployedRows(rows)" in body, "渲染要按项目分组"
    assert "group.rows.length < 2" in body, "只有多条才折叠；单条走老样子"
    # 「一起启动」按角色排序、且失败就停（前端连的就是后端）
    order = _fn_body(html, "orderedComponents")
    assert "componentRank(rowRole(row))" in order, "启动顺序要按角色算"
    start_all = _fn_body(html, "startClusterComponents")
    assert "deployedActionRequest(row, \"start\")" in start_all, \
        "一键启动要复用同一个动作请求（不许自己再造一份发请求的代码）"
    assert "break" in start_all and "前端要连的就是它" in start_all, \
        "后端没起来时要说清「后面的先不起了」以及为什么"
    # 渲染前先拉组件清单（角色与顺序都靠它）
    load = _fn_body(html, "loadDeployed")
    assert "await loadComponentRoles(rows)" in load, "渲染前要拉组件清单"
    # 卡片样式
    css = _css()
    assert ".dep-cluster" in css and ".dep-cluster-head" in css, "折叠卡要有自己的排版"


def test_success_card_fills_stack_and_images_from_stack_evidence():
    """v0.56.70（用户第 2 条）：成功卡上的「技术栈」与「镜像」必须**真有数据**。

    用户原话：「部署成功卡中的技术栈和镜像依然没有数据填充，技术栈的识别方案需要重新设计，
    我记得目前是只读取仓库中的依赖文件」。

    这一条钉三件事：
    ① 读引擎新给的**编排声明层**证据（`stack_evidence`：compose 的 `image:` + Dockerfile 的 `FROM`），
       L1（依赖清单）那份仍然是首选；
    ② **删掉那个死键**：`data.plan.images` 两侧后端都不发（`plan` 只有 template/root/port/params）
       —— 模板镜像改读同一个响应里真有值的 `scaffolded.images`（治 B15）；
    ③ **"未识别"与"没有这一项"不许长得一样**（治 B18）：有工程目录却没识别到 ⇒ 如实写「未识别…」。
    """
    html = _html()
    body = _fn_body(html, "reportFacts")
    assert "const evidence = (p && p.stack_evidence) || {};" in body, \
        "成功卡要读引擎新给的编排声明层证据"
    assert "evidence.images" in body and "evidence.stacks" in body, \
        "镜像与由镜像认出的技术栈都要用上"
    assert "_stackText(proj) || evStacks.join" in body, \
        "L1（依赖清单）优先，L1 认不出才用 L2 的结论"
    # ⚠ 断言的是**旧的读取形状**（`images: (data.plan.images || [])`）而不是字面量 ——
    # 那四个字在注释里出现是应该的（注释正是解释"为什么删它"）。
    assert "images: (data.plan.images" not in html, \
        "死键 `data.plan.images` 的读取必须删掉（两侧后端都不发，上线起就是死的）"
    assert "(data.scaffolded && data.scaffolded.images)" in html, \
        "模板镜像要改读同一个响应里真有值的 `scaffolded.images`"
    assert "未识别（没找到依赖清单/编排声明）" in html, "技术栈空值要写清是「未识别」"
    assert "未识别（没有 compose image / Dockerfile FROM）" in html, "镜像空值要写清是「未识别」"
    assert "const missing = info.missing || [];" in html, \
        "「重新识别」的缺格清单要来自**原始空值**（不含上面那两句兜底文案）"


def test_the_input_area_has_no_tier_switch_and_no_second_button_row():
    """v0.56.193（用户 m04088 拍板的三条删除）：输入区只剩**一行**。

    删掉的两块：

      · 输入框**上面**那两档（对话 / 直接部署）—— 它们省下的只是一次意图判定（`intake.ClassifyIntent`
        对裸路径本来就判 deploy），代价是一条只在这档才走的旁路（直调 `POST /api/sessions`）
        加 60 行「从句子抠路径」的补偿层；
      · 输入框**下面**那一行（「＋ 接入仓库」/「体检」）与脚注 —— 三条东西都在解释同一件事：
        接入仓库挪进了交付范围卡的勾选（勾了 = 接进来），体检并进「环境自检」，
        脚注讲的是输入框本来的用法（DESIGN.md §10：一句话只说一遍）。

    这条守卫同时是**回归钉子**：不是"现在没有"，而是"不许再长回来"。
    """
    html = _html()
    # ⚠ 只看**可见的字**：源码里留着解释"为什么删"的注释（那是纪律，不是回潮）。
    visible = _visible_text(html)
    for gone in ('id="advancedRow"', 'id="modes"', 'id="attachRepoBtn"', 'id="healthBtn"',
                 "renderAdvanced(", "setForced(", "ADVANCED_LABELS", "inputPlaceholderFor(",
                 "＋ 接入仓库", ">体检<"):
        assert gone not in visible, f"输入区那一块 v0.56.193 已删，不许回潮：{gone}"
    assert "forced:" not in html.split("const S = {")[1].split("};")[0], \
        "S.forced 这个档位字段要一起删掉（留着就是个空心开关）"
    assert "normalizeLocationText" not in visible and "LOCATION_IN_TEXT_RE" not in visible, \
        "60 行补偿层（从句子抠路径）随旁路一起删 —— 现在只有 /api/ask 一条路"
    assert '<div class="foot-hint">' not in html, "输入框下那句脚注也删（回车发送是常识）"


def test_send_has_exactly_one_route():
    """v0.56.193：`send()` 只走 `/api/ask` 一件事。

    改前它有个 `if (forced === "deploy" || forced === "diagnose")` 分支：直接 `POST /api/sessions`、
    带一个 `mission`、把输入原文当 location 塞过去。diagnose 那一档在 v0.56.71 就从界面上消失了，
    所以那段里有一条**永不执行**的死分支 —— 而那条旁路正是"一句话被当成目录"那一族缺陷的入口。
    """
    html = _html()
    body = _fn_body(html, "send")
    assert "submitAsk(text, extra)" in body, "唯一的路：自然语言入口"
    assert "/api/sessions" not in body, "不许再有直调建会话的旁路"
    assert "mission:" not in body, "旁路那一整套参数一起删"
    assert body.count("if (") <= 3, \
        "send() 里不该再有按档位分叉的结构（守卫/空输入/自检复位之外没有分支）"

def test_success_also_offers_resume_and_titles_follow_mission():
    """v0.56.71（治 B9 + B10）：

    · B10 —— **成功之后也要能「继续 / 再跑一轮」**（今天 `ok ? "none" : "inline-block"`，
      "最后一步成功了但功能不对"在界面上无路可走）；
    · B9 —— 排障使命跑完**不许**印「✅ 部署成功」（今天只看 `state === "HARVEST"`）。
    """
    html = _html()
    # B10：三处显示条件都不许再看 ok/state
    assert '$("resumeBtn").style.display = ok ? "none" : "inline-block";' not in html, \
        "会话结束那一处不许再按成功与否隐藏「继续 / 再跑一轮」"
    assert '$("resumeBtn").style.display = row.state === "HARVEST" ? "none" : "inline-block";' not in html
    assert html.count('$("resumeBtn").style.display = "inline-block";') >= 2, \
        "会话结束 + 历史浏览两处都要显示"
    assert "if (S.session && !S.browse) {" in html and "▶ 继续 / 再跑一轮" in html, \
        "终局报告卡上也要有「继续 / 再跑一轮」（不限成功与否）"
    assert "▶ 续诊" not in html, "旧词「续诊」要一并改掉"
    # B9：标题按使命区分
    report = _fn_body(html, "reportCard")
    assert "const bringup = isBringupSession();" in report, \
        "报告卡要认使命"
    assert 'bringup ? "部署成功" : "排查完成"' in report, \
        "排障使命跑完不许印「部署成功」"
    done = _fn_body(html, "handleEvent")
    assert 'bringup ? "已完成" : "排查完成"' in done, "顶栏徽标同口径"
    assert "S.mission = mission || \"\";" in _fn_body(html, "attachSession"), \
        "attachSession 要记下这条会话的使命，空值也必须清掉上一条会话的使命"


def test_switch_back_is_never_silently_blank_and_stop_speaks_up():
    """v0.56.72（用户报的）：「从正在部署项目的会话中切出去之后再切回来没有任何输出，一直是空白的，
    点击停止也无法停止」。

    实测（`_scratch/round_p3/probe_switchback.ps1`，真引擎 + 真浏览器）：
    ① 那一页是靠**引擎事件队列重放**重建的，而引擎从 `PrepareProject`(clone) 到 `EnsureDeps`(依赖编排)
       这一段**一个事件都不推** ⇒ 切回来时队列还空着，`clearThread` 之后什么都不剩 = 白页；
    ② `stopSession()` 对「没会话 / 只读浏览 / 临时体检 / 已结束」四种情况**静默 return**，
       用户点了毫无反应（而正常那条只回一句"已发送停止请求"就没了下文）。
    顺带把后端也治了：`run.go` 的准备阶段现在各分段点都查一次取消（`cancelledResult`）。
    """
    html = _html()
    resume = _fn_body(html, "resumeLive")
    # v0.56.74（用户第 2 条）：「切换回正在运行中的会话不需要添加那两段话」⇒ 一句都不许有。
    assert "addNotice" not in resume and "setTimeout" not in resume, \
        "切回会话不许再加任何提示（快照已原样贴回）"
    assert "attachSession(row.id" in resume, "切回 = attachSession（贴快照 + 续游标）"
    stopped = _fn_body(html, "stopSession")
    assert "if (!S.session || S.done || S.browse || S.transient) return;" not in stopped, \
        "那四种「点了没反应」的情况都不许再静默 return"
    for token in ("现在没有可停的会话", "只读浏览的历史会话", "临时体检不是会话", "这条会话已经结束了"):
        assert token in stopped, f"停止要如实说清：{token}"
    assert 'btn.textContent = "停止中…"' in stopped, "停止要有进行中的状态"
    assert "还没停下" in stopped, "20 秒还没停就如实再说一句（别让按钮一直灰着像坏了）"
    assert 'if ($("stopBtn")) $("stopBtn").textContent = "停止";' in html, "结束后要把「停止中…」还原"


def test_switch_back_restores_the_view_verbatim():
    """v0.56.73（用户要的）：「点回来还是和原来在会话中显示的**一模一样**（像千问桌面端那样）」。

    用户原话：「我的意思是做成那种点回来还是和原来在会话中显示的是一模一样的…而且现在在执行命令前
    我就退出直接出现卡死状态栏」（后一句订正为「切回来之后要等特别久才会出来输出内容」）。

    根因：`resumeLive` 先 `clearThread()` **把对话区扔掉**，切回来只能靠引擎事件队列从 seq 1 重放去重建；
    而准备阶段（clone / 环境采集 / 依赖编排）引擎**一帧都不推** ⇒ 只能干等第一帧 = 用户说的"等特别久"。

    改法：本地视图快照 + 原样贴回 + 游标续传。
    """
    html = _html()
    assert "function snapshotView(" in html and "function restoreView(" in html, "要有快照/恢复两个函数"
    snap = _fn_body(html, "snapshotView")
    for token in ("html: threadInner.innerHTML", "seq: S.seq", "scrollTop: thread.scrollTop",
                  "planBox", "inspector"):
        assert token in snap, f"快照要存下：{token}"
    clear = _fn_body(html, "clearThread")
    assert "snapshotView();" in clear, "切走时（clearThread 是所有离开路径的必经之路）要先抓快照"
    attach = _fn_body(html, "attachSession")
    assert "const viewSnap = (S.views || {})[sessionId];" in attach, "attachSession 要认这条会话的快照"
    assert "S.seq = viewSnap.seq || 0;" in attach, \
        "游标要从快照续（否则重放会重复渲染已经显示过的内容）"
    assert "if (viewSnap) restoreView(sessionId);" in attach, "先原样贴回，再问服务端有没有待确认"
    assert 'const inDom = (id) => !!document.querySelector(\'.approval[data-reqid="\' + id + \'"]\');' in html, \
        "待确认卡片要按 req_id 去重（快照里已经带着它）"
    live = _fn_body(html, "resumeLive")
    assert "clearThread({" not in live, \
        "resumeLive **不许**再调 clearThread —— 那正是「把内容扔掉、只能干等重放」的病根"
    assert "attachSession(row.id" in live, "仍然复用 attachSession（它会贴回快照 + 续游标）"


def test_template_use_opens_a_fresh_context_and_guards_running():
    """v0.56.74（用户第 1 条）：「会话进行中，去模板库用下一个模板」必须**开新会话**，不许跳回旧会话。

    根因（方案 `handoff/PLAN-2-issues-2026-09-28.md` §1）：模板路径**没有"开一张新任务上下文"这一步** ——
    「用这个模板」只 `closeLibrary()`（= `showView("chat")`，而那个视图正是**正在跑的那条会话**）就往里插卡；
    「开始部署」又不经过 `guardRunning` 就 `clearThread`（还会把卡片自己从 DOM 里摘掉）。
    """
    html = _html()
    lib = _fn_body(html, "renderLibrary")
    assert "clearThread({ keepMode: true });" in lib, "用模板要先开一张干净的新上下文"
    assert lib.index("clearThread({ keepMode: true });") < lib.index("templateDeployCard(t, chosen);"), \
        "顺序：先开新上下文，再插模板卡"
    # v0.56.75：`clearThread` 会把 `S.session` 置空 —— 那一刻还在跑的那条会话必须先记下来，
    # 否则「开始部署」的守卫会以为"没有会话在跑"（真机探针实测：对话框根本不弹）。
    assert "S.templatePrevSession = runningSession();" in lib, \
        "开新上下文之前要先记住那条还在跑的会话"
    assert lib.index("S.templatePrevSession = runningSession();") \
        < lib.index("clearThread({ keepMode: true });"), "顺序：先记会话，再清上下文"
    # ⚠ `.go` 那一段用**结构切片**（到下一个人缩进两格的 `};`），不用固定长度 ——
    # 固定长度会被注释挤出去（判据假红，今天踩过）。
    #
    # v0.56.185：切片起点先**收进 `templateDeployCard` 的函数体**再找 `.go` —— 界面上
    # 现在不止一张卡有「开始部署」样式的按钮（接入仓库那张卡也有 `.go`），全局 index()
    # 会切到别的卡上去（判据假红）。
    card = _fn_body(html, "templateDeployCard")
    start = card.index('el.querySelector(".go").onclick')
    end = card.find("\n  };", start)
    go = card[start:(end if end != -1 else start + 3000)]
    assert 'guardRunning("用模板部署", S.templatePrevSession)' in go, \
        "「开始部署」要把刚才记下的那条会话交给守卫（否则守卫看不见它）"
    assert go.index("guardRunning") < go.index("submitAsk"), "先守卫、再提交"
    assert "clearThread({" not in go, "这里不许再清屏（会把卡片自己摘掉 ⇒ 失败时像卡住）"
    assert "还没有起会话" in go, "失败要明确说清「还没有起会话」"


def test_running_guard_reads_the_server_fact_for_the_previous_session():
    """v0.56.75：`guardRunning` 光看 `S.session` 不够 —— 要用 `/api/sessions` 的事实复核。

    真机证据（2026-09-29，`_scratch/round_p3/probe_template_while_running.ps1`）：
    v0.56.74 点「用这个模板」后 `S.session=null`、`runningSession()=null`，于是点「开始部署」
    **不弹守卫**（旧会话就此默默并行）—— 这条守卫当时是**死代码**。
    """
    html = _html()
    body = _fn_body(html, "guardRunning")
    assert "async function guardRunning(actionLabel, alsoSid)" in html, "守卫要能接收「还在跑的那条」"
    assert "const alt = (alsoSid === undefined) ? S.templatePrevSession : alsoSid;" in body, \
        "没显式传时默认用「用模板」记下的那条会话"
    assert "sessionStillRunning(alt)" in body, "要靠服务端事实确认它**还在跑**（跑完了就别打扰）"
    helper = _fn_body(html, "sessionStillRunning")
    assert 'fetch("/api/sessions")' in helper, "服务端那一半事实只能来自 `/api/sessions`"
    assert "r.id === id && r.running" in helper, "判据是这一行**此刻 running**"
    assert "(S.localSessions || []).some(r => r.id === id)" in helper, \
        "还要认**本地占位行**（引擎落库前「我刚起的」那条 —— 侧栏就是靠它显示「进行中」）"
    assert "S.templatePrevSession = null;" in _fn_body(html, "attachSession"), \
        "已经有会话接上了 ⇒ 那张模板卡的事翻篇（别对很久以前的会话弹框）"

def test_attach_is_not_a_separately_armed_entry_anymore():
    """v0.56.193：界面上**不再有**「＋ 接入仓库」这个常驻入口（两条删除 + 一条改道）。

    改前有两处入口：输入框下面那一行（会话进行中）与终局报告卡（已结束后续跑）。两处都要用户
    自己发现"哦，还能再塞一个仓库进来"，而且那张卡要用户手填地址 / 角色 / 目录 —— 而同一件事
    **引擎自己已经会问**：会话里探测到「本工程还有 N 个交付单元」时它就会发一张带勾选框的卡
    （`scopewatch.go` 的 `scope` 卡）。

    所以这一版把能力**接到自动那条路上**（`Workers.AttachScopeUnits`）：勾了 = 接进来（clone 落位、
    加进 cwd 白名单、落 `attachments.json`、登记成「我的项目」的一行），界面不再需要那个按钮。
    后端三条路由与 `attach.go` **一个字节都没动**（脚本与老客户端照旧能用）。
    """
    html = _html()
    visible = _visible_text(html)
    for gone in ('id="attachRepoBtn"', "function attachAnotherRepo(",
                 "function attachRepoCard(", 'id="attachHint"', "＋ 接入仓库"):
        assert gone not in visible, f"常驻接入口 v0.56.193 已删：{gone}"
    assert "COMPONENT_ROLES" in html, \
        "角色中文表留着（「我的项目」折叠卡与组件行还在用它）"


def test_scope_pick_actually_attaches_the_repositories():
    """v0.56.193：交付范围卡上**勾了就真的接进来**（后端接线守卫）。

    改前 `scopewatch.go::fire` 在用户勾完之后只推一条「本次部署范围」的消息：根目录没进 cwd 白名单、
    组件清单没落、`deployed.json` 没有行 —— 模型照着消息去 clone，下一条命令就被「cwd 越界」挡住。
    用户看到的是「勾了也白勾」。

    这条钉住接线本身（判据在 `attach_scope_internal_test.go` 里跑真临时目录）：
      · `fire()` 里先接、后说话；
      · 接入口经 `SessionRunnerOptions.ScopeAttach` 装配（**没给就不装** ⇒ CLI/金标零变化）；
      · 只接带 `source` 的单元（`missing_path` 那种没有地址可 clone）。
    """
    source = _go_source("internal/web/scopewatch.go")
    fire = source[source.index("func (w *scopeWatcher) fire("):]
    assert "w.session.attachScopeUnits(selected, units)" in fire, \
        "勾选集合要真的过一遍接入口"
    assert fire.rindex("attachScopeUnits") < fire.rindex("scopeDecisionMessage"), \
        "顺序：先接、后说话（否则模型可能在根还没加进去时就开工）"
    assert "scopeAttachMessage(attached)" in fire, "接进来了要说清根在哪"
    run = _go_source("internal/web/run.go")
    assert "if opts.ScopeAttach != nil {" in run, "没装配就不装（零行为变化）"
    assert "session.SetScopeAttach(" in run, "要装到会话上"
    attach = _go_source("internal/web/attach.go")
    assert "func (w *Workers) AttachScopeUnits(" in attach, "接入口本体"
    assert 'location := pyStrOr(objectField(unit, "source"))' in attach, \
        "只接带 source 的单元（missing_path 没有地址可 clone）"
    assert "w.registerAttachedComponent(sessionID, component, projectRoot)" in attach, \
        "接进来的要有「我的项目」那一行（否则一键启动永远没有触发条件）"

# ── v0.56.61：供应商预设 + 联网取模型 + 测试连接（用户报的第 3 条）──────────────
# 用户原话：「改进选择供应商的功能，做成那种预设多种真实供应商并且能动态联网获取该供应商
# 当前提供的模型，做成下拉框形式选择并填充」。


def test_provider_presets_come_from_the_backend_only():
    """预设表**只有一份**（Go 侧），界面运行时取它 —— 不许在 JS 里再抄一遍。"""
    html = _html()
    for token in ("function loadLlmPresets(", "function fillPresetOptions(",
                  "function applyPreset(", "function presetIdForRow(", 'v1("/llm/presets")',
                  'data-role="preset"'):
        assert token in html, f"供应商预设缺 {token}"
    # 反证：界面里**不许**出现任何一家的接口地址（那意味着又抄了一份表）。
    for base in ("api.deepseek.com", "dashscope.aliyuncs.com", "api.moonshot.cn",
                 "open.bigmodel.cn", "api.openai.com", "api.siliconflow.cn",
                 "openrouter.ai/api", "localhost:11434"):
        assert base not in html, f"界面里抄了供应商地址 {base} —— 表只许有一份（Go 侧）"


def test_model_pull_is_a_real_network_round_trip_with_honest_failure():
    """「⟳ 拉取模型」= 真打后端（闸门后面），取不到必须**如实说**、绝不假装成功。"""
    html = _html()
    # v0.56.191（去 AI 味）：状态行上的「（保留手填）」删了 —— 输入框一直在那儿，取不到
    # 模型并不影响手填，那句话属于解释界面。判据换成钉"失败时如实说、且不清空下拉"。
    # v0.56.191：按钮图标换成 Lucide sprite（原来是 ⟳ 字形），判据钉"用 sprite + 文案在"。
    for token in ("function pullModels(", 'v1("/llm/models"', "datalist",
                  "#i-download", "拉取模型", "modelsList"):
        assert token in html, f"联网取模型缺 {token}"
    # 字形图标只许留在**注释**里（说明"以前是 ⟳"），不许再进可见标记。
    for line in html.splitlines():
        if "⟳" in line:
            assert line.strip().startswith("//") or line.strip().startswith("*"), \
                f"可见标记里还有字形图标：{line.strip()[:90]}"
    body = _fn_body(html, "pullModels")
    assert 'method: "POST"' in body, "取模型走 POST（key 只进请求体，不进 URL）"
    assert "api_key: get(\"api_key\")" in body, "界面刚粘贴、还没保存的 key 要能参与这次请求"
    assert "if (!r.ok)" in body and "d.error" in body, "HTTP 失败要如实报"
    assert "d.ok" in body, "业务失败（ok=false，例如闸门关着）也要走到「如实说」那一支"
    assert "gate_closed" in body, "闸门关着要单独标出来（用户看得懂为什么取不到）"
    assert ".innerHTML = (d.models || [])" in body, "取到了才填下拉"
    # 取不到时**不许**悄悄把下拉清空当作"这家没有模型"
    assert body.index("if (!r.ok)") < body.index(".innerHTML = (d.models || [])"), \
        "顺序：HTTP 失败先返回，别去动下拉"


def test_llm_panel_has_the_verify_button_back():
    """「测试连接」按钮要真的回到面板里、并在面板重建时挂上（脚本顶部那次挂不上）。"""
    html = _html()
    assert 'id="llmVerifyBtn"' in html, "面板里缺「测试连接」按钮"
    render = _fn_body(html, "renderLlm")
    assert '$("llmVerifyBtn").onclick = () => verifyLlm(false)' in render, \
        "面板重建（renderLlm）时要挂上「测试连接」—— 脚本顶部那次它还不存在"
    assert '$("llmSaveBtn").onclick = saveLlmKey' in render, "保存按钮的接法不许变"
    # 这条端点在界面上一直都在调（B1：Go 侧原来没注册 ⇒ 必然 404）。
    assert 'v1("/llm/verify"' in html, "verifyLlm 仍然打 /llm/verify"


# ── v0.56.62（用户新 8 条里的第 6 / 7 / 2 条）───────────────────────────────


def test_entry_and_input_hint_say_natural_language():
    """第 6 条（用户原话：「主页面"直接说人话"改为"自然语言"，输入框下面的"直接说人话即可"改为"自然语言输入"」）。

    拍板口径 = **全站统一**：整个页面里 `直接说人话` 零命中，输入框下那句以 `自然语言输入` 开头。
    后端导航入口本来就叫「自然语言」（`internal/httpapi/httpapi.go:711`，被 http 金标逐字冻着）
    —— 这里只管界面，**不动后端**。
    """
    html = _html()
    assert "直接说人话" not in html, "页面里不许再出现「直接说人话」（用户点名要改，且要全站统一）"
    assert 'title: "自然语言"' in html, "首页欢迎卡第一张的标题要是「自然语言」"
    # v0.56.193：那句脚注**整条删了**（用户：界面 AI 味太重、很多冗余文案）。
    # 改前这里钉的是「它以「自然语言输入」开头」—— 现在它不该存在：回车发送是输入框的常识，
    # 不值得占一行常驻文案（DESIGN.md §10）。⛔ 别把它改回去。
    assert '<div class="foot-hint">' not in _visible_text(html), \
        "输入框下那行脚注 v0.56.193 已删，不许回潮"


def test_library_container_warning_lives_in_topbar_bubble_not_a_banner():
    """模板库不占环境警示横幅；顶栏气泡才是统一入口，选择模板时再即时提示。"""
    html = _html()
    body = _fn_body(html, "renderLibrary")
    assert 'id="libEnvWarn"' not in html and "renderLibraryEnvWarn" not in html, \
        "模板库横幅已由顶栏「待处理」气泡取代，不许回潮"
    assert "lib-warn" not in html, "模板库横幅的样式与容器也一并删除"
    # 用户实际选择模板时的上下文风险提示仍保留。
    assert "这条模板现在跑不了" in body, "点「用这个模板」时那句当场提示不许丢"


def test_container_env_is_refreshed_without_restarting_the_client():
    """第 2 条：Docker 后起也要能自己发现 —— 未就绪时轻节拍重探 + 切回窗口立刻探一次。

    原来页面只在 `boot()` 取一次 `/api/meta` ⇒ 首屏横幅/模板库/点模板三处永不更新，
    而 ⓪ 档窗口没有地址栏 ⇒ 用户只能关掉重开。
    """
    html = _html()
    boot = _fn_body(html, "boot")
    assert "startContainerEnvWatch()" in boot, "boot 之后要挂上重探节拍"
    assert 'addEventListener("visibilitychange"' in boot and 'addEventListener("focus"' in boot, \
        "切回窗口/获得焦点要立刻重探一次"
    fn = _fn_body(html, "refreshContainerEnv")
    assert 'fetch("/api/meta")' in fn, "重探复用 /api/meta（引擎侧本来就是每请求现算）"
    assert "S.meta.container_env = meta.container_env" in fn, \
        "只更新 container_env 这一格（别把入口/模板/版本整页重画）"
    assert "stopContainerEnvWatch()" in fn, "就绪即停（不许长期轮询）"
    watch = _fn_body(html, "startContainerEnvWatch")
    assert "if (!containerEnvWarning()) return;" in watch, "已经就绪时一次都不轮询"
    assert "CONTAINER_ENV_POLL_MS = 45000" in html, "节拍取 45s（探测最坏阻塞 20s，不许更密）"


def test_first_run_setup_uses_a_topbar_bubble_instead_of_main_page_banners():
    """缺少 LLM / 容器环境时，主页面只露一个小入口，详情与跳转放进锚定气泡。"""
    html = _html()
    assert 'id="setupHintsBtn"' in html and 'id="i-alert-triangle"' in html, \
        "顶栏要有低干扰的待处理入口"
    assert "function showHealthPop(" in html and "function renderHealthButton(" in html
    pop = _fn_body(html, "showHealthPop")
    for token in ("openLlmConfig()", "showEnvSteps(env)", 'pop.dataset.side = "bottom"',
                  '"配置模型"', '"补齐容器环境"'):
        assert token in pop, f"待处理气泡缺少 {token}"
    for fn in ("checkLlmFirstRun", "checkContainerEnvFirstRun"):
        body = _fn_body(html, fn)
        assert "addNotice(" not in body, f"{fn} 不许再往主页面塞横幅"
        assert "renderHealthButton()" in body, f"{fn} 要刷新顶栏入口"
    assert "let _llmConfigured = false;" in html, \
        "模型状态未确认时必须保守地显示引导入口"
    assert 'if (group.title === "模型（LLM）") card.id = "setProviders";' in html, \
        "「去配置模型」必须能准确滚到模型供应商分组"


def test_delivery_scope_is_lifted_out_of_the_plan_steps():
    """v0.56.76：计划首项若是「本次交付范围」（固定标记），必须被**拎出来单独高亮**。

    用户原话：「我给 deployfix 一个地址，其中包含前端和后端，但是是分离的仓库，正常来讲应该询问
    用户需要部署哪些吧，而不是自己闷头干只弄出来一个后端，然后直接把前端丢了」。真实事故里范围
    被写在计划第 6 步的自然语言里（原文「按剩余时间决定」），用户点「允许」时**根本看不见**
    自己批的是什么范围。

    判据钉四件事（少一件，范围那一格就不会出现）：
      ① 标记常量在（Go 侧另有一条**两面对账**守卫钉它与 `llm.SiblingScopeMarker` 同源）；
      ② `splitScope` 真的按**首项**前缀判断，并把首项从步骤里摘出去；
      ③ 两个渲染点都真的用了它 —— 对话里的审批卡 + 右栏常驻计划（少任何一个，用户在那一刻
         就看不见范围：批之前看的是审批卡，批之后看的是右栏）；
      ④ 高亮那一格的样式在（否则它只是一个普通 div，等于没高亮）。
    """
    html = _html()
    assert 'const SCOPE_MARKER = "【本次交付范围】";' in html, "标记常量必须在（与 Go 侧同源）"
    fn = _fn_body(html, "splitScope")
    assert "rows[0].startsWith(SCOPE_MARKER)" in fn, "只认**首项**（别到处匹配）"
    assert "rows.slice(1)" in fn, "首项要被摘出去（不许既高亮又在步骤里重复列一遍）"
    assert "scopeBoxHtml" in _fn_body(html, "setPlan"), "右栏常驻计划要用它"
    assert "scopeBoxHtml" in _fn_body(html, "approvalCard"), "对话里的审批卡要用它"
    assert ".scope {" in _css(), "高亮那一格的样式要在"


def test_plan_card_lets_the_user_pick_what_to_deploy():
    """v0.56.77：计划卡上必须**真的有一组勾选框**，勾选集合随审批一起回传。

    用户原话：「为什么部署时没有给我弹出选项选择装哪个，前端一个都没选择」。
    上一版只在卡上"声明"了一句「⏸ 未纳入（用户未选择）」—— 界面**没有可勾的东西**，
    那句话就是假的（没人问过用户）。判据钉六件事（少一件就退回"只声明"）：
      ① `S.approvalUnits` 那张表在 —— **标签不进 HTML 属性**（`esc()` 只转义 `&<>`，
         中文标签里带引号会把属性截断）；
      ② 卡上渲染 `input.unitbox` 且**默认 checked**（探测到的本来就是这个项目的一部分）；
      ③ 勾选按**下标**回查那张表；
      ④ `answerApproval` **只在有勾选框时**才带 `selected`（老客户端 / CLI 的 body 逐字节不变）；
      ⑤ 答完清掉那张表（不留残留）；
      ⑥ 样式在。
    """
    html = _html()
    assert "approvalUnits: {}" in html, "勾选表要在 S 初值里"
    card = _fn_body(html, "approvalCard")
    assert "scope_units" in card, "卡要认引擎下发的 scope_units"
    assert 'class="unitbox"' in card, "要渲染真勾选框"
    assert "checked>" in card, "默认全勾"
    assert card.count("data-unit-idx") >= 1, "勾选按**下标**回查（标签不进属性）"
    # v0.56.79 增补：引擎**主动发**的那张 `kind=="scope"` 卡也必须走同一条勾选渲染
    # —— v0.56.77 的勾选框只认 `kind=="plan"`，而这次事故的会话**一条 submit_plan 都没有**
    # ⇒ 只认 plan 就等于"没交计划 = 没人问用户"，B 那件事（引擎主动问范围）会白问。
    assert '(a.kind === "plan" || a.kind === "scope")' in card, \
        "scope 卡也必须渲染勾选框（只认 plan 的话，没交计划就没人问用户）"
    assert 'a.kind === "scope" ? "本次要部署哪些？"' in html, \
        "scope 卡的标题要跟命令/计划分开（否则显示成「命令执行」，用户不知道在问什么）"
    answer = _fn_body(html, "answerApproval")
    assert "payload.selected = selected" in answer, "勾选要随审批回传"
    assert "if (selected.length) payload.selected = selected;" in answer, \
        "没有勾选时 body 里连 selected 这个键都不该出现"
    assert "delete S.approvalUnits[reqId]" in answer, "答完清掉那张表"
    assert ".scope.pick" in _css(), "勾选框的样式要在"


# ── v0.56.184：回真正的首页 / 清理不跳页首 / 历史会话按周期才变回放 ─────────────
# 用户原话（三条）：
# ① 「清理临时残留时不要清理完成后直接跳到设置页的最上方」；
# ② 「从不同页面返回时要返回真正的首页，也就是带标语的那页，而不是那种空会话然后里面显示
#    改了什么，如果存在进行中的会话那么和原来逻辑一样就也是点击左侧卡片返回」；
# ③ 「会话不要完成后马上变成那种回放状态，设置一个可供自行选择的周期比如说3天，7天之类的
#    再变为那种压缩后的回放状态」。


def test_back_buttons_return_to_the_real_home_page():
    """② 六个「← 返回」必须走 `goHome()`，不能只 `showView("chat")`。

    以前它们都只切视图 ⇒ 回到的是**上一条会话**（或 `clearThread` 手抄的那块没有示例提示的
    简版欢迎区），用户看到的就是「空会话然后里面显示改了什么」。
    """
    html = _html()
    assert "function goHome()" in html, "要有统一的回首页入口"
    for fn in ("closeLibrary", "closeSettings", "closeRemotes", "closeDeployed",
               "closeRemoteSession", "closeLlmConfig"):
        body = _fn_body(html, fn)
        assert "goHome()" in body, f"{fn} 必须回真正的首页（带标语那页），不是上一条会话"
    # 首页要用 boot 时抓下来的那一块（带标语 + 卡片 + 示例提示），不是手抄的简版。
    assert "S.welcomeHTML" in html, "首页欢迎区要有唯一来源（boot 抓的那一份）"
    boot_body = _fn_body(html, "boot")
    assert "S.welcomeHTML = clone.outerHTML" in boot_body, \
        "boot 要把首屏那块欢迎区原样存下来（克隆后清掉内联 display 再存）"
    assert 'clone.style.display = ""' in boot_body, \
        "存之前要清掉 display:none —— 首屏提示会 hideWelcome()，不清就会存下一块隐藏的首页"
    paint = _fn_body(html, "paintWelcome")
    assert "S.welcomeHTML" in paint, "重建首页要用存下来的那一份"
    assert "thread.scrollTop = 0" in paint, "首页要从最上面开始"
    # 进行中的会话不受影响：记进 templatePrevSession（guardRunning 靠它认出"还有会话在跑"）
    home = _fn_body(html, "goHome")
    assert "runningSession()" in home and "S.templatePrevSession = live" in home, \
        "回首页不许把还在跑的会话忘掉（之后起新任务仍要问）"
    assert "/cancel" not in home, "回首页不许取消会话（它要继续跑）"


def test_cleanup_keeps_the_settings_scroll_position():
    """① 清理临时残留后会整页重渲染设置页 —— 必须把滚动位置贴回去。"""
    html = _html()
    body = _fn_body(html, "cleanupStorage")
    assert "loadSettingsKeepingScroll()" in body, \
        "清理完要保持在原地（loadSettings 会把 #settings 的 scrollTop 清成 0）"
    helper = _fn_body(html, "loadSettingsKeepingScroll")
    assert 'const box = $("settings")' in helper, "滚动容器是 #settings（.library）"
    assert "box.scrollTop = keep" in helper, "重渲染后要把位置贴回"
    assert helper.index("scrollTop = keep") > helper.index("await loadSettings()"), \
        "顺序：先记位置、再重渲染、最后贴回"


def test_settings_action_bar_sits_on_the_bottom_edge():
    """设置页滚到底时，保存栏下方不能再露出 `.library` 的 22px 空带。

    `#settings` 本身是独立滚动容器。它沿用 `.library` 的底部内边距时，sticky
    保存栏只会停在内容盒底边，下面仍会露出一条空带。这里同时钉住容器的
    `padding-bottom: 0` 和保存栏的满宽负边距，防止两者只改一半。
    """
    html = _html()
    css = _css()
    assert '<section class="library settings-view" id="settings" hidden>' in html, \
        "设置页要有专用 class，别改到模板库和远程目标共用的 .library"

    settings_start = css.index(".library.settings-view {")
    settings_rule = css[settings_start:css.index("}", settings_start)]
    assert re.search(r"padding-bottom:\s*0(?:px)?\s*;", settings_rule), \
        "设置页容器不能保留底部内边距"

    foot_start = css.index(".set-foot {")
    foot_rule = css[foot_start:css.index("}", foot_start)]
    for declaration, reason in (
        (r"padding:\s*10px 22px\s*;", "保存栏要保留内部留白"),
        (r"margin:\s*0 -22px\s*;", "保存栏要抵消 .library 的水平内边距"),
        (r"position:\s*sticky\s*;", "保存栏仍要吸附在设置页底部"),
        (r"bottom:\s*0\s*;", "保存栏要停在可见区域底边"),
    ):
        assert re.search(declaration, foot_rule), f"{reason}：缺少 {declaration}"


def test_history_sessions_stay_readable_until_the_retention_window_ends():
    """③ 保留期内点开历史会话 = **完整对话**；过了保留期才是「摘要 + 回放」。"""
    html = _html()
    assert "function renderFullTranscript(" in html, "要有「静止摊开完整对话」的渲染"
    full = _fn_body(html, "renderFullTranscript")
    assert "setTimeout" not in full, "完整对话不逐条动画（那是回放的语义）"
    assert "toolCard(" in full, "工具调用也要画成卡片（用户要的是能展开看输出）"
    hist = _fn_body(html, "openHistory")
    assert "row.detail" in hist, "用服务端现算的 `detail` 判档（前端不自己数天数）"
    assert "renderFullTranscript(row.id)" in hist, "保留期内要摊开完整对话"
    assert "detail_days" in hist, "过了保留期要说清周期（可在设置里调长）"
    assert hist.index("renderFullTranscript") < hist.index("const card = document.createElement"), \
        "完整对话在前、结论卡在后"
    # 回放那条路原样保留：过了保留期的会话仍然点「▶ 回放轨迹」。
    replay_body = _fn_body(html, "replay")
    assert "S.browse = true" in replay_body and "S.done = true" in replay_body


# ── v0.56.190：确认卡只问目录 / 提问卡能答 / 接入仓库收成一张卡 ──────────────────
# 用户原话（三条，2026-12-17）：
# ① 「很多仓库是那种前后端共存的，所以只设置一个端口完全没必要，不如不指定让 LLM 自己在部署
#    过程中向用户提问或者直接自动指定端口」；
# ② 「选择文件夹这部分逻辑有点混乱你看看能不能先按你的理解给我说一然后我来确定你来开工」；
# ③ 「这个界面AI味也太重了，很多冗余文案」。


def test_confirm_card_asks_only_for_the_deploy_dir():
    """① 确认卡**只问目录**：端口那一整格下线，提交也不再带 port。

    为什么不问端口：仓库前后端共存时"一个端口"本来就不成立 —— 逼用户填一个等于让模型只起
    一半。改成不问之后端口由模型按项目实际定（终局报告本来就支持多个访问地址）；用户独有的
    约束（"这个项目对外只能用 6300-6400"）由模型用 `ask_user` 在部署过程中当场问。
    """
    html = _html()
    body = _fn_body(html, "confirmCard")
    # ① 提交体里**没有** port（连校验分支都不该留：没有输入框就没有可校验的东西）
    ask = body[body.index("await submitAsk(text"):]
    assert "confirm: true, deploy_dir: deployDir," in ask, "提交只带目录"
    assert "port:" not in ask.split("})")[0], \
        "确认卡不再问端口 ⇒ 提交体里不许再有 port"
    assert "rawPort" not in body, "端口输入框的校验代码要一起删（没有输入框了）"
    # ② 那一格真的不渲染（后端也不再下发 port 这一问）
    assert "data-qid=\"port\"" not in body, "卡片按后端 questions 渲染，port 这一问已经不发了"
    assert "留空 = 不指定" not in body, "那句占位符随端口一起下线"


def test_confirm_card_has_no_redundant_explanations():
    """③ 去 AI 味：确认卡从 6 段文案收到 3 句。

    删掉的三处都在解释"你已经看懂的动作"或"这个界面怎么用"：卡片头那句「点「开始部署」即按此
    执行……」、底部 hint「确认后才会落盘并启动部署……」、以及目录/端口/子文件夹三句并列的 hint。
    留下的三句各自回答一个不同的问题：目录是什么、为什么会有子文件夹那一行、容器环境没就绪会怎样。
    """
    html = _html()
    body = _fn_body(html, "confirmCard")
    # 只看**可见文案**：注释里会出现这些旧句（解释"为什么删"），那不是用户看得见的字。
    visible = _visible_text(html)
    for gone in ("点「开始部署」即按此执行", "确认后才会落盘并启动部署",
                 "端口被占用会先提示"):
        assert gone not in visible, f"冗余文案还留着：{gone}"
    # 澄清卡那一句**保留**：它不是解释动作，是划清这个产品管什么。
    assert "if (clarify) {" in body, "澄清卡仍要挂它那句"


def test_question_card_is_an_answer_box_not_an_approval():
    """① 的配套：模型用 `ask_user` 提问时，卡片是**问答**而不是审批。

    三处必须分开（少一处模型就会收到假话）：
      ① 卡片：没有 `.pl` 三行（那是"要执行的动作"），有候选答案 + 自由输入 + 「回答 / 跳过」；
      ② 提交：用户写的那句话走 `selected[0]`（后端 `AskUser` 取第一条），**不**和勾选框混用；
      ③ 答完**不删卡**：就地写成「你的回答：…」—— 问答是对话内容，删了用户回头无从核对。
    """
    html = _html()
    card = _fn_body(html, "approvalCard")
    assert 'a.kind === "question" ? "有个问题要问你"' in card, "提问卡要有自己的标题"
    assert "const isQuestion = a.kind === \"question\";" in card, "要有一处统一的判档"
    assert "if (!isQuestion) {" in card, "审批的三行（要做什么/会改动什么/风险）不许套在提问上"
    assert '<input class="answer"' in card, "要能自由写答案（问的常常是一句话而不是选项）"
    assert "button.opt" in card, "模型给了候选答案就能点"
    assert ">回答</button>" in card and ">跳过</button>" in card, \
        "按钮是「回答 / 跳过」，不是「允许 / 拒绝」"
    answer = _fn_body(html, "answerApproval")
    assert "if (answerText) payload.selected = [String(answerText)];" in answer, \
        "答案走 selected 那条现成通道（协议面零改动）"
    assert "if (approved && !answerText && units.length" in answer, \
        "提问卡的答案不许再被当成「勾了哪些交付单元」"
    assert "markQuestionAnswered" in answer, "答完就地状态化"
    mark = _fn_body(html, "markQuestionAnswered")
    assert "你的回答：" in mark, "要把答案写回卡片上"
    assert "已跳过" in mark, "跳过也要留痕（模型会按已有证据自己定）"
    assert ".answer" in _css() and ".answers" in _css() and ".answered" in _css(), \
        "输入框 / 候选 / 已答行都要有样式"
    # 快捷键 1 在提问卡上必须让开（那是「回答」的位置，回车才是正路）
    assert 'first.el.dataset.kind === "question" && ev.key === "1"' in html, \
        "全局「1 = 允许」不许抢提问卡的输入"


