"""v0.56.43：打包守卫 —— 客户端必须能弹系统目录选择器（tkinter 要真的在产物里）。

**真机验收抓到的 bug**：界面上「部署地址 → 浏览…」靠 `DeployFix.exe pick-folder` 起子进程
弹 tkinter 目录选择器，而 `render_spec` 的 `excludes` 里写着 `tkinter` → 冻结产物里
`ModuleNotFoundError: No module named 'tkinter'`，按钮点了必然失败。

单测注入 runner，抓不到这种"打包缺件"——所以这里直接**守卫 spec 文本**。
"""

from __future__ import annotations

from pathlib import Path

from deployfix.client_packaging import hidden_imports, render_spec

SRC = Path(__file__).resolve().parents[1] / "python-reference" / "src" / "deployfix"


def _entry() -> Path:
    return SRC


def test_client_spec_keeps_tkinter_and_engine_spec_excludes_it():
    """客户端壳：tkinter 进 hiddenimports **且不在 excludes**；引擎包：继续排除（别白白变大）。"""
    client_spec = render_spec(_entry(), client=True)
    assert "    'tkinter'," in client_spec, "客户端要收 tkinter（浏览… 依赖它）"
    assert "excludes=['pytest', 'unittest', 'pydoc_data']" in client_spec, \
        "客户端**不许**再把 tkinter 排除掉（这正是那个真 bug）"

    engine_spec = render_spec(_entry(), client=False)
    assert "    'tkinter'," not in engine_spec, "引擎包不需要 GUI"
    assert "excludes=['tkinter', 'pytest', 'unittest', 'pydoc_data']" in engine_spec


def test_hidden_imports_include_folder_picker_deps():
    names = hidden_imports(client=True)
    for need in ("tkinter", "tkinter.filedialog", "tkinter.ttk"):
        assert need in names, f"缺 {need}"
    assert "tkinter" not in hidden_imports(client=False)


def test_pick_folder_subcommand_is_registered_hidden():
    """冻结产物里 `-m` 不生效 → 必须有 `pick-folder` 子命令（与 engine serve 同一套约定）。"""
    text = (SRC / "cli" / "main.py").read_text(encoding="utf-8")
    assert '@app.command("pick-folder", hidden=True)' in text
    assert "folder_pick" in text
