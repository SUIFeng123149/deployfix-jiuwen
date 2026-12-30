"""钉住 `agents-tokens.py --since`：跨轮转文件按时间戳统计。

2026-11-30 实测踩到两件事，都会让两档 token 对照失真：

1. `llm.log` 跑到一半被 openjiuwen 轮转成 `llm.log.1`，先前记下的字节偏移直接失效
   （偏移 16.9 MB，轮转后只剩 3.8 MB ⇒ 统计出 0）；
2. 只读当次那份会漏掉前半批，平均 token 偏低，结论跟着错。
"""
from __future__ import annotations

import importlib.util
import pathlib

import pytest

SCRIPT = pathlib.Path(__file__).resolve().parents[2] / "verify" / "agents-tokens.py"


def _load():
    spec = importlib.util.spec_from_file_location("agents_tokens", SCRIPT)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


def _line(stamp: str, prompt: int, completion: int) -> str:
    return (f"{stamp} | llm | t | INFO | {{}} usage=CompletionUsage("
            f"prompt_tokens={prompt}, completion_tokens={completion})")


def test_since_spans_rotated_files(tmp_path, capsys):
    """时间戳之后的记录要跨 `llm.log.1` 与 `llm.log` 一起数。"""
    module = _load()
    (tmp_path / "llm.log.1").write_text(
        "\n".join([
            _line("2026-11-30 20:44:59", 999, 999),   # 窗口之前：不许算
            _line("2026-11-30 20:45:01", 100, 10),
        ]) + "\n", encoding="utf-8")
    (tmp_path / "llm.log").write_text(
        _line("2026-11-30 20:51:00", 200, 20) + "\n", encoding="utf-8")

    code = module.main(["--log", str(tmp_path / "llm.log"),
                        "--since", "2026-11-30 20:45:00"])
    out = capsys.readouterr().out
    assert code == 0
    # 100+200 / 10+20；那条 999 必须被排除，否则就是「把历史批次算进来了」
    assert "prompt=300" in out, out
    assert "completion=30" in out, out
    assert "calls=2" in out, out


def test_since_writes_nothing_outside_the_window(tmp_path, capsys):
    """窗口之后没有任何调用 ⇒ 老老实实数 0，不拿别的批次凑数。"""
    module = _load()
    (tmp_path / "llm.log").write_text(
        _line("2026-11-30 19:00:00", 500, 50) + "\n", encoding="utf-8")
    module.main(["--log", str(tmp_path / "llm.log"),
                 "--since", "2026-11-30 20:45:00"])
    out = capsys.readouterr().out
    assert "calls=0" in out, out
    assert "total=0" in out, out
