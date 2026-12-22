"""部署工程生成（v0.9.3）：模板匹配 / 渲染 / 落盘 / LLM 兜底。"""

from __future__ import annotations

import json
from pathlib import Path

import pytest

from deployfix.intake.scaffold import (
    META_NAME,
    TEMPLATES,
    Template,
    TemplateError,
    default_params,
    default_workspace,
    find_template,
    generate_project,
    generate_with_llm,
    get_template,
    match_templates,
    read_meta,
    template_keys,
    validate_templates,
)
from deployfix.llm.gateway import LLMResult
from deployfix.preflight.selfcheck import compose_facts


class _StubGateway:
    def __init__(self, content: str) -> None:
        self._content = content

    def chat(self, messages, tools=None, temperature=0.2, **kw):
        return LLMResult(content=self._content)


def test_find_template_matches_aliases():
    assert find_template("帮我把 flink 用 docker 部署起来").key == "flink"
    assert find_template("部署一个 Kafka 集群").key == "kafka"
    assert find_template("起个缓存服务").key == "redis"
    assert find_template("部署 nginx 静态站点").key == "nginx"
    assert find_template("部署 my-app") is None
    assert find_template("") is None


def test_ascii_aliases_need_word_boundaries():
    """v0.9.8：去掉模糊子串兜底——"redis" 不应命中 "redisson"，"flink" 不应命中 "flinkxyz"。"""
    assert find_template("redisson 客户端连不上") is None
    assert find_template("flinkxyz 是什么") is None
    assert find_template("用 flink 做实时计算") is not None      # CJK 相邻仍算词边界
    assert find_template("kafka-manager 部署") is not None      # 连字符也是边界


def test_short_alias_would_have_polluted_other_words():
    """实验回归：若允许短别名 `db`，它会命中 mongodb/db2 —— 现在注册期直接拦。"""
    bad = Template(key="postgres", title="PostgreSQL", aliases=("db",), params=(),
                   build=TEMPLATES[0].build)
    with pytest.raises(TemplateError, match="过短"):
        validate_templates((TEMPLATES[0], bad))


def test_duplicate_alias_across_templates_rejected():
    redis = get_template("redis")
    clash = Template(key="memcached", title="Memcached", aliases=("缓存服务",), params=(),
                     build=TEMPLATES[0].build)
    with pytest.raises(TemplateError, match="别名冲突"):
        validate_templates((TEMPLATES[0], redis, clash))


def test_substring_alias_across_templates_rejected():
    """`缓存`(A) 是 `缓存服务`(B) 的子串 → 结果不可预测，注册期拒绝。"""
    a = Template(key="memcached", title="Memcached", aliases=("缓存",), params=(),
                 build=TEMPLATES[0].build)
    b = Template(key="redisx", title="RedisX", aliases=("缓存服务",), params=(),
                 build=TEMPLATES[0].build)
    with pytest.raises(TemplateError, match="包含冲突"):
        validate_templates((a, b))


def test_duplicate_key_rejected():
    with pytest.raises(TemplateError, match="key 重复"):
        validate_templates((TEMPLATES[0], TEMPLATES[0]))


def test_current_registry_is_valid():
    validate_templates(TEMPLATES)          # 不应抛异常
    keys = set(template_keys())
    # 模板库首批 16 个（4 原有 + 12 新增）
    assert {"flink", "kafka", "redis", "nginx", "mysql", "postgres", "mongo",
            "minio", "rabbitmq", "elasticsearch", "qdrant", "ollama",
            "portainer", "grafana", "nacos", "wordpress"} <= keys
    assert get_template("FLINK").key == "flink"
    assert get_template("nope") is None
    assert {tpl.category for tpl in TEMPLATES} >= {
        "compute", "queue", "cache", "proxy", "database", "storage", "search",
        "ai", "ops", "monitor", "config", "app"}


def test_match_templates_returns_all_hits_ranked():
    matches = match_templates("帮我把 flink 消费 kafka 的数据跑起来")
    assert [m.template.key for m in matches] == ["flink", "kafka"]     # 都命中
    assert matches[0].score >= matches[1].score
    assert match_templates("部署 nginx")[0].template.key == "nginx"
    assert match_templates("随便部署点东西") == []


# ── 数据驱动模板的契约测试（v0.9.9：templates/*.toml） ─────────────────────

