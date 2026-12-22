"""模板自带参数与敏感数据（v0.49.0，用户报的第 4 件事）。

用户原话："模板库中的有些模板会有额外的设置内容，比如说 flink 的选择版本、MinIO 会有管理员
账号和密码的设置，这部分也应该需要询问用户进行配置，并针对密码之类的需要保存长期记忆的
数据需要提醒用户自行保存或者放到一个专门存储这类敏感数据的目录地址中去。"

本文件锁住四件事：
1. 模板参数**能被问到**（字段齐全：type/choices/required/hint/save_hint）；
2. **必填与选项校验**（留空/瞎填不许开始部署）；
3. 密值**不进工程**（compose 里只有 `${ENV}` 引用）、只落专门敏感目录、权限收紧；
4. **长期记忆**（同项目同模板留空 → 沿用已存值）与**脱敏**（日志/会话里搜不到明文）。
"""

from __future__ import annotations

import json
import sys
from pathlib import Path

import pytest

from deployfix import secrets_store as ss
from deployfix.intake.scaffold import (
    Param,
    default_params,
    generate_project,
    get_template,
    split_params,
    template_catalog,
    validate_params,
)

PW = "S3cr3t-Pass-9527"


@pytest.fixture()
def cfg(tmp_path: Path) -> dict:
    return {"secrets": {"dir": str(tmp_path / "secrets")}}


# ── ① 参数能被问到 ────────────────────────────────────────────────────────
def test_catalog_exposes_option_fields():
    rows = {r["key"]: r for r in template_catalog()}
    flink = next(p for p in rows["flink"]["params"] if p["key"] == "version")
    assert flink["type"] == "select" and flink["choices"] == ["1.20.5", "2.3.0"], \
        "Flink 版本要能下拉选（用户点名的例子）"

    minio = {p["key"]: p for p in rows["minio"]["params"]}
    assert minio["user"]["required"] is True and minio["user"]["hint"], "账号要必填且有说明"
    pw = minio["password"]
    assert pw["type"] == "password" and pw["secret"] is True, "密码必须走密码控件"
    assert pw["env"] == "MINIO_ROOT_PASSWORD", "要给出环境变量名（compose 用 ${} 引用）"
    assert pw["save_hint"], "必须给「请自行保存」提醒"
    assert "不写进项目" in pw["save_hint"] or "不写进工程" in pw["save_hint"]
    assert rows["minio"]["secret_params"] == ["password"]


def test_secret_default_is_never_shipped_to_ui():
    """密值默认值不回传（否则等于把默认密码发到前端）。"""
    secret = Param(key="password", label="密码", default="minioadmin", secret=True)
    assert secret.public()["default"] == ""
    assert secret.public()["type"] == "password"


# ── ② 校验 ───────────────────────────────────────────────────────────────
def test_required_and_choices_validation():
    minio = get_template("minio")
    assert any("必填" in e for e in validate_params(minio, {"password": ""})), \
        "密码必填（留空会让容器起不来）"
    assert validate_params(minio, {"user": "admin", "password": PW}) == []

    flink = get_template("flink")
    errs = validate_params(flink, {"version": "9.9.9"})
    assert errs and "1.20.5" in errs[0]


def test_split_params_moves_secrets_out():
    public, secrets = split_params(get_template("minio"),
                                   {"user": "admin", "password": PW})
    assert public["user"] == "admin", "账号不是密值，照常渲染"
    assert public["password"] == "${MINIO_ROOT_PASSWORD}", "工程里只留引用"
    assert secrets == {"MINIO_ROOT_PASSWORD": PW}


# ── ③ 生成工程：明文绝不落盘 ─────────────────────────────────────────────
def test_generated_project_has_no_plaintext_secret(tmp_path: Path, cfg: dict):
    tpl = get_template("minio")
    res = generate_project(tpl, {"user": "admin", "password": PW},
                           out_dir=tmp_path / "minio", config=cfg)

    offenders = [str(p.relative_to(res.root)) for p in res.root.rglob("*")
                 if p.is_file() and PW in p.read_text(encoding="utf-8", errors="replace")]
    assert offenders == [], f"工程里出现明文密码：{offenders}"

    compose = (res.root / "docker-compose.yml").read_text(encoding="utf-8")
    assert "MINIO_ROOT_PASSWORD: ${MINIO_ROOT_PASSWORD}" in compose
    assert f'"{PW}"' not in compose

    # 敏感目录 + 权限 + 提示
    assert res.secrets_path and Path(res.secrets_path).is_file()
    assert ss.load(Path(res.secrets_path).name, config=cfg)["MINIO_ROOT_PASSWORD"] == PW
    mode = Path(res.secrets_path).stat().st_mode & 0o777
    if sys.platform != "win32":
        assert mode == 0o600, f"敏感文件必须只有本人可读写，实际 {oct(mode)}"
    assert "自行" in res.save_hint, "要提醒用户自行保存"
    assert "start.sh" in res.start_hint, "要给出用 --env-file 的启动方式"


