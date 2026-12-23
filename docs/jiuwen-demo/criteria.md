# openJiuwen 集成验证规范

> 状态：**内容核对到 v0.56.176**（首次落地 v0.56.176）
>
> 本文定义测试层级、执行命令、通过条件和实测记录。缺少凭据或外部服务时
> 报告 `SKIP`，`SKIP` 不计为通过。

## 1. 测试层级

| 层级 | 目标 | 依赖 |
|---|---|---|
| 静态检查 | 编译、语法、文档链接和开关口径 | Go、Python |
| 单元测试 | 编排、装配、MCP、沙箱分流、记忆降级和事件 | Go、Python、pytest |
| 组件联调 | Agent 装配、真实 MCP 调用、沙箱往返和记忆召回 | openJiuwen、模型凭据、可选 AIO |
| 对照评估 | 比较单/多 Agent 的成功率、耗时和 token | 模型凭据、评测场景 |

## 2. 基础检查

### 2.1 Go 单元测试与构建

```bash
cd integrations/jiuwen
go test ./internal/export ./internal/mcp ./internal/panel ./internal/sandboxadapter
go build ./cmd/deployfix-mcp
```

通过条件：所有包测试通过，MCP 二进制构建成功。

如 DeployFix 产品代码存在既有编译错误，应记录失败模块和错误，不得以跳过
检查代替失败记录。

### 2.2 Python 测试

```bash
cd integrations/jiuwen/python
python -m pytest -q
```

通过条件：`0 failed`。跳过项须说明依赖原因。

专项检查：

```bash
python -m pytest -q tests/test_assembly.py
python -m pytest -q tests/test_memory_backend.py
python -m pytest -q tests/test_no_jiuwen.py
```

### 2.3 文档检查

```bash
python integrations/jiuwen/verify/doc-guard.py
git diff --check
```

通过条件：`doc_guard_errors=0`，且无空白字符错误。

## 3. Agent 装配

前置条件：

- 已安装 `openjiuwen==0.1.21`；
- 模型地址、模型名和凭据可用；
- 已构建 `integrations/jiuwen/bin/deployfix-mcp`。

执行：

```bash
python integrations/jiuwen/verify/agents-e2e.py \
  --project examples/failing-compose
```

通过条件：

```text
agent_tools=OK   四个 Agent 的工具数与白名单一致
agent_run=OK     四个 Agent 完成一次运行
agents_e2e=PASS
```

`agents_e2e=SKIP` 表示缺少模型凭据，不计为通过。

## 4. MCP 互操作

构建并检查工具数量：

```bash
cd integrations/jiuwen
go build -o bin/deployfix-mcp ./cmd/deployfix-mcp
./bin/deployfix-mcp --list-names
```

通过条件：输出 14 个业务工具，名称与 DeployFix 注册表一致。

检查进程内与 MCP 调用一致性：

```bash
bash verify/parity.sh
```

通过条件：`parity=OK`，响应内容、结构化数据和错误标志一致。

## 5. 沙箱

前置条件：

- `DEPLOYFIX_JIUWEN_SANDBOX=1`；
- `openjiuwen==0.1.21`；
- AIO 服务可访问。

执行：

```bash
bash integrations/jiuwen/verify/sandbox-probe.sh
```

通过条件：`sandbox_probe=PASS`。

检查不可用路径：

```bash
cd integrations/jiuwen
go test ./internal/sandboxadapter -run TestUnavailableSandboxRefuses
```

通过条件：返回 `ErrSandboxUnavailable`，不退回宿主机执行。

检查 T3：

```bash
bash integrations/jiuwen/verify/t3-audit.sh
```

通过条件：`t3_executed=0`。

## 6. 长期记忆

离线降级：

```bash
bash integrations/jiuwen/verify/memory-offline.sh
```

通过条件：退出码为 0，记忆模式回退为 `sqlite`。

离线命中率：

```bash
bash integrations/jiuwen/verify/memory-hitrate.sh
```

输出包含 SQLite 和记忆层命中率。该检查使用固定夹具，只验证记忆层是否增加
召回，不验证模型推理质量。

真实后端：

```bash
export DEPLOYFIX_JIUWEN_MEMORY=1
export DEPLOYFIX_API_KEY="<key>"
export DEPLOYFIX_JIUWEN_EMBED_BASE="<complete-embeddings-endpoint>"
export DEPLOYFIX_JIUWEN_EMBED_MODEL="<embedding-model>"
python integrations/jiuwen/verify/memory-hitrate-real.py
```

embedding 配置不完整时报告 `SKIP` 或明确错误，不使用隐式服务商默认值。

## 7. Skill 闭环

```bash
bash integrations/jiuwen/skills/deployfix-check/scripts/run.sh \
  --project examples/failing-compose
```

输出状态含义：

| 输出 | 含义 |
|---|---|
| `SKILL_RESULT=PASS` | 五阶段闭环执行完成 |
| `project_verdict=healthy` | 验证探针确认项目健康 |
| `project_verdict=unhealthy` | 存在明确的未通过项 |
| `project_verdict=not_run` | 探针因前置条件未执行 |

