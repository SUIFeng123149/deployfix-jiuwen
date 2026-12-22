"""设置页 spec 与表单的回归。

覆盖：
1. 预算参数不再出现在设置页（部署会话已不走预算闸门）；
2. 模型供应商输入框太小（原来 5 列表格把 base_url/密钥压成一条缝）→ 现在卡片化、整行铺开；
   并锁住"改了 DOM 必须同步改采集器"这个坑（否则保存静默丢数据）。
"""

from __future__ import annotations

import json
import re
from pathlib import Path

from deployfix import settings as st

# v0.56.56 换锚（`DECISIONS` D66）：设置页表单的判据以**产品界面源**（Go 那份）为准。
UI = Path(__file__).resolve().parents[1] / "src" / "internal" / "webstatic" / "static" / "index.html"
DEFAULT_TOML = Path(__file__).resolve().parents[1] / "src" / "internal" / "config" / "default_config.toml"

BUDGET_ITEMS = [
    "agent.budget_tokens",
    "agent.budget_warn_pct",
    "agent.budget_ask_pct",
    "agent.closure_reserve_pct",
]


def test_budget_items_are_hidden_from_settings():
    catalog = json.loads(
        (UI.parents[2] / "settings" / "catalog.json").read_text(encoding="utf-8"))
    runtime = next(g for g in catalog["groups"] if g["key"] == "runtime")
    paths = {i["path"] for i in runtime["items"]}
    for path in BUDGET_ITEMS:
        assert path not in paths, f"{path} 不应再占用设置页"
    assert "agent.max_iterations" not in paths, "DeployFix 自设的轮次上限已移除"
    assert "agent.continuation_rounds" not in paths
    assert "agent.max_continuations" not in paths


def test_budget_items_stay_out_of_settings_snapshot():
    # 产品界面源是 Go 的 catalog.json；Python `st` 是归档参考实现，不作为这一版界面判据。
    catalog = json.loads(
        (Path(__file__).resolve().parents[1] / "src" / "internal" / "settings" / "catalog.json")
        .read_text(encoding="utf-8"))
    specs = {}
    for group in catalog["groups"]:
        for item in group["items"]:
            specs[item["path"]] = item
    for hidden in BUDGET_ITEMS:
        assert hidden not in specs, f"{hidden} 不应再出现在设置页"
    for removed in ("agent.max_iterations", "agent.continuation_rounds",
                    "agent.max_continuations"):
        assert removed not in specs, f"DeployFix 自设的轮次额度 {removed} 必须从设置页移除"
    assert "approval.timeout_s" not in specs, "审批等待不应再受产品配置的时限约束"
    defaults = DEFAULT_TOML.read_text(encoding="utf-8")
    assert re.search(r"^budget_tokens\s*=\s*0\b", defaults, re.MULTILINE), \
        "底层配置继续保留 budget_tokens，旧配置仍可读取"
    for removed in ("max_iterations", "continuation_rounds", "max_continuations"):
        assert not re.search(rf"^{removed}\s*=", defaults, re.MULTILINE), \
            f"default_config.toml 不应再包含已移除的轮次额度 {removed}"
    approval = re.search(r"^\[approval\]\s*$(.*?)(?=^\[|\Z)", defaults,
                         re.MULTILINE | re.DOTALL)
    assert approval and not re.search(r"^timeout_s\s*=", approval.group(1), re.MULTILINE), \
        "default_config.toml 的审批设置不应再包含等待超时"


# ── ② 供应商表单：卡片化 + 采集器同步 ─────────────────────────────────────
def _html() -> str:
    return UI.read_text(encoding="utf-8")


def test_provider_editor_is_card_based_not_squeezed_table():
    html = _html()
    assert ".prov-card" in html and ".prov-field" in html, "供应商应渲染为卡片+整行字段"
    assert ".set-row.wide" in html, "宽表单要整行铺开（否则被窄控件列压成一条缝）"
    assert "grid-template-columns: 96px 1fr" in html, "字段标签与输入框应为两列网格"
    assert 'min-width: 0' in html


def test_provider_collector_matches_new_dom():
    """改 DOM 不同步改采集器 = 保存静默丢数据（v0.48.0 的教训，v0.50.0 又栽了一次）。

    v0.48.0 改成卡片后采集器写死 `#set-providers`（页面里没有这个 id）→ 供应商保存无效；
    现在改成"渲染即登记 collect()"，本测试锁住这条链路与 data-role 取值。
    """
    html = _html()
    assert "S.setEditors[item.path] = editor.collect;" in html, "渲染要登记取值方法"
    assert 'card.querySelector(`[data-role="${role}"]`)' in html, "卡片字段按 data-role 取值"


