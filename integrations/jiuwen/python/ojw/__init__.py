"""妙手 × openJiuwen：四个专职 Agent、编排与适配层（新增代码）。

## 为什么这里要有一个「openJiuwen 在不在」的探测

四个降级开关默认全关，但**装没装**是环境事实、不是配置。把探测写在这里，
让所有消费者问同一个函数，而不是各自 try/except —— 各自 try 会出现
「一个模块以为装了、另一个以为没装」这种最难查的分裂。
"""
from __future__ import annotations

__version__ = "0.1.0"


def jiuwen_available() -> bool:
    """openJiuwen 是否可用（可导入且版本满足 >=3.11,<3.14 由它自己的元数据保证）。

    实现刻意**只判导入**：装坏了（缺依赖、ABI 不符）也当不可用 ——
    那正是降级档要接住的情形，不该在探测阶段抛栈。
    """
    try:
        import openjiuwen  # noqa: F401
    except BaseException:  # noqa: BLE001 - 探测不许抛（含 SystemExit/ImportError）
        return False
    return True
