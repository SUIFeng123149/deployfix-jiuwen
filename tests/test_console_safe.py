"""控制台输出安全层单测（v0.24.0）：中文 Windows 的 GBK 不该把 CLI 打崩。

**这个 bug 是在真 Windows 上构建客户端时被抓到的**：

```
$ DeployFix.exe client --url-only
UnicodeEncodeError: 'gbk' codec can't encode character '\u2713' ('✓')
```

Windows 中文版 stdout 是 cp936，`✓/✗/⚠/→` 都不在里面 → Rich 写控制台时抛异常，**整条命令失败**。
Linux/WSL（UTF-8）永远测不出来 —— 好在**用 `PYTHONIOENCODING=gbk` 就能在 Linux 上复现同一条路径**
（见最后一个测试：真起子进程跑 CLI，断言退出码 0 且无 traceback）。
"""

from __future__ import annotations

import os
import subprocess
import sys
import unicodedata
from pathlib import Path

import pytest

from deployfix.ui.console_safe import (
    SYMBOL_FALLBACK,
    SafeConsole,
    can_encode,
    harden_streams,
    safe_text,
    target_encoding,
)

REPO = Path(__file__).resolve().parents[1]


# ── 编码判定 ───────────────────────────────────────────────────────────────

def test_can_encode_gbk_vs_utf8():
    assert can_encode("引擎已就绪", "utf-8")
    assert can_encode("引擎已就绪", "gbk"), "中文本身 GBK 能表示"
    # GBK **没有**对勾/叉号/警告/emoji —— 这就是崩溃源头（实测确认）
    for symbol in ("✓", "✔", "✗", "✘", "⚠", "🩺", "📦", "🖧", "✦", "•"):
        assert not can_encode(symbol, "gbk"), f"{symbol} 竟然能编码？"
        assert can_encode(symbol, "utf-8")
    # 但 GBK **有**箭头、破折号、省略号、约等号 —— 这些不该被降级（少改一点是一点）
    for symbol in ("→", "←", "·", "…", "—", "≈", "≤", "≥"):
        assert can_encode(symbol, "gbk"), f"{symbol} 在 GBK 里，不该降级"
        assert can_encode(symbol, "utf-8")


def test_can_encode_never_raises_on_bad_encoding():
    assert can_encode("x", "根本不是编码") is False
    assert can_encode("x") in (True, False)


def test_target_encoding_defaults_to_utf8_for_unknown_stream():
    assert target_encoding(object()) == "utf-8"


# ── 符号降级 ───────────────────────────────────────────────────────────────

@pytest.mark.parametrize(("raw", "expected"), [
    ("✓ 界面地址", "OK 界面地址"),
    ("✗ 失败", "x 失败"),
    ("⚠ 警告", "! 警告"),
    ("🖧 远程目标", "[R] 远程目标"),
    ("[green]✓ 已安装[/green]", "[green]OK 已安装[/green]"),
    ("a → b", "a → b"),                    # GBK 能表示 → 保持原样（不无谓降级）
])
def test_safe_text_maps_symbols_for_gbk(raw: str, expected: str):
    assert safe_text(raw, encoding="gbk") == expected


def test_safe_text_is_identity_for_utf8():
    """UTF-8 环境输出**完全不变**（不能为了 Windows 牺牲其它平台的观感）。"""
    for text in ("✓ 界面地址", "✗ 失败", "→", "🖧 远程目标"):
        assert safe_text(text, encoding="utf-8") == text


def test_safe_text_keeps_chinese_in_gbk():
    assert safe_text("✓ 引擎已就绪：http://127.0.0.1:8988", encoding="gbk") == \
        "OK 引擎已就绪：http://127.0.0.1:8988"


def test_safe_text_output_always_encodable():
    """契约：`safe_text` 的返回值必须能被目标编码编码（否则防不住崩溃）。"""
    samples = ["✓✗⚠→·…—🩺📦🖧✦•", "✓ 中文 ✓", "".join(SYMBOL_FALLBACK)]
    for sample in samples:
        assert can_encode(safe_text(sample, encoding="gbk"), "gbk"), sample


def test_safe_text_falls_back_question_mark_for_unknown_chars():
    """符号表没覆盖的字符：降级成 `?`，**绝不抛**（保住"输出失败 ≠ 命令失败"）。"""
    weird = "\U0001f4a5"                       # 💥（emoji，GBK 无，也不在符号表里）
    out = safe_text(f"boom {weird} boom", encoding="gbk")
    assert can_encode(out, "gbk") and "boom" in out and "?" in out


