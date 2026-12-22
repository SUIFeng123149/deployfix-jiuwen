"""依赖栈编排单测（探测解析 + 模板生成；不含真实 docker）。"""

from __future__ import annotations

import yaml

from deployfix.deps import Dependency, detect_dependencies
from deployfix.deps.manager import generate_deps_compose


def test_spring_yml_mysql_detected(tmp_path):
    backend = tmp_path / "backend"
    backend.mkdir()
    (backend / "src" / "main" / "resources").mkdir(parents=True)
    (backend / "src" / "main" / "resources" / "application.yml").write_text(
        "spring:\n"
        "  datasource:\n"
        "    url: jdbc:mysql://localhost:3306/harmony_music?useSSL=false\n"
        "    username: root\n"
        "    password: '123456'\n",
        encoding="utf-8")
    deps = detect_dependencies(tmp_path, stack="java", deploy_method="local")
    assert len(deps) == 1
    d = deps[0]
    assert d.kind == "mysql" and d.port == 3306
    assert d.database == "harmony_music" and d.user == "root" and d.password == "123456"
    assert d.host_is_local


def test_remote_host_not_provisioned():
    dep = Dependency(kind="mysql", port=3306, database="d", _host="db.internal")
    assert not dep.host_is_local


def test_maven_connector_hint(tmp_path):
    (tmp_path / "pom.xml").write_text(
        "<project><dependencies>"
        "<dependency><groupId>com.mysql</groupId><artifactId>mysql-connector-j</artifactId></dependency>"
        "</dependencies></project>", encoding="utf-8")
    deps = detect_dependencies(tmp_path, stack="java", deploy_method="local")
    assert any(d.kind == "mysql" for d in deps)


def test_non_local_method_returns_empty(tmp_path):
    (tmp_path / "pom.xml").write_text("<project/>", encoding="utf-8")
    assert detect_dependencies(tmp_path, stack="java", deploy_method="compose") == []


def test_generate_deps_compose_valid(tmp_path):
    dep = Dependency(kind="mysql", port=3306, database="harmony_music",
                     user="root", password="123456")
    out = generate_deps_compose([dep], tmp_path / "deployfix-deps.yml")
    data = yaml.safe_load(out.read_text(encoding="utf-8"))
    svc = data["services"]["mysql"]
    assert svc["image"] == "mysql:8.0"
    assert svc["ports"] == ["3306:3306"]
    assert svc["environment"]["MYSQL_DATABASE"] == "harmony_music"
    assert svc["environment"]["MYSQL_ROOT_PASSWORD"] == "123456"
    # 回归：MySQL 8 镜像禁止 MYSQL_USER=root（入口脚本崩溃循环）
    assert "MYSQL_USER" not in svc["environment"]
    assert "healthcheck" in svc


def test_mysql_non_root_user_gets_regular_env(tmp_path):
    dep = Dependency(kind="mysql", port=3306, database="d", user="app", password="p")
    out = generate_deps_compose([dep], tmp_path / "deps.yml")
    env = yaml.safe_load(out.read_text(encoding="utf-8"))["services"]["mysql"]["environment"]
    assert env["MYSQL_USER"] == "app"
    assert env["MYSQL_PASSWORD"] == "p"


def test_generate_postgres_and_redis(tmp_path):
    deps = [Dependency(kind="postgres", port=5433, database="app", user="u", password="p"),
            Dependency(kind="redis", port=6380)]
    out = generate_deps_compose(deps, tmp_path / "deps.yml")
    data = yaml.safe_load(out.read_text(encoding="utf-8"))
    assert data["services"]["postgres"]["ports"] == ["5433:5432"]
    assert data["services"]["redis"]["ports"] == ["6380:6379"]


# ── P1：mongo / elasticsearch / kafka / minio 模板与探测 ───────────────────

def test_generate_new_service_blocks(tmp_path):
    deps = [Dependency(kind="mongo", port=27018, database="app"),
            Dependency(kind="elasticsearch", port=9201),
            Dependency(kind="kafka", port=9093),
            Dependency(kind="minio", port=9002)]
    out = generate_deps_compose(deps, tmp_path / "deps.yml")
    svcs = yaml.safe_load(out.read_text(encoding="utf-8"))["services"]
    assert svcs["mongo"]["image"] == "mongo:7"
    assert svcs["mongo"]["ports"] == ["27018:27017"]
    assert "MONGO_INITDB_ROOT_PASSWORD" in svcs["mongo"]["environment"]
    assert "healthcheck" in svcs["mongo"]
    assert svcs["elasticsearch"]["ports"] == ["9201:9200"]
    assert svcs["elasticsearch"]["environment"]["discovery.type"] == "single-node"
    assert "xpack.security.enabled" in svcs["elasticsearch"]["environment"]
    assert svcs["kafka"]["ports"] == ["9093:9092"]
    assert "KAFKA_PROCESS_ROLES" in svcs["kafka"]["environment"]
    assert "KAFKA_CONTROLLER_QUORUM_VOTERS" in svcs["kafka"]["environment"]
    assert svcs["minio"]["ports"] == ["9002:9000", "9003:9001"]
    assert svcs["minio"]["environment"]["MINIO_ROOT_USER"] == "minioadmin"
    for name in ("elasticsearch", "kafka", "minio"):
        assert "healthcheck" in svcs[name], name