def test_start_script_uses_env_file(tmp_path: Path, cfg: dict):
    tpl = get_template("minio")
    res = generate_project(tpl, {"user": "admin", "password": PW},
                           out_dir=tmp_path / "minio", config=cfg)
    sh = (res.root / "start.sh").read_text(encoding="utf-8")
    assert "--env-file" in sh and str(res.secrets_path) in sh
    assert PW not in sh, "启动脚本里也不能有明文"
    ps1 = (res.root / "start.ps1").read_text(encoding="utf-8")
    assert "--env-file" in ps1 and PW not in ps1


def test_readme_and_meta_point_to_secrets(tmp_path: Path, cfg: dict):
    tpl = get_template("minio")
    res = generate_project(tpl, {"user": "admin", "password": PW},
                           out_dir=tmp_path / "minio", config=cfg)
    readme = (res.root / "README.md").read_text(encoding="utf-8")
    assert "SECRETS" in readme or "敏感" in readme
    meta = (res.root / ".deployfix-scaffold.json").read_text(encoding="utf-8")
    assert "secret_vars" in meta and "MINIO_ROOT_PASSWORD" in meta
    assert PW not in meta


# ── ④ 长期记忆 + 脱敏 ───────────────────────────────────────────────────
def test_blank_secret_reuses_stored_value(tmp_path: Path, cfg: dict):
    """同项目同模板留空 → 沿用敏感目录里已存的那份（长期记忆），仍不落明文。"""
    tpl = get_template("minio")
    root = tmp_path / "minio"
    generate_project(tpl, {"user": "admin", "password": PW}, out_dir=root, config=cfg)
    res2 = generate_project(tpl, {"user": "admin", "password": ""},
                            out_dir=root, force=True, config=cfg)
    slug = ss.slug_for(root, "minio")
    assert ss.load(slug, config=cfg)["MINIO_ROOT_PASSWORD"] == PW
    assert PW not in (root / "docker-compose.yml").read_text(encoding="utf-8")
    assert res2.secret_vars == ("MINIO_ROOT_PASSWORD",)


def test_mask_text_hides_secret():
    text = f"启动失败：password={PW} 无效"
    masked = ss.mask_text(text, [PW])
    assert PW not in masked and "••••9527" in masked
    assert ss.mask_text("短值 ab", ["ab"]) == "短值 ••••"


def test_is_secrets_path_recognises_dedicated_dir(tmp_path: Path, cfg: dict):
    tpl = get_template("minio")
    res = generate_project(tpl, {"user": "admin", "password": PW},
                           out_dir=tmp_path / "minio", config=cfg)
    assert ss.is_secrets_path(res.secrets_path, config=cfg) is True
    assert ss.is_secrets_path(res.root / "docker-compose.yml", config=cfg) is False


def test_param_default_is_stable_for_non_secret_templates():
    """非密值模板（flink 等）行为不变：默认参数仍可直接生成。"""
    tpl = get_template("flink")
    assert default_params(tpl)["version"] == "1.20.5"
    assert validate_params(tpl, {}) == []


# ── ⑤ 界面：模板卡片要"问用户"，并把参数带上 ────────────────────────────
# v0.56.56 换锚（`DECISIONS` D66）：以**产品界面源**（Go 那份）为准。
UI = Path(__file__).resolve().parents[1] / "src" / "internal" / "webstatic" / "static" / "index.html"


@pytest.fixture()
def client(tmp_path: Path, monkeypatch: pytest.MonkeyPatch):
    """与 tests/test_web_settings_api.py 同款：自建 app，并把 APP_DIR 指到 tmp。

    （本仓库没有全局 client fixture；`/api/ask` 走的是 `/api/*` 前缀，不需要 token。）
    """
    from fastapi.testclient import TestClient

    from deployfix import config as cfg_mod
    from deployfix.web.app import create_app

    monkeypatch.setattr(cfg_mod, "APP_DIR", tmp_path, raising=False)
    monkeypatch.setattr(cfg_mod, "load_config", lambda *a, **kw: {}, raising=False)
    return TestClient(create_app())


def test_library_card_asks_for_params():
    """用户报的「应该询问用户进行配置」——卡片上要有参数面板与密码控件。"""
    html = UI.read_text(encoding="utf-8")
    assert "function buildTemplateParams" in html, "缺参数面板构造器"
    assert ".lib-params" in html and ".lib-card.filling .lib-params" in html, "缺参数面板样式"
    assert 'card.classList.add("filling")' in html, "点「用这个模板」应先展开参数面板"
    assert 'input.type = p.type === "password" ? "password" : "text"' in html, "密值要走密码框"
    assert "save_hint" in html and "请自行妥善保存" in html, "密值要当场提醒自行保存"
    assert "必填" in html, "必填项要提示"


