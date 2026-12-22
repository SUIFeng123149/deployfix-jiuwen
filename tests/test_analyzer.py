"""命令分析器单测。"""

from __future__ import annotations

from pathlib import Path

import pytest

from deployfix.sandbox.analyzer import AnalysisError, analyze_command

ROOT = Path("/home/user/project")


def test_t0_readonly():
    analysis = analyze_command("docker ps", ROOT)
    assert analysis.tier == 0
    analysis = analyze_command("git status", ROOT)
    assert analysis.tier == 0
    analysis = analyze_command("docker compose ps", ROOT)
    assert analysis.tier == 0


def test_t1_project_write():
    assert analyze_command("docker compose build", ROOT).tier == 1
    assert analyze_command("npm install", ROOT).tier == 1
    assert analyze_command("pip install requests", ROOT).tier == 1


def test_t2_system():
    assert analyze_command("apt install nginx", ROOT).tier == 2
    assert analyze_command("systemctl restart docker", ROOT).tier == 2
    assert analyze_command("docker rm -f web", ROOT).tier == 2


def test_t3_danger():
    analysis = analyze_command("rm -rf /tmp/x", ROOT)
    assert analysis.tier == 3 and analysis.danger
    analysis = analyze_command("git reset --hard HEAD~1", ROOT)
    assert analysis.tier == 3
    analysis = analyze_command("docker system prune -a", ROOT)
    assert analysis.tier == 3 and analysis.danger


def test_compound_takes_max_tier():
    analysis = analyze_command("docker ps && rm -rf /tmp/x", ROOT)
    assert analysis.tier == 3 and analysis.danger
    assert len(analysis.segments) == 2


def test_path_outside_project_bumps_to_t2():
    analysis = analyze_command("cat /etc/passwd", ROOT)
    assert analysis.tier >= 2
    analysis = analyze_command("cat ./README.md", ROOT)      # 项目内路径保持原级
    assert analysis.tier == 0


def test_unknown_command_default_t2():
    assert analyze_command("my-custom-tool --flag", ROOT).tier == 2


def test_empty_and_bad_quotes_raise():
    with pytest.raises(AnalysisError):
        analyze_command("", ROOT)
    with pytest.raises(AnalysisError):
        analyze_command("echo 'unterminated", ROOT)
