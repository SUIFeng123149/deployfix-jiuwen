"""kb_search 工具 + KnowledgeBase 编排单测（打桩向量层，不下载模型）。"""

from __future__ import annotations

from deployfix.kb.db import KBStore
from deployfix.kb.harvest import harvest_session
from deployfix.models import EnvFingerprint, ProjectProfile
from deployfix.tools.ctx import ToolContext
from deployfix.tools.registry import ToolResult

CONFIG = {
    "kb": {"path": "kb"},
    "embedding": {"mode": "local", "model": "BAAI/bge-small-zh-v1.5",
                  "hf_endpoint": "https://hf-mirror.com"},
    "rerank": {"enabled": False},
}


def _stub_kb(tmp_path):
    """构造 KnowledgeBase，打桩 embed/vector 层避免模型下载与 chroma 依赖。

    v0.13.1：向量检索是**可选能力**（默认 bm25）——本文件测的是向量路径，故显式开 vector。
    """
    from deployfix.kb.search import KnowledgeBase

    kb = KnowledgeBase({**CONFIG, "kb": {"path": str(tmp_path / "kb"), "vector": True}})

    def fake_embed(texts):
        return [[float(sum(ord(c) for c in t) % 100) / 100.0, 0.5] for t in texts]

    def fake_vector_search(query, top_k=10):
        return [{"doc_id": "self:doc1:0", "title": "案例文档",
                 "url": "session://s1", "text": "docker 端口冲突修复", "score": 0.12}]

    kb.embedder.embed = fake_embed
    kb.vector.search = fake_vector_search
    return kb


def test_fastpath_case_hit(tmp_path):

    kb = _stub_kb(tmp_path)
    case = harvest_session(
        kb=kb.store,
        session_id="s_test",
        project_root=tmp_path,
        deploy_method="compose",
        stack="node",
        command_records=[{"argv": ["docker", "compose", "build"], "exit_code": 0},
                         {"argv": ["docker", "compose", "up", "-d"], "exit_code": 0}],
        patch_records=[{"path": "Dockerfile"}],
        session_dir=tmp_path,
        summary="COPY 源文件缺失导致构建失败",
        failing_output="failed to solve: \"/missing-file.txt\": not found [exit=1]",
    )
    result = kb.search('failed to solve: "/missing-file.txt": not found [exit=1]')
    assert result["case"] is not None
    assert result["case"].id == case.id
    assert result["hits"]                     # 打桩向量层提供命中


def test_kb_search_tool_returns_text(tmp_path):
    import deployfix.kb.search as kb_search_mod
    from deployfix.kb.search import KnowledgeBase

    ctx = ToolContext(
        project=ProjectProfile(root=tmp_path),
        env=EnvFingerprint(),
        session_dir=tmp_path,
        # KB 路径必须落在 tmp_path：相对路径 "kb" 会按 cwd（仓库根）解析，
        # 把仓库内 tracked 的 kb/kb.db、kb/chroma/* 写脏（conftest 有守卫）。
        config={**CONFIG, "kb": {"path": str(tmp_path / "kb")}},
    )
    original = kb_search_mod.KnowledgeBase

    class _FakeKB(KnowledgeBase):
        def __init__(self, config):
            super().__init__(config)

        def search(self, raw_error, top_k=5):
            return {"signature": {"sig_hash": "abc123", "kind": "structured"},
                    "case": None, "hits": [{"title": "参考", "url": "http://x", "text": "内容", "score": 0.4}]}

    kb_search_mod.KnowledgeBase = _FakeKB
    try:
        # 通过注册中心调用真实 handler（handler 内部引用懒加载的 KnowledgeBase）
        from deployfix.tools.builtin import build_default_registry

        registry = build_default_registry()
        result: ToolResult = registry.execute(
            "kb_search", {"query": "muffled error"}, ctx)
        assert result.ok
        assert "参考" in result.output and "http://x" in result.output
    finally:
        kb_search_mod.KnowledgeBase = original


def test_kb_case_persistence(tmp_path):
    kb = KBStore(tmp_path / "kb.db")
    case = harvest_session(
        kb=kb, session_id="s2", project_root=tmp_path, deploy_method="compose",
        stack="python",
        command_records=[{"argv": ["docker", "compose", "build"], "exit_code": 0}],
        patch_records=[{"path": "a.py"}],
        session_dir=tmp_path,
        summary="ModuleNotFoundError: No module named 'pandas'",
        failing_output="Traceback (most recent call last):\nModuleNotFoundError: No module named 'pandas'\n[exit=1]",
    )
    listed = kb.list_cases()
    assert len(listed) == 1
    assert listed[0].sig_hash == case.sig_hash
    fetched = kb.get_case_by_signature(case.sig_hash)
    assert fetched is not None and fetched.session_id == "s2"


