"""协议层回归（`docs/dev/client-roadmap.md` §2.3 冻结规格的机器可验证部分）。

覆盖：帧往返（含中文/emoji）、错误码常量、单行不变量、版本协商、通知形状、
read/write 的 EOF/空行/非法 JSON/超长行/二进制流。
"""

from __future__ import annotations

import io

import pytest

from deployfix.protocol import (
    JSONRPC,
    MAX_LINE_BYTES,
    PROTOCOL_VERSION,
    ErrorCode,
    UnsupportedProtocol,
    approval_request,
    check_protocol,
    dumps,
    env_report,
    event,
    fail,
    loads,
    ok,
    read_message,
    write_message,
)

# ── 帧编解码 ────────────────────────────────────────────────────────────

def test_dumps_is_single_line_ndjson() -> None:
    text = dumps(ok(1, {"note": "中文 与 emoji 🔧🚀 与制表符\t"}))
    assert text.endswith("\n")
    assert text.count("\n") == 1
    assert "中文" in text and "🔧" in text          # ensure_ascii=False：原样输出
    assert "\\u4e2d" not in text


def test_roundtrip_chinese_and_emoji() -> None:
    message = event("s1", 3, "log", {"line": "启动成功 ✅ 端口 8988", "nested": {"键": ["值", "🍜"]}})
    assert loads(dumps(message)) == message
    assert loads(dumps(message).encode("utf-8")) == message      # 字节输入同样可解


def test_dumps_rejects_non_object() -> None:
    with pytest.raises(ValueError):
        dumps([1, 2, 3])                                        # type: ignore[arg-type]


def test_loads_rejects_bad_json_and_non_object() -> None:
    with pytest.raises(ValueError):
        loads("{不是 JSON")
    with pytest.raises(ValueError):
        loads('"just a string"')
    with pytest.raises(ValueError):
        loads("123")


def test_raw_newline_in_payload_stays_single_line() -> None:
    text = dumps(ok(1, {"tool_output": "第一行\n第二行"}))
    assert text.count("\n") == 1                      # 内嵌换行必须被 JSON 转义
    assert loads(text)["result"]["tool_output"] == "第一行\n第二行"


# ── 错误码与错误响应形状 ────────────────────────────────────────────────

def test_error_code_values_frozen() -> None:
    assert (ErrorCode.PARSE, ErrorCode.INVALID_REQUEST, ErrorCode.METHOD_NOT_FOUND,
            ErrorCode.INVALID_PARAMS, ErrorCode.INTERNAL) == (-32700, -32600, -32601, -32602, -32603)
    assert (ErrorCode.AUTH, ErrorCode.NOT_FOUND, ErrorCode.STATE,
            ErrorCode.UNSUPPORTED_PROTOCOL) == (-32000, -32001, -32002, -32003)


def test_fail_shape_and_kind() -> None:
    msg = fail(7, ErrorCode.METHOD_NOT_FOUND, "method not found", method="x")
    assert msg["jsonrpc"] == JSONRPC and msg["id"] == 7
    assert msg["error"]["code"] == -32601 and msg["error"]["message"] == "method not found"
    assert msg["error"]["data"]["method"] == "x"
    assert msg["error"]["data"]["kind"] == "protocol"          # 标准码按区段归类
    assert fail(1, ErrorCode.NOT_FOUND, "x")["error"]["data"]["kind"] == "not_found"
    assert fail(1, ErrorCode.AUTH, "x")["error"]["data"]["kind"] == "auth"
    assert fail(1, ErrorCode.STATE, "x")["error"]["data"]["kind"] == "state"
    assert fail(None, ErrorCode.PARSE, "x")["error"]["data"]["kind"] == "protocol"
    assert fail(1, -32999, "x")["error"]["data"]["kind"] == "internal"   # 未知码归类


def test_ok_shape() -> None:
    msg = ok("id-1", {"pong": True})
    assert msg == {"jsonrpc": JSONRPC, "id": "id-1", "result": {"pong": True}}


# ── 通知形状 ────────────────────────────────────────────────────────────