def test_templates_loaded_from_toml():
    from deployfix.intake.scaffold import _TEMPLATE_DIR, load_templates

    files = sorted(p.name for p in _TEMPLATE_DIR.glob("*.toml"))
    assert len(files) >= 16, f"模板库过少：{files}"
    assert len(load_templates()) == len(files)
    # 每个 TOML 的 key 与文件名一致（避免 loader 静默改名）
    for path in _TEMPLATE_DIR.glob("*.toml"):
        assert get_template(path.stem) is not None, f"{path.name} 的 key 与文件名不一致"


@pytest.mark.parametrize("key", [tpl.key for tpl in TEMPLATES])
def test_template_contract(key, tmp_path):
    """契约（覆盖**全部**模板）：compose 可解析 / 镜像必须带具体 tag /
    meta 端口与 compose 端口一致 / health_url 端口与端口一致 / 生成文件为 LF。"""
    import yaml

    tpl = get_template(key)
    result = generate_project(tpl, None, tmp_path / key)
    compose_text = result.project.files["docker-compose.yml"]
    data = yaml.safe_load(compose_text)
    assert isinstance(data, dict) and data.get("services")

    services = [svc for svc in data["services"].values() if isinstance(svc, dict)]
    images = [str(svc["image"]) for svc in services if svc.get("image")]
    assert images, f"{key} 没有镜像"
    for image in images:
        assert ":latest" not in image, f"{key} 用了 latest（不可复现）"
        assert ":" in image.rsplit("/", 1)[-1], f"{key} 镜像缺 tag：{image}"

    meta = read_meta(result.root)
    assert meta["images"] == list(result.project.images)
    compose_ports, _ = compose_facts(result.root / "docker-compose.yml")
    assert set(meta["ports"]) <= set(compose_ports), f"{key}: meta 端口与 compose 不一致"
    if result.project.health_url:
        assert str(result.project.port) in result.project.health_url

    for name, content in result.project.files.items():
        assert "\r" not in content, f"{key}/{name} 含 CR"
        assert b"\r" not in (result.root / name).read_bytes()


def test_toml_placeholder_survives_compose_variables(tmp_path):
    """声明式渲染不能吃掉 compose 里的 `${VAR}`。"""
    from deployfix.intake.scaffold import _render_text

    assert _render_text("image: x\n  - ${KAFKA_HOME}/x\n  - {port}", {"port": "9092"}) == \
        "image: x\n  - ${KAFKA_HOME}/x\n  - 9092"


def test_template_without_files_or_hook_rejected(tmp_path):
    from deployfix.intake.scaffold import template_from_toml

    with pytest.raises(TemplateError, match="既没有 files 也没有 hook"):
        build = template_from_toml({"key": "x", "title": "X"}, tmp_path / "x.toml").build
        build({})


def test_template_unknown_hook_rejected(tmp_path):
    from deployfix.intake.scaffold import template_from_toml

    with pytest.raises(TemplateError, match="未知钩子"):
        template_from_toml({"key": "x", "hook": "nope"}, tmp_path / "x.toml")


# ── 统一服务底座：脚手架与依赖编排不得漂移（v0.10.0） ──────────────────────

def test_registry_covers_dep_kinds():
    from deployfix.deps.detect import DEP_KINDS
    from deployfix.services.registry import DEP_KEYS, SERVICES

    assert set(DEP_KINDS) == set(DEP_KEYS)
    for key, (name, port) in DEP_KINDS.items():
        spec = SERVICES[key]
        assert name == key and port == spec.ports[0]
        assert spec.image, f"{key} 缺镜像"


@pytest.mark.parametrize("key", ["kafka", "redis"])
def test_scaffold_service_facts_come_from_registry(key, tmp_path):
    """同组件的镜像/端口只有一处定义（registry），脚手架不再硬编码。"""
    from deployfix.services.registry import primary_port, spec_image

    tpl = get_template(key)
    result = generate_project(tpl, None, tmp_path / key)
    assert result.project.images == (spec_image(key),)
    assert result.project.port == primary_port(key)
    assert spec_image(key) in result.project.files["docker-compose.yml"]
    default_port = next(p.default for p in tpl.params if p.key == "port")
    assert int(default_port) == primary_port(key)


def test_service_block_uses_registry_image_and_ports():
    """依赖编排的镜像/端口也来自注册表（原来两处各写一份）。"""
    from deployfix.deps.detect import Dependency
    from deployfix.deps.manager import service_block
    from deployfix.services.registry import SERVICES

    for kind in ("mysql", "rabbitmq", "minio", "clickhouse", "qdrant"):
        block = service_block(kind, Dependency(kind=kind), kind)
        spec = SERVICES[kind]
        assert block["image"] == spec.image
        expected = [f"{spec.ports[0] + index}:{port}"
                    for index, port in enumerate(spec.ports)]
        assert block["ports"] == expected, f"{kind} 端口映射与注册表不一致"


