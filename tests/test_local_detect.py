"""local 部署模式（M6）识别与步骤推导单测。"""

from __future__ import annotations

import json

from deployfix.intake.deploy_detect import (
    derive_local_steps,
    detect_deploy_method,
    detect_local_kind,
    detect_local_kinds,
)
from deployfix.intake.discover import prepare_project


def test_maven_local_detected(fixture_projects):
    method, compose_file, dockerfile = detect_deploy_method(fixture_projects / "local-maven")
    assert method == "local"
    assert compose_file is None and dockerfile is None
    profile = prepare_project(str(fixture_projects / "local-maven"))
    assert profile.deploy_method == "local"
    assert profile.local_hint == "maven"
    assert any("mvn" in s for s in profile.local_steps)
    # 从 application.yml 推导端口 + 生成健康目标
    assert any(t.port == 18080 for t in profile.health_targets)


def test_node_local_detected(fixture_projects):
    method, _, _ = detect_deploy_method(fixture_projects / "local-node")
    assert method == "local"
    profile = prepare_project(str(fixture_projects / "local-node"))
    assert profile.local_hint == "node"
    assert any(t.port == 15173 for t in profile.health_targets)


def test_local_kind_priority(tmp_path):
    """pom + package 并存时 maven 优先。"""
    (tmp_path / "pom.xml").write_text("<project/>", encoding="utf-8")
    (tmp_path / "package.json").write_text("{}", encoding="utf-8")
    assert detect_local_kind(tmp_path) == "maven"


def test_derive_steps_unknown():
    steps, port = derive_local_steps("unknown", __import__("pathlib").Path("/x"))
    assert steps == [] and port is None


def test_subdir_layout_detected(tmp_path):
    """真实布局：根有 package.json、backend/ 有 pom.xml → 应识别为 maven（后端优先）。"""
    (tmp_path / "package.json").write_text("{}", encoding="utf-8")
    backend = tmp_path / "backend"
    backend.mkdir()
    (backend / "pom.xml").write_text("<project/>", encoding="utf-8")
    assert detect_local_kind(tmp_path) == "maven"
    profile = prepare_project(str(tmp_path))
    assert profile.local_hint == "maven"
    assert "java" in profile.stacks        # 子目录栈也被识别
    assert "node" in profile.stacks


# ── v0.8 识别全面性 ───────────────────────────────────────────────────────

def test_gradle_detected_priority_over_node(tmp_path):
    (tmp_path / "build.gradle").write_text("plugins {}", encoding="utf-8")
    (tmp_path / "package.json").write_text("{}", encoding="utf-8")
    assert detect_local_kind(tmp_path) == "gradle"
    steps, port = derive_local_steps("gradle", tmp_path)
    assert any("gradlew" in s or "gradle" in s for s in steps)
    assert port == 8080                    # Spring 默认端口复用


def test_rust_dotnet_php_detected(tmp_path):
    rust = tmp_path / "rust-p"
    rust.mkdir()
    (rust / "Cargo.toml").write_text("[package]\nname='x'\n", encoding="utf-8")
    assert detect_local_kind(rust) == "rust"
    steps, _ = derive_local_steps("rust", rust)
    assert any("cargo build" in s for s in steps)

    dotnet = tmp_path / "dotnet-p"
    dotnet.mkdir()
    (dotnet / "Web.csproj").write_text("<Project/>", encoding="utf-8")
    assert detect_local_kind(dotnet) == "dotnet"
    steps, _ = derive_local_steps("dotnet", dotnet)
    assert any("dotnet run" in s for s in steps)

    php = tmp_path / "php-p"
    php.mkdir()
    (php / "artisan").write_text("#!/usr/bin/env php\n", encoding="utf-8")
    (php / "composer.json").write_text("{}", encoding="utf-8")
    assert detect_local_kind(php) == "php"
    steps, port = derive_local_steps("php", php)
    assert any("artisan serve" in s for s in steps) and port == 8000


def test_package_manager_dispatch(tmp_path):
    (tmp_path / "package.json").write_text(
        '{"scripts": {"dev": "vite"}}', encoding="utf-8")
    (tmp_path / "pnpm-lock.yaml").write_text("lockfileVersion: 9", encoding="utf-8")
    steps, _ = derive_local_steps("node", tmp_path)
    assert any("pnpm install" in s for s in steps)

    (tmp_path / "yarn.lock").write_text("", encoding="utf-8")
    (tmp_path / "pnpm-lock.yaml").unlink()
    steps, _ = derive_local_steps("node", tmp_path)
    assert any("yarn install" in s for s in steps)