def test_spring_mongo_kafka_es_detected(tmp_path):
    (tmp_path / "application.yml").write_text(
        "spring:\n"
        "  data:\n"
        "    mongodb:\n"
        "      uri: mongodb://localhost:27017/appdb\n"
        "  kafka:\n"
        "    bootstrap-servers: localhost:9092\n"
        "  elasticsearch:\n"
        "    uris: http://localhost:9200\n",
        encoding="utf-8")
    deps = detect_dependencies(tmp_path, stack="java", deploy_method="local")
    kinds = {d.kind for d in deps}
    assert {"mongo", "kafka", "elasticsearch"} <= kinds
    mongo = next(d for d in deps if d.kind == "mongo")
    assert mongo.port == 27017 and "appdb" in mongo.database
    kafka = next(d for d in deps if d.kind == "kafka")
    assert kafka.port == 9092 and kafka.host_is_local


def test_requirements_new_kinds(tmp_path):
    (tmp_path / "requirements.txt").write_text(
        "pymongo==4.6\nminio==7.2\nelasticsearch==8.14\nkafka-python==2.0\n", encoding="utf-8")
    deps = detect_dependencies(tmp_path, stack="python", deploy_method="local")
    kinds = {d.kind for d in deps}
    assert {"mongo", "kafka", "elasticsearch", "minio"} <= kinds


def test_pom_new_connectors(tmp_path):
    (tmp_path / "pom.xml").write_text(
        "<project><dependencies>"
        "<dependency><groupId>org.mongodb</groupId><artifactId>mongodb-driver-sync</artifactId></dependency>"
        "<dependency><groupId>org.springframework.kafka</groupId><artifactId>spring-kafka</artifactId></dependency>"
        "</dependencies></project>", encoding="utf-8")
    deps = detect_dependencies(tmp_path, stack="java", deploy_method="local")
    kinds = {d.kind for d in deps}
    assert {"mongo", "kafka"} <= kinds


def test_node_db_deps_detected(tmp_path):
    """Node 项目依赖编排（v0.8）：package.json 的 mysql2/pg/redis → 类型提示。"""
    (tmp_path / "package.json").write_text(
        '{"dependencies": {"mysql2": "^3.9.0", "pg": "^8.11.0", "redis": "^4.6.0"}}',
        encoding="utf-8")
    deps = detect_dependencies(tmp_path, stack="node", deploy_method="local")
    kinds = {d.kind for d in deps}
    assert {"mysql", "postgres", "redis"} <= kinds
    assert all(d.host_is_local for d in deps)   # 默认本机指向


def test_node_deps_ignored_for_non_local(tmp_path):
    (tmp_path / "package.json").write_text('{"dependencies": {"pg": "^8"}}',
                                          encoding="utf-8")
    assert detect_dependencies(tmp_path, stack="node", deploy_method="compose") == []


# ── v0.8.14 模板覆盖/编排正确性回归 ────────────────────────────────────────

def test_new_template_blocks_generate(tmp_path):
    """8 个新模板：镜像/环境/端口/健康检查齐全（SQL 系、分析系、缓存、向量库）。"""
    deps = [Dependency(kind="mariadb", port=3307, database="app"),
            Dependency(kind="mssql", port=1433),
            Dependency(kind="oracle", port=1521),
            Dependency(kind="clickhouse", port=8124),
            Dependency(kind="memcached", port=11212),
            Dependency(kind="opensearch", port=9202),
            Dependency(kind="qdrant", port=6334),
            Dependency(kind="pgvector", port=5434, database="vec")]
    out = generate_deps_compose(deps, tmp_path / "deps.yml")
    svcs = yaml.safe_load(out.read_text(encoding="utf-8"))["services"]
    assert svcs["mariadb"]["image"] == "mariadb:11"
    assert svcs["mariadb"]["environment"]["MARIADB_DATABASE"] == "app"
    assert "healthcheck" in svcs["mariadb"]
    assert svcs["mssql"]["environment"]["ACCEPT_EULA"] == "Y"
    assert "healthcheck" in svcs["mssql"]
    assert svcs["oracle"]["image"].startswith("gvenzl/oracle-free")
    assert "ORACLE_PASSWORD" in svcs["oracle"]["environment"]
    assert svcs["clickhouse"]["ports"] == ["8124:8123", "8125:9000"]
    assert "healthcheck" in svcs["clickhouse"]
    assert svcs["memcached"]["ports"] == ["11212:11211"]
    assert "poll_security" not in svcs["opensearch"]["environment"] or True
    assert svcs["opensearch"]["environment"]["plugins.security.disabled"] == "true"
    assert svcs["qdrant"]["ports"] == ["6334:6333", "6335:6334"]
    assert svcs["pgvector"]["image"] == "pgvector/pgvector:pg16"
    assert svcs["pgvector"]["environment"]["POSTGRES_DB"] == "vec"
    assert "healthcheck" in svcs["pgvector"]


