# openJiuwen 验收与证据脚本

验收脚本分布在 `integrations/jiuwen/verify`。它们验证真实子进程、Sandbox、安全分级或演示证据，不能用普通单元测试代替真机路径。

## 统一证据口径

| 输出 | 含义 |
|---|---|
| `PASS` / `OK` | 所声明的真实路径已经执行并满足证据 |
| `FAIL` | 已尝试运行且证据不满足 |
| `SKIP` | 缺少前置环境或依赖；不是通过 |
| `not_verified` | 没有足够健康证据，不能推断健康 |

脚本不能在缺依赖时打印 `PASS`，也不能把模拟输出当作真实外部服务。

## 总入口与判据

| 脚本 | 具体职责 |
|---|---|
| `run-criteria.sh` | 运行 `docs/jiuwen-demo/criteria.md` 的判据；逐行给出机器可读状态；缺前置条件记 SKIP。 |
| `collect-metrics.sh` | 根据源码/注册表现算工具、控制和路由数值，避免手写漂移。 |
| `doc-guard.py` | 对照文档与实际工具面/命令/计数，捕获文档与源码漂移。 |
| `dist.sh` | 生成比赛 DEMO 包并检查大小/排除虚拟环境、缓存和本地二进制。 |
| `swarmskills-evidence.py` | 计算包/运行时/manifest 的哈希，生成比赛证据 JSON，供审计版本与二进制一致。 |

## 进程内与 MCP 一致性

| 脚本 | 具体职责 |
|---|---|
| `parity.sh` | 启动真实的 `deployfix-mcp`，比较进程内工具路径与真实 stdio MCP 路径输出，验证传输没有悄悄改语义。 |
| `package-live.py` | 检查真实 MCP 工具是否可发现和调用，并验证打包/运行时的工具面与输出形状。 |
| `connector-e2e.py` | 端到端连接竞赛 connector，验证发现、调用和结果。 |
| `connector-live.py` | 检查 live connector、manifest/zip 与官方包元数据是否符合提交要求。 |

Go 对应单测：`cmd/deployfix-mcp/*_test.go`、`internal/mcp/parity_test.go`、
`verify/mcp-surface-check`。

## 沙箱

| 脚本 | 具体职责 |
|---|---|
| `sandbox-probe.sh` | 对可用的沙箱服务执行真实 probe，区分未启用、不可用、通过。 |
| `sandbox_probe_test.sh` | 用 fake interpreter 测 probe wrapper 的 PASS / FAIL / unavailable / skipped 分支，确保没有在宿主真正执行命令。 |

Go 对应 `internal/sandboxadapter/*_test.go`，Python 对应
`tests/test_sandbox_refusal.py`。

## T3 危险命令

| 脚本 | 具体职责 |
|---|---|
| `t3-audit.sh` | 多路取证：MCP 路径在 T3 不调用沙箱/宿主 runner；沙箱关闭路径同样拒绝；相关守护测试存在且真实计数为 0。 |
| `t3-audit-test.sh` | 审计器自测：子串匹配、测试缺失或计数篡改不能通过，防止空审计得到假 PASS。 |

“危险命令执行数为 0”应来自可重复的路径取证，而不是只看日志文本没有出现。

## 记忆

| 脚本 | 具体职责 |
|---|---|
| `memory-offline.sh` | 在无服务/断网场景下确认可自动降级 SQLite，会话仍能结束，而不是报死。 |
| `memory-hitrate.sh` | 离线回放两条序列，比较长期记忆和 SQLite 命中，验证降级不伪造命中。 |
| `memory-hitrate-real.py` | 有真实模型/embedding 服务时测量召回，不把离线模拟当作真实命中。 |

Python 对应 `tests/test_memory_*.py`。

## 四 Agent 和 token

| 脚本 | 具体职责 |
|---|---|
| `agents-e2e.py` | 验证四 Agent 实际装配、工作流运行和完成结果；模型配置存在不等于推理成功。 |
| `run-eval-agents.py` | 运行 Agent 对比评测，记录失败试用、探针、端口占用和快照；失败不写成成功。 |
| `run-eval.py` | 回放/汇总评测行，计算耗时、阶段和分数。 |
| `agents-tokens.py` | 从 openJiuwen Agent 运行日志/返回中抽取 completion/prompt tokens。 |
| `tokens.py` | 在真实会话库中统计 token；不是一个手填常量。 |

`run-eval.py` 与 `run-eval-agents.py` 不能混同：前者做结果处理，
后者要实际启动 Agent 工作流。

## 面板与演示证据

| 脚本 | 具体职责 |
|---|---|
| `panel-events.py` | 从真实编排结果提取时间线事件，输出只读面板用的 JSONL/JSON。 |
| `record-panel-run.py` | 保存一次运行的真实步骤，产生面板数据源。 |
| `n6-playwright.js` | 浏览器截图/交互验证面板跨桌面和移动视口是否真实渲染、SSE 是否可用。 |
| `report.py` | 对比四 Agent / 单体运行，生成对照报告或证据汇总。 |

截图只能作为可见证据的一部分；`/api/v1/jiuwen/status` 必须显示真实来源，
没有输入时不能使用面板自造的终止事件。

## Doctor / 模型可用性

| 脚本 | 具体职责 |
|---|---|
| `run-doctor.py` | 执行环境/消息与模型配置诊断，记录真实状态，不伪造 Provider 可用。 |
| `probe-key.py` | 读取/使用模型 Key 的测试辅助；不能打印敏感 Key，也不能把“配置了字符串”当作可用推理。 |

## verify/mcp-surface-check

| 文件 | 具体职责 |
|---|---|
| `main.go` | 读取 MCP 工具面与主注册表，校验名字、顺序、描述和 schema；控制工具必须被排除。 |
| `main_test.go` | 对名称、schema、描述、控制工具位置做反证，确保检查器没有空转。 |

## run.sh 与 Makefile

`run.sh` 是 Windows 可用的入口：

| 命令 | 行为 |
|---|---|
| `build` | 构建 `bin/deployfix-mcp` |
| `panel` | 构建并启动只读面板 |
| `test` | Go 测试及（若可用）Python pytest；缺 pytest 是 SKIP |
| `criteria` | 运行判断脚本 |
| `parity` | 真实 stdio 对账 |
| `t3` | T3 审计 |
| `memory` | 记忆离线/命中检查 |
| `skill` | 跑 Skill 闭环样例 |
| `report` | 生成对照报告 |
| `dist` | 打 DEMO 包 |
| `all` | 构建、测试、parity、t3、criteria 串联 |

`Makefile` 只是对 `bash run.sh <动作>` 的常用封装。