def test_registry_rejects_unknown_service():
    from deployfix.services.registry import service_spec, spec_image

    assert service_spec("nope") is None
    assert spec_image("nope") == ""


def test_scaffold_toml_unknown_service_rejected(tmp_path):
    from deployfix.intake.scaffold import template_from_toml

    with pytest.raises(TemplateError, match="未知服务"):
        template_from_toml({"key": "x", "service": "nope",
                            "files": {"a": "b"}}, tmp_path / "x.toml")


# ── 版本集中管理：versions.toml 是镜像的唯一维护点（v0.10.0） ──────────────

def test_versions_file_is_single_source_of_images():
    from deployfix.services.registry import SERVICES, VERSIONS, image_for

    images = VERSIONS["images"]
    assert image_for("redis") == images["redis"]
    for key, spec in SERVICES.items():
        if spec.image:
            assert spec.image == images[key], f"{key} 镜像与 versions.toml 不一致"
    # 脚手架引用 service 的模板，镜像必须等于 versions.toml 声明
    for key in ("redis", "kafka", "nginx"):
        assert get_template(key).build(default_params(get_template(key))).images == \
            (images[key],)


def test_flink_version_choices_come_from_versions_file():
    """Flink 的可选版本与默认版本必须与 versions.toml 一致（升级只改一处）。"""
    from deployfix.services.registry import default_version, version_choices

    tpl = get_template("flink")
    version = next(p for p in tpl.params if p.key == "version")
    assert version.choices == version_choices("flink")
    assert version.default == default_version("flink")


def test_versions_file_missing_raises(tmp_path, monkeypatch):
    from deployfix.services import registry

    monkeypatch.setattr(registry, "VERSIONS_FILE", tmp_path / "nope.toml")
    with pytest.raises(RuntimeError, match="无法读取服务版本表"):
        registry._load_versions()


def test_no_floating_latest_images():
    """所有注册表镜像必须带具体 tag（`latest` 不可复现，实测踩过拉取卡死）。"""
    from deployfix.services.registry import SERVICES

    for key, spec in SERVICES.items():
        if not spec.image:
            continue
        tag = spec.image.rsplit("/", 1)[-1]
        assert ":" in tag, f"{key} 缺 tag：{spec.image}"
        assert not spec.image.endswith(":latest"), f"{key} 用了 latest：{spec.image}"


# ── 就绪探测进注册表（v0.10.1） ────────────────────────────────────────────

def test_healthcheck_comes_from_registry():
    from deployfix.deps.detect import Dependency
    from deployfix.deps.manager import service_block
    from deployfix.services.registry import SERVICES

    for kind in ("mysql", "postgres", "mongo", "elasticsearch", "kafka", "minio",
                 "clickhouse", "oracle"):
        block = service_block(kind, Dependency(kind=kind), kind)
        spec = SERVICES[kind]
        assert spec.health is not None, f"{kind} 缺健康检查定义"
        assert block["healthcheck"]["test"] == list(spec.health.test)
        assert block["healthcheck"]["interval"] == spec.health.interval
        assert block["healthcheck"]["retries"] == spec.health.retries


def test_healthcheck_env_placeholder_substituted():
    """mssql 的探测要用 dep 密码：`{MSSQL_SA_PASSWORD}` 必须被替换。"""
    from deployfix.deps.detect import Dependency
    from deployfix.deps.manager import service_block

    dep = Dependency(kind="mssql", password="Str0ng!Pass")
    block = service_block("mssql", dep, "mssql")
    test = block["healthcheck"]["test"]
    assert "Str0ng!Pass" in test
    assert "{MSSQL_SA_PASSWORD}" not in test
    assert block["environment"]["MSSQL_SA_PASSWORD"] == "Str0ng!Pass"


def test_healthcheck_keeps_non_placeholder_braces():
    """mongo 的 JS `{ping:1}` 不能被当成占位符吃掉。"""
    from deployfix.deps.detect import Dependency
    from deployfix.deps.manager import service_block

    block = service_block("mongo", Dependency(kind="mongo"), "mongo")
    assert "db.runCommand({ping:1}).ok" in block["healthcheck"]["test"]


def test_services_without_health_have_no_healthcheck():
    from deployfix.deps.detect import Dependency
    from deployfix.deps.manager import service_block

    for kind in ("redis", "memcached", "rabbitmq", "qdrant"):
        assert "healthcheck" not in service_block(kind, Dependency(kind=kind), kind)


