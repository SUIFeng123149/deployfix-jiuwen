#!/usr/bin/env python3
"""Python 侧**生产者** —— `acceptance/65`（与 Python 引擎互读数据目录）的 ① 半。

用法：`python produce.py <数据目录>`（`acceptance/65` 自己造一个临时目录传进来）。

纪律（`DECISIONS` D52）：**只用传进来的目录**，绝不碰 `~/.deployfix`。
这里靠 `os.environ["DEPLOYFIX_HOME"] = <数据目录>` 做到 —— 注意必须**在 import deployfix 之前**设，
因为 Python 侧的 `config.APP_DIR` / `secrets_store.secrets_dir` 都是**导入期常量**
（这正是 Go 侧 `AppDirOf` 存在的原因，见 `docs/dev/go-architecture.md` §10.4 第 18 条）。

产出四样"真数据"（挑的是最有价值、也最容易在跨语言上翻车的四种编码面）：

| 文件 | 为什么挑它 | 冻结的跨语言口径 |
|---|---|---|
| `config.toml` | 行级改写（保留注释/顺序），不是"解析→序列化"整文件重写 | 中文注释保留、TOML 字符串转义（路径里的 `\\`）、标量类型 |
| `deployed.json` | 信封 `{schema,updated_at,deployed}` + 22 个字段的**声明序** | `ensure_ascii=False`（中文直出）、`port` 是 int 不是 float、嵌套列表/对象列表 |
| `secrets/<slug>.env` | 密钥面（铁律 6）+ 键**排序**渲染 | 键序、值里的非 ASCII、权限收紧 |
| `sessions.db` | SQLite（跨语言只靠**磁盘格式**，谁都不许改 schema） | 表结构、时间戳 ISO 形状、`ensure_ascii=False` 的 payload |

最后往 stdout 打一份 **provenance JSON**（解释器版本 / deployfix 版本 / 每个产物的
sha256 / 字节数），供 Go 侧与报告取证：**"这份数据确实是 Python 写出来的"**要能自证。
"""

from __future__ import annotations

import hashlib
import json
import os
import sys
from pathlib import Path


def sha256_of(path: Path) -> str:
    return hashlib.sha256(path.read_bytes()).hexdigest()


