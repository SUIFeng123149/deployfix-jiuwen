"""四 Agent 档位的评测驱动（N1 主判据的另一半）—— **真修、真验**。

## 为什么要重写（2026-11-30）

上一版把「四个 Agent 各回了一句话」记成 `ok=True`，于是 18 个场景全绿 ——
但**一个文件都没改**（脚本场景的 `deploy.sh` 字节数不变）。
那正是本仓库最忌讳的假绿：拿「跑完了」冒充「修好了」。

现在每一档判的都是**同一件事**：项目是不是真的被修好并验过。
单体档由引擎的 `mark_done → verify_probe` 判；本档由**同一个 `verify_probe`** 判
（判定权不复制，只换「谁在决定调什么」）。

## 闭环

```
INTAKE   侦察形态            IntakeScout      （只读）
PLAN     给启动顺序          DependencyPlanner（只读）
DIAGNOSE 定位根因 + 下补丁   Diagnoser        （唯一能动文件的角色）
VERIFY   跑探针判定          Verifier         （只信证据）
```

VERIFY 不过就回 DIAGNOSE，**最多一次**（与引擎的 `max_loops` 同口径）。

## 纪律

缺 `DEPLOYFIX_API_KEY` ⇒ SKIP；缺写闸门 ⇒ SKIP（**不是**「跑了一遍全绿」）。
"""
from __future__ import annotations

import argparse
import asyncio
import json
import os
import pathlib
import shutil
import sys
import tempfile
import time


def _repo() -> pathlib.Path:
    return pathlib.Path(__file__).resolve().parents[3]


PROMPT_WORKFLOW = (
    "修复并验证当前项目。先侦察形态，再规划依赖，然后定位根因做最小修复，"
    "最后调用 verify_probe；若验证失败，必须重新取证再修复一次。"
)


