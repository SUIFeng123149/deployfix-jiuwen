"""Node.js 工具链（v0.56.38）：与 JDK 同一套机制，但**URL 先探测再落表**。

`[node]` 的三个版本（18/20/22）的 Windows x64 直链都是**发过 HEAD 请求确认 200** 才写进来的
（官方 + 阿里镜像各一条）。Linux/macOS 的包是 `.tar.xz`，我还没验证 —— **故意不写**，
不凭记忆编地址（404 的地址比缺一条更糟）。

本文件验：spec 能读、URL 是"验证过的那几条"、需求提取（.nvmrc / package.json engines）、
以及处置结论与 java 同形。
"""

from __future__ import annotations

import json
from pathlib import Path

from deployfix import toolchain as tc


def test_node_spec_has_verified_versions():
    spec = tc.get_spec("node")
    assert spec is not None, "必须有 [node] spec"
    assert set(tc.supported_versions(spec)) >= {"18", "20", "22"}
    urls = tc.urls_for(spec, "20")
    assert urls, "node 20 要有下载地址"
    assert all("win-x64.zip" in u for u in urls), "只登记验证过的 win-x64 直链"
    assert any("nodejs.org" in u for u in urls) and any("aliyun" in u for u in urls), \
        "官方源与国内镜像各一条"


def test_node_platform_tokens_differ_from_java():
    """Node 的归档名用 `win/linux/darwin`，Adoptium 用 `windows/linux/mac` —— 别混。"""
    assert tc._platform_tokens("Windows", spec_key="node")[0] == "win"
    assert tc._platform_tokens("Linux", spec_key="node")[0] == "linux"
    assert tc._platform_tokens("Darwin", spec_key="node")[0] == "darwin"
    assert tc._platform_tokens("Windows", spec_key="java")[0] == "windows"


def test_node_version_from_nvmrc_and_package_json(tmp_path: Path):
    (tmp_path / ".nvmrc").write_text("v20.11.0\n", encoding="utf-8")
    assert tc.node_version_for(tmp_path) == "20", ".nvmrc 优先（项目自己钉的）"
    (tmp_path / ".nvmrc").unlink()
    (tmp_path / "package.json").write_text(
        json.dumps({"engines": {"node": ">=18.0.0 <21"}}), encoding="utf-8")
    assert tc.node_version_for(tmp_path) == "18", "没有 .nvmrc 时读 engines.node 的下限"


def test_node_plan_host_ok_and_install(tmp_path: Path):
    (tmp_path / "package.json").write_text(json.dumps({"engines": {"node": ">=20"}}),
                                          encoding="utf-8")
    ok = tc.node_plan(tmp_path, host_version="22.11.0", installed={})
    assert ok["action"] == "host_ok" and ok["version"] == "22"
    need = tc.node_plan(tmp_path, host_version="16.20.2", installed={})
    assert need["action"] == "install" and need["version"] == "20"


def test_node_plan_missing(tmp_path: Path):
    plan = tc.node_plan(tmp_path, host_version="", installed={})
    assert plan["action"] == "missing" and "Node" in plan["message"]
