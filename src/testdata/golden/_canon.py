"""跨语言金标的**规范化**（Python 侧）：把任意 JSON 值折成一个可逐字节比较的字符串。

为什么需要它：Python 与 Go 的 JSON 实现有几处"合法但不同"的自由度 ——
键序（Python dict 保序 / Go map 无序）、数字字面量（`1e3` vs `1000.0`）、
特殊浮点（`NaN`/`Infinity` 在 Python 里默认可解析，Go 不行）、
转义风格（Go 默认把 `<` `>` `&` 转成 `\\u003c`）。契约关心的不是这些字节，
而是**值**；所以两侧各写一个**同一套规则**的规范化器，比字符串。

规则：
- 对象：键按 Unicode 码点排序，`"k":<canon>`，`,` 分隔，无空格；
- 数组：`[<canon>,...]`；
- 字符串：`json.dumps(s, ensure_ascii=False)`（不转义非 ASCII）；
- 数字：**整数字面量**（无 `.`/`e`）→ `str(int)`；其余 → 17 位有效数字（两侧同口径），
  特殊值 → `nan` / `inf` / `-inf`；
- true/false/null → 字面量。
"""
from __future__ import annotations

import json
import math


def _num(value: object, literal: str | None = None) -> str:
    """数字 → 规范化文本。`literal` 供 Go 侧对齐时使用（Python 侧不传）。"""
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
