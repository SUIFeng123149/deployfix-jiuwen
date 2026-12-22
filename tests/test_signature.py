"""错误签名提取单测。"""

from __future__ import annotations

from deployfix.errors.signature import extract_signature


def test_npm_structured_signature():
    text = (
        "npm error code ERESOLVE\n"
        "npm error While resolving: demo@1.0.0\n"
        "npm error Found: react@18.2.0\n"
        "npm error ERESOLVE could not resolve\n"
    )
    sig = extract_signature(text)
    assert sig.kind == "structured"
    assert sig.structured["module"] == "npm"
    assert sig.structured["code"] == "ERESOLVE"


def test_python_exception_signature():
    text = (
        "Traceback (most recent call last):\n"
        "  File \"/app/main.py\", line 3, in <module>\n"
        "    import pandas\n"
        "ModuleNotFoundError: No module named 'pandas'\n"
    )
    sig = extract_signature(text)
    assert sig.kind == "structured"
    assert sig.structured["exception"] == "ModuleNotFoundError"
    assert sig.structured["module"] is None       # traceback 文本无命令头，属正常
    assert sig.sig_hash


def test_exit_code_captured():
    sig = extract_signature("[exit=128]\nfatal: not a git repository")
    assert sig.kind == "structured"
    assert sig.structured["exit_code"] == 128


def test_text_fallback_deterministic():
    s1 = extract_signature("random talking without any clear error marker here")
    s2 = extract_signature("random talking without any clear error marker here")
    assert s1.kind == "text"
    assert s1.sig_hash == s2.sig_hash          # 确定性
    assert s1.sig_hash != extract_signature("completely different nonsense text").sig_hash


def test_normalization_inside_signature():
    sig = extract_signature("Error: cannot open /home/u/x/1.2.3/config.yaml, runtime version 1.2.3 [exit=1]")
    assert "VER" in sig.normalized_text and "PATH" in sig.normalized_text
