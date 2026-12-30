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
import sys
import threading
import time
from typing import Any


def _close_timeout_error(_proc: Any, timeout: float) -> BaseException:
    return TimeoutError("mcp", timeout)


_CLOSE_TIMEOUT_ERROR = _close_timeout_error
_CLOSE_WAIT_S = 2.0


class MCPError(RuntimeError):
    """协议层或工具层失败（消息里带原始帧，便于排查）。"""


class MCPClient:
    """一个子进程一条连接。用完必须 close()（否则子进程留在后台）。"""

    def __init__(self, argv: list[str],
                 env: dict[str, str] | None = None) -> None:
        self._argv = argv
        self._env = env
        self._proc: subprocess.Popen[str] | None = None
        self._stderr = ""
        self._stderr_ready = False
        self._stderr_task = None
        self._stderr_reader = None
        self._next_id = 0

    # ── 生命周期 ────────────────────────────────────────────────────────────
    def open(self) -> "MCPClient":
        environment = self._env
        if environment is not None:
            # openJiuwen's stdio transport may pass a sparse approved-key map
            # rather than a complete process environment. The Windows loader
            # and bundled Python need SystemRoot/PATH even when credentials and
            # network remain parent-controlled.
            base = dict(os.environ)
            base.update(environment)
            base.pop("DEPLOYFIX_API_KEY", None)
            base.pop("DEPLOYFIX_JIUWEN_EMBED_API_KEY", None)
            # PyWin32's .pth removes every path already in site.PREFIXES,
            # including a runtime root that precedes site-packages. Without
            # this ordering, MCP's Windows stdio backend cannot import
            # pywintypes even though the bundled extension is present.
            # Simulated and relocated prefixes need not exist on the host yet;
            # all path comparisons below operate on absolute spellings.
            runtime_root = os.path.normpath(sys.prefix)
            package_root = os.path.join(runtime_root, "Lib", "site-packages")
            bundled = (
                package_root
                if os.name == "nt" and os.path.isdir(package_root)
                else ""
            )
            if bundled:
                python_path = [
                    entry for entry in
                    base.get("PYTHONPATH", "").split(os.pathsep)
                    if entry and os.path.normcase(os.path.abspath(entry)) !=
                    os.path.normcase(os.path.abspath(bundled))
                ]
                base["PYTHONPATH"] = os.pathsep.join(
                    [bundled, *python_path])
            else:
                base.pop("PYTHONPATH", None)
            environment = base
        self._proc = subprocess.Popen(
            self._argv,
            stdin=subprocess.PIPE,
            stdout=subprocess.PIPE,
            stderr=subprocess.PIPE,
            text=True,
            encoding="utf-8",
            bufsize=1,
            env=environment,
        )
        self._start_stderr_reader()
        try:
            self.request("initialize", {})
        except BaseException:
            self.close()
            detail = self.stderr_text()
            if detail:
                raise MCPError(
                    "MCP 子进程启动失败：" + detail[-4000:]) from None
            raise
        return self

    def __del__(self) -> None:
        # Startup failures before initialize must not strand a stdio child.
        proc = getattr(self, "_proc", None)
        if proc is not None and proc.poll() is None:
            try:
                proc.kill()
            except OSError:
                pass

    def _start_stderr_reader(self) -> None:
        proc = self._proc
        if proc is None or proc.stderr is None:
            return
        stderr = proc.stderr

        def drain() -> None:
            try:
                detail = stderr.read()
            except (OSError, ValueError):
                detail = ""
            self._stderr = detail
            self._stderr_ready = True

        self._stderr_reader = threading.Thread(
            target=drain,
            name="deployfix-mcp-stderr",
            daemon=True,
        )
        self._stderr_reader.start()

    def close(self) -> None:
        proc, reader = self._proc, self._stderr_reader
        self._proc, self._stderr_reader = None, None
        if proc is None:
            return
        try:
            if proc.stdin:
                proc.stdin.close()
        except OSError:
            pass
        try:
            proc.wait(timeout=_CLOSE_WAIT_S)
        except TimeoutError:
            try:
                if proc.stdin:
                    proc.stdin.close()
            except OSError:
                pass
            try:
                proc.kill()
                proc.wait(timeout=_CLOSE_WAIT_S)
            except (OSError, TimeoutError):
                pass
        if reader is not None:
            reader.join(timeout=_CLOSE_WAIT_S)
        try:
            reader_done = reader is None or not reader.is_alive()
        except Exception:  # noqa: BLE001 - a test or SDK may supply a proxy
            reader_done = False
        if proc.stderr and reader_done:
            try:
                proc.stderr.close()
            except (AttributeError, OSError, ValueError, TypeError):
                pass
        if self._stderr_ready:
            return
        if reader_done:
            if proc.stderr:
                try:
                    # The closing process cannot produce future diagnostics.
                    # Never perform an unbounded second read after stderr was
                    # drained asynchronously.
                    self._stderr = ""
                except (OSError, ValueError, TypeError):
                    pass
            self._stderr_ready = True

    def stderr_text(self) -> str:
        """Read diagnostics after a failed stdio startup without blocking."""
        if self._stderr_ready:
            return self._stderr
        proc = self._proc
        if proc is None or proc.stderr is None:
            return self._stderr
        for _ in range(20):
            if proc.poll() is not None:
                self._stderr = proc.stderr.read()
                self._stderr_ready = True
                return self._stderr
            time.sleep(0.02)
        return self._stderr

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
        try:
            return self.call_result(
                self.request("tools/call", {
                    "name": name, "arguments": arguments,
                }))
        except BaseException as exc:
            response = getattr(exc, "mcp_response", None)
            if isinstance(response, dict) and isinstance(
                    response.get("result"), dict):
                exc.mcp_result = self.call_result(response)
            raise

    def call_result(self, payload: dict[str, Any]) -> dict[str, Any]:
        """Decode one complete tools/call response, including nested text."""
        if "error" in payload:
            error = MCPError(f"tools/call 协议错误：{payload['error']}")
            error.mcp_response = payload
            raise error
        result = payload["result"]
        content = result.get("content") or []
        text = content[0].get("text", "") if content else ""
        data = result.get("structuredContent")
        ok = not result.get("isError", False)
        legacy = None
        # openJiuwen 0.1.21 forwards content[0].text but not the MCP standard
        # structuredContent field. server.go emits the same result as a final
        # text record for such clients; prefer the native field when present.
        for _ in range(4):
            try:
                candidate = json.loads(text)
            except (TypeError, ValueError):
                break
            if not (isinstance(candidate, dict) and
                    isinstance(candidate.get("ok"), bool) and
                    isinstance(candidate.get("output"), str)):
                break
            legacy = candidate
            ok = candidate["ok"]
            text = candidate["output"]
            if text[:1] not in ("{", "["):
                break
        if data is None and legacy is not None:
            data = legacy.get("data")
        return {"ok": ok, "text": text, "data": data,
                "_mcp_result": result}

    # ── standalone live probe ──────────────────────────────────────────────