def test_event_notification_shape() -> None:
    msg = event("s1", 7, "tool_call", {"tool": "shell"})
    assert msg == {"jsonrpc": JSONRPC, "method": "event",
                   "params": {"session_id": "s1", "seq": 7, "type": "tool_call",
                              "payload": {"tool": "shell"}}}
    assert "id" not in msg                       # 通知无 id


def test_approval_request_notification_shape() -> None:
    msg = approval_request("s1", "a1", tier=1, kind="command", detail="docker ps",
                           danger=None)
    assert msg["method"] == "approval.request"
    assert msg["params"]["request_id"] == "a1"
    assert msg["params"]["tier"] == 1 and msg["params"]["kind"] == "command"
    assert "danger" not in msg["params"]          # None 字段被丢掉（形状干净）
    assert "id" not in msg


def test_env_report_shape() -> None:
    report = env_report({"name": "agent", "version": "0.12.0", "pid": 1}, {"forms": {}})
    assert report["protocol"] == PROTOCOL_VERSION
    assert report["agent"]["name"] == "agent"
    assert report["capabilities"] == {"forms": {}}
    assert env_report({}, None)["capabilities"] == {}       # type: ignore[arg-type]


# ── 版本协商 ────────────────────────────────────────────────────────────

def test_check_protocol_accepts_supported_versions() -> None:
    for value in (1, PROTOCOL_VERSION):
        assert check_protocol(value) is None


@pytest.mark.parametrize("value", [2, 99, 0, -1, "1", None, True, 1.0, {"protocol": 1}])
def test_check_protocol_rejects_incompatible(value: object) -> None:
    with pytest.raises(UnsupportedProtocol) as exc:
        check_protocol(value)
    assert exc.value.code == ErrorCode.UNSUPPORTED_PROTOCOL
    assert exc.value.supported == PROTOCOL_VERSION
    assert str(exc.value)                                  # 有可读信息（客户端可直接展示）


# ── 流式读 / 写 ─────────────────────────────────────────────────────────

def test_read_message_skips_blank_lines_and_stops_at_eof() -> None:
    stream = io.StringIO("\n   \n" + dumps(ok(1, {"a": 1})) + "\n" + dumps(ok(2, {"b": 2})))
    first = read_message(stream)
    second = read_message(stream)
    assert first is not None and first["id"] == 1
    assert second is not None and second["id"] == 2
    assert read_message(stream) is None            # EOF → None（不是异常）


def test_read_message_raises_on_bad_json() -> None:
    with pytest.raises(ValueError):
        read_message(io.StringIO("{坏帧\n"))


def test_read_message_rejects_oversized_line() -> None:
    huge = '{"x":"' + "a" * (MAX_LINE_BYTES + 10) + '"}\n'
    with pytest.raises(ValueError):
        read_message(io.StringIO(huge))


def test_read_message_rejects_frame_without_trailing_newline() -> None:
    # 半帧（对端写到一半就断了）必须报错，不能静默当成完整请求
    with pytest.raises(ValueError):
        read_message(io.StringIO(dumps(ok(1, {"a": 1})).rstrip("\n")))


def test_read_message_handles_binary_stream_utf8() -> None:
    class _Pipe:
        def __init__(self, data: bytes) -> None:
            self.buffer = io.BytesIO(data)

    msg = event("s1", 1, "log", {"line": "中文 ✅"})
    assert read_message(_Pipe((dumps(msg) + "\n").encode("utf-8"))) == msg
    assert read_message(_Pipe(b"")) is None


def test_write_message_writes_utf8_bytes_and_flushes() -> None:
    class _Pipe:
        def __init__(self) -> None:
            self.buffer = io.BytesIO()

    pipe = _Pipe()
    write_message(pipe, ok(1, {"note": "中文 🔧"}))
    raw = pipe.buffer.getvalue()
    assert raw.endswith(b"\n") and raw.count(b"\n") == 1
    assert b"\xe4\xb8\xad\xe6\x96\x87" in raw       # 真正的 UTF-8 字节，不是转义
    assert loads(raw)["result"]["note"] == "中文 🔧"


def test_write_message_with_text_stream() -> None:
    out = io.StringIO()
    write_message(out, ok(1, {"n": 1}))
    assert out.getvalue().endswith("\n")
    assert loads(out.getvalue())["result"] == {"n": 1}