def test_render_placeholders_keeps_unknown():
    from deployfix.services.registry import render_placeholders

    assert render_placeholders("{A}-{B}", {"A": "1"}) == "1-{B}"
    assert render_placeholders("${HOME}/x", {}) == "${HOME}/x"


def test_flink_template_core_bits(tmp_path):
    result = generate_project(find_template("部署 flink"),
                              {"version": "1.20.5", "ui_port": "8081"}, tmp_path / "flink")
    compose = result.project.files["docker-compose.yml"]
    assert "flink:1.20.5-scala_2.12" in compose            # 1.x 不带 java17 后缀
    assert "FLINK_PROPERTIES" in compose
    assert "jobmanager.rpc.address: jobmanager" in compose
    assert '"8081:8081"' in compose
    assert "jobmanager" in compose and "taskmanager" in compose
    assert result.project.port == 8081
    assert result.project.health_url.endswith("/overview")
    assert result.project.mem_mb > 0


def test_flink_2x_uses_java17_image(tmp_path):
    result = generate_project(find_template("部署 flink"), {"version": "2.3.0"},
                              tmp_path / "flink2")
    assert "flink:2.3.0-scala_2.12-java17" in result.project.files["docker-compose.yml"]


def test_generated_scripts_are_lf(tmp_path):
    """生成的脚本必须 LF：CRLF 挂进 Linux 容器会报 no such file or directory。"""
    result = generate_project(find_template("部署 flink"), None, tmp_path / "flink")
    assert "\r" not in result.project.files["deploy.sh"]
    assert b"\r" not in (result.root / "deploy.sh").read_bytes()


def test_generate_project_writes_files_and_meta(tmp_path):
    from deployfix.services.registry import spec_image

    out = tmp_path / "proj"
    result = generate_project(find_template("部署 redis"), {"port": "6380"}, out)
    assert result.root == out
    assert set(result.files) == {"docker-compose.yml", "README.md", META_NAME}
    assert (out / "docker-compose.yml").is_file()
    meta = read_meta(out)
    assert meta["component"] == "redis"
    assert meta["ports"] == [6380]
    assert meta["images"] == [spec_image("redis")]      # 镜像来自服务注册表
    json.loads((out / META_NAME).read_text(encoding="utf-8"))


def test_generate_project_refuses_non_empty_dir_without_force(tmp_path):
    out = tmp_path / "proj"
    out.mkdir()
    (out / "keep.txt").write_text("x", encoding="utf-8")
    with pytest.raises(FileExistsError):
        generate_project(find_template("部署 nginx"), None, out)
    result = generate_project(find_template("部署 nginx"), None, out, force=True)
    assert result.root == out
    assert (out / "keep.txt").is_file() and (out / "docker-compose.yml").is_file()


def test_read_meta_missing_or_broken(tmp_path):
    assert read_meta(tmp_path) == {}
    (tmp_path / META_NAME).write_text("{not json", encoding="utf-8")
    assert read_meta(tmp_path) == {}


def test_default_workspace_from_config():
    assert default_workspace({}) == Path("~/deployfix-workspace").expanduser()
    assert default_workspace({"scaffold": {"workspace": "/tmp/ws"}}) == Path("/tmp/ws")


# ── LLM 兜底 ───────────────────────────────────────────────────────────────

_LLM_COMPOSE = """这是配置：
```yaml
services:
  web:
    image: nginx:1.27-alpine
    ports:
      - "8090:80"
```
"""


def test_llm_fallback_generates_compose(tmp_path):
    result = generate_with_llm("部署一个内部 wiki", gateway=_StubGateway(_LLM_COMPOSE),
                               out_dir=tmp_path / "wiki")
    assert result is not None
    assert "nginx:1.27-alpine" in result.project.files["docker-compose.yml"]
    assert result.project.images == ("nginx:1.27-alpine",)
    assert result.project.port == 8090
    assert read_meta(result.root)["ports"] == [8090]
    assert (result.root / "README.md").is_file()


def test_llm_fallback_rejects_unusable_output(tmp_path):
    assert generate_with_llm("x", gateway=_StubGateway("抱歉，我做不到"),
                             out_dir=tmp_path / "a") is None
    assert generate_with_llm("x", gateway=_StubGateway("```yaml\nfoo: bar\n```"),
                             out_dir=tmp_path / "b") is None


def test_llm_fallback_gateway_error_returns_none(tmp_path):
    class _Boom:
        def chat(self, *args, **kwargs):
            raise RuntimeError("llm down")

    assert generate_with_llm("x", gateway=_Boom(), out_dir=tmp_path / "c") is None