def test_harvest_steps_include_write_commands_and_diff(tmp_path):
    """修复步骤提炼（v0.8.10）：写级命令（tier≥1 且 exit 0）必须进步骤——原实现
    docker/git 开头被提前 continue，compose build/up 死代码永不沉淀；
    patch 步骤应含 diff 摘要（"改了什么"而非只知"改了哪个文件"）。"""
    kb = KBStore(tmp_path / "kb.db")
    case = harvest_session(
        kb=kb, session_id="s3", project_root=tmp_path, deploy_method="compose",
        stack="node",
        command_records=[
            {"argv": ["ls"], "tier": 0, "exit_code": 0},                      # 噪声 → 不收
            {"argv": ["kubectl", "get", "pods"], "tier": 0, "exit_code": 0},  # 只读 → 不收
            {"argv": ["curl", "-s", "http://x"], "tier": 1, "exit_code": 0},  # T1 但噪声 → 不收
            {"argv": ["docker", "compose", "build"], "tier": 1, "exit_code": 0},
            {"argv": ["docker", "compose", "up", "-d"], "tier": 1, "exit_code": 0},
            {"argv": ["npm", "install"], "tier": 1, "exit_code": 0},
            {"argv": ["docker", "compose", "up", "-d"], "tier": 1, "exit_code": 1},  # 失败 → 不收
        ],
        patch_records=[{"path": "Dockerfile", "diff": "--- a/Dockerfile\n+++ b/Dockerfile\n-FROM node:16\n+FROM node:20\n"}],
        session_dir=tmp_path,
        summary="构建失败",
        failing_output="",      # 无失败输出 → 摘要指纹
    )
    assert "docker compose build" in case.steps
    assert any("docker compose up -d" in s for s in case.steps)
    assert "npm install" in case.steps
    assert not any(s.startswith("ls") or "kubectl get" in s or "curl" in s for s in case.steps)
    patch_step = next(s for s in case.steps if s.startswith("修改 Dockerfile"))
    assert "FROM node:16" in patch_step and "FROM node:20" in patch_step


def test_harvest_index_write_through(monkeypatch, tmp_path):
    """write-through 索引（v0.8.10）：harvest 后案例立即进入检索索引（bm25+向量）——
    原断链：只写 cases 行，未来项目语义检索永远看不到新案例。"""
    from deployfix.kb import search as kb_search_mod
    from deployfix.kb.models import FixCase

    indexed: list = []
    kb_stub = type("KBStub", (), {"index_case": lambda self, c: indexed.append(c) or 1})()

    monkeypatch.setattr(kb_search_mod, "get_kb", lambda cfg: kb_stub)
    case = FixCase(id="c1", sig_hash="h1", kind="structured", stack="node",
                   deploy_method="compose", symptom="s", root_cause="r", steps=["a"],
                   verification="v", session_id="s", env_snapshot={}, status="candidate",
                   created_at="t")
    n = kb_search_mod.harvest_index_case({"kb": {"index_on_harvest": True}}, case)
    assert n == 1 and indexed == [case]

    # 配置关闭 → 不索引
    assert kb_search_mod.harvest_index_case({"kb": {"index_on_harvest": False}}, case) == 0


def test_end_to_end_diagnose_harvest_kb_search_connected(monkeypatch, tmp_path):
    """Q1 连通性端到端（v0.8.11）：Agent 成功会话 → 复现失败(首个失败输出)→ 修改 →
    验证通过 → 收获沉淀（cases + write-through 索引）→ 同一报错经 kb_search 命中
    自建案例（fast-path 签名与混合检索索引双通道均可达）。"""
    import json as _json

    from deployfix.core.agent import Agent
    from deployfix.core.events import EventBus
    from deployfix.core.session import SessionStore
    from deployfix.llm.gateway import LLMResult, ToolCall
    from deployfix.rag import store as rag_store
    from deployfix.sandbox.snapshot import SnapshotManager
    from deployfix.tools import build_default_registry
    from deployfix.tools.ctx import RunIO
    from deployfix.tools.registry import ToolResult

    class _FakeGateway:
        def __init__(self, script):
            self.script = list(script)

        def chat(self, messages, tools=None, temperature=0.2):
            if not self.script:
                raise AssertionError("script exhausted")
            return self.script.pop(0)

    project = tmp_path / "project"
    project.mkdir()
    (tmp_path / "session").mkdir(exist_ok=True)
    ctx = ToolContext(
        project=ProjectProfile(root=project, deploy_method="compose"),
        env=EnvFingerprint(),
        session_dir=tmp_path / "session",
        config={
            "approval": {"tier0": "auto", "tier1": "confirm-once",
                         "tier2": "confirm-always", "tier3": "danger"},
            "agent": {"max_iterations": 12, "verdict_on_escalate": False},
            "kb": {"path": str(tmp_path / "kb"), "index_on_harvest": True},
            "embedding": {"mode": "local", "model": "e2e-test-model"},
            "rerank": {"enabled": False},
        },
        events=EventBus(),
        snapshot=SnapshotManager(tmp_path / "session", project),
        io=RunIO(tmp_path / "session"),
        request_approval=lambda req: True,
    )

    def fake_embed(self, texts):
        return [[0.5, 0.5] for _ in texts]

    monkeypatch.setattr(rag_store.Embedder, "embed", fake_embed)   # 不下载模型

    def _tc(name, args):
        return ToolCall(id="call_x", name=name,
                        arguments=_json.dumps(args), parsed_arguments=args)

    registry = build_default_registry()
    registry.get("verify_probe").handler = lambda a, c: ToolResult(ok=True, output="服务全部 running")
    script = [
        LLMResult(tool_calls=[_tc("exec_command", {"argv": ["false"], "justification": "复现"})]),
        LLMResult(tool_calls=[_tc("fs_patch", {"path": "fix.txt", "old": "", "new": "ok"})]),
        LLMResult(tool_calls=[_tc("mark_done", {"summary": "复现 false 退出；修复并验证通过"})]),
    ]
    store = SessionStore(tmp_path / "sessions.db")
    report = Agent(_FakeGateway(script), registry, ctx, store, EventBus()).run()
    assert report.final_state.value == "HARVEST"

    # 未来项目同报错：kb_search 必须命中沉淀案例（fast-path 自建案例 或 混合检索 修复案例文档）
    res = registry.execute("kb_search", {"query": "[exit=1]"}, ctx)
    assert res.ok, res.output
    assert ("自建案例" in res.output) or ("修复案例" in res.output), res.output

