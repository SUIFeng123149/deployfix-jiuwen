# DeployFix x openJiuwen

妙手 DeployFix 的开源项目部署排障 DEMO。项目用 openJiuwen 组织四个专职 Agent，
通过 MCP 调用同一套部署工具，以长期记忆复用案例，并由只读面板展示执行链路。

这个仓库是**公开 DEMO 源码快照**，保留 DeployFix 运行所需的 Go 源码和 openJiuwen
接入。历史 Python 参考实现、旧产品测试、验收程序和跨语言金标不在公开快照中，
也不是运行前置；DEMO 的可复现验证统一放在 `integrations/jiuwen`。

> 结论先行：N2、N3 和 N6-a 通过；N1、N4 有实测结果但样本有限；N5 仍为
> **BLOCKED**。本仓库提供可核查的失败留痕，不把“已接入”写成“已完成”。

## 目录

| 路径 | 内容 |
|---|---|
| [`integrations/jiuwen/`](integrations/jiuwen/README.md) | openJiuwen 四 Agent、MCP Server、沙箱适配、记忆适配和事件面板 |
| [`src/`](src/) | DeployFix Go 实现与工具注册表 |
| [`docs/jiuwen-demo/`](docs/jiuwen-demo/README.md) | 设计、复现判据、技术报告、对照数据与 N6 证据 |
| [`examples/failing-compose/`](examples/failing-compose/) | 可重复演示的故障 Compose 项目 |

## N1-N6 状态

| 编号 | 能力 | 当前结论 | 可核查证据 |
|---|---|---|---|
| **N1** | 四专职 Agent 与固定顺序编排 | 单轮达标，稳定性未充分证明 | 同一批 18 个场景、同一模型：单体 15/18，四 Agent 15/18；平均 token 108,038 → 81,065（-25.0%）；平均耗时 77.0 → 208.6 秒。四 Agent 另一次为 14/18。见 [`compare.md`](docs/jiuwen-demo/compare.md) |
| **N2** | openJiuwen 经 MCP 调用 DeployFix 工具 | **通过** | stdio 真机发现 14 个业务工具；进程内与 MCP 的同一工具结果一致。见 [`criteria.md`](docs/jiuwen-demo/criteria.md) |
| **N3** | T2 命令下沉 AIO 沙箱，T3 始终拒绝 | **通过** | 真容器探针 `PASS`；容器内 `hostname` 返回容器 ID；沙箱不可用时拒绝执行；`t3_executed=0` |
| **N4** | 长期记忆写入、召回与 SQLite 降级 | 后端少量样本通过，样本量有限 | 真实后端写入 3/3、召回 2/3；离线 SQLite 降级 `PASS`。见 [`criteria.md`](docs/jiuwen-demo/criteria.md) |
| **N5** | Skill 五阶段成功闭环与第三方复现 | **BLOCKED** | 50 份运行记录：27 deploy FAIL、22 preflight FAIL、1 无结果、0 PASS；尚无第三方成功复现 |
| **N6** | 真实事件流可视化与单/多 Agent 对照 | 面板通过；事件记录不是成功部署证据 | 桌面 1440 与移动 390 检查通过；8 条真实事件中 7 条 `ok=false`。见 [`evidence/README.md`](docs/jiuwen-demo/evidence/README.md) |

完整判据、运行命令和失败样本以 [`docs/jiuwen-demo/criteria.md`](docs/jiuwen-demo/criteria.md)
及 [`docs/jiuwen-demo/技术报告.md`](docs/jiuwen-demo/技术报告.md) 为准。

## 使用的 openJiuwen 能力

- **N1**：四个 `ReActAgent`（IntakeScout、DependencyPlanner、Diagnoser、Verifier）
  与 `WorkflowAgent` 固定顺序编排；每个 Agent 只暴露自己的工具白名单。
- **N2**：上游 MCP 客户端经 stdio 连接 `deployfix-mcp`，工具调用最终仍进入
  DeployFix 唯一的 `ToolRegistry.Execute`。
- **N3**：接入 openJiuwen sandbox 能力。这里只接受已在运行且可达的 AIO 服务；
  不把“沙箱客户端已创建”当作“命令已进入沙箱”。
- **N4**：接入长期记忆能力，并以本地 SQLite 作为超时或不可用时的降级路径。
- **N5**：提供可发布的 DeployFix Skill 包。当前只证明审批和错误口径可用，
  不证明一次完整的成功部署。
- **N6**：消费真实 MCP 调用事件，经独立 SSE 端点向只读面板推送；对照报告只读
  真实评测账本，没采集的数字留空。

具体调用点见 [`openjiuwen-usage.md`](docs/jiuwen-demo/openjiuwen-usage.md)。

## 快速开始

需要 **Go 1.22+**。运行 Python Agent 还需要 **Python 3.11-3.13**；Docker 只在
Compose 场景或 N3 外部沙箱复现时需要。LLM 密钥只放环境变量，不要写进 `.env`
或提交记录。

```bash
# 编译 MCP Server 并核对工具面
cd integrations/jiuwen
go build -o bin/deployfix-mcp ./cmd/deployfix-mcp
./bin/deployfix-mcp --dump-schemas

# Go 接入层测试
go test ./... -count=1
```

Windows PowerShell 使用 `.\bin\deployfix-mcp.exe --dump-schemas`。
工具面正常时应列出 14 个业务工具。没有外部 LLM 或沙箱时，对应用例应明确
`SKIP` 或拒绝，**跳过不算通过**。

安装并测试 Python 接入：

```bash
cd integrations/jiuwen/python
python -m venv .venv-ojw
# Linux / macOS: source .venv-ojw/bin/activate
# Windows PowerShell: .venv-ojw\Scripts\Activate.ps1
pip install -e ".[test]"
python -m pytest -q
```

启动面板：

```bash
cd integrations/jiuwen
go run ./cmd/deployfix-panel \
  --events ../../docs/jiuwen-demo/evidence/mcp-events-final.jsonl
```

服务就绪后打开终端打印的本地 URL。该示例展示的是已保存的失败链证据，
不是一次正在运行的成功部署。

## 复现判据

```bash
cd integrations/jiuwen
bash run.sh help
bash run.sh criteria
```

`criteria` 会逐项报告 `PASS`、`FAIL` 或 `SKIP`。完整前置条件和已有实测记录见
[`criteria.md`](docs/jiuwen-demo/criteria.md)。N5 的完整成功复现仍需要第三方环境；
没有 `SKILL_RESULT=PASS` 时不得把 N5 记成通过。

## 证据与限制

- N1 为单轮模型对照；不能据此宣称多轮稳定性或普遍成功率。
- N4 只有少量真实后端样本，召回差异仍需要扩大样本验证。
- N5 当前 0 次成功闭环，Agentic Hub、第三方复现和完整五阶段成功证据均缺失。
- N6 的事件是真实调用记录，但其中多数是失败事件，只证明链路和失败可观察性。
- 本快照不包含历史 Python 参考实现、旧产品测试、真机验收程序和跨语言金标数据。
- 不包含 LLM 密钥、一次性凭据、外部沙箱服务、模型权重或演示视频。

## 许可与安全

本项目以 [Apache-2.0](LICENSE) 许可公开。源码不承诺一次部署必成功，也不代替用户
审批生产环境变更。`T3` 危险操作在本 DEMO 中一律拒绝。

公开仓库：[SUIFeng123149/deployfix-jiuwen](https://github.com/SUIFeng123149/deployfix-jiuwen)
