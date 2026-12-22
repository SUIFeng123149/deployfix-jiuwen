"""客户端打包单测（v0.16.0 / P1 交付物 2 第二片）：资产发现 + spec 生成 + 冒烟判定。

**为什么不真跑 PyInstaller**：一次构建要几分钟、且**只能在目标平台本机构建**
（Windows 的 .exe 只能在 Windows 上打）。所以这里测"生成器与判定逻辑"——
真正的一次端到端构建记录在 `docs/release/client-packaging.md`（Linux 产物 + 冒烟实测）。
"""

from __future__ import annotations

import json
import sys
from pathlib import Path

import pytest

from deployfix import client_packaging as cp

SRC = Path(cp.__file__).resolve().parent          # …/src/deployfix（真源码树）


# ── 资产发现（打包漏文件 = 用户那边少东西） ────────────────────────────────

def test_tree_assets_covers_all_non_python_files():
    """契约：源码树里除 *.py 以外的**每个**文件都必须出现在打包清单里。

    漏一个的后果很具体：少一个模板 = 模板库少一项；漏 index.html = 界面白屏。
    """
    tracked = [
        p for p in SRC.rglob("*")
        if p.is_file() and "__pycache__" not in p.parts and p.suffix != ".py"
    ]
    assets = {str(a) for a in cp.tree_assets(SRC)}
    missing = sorted(str(p.relative_to(SRC)) for p in tracked
                     if str(p.relative_to(SRC)) not in assets)
    assert not missing, f"这些文件没进打包清单（用户那边会少）：{missing}"


def test_tree_assets_includes_templates_and_ui():
    assets = {a.as_posix() for a in cp.tree_assets(SRC)}
    assert "web/static/index.html" in assets, "界面页面必须进包（否则打开是白屏）"
    templates = [a for a in assets if a.startswith("intake/templates/") and a.endswith(".toml")]
    assert len(templates) >= 16, f"模板库缺文件：只有 {len(templates)} 个"
    assert "services/container_backends.toml" in assets
    assert "services/toolchains.toml" in assets
    assert "services/versions.toml" in assets


def test_tree_assets_excludes_python_and_caches():
    assets = {a.as_posix() for a in cp.tree_assets(SRC)}
    assert not [a for a in assets if a.endswith(".py")], "源码由 PyInstaller 自己分析，不该进 datas"
    assert not [a for a in assets if "__pycache__" in a]


def test_tree_assets_missing_dir_raises():
    with pytest.raises(FileNotFoundError):
        cp.tree_assets(SRC / "不存在的目录")


# ── spec 生成 ─────────────────────────────────────────────────────────────

def test_render_spec_is_valid_python_and_has_entry():
    text = cp.render_spec(SRC)
    compile(text, "client.spec", "exec")               # spec 就是 Python：能被编译
    assert "__main__.py" in text, "入口必须是 __main__.py（无参数=双击进壳）"
    assert "COLLECT(" in text, "onedir 必须用 COLLECT（否则 PyInstaller 会产出单文件）"
    assert "exclude_binaries=True" in text
    assert "console=True" in text


def test_render_spec_lists_every_asset():
    text = cp.render_spec(SRC)
    for rel in cp.tree_assets(SRC):
        assert rel.as_posix() in text, f"spec 里少了数据文件 {rel}"


def test_render_spec_client_toggle():
    with_gui = cp.render_spec(SRC, client=True)
    without = cp.render_spec(SRC, client=False)
    assert "collect_all(pkg)" in with_gui and "'webview'" in with_gui
    assert "collect_all(pkg)" not in without, "无 GUI 构建机不该收 pywebview"
    assert "deployfix.client" in with_gui and "deployfix.client" in without


def test_render_spec_windowed_and_icon():
    text = cp.render_spec(SRC, console=False, icon="/tmp/app.ico")
    assert "console=False" in text and "icon=r'/tmp/app.ico'" in text