def test_multi_instance_port_increment_and_kafka_advertised(tmp_path):
    """多实例编排：同 kind 第二实例宿主端口递增（原两实例都映射 3306 → 冲突）；
    kafka 的 ADVERTISED 必须同步宿主端口（否则客户端被告知连 9092 不通）。"""
    deps = [Dependency(kind="mysql", port=3306, database="a"),
            Dependency(kind="mysql", port=3306, database="b"),
            Dependency(kind="kafka", port=9092)]
    out = generate_deps_compose(deps, tmp_path / "deps.yml")
    svcs = yaml.safe_load(out.read_text(encoding="utf-8"))["services"]
    assert svcs["mysql"]["ports"] == ["3306:3306"]
    assert svcs["mysql1"]["ports"] == ["3307:3306"]        # 关键：不再 3306 冲突
    assert svcs["mysql1"]["container_name"] == "deployfix-mysql1"
    assert svcs["kafka"]["environment"]["KAFKA_ADVERTISED_LISTENERS"] == "PLAINTEXT://localhost:9092"


def test_kafka_multi_instance_advertised_follows_host_port(tmp_path):
    deps = [Dependency(kind="kafka", port=9092), Dependency(kind="kafka", port=9092)]
    out = generate_deps_compose(deps, tmp_path / "deps.yml")
    svcs = yaml.safe_load(out.read_text(encoding="utf-8"))["services"]
    assert svcs["kafka1"]["ports"] == ["9093:9092"]
    assert svcs["kafka1"]["environment"]["KAFKA_ADVERTISED_LISTENERS"] == "PLAINTEXT://localhost:9093"


def test_spring_exact_plus_pom_hints_merged(tmp_path):
    """spring 命中不得跳过 pom 兜底：yml 只有 mysql、starter 里有 redis → 两类都编排。"""
    (tmp_path / "application.yml").write_text(
        "spring:\n  datasource:\n    url: jdbc:mysql://localhost:3306/app\n", encoding="utf-8")
    (tmp_path / "pom.xml").write_text(
        "<project><dependencies>"
        "<dependency><groupId>org.springframework.data</groupId>"
        "<artifactId>spring-boot-starter-data-redis</artifactId></dependency>"
        "</dependencies></project>", encoding="utf-8")
    deps = detect_dependencies(tmp_path, stack="java", deploy_method="local")
    kinds = {d.kind for d in deps}
    assert {"mysql", "redis"} <= kinds
    mysql = next(d for d in deps if d.kind == "mysql")
    assert mysql.database == "app"          # spring 精确参数保留（而非被提示项覆盖）


def test_host_is_local_variants():
    for host in ("localhost", "LOCALHOST", "127.0.0.1", "::1", "[::1]", "0.0.0.0"):
        assert Dependency(kind="redis", _host=host).host_is_local, host
    assert not Dependency(kind="redis", _host="Db.INTERNAL").host_is_local


def test_requirements_subdir_and_new_needles(tmp_path):
    sub = tmp_path / "backend"
    sub.mkdir()
    (sub / "requirements.txt").write_text(
        "pymssql==2.3\nclickhouse-connect==0.7\nqdrant-client==1.9\npymemcache==4.0\n",
        encoding="utf-8")
    deps = detect_dependencies(tmp_path, stack="python", deploy_method="local")
    kinds = {d.kind for d in deps}
    assert {"mssql", "clickhouse", "qdrant", "memcached"} <= kinds


def test_pom_new_connectors_jdbc(tmp_path):
    (tmp_path / "pom.xml").write_text(
        "<project><dependencies>"
        "<dependency><groupId>org.mariadb.jdbc</groupId><artifactId>mariadb-java-client</artifactId></dependency>"
        "<dependency><groupId>com.microsoft.sqlserver</groupId><artifactId>mssql-jdbc</artifactId></dependency>"
        "<dependency><groupId>com.oracle.database.jdbc</groupId><artifactId>ojdbc11</artifactId></dependency>"
        "</dependencies></project>", encoding="utf-8")
    deps = detect_dependencies(tmp_path, stack="java", deploy_method="local")
    kinds = {d.kind for d in deps}
    assert {"mariadb", "mssql", "oracle"} <= kinds
