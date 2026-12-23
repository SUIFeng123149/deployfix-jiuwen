# openJiuwen 集成文档

> 状态：**内容核对到 v0.56.176**
>
> 本目录提供 DeployFix openJiuwen 集成的设计、运行、验证和实施报告。

## 1. 文档范围

| 文档 | 内容 | 适用场景 |
|---|---|---|
| [集成说明](../../integrations/jiuwen/README.md) | 组件、安装、配置、操作和安全边界 | 部署与维护 |
| [设计规范](spec.md) | 架构、组件职责、接口和行为约束 | 设计与开发 |
| [技术报告](技术报告.md) | 实现原理、验证结果、限制和后续工作 | 评审与技术审查 |
| [验证规范](criteria.md) | 测试层级、执行命令、通过条件和实测记录 | 测试与验收 |
| [评估结果](compare.md) | 单 Agent 与多 Agent 对照数据 | 性能评估 |

## 2. 默认行为

- 多 Agent 默认启用；设置 `DEPLOYFIX_JIUWEN_AGENTS=0` 可显式关闭；
- openJiuwen 不可用或模型配置缺失时，装配返回 `None`，原因由
  `ojw.agents.unavailable_reason()` 返回；
- 模型地址和模型名来自 DeployFix `config.toml` 中优先级最高的非 Ollama
  provider；
- MCP 写操作、沙箱和长期记忆由独立开关控制，默认关闭。

完整配置见[集成说明](../../integrations/jiuwen/README.md)。

## 3. 验收原则

- 测试以运行行为为准，不以文件数量、导入数量或对象存在性代替运行结果；
- 缺少凭据或外部服务时报告 `SKIP`，不得记为通过；
- 对照数据保留样本数、耗时和 token 使用量，不只报告百分比；
- 外部服务限制、单轮样本和已知缺陷在技术报告中明确记录。

当前接口和操作方式以[集成说明](../../integrations/jiuwen/README.md)为准。