# 2026-10-24 退役（`DECISIONS` D85）：下面两条用例验的是 **Python 版打包路径**
# （`python -m deployfix.client_packaging`）与仓库里的 `assets/deployfix.{ico,png}`。
# 这两样在 Go 化时都已归档/移除（`python-reference/`、Go 版安装器走 `_scratch/build_setup_release.sh`），
# 留着只会让 `pytest` 长期挂着「4 failed」这种假红 —— 灰/红都不是结论。
# 现在的等价判据：`acceptance/66`（安装器载荷版本）、`_scratch/build_setup_release.sh` 的
# `PE_RSRC_CHECK`（图标资源段）。
def test_render_spec_missing_entry_raises(tmp_path):
    with pytest.raises(FileNotFoundError):
        cp.render_spec(tmp_path)


def test_hidden_imports_documented_set():
    names = cp.hidden_imports()
    for required in ("deployfix.client", "deployfix.setup_wizard", "uvicorn.lifespan.on"):
        assert required in names
    # v0.56.43：客户端还要收 tkinter（`pick-folder` 弹目录选择器）；非客户端（引擎包）不收。
    assert "tkinter" in names
    without_client_extras = [n for n in names
                             if not n.startswith("pywebview") and not n.startswith("tkinter")]
    assert cp.hidden_imports(client=False) == without_client_extras


# ── 平台标识与产物定位 ────────────────────────────────────────────────────

def test_platform_key_is_explicit_not_guessed():
    key = cp.platform_key()
    system, _, machine = key.partition("-")
    assert system in {"windows", "linux", "darwin"}
    assert machine, "必须带架构（产物只属于构建机平台）"


def test_find_exe_onedir_layout(tmp_path):
    """PyInstaller 6 的 onedir 布局：`dist/<name>/<name>`（同目录还有 `_internal/`）。"""
    exe = tmp_path / "DeployFix" / "DeployFix"
    exe.parent.mkdir(parents=True)
    exe.write_text("#!/bin/sh\n")
    exe.chmod(0o755)
    (exe.parent / "_internal").mkdir()
    assert cp._find_exe(tmp_path) == exe
    assert cp._find_exe(tmp_path, "DeployFix") == exe


def test_find_exe_windows_suffix(tmp_path):
    exe = tmp_path / "妙手" / "妙手.exe"
    exe.parent.mkdir(parents=True)
    exe.write_bytes(b"MZ")
    assert cp._find_exe(tmp_path, "妙手") == exe


def test_find_exe_returns_none_when_absent(tmp_path):
    assert cp._find_exe(tmp_path) is None


# ── P4 平台矩阵：三平台标识 + 产物命名（真机只验到 windows/linux，macOS 靠契约钉住） ──

def test_platform_key_matrix(monkeypatch):
    """三平台都要能算出标识，且用**统一词表**（v0.56.44：`darwin`→`macos`、`aarch64`→`arm64`）。"""
    import platform as _platform

    from deployfix import artifacts

    for system, machine, expected in (("Windows", "AMD64", "windows-x86_64"),
                                      ("Linux", "x86_64", "linux-x86_64"),
                                      ("Linux", "aarch64", "linux-arm64"),
                                      ("Linux", "arm64", "linux-arm64"),
                                      ("Darwin", "arm64", "macos-arm64"),
                                      ("Darwin", "x86_64", "macos-x86_64")):
        monkeypatch.setattr(_platform, "system", lambda s=system: s)
        monkeypatch.setattr(_platform, "machine", lambda m=machine: m)
        assert cp.platform_key() == expected, f"{system}/{machine}"
        assert artifacts.platform_key(system, machine) == expected, f"{system}/{machine}"


