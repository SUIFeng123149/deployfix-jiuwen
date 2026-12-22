"""compose 命令解析单测（v0.25.0）：单一事实来源 + 7 处调用点接线。

**真 Windows 实测背景**：Docker Desktop 的 CLI 插件目录没接上时，
`docker compose version` 报 `unknown command: docker compose`，而 PATH 上的
**standalone `docker-compose`（v5.4.0）是好的**。原先：

- 能力表只探插件 → 报 **compose 不可用**（UI 藏起容器化部署）；
- 7 处硬编码 `["docker", "compose", ...]` → **部署命令本身也是错的**。

修法：`services/compose.py` 统一解析（插件 → standalone → podman → nerdctl → 回落），
所有调用点改走 `resolve_compose()` / `with_file()`。
"""

from __future__ import annotations

import re
from pathlib import Path

import pytest

from deployfix.services import compose as compose_mod
from deployfix.services.compose import (
    DEFAULT_COMPOSE,
    invalidate_cache,
    probe_compose,
    resolve_compose,
    with_file,
)


@pytest.fixture(autouse=True)
def _clear_cache():
    invalidate_cache()
    yield
    invalidate_cache()


def _runner(ok: set[tuple[str, ...]], *, versions: dict[tuple[str, ...], str] | None = None):
    """假探测：`ok` 里的 argv 前缀视为能跑（0），其余 127。"""
    versions = versions or {}

    def run(argv, timeout=20):
        key = tuple(argv)
        if key in ok:
            return 0, versions.get(key, "5.4.0")
        return 127, "command not found"

    return run


# ── 解析优先级 ─────────────────────────────────────────────────────────────

def test_prefers_docker_compose_plugin():
    result = probe_compose(runner=_runner({("docker", "compose", "version", "--short")}))
    assert result.cmd == ["docker", "compose"]
    assert result.detected is True and "插件" in result.label


def test_falls_back_to_plain_version_when_short_unsupported():
    """某些 CLI 不认 `--short` → 退到不带开关的 `version`。"""
    result = probe_compose(runner=_runner({("docker", "compose", "version")}))
    assert result.cmd == ["docker", "compose"]


def test_falls_back_to_standalone_docker_compose():
    """**真 Windows 的情况**：插件不可用，但 standalone `docker-compose` 可用。"""
    result = probe_compose(runner=_runner({("docker-compose", "version", "--short")}))
    assert result.cmd == ["docker-compose"], "必须退到 standalone（否则部署命令是错的）"
    assert "standalone" in result.label and result.detected is True


def test_falls_back_to_podman_then_nerdctl():
    assert probe_compose(runner=_runner({("podman", "compose", "version")})).cmd == \
        ["podman", "compose"]
    assert probe_compose(runner=_runner({("nerdctl", "compose", "--help")})).cmd == \
        ["nerdctl", "compose"]
    # nerdctl 没有 `compose version`：探针应当是 `--help`
    assert probe_compose(runner=_runner({("nerdctl", "compose", "version", "--short")})).cmd == \
        DEFAULT_COMPOSE


def test_defaults_to_docker_compose_when_nothing_detected():
    result = probe_compose(runner=_runner(set()))
    assert result.cmd == DEFAULT_COMPOSE, "都没探到也要给个默认（由执行阶段自然报错）"
    assert result.detected is False and "回落到默认" in result.label


def test_probe_order_is_plugin_first():
    """插件与 standalone 都在时，应当用插件（保持既有行为，不无故换命令）。"""
    both = {("docker", "compose", "version", "--short"),
            ("docker-compose", "version", "--short")}
    assert probe_compose(runner=_runner(both)).cmd == ["docker", "compose"]


# ── 缓存与工具函数 ─────────────────────────────────────────────────────────

def test_real_probe_is_cached(monkeypatch: pytest.MonkeyPatch):
    calls: list[tuple] = []

    def run(argv, timeout=20):
        calls.append(tuple(argv))
        return 0, "5.4.0"

    assert resolve_compose(runner=None) is not None                   # 真探测（本机环境）
    before = len(calls)
    monkeypatch.setattr(compose_mod, "_run", run)
    resolve_compose()                                                 # 用缓存
    assert len(calls) == before, "第二次不该再探（TTL 内）"
    invalidate_cache()
    resolve_compose()
    assert len(calls) > before, "清缓存后应重新探测"


def test_with_file_prefix():
    assert with_file(["docker", "compose"], None) == ["docker", "compose"]
    assert with_file(["docker", "compose"], "docker-compose.yml") == \
        ["docker", "compose", "-f", "docker-compose.yml"]
    assert with_file(["docker-compose"], "/srv/app/dc.yml") == \
        ["docker-compose", "-f", "/srv/app/dc.yml"]


def test_resolve_compose_returns_a_copy():
    """返回的列表不能被调用方就地改坏缓存。"""
    first = resolve_compose()
    first.append("--污染")
    assert "--污染" not in resolve_compose()


# ── 源码守卫：不许再有硬编码 ───────────────────────────────────────────────

def test_no_hardcoded_docker_compose_commands():
    """7 处调用点必须走 `resolve_compose()` —— 否则在那台 Windows 上命令是错的。"""
    root = Path(__file__).resolve().parents[1] / "python-reference" / "src" / "deployfix"
    offenders: list[str] = []
    for path in sorted(root.rglob("*.py")):
        if "__pycache__" in path.parts or path.name == "compose.py":
            continue
        for index, line in enumerate(path.read_text(encoding="utf-8").splitlines(), 1):
            if '"docker", "compose"' in line and not line.strip().startswith("#"):
                offenders.append(f"{path.relative_to(root.parent.parent)}:{index}: {line.strip()}")
    assert not offenders, ("compose 命令必须走 deployfix.services.compose.resolve_compose()：\n"
                           + "\n".join(offenders))


def test_known_callers_import_the_resolver():
    """点名检查那几个"会真的执行 compose"的模块（防止接线被回退）。"""
    root = Path(__file__).resolve().parents[1] / "python-reference" / "src" / "deployfix"
    for name in ("checker.py", "core/rollback.py", "deps/manager.py", "tools/builtin.py",
                 "verify/engine.py", "eval_runner.py"):
        text = (root / name).read_text(encoding="utf-8")
        assert re.search(r"resolve_compose|with_file", text), f"{name} 没有接 compose 解析器"


# ── 与能力表一致（都是同一个解析器） ──────────────────────────────────────

def test_capability_and_deploy_agree_on_compose():
    """能力表说"compose 可用"时，部署侧拿到的命令必须真的是可用的那个。"""
    from deployfix.capabilities import build_capabilities

    caps = build_capabilities()
    if not caps.get("forms", {}).get("compose"):
        pytest.skip("本机 compose 不可用（跳过一致性断言）")
    cmd = resolve_compose()
    assert cmd, "能力表说可用，解析器却给了空命令"
    import shutil

    assert shutil.which(cmd[0]), f"解析出的命令不在 PATH 上：{cmd[0]}"