def test_params_are_passed_to_backend_on_send_and_confirm():
    """参数必须随请求提交（v0.52.0 起：卡片直连为主，改写语句那条路才暂存）。"""
    html = UI.read_text(encoding="utf-8")
    # 主路径：部署意图卡直接把 template+params 发给后端
    assert "template: chosen.template, params: chosen.params," in html
    # 次要路径：「改为自然语言描述」暂存参数，由 send() 带上
    assert "S.templateParams = chosen;" in html, "改写语句那条路要暂存参数"
    assert "const extra = S.templateParams || {};" in html, "send() 要带上暂存的模板参数"


def test_web_rejects_missing_required_params(client):
    """必填没填不许落盘（HTTP 400 且提示到具体项）。"""
    r = client.post("/api/ask", json={
        "text": "帮我把 minio 用 docker 部署起来", "template": "minio",
        "confirm": True, "auto_deploy": False,
        "params": {"user": "admin", "password": ""},
    })
    assert r.status_code == 400
    body = r.json()
    assert "必填" in json.dumps(body, ensure_ascii=False)


def test_web_scaffold_reports_secrets_path_not_plaintext(client, tmp_path):
    """密值只出现在敏感目录；接口回传的是路径与提醒，**不回传明文**。"""
    project_dir = tmp_path / "minio-proj"

    r = client.post("/api/ask", json={
        "text": "帮我把 minio 用 docker 部署起来", "template": "minio",
        "confirm": True, "auto_deploy": False, "deploy_dir": str(project_dir),
        "params": {"user": "admin", "password": PW},
    })
    assert r.status_code == 200, r.text
    payload = json.dumps(r.json(), ensure_ascii=False)
    assert PW not in payload, "接口回传里出现明文密码"
    sc = r.json().get("scaffolded") or {}
    assert sc.get("secret_vars") == ["MINIO_ROOT_PASSWORD"]
    assert sc.get("save_hint"), "要带「请自行保存」提醒"
    assert str(project_dir) in json.dumps(sc, ensure_ascii=False)
    # 工程目录里也没有明文
    offenders = [str(p) for p in project_dir.rglob("*")
                 if p.is_file() and PW in p.read_text(encoding="utf-8", errors="replace")]
    assert offenders == []


# ── ⑥ 敏感数据不许随"长期留存"外泄（审计结论落地）──────────────────────────
def test_mask_patterns_covers_common_secret_shapes():
    """通用打码：不依赖"我们已知的值"，靠特征就能兜住常见形态。"""
    cases = [
        ("api_key=sk-abcdef0123456789abcdef", "sk-abcdef0123456789abcdef"),
        ("密码：password: hunter2xx", "hunter2xx"),
        ("docker run -e MYSQL_ROOT_PASSWORD=Sup3rSecret -d mysql", "Sup3rSecret"),
        ("postgres://admin:Pa55w0rd@db:5432/app", "Pa55w0rd"),
        ("Authorization: Bearer abcdefghijklmnop1234", "abcdefghijklmnop1234"),
        ("MINIO_SECRET_KEY=qwerty123456", "qwerty123456"),
    ]
    for text, secret in cases:
        masked = ss.mask_patterns(text)
        assert secret not in masked, f"未打码：{text} → {masked}"
        assert "••••" in masked
    # 正常文本不受影响
    assert ss.mask_patterns("容器 java 启动成功，端口 8085") == "容器 java 启动成功，端口 8085"


def test_kb_case_is_masked_before_persist(tmp_path):
    """知识库写入必须打码：kb/ 是入库 git 的目录，案例正文常带命令输出。"""
    from deployfix.kb.db import KBStore
    from deployfix.kb.models import FixCase

    store = KBStore(tmp_path / "kb.db")
    case = FixCase(
        id="c1", sig_hash="h1", kind="text", stack="java",
        symptom="启动失败：docker run -e MYSQL_ROOT_PASSWORD=Sup3rSecret -d mysql",
        root_cause="密码没注入，api_key=sk-abcdef0123456789abcdef 也没配",
        steps=["export TOKEN=zzzzsecretzzzz", "docker compose up -d"],
        verification="curl -H 'Authorization: Bearer abcdefghijklmnop1234' localhost:8080",
        env_snapshot={"docker_version": "29.7.2", "note": "PASSWORD=AnotherSecret1"},
    )
    store.upsert_case(case)
    row = store.get_case("c1")
    text = str(row) if row else ""
    if not text:                                    # 兜底：直接查库
        import sqlite3

        con = sqlite3.connect(tmp_path / "kb.db")
        text = str(con.execute("select * from cases").fetchall())
        con.close()
    for secret in ("Sup3rSecret", "sk-abcdef0123456789abcdef", "zzzzsecretzzzz",
                   "abcdefghijklmnop1234", "AnotherSecret1"):
        assert secret not in text, f"知识库里出现明文：{secret}"
    assert "docker compose up -d" in text, "普通步骤不该被打码掉"


