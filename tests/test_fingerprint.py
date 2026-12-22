"""环境指纹采集单测：结构正确 + 优雅降级（不依赖本机安装 docker）。"""

from __future__ import annotations

from deployfix.env.fingerprint import _parse_ss_output, collect_env


def test_collect_env_shape():
    env = collect_env()
    # 关键字段必须存在（值可为 None：如 docker 未安装）
    assert env.system is not None
    assert isinstance(env.runtimes, dict)
    assert set(env.runtimes).issuperset({"node", "python", "go", "java"})
    assert isinstance(env.ports_in_use, list)
    assert all(isinstance(p, int) for p in env.ports_in_use)
    assert isinstance(env.free_mem_mb, int | None)
    assert isinstance(env.cpu_count, int | None)


def test_parse_ss_output():
    sample = (
        "LISTEN 0 128 0.0.0.0:8080 0.0.0.0:*\n"
        "LISTEN 0 64 [::]:5432 [::]:*\n"
        "LISTEN 0 64 127.0.0.1:3000 0.0.0.0:*\n"
        "LISTEN 0 64 [::1]:5432 [::]:*\n"
    )
    assert _parse_ss_output(sample) == [3000, 5432, 8080]


def test_parse_ss_output_ignores_non_digit():
    sample = "LISTEN 0 128 0.0.0.0:* 0.0.0.0:*\n"
    assert _parse_ss_output(sample) == []
