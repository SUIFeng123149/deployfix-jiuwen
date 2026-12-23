"""妙手 × openJiuwen：四个专职 Agent、编排与适配层（新增代码）。

## 为什么这里要有一个「openJiuwen 在不在」的探测

多 Agent 默认启用，MCP 写入、沙箱和记忆分别受独立开关控制。openJiuwen
是否安装是环境事实，不是配置；所有调用方共享同一个可用性探测。
"""
from __future__ import annotations

__version__ = "0.1.0"


def jiuwen_available() -> bool:
    """openJiuwen 是否可用（可导入且版本满足 >=3.11,<3.14 由它自己的元数据保证）。

    实现只检查导入：缺依赖或 ABI 不兼容时返回 ``False``，由装配层返回
    明确的不可用原因。
    """
    try:
        import openjiuwen  # noqa: F401
    except BaseException:  # noqa: BLE001 - 探测不许抛（含 SystemExit/ImportError）
        return False
    return True
