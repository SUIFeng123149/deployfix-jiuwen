"""MCP 客户端：连回环的 deployfix-mcp（stdio）。

## 为什么客户端这么薄

工具面只有 14 个、传输只有 stdio、协议只有四帧（initialize / tools/list / tools/call / ping）——
引第三方 SDK 反而要跟它自己的版本节奏走。这里只实现**用到的那几帧**，判据是
「能被 openJiuwen 的 Agent 独立发现并调用」，不是「支持全部 MCP 特性」。
"""
from __future__ import annotations

import json
import os
import subprocess
from collections.abc import Mapping
from threading import Thread
from typing import Any


class MCPError(RuntimeError):
    """协议层或工具层失败（消息里带原始帧，便于排查）。"""


class MCPClient:
    """一个子进程一条连接。用完必须 close()（否则子进程留在后台）。"""

    def __init__(self, argv: list[str], env: Mapping[str, str] | None = None) -> None:
        self._argv = argv
        if len(argv) > 2 and argv[1] == "--project-root":
            self._argv = [argv[0], "--project-root", argv[2]]
        self._env = dict(env) if env is not None else None
        self._proc: subprocess.Popen[str] | None = None
        self._stderr: bytearray = bytearray()
        self._stderr_thread: Thread | None = None
        self._next_id = 0

    # ── 生命周期 ────────────────────────────────────────────────────────────
    def open(self) -> "MCPClient":
        self._proc = subprocess.Popen(
            self._argv,
            stdin=subprocess.PIPE,
            stdout=subprocess.PIPE,
            stderr=subprocess.PIPE,
            text=True,
            encoding="utf-8",
            bufsize=1,
            env=self._env,
        )
        if self._proc.stderr is not None:
            self._stderr_thread = Thread(
                target=self._capture_stderr,
                args=(self._proc.stderr, self._stderr),
                name="deployfix-mcp-stderr",
                daemon=True,
            )
            self._stderr_thread.start()
        self.request("initialize", {})
        return self

    def close(self) -> None:
        proc, self._proc = self._proc, None
        if proc is None:
            return
        try:
            if proc.stdin:
                proc.stdin.close()
            proc.wait(timeout=5)
        except Exception:  # noqa: BLE001 - 收尾不许把主流程带崩
            proc.kill()
            proc.wait()

    @staticmethod
    def _capture_stderr(stream, captured: bytearray) -> None:
        """Drain stderr continuously so a diagnostic cannot block the server."""
        try:
            while chunk := stream.read(4096):
                captured.extend(chunk.encode("utf-8", errors="replace"))
        except (OSError, ValueError):
            return

    def _stderr_text(self) -> str:
        if self._stderr_thread is not None:
            self._stderr_thread.join(timeout=0.2)
        return self._stderr.decode("utf-8", errors="replace")

    def __enter__(self) -> "MCPClient":
        return self.open()

    def __exit__(self, *exc_info: object) -> None:
        self.close()

    # ── 协议 ────────────────────────────────────────────────────────────────
    def request(self, method: str, params: dict[str, Any]) -> dict[str, Any]:
        if self._proc is None or self._proc.stdin is None or self._proc.stdout is None:
            raise MCPError("MCP 客户端未打开")
        self._next_id += 1
        frame = {"jsonrpc": "2.0", "id": self._next_id, "method": method, "params": params}
        self._proc.stdin.write(json.dumps(frame, ensure_ascii=False) + "\n")
        self._proc.stdin.flush()
        line = self._proc.stdout.readline()
        if not line:
            stderr = self._stderr_text()
            detail = f"; stderr={stderr[:4000]}" if stderr else ""
            raise MCPError(f"MCP 服务端关闭了连接（method={method}）{detail}")
        return json.loads(line)

    def list_tools(self) -> list[dict[str, Any]]:
        return self.request("tools/list", {})["result"]["tools"]

    def call(self, name: str, arguments: dict[str, Any]) -> dict[str, Any]:
        """返回工具结果：{"ok": bool, "text": str, "data": Any}。"""
        payload = self.request("tools/call", {"name": name, "arguments": arguments})
        if "error" in payload:
            detail = self._stderr_text()
            suffix = f"; stderr={detail[:2048]}" if detail else ""
            raise MCPError(f"tools/call 协议错误：{payload['error']}{suffix}")
        result = payload["result"]
        content = result.get("content") or []
        text = content[0].get("text", "") if content else ""
        return {"ok": not result.get("isError", False), "text": text,
                "data": result.get("structuredContent")}