def test_provider_row_masks_the_key_and_has_no_reveal_button():
    """v0.56.62（用户新 8 条里的第 8 条）：密钥只显示**中间省略的掩码**，且**不许有显示按钮**。

    后端从不回显真 key（`providerRows` 里 `api_key` 恒空、另给 `key_hint` = 首 6 + `…` + 末 4，
    位数本就比原 key 短）⇒ 旧的「显示/隐藏」按钮**点不出任何东西**，是死按钮。
    掩码只进**占位符**；输入框的值恒为空 —— 空值 = "不改动"（下面那条"留空 = 保持原 key"
    的语义必须继续成立，绝不能让掩码被当成新 key 提交回去）。
    """
    html = _html()
    assert 'key.input.type = key.input.type === "password" ? "text" : "password"' not in html, \
        "不许再有「显示/隐藏」按钮（后端不回显真 key，那个按钮点不出任何东西）"
    assert 'placeholder: row.has_key ? `已配置 ${row.key_hint || ""}（留空 = 不改动）` : "粘贴 API key"' in html, \
        "掩码要来自后端给的 `key_hint`（中间省略、位数比原 key 短）"
    assert "key.input.dataset.basePlaceholder = key.input.placeholder;" in html, \
        "预设下拉要**拼接**而不是覆盖那句掩码提示（否则选中预设后掩码就看不见了）"


# ── 保存链路（v0.50.0：真机事故——供应商保存没生效）─────────────────────────
def test_provider_collector_is_render_sourced():
    """真因：采集器查 `#set-providers`，而卡片化后页面里**没有这个 id** → 永远采集为空。

    修法：编辑器自己暴露 collect()，渲染时登记到 S.setEditors[path]（渲染与取值同源）；
    退化路径也必须按渲染器确实设置过的 data-path 限定。这条测试专门防止"死选择器"复现。
    """
    html = _html()
    assert "wrap.collect = () => {" in html, "编辑器要自己暴露取值方法"
    assert "S.setEditors[item.path] = editor.collect;" in html, "渲染时要登记取值方法"
    assert "const collect = S.setEditors[item.path];" in html, "采集要优先用登记的方法"
    assert 'document.querySelectorAll(`[data-path="${item.path}"] .prov-card`)' in html, \
        "退化路径要按 data-path（渲染器确实设了 dataset.path）"
    # 死选择器：只允许出现在注释里
    for i, line in enumerate(html.splitlines(), start=1):
        if "set-providers" in line:
            assert line.strip().startswith("//") or "曾写死" in line or "原来靠" in line, \
                f"L{i} 仍在用不存在的 #set-providers：{line.strip()[:90]}"


def test_other_kinds_are_render_sourced():
    """顺手核查其他设置项：bool/choice/text/number 都用 _ctlId(path)（渲染与采集同源）。"""
    html = _html()
    assert "function _ctlId(path) { return \"set-\" + path.replace(/\\./g, \"-\"); }" in html
    for token in ('box.id = _ctlId(item.path);', 'sel.id = _ctlId(item.path);'):
        assert token in html, f"{token} 缺失（会导致该项静默不保存）"
    assert "$(_ctlId(item.path))" in html, "采集要按同一个 id 生成规则取值"


def test_client_refuses_to_submit_empty_providers():
    html = _html()
    assert "没有读到模型供应商的输入行" in html, "采集为空要报错，不许静默提交空列表"
    assert "保存失败：" in html and "catch (e) {" in html


def test_server_rejects_empty_providers_with_actionable_message():
    """服务端安全网（行为由 tests/test_settings.py::test_providers_validation 覆盖）：
    文案必须点出"是界面没读到行"，否则用户只会看到"至少要保留一个"却不知道怎么办。"""
    from deployfix import settings as st

    current = {"llm": {"providers": [{"name": "deepseek", "api_key": "sk-x"}]}}
    try:
        st.normalize_providers([], current)
    except st.SettingsError as exc:
        text = str(exc)
    else:                                    # pragma: no cover
        raise AssertionError("空列表必须被拒绝")
    assert "至少要保留一个模型供应商" in text
    assert "刷新页面" in text, "要给出可行动的下一步"
    out = st.normalize_providers(
        [{"name": "deepseek", "model": "deepseek-chat",
          "base_url": "https://api.deepseek.com/v1", "api_key": ""}], current)
    assert out and out[0]["api_key"] == "sk-x", "留空 = 保持原 key 的语义不能丢"