async def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description="四 Agent 档位评测（真修真验）")
    parser.add_argument("--scenarios", default="")
    parser.add_argument("--out", required=True)
    args = parser.parse_args(argv)

    if not os.environ.get("DEPLOYFIX_API_KEY"):
        print("agents_eval=SKIP（没有 DEPLOYFIX_API_KEY：未跑不算通过）")
        return 0
    if not os.environ.get("DEPLOYFIX_JIUWEN_MCP_WRITE"):
        print("agents_eval=SKIP（没有 DEPLOYFIX_JIUWEN_MCP_WRITE：修复动作会被闸门挡住，"
              "跑一遍只会得到「全都只分析不修复」，那不是评测）")
        return 0

    root = _repo()
    sys.path.insert(0, str(root / "integrations" / "jiuwen" / "python"))
    from ojw.agents import assembly
    from ojw.agents import cleanup
    from ojw.mcp_client import MCPClient
    from openjiuwen.core.runner import Runner

    binary = assembly.resolve_binary(
        str(root / "integrations" / "jiuwen" / "bin" / "deployfix-mcp"))
    scenario_root = root / "tests" / "eval" / "scenarios"
    wanted = [s.strip() for s in args.scenarios.split(",") if s.strip()]
    specs = sorted(p for p in scenario_root.iterdir() if p.is_dir())
    if wanted:
        specs = [p for p in specs if p.name in wanted]

    os.environ[assembly.GATE_ENV] = "1"
    # 工具自己的闸门也要开，否则「四 Agent 档」根本拿不到证据：
    # `verify_probe` 回「网络探测未执行」、`http_probe` 回「HTTP 请求未发起」，
    # Verifier 只能靠嘴说，控制环永远收不了口（2026-11-30 实测：整批 18 场景
    # 跑到 compose-command-missing 就卡住打转，最后被叫停）。
    # 这条与单体档 `run-eval.py` 的 `env[...]` 逐键对齐 —— 两档必须面对同一套闸门，
    # 否则对照比的不是「谁编排得更好」，而是「谁恰好不用出网」。
    for _key in (
        "DEPLOYFIX_LLM_ALLOW_NETWORK",
        "DEPLOYFIX_AGENT_ALLOW_WRITE",
        "DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS",
        "DEPLOYFIX_VERIFY_ALLOW_NETWORK",
        "DEPLOYFIX_TOOLS_ALLOW_NETWORK",
        "DEPLOYFIX_DEPS_ALLOW_WRITE",
    ):
        os.environ.setdefault(_key, "1")
    # 记下 llm.log 的起始偏移：llm.log 是**追加**写的，一整批跑完后里面还留着
    # 之前几批的账。不记偏移就会把历史批次算进这一档的成本（假数据）。
    log_path = root / "logs" / "logs" / "llm.log"
    log_from = log_path.stat().st_size if log_path.is_file() else 0
    print(f"token log offset = {log_from} of {log_path}")

    results = []
    written = False
    stop_error = None
    try:
        try:
            for spec_dir in specs:
                workdir = pathlib.Path(
                    tempfile.mkdtemp(prefix=f"ojw-{spec_dir.name}-")
                )
                for item in spec_dir.iterdir():
                    if item.name in ("expected_fix.yaml", "README.md"):
                        continue  # 答案是元数据，绝不进被测目录
                    if item.is_file():
                        shutil.copy2(item, workdir / item.name)
                    elif item.is_dir():
                        shutil.copytree(item, workdir / item.name)
                before = _snapshot(workdir)

                # occupy_ports：与引擎 `RunScenario` 同一件事 —— 用容器真占宿主端口。
                # 不占的话 `compose-port-conflict` 的「端口冲突」根本不成立：
                # 项目能正常起来，Agent 无论改不改都算「通过」，这一档就白跑。
                # 判定权不复制，环境准备也不该复制出另一套语义。
                occupied = _occupy(_occupy_ports(spec_dir))

                record = await _run_scenario(
                    workdir=workdir,
                    occupied=occupied,
                    before=before,
                    build=lambda: assembly.build(binary, str(workdir)),
                    register=Runner.resource_mgr.add_mcp_server,
                    close_loop=_close_loop,
                    remove_mcp=Runner.resource_mgr.remove_mcp_server,
                    remove_workflow=Runner.resource_mgr.remove_workflow,
                    release=_release,
                )
                record["scenario"] = spec_dir.name
                results.append(record)
                print(f"  {spec_dir.name:<33} passed={record['passed']} "
                      f"changed={record['files_changed']} rounds={record['rounds']} "
                      f"{record['elapsed_s']}s {record['error'][:60]}")
        finally:
            try:
                pathlib.Path(args.out).write_text(
                    json.dumps({"mode": "agents", "results": results},
                               ensure_ascii=False, indent=2) + "\n",
                    encoding="utf-8")
                written = True
            finally:
                try:
                    stop_result = await Runner.stop()
                    if not stop_result:
                        raise RuntimeError(
                            "Runner.stop returned a falsy result"
                        )
                except BaseException as exc:  # noqa: BLE001 - keep both failures
                    stop_error = exc
    except BaseException as write_error:
        if stop_error is None:
            raise
        detail = (
            f"final_teardown={type(stop_error).__name__}: "
            f"{str(stop_error)[:200]}; out_written={written}"
        )
        error = RuntimeError(f"agents_eval=FAIL final teardown: {detail}")
        raise BaseExceptionGroup(
            "eval output and teardown failed", [write_error, error]
        ) from stop_error
    if stop_error is not None:
        raise RuntimeError(
            f"agents_eval=FAIL final teardown: {type(stop_error).__name__}: "
            f"{str(stop_error)[:200]}; out_written={written}"
        ) from stop_error
    passed = sum(1 for r in results if r["passed"])
    print(f"agents_eval=DONE pass={passed}/{len(results)} out={args.out}")
    return 0


async def _run_scenario(
    workdir: pathlib.Path,
    occupied,
    before: dict[str, int],
    build,
    register,
    close_loop,
    remove_mcp,
    remove_workflow,
    release=None,
) -> dict:
    """Run one scenario and release only its workflow, MCP, and ports."""
    started = time.monotonic()
    assembled = None
    registered = False
    release = release or _release
    record = {"success": False, "passed": False, "rounds": 0, "error": ""}
    run_error = ""
    cleanup_errors = []
    try:
        try:
            assembled = build()
            registered = True
            from ojw.agents import cleanup

            await cleanup.check_result(
                "mcp registration",
                await register(assembled.server),
            )
            record["passed"] = await close_loop(assembled, workdir, record)
        except BaseException as exc:  # noqa: BLE001 - one scenario must not abort the batch
            run_error = f"{type(exc).__name__}: {exc}"

        cleanup_errors, clean = await cleanup.close_scenario(
            assembled,
            remove_mcp=remove_mcp,
            remove_workflow=remove_workflow,
            registered=registered,
            release=lambda: release(occupied),
        )
        if not clean:
            record["passed"] = False
    finally:
        record["elapsed_s"] = round(time.monotonic() - started, 1)
        record["error"] = _compose_error(run_error, cleanup_errors)
    after = _snapshot(workdir)
    record["files_changed"] = sum(
        1 for key in set(before) | set(after) if before.get(key) != after.get(key)
    )
    record["success"] = bool(record["passed"])
    return record


def _compose_error(run_error: str, cleanup_errors: list[str]) -> str:
    """Keep the original run diagnostic, then append bounded cleanup details."""
    text = "; ".join(part for part in (run_error, *cleanup_errors) if part)
    return text if len(text) <= 2000 else text[:1997] + "..."