`SKILL_RESULT=PASS` 不代表目标项目健康。

## 8. 事件接口

```bash
cd integrations/jiuwen
go test ./internal/panel
```

通过条件：

- 固定输入产生稳定的交接序列；
- 每个事件包含交接原因；
- `GET /api/v1/jiuwen/events` 返回 SSE；
- PUT、POST、DELETE 和 PATCH 返回 405。

## 9. 对照评估

运行单 Agent 评估：

```bash
bash integrations/jiuwen/verify/run-eval.py \
  --out .ojw-eval-home/monolith.json
python integrations/jiuwen/verify/tokens.py \
  --workdir .ojw-eval-home/eval-work \
  --out .ojw-eval-home/monolith-tokens.json
```

运行多 Agent 评估：

```bash
python integrations/jiuwen/verify/run-eval-agents.py \
  --out .ojw-eval-home/agents.json
python integrations/jiuwen/verify/agents-tokens.py \
  --log logs/logs/llm.log
```

生成报告：

```bash
python integrations/jiuwen/verify/report.py \
  --single .ojw-eval-home/monolith.json \
  --single-tokens .ojw-eval-home/monolith-tokens.json \
  --multi .ojw-eval-home/agents.json \
  --multi-tokens .ojw-eval-home/agents-tokens.json \
  --out docs/jiuwen-demo/compare.md
```

通过条件：

- 多 Agent 成功率不低于单 Agent；
- 多 Agent 平均 token 不高于单 Agent 的 80%；
- 报告保留样本数、平均耗时和 token 数值；
- 未执行或未采集的数据不得填写为 0。

## 10. 测试记录

### 10.1 2026-12-23 检查

| 检查 | 结果 | 说明 |
|---|---|---|
| Python 装配、记忆和降级测试 | **通过** | Python 3.11.9、openJiuwen 0.1.21；`80 passed` |
| Go `internal/export` | **通过** | 开关默认值和显式关闭值通过 |
| 当前 Jiuwen Go 测试与新构建 | **通过** | `go test ./cmd/... ./internal/... -count=1` 通过；MCP 重新构建成功 |
| openJiuwen 导入和装配依赖 | **通过** | `jiuwen_available=True`，四张工具白名单已加载 |
| MCP 实时互操作与审批 | **通过** | 14/14 工具发现；只读调用通过；默认写拒绝；仅精确动作的签名审批可落盘，重放和篡改被拒绝 |
| 四个 Agent 真模型运行 | **通过** | IntakeScout、DependencyPlanner、Diagnoser、Verifier 分别实际调用白名单内工具，调用面为 5/4/6/4 |
| 发布 ZIP 干净环境测试 | **通过** | 独立 Skill、插件内嵌 Skill 和连接器 ZIP 均在临时目录完成真实 MCP 调用 |
| Compose 端到端部署 | **通过** | 缺失 `COPY` 输入可复现；审批修复后构建成功、启动成功、容器状态检查通过 |

### 10.2 历史组件结果

| 项目 | 结果 | 测试条件 |
|---|---|---|
| Agent 工具白名单 | 5/5、4/4、6/6、4/4 | openJiuwen 0.1.21 |
| MCP 工具发现 | 14/14 | stdio 真实调用 |
| 沙箱往返 | 历史记录为 `sandbox_probe=PASS` | AIO 1.0.0.121；本轮仅通过适配单元测试，未重跑真实 AIO 往返 |
| 记忆写入 | 历史记录为 3/3 | 真实 embedding 服务；本轮未重新运行 |
| 记忆召回 | 历史记录为 2/3 | 小样本，第三题为对照问题；本轮未重新运行 |
| Skill 闭环 | **通过** | 本轮已由干净 ZIP 预检和 Compose 端到端部署重新覆盖 |

## 11. 对照结果

最近一次完整评估使用 18 个固定场景，两档各运行一轮。评估固定采用实验选定的
模型配置。该模型仅用于设计可重复实验，不是产品默认模型。

| 档位 | 成功率 | 平均耗时 | 平均 token | 样本数 |
|---|---|---|---|---|
| 单体 Agent | 83.3%（15/18） | 77.0 s | 108,038 | 18 |
| 多 Agent | 83.3%（15/18） | 208.6 s | 81,065（-25.0%） | 18 |

两档均未通过的场景为 `script-missing-dir`、`script-missing-env` 和
`script-syntax-error`。多 Agent 两次运行通过数为 14/18 和 15/18，样本量
不足以证明长期稳定性。

完整结果见[评估结果](compare.md)。

## 12. 验收判定

- 自动化测试不得存在失败项；
- 缺少前置条件的联调只能记为 `SKIP`；
- 对照评估必须给出原始计数、耗时和 token；
- 外部服务或产品缺陷导致的结果须在技术报告中说明；
- 单轮评估不得作为稳定性结论。
