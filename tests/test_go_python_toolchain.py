"""Go / Python 工具链（v0.56.39）+ 跨平台地址过滤。

P2 的教训在这里兑现：**不凭记忆写下载地址** —— Go（官方 + 阿里镜像 × windows/linux）
与 Python（python.org embeddable × 两个版本）都是先探测 200 才落表；
探测还暴露了一个真问题：URL 表里同时有 windows 与 linux 的包，install() 会按顺序都试
→ 在 Linux 上可能先下 Windows 的 zip（能下载、也能解包）→ **装出跑不起来的工具链**。
`urls_for()` 现在会按平台过滤，本文件把它钉住。
"""

from __future__ import annotations

from pathlib import Path

from deployfix import toolchain as tc


def test_go_spec_and_platform_filter():
    spec = tc.get_spec("go")
    assert spec is not None and set(tc.supported_versions(spec)) >= {"1.22", "1.23"}
    win = tc.urls_for(spec, "1.22", platform_name="Windows")
    assert win and all("windows" in u or "win-" in u for u in win), win
    assert not any(".linux-" in u for u in win), "Windows 上不该出现 Linux 包"
    linux = tc.urls_for(spec, "1.22", platform_name="Linux")
    assert linux and all("linux" in u for u in linux), linux
    assert not any("windows" in u for u in linux), "Linux 上不该出现 Windows 包"


def test_go_version_from_go_mod(tmp_path: Path):
    (tmp_path / "go.mod").write_text("module x\n\ngo 1.22\n\nrequire (...)\n", encoding="utf-8")
    assert tc.go_version_for(tmp_path) == "1.22"


def test_python_spec_embeddable_layout():
    """Python embeddable 的 `python.exe` 在归档根 → spec 用 `bin = ""`（env 注入按 base 处理）。"""
    spec = tc.get_spec("python")
    assert spec is not None and spec.bin == "", "embeddable 包的可执行文件在安装根"
    urls = tc.urls_for(spec, "3.12")
    assert urls and all("python.org" in u for u in urls)


def test_python_version_from_dotfile_and_pyproject(tmp_path: Path):
    (tmp_path / ".python-version").write_text("3.12.7\n", encoding="utf-8")
    assert tc.python_version_for(tmp_path) == "3.12"
    (tmp_path / ".python-version").unlink()
    (tmp_path / "pyproject.toml").write_text(
        '[project]\nrequires-python = ">=3.10"\n', encoding="utf-8")
    assert tc.python_version_for(tmp_path) == "3.10"


def test_go_and_python_plans(tmp_path: Path):
    (tmp_path / "go.mod").write_text("module x\n\ngo 1.23\n", encoding="utf-8")
    assert tc.go_plan(tmp_path, host_version="1.24.0", installed={})["action"] == "host_ok"
    assert tc.go_plan(tmp_path, host_version="1.21.0", installed={})["action"] == "install"

    (tmp_path / ".python-version").write_text("3.12\n", encoding="utf-8")
    plan = tc.python_plan(tmp_path, host_version="3.9.0", installed={})
    assert plan["action"] == "install" and plan["version"] == "3.12"


def test_tool_plan_unsupported_lists_choices(tmp_path: Path):
    (tmp_path / ".python-version").write_text("3.99\n", encoding="utf-8")
    plan = tc.python_plan(tmp_path, host_version="3.12", installed={})
    assert plan["action"] == "unsupported"
    assert "3.12" in plan["message"] or "3.11" in plan["message"]
