"""JDK 版本对齐（v0.56.36）：用户第 5 件要的"覆盖全面"这一半。

场景（用户原话）：local 部署的 Java 项目、JDK 版本不对 —— 应该**自动发现、装匹配版本、
并让部署真的用上它**。这里验三件事：
1. 从项目文件读出需要的 JDK 版本（pom / gradle / .java-version），并做 `1.8`→`8` 归一化；
2. `java_plan()` 给出正确处置（本机够用 / 用已装版本 / 需要装 / 版本不支持要人工 / 都没有）；
3. `toolchain_env()` 把**版本化安装**的 JDK 注入 PATH 并设置 `JAVA_HOME`，
   且按 `[toolchain].java_version` 或项目声明**选中正确的那个版本**（否则装了 17 却仍跑本机 8）。
"""

from __future__ import annotations

from pathlib import Path

from deployfix import toolchain as tc


# ── 读需求 ─────────────────────────────────────────────────────────────────
def test_java_version_from_pom(tmp_path: Path):
    (tmp_path / "pom.xml").write_text(
        "<project><properties><maven.compiler.release>17</maven.compiler.release>"
        "</properties></project>", encoding="utf-8")
    assert tc.java_version_for(tmp_path) == "17"


def test_java_version_normalizes_1_8(tmp_path: Path):
    (tmp_path / "pom.xml").write_text(
        "<project><properties><maven.compiler.source>1.8</maven.compiler.source>"
        "</properties></project>", encoding="utf-8")
    assert tc.java_version_for(tmp_path) == "8", "1.8 要归一化成 8"


def test_java_version_from_gradle_and_dotfile(tmp_path: Path):
    (tmp_path / "build.gradle").write_text("sourceCompatibility = '11'\n", encoding="utf-8")
    assert tc.java_version_for(tmp_path) == "11"
    (tmp_path / ".java-version").write_text("21.0.2\n", encoding="utf-8")
    assert tc.java_version_for(tmp_path) == "21", ".java-version 优先级更高（写在前面）"


def test_java_version_ignores_unresolved_variables(tmp_path: Path):
    """`${java.version}` 这类变量**不去猜**（猜错就装错 JDK）。"""
    (tmp_path / "pom.xml").write_text(
        "<project><properties><maven.compiler.release>${java.version}</maven.compiler.release>"
        "</properties></project>", encoding="utf-8")
    assert tc.java_version_for(tmp_path) == ""


# ── 处置结论 ───────────────────────────────────────────────────────────────
def test_plan_uses_installed_version(tmp_path: Path):
    (tmp_path / "pom.xml").write_text(
        "<project><properties><maven.compiler.release>17</maven.compiler.release></properties>"
        "</project>", encoding="utf-8")
    plan = tc.java_plan(tmp_path, host_version="1.8.0_402",
                        installed={"17": Path("/tools/java-17")})
    assert plan["action"] == "use_installed" and plan["version"] == "17"


def test_plan_host_ok_when_host_new_enough(tmp_path: Path):
    (tmp_path / "pom.xml").write_text(
        "<project><properties><maven.compiler.release>11</maven.compiler.release></properties>"
        "</project>", encoding="utf-8")
    plan = tc.java_plan(tmp_path, host_version="17.0.9", installed={})
    assert plan["action"] == "host_ok" and plan["version"] == "17"


def test_plan_wants_install_when_host_too_old(tmp_path: Path):
    (tmp_path / "pom.xml").write_text(
        "<project><properties><maven.compiler.release>17</maven.compiler.release></properties>"
        "</project>", encoding="utf-8")
    plan = tc.java_plan(tmp_path, host_version="1.8", installed={})
    assert plan["action"] == "install" and plan["version"] == "17"
    assert "自动安装" in plan["message"]


def test_plan_unsupported_version_is_explicit(tmp_path: Path):
    """要 JDK 25 而内置只有 8/11/17/21 → **明说人工处理**，不许拿别的版本顶替。"""
    (tmp_path / "pom.xml").write_text(
        "<project><properties><maven.compiler.release>25</maven.compiler.release></properties>"
        "</project>", encoding="utf-8")
    plan = tc.java_plan(tmp_path, host_version="17", installed={})
    assert plan["action"] == "unsupported"
    assert "人工" in plan["message"] or "手动" in plan["message"]


def test_plan_missing_when_nothing_available(tmp_path: Path):
    # `host_version=""` = 明确"本机没有 JDK"（不传 None 会去探测，这台机器上有就成 host_ok）
    plan = tc.java_plan(tmp_path, host_version="", installed={})
    assert plan["action"] == "missing" and "JDK" in plan["message"]


# ── 注入环境 ───────────────────────────────────────────────────────────────
def test_toolchain_env_injects_javahome_for_versioned_jdk(tmp_path: Path, monkeypatch):
    # tools_dir 读的是 config["toolchain"]["dir"]（默认 ~/.deployfix/tools）——
    # 所以测试要**显式传目录**，只设 DEPLOYFIX_HOME 不管用（我第一版就栽在这）
    (tmp_path / "tools" / "java-17" / "bin").mkdir(parents=True)
    (tmp_path / "tools" / "java-17" / "bin" / "java").write_text("", encoding="utf-8")
    env = tc.toolchain_env({"toolchain": {"dir": str(tmp_path / "tools")}})
    assert env.get("JAVA_HOME", "").endswith("java-17")
    assert "java-17" in env.get("PATH", "")


def test_toolchain_env_picks_requested_version(tmp_path: Path, monkeypatch):
    """装了 8 和 21 时，`[toolchain].java_version = 8` 要真的选中 8（JAVA_HOME 指它）。"""
    monkeypatch.setenv("DEPLOYFIX_HOME", str(tmp_path))
    for version in ("8", "21"):
        (tmp_path / "tools" / f"java-{version}" / "bin").mkdir(parents=True)
    base = {"toolchain": {"dir": str(tmp_path / "tools")}}
    env = tc.toolchain_env({**base, "toolchain": {**base["toolchain"], "java_version": "8"}})
    assert env["JAVA_HOME"].endswith("java-8"), env["JAVA_HOME"]
    # 没指定时默认用最高版本
    env2 = tc.toolchain_env(base)
    assert env2["JAVA_HOME"].endswith("java-21"), env2["JAVA_HOME"]


def test_java_spec_offers_expected_versions():
    spec = tc.get_spec("java")
    assert spec is not None, "必须有 [java] spec，否则 JDK 无法自动安装"
    assert set(tc.supported_versions(spec)) >= {"8", "11", "17", "21"}
    urls = tc.urls_for(spec, "17", platform_name="Windows")
    assert urls and "windows/x64" in urls[0] and "{os}" not in urls[0], "占位符要替换掉"