def main() -> int:
    if len(sys.argv) < 2:
        print("用法: produce.py <数据目录>", file=sys.stderr)
        return 2
    home = Path(sys.argv[1]).expanduser().resolve()
    home.mkdir(parents=True, exist_ok=True)
    # **必须早于 import deployfix**（见模块 docstring）。
    os.environ["DEPLOYFIX_HOME"] = str(home)

    from deployfix import config as cfg
    from deployfix import deployed, secrets_store
    from deployfix.core.session import SessionStore
    from deployfix.core.state_machine import State

    report: dict = {"home": str(home), "python": sys.version.split()[0]}
    try:
        import deployfix as _pkg
        report["deployfix_version"] = getattr(_pkg, "__version__", "")
        report["deployfix_file"] = str(Path(_pkg.__file__).resolve())
    except Exception as exc:                                  # noqa: BLE001
        report["deployfix_version"] = f"(拿不到: {exc})"

    if Path(cfg.APP_DIR).resolve() != home:
        print(f"✗ 数据目录没被 DEPLOYFIX_HOME 接管：APP_DIR={cfg.APP_DIR}", file=sys.stderr)
        return 3

    # ── ① config.toml ────────────────────────────────────────────────────
    config_path = Path(cfg.ensure_user_config(cfg.config_path()))
    # 往 `[llm]` 段里插一行**中文注释**：Go 侧的行级改写必须原样保留它
    # （"解析→序列化"的写法会把它吃掉 —— 那正是这条判据要抓的）。
    lines = config_path.read_text(encoding="utf-8").splitlines(keepends=True)
    injected = []
    for line in lines:
        injected.append(line)
        if line.strip() == "[llm]":
            injected.append("# 互读探针中文注释：Go 侧行级改写不许删我\n")
    config_path.write_text("".join(injected), encoding="utf-8", newline="\n")

    workspace = str(home / "ws-中文目录")
    report["config_changed"] = cfg.write_config_values(
        config_path,
        scalars=[("agent", "max_iterations", 42),
                 ("scaffold", "workspace", workspace),
                 ("llm", "timeout_s", 300)],
    )
    report["config_workspace"] = workspace
    report["config_path"] = str(config_path)

    # ── ② deployed.json ──────────────────────────────────────────────────
    root_a = home / "proj-one"
    root_b = home / "项目二"
    root_a.mkdir(parents=True, exist_ok=True)
    root_b.mkdir(parents=True, exist_ok=True)
    row_a = deployed.register(
        root=root_a, name="互读探针-甲", form="compose",
        entry=str(root_a / "docker-compose.yml"), port=6380,
        url="http://127.0.0.1:6380", images=["redis:7.2", "nginx:1.25"],
        source="https://github.com/example/one.git", commit="a" * 40,
        session_id="s-interop-1", last_result="ok", last_message="互读探针：已确认部署",
        start_cmds=[["docker", "compose", "up", "-d"],
                    ["bash", "-lc", "echo 中文 >> log 2>&1"]],
        start_cwd=str(root_a), log_hint=str(root_a / "deploy.log"),
        env_patches=[{"key": "JAVA_HOME", "value": "/opt/jdk21", "source": "session"},
                     {"key": "NODE_OPTIONS", "value": "--openssl-legacy-provider",
                      "source": "session"}],
        ports=[6380, 6381],
    )
    row_b = deployed.register(root=root_b, name="互读探针-乙", form="local",
                              last_result="failed", last_message="互读探针：故意失败一次")
    report["deployed_ids"] = [row_a.id, row_b.id]
    report["deployed_root_a"] = str(root_a)
    report["deployed_root_b"] = str(root_b)

    # ── ③ secrets/<slug>.env ─────────────────────────────────────────────
    slug = secrets_store.slug_for(root_a, "redis")
    secrets_store.save(slug, {"REDIS_PASSWORD": "p@ss-中文-1",
                              "MINIO_SECRET_KEY": "qwerty123456",
                              "PLAIN_FLAG": "on"})
    report["secrets_slug"] = slug

    # ── ④ sessions.db ────────────────────────────────────────────────────
    session_id = "s-interop-0001"
    store = SessionStore(home / "sessions.db")
    store.create(session_id, home / "项目会话根", "container",
                 {"stack": "compose", "files": ["docker-compose.yml"]})
    store.set_state(session_id, State.EXECUTE, 4)
    store.set_summary(session_id, "互读探针摘要：中文 + emoji 🚀")
    store.set_tokens(session_id, {"prompt": 123, "completion": 45, "total": 168})
    store.add_command(session_id, ["docker", "compose", "up", "-d"], 1, "auto", 0)
    store.add_command(session_id, ["bash", "-lc", "echo 中文 > /tmp/x"], 2,
                      "confirm-once", None)
    store.add_patch(session_id, "src/中文模块.py", True, "--- a\n+++ b\n@@ -1 +1 @@\n")
    store.set_project_facts(session_id, {"files": ["docker-compose.yml"], "stack": "compose"})
    report["session_id"] = session_id

    # ── provenance ───────────────────────────────────────────────────────
    artifacts = {
        "config.toml": config_path,
        "deployed.json": home / "deployed.json",
        f"secrets/{slug}": home / "secrets" / slug,
        "sessions.db": home / "sessions.db",
    }
    report["artifacts"] = {
        name: {"sha256": sha256_of(path), "size": path.stat().st_size,
               "rel": str(path.relative_to(home))}
        for name, path in artifacts.items()
    }
    print(json.dumps(report, ensure_ascii=False, sort_keys=True))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