def test_every_fallback_symbol_is_pure_ascii():
    """降级结果必须是 ASCII（否则等于没降级）。"""
    for symbol, fallback in SYMBOL_FALLBACK.items():
        assert fallback.isascii(), f"{symbol} → {fallback} 不是 ASCII"
        assert unicodedata.category(symbol) not in {"Cc", "Cf"}


# ── 流加固 ─────────────────────────────────────────────────────────────────

def test_harden_streams_is_idempotent_and_safe():
    handled = harden_streams()
    assert isinstance(handled, list)
    assert harden_streams() == handled, "重复调用应当稳定（幂等）"


def test_harden_streams_survives_stream_without_reconfigure(monkeypatch):
    class Bare:
        encoding = "gbk"

    monkeypatch.setattr(sys, "stdout", Bare())
    monkeypatch.setattr(sys, "stderr", Bare())
    assert harden_streams() == []                     # 不抛、跳过
    monkeypatch.undo()


# ── SafeConsole 代理 ───────────────────────────────────────────────────────

class _FakeConsole:
    def __init__(self) -> None:
        self.written: list[str] = []
        self.json: list[str] = []

    def print(self, *objects, **_kwargs):
        self.written.extend(str(obj) for obj in objects)

    def print_json(self, data=None, **_kwargs):
        self.json.append(str(data))

    def other_method(self) -> str:
        return "透传成功"


def test_safe_console_degrades_symbols_for_gbk(monkeypatch):
    fake = _FakeConsole()
    console = SafeConsole(fake)
    monkeypatch.setattr(sys, "stdout", type("S", (), {"encoding": "gbk"})())
    console.print("[green]✓ 就绪[/green]")
    console.print_json('{"ok": true, "note": "✓ 已校验"}')
    assert fake.written == ["[green]OK 就绪[/green]"]
    assert fake.json == ['{"ok": true, "note": "OK 已校验"}']


def test_safe_console_keeps_utf8_output(monkeypatch):
    fake = _FakeConsole()
    console = SafeConsole(fake)
    monkeypatch.setattr(sys, "stdout", type("S", (), {"encoding": "utf-8"})())
    console.print("✓ 就绪")
    assert fake.written == ["✓ 就绪"]


def test_safe_console_passes_through_unknown_attributes():
    fake = _FakeConsole()
    assert SafeConsole(fake).other_method() == "透传成功"


def test_safe_console_keeps_non_string_objects():
    """非字符串对象（Rich 表格、Panel 等）原样传给 Rich，不做 str 化。"""
    fake = _FakeConsole()
    marker = object()
    SafeConsole(fake).print(marker)
    assert fake.written and fake.written[0] == str(marker)


# ── 端到端：真子进程 + GBK 输出（复现 Windows 现场） ──────────────────────

def _run_cli_gbk(args: list[str], *, home: Path) -> subprocess.CompletedProcess:
    """在 **GBK 输出环境**下跑真 CLI（与中文 Windows 的控制台编码一致）。"""
    env = dict(os.environ)
    env["PYTHONIOENCODING"] = "gbk"                 # ← 复现 Windows 中文版现场
    env["DEPLOYFIX_HOME"] = str(home)
    env["PATH"] = str(Path(sys.executable).parent) + os.pathsep + env.get("PATH", "")
    return subprocess.run([sys.executable, "-m", "deployfix", *args],
                          capture_output=True, text=True, errors="replace",
                          timeout=300, env=env, check=False)


@pytest.mark.parametrize("args", [
    ["version"],
    ["remote", "list"],
    ["tools", "list"],
    ["update", "--no-check"],
])
def test_cli_survives_gbk_output(tmp_path: Path, args: list[str]):
    """**回归**：这些命令在 GBK 输出环境下必须退出 0，且不能有 UnicodeEncodeError。

    修之前 `client --url-only` 就是在这条路径上崩的（Rich → `legacy_windows_render`）。
    """
    result = _run_cli_gbk(args, home=tmp_path)
    combined = (result.stdout or "") + (result.stderr or "")
    assert "UnicodeEncodeError" not in combined, combined[-800:]
    assert "Traceback" not in combined, combined[-800:]
    assert result.returncode == 0, f"{args} 退出码 {result.returncode}：{combined[-500:]}"


