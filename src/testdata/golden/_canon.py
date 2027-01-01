from __future__ import annotations

import json
import math


def _num(value: object, literal: str | None = None) -> str:
    if isinstance(value, bool):                     # bool 是 int 子类，必须先判
        return "true" if value else "false"
    if isinstance(value, int):
        return str(value)
    if isinstance(value, float):
        if math.isnan(value):
            return "nan"
        if math.isinf(value):
            return "inf" if value > 0 else "-inf"
        text = format(value, ".17g")
        return text
    raise TypeError(f"不是数字：{value!r}")


def canon(value: object) -> str:
    if value is None:
        return "null"
    if isinstance(value, bool):
        return "true" if value else "false"
    if isinstance(value, (int, float)):
        return _num(value)
    if isinstance(value, str):
        return json.dumps(value, ensure_ascii=False)
    if isinstance(value, (list, tuple)):
        return "[" + ",".join(canon(v) for v in value) + "]"
    if isinstance(value, dict):
        items = sorted(value.items(), key=lambda kv: str(kv[0]))
        return "{" + ",".join(
            f"{json.dumps(str(k), ensure_ascii=False)}:{canon(v)}" for k, v in items) + "}"
    raise TypeError(f"不能规范化的类型：{type(value).__name__}")
