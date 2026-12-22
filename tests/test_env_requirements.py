"""环境需求提取与对比（preflight 意图核心，v0.9.0）。"""

from __future__ import annotations

from deployfix.intake.env_requirements import (
    compare_requirements,
    extract_requirements,
    merge_requirements,
)
from deployfix.models import EnvFingerprint


def _req(tmp_path, files: dict[str, str]) -> list[dict]:
    for name, text in files.items():
        if "/" in name:
            p = tmp_path / name
            p.parent.mkdir(parents=True, exist_ok=True)
        else:
            p = tmp_path / name
        p.write_text(text, encoding="utf-8")
    return extract_requirements(tmp_path)


def test_extract_engines_and_nvmrc(tmp_path):
    reqs = _req(tmp_path, {
        "package.json": '{"engines": {"node": ">=22", "npm": ">=10"}}',
    })
    kinds = {r["name"]: r["spec"] for r in reqs}
    assert kinds["node"] == ">=22" and kinds["npm"] == ">=10"
    reqs = _req(tmp_path, {".nvmrc": "20.11.0\n"})
    assert any(r["name"] == "node" and r["spec"] == "20.11.0" for r in reqs)


def test_extract_pom_java_version(tmp_path):
    reqs = _req(tmp_path, {
        "pom.xml": "<project><properties><java.version>1.8</java.version></properties></project>",
    })
    assert any(r["name"] == "java" and r["spec"] == "1.8" and "pom" in r["source"] for r in reqs)


def test_extract_gradle_and_dockerfile(tmp_path):
    reqs = _req(tmp_path, {
        "build.gradle": "sourceCompatibility = '17'",
        "Dockerfile": "FROM eclipse-temurin:8-jdk-jammy\nRUN echo hi\n",
    })
    kinds = {r["name"]: r["spec"] for r in reqs}
    assert kinds.get("java") in ("17", "8")          # 两个源存在（gradle 或 dockerfile 之一）
    assert any(r["name"] == "java" and r["spec"] == "8" and "Dockerfile" in r["source"]
               for r in reqs)


def test_extract_go_and_python(tmp_path):
    reqs = _req(tmp_path, {
        "go.mod": "module demo\n\ngo 1.22\n",
        "pyproject.toml": '[project]\nrequires-python = ">=3.10"\n',
    })
    kinds = {r["name"]: r["spec"] for r in reqs}
    assert kinds.get("go") == "1.22" and kinds.get("python") == ">=3.10"


def test_compare_satisfied_and_gaps():
    env = EnvFingerprint(runtimes={"node": "v22.5.0", "java": "1.8.0_312"},
                         tools={"npm": "10.9.0"})
    rows = compare_requirements([
        {"name": "node", "spec": "22", "source": "engines"},
        {"name": "java", "spec": "1.8", "source": "pom"},
        {"name": "npm", "spec": ">=10", "source": "engines"},
        {"name": "python", "spec": "3.10", "source": "pyproject"},
    ], env)
    by = {r["name"]: r for r in rows}
    assert by["node"]["ok"] is True
    assert by["java"]["ok"] is True          # 1.8 系列 vs 1.8.0_312（主次一致）
    assert by["npm"]["ok"] is True
    assert by["python"]["ok"] is False and "未安装" in by["python"]["have"]


def test_compare_version_low_detected():
    env = EnvFingerprint(runtimes={"node": "v18.20.0"})
    rows = compare_requirements([
        {"name": "node", "spec": "22", "source": ".nvmrc"}], env)
    assert rows[0]["ok"] is False and "需 22" in rows[0]["advice"]


# ── 合并（同组件多来源 → 一行；v0.9.2 修复 preflight 重复行） ────────────────

def test_merge_same_component_into_single_row():
    """package.json engines / .nvmrc / Dockerfile FROM 都指向 node → 只出一行。"""
    rows = compare_requirements([
        {"name": "node", "spec": ">=24", "source": "package.json engines"},
        {"name": "node", "spec": "24.4.0", "source": ".nvmrc"},
        {"name": "node", "spec": "24", "source": "Dockerfile FROM"},
    ], EnvFingerprint(runtimes={"node": "v22.19.0"}))
    merged = merge_requirements(rows)
    assert len(merged) == 1
    row = merged[0]
    assert row["need"] == ">=24 / 24.4.0 / 24"
    assert row["source"] == "package.json engines · .nvmrc · Dockerfile FROM"
    assert row["have"] == "v22.19.0" and row["ok"] is False
    assert row["advice"] == "版本低/不一致：需 >=24 / 24.4.0 / 24，本机 v22.19.0"
    # 不修改入参（compare_requirements 的逐条契约保持原样）
    assert [r["need"] for r in rows] == [">=24", "24.4.0", "24"]


def test_merge_all_satisfied_is_ok():
    rows = compare_requirements([
        {"name": "node", "spec": ">=20", "source": "package.json engines"},
        {"name": "node", "spec": "20.11.0", "source": ".nvmrc"},
    ], EnvFingerprint(runtimes={"node": "v22.19.0"}))
    merged = merge_requirements(rows)
    assert len(merged) == 1 and merged[0]["ok"] is True and merged[0]["advice"] == "满足"


def test_merge_partial_gap_keeps_row_failing():
    """任一来源不满足 → 整行判缺口；advice 只列未满足的需求。"""
    rows = compare_requirements([
        {"name": "node", "spec": ">=20", "source": "package.json engines"},
        {"name": "node", "spec": "24.4.0", "source": ".nvmrc"},
    ], EnvFingerprint(runtimes={"node": "v22.19.0"}))
    merged = merge_requirements(rows)
    assert merged[0]["ok"] is False
    assert merged[0]["advice"] == "版本低/不一致：需 24.4.0，本机 v22.19.0"


def test_merge_absent_runtime_single_row():
    rows = compare_requirements([
        {"name": "python", "spec": "3.10", "source": "pyproject.toml"},
        {"name": "python", "spec": ">=3.11", "source": "Dockerfile FROM"},
    ], EnvFingerprint())
    merged = merge_requirements(rows)
    assert len(merged) == 1
    assert merged[0]["have"] == "未安装" and merged[0]["advice"] == "未安装"


def test_merge_keeps_distinct_components_and_dedups():
    """不同组件各自一行；同 (need, source) 不重复拼接。"""
    rows = compare_requirements([
        {"name": "node", "spec": "20", "source": ".nvmrc"},
        {"name": "npm", "spec": "10", "source": "package.json engines"},
    ], EnvFingerprint(runtimes={"node": "v20.11.0"}, tools={"npm": "10.9.3"}))
    merged = merge_requirements(rows + [dict(rows[0])])
    assert [r["name"] for r in merged] == ["node", "npm"]
    assert all(r["ok"] for r in merged)
    assert merged[0]["need"] == "20" and merged[0]["source"] == ".nvmrc"