def test_python_poetry_and_entry_variants(tmp_path):
    (tmp_path / "poetry.lock").write_text("", encoding="utf-8")
    (tmp_path / "wsgi.py").write_text("app = None\n", encoding="utf-8")
    assert detect_local_kind(tmp_path) == "python"
    steps, _ = derive_local_steps("python", tmp_path)
    assert any("poetry install" in s for s in steps)
    assert any("wsgi.py" in s for s in steps)


def test_monorepo_secondary_component_steps(tmp_path):
    """backend(maven) + frontend(node) → 两段步骤 + 两个健康目标。"""
    backend = tmp_path / "backend"
    backend.mkdir()
    (backend / "pom.xml").write_text("<project/>", encoding="utf-8")
    frontend = tmp_path / "frontend"
    frontend.mkdir()
    (frontend / "package.json").write_text('{"scripts": {"dev": "vite --port 15173"}}',
                                          encoding="utf-8")
    kinds = detect_local_kinds(tmp_path)
    assert ("", "maven") in kinds and ("frontend", "node") in kinds
    profile = prepare_project(str(tmp_path))
    assert "次级组件（frontend，node）" in "\n".join(profile.local_steps)
    service_names = {t.compose_service for t in profile.health_targets}
    assert "local" in service_names and "frontend" in service_names
    assert any(t.port == 15173 for t in profile.health_targets
               if t.compose_service == "frontend")


# ── v0.11.7：Node 端口证据链（不再无脑回落 5173） ──────────────────────────

def _node_project(tmp_path, pkg: dict, **files: str):
    """造一个最小 node 项目：package.json + 可选文件（键里的 __ 表示目录分隔）。"""
    (tmp_path / "package.json").write_text(json.dumps(pkg), encoding="utf-8")
    for name, content in files.items():
        path = tmp_path / name.replace("__", "/")
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_text(content, encoding="utf-8")
    return tmp_path


def test_node_port_from_env_file(tmp_path):
    """scripts 没写端口 → 从 .env 的 PORT= 取（真实项目常见做法）。"""
    root = _node_project(tmp_path, {"scripts": {"start": "node server.js"}},
                         **{".env": "NODE_ENV=production\nPORT=3100\n"})
    _, port = derive_local_steps("node", root)
    assert port == 3100


def test_node_port_from_listen_call(tmp_path):
    """从入口文件 app.listen(process.env.PORT || 3200) 取端口。"""
    root = _node_project(tmp_path, {"scripts": {"start": "node server.js"}},
                         **{"server.js": "const app = {};\napp.listen(process.env.PORT || 3200);\n"})
    _, port = derive_local_steps("node", root)
    assert port == 3200


def test_node_plain_service_has_no_port_target(tmp_path):
    """纯 Node 服务（无任何端口证据）不再瞎猜 5173——否则起来了也判"未验证通过"。"""
    root = _node_project(tmp_path, {"scripts": {"start": "node server.js"}},
                         **{"server.js": "console.log('hello');\n"})
    _, port = derive_local_steps("node", root)
    assert port is None
    profile = prepare_project(str(root))
    assert all(t.port != 5173 for t in profile.health_targets)


def test_node_frontend_default_kept(tmp_path):
    """确属 Vite 前端（有 vite.config）才回落 5173。"""
    root = _node_project(
        tmp_path, {"scripts": {"dev": "vite"}, "devDependencies": {"vite": "^5.0.0"}},
        **{"vite.config.js": "export default {};\n"})
    _, port = derive_local_steps("node", root)
    assert port == 5173


def test_node_vite_config_explicit_port(tmp_path):
    """vite.config 里显式 server.port 优先于 5173 默认值。"""
    root = _node_project(tmp_path, {"scripts": {"dev": "vite"}},
                         **{"vite.config.ts": "export default { server: { port: 4000 } };\n"})
    _, port = derive_local_steps("node", root)
    assert port == 4000


def test_node_port_with_trailing_digits(tmp_path):
    """`PORT=3000 node --inspect ...`：旧实现把两段数字拼成 30009229 后放弃，现在取前导端口。"""
    root = _node_project(tmp_path, {"scripts": {"start": "PORT=3000 node server.js --inspect"}})
    _, port = derive_local_steps("node", root)
    assert port == 3000
