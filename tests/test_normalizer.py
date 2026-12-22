"""错误归一化单测。"""

from __future__ import annotations

from deployfix.errors.normalizer import find_error_lines, normalize


def test_strips_ansi():
    text = "\x1b[31mError: boom\x1b[0m"
    assert "\x1b" not in normalize(text)


def test_masks_versions_and_paths():
    # 路径整体会被 PATH 掩码（含里面的版本号）；独立版本号 → VER
    norm = normalize("Failed at /home/user/proj/node_modules/x/1.2.3/bin: ENOENT, package 1.2.3")
    assert "1.2.3" not in norm
    assert "/home/user" not in norm
    assert "VER" in norm and "PATH" in norm


def test_masks_hex_ip_timestamp():
    norm = normalize("2024-01-02T03:04:05Z connect 192.168.1.10:5432 sha256:abcdef1234567890")
    assert "2024-01-02" not in norm
    assert "192.168.1.10" not in norm
    assert "abcdef1234567890" not in norm
    for marker in ("TS", "IP", "HEX"):
        assert marker in norm


def test_finds_error_lines():
    text = "ok line\nINFO stuff\nError: something broke\nmore ok"
    lines = find_error_lines(text)
    assert len(lines) == 1 and "Error" in lines[0]


def test_masks_windows_paths():
    norm = normalize("Could not find C:\\Program Files\\MyApp\\bin\\run.exe at .\\build\\out.cmd")
    assert "C:\\Program" not in norm
    assert "run.exe" not in norm
    assert "WINPATH" in norm


def test_empty_input():
    assert normalize("") == ""
    assert normalize("   ") == ""
