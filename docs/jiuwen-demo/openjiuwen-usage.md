# 早期 openJiuwen 使用说明

> 状态：**内容核对到 v0.56.176**（首次落地 v0.56.176）
>
> 归档说明：本文原为集成开发阶段的使用记录。安装、配置和操作流程以
> [openJiuwen 集成说明](../../integrations/jiuwen/README.md)为准；设计约束和
> 验收方法分别见[设计规范](spec.md)与[验证规范](criteria.md)。

## 1. 文档状态

本文仅用于追溯早期接入方案和测试口径。文中部分命令、环境变量默认值和实现
位置已被当前版本取代，不应作为部署或验收依据。

## 2. 历史结论

早期实现通过以下 openJiuwen 组件完成集成：

| 能力 | 使用的组件 | 当前状态 |
|---|---|---|
| Agent 装配 | `ReActAgent`、`AbilityManager` | 继续使用；多 Agent 现默认启用 |
| MCP 工具发现与调用 | `Runner`、stdio MCP | 继续使用 |
| 沙箱执行 | `SysOperationCard`、AIO 沙箱服务 | 继续使用；需要外部 AIO 服务 |
| 长期记忆 | `LongTermMemory`、Chroma | 继续使用；默认关闭 |

固定流程由 DeployFix 的工作流层实现，未使用 openJiuwen `WorkflowAgent`。
MCP 调用与进程内调用共用 DeployFix 的工具注册表、审批和审计逻辑。

## 3. 现行文档

- [openJiuwen 集成说明](../../integrations/jiuwen/README.md)：环境要求、配置和运行方法。
- [设计规范](spec.md)：架构、接口、安全和回退约束。
- [验证规范](criteria.md)：测试层级、命令和通过条件。
- [技术报告](技术报告.md)：实现、验证数据和已知限制。