@pytest.mark.parametrize("module", [
    "installer", "packaging", "client_packaging", "client_installer", "release", "remote",
])
def test_module_entries_survive_gbk_output(tmp_path: Path, module: str):
    """`python -m deployfix.<模块> --help` 在 GBK 输出下也要能跑（构建工具的入口）。

    实测教训：修完 CLI 之后，`client_packaging` 自己的 `print("✓ 产物：…")` **又崩了一次**
    —— 因为它是 `python -m` 入口、不走 Rich Console。所以这里把每个入口都过一遍 GBK。
    """
    env = dict(os.environ)
    env["PYTHONIOENCODING"] = "gbk"
    env["DEPLOYFIX_HOME"] = str(tmp_path)
    proc = subprocess.run([sys.executable, "-m", f"deployfix.{module}", "--help"],
                          capture_output=True, text=True, errors="replace", timeout=120,
                          env=env, check=False)
    combined = (proc.stdout or "") + (proc.stderr or "")
    assert "UnicodeEncodeError" not in combined, combined[-600:]
    assert proc.returncode == 0, f"{module} --help 退出码 {proc.returncode}：{combined[-400:]}"


def test_no_bare_print_with_unencodable_symbols():
    """**源码守卫**：模块入口不允许再出现"直接 print 带 GBK 编不了的符号"。

    这条守卫的价值很直接：`✓`/`✗`/`⚠` 在中文 Windows 上会让命令**崩掉**（不是显示问号），
    而它只在真 Windows 上才暴露 —— 有了守卫，Linux CI 也能挡住复发。
    """
    import re

    symbols = "✓✔✗✘⚠🩺📦🖧✦•"
    root = REPO / "src" / "deployfix"
    offenders: list[str] = []
    for path in sorted(root.rglob("*.py")):
        if "__pycache__" in path.parts or path.name == "console_safe.py":
            continue                                   # 安全层自己就是用符号的地方
        for index, line in enumerate(path.read_text(encoding="utf-8").splitlines(), 1):
            if re.match(r"^\s*print\(", line) and any(s in line for s in symbols):
                offenders.append(f"{path.relative_to(REPO)}:{index}: {line.strip()[:80]}")
    assert not offenders, ("这些 print 在 GBK 控制台上会崩，请改用 "
                           "deployfix.ui.console_safe.safe_print：\n" + "\n".join(offenders))


def test_client_url_only_survives_gbk_output(tmp_path: Path):
    """**最关键的一条**：`client --url-only` 在 GBK 输出下要能打印地址（当初就是它崩的）。

    会真起一个引擎（临时 DEPLOYFIX_HOME），跑完停掉。
    """
    try:
        result = _run_cli_gbk(["client", "--url-only"], home=tmp_path)
        combined = (result.stdout or "") + (result.stderr or "")
        assert "UnicodeEncodeError" not in combined, combined[-800:]
        assert result.returncode == 0, f"退出码 {result.returncode}：{combined[-500:]}"
        assert "http://127.0.0.1:" in combined, combined[-500:]
    finally:
        _run_cli_gbk(["engine", "stop"], home=tmp_path)

# 2026-10-24 退役（`DECISIONS` D85）：下面两条守卫读 `REPO/src/deployfix/{installer,packaging,...}.py`，
# 而 `src/deployfix/` 已随 Python 参考实现归档进 `python-reference/`（仓库里没有这个目录）
# ⇒ 它们必然 `FileNotFoundError`。守卫要守的「中文 Windows 控制台不许崩」在 Go 侧由
# `internal/proc`（GBK/CP936 容错解码，见 `proc_test.go`）与 `acceptance/33` 承担。


def test_client_installer_install_survives_gbk(tmp_path: Path):
    """**真机 bug 的端到端回归**：装一个假产物，在 **GBK 输出**下必须不崩（退出码 0）。

    （以前是"带着 PYTHONIOENCODING=utf-8 跑才不崩"—— 用户双击/命令行默认没有这个变量。）
    """
    import json
    import subprocess
    import sys

    payload = tmp_path / "payload" / "DeployFix"
    (payload / "_internal").mkdir(parents=True)
    (payload / "_internal" / "base_library.zip").write_bytes(b"x")
    (payload / "client-bundle.json").write_text(
        json.dumps({"schema": 1, "version": "9.9.9", "platform": "test"}), encoding="utf-8")
    exe = payload / "DeployFix"
    exe.write_text("#!/bin/sh\necho '妙手（DeployFix）v9.9.9'\n", encoding="utf-8")
    exe.chmod(0o755)

    env = dict(os.environ)
    env["PYTHONIOENCODING"] = "gbk"
    env["DEPLOYFIX_HOME"] = str(tmp_path / "home")
    result = subprocess.run(
        [sys.executable, "-m", "deployfix.client_installer", "install", str(payload),
         "--root", str(tmp_path / "root"), "--no-verify"],
        capture_output=True, timeout=300, env=env, check=False)
    combined = (result.stdout + result.stderr).decode("gbk", "replace")
    assert "UnicodeEncodeError" not in combined, combined[-800:]
    assert result.returncode == 0, f"退出码 {result.returncode}：{combined[-500:]}"
