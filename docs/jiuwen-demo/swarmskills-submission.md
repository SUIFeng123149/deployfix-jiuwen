# DeployFix x openJiuwen 比赛资产提炼与提交方案

> 状态：**内容核对到 v0.56.176**（官方格式核对于 2026-12-23）
>
> 依据：SwarmSkills 上传指南，以及项目中已经落地的 Skill、MCP 工具面和四个专职
> Agent。比赛平台的要求可能继续变化，提交前应再次核对官网。
>
> 平台：[Agentic Hub 上传指南](https://swarmskills.openjiuwen.com/publish-guide)

## 1. 结论

本项目不应把整个仓库、四个 Agent 或十四个工具同时塞进一个包。应提交两项可以相互
独立安装、验证的资产，并保留背后的连接器与编排作为完整演示：

| 赛项资产 | 包名与定位 | 用户得到什么 | 提交形式 |
|---|---|---|---|
| Agent 插件 | `deployfix-guard`：部署验证与安全排障能力包 | 一个入口，加载预检、部署验证、证据驱动排障和相关参考资料 | 含 `manifest.json` 的 ZIP |
| Skill | `deployfix-check`：部署健康闭环 | 按“检查环境 -> 确认部署 -> 验证 -> 诊断 -> 回归”的流程完成一次部署闭环，并给出三态结论 | 含 `SKILL.md` 的独立目录 |
| 连接器 | `deployfix-mcp`：标准 stdio MCP | 向 openJiuwen 提供 14 个诊断、执行和验证工具；Windows x64 运行时随包分发 | 根含 `manifest.json` 的 ZIP |

整体能力架构是：

```text
Agent 插件（deployfix-guard）
├── Skill: deployfix-check                  独立赛项资产，也是插件的核心流程
├── references/
│   ├── safety.md                           审批、写操作和回滚边界
│   ├── evidence.md                         三态结论和证据规则
│   └── troubleshooting.md                  常见故障的诊断路径
└── scripts/
    └── preflight.py                        工具面与依赖的可执行预检

连接器与项目编排
├── deployfix-mcp                           独立 MCP 连接器，Windows x64 运行时已内置
├── IntakeScout / DependencyPlanner /
│   Diagnoser / Verifier                    四专职 Agent 编排
├── 沙箱与长期记忆                          可选能力，不可用时不阻塞只读流程
└── 审批、审计、快照与回滚                  不可绕过的安全边界
```

这不是两个重复产物。`deployfix-check` 是任务方法论和执行流程；`deployfix-guard`
是把该流程、规则说明和安全能力装进一个可分发插件。插件可以引用内置 Skill，而 Skill
也能单独提交。比赛平台同时接受这两类资产时，应分别提交、分别维护版本。

## 2. 官方包格式

### 2.1 已落地的 Skill

按官方上传指南，网页发布 Skill 时应选择目录，而不是 ZIP。目录名应与 frontmatter 的
`name` 一致；包名小写字母开头，只允许小写字母、数字和连字符，最长 64 个字符。

```text
deployfix-check/
├── SKILL.md
├── references/
│   ├── evidence-rules.md
│   └── troubleshooting.md
└── scripts/
    └── preflight.py
```

`SKILL.md` 顶部应是可直接解析的 YAML frontmatter：

```yaml
---
name: deployfix-check
description: >
  当项目需要首次部署、部署卡住、服务不可用或需要回归检查时使用。
  执行环境检查、部署确认、真实健康验证和证据驱动排障，并分别报告
  流程完成状态与项目健康状态。
---
```

比赛资产位于 `competition/swarmskills/deployfix-check/`。其 `SKILL.md` 已改用官方
frontmatter，正文是模型可直接执行的工作流，安全、证据和故障路径拆入 `references/`。
仓库原有的 `skill.yaml` 只保留为项目自定义清单，不作为官方 Skill 上传。

### 2.2 已落地的 Agent 插件

按官方上传指南，插件应上传 ZIP，包根目录必须有 `manifest.json`。`package_type`
必须与实际选择的类型一致：网页“插件”对应 `plugin`，而“连接器”对应 `mcp`。现有
`deployfix-mcp` 不应误报成普通插件。

可采用的目录形状：

```text
deployfix-guard/
├── manifest.json
├── README.md
├── skills/
│   └── deployfix-check/
│       ├── SKILL.md
│       ├── references/
│       └── scripts/
└── assets/
    ├── avatar.png
    └── preview.png
```

官网现有的“vLLM 昇腾部署”插件验证了这种组合方式：`manifest.json` 的
`skills[].dir` 指向 `./skills/<name>`。`manifest.json` 中可以设置的 `mode` 以官方
当前 schema 模板为准；在没有进一步核对官方定义前，不应自行猜测 `mode: all` 的运行时
语义。

实际成品位于 `competition/swarmskills/deployfix-guard/`。构建脚本会从唯一 Skill
源同步到插件的 `skills/`，避免两处正文漂移，并生成发布 ZIP 和校验记录。以下是实际
清单的主要字段，完整内容以源文件为准：

```json
{
  "version": "1.1.0",
  "package_type": "plugin",
  "id": "deployfix-guard",
  "name": "deployfix-guard",
  "description": "开源项目部署验证与证据驱动排障，安全写入由审批边界控制",
  "display_name": {
    "en": "DeployFix Guard",
    "zh": "DeployFix 部署守护"
  },
  "display_description": {
    "en": "Verify Open Source project deployments, diagnose failures with evidence, and keep write actions behind explicit approval controls.",
    "zh": "面向开源项目部署的验证与排障技能包：先取证据，再判断健康，写操作受审批、审计和回滚边界约束。"
  },
  "category": "Engineering",
  "source": "local",
  "avatar": "",
  "default_init_input": {
    "en": "Check this repository and deploy it safely; verify the result instead of guessing.",
    "zh": "检查这个仓库并安全部署，用真实探针确认结果，不要把没执行过当成成功。"
  },
  "tags": [
    {"en": "Deployment", "zh": "部署"},
    {"en": "Troubleshooting", "zh": "排障"},
    {"en": "Verification", "zh": "验证"}
  ],
  "quick_inputs": [
    {
      "en": "My Docker Compose project failed to start. Find the root cause with evidence.",
      "zh": "我的 Docker Compose 项目启动失败，请用日志和探针找出根因。"
    },
    {
      "en": "Deploy this project and tell me whether the service is really healthy.",
      "zh": "部署这个项目，并告诉我服务是否真的健康。"
    },
    {
      "en": "Check the deployment environment before changing anything.",
      "zh": "先检查部署环境，不要直接修改项目。"
    }
  ],
  "skills": [
    {
      "dir": "./skills/deployfix-check"
    }
  ]
}
```

当前仓库没有找到可用的 `agentichub` CLI，因此本地校验由
`competition/swarmskills/deployfix-guard/scripts/validate.py` 完成。它检查官方结构
约束、引用资源、14 工具面、启动器、素材、ZIP 根目录和 SHA-256，但不能代替官网
审核。包内版本与上传填写的 `plugin_version` 必须一致，使用 `1.1.0` 形式，不加 `v`。

## 3. `deployfix-check` 应保留的能力

现有实现已经具备比赛展示最需要的几个特征，应继续围绕这些能力收敛，而不是再做一套
通用“部署助手”：

| 现有依据 | 对外价值 |
|---|---|
| `ToolRegistry.Execute` 的统一执行入口 | MCP 和进程内调用不会分裂成两套业务实现 |
| 四个 Agent 的白名单分别为 5、4、6、4 个工具 | 能用最小权限讲清楚职责隔离，不只是换 Agent 名称 |
| 默认只读、写操作显式开关、T3 始终拒绝 | 能展示真实部署工具应有的副作用边界 |
| 一次性部署凭据与正常审批链路 | Skill 不能绕过 T3 或沙箱失败后的拒绝策略 |
| `verify_probe` 的通过、未通过、未执行三态 | 避免把“没验过”冒充健康，也不会把环境阻塞误判成项目故障 |
| 回归清单落到 `.deployfix/check-regression.json` | 一次排障结果能留下复核证据 |
| 18 个场景的单/多 Agent 对照 | 成功率同为 83.3%，平均 token 下降 25.0%，可做量化加分 |

建议把五个轻量 Skill 调用描述为**完整实现中的审批分支**，而非简单串联十个工具：

```text
环境与工具面 → 部署意图确认 → 用户审批 → 部署执行
                                      ↓
                              真实健康探针
                                ↙        ↘
                          证据收集      验证通过
                              ↓             ↓
                          根因与修复      回归清单
                              └──────┬──────┘
                                     ↓
                      流程状态 + 项目健康状态（分开报告）
```

## 4. Skill 的推荐正文结构

官方文档要求 `SKILL.md` 是模型运行时读取的入口，不应只放给人看的安装说明。建议按
下列结构改写现有说明，细节文档放到 `references/`，避免主文件堆满仓库内部术语：

```markdown
---
name: deployfix-check
description: 面向开源项目部署的检查、验证与证据驱动排障闭环。
---

# 部署健康闭环

## 何时使用
- 首次部署或部署卡住。
- 容器、进程或服务已启动，但健康状态不确定。
- 需要复核此前修复是否真的解决问题。

## 执行顺序
1. 识别项目形态、入口和依赖；不把未识别当成健康。
2. 在修改任何文件或执行部署前，展示准备执行的精确操作并取得用户确认。
3. 通过 MCP 调用 DeployFix 工具；不复制工具的业务实现。
4. 用真实探针和可定位证据判断，分别输出 `SKILL_RESULT` 与 `project_verdict`。
5. 失败时收集日志、端口与服务事件，给出根因和可逆的修复建议。
6. 最后生成回归清单，记录执行了什么、证据在哪、还有哪些约束没有覆盖。

## 判断规则
- `project_verdict=healthy` 只能来自实际执行的验证探针。
- 探针没有执行时是 `not_run`，不能记为失败或成功。
- `SKILL_RESULT` 只说明流程是否完成，不说明服务是否健康。
- MCP 不可用、工具缺失、权限拒绝、验证失败必须分别报出。

## 安全边界
- 默认只读；写文件、执行命令和启用沙箱都需要显式授权。
- T3 危险操作永不自动执行。
- 沙箱不可用时拒绝执行，不退回宿主机。
- 不打印、提交或猜测密钥；不把一次审批权限扩大到另一条命令。

## 完整说明
- 证据规则：`references/evidence-rules.md`
- 常见故障路径：`references/troubleshooting.md`
```

正文要保持“何时用、按什么顺序、什么算成功、失败怎么办”四件事齐全。平台卡片中的
描述和实际流程必须一致；不要把项目尚不能证明的“自动修复一切部署问题”写成能力。

## 5. 提交边界与命名建议

建议采用以下对外名称，避免市场与仓库概念混在一起：

| 项目内部名 | 对外角色 | 是否作为本次两项产出 |
|---|---|---|
| `deployfix-check` | 可独立执行部署健康闭环的 Skill | 是，独立 Skill |
| `deployfix-guard`（候选） | 加载上述 Skill 与安全说明的 Agent 插件 | 是，Agent 插件 |
| `deployfix-mcp` | 提供十四种部署与诊断工具的 MCP 连接器 | 是，独立连接器 |
| `IntakeScout` 等四 Agent | 演示和项目的编排层 | 否，插件不应把它们伪装成四个独立 Skill |
| 长期记忆、AIO 沙箱、SSE 面板 | 支撑功能 | 否，按可选依赖说明 |

普通插件和 MCP 连接器是两类独立包：插件根 `package_type` 为 `plugin`，连接器根
`package_type` 为 `mcp`。连接器 1.1.0 已内置 Windows x64 运行时，可从包目录直接
启动。连接到具体项目时，运行 `scripts/install.py --project-root <项目目录>` 生成带
目标项目绝对路径的宿主配置。当前没有随包提供 Linux 或 macOS 运行时。

## 6. 当前产出与提交动作

| 项目 | 当前状态 | 后续动作 |
|---|---|---|
| 独立 Skill | `deployfix-check` 目录、frontmatter、引用资料和预检已完成 | 在市场发布页选择该目录 |
| Agent 插件 | `deployfix-guard` 清单、内置 Skill、中英文元数据、PNG 素材已完成 | 上传 `release/deployfix-guard-1.1.0.zip` |
| 发布构建 | Skill ZIP、插件 ZIP、SHA-256 和来源提交记录已生成 | 运行构建；发布前重新校验 |
| 市场包结构校验 | `validate.py` 检查目录、资源、工具面、素材和 ZIP | 提交记录中保留 `VALIDATE=PASS` 输出 |
| MCP 连接器 | 连接器 1.1.0 内置 Windows x64 MCP 运行时、项目配置生成和包内预检；可直接做只读诊断 | 上传 `release/deployfix-mcp-1.1.0.zip`；写明 Windows x64 与签名写审批边界 |
| 最小演示项目 | 尚无提交用的独立故障样例 | 最好补一个可复现夹带故障的 Compose 示例 |
| 当前源码构建 | **通过**：新构建 MCP 的 cmd/internal 测试通过，SHA-256 为 `51038b82…19c41` | 从当前工作区重新构建，细节见发布证据 JSON |
| 实时 MCP 行为 | **通过**：14 工具发现、只读调用、默认写拒绝、显式审批均通过 | 不把“写闸门打开”等同于“用户已批准” |
| 实际端到端演示 | **通过**：缺失 COPY 输入已复现，审批写入后构建、启动和容器运行证据通过 | 示例没有 HTTP 端口；项目结论依据宿主机 Docker 容器状态，不宣称 HTTP 健康 |
| `fs_patch` 已知风险 | 写入错误现在会在 `fs_patch` 返回中上报 | 仍需补参数严格校验和更多故障注入 |
| 平台审核 | 尚未登录、上传或获得审核结果 | 获得上传授权后提交并记录审核状态 |

`competition/swarmskills/deployfix-guard/release/submission.json` 会记录本次构建使用的
源码提交。当前工作树仍有未提交改动，所以该提交只标识来源基线，不表示这些比赛资产
已经被固定进一个公开提交；正式发布前应从审查后的提交重新构建。

本地结构通过不等于市场审核通过。版本 `1.0.0` 可以用于参赛构建，但只有在登录发布
并完成平台流程后才能称为已上架。

发布候选证据记录在 `docs/jiuwen-demo/swarmskills-evidence.json`。`validate.py
--stage release` 会同时核对实时 MCP 二进制、Skill ZIP 和插件 ZIP 的 SHA-256；
任何一项与真实文件不一致都会阻断，不能只靠手工把一个状态改成 `PASS`。

## 7. 最小验收流程

考试评审最关心“装了能否用、失败是否说真话、是否有安全边界”。提交前至少保留以下
证据：

1. **结构验收**：Skill 目录根有 `SKILL.md`，frontmatter 可解析，目录名和 `name`
   一致；插件 ZIP 根有 `manifest.json`，`package_type` 为 `plugin`，Skill 路径
   真实存在。
2. **互操作验收**：启动真实 `deployfix-mcp`，发现 14 个工具；一次只读调用、一次经审批
   的部署调用、一次真实健康探针都有可复现输出。
3. **失败验收**：MCP 不存在、写权限关闭、探针未执行、部署失败分别返回不同且可读的
   结论；任何“未执行”都不能显示成功。
4. **安全验收**：T3 执行数为 0；沙箱不可用时不回退宿主机；一次凭据不能用于另一条
   部署命令。
5. **端到端演示**：从一个可提交的故障 Compose 项目出发，展示 Agent 交接、证据日志、
   修复或明确的未解决原因，以及最终回归清单。
6. **官方平台验收**：把预览、审核和发布状态记录下来；审核失败时修包发新版本，不
   覆盖成看似已通过的版本。

当前已经生成 `deployfix-check` 目录和 `deployfix-guard` 插件 ZIP，并完成了结构、
资源引用、14 工具名、启动器简单冒烟测试、PNG 签名、ZIP 完整性和 SHA-256 的本地
校验。市场上传包检查使用默认 `--stage marketplace`；发布候选检查使用
`--stage release`，在全新源码构建、真实审批调用和端到端部署记录齐备前会明确阻断。

本轮实测：

| 检查 | 结果 | 边界 |
|---|---|---|
| Python 集成测试 | `80 passed` | Python 3.11.9，项目 venv，openJiuwen 0.1.21 |
| MCP 发现/只读/写默认拒绝 | `3 passed` | 当前源码新构建二进制 |
| 当前 Go Jiuwen 测试 | **PASS** | `cmd/...` 与 `internal/...` 全部通过 |
| 沙箱适配单元测试 | 通过 | 不能替代 AIO 真实沙箱往返 |
| openJiuwen 导入和装配依赖 | **通过** | `openjiuwen=0.1.21`，四张 Agent 白名单加载正常 |
| 四个 Agent 真模型运行 | **PASS** | 5/4/6/4 工具面；每个 Agent 都实际调用了白名单内工具 |
| 发布 ZIP 干净环境测试 | **PASS** | 独立 Skill、插件内嵌 Skill 和连接器 ZIP 均在临时目录测试 |
| 审批与写门禁 | **PASS** | 未开写门禁拒绝；无签名不落盘；精确动作签名通过后写文件 |
| 官方连接器互操作 | **PASS** | openJiuwen 0.1.21 官方 stdio 客户端发现 14 工具，读取成功，无签名写入被拒绝 |
| Compose 端到端部署 | **PASS** | 缺失输入失败可复现；修复后构建成功、容器处于 running 状态 |

因此，Skill、插件和连接器已在当前机器完成结构、实时 MCP、签名审批、Agent 和
Compose 端到端验证。
这证明当前版本在本机可用，不等同于所有操作系统、所有部署形态已覆盖。

现有验证资料见 [验证规范](criteria.md)；成果讲解见 [技术报告](技术报告.md)；单/多
Agent 量化数据见 [对照结果](compare.md)。

## 8. 推荐的一段话介绍

> DeployFix Guard 是一个面向开源项目部署的 Agent 插件，内置 `deployfix-check`
> Skill。它先检查工具和环境，再经用户审批执行部署，用真实探针区分健康、未通过和未执行，
> 在失败时用日志、端口和服务事件驱动排障，并生成可复核的回归清单。底层通过 MCP 接入
> DeployFix 的统一工具执行面，默认只读，危险命令始终拒绝。

## 9. 官网核对记录

本次核对到的关键规则：

- 网页可发布 Skill 与插件；Skill 选本地目录，插件选 ZIP。
- 普通 Skill 根目录必须有 `SKILL.md`，目录名与 frontmatter `name` 一致。
- 插件和连接器分别使用 `package_type: plugin` 与 `package_type: mcp`。
- 插件元数据包括显示名、描述、默认初始输入、快捷提示和 Skill 目录引用。
- 发布版本应为三段数字，同版本已存在时需更高版本或显式覆盖。
- 发布成功后依次可能处于审查、审核和发布成功状态；这些状态不能提前当作通过。

参考页面：

- [上传指南](https://swarmskills.openjiuwen.com/publish-guide)
- [软件插件市场](https://swarmskills.openjiuwen.com/?type=agent-plugin&category=software-development)
- [同类组合插件“vLLM 昇腾部署”](https://swarmskills.openjiuwen.com/assets/1af0b40ef1a04b1ca6d3d8103119a4ac?version=1.0.0)
