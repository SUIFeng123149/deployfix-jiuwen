"""引擎分发包解析（v0.56.16）：界面「首次推送引擎」要靠它找包。"""

from __future__ import annotations

import json
import zipfile
from pathlib import Path

from deployfix.packaging import find_engine_bundle


def _make_zip(path: Path, version: str = "9.9.9") -> Path:
    path.parent.mkdir(parents=True, exist_ok=True)
    with zipfile.ZipFile(path, "w") as zf:
        zf.writestr("bundle.json", json.dumps({"version": version}))
        zf.writestr("engine", "#!/bin/sh\n")
    return path


def test_find_engine_bundle_prefers_env(tmp_path, monkeypatch):
    """环境变量优先（运维要能显式指定），并报出路径/版本/大小。"""
    zip_path = _make_zip(tmp_path / "engine.zip", "1.2.3")
    monkeypatch.setenv("DEPLOYFIX_ENGINE_BUNDLE", str(zip_path))
    found = find_engine_bundle(roots=[zip_path])       # 只认这个候选，别找到开发机的包
    assert found["found"] is True
    assert found["path"] == str(zip_path) and found["version"] == "1.2.3"
    assert found["size_mb"] >= 0


def test_find_engine_bundle_accepts_directory(tmp_path, monkeypatch):
    """目录形态（`dist/engine/`）也算数：`bundle.json` 在就认。"""
    d = tmp_path / "engine"
    d.mkdir()
    (d / "bundle.json").write_text(json.dumps({"version": "0.0.7"}), encoding="utf-8")
    (d / "engine").write_text("#!/bin/sh\n", encoding="utf-8")
    monkeypatch.delenv("DEPLOYFIX_ENGINE_BUNDLE", raising=False)
    found = find_engine_bundle(roots=[d])
    assert found["found"] is True and found["version"] == "0.0.7"
    assert found["path"] == str(d)


def test_find_engine_bundle_explains_when_missing(tmp_path, monkeypatch):
    """找不到不是崩溃：要给"怎么生成一个"的提示 + 候选清单（界面直接展示）。"""
    monkeypatch.delenv("DEPLOYFIX_ENGINE_BUNDLE", raising=False)
    monkeypatch.chdir(tmp_path)
    monkeypatch.setenv("LOCALAPPDATA", str(tmp_path / "nope"))
    found = find_engine_bundle(roots=[tmp_path / "missing.zip", tmp_path / "also-missing"])
    assert found["found"] is False and found["path"] == ""
    assert "packaging build" in found["hint"]
    assert isinstance(found["candidates"], list)