def test_password_input_is_not_removed():
    """真机 bug 回归（用户报的）：点「用这个模板」看不到管理员密码输入框。

    根因：密码分支末尾多了一句 `holder.firstChild.remove()`，而 input 已被移进 two，
    firstChild 就是 two 本身 → **整个密码框被删掉**。这条测试锁住"输入框与显示按钮都要留"。
    """
    html = UI.read_text(encoding="utf-8")
    # 注意：修复注释里会提到旧写法，所以断言"带分号的真实调用"不存在
    assert "holder.firstChild.remove();" not in html, "这句会把密码框整块删掉，绝不许回来"
    assert "two.append(input, show);" in html, "密码框与「显示」按钮都要挂在同一行里"
    assert "holder.appendChild(two);" in html
    # 密值面板必须仍然带必填与保存提醒（别在修 bug 时丢了语义）
    assert 'p.required ? "（必填）" : ""' in html, "必填标记不能丢"


def test_settings_save_bar_sticks_and_is_not_duplicated():
    """v0.50.1 曾在头部加过保存按钮；v0.56.2 用户反馈"底部条已吸底跟随，顶部那个多余"→ 去掉。

    这条测试守住最终形态：**只有一个保存入口**，且它吸底跟随（滚到哪都能存）。
    """
    html = UI.read_text(encoding="utf-8")
    assert "position: sticky; bottom: 0" in html, "底部保存条要吸底跟随"
    assert 'id="setSave"' in html, "底部保存按钮要在"
    assert 'id="setSaveTop"' not in html, "顶部那个多余按钮应已移除"


# ── ⑦ 模板部署流程：参数与模板强绑定（v0.52.0，用户审查通过的方案）─────────
def test_template_card_binds_params_to_template():
    """「用这个模板」不再把模板名塞进输入框 —— 改为插一张部署意图卡。"""
    html = UI.read_text(encoding="utf-8")
    assert "function templateDeployCard(t, chosen)" in html, "缺部署意图卡"
    assert "templateDeployCard(t, chosen);" in html, "点「用这个模板」应渲染该卡"
    assert 'el.querySelector(".go").onclick' in html, "要有「开始部署」"
    assert 'el.querySelector(".edit").onclick' in html, "要有「改为自然语言描述」"
    # 直连会话：显式传 template + params（不经自然语言解析）
    assert "template: chosen.template, params: chosen.params," in html
    assert "confirm: true, auto_deploy: true," in html
    # 密值在卡上打码
    assert '••••（只写本机敏感目录）' in html, "密码类参数不能明文显示在卡上"


def test_template_card_edit_path_keeps_params_validated():
    """改语言那条路：参数暂存，但由后端按 template 校验（不匹配就作废）。"""
    html = UI.read_text(encoding="utf-8")
    assert "S.templateParams = chosen;" in html, "改写语句那条路要暂存参数"
    assert "参数会自动作废并提示" in html, "要如实告诉用户会发生什么"


def test_backend_drops_params_when_text_no_longer_matches_template(tmp_path):
    """后端约束：语句不再指向该模板 → 参数作废并回传提示（消除未知影响）。"""
    from fastapi.testclient import TestClient

    from deployfix import config as cfg_mod
    from deployfix.web.app import create_app

    monkey = __import__("pytest").MonkeyPatch()
    monkey.setattr(cfg_mod, "APP_DIR", tmp_path, raising=False)
    monkey.setattr(cfg_mod, "load_config", lambda *a, **kw: {}, raising=False)
    client = TestClient(create_app())

    r = client.post("/api/ask", json={
        "text": "帮我把 redis 用 docker 部署起来",      # 语句指向 redis
        "template": "minio",                            # 却带着 minio 的参数
        "params": {"user": "admin", "password": PW},
        "confirm": True, "auto_deploy": False,
        "deploy_dir": str(tmp_path / "proj"),
    })
    # 参数与语句不一致 → **什么都不建**，并说明原因（而不是拿错参数硬跑）
    assert r.status_code == 400, r.text
    body = r.json()
    detail = str(body.get("detail") or "")
    assert "已不再匹配模板 minio" in detail, f"要说明作废原因，实际：{body}"
    assert "重新选模板" in detail, "要给出可行动的下一步"
    assert PW not in str(body), "参数作废后更不该出现明文"
    monkey.undo()