def test_platform_key_agrees_with_installer(monkeypatch):
    """**跨模块一致性**：打包模块与安装器模块**各有一份**平台标识实现，而产物清单里的
    `platform` 会被安装器拿去与目标机比对 —— 两边一旦漂移，就会出现"产物明明是给这个平台的，
    却被判不匹配/被拒装"。这条测试是唯一的防漂移手段（改任一份都会在这里炸）。

    做法：对同一组 `(system, machine)`，两边算出的字符串必须逐字相同。
    """
    import platform as _platform

    from deployfix import client_installer as ci

    for system, machine in (("Windows", "AMD64"), ("Windows", "ARM64"),
                            ("Linux", "x86_64"), ("Linux", "aarch64"),
                            ("Darwin", "arm64"), ("Darwin", "x86_64"),
                            ("FreeBSD", "amd64")):
        monkeypatch.setattr(_platform, "system", lambda s=system: s)
        monkeypatch.setattr(_platform, "machine", lambda m=machine: m)
        assert cp.platform_key() == ci.platform_key(system, machine), f"{system}/{machine}"


def test_zip_client_default_name_carries_platform_key(tmp_path, monkeypatch):
    """默认 zip 名 = 标准交付物名（**平台 + 版本都在名字里**）+ 落 `dist/artifacts/`。"""
    monkeypatch.chdir(tmp_path)
    out = tmp_path / "dist" / "build" / "client-linux-x86_64"
    (out / "dist" / "DeployFix").mkdir(parents=True)
    exe = out / "dist" / "DeployFix" / "DeployFix"
    exe.write_text("#!/bin/sh\n")
    exe.chmod(0o755)
    zip_path = cp.zip_client(out)
    from deployfix import __version__

    assert zip_path.name == f"deployfix-client-{cp.platform_key()}-{__version__}.zip"
    assert zip_path.parent.name == "artifacts", "交付物要落 dist/artifacts/"
    assert zip_path.is_file()


# ── 冒烟判定（走真 subprocess → 真脚本产物） ───────────────────────────────

def make_fake_exe(tmp_path: Path, outputs: dict[str, str],
                  codes: dict[str, int] | None = None) -> Path:
    """造一个"假产物"：把首个参数当命令，从映射表里取输出与退出码。

    用真脚本 + 真 `subprocess`，所以测的是**冒烟判定链路本身**（含解码、超时、退出码）。
    """
    exe = tmp_path / "DeployFix"
    cases = []
    for cmd, out in outputs.items():
        first = cmd.split()[0]
        code = (codes or {}).get(cmd, 0)
        cases.append(f"  {first}) printf '%s' {_sh_quote(out)}; exit {code} ;;")
    exe.write_text("#!/bin/sh\nfirst=\"$1\"\ncase \"$first\" in\n"
                   + "\n".join(cases) + "\n  *) exit 0 ;;\nesac\n", encoding="utf-8")
    exe.chmod(0o755)
    return exe


def _sh_quote(text: str) -> str:
    return "'" + text.replace("'", "'\\''") + "'"


def test_smoke_runs_version_and_templates(tmp_path):
    exe = make_fake_exe(tmp_path, {
        "version": "妙手（DeployFix）v0.16.0",
        "templates --json": json.dumps([{"key": "redis"}, {"key": "mysql"}]),
    })
    results = cp.smoke_test(exe, timeout=30)
    assert [c for c, _, _ in results] == ["version", "templates --json"]
    assert all(passed for _, passed, _ in results)
    assert "0.16.0" in results[0][2]


def test_smoke_fails_when_templates_not_bundled(tmp_path):
    """模板库空 = 资产没进包 —— 这类问题在开发机上永远看不出来，必须冒烟挡住。"""
    exe = make_fake_exe(tmp_path, {"version": "v0.16.0", "templates --json": "[]"})
    results = cp.smoke_test(exe, timeout=30)
    assert [p for c, p, _ in results if c == "templates --json"] == [False]


def test_smoke_fails_on_nonzero_exit(tmp_path):
    exe = make_fake_exe(tmp_path, {"version": "boom"}, codes={"version": 2})
    assert [p for c, p, _ in cp.smoke_test(exe, timeout=30) if c == "version"] == [False]


def test_smoke_reports_missing_binary_gracefully():
    results = cp.smoke_test("/nonexistent/deployfix-测试", timeout=10)
    assert len(results) == 2
    assert all(not passed for _, passed, _ in results)