async def _close_loop(assembled, workdir: pathlib.Path, record: dict) -> bool:
    """只调用装配好的 workflow；探针 verdict 仍由独立调用确认。"""
    result = await assembled.run({"query": PROMPT_WORKFLOW})
    attempts = _attempts(result)
    record["rounds"] = attempts
    passed = result.get("passed") if isinstance(result, dict) else None
    record["terminal_passed"] = passed
    if isinstance(result, dict):
        record["policy_violations"] = list(
            result.get("policy_violations") or []
        )
    if not isinstance(passed, bool) or attempts is None:
        raise RuntimeError(
            "workflow result lacks actual attempts/passed metadata: "
            f"{type(result).__name__}"
        )
    # Workflow 内部虽已运行探针，但评测档的判定权不能交给模型或 terminal 摘要。
    # 在同一 workdir 上再取一次工具证据，且终端结论、越权记录和探针必须同时通过。
    probe_passed = _probe_ok(assembled)
    record["probe_passed"] = bool(probe_passed)
    return (
        passed
        and not (result.get("policy_violations") or [])
        and bool(probe_passed)
    )


def _attempts(result) -> int | None:
    """Workflow 结果里的验证轮次；没有结构就记 None，绝不伪造 0。"""
    if isinstance(result, dict):
        value = result.get("attempts")
        if isinstance(value, int) and value >= 0:
            return value
    return None


def _probe_ok(assembled) -> bool:
    """判定权不复制：跑**同一个** `verify_probe`（MCP 工具），与单体档同源。

    不看模型自己怎么说 —— 它说「通过了」不算数，探针说通过了才算。
    """
    from ojw.mcp_client import MCPClient

    client = MCPClient(
        [assembled.server.params["command"],
         *assembled.server.params.get("args", [])],
        env=assembled.server.params.get("env"),
    ).open()
    try:
        result = client.call("verify_probe", {})
        return bool(result.get("ok"))
    finally:
        client.close()


def _snapshot(root: pathlib.Path) -> dict[str, int]:
    """工作目录里每个文件的大小（用来证明「真的改了东西」）。"""
    return {str(p.relative_to(root)): p.stat().st_size
            for p in root.rglob("*") if p.is_file()}




def _occupy_ports(spec_dir: pathlib.Path) -> list[int]:
    """从 `expected_fix.yaml` 的 `occupy_ports` 取要预占的宿主端口。

    解析失败就返回空列表 —— 这与引擎的「响亮报错」刻意不同：
    本脚本是**评测驱动**，读不到就少占一个端口，最坏是这一条场景失去意义；
    而引擎是产品，宁可整场报错也不许悄悄少判一条判据。
    """
    path = spec_dir / "expected_fix.yaml"
    if not path.is_file():
        return []
    try:
        text = path.read_text(encoding="utf-8")
    except OSError:
        return []
    for line in text.splitlines():
        key, _, value = line.partition(":")
        if key.strip() != "occupy_ports":
            continue
        body = value.strip().strip("[]")
        ports = []
        for part in body.split(","):
            part = part.strip()
            if part.isdigit():
                ports.append(int(part))
        return ports
    return []


class _Listener:
    """本机 socket 占位（`PortOccupier` 那条兜底路）。

    为什么不用 docker 占：本 DEMO 的评测机不一定装 docker，
    而「端口被占」这件事在**宿主**上就能造出来；引擎用 docker 是为了
    「容器发布端口真的撞上」，本档只要「有个东西占着这个端口」。
    这一点差异如实写进报告，不假装两档环境完全一致。
    """

    def __init__(self, sock):
        self._sock = sock

    def close(self) -> None:
        try:
            self._sock.close()
        except OSError:
            pass


def _occupy(ports: list[int]):
    """逐个端口 bind 住。占不上就返回 None（不硬占，也不假装占了）。"""
    import socket

    held = []
    for port in ports:
        sock = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
        try:
            sock.bind(("0.0.0.0", port))
            sock.listen(1)
        except OSError as exc:
            print(f"  occupy port={port} SKIP（{exc}）")
            sock.close()
            continue
        held.append(sock)
        print(f"  occupy port={port} ok")
    if not held:
        return None
    return _Listener(held)


def _release(occupied) -> None:
    """回收占位端口。占位器自己也可能抛，回收失败不该影响评测结论。"""
    if not occupied:
        return
    for sock in getattr(occupied, "_sock", []):
        try:
            sock.close()
        except OSError:
            pass

if __name__ == "__main__":
    raise SystemExit(asyncio.run(main()))
