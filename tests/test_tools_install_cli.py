"""`deployfix tools install --version`（v0.56.37）。

上一轮的 known issue：自检的 fix 文案给了这条命令，但 CLI 没有 `--version` —— 照着跑会报错。
本文件把"这条命令真的能跑、且版本语义正确"钉住（全部打桩，不联网不下载）：
- `--version 17` → 传给 `install(version="17")`，并写入 `[toolchain].java_version`（装完即用它）；
- 不支持的版本 → 明确报错并**列出可选项**（不许静默装成默认版本）；
- 不带 `--version` → 打印支持的版本列表。
"""

from __future__ import annotations

import pytest
from typer.testing import CliRunner

from deployfix import toolchain as tc
from deployfix.cli.main import app

runner = CliRunner()


@pytest.fixture
def calls(monkeypatch) -> list[dict]:
    seen: list[dict] = []

    def fake_install(spec, config=None, *, progress=None, fetcher=None, timeout=180, version=""):
        seen.append({"key": spec.key, "version": version,
                     "java_version_cfg": ((config or {}).get("toolchain") or {}).get("java_version")})
        return f"/tools/{spec.key}-{version or spec.version}"

    monkeypatch.setattr(tc, "install", fake_install)
    monkeypatch.setattr("deployfix.cli.main.load_config", dict)
    return seen


def test_install_with_version(calls):
    result = runner.invoke(app, ["tools", "install", "java", "--version", "17"])
    assert result.exit_code == 0, result.output
    assert calls and calls[0]["version"] == "17", "要装的是指定版本"
    assert calls[0]["java_version_cfg"] == "17", "装完要让 toolchain_env 选中这个版本"
    assert "java-17" in result.output


def test_install_rejects_unsupported_version(calls):
    result = runner.invoke(app, ["tools", "install", "java", "--version", "25"])
    assert result.exit_code == 1
    assert "不支持版本 25" in result.output
    assert "17" in result.output and "21" in result.output, "要列出可选项"
    assert calls == [], "不许静默装成默认版本"


def test_install_without_version_lists_choices(calls):
    result = runner.invoke(app, ["tools", "install", "java"])
    assert result.exit_code == 0
    assert "支持多个版本" in result.output and "17" in result.output
    assert calls and calls[0]["version"] == "", "不带 --version 时走默认版本"


def test_unknown_key_is_rejected(calls):
    result = runner.invoke(app, ["tools", "install", "cobol"])
    assert result.exit_code == 1 and "未知工具链" in result.output