def test_smoke_fails_when_no_url_printed(tmp_path):
    exe = make_fake_exe(tmp_path, {"version": "v0.16.0",
                                   "templates --json": '[{"key":"a"},{"key":"b"}]',
                                   "client": "什么都没打"})
    results = cp.smoke_test(exe, timeout=60, live=True)
    live_results = [r for r in results if r[0].startswith("client")]
    assert live_results and live_results[0][1] is False
    assert "没打出界面地址" in live_results[0][2]


def test_templates_ok_requires_two_entries():
    assert cp._templates_ok('[{"key": "a"}, {"key": "b"}]')
    assert not cp._templates_ok('[{"key": "a"}]')
    assert not cp._templates_ok("不是 JSON")


def test_first_url_extracts_from_cli_output():
    text = "引擎已就绪：http://127.0.0.1:8988\n✓ 界面地址 http://127.0.0.1:8988（窗口后端：none）"
    assert cp._first_url(text) == "http://127.0.0.1:8988"
    assert cp._first_url("没有地址") == ""


def test_http_probe_local_server():
    """真起一个 HTTP 服务验 `_http_probe`（协议层不 mock）。"""
    import http.server
    import threading

    class Handler(http.server.BaseHTTPRequestHandler):
        def do_GET(self):
            body = b"<title>DeployFix</title>"
            self.send_response(200)
            self.send_header("Content-Length", str(len(body)))
            self.end_headers()
            self.wfile.write(body)

        def log_message(self, *_a):                          # 静音
            return

    server = http.server.HTTPServer(("127.0.0.1", 0), Handler)
    thread = threading.Thread(target=server.serve_forever, daemon=True)
    thread.start()
    try:
        status, body = cp._http_probe(f"http://127.0.0.1:{server.server_port}/", timeout=10)
        assert status == 200 and "DeployFix" in body
    finally:
        server.shutdown()
        server.server_close()


# ── 清单形状 ──────────────────────────────────────────────────────────────

def test_result_manifest_shape(tmp_path):
    result = cp.ClientBuildResult(out_dir=tmp_path, exe=tmp_path / "DeployFix",
                                  platform="linux-x86_64", version="0.16.0",
                                  file_count=10, size_bytes=1234, data_files=20,
                                  smoke=[("version", True, "ok")])
    payload = json.loads(json.dumps(result.to_dict()))
    assert payload["ok"] is True
    assert payload["platform"] == "linux-x86_64"
    assert payload["data_files"] == 20
    assert payload["smoke"][0] == {"cmd": "version", "passed": True, "output": "ok"}


def test_result_not_ok_without_smoke(tmp_path):
    assert cp.ClientBuildResult(out_dir=tmp_path, exe=tmp_path / "DeployFix").ok is False, \
        "没跑过冒烟就不算构建成功"


def test_result_not_ok_when_any_check_failed(tmp_path):
    result = cp.ClientBuildResult(out_dir=tmp_path, exe=tmp_path / "DeployFix",
                                  smoke=[("version", True, ""), ("templates --json", False, "")])
    assert result.ok is False


def test_find_pyinstaller_uses_current_interpreter():
    found = cp.find_pyinstaller(sys.executable)
    assert found is not None, "dev 组已装 pyinstaller；None 说明环境缺依赖"
    assert found[:2] == [sys.executable, "-m"]


def test_build_client_fails_clearly_without_pyinstaller(tmp_path, monkeypatch):
    """缺 PyInstaller 要**明确报缺依赖**（而不是丢一堆 traceback），且不留产物目录。"""
    monkeypatch.setattr(cp, "find_pyinstaller", lambda *_a, **_k: None)
    out = tmp_path / "out"
    with pytest.raises(RuntimeError, match="找不到 PyInstaller"):
        cp.build_client(out)
    assert not (out / "dist").exists(), "失败时不该产出 dist（避免误当成功产物）"
