"""MCP 客户端：连回环的 deployfix-mcp（stdio）。

## 为什么客户端这么薄

工具面只有 14 个、传输只有 stdio、协议只有四帧（initialize / tools/list / tools/call / ping）——
引第三方 SDK 反而要跟它自己的版本节奏走。这里只实现**用到的那几帧**，判据是
「能被 openJiuwen 的 Agent 独立发现并调用」，不是「支持全部 MCP 特性」。
"""
from __future__ import annotations

import json
import subprocess
from typing import Any


class MCPError(RuntimeError):
    """协议层或工具层失败（消息里带原始帧，便于排查）。"""


class MCPClient:
    """一个子进程一条连接。用完必须 close()（否则子进程留在后台）。"""

    def __init__(self, argv: list[str]) -> None:
        self._argv = argv
        self._proc: subprocess.Popen[str] | None = None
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
        )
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
            raise MCPError(f"MCP 服务端关闭了连接（method={method}）")
        return json.loads(line)

    def list_tools(self) -> list[dict[str, Any]]:
        return self.request("tools/list", {})["result"]["tools"]

    def call(self, name: str, arguments: dict[str, Any]) -> dict[str, Any]:
        """返回工具结果：{"ok": bool, "text": str, "data": Any}。"""
        payload = self.request("tools/call", {"name": name, "arguments": arguments})
        if "error" in payload:
            raise MCPError(f"tools/call 协议错误：{payload['error']}")
        result = payload["result"]
        content = result.get("content") or []
        text = content[0].get("text", "") if content else ""
        return {"ok": not result.get("isError", False), "text": text,
                "data": result.get("structuredContent")}

    # ── standalone live probe ──────────────────────────────────────────────
