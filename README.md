# DeployFix openJiuwen 集成

DeployFix（妙手）的 openJiuwen 多 Agent 集成。接入、规划、诊断和验证由专职
Agent 分工完成，Agent 通过 MCP 调用部署排障工具，并共享审批、执行和审计链路。

## 集成内容

- 四阶段多 Agent 编排，默认启用。
- MCP stdio 工具服务与最小权限工具清单。
- 沙箱执行、长期记忆及本地降级。
- 部署检查 Skill 和只读运行事件流。
- 单元测试、集成验证和评估工具。

## 目录

| 路径 | 内容 |
|---|---|
| [`integrations/jiuwen/`](integrations/jiuwen/README.md) | openJiuwen 集成、MCP 服务、Agent、Skill 与验证工具 |
| [`docs/jiuwen-demo/`](docs/jiuwen-demo/README.md) | 设计、配置、操作、验证与评估文档 |
| [`设计边界`](docs/jiuwen-demo/设计边界.md) | 公开快照的组成与维护边界 |

## 环境要求

- Python 3.11 至 3.13；
- Go 1.22 或更高版本；
- `openjiuwen==0.1.21`；
- Docker 和外部 AIO 沙箱服务仅在对应功能中需要。

## 安装

```bash
cd integrations/jiuwen/python
python -m venv .venv
python -m pip install -e ".[test]"
```

Windows PowerShell 使用 `.\.venv\Scripts\Activate.ps1` 激活环境；Linux 和
macOS 使用 `source .venv/bin/activate`。

## 运行测试

```bash
cd integrations/jiuwen/python
python -m pytest -q tests
```

Agent 默认启用。模型配置、功能开关、MCP 服务和验证命令见
[openJiuwen 集成说明](integrations/jiuwen/README.md)。

## 公开快照

本仓库包含 openJiuwen 集成源码、文档和验证材料，面向部署排障场景。早期
Go 产品实现、已停用的 Python 参考实现及其测试不在公开树中。

因此本仓库不能独立构建 `deployfix-mcp`；MCP 服务的完整构建需要 DeployFix
产品工作区提供的工具注册表。公开仓库中的 Python 单元测试可以直接运行。

## 运行边界

- AIO 沙箱需单独部署，本仓库只负责连接已有服务。
- LLM 凭据、模型权重和演示视频不包含在仓库中。
- 源码不保证一次部署必定成功，也不代替用户审批生产环境变更。
- `T3` 危险操作在本 DEMO 中一律拒绝。

## 许可

本项目以 Apache-2.0 许可公开。

仓库地址：[SUIFeng123149/deployfix-jiuwen](https://github.com/SUIFeng123149/deployfix-jiuwen)
