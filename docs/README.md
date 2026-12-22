# 文档地图（docs/）

> 状态：**内容核对到 v0.56.176**（首次落地 v0.56.45）｜共 41 份文档（40 份正文 + 本文）
> 完整逐条核对那一轮是 v0.56.85（当时 30/35 份）。**其后每份文档核算到哪、补记了什么，只看它自己的页眉**
> —— 本文**不再维护名单**（名单最容易过期，见下面「2026-10-08 按 Go 实现逐行重构」段的同一条理由）。
> 那之后被动过的活文档：**v0.56.86 那轮是大重构（36 份）**；**v0.56.86 → v0.56.91 又动了 11 份（含本文）**
> —— `release/{client-install,release,client-packaging,installer,packaging}.md` 与
> `dev/{go-architecture,go-lessons,go-migration-notes,golden-snapshots,onboarding,roadmap}.md`。
> **这份是文档地图**：先看你要干什么，再点对应的表。**不要从头读到尾**
> （`dev/roadmap.md` 有 480KB，`dev/go-lessons.md` 3,900+ 行 —— 这两份都**只搜不通读**）。
>
> ⚠ **2026-10-13 补记**：**v0.56.93 正式档那一轮又动了上面那 11 份里的 8 份**
> （`release/{client-install,release,client-packaging,installer,packaging}.md` 与
> `dev/{go-migration-notes,onboarding,roadmap}.md`）—— 只是把「`dist/artifacts/` 里现在是哪一版」
> 从 0.56.91 对齐到 0.56.93，**没做全页逐条重核**，所以页眉的「内容核对到」**照实保留、不追改**。
>
> **维护约定**：① 新增/删除活文档要同步本文的目录表，并给新文档加「状态：」页眉
> （`tests/test_docs_map.py` 钉着这两条）；② `archive/` 是历史留档 —— **不要求登记、不要求页眉、正文不改**；
> ③ 文档里的 `xxx.py` 分两类，**别一律改**：作为**"实现落在哪"的指针**（"这段在 `proc.py`"）⇒ 必须写成
> Go 包（`src/internal/proc`）；作为**历史叙述 / 迁移对照 / 教训记录**（版本账本、Go↔Python 对位表、
> 教训条目）⇒ **保留原文**，改了反而丢掉"当年为什么这么写"。

---

## 0. 三句话认清这个仓库的文档结构

| 你想知道 | 读哪份 | 性质 |
|---|---|---|
| **这东西是什么、怎么用**（用户视角） | [../README.md](../README.md) | 门面 |
| **我要接着开发它**（接手） | [dev/onboarding.md](dev/onboarding.md) | 开发地图 + 核心机制 + 坑 |
| **某功能是哪版做的、当时为什么** | [dev/roadmap.md](dev/roadmap.md)（**搜索**，别通读） | 已完成账本 |
| **还没做的是什么** | [dev/client-roadmap.md](dev/client-roadmap.md) 各阶段「仍未做」 | 路线与计划 |

> **两份 roadmap 的分工**（最容易搞混的一对）：
> `dev/roadmap.md` = **已完成的账本**（一行一个版本，写"做了什么、为什么、验收证据"）；
> `dev/client-roadmap.md` = **客户端化路线的计划书**（P0–P4 阶段范围 + 交付物 + 验收标准 + ADR）。
> 想知道"这事做了没"查前者；想知道"接下来做什么/标准是什么"查后者。

---

## 0.1 目录结构（2026-09-29 起按角色分类）

| 目录 | 装什么 | 份数 |
|---|---|---|
| [`use/`](use/) | 装上以后怎么用：**3 分钟体验（`up demo`）** / 开箱向导 / 本地形态 / 诊断包 / 设置页 / 部署方式 / 容器环境 / 主题 / 自然语言入口 | 9 |
| [`dev/`](dev/) | 接手开发：代码地图 / Go 架构与教训 / **金标快照机制** / **交付面审计清单（三面）** / 主流程图 / 协议 / 接口面 / 引擎运维 / 预算 / 两份 roadmap / **部署覆盖面审查 + 施工路线** | 14 |
| [`release/`](release/) | 打包发版：产物命名与目录标准 / 引擎包 / 一键安装 / 发布与更新 / 安装器逻辑层 / 客户端壳 / **原生 MSI** / **Inno 向导壳** | 8 |
| [`remote/`](remote/) | 连远程：SSH 传输 / 连接管理 / 远程一键部署 / 真机验收手册 / **SSH 加固审计** | 5 |
| [`ops/`](ops/) | 排障与平台：排障纪律 / 工具取证 / **工具契约（14+3 个工具逐条）** / 工具链对齐 / Windows 原生 | 5 |
| [`jiuwen-demo/`](jiuwen-demo/) | **本次参赛新增**：openJiuwen DEMO 的设计 / 施工计划 / 判据表 / 四件套 / **上游技术使用说明**（新目录，2026-11-29 建） | 10 |

**`jiuwen-demo/` 逐份登记**（`tests/test_docs_map.py` 要求写**相对路径**）：

| 文档 | 一句话 |
|---|---|
| [jiuwen-demo/README.md](jiuwen-demo/README.md) | 该目录的索引与三条规矩（判据不许美化 / 数字现算 / 受文档守卫约束） |
| [jiuwen-demo/spec.md](jiuwen-demo/spec.md) | 设计：三条硬边界、N1–N6 接口与降级、目录结构、风险与停手条件 |
| [jiuwen-demo/plan.md](jiuwen-demo/plan.md) | 施工计划：9 个任务、每步一条判据命令与提交点 |
| [jiuwen-demo/criteria.md](jiuwen-demo/criteria.md) | N1–N6 判据表：「怎么跑、看到什么算过」+ 当前实测状态（未跑就写未跑） |
| [jiuwen-demo/技术报告.md](jiuwen-demo/技术报告.md) | **技术报告成稿**（FAQ Q32 第 4 件）：N1–N6 逐项 + 实测数字 + 局限 |
| [jiuwen-demo/compare.md](jiuwen-demo/compare.md) | 单 / 多 Agent 对照表（由 `verify/report.py` 生成，未跑写「未跑」） |
| [jiuwen-demo/report-template.md](jiuwen-demo/report-template.md) | 技术报告骨架（FAQ Q32 第 4 件） |
| [jiuwen-demo/video-script.md](jiuwen-demo/video-script.md) | 3 分钟视频分镜（FAQ Q32 第 2 件） |
| [jiuwen-demo/答辩PPT大纲.md](jiuwen-demo/答辩PPT大纲.md) | 答辩 PPT 大纲（FAQ Q32 第 3 件）：12 页配速 + 每页证据点 + 必说的两句局限 |
| [jiuwen-demo/openjiuwen-usage.md](jiuwen-demo/openjiuwen-usage.md) | 用了 openJiuwen 哪些技术、怎么自证（四个接入点 + 31 个导入名字 + 自己可跑的四条命令 + 诚实边界） |
| [`archive/`](archive/) | **历史留档**（不要求登记、也不要求「状态：」页眉）：§13 逐版记录、Python 时代那几份、被推翻的段落、已收口的迁移账本 | 24 |
| 本文 | 地图（每份文档都要在这里登记**相对路径**，`tests/test_docs_map.py` 钉着） | 1 |

> **`archive/` 里没有被活文档指向的 4 份**（2026-10-09 核过一遍链接，这 4 份确实**没有**任何活文档引用，
> 但**保留不删** —— `archive/` 一律只留不删）：`client-packaging-python-era.md` ·
> `client-shell-python-era.md` · `installer-python-era.md` · `packaging-python-era.md`。
> 要找 Python 时代某一块的原始实现，直接按文件名进 `archive/` 翻。

---

## 0.2 可交互配图（15 张）

`.archify/` 下是各文档对应的 **standalone HTML 图**（自包含、可离线打开）：暗色/亮色主题、
路径高亮、缩放导出，按内容分成五型 —— 架构图（组件与边界）、流程图（步骤与审批关卡）、
时序图（调用链）、数据流图（阶段与资产）、状态图（状态转移与终态）。
由 archify 生成，改图先改 `.archify/<目录>/candidate.json` 再重跑 `finalize`。

| 图 | 型 | 在哪份文档里 |
|---|---|---|
| [运行主流程](.archify/workflow-runtime-flow-20261014-133419/runtime-flow.html) | 流程图 | [dev/flowchart.md](dev/flowchart.md) |
| [Go 实现分层结构](.archify/architecture-go-layers-20261014-135423/go-layers.html) | 架构图 | [dev/go-architecture.md](dev/go-architecture.md) |
| [Agent 状态机 11 态](.archify/lifecycle-agent-state-machine-20261014-143331/agent-state-machine.html) | 状态图 | [dev/onboarding.md](dev/onboarding.md) |
| [引擎协议握手](.archify/sequence-engine-protocol-20261014-144500/engine-protocol.html) | 时序图 | [dev/protocol.md](dev/protocol.md) |
| [Web 请求生命周期](.archify/sequence-web-request-lifecycle-20261014-144500/web-request-lifecycle.html) | 时序图 | [dev/web-api.md](dev/web-api.md) |
| [本地引擎生命周期](.archify/lifecycle-engine-lifecycle-20261014-150000/engine-lifecycle.html) | 状态图 | [dev/engine.md](dev/engine.md) |
| [冻结契约检查](.archify/workflow-frozen-contract-check-20261014-153000/frozen-contract-check.html) | 流程图 | [dev/golden-snapshots.md](dev/golden-snapshots.md) |
| [部署形态分流](.archify/workflow-deploy-mode-routing-20261014-144500/deploy-mode-routing.html) | 流程图 | [use/local-deploy.md](use/local-deploy.md) |
| [开箱向导三步](.archify/workflow-setup-wizard-20261014-150000/setup-wizard.html) | 流程图 | [use/setup.md](use/setup.md) |
| [设置三个入口与写入链](.archify/architecture-settings-sources-20261014-153000/settings-sources.html) | 架构图 | [use/settings.md](use/settings.md) |
| [远程部署链](.archify/dataflow-remote-deploy-chain-20261014-150000/remote-deploy-chain.html) | 数据流图 | [remote/remote.md](remote/remote.md) |
| [发布产物链](.archify/dataflow-release-artifact-chain-20261014-150000/release-artifact-chain.html) | 数据流图 | [release/release.md](release/release.md) |
| [四档开窗降级链](.archify/workflow-client-window-ladder-20261014-150000/client-window-ladder.html) | 流程图 | [release/client-shell.md](release/client-shell.md) |
| [工具链四级对齐](.archify/workflow-toolchain-ladder-20261014-153000/toolchain-ladder.html) | 流程图 | [ops/toolchain.md](ops/toolchain.md) |
| [Windows 原生适配层](.archify/architecture-windows-native-adapters-20261014-153000/windows-native-adapters.html) | 架构图 | [ops/windows.md](ops/windows.md) |

> `.archify/` 是**图的源目录**（每张图一个 `<型>-<slug>-<时间戳>/`，内含 `candidate.json` 与 `<slug>.html`），
> **不是活文档** —— 不进上面的目录表、不要「状态：」页眉，`tests/test_docs_map.py` 不看它。
> 文档里的链接由 `tests/test_docs_links.py` 守着（目标必须真实存在）。

---

## 1. 按角色找文档

### 我是用户 / 要装它
| 文档 | 一句话 |
|---|---|
| [../README.md](../README.md) | 产品介绍、命令清单、支持哪些部署形态 |
| [demo.md](use/demo.md) | **3 分钟体验** `up demo`：内置一份故意写坏的小项目，看它自己修完并验绿 |
| [setup.md](use/setup.md) | 开箱向导：装完三步配好 LLM / 容器后端 / 自检 |
| [local-deploy.md](use/local-deploy.md) | 本地形态（不容器化）怎么跑；「我的项目」里的日志·启停·打开目录 |
| [diagnostics.md](use/diagnostics.md) | 一键诊断包 `deployfix diag`（发给我排障用） |
| [settings.md](use/settings.md) | 设置页：模型 / 部署 / 自检 / **存储位置** |
| [deploy-mode.md](use/deploy-mode.md) | 部署方式三选一：容器化 / 本地 / **自动**（怎么降级） |
| [container-env.md](use/container-env.md) | 这台机器现在能不能跑容器（选模板前就告诉你） |

### 我是发布者 / 要打包发版
| 文档 | 一句话 |
|---|---|
| [client-packaging.md](release/client-packaging.md) | **产物命名与目录标准（§2.1，现由 `internal/artifacts` 实现）** + 三种产物（client / setup / engine）+ 两档构建纪律（Go） |
| [packaging.md](release/packaging.md) | 引擎分发包：**现在是 Go 单文件 bundle**（`bundle.json.runtime=="go"`，条目 `DeployFix[.exe]`） |
| [client-install.md](release/client-install.md) | 客户端怎么装：**Go `DeployFix-Setup.exe`（含开关表与 D54 五条判据）** / winget / zip / `.deb` / AppImage（后两者的**打包器 2026-10-08 已 Go 化**：`deployfix-linux-package`；**2026-10-13 v0.56.90 首次正式进 `dist/artifacts/`（最新一轮 v0.56.93）** —— 这一对已是 Go 路产物，不再是 Python 时代那两份） |
| [release.md](release/release.md) | 发布清单、更新通道（zip/deb/AppImage 三形态）、自动替换、apt 仓库（Go 侧 `internal/release`；入口 `deployfix-release` / `deployfix-release-repo`，2026-10-08 已接） |
| [installer.md](release/installer.md) | 免管理员安装器的**逻辑层**（Go `internal/install`：装到哪、怎么验、怎么卸干净 + 三道写入闸门；入口 `deployfix-installer` / `deployfix-client-installer`） |
| [installer-msi.md](release/installer-msi.md) | **Windows 原生 MSI 安装器**（WiX 7）：为什么只做壳、perUser 落点、自定义动作与执行序列、卸载根持久化事故、升级/降级实测、验收清单与已知边界 |
| [installer-inno.md](release/installer-inno.md) | **Windows 原生安装向导（Inno Setup 6）**：五页向导 + 语言选择 + `/VERYSILENT`；为什么只做壳、`PrepareToInstall` 时序、16 项功能对照表、真机验收、已知边界与排错 |
| [client-shell.md](release/client-shell.md) | 客户端壳：**四档开窗链**（WebView2 原生窗口 → Edge app → 浏览器 → 打印地址）+ 关窗语义与托盘（Go） |
| [remote-accept.md](remote/remote-accept.md) | 远程部署的**真机验收手册**（给你一台真服务器时照着跑） |

### 我是接手开发的
| 文档 | 一句话 |
|---|---|
| [onboarding.md](dev/onboarding.md) | **首读**：代码地图 / 核心机制 / 开发配方 / 坑清单 / 测试分层 |
| [go-architecture.md](dev/go-architecture.md) | **Go 重构的架构正文（§0–§12）**：选型表 / 通信机制 / monorepo 结构 / 6 批迁移表 / 风险与停手条件 / 契约冻结；**`§10.4` = 开工前必看的硬检查清单**。逐版落地记录（§13.1–§13.63）已移出到 [`archive/go-architecture-history.md`](archive/go-architecture-history.md)（**编号未改**，搜 `§13.N`） |
| [go-lessons.md](dev/go-lessons.md) | **Go 迁移的教训账**（原 `go-architecture.md` §10.4 的**全文**，拆档时 194 条、**现累计到 290 条**（编号最大 291，**缺第 203 条**），编号不变）：**别通读**，从 `§10.4` 清单点 `#N` 或按编号搜 |
| [deploy-coverage-audit.md](dev/deploy-coverage-audit.md) | **部署覆盖面审查**（只读快照，2026-12-07 · v0.56.185）：按形态 / 平台 / 交付链拆开「能做什么、不能做什么」（36 条未覆盖 + 5 处「说的和做的不一样」），每条给落点；§9 给了现算命令，别照抄数字 |
| [deploy-coverage-plan.md](dev/deploy-coverage-plan.md) | **部署覆盖面施工路线**（长期 · M0–M7 八批 26 张施工卡）：每批带落点 / 做法 / 判据 / 边界 / 停手条件；§9 进度跟踪表是唯一记分板（完成必须带证据） |
| [golden-snapshots.md](dev/golden-snapshots.md) | **冻结契约快照（2026-10-07 起的新金标机制）**：为什么退役跨语言对账 / `snapshot.json` 是什么 / Go 侧 `TestGoldenSnapshots` / 刷新命令与纪律 / **已登记的域级漂移 2 条（会红但不是缺陷）** / **`http` 曾误登记、2026-10-13 已撤（§5.2.1）** / **§5.3 与参考实现有意分歧但不进漂移表的（`clientHashFiles` 跳 `install.json`/`engine.zip`）** / **加新功能只写 Go** |
| [delivery-audit.md](dev/delivery-audit.md) | **交付面审计清单（三面：仓库 + 中间件 + 外部依赖）**：两次真机事故的复盘 / R1–R5·M1–M5·E1–E4 逐条怎么查 / 判词规则（"没查"≠"没有"）/ 端到端靶子 RuoYi-Vue3 + RuoYi-Vue |
| [flowchart.md](dev/flowchart.md) | 主流程一图流（Mermaid） |
| [protocol.md](dev/protocol.md) | 引擎协议 v1（帧格式 / 握手 / 方法表 / 事件 / 错误码 / 版本协商） |
| [web-api.md](dev/web-api.md) | **界面服务端接口面**（HTTP 路由与代码双向一致的守卫测试钉着） |
| [engine.md](dev/engine.md) | 引擎运维（`engine start/stop/status/serve`、`engine.json`/token/日志、客户端集成） |
| [budget.md](dev/budget.md) | 预算与里程碑（为什么不再用硬性轮次上限） |

### 我在排障 / 修工具
| 文档 | 一句话 |
|---|---|
| [diagnosis.md](ops/diagnosis.md) | 排障纪律 + 已知故障模式库（**怎么归因**） |
| [tool-contract.md](ops/tool-contract.md) | **工具契约**：模型看到的 14 个内置 + 4 个控制类工具逐条（参数语义 / 审批分级 / 结果怎么回传 / 改契约的完整流程 / 已知取舍） |
| [tool-evidence.md](ops/tool-evidence.md) | 工具取证三修（乱码 / 日志空结论 / compose 形态） |
| [toolchain.md](ops/toolchain.md) | 宿主工具链对齐（缺 mvn/jdk/node 时四级策略） |
| [windows.md](ops/windows.md) | Windows 原生支持：GBK 控制台、Shell 语义、服务形态、路径与权限坑 |
| `handoff/PLAYBOOK.md`（**不在本仓库**） | 开工 / 测试 / 发版 / 收尾的**可复制命令**；它属于工作区级的交接体系（不进 git）—— 本仓库是独立派生仓库，没有这份文件，故不写成链接 |

### 我要连远程服务器
| 文档 | 一句话 |
|---|---|
| [remote.md](remote/remote.md) | SSH 传输 + agent bootstrap（目标机不用预装任何东西） |
| [connections.md](remote/connections.md) | 连接管理：多目标、体检、凭据（OS 凭据库 / askpass）、编辑连接 |
| [remote-deploy.md](remote/remote-deploy.md) | 远程一键部署编排线（事件流 / 审批 / 断线续看） |
| [ssh-hardening.md](remote/ssh-hardening.md) | **SSH 远程层审计与修复**（D1–D16）：逐条根因、修法、判据；已修 16 条（v0.56.182 起 D6/D7 也修完，审计清账） |

### 界面相关
| 文档 | 一句话 |
|---|---|
| [ui-theme.md](use/ui-theme.md) | 浅色 / 深色两套主题（默认跟随系统） |
| [nl-entry.md](use/nl-entry.md) | 自然语言入口：先问清楚再动手 |

---

## 2. 容易搞混的几组（先看这张表，别再翻错文档）

| 容易混的 | 区别 |
|---|---|
| `roadmap.md` / `client-roadmap.md` | 已完成账本 / 未来路线（见 §0） |
| `diagnosis.md` / `diagnostics.md` | 排障的**纪律与模式库** / `deployfix diag` **诊断包命令** |
| `packaging.md` / `client-packaging.md` | 引擎分发包（**Go 单文件**，包里 `runtime: "go"`，平台无关 = 内含 linux+windows 两份）/ 客户端可执行产物（**必须目标平台本机构建**） |
| `installer.md` / `client-install.md` | 安装器的**逻辑层**（可测、平台无关）/ 三种交付形态的**用法与真机验收** |
| `release.md` / `client-install.md` | 怎么**发**（清单 + 更新通道）/ 怎么**装**（Setup.exe / deb / AppImage） |
| `remote.md` / `remote-deploy.md` / `remote-accept.md` / `connections.md` | 传输层 / 编排线 / 真机验收手册 / 目标登记与凭据 |
| `engine.md` / `protocol.md` / `web-api.md` | 引擎运维命令 / 引擎**协议**（stdio·帧）/ 界面**HTTP 接口面** |
| `go-architecture.md` / `go-lessons.md` | 架构与**各批落地进度**（`§10.4` 只留 12 条开工前硬检查清单）/ **教训全文**（拆档时 194 条、**现累计到 290 条**；编号不变，按编号搜 —— 那里不是"读"的） |
| `client-roadmap.md` | 客户端化路线的**计划书**（各阶段「仍未做」= 排下一步的地方） |
| `golden-snapshots.md` / `archive/go-migration-notes.md` | **现在怎么守行为**（冻结快照 + Go 守卫 + 刷新纪律）/ 迁移本身到哪了（历史欠账，**已归档**、不是现状清单）—— 想改行为看前者，想知道"当年"看后者 |

---

## 3. 每份文档的「新鲜度」怎么读

每份文档的标题下面都有一行统一的状态块：

```
> 状态：**内容核对到 v0.56.45**（首次落地 v0.16.0）｜文档地图：[README.md](README.md)
```

- **首次落地**＝这份文档为哪个版本写的（**历史信息**，别当成现状 —— 标题里那个版本号也是这个意思）；
- **内容核对到**＝这份文档的内容最近一次被**逐条对着代码/产物核对**且随之修订的版本
  （取值可对着 `git log --oneline -- docs/**/<这份>.md` 复核，不做美化）。
  与当前版本差距越大，读的时候越要留个心眼；
- 页眉行由 `tests/test_docs_map.py` 强制存在，所以**新文档不会漏写**。

**2026-09-29「逐条复核轮」之后的账**：**14 份已核到 v0.56.75** ——（**这一行的时点是 2026-09-29**；
`dev/go-migration-notes.md` 已在 2026-10-07 重写、拉到 v0.56.85）
`dev/engine.md` `dev/protocol.md` `dev/budget.md` `dev/go-migration-notes.md` `use/setup.md` `use/diagnostics.md`
`use/deploy-mode.md` `use/container-env.md` `use/ui-theme.md` `ops/toolchain.md` `ops/diagnosis.md`
`ops/tool-evidence.md` `remote/remote-deploy.md` `archive/`（随复核追加）。
其余 19 份按各自页眉对待（v0.56.43–v0.56.61，多为近几个版本内核对过）；
**页眉的"内容核对到"一个字没美化**：只核了一部分的文档保留原版本号，并在「现状」行里逐面点名"核了什么 / 没核什么"。

> **2026-10-08 按 Go 实现逐行重构（v0.56.85，用户点名）**：**30/35 份**已逐条对着
> `src/**` 的 Go 实现核对并改正。这一轮**取代**了上面的"14 份 / 19 份"账 ——
> 现行状态**只看每份文档自己的页眉**，不再在这里维护一份名单（名单最容易过期，实测也过期了）：
>
> | 达到 v0.56.85 的 | `dev/onboarding.md` `dev/web-api.md` `dev/flowchart.md` `dev/budget.md` `dev/engine.md` `dev/client-roadmap.md` `dev/go-architecture.md` · `use/` 6 份 · `release/` 6 份 · `remote/` 4 份 · `ops/` 4 份 |
> |---|---|
> | **保留原页眉**（只核了"代码在哪/命令"面，正文点名了没核什么） | `use/local-deploy.md`（v0.56.46）· `use/nl-entry.md`（v0.56.46）· `dev/golden-snapshots.md`（v0.56.89，2026-10-12 补了 §5.2 已登记的域级漂移、2026-10-13 补了 §5.2.1 `http` 撤出登记表与 §5.3 有意分歧但不进漂移表）· `dev/go-migration-notes.md`（v0.56.85，2026-10-13 补记 `D71` ② 关闭）· `dev/protocol.md`（v0.56.75，本轮抽验成立）· **2026-10-13 补记的另外 6 份**：`release/client-packaging.md` `release/release.md` `release/packaging.md` `release/client-install.md` `release/installer.md` `dev/onboarding.md`（都仍是 v0.56.85 页眉） |
> | **仍待重核** | `dev/roadmap.md`（历史账本，其中的 `xxx.py` 多为**刻意保留**）· `dev/go-lessons.md`（教训记录，同上）· `dev/go-architecture.md` 的 §8/§10（迁移期路径与命令，读时按文首布局表换算） |
>
> **一条判别规则（这轮定的，后续也照它）**：文档里的 `xxx.py` 分两类 ——
> **① 作为"实现落在哪"的指针** ⇒ 必须改成 Go；**② 作为历史叙述 / 迁移对照 / 教训记录** ⇒ 保留原文。
> 改了②反而会丢掉"当年为什么这么写"。
>
> ### 2026-10-08 二轮：把"声明未逐条复核"的部分逐条核掉
>
> 全仓扫出 **35 处**「没核 / 未逐条 / 未复核」的声明，逐条处理；**能核的全部核了**：
>
> | 原来声明"未核"的 | 结论 |
> |---|---|
> | 依赖模板**条数**（`flowchart.md` 写 16 类） | ✅ **16 类**，实测（`internal/deps` 的 `DepKinds`；`services` 共 23 个组件，其余 7 个是脚手架） |
> | 回归保护**6 探针** | ✅ **6 个**，实测（`compose_ps`/`http`/`port`/`service`/`k8s_pods`/`helm_releases`） |
> | `test_budget_guard.py` 项数 | ✅ **14**（静态计数） |
> | `test_known_issues.py` | ✅ **18** + 1 处 `parametrize` |
> | `tool-evidence` 回归表三项数 | ✅ **10 / 8 / 6**，全对 |
> | `windows.md` 的"25 项" | ✅ **25**（另数了 `winhost` 45 / `shellenv` 26 / `console_safe` 22） |
> | `settings` 的组数与项数 | ✅ **5 组 35 项**（+ Go-only 的 `history` / `client` 两组 ⇒ 产品 7 组 37 项） |
> | `regen.py` 累计行数 | ✅ **41,915 行**（76 个文件合计；原写 32,357 是旧口径，已订正） |
> | 归档 tar 的 130 文件 / 705,553 字节 / sha256 | ✅ **三个数全对**（`tar -tzvf` + `sha256sum` 实测） |
> | `verify_remote.sh` "还没跟上布局" | ✅ **已修好**，实测 `gate_verdict=PASS` |
> | `clientshell/notmigrated.go` "看起来不一致" | ✅ **与代码一致**（我把"壳里的 pywebview 路径"与"已另做的 `internal/nativewindow`"看岔了，已说明） |
> | `win_installer manifest` 的 CLI 命令体 | ✅ **claim 当时成立、2026-10-12 已补齐**（命令树里确实没有 `manifest`，所以命令体落在独立入口 `src/cmd/deployfix-win-installer`；见 `docs/release/client-install.md` §0.3 的「2026-10-12 订正」） |
> | `onboarding.md` §8 的构建配方 | ✅ **整段换成 Go 的现行配方**（原来抄的 `python -m deployfix.packaging …` 已敲不动） |
>
> **仍然核不了的（4 处，如实登记 —— 不是遗漏）**：都是**要真 Windows 机器 / 要机器安静**才能做的，
> 本机是 WSL，做不到：
> ① `use/container-env.md` §3 的 v0.45.0 真机快照；
> ② `use/deploy-mode.md` §5 的 v0.44.0 真机验收记录；
> ③ `use/setup.md` §1/§4 与 `use/settings.md` §4 的真机输出快照；
> ④ `go test -race ./...` 全量与**性能对比表**（脚本还在：`_scratch/round_batch12/W/perf.sh`，389 行）。
> 这几处一律**在正文里就地标注"是当时那次真机的记录"**，不当现状读。
> **2026-10-12 订正**：④ **已经做完了**（`_scratch/go_test_race.log`：`WARNING: DATA RACE=0` / `^FAIL=0` / `^ok=73` / `race_test_rc=0`；性能表 `_scratch/round_batch12/W/perf_report.md` + 三份 `perf_results_20261011-*.tsv`，数字已进 `dev/roadmap.md` 的 v0.56.87 行）—— ①②③ 仍然要做真 Windows 机器，照旧在册。

> **2026-09-29 一次整体整理（v0.56.75 之后）**：① 33 份正文逐份加了「现状」说明，**被推翻的段落一律搬进
> `docs/archive/`（不删）**并在原处留指引；② `dev/go-architecture.md` 的 §13 逐版记录（§13.1–§13.63，1.02 万行）
> 整章移出到 `docs/archive/go-architecture-history.md`（**编号未改**）；纯 Python 时代的迁移指南 `prompt.md`
> 从仓库根归档；③ **按角色分进 5 个子目录**（`use/ dev/ release/ remote/ ops/`）并同步改掉全部按路径点名的引用；
> ④ 14 份旧页眉文档**逐条对着代码复核**（拉到 v0.56.75），改掉一批硬错误（例：主题对比度 3.16→**3.47**、
> T3 容器命令缺参、local 档"跳过 Docker"的误述、诊断包漏列 `console.json`、验收程序数 59→**60**）。

> **2026-10-07 布局变更（v0.56.85，HEAD `a649fec`）**：Go 模块根从**仓库根**搬进 **`src/`**
> （`src/go.mod`，模块路径 `deployfix/src`），`cmd/ internal/ testdata/ assets/ acceptance/ scripts/`
> 一并搬入；**Go 命令一律 `cd src` 再跑**。Python 参考实现归档到 `python-reference/`
> （tar + `extract.sh` + `_ref.py`），跨语言金标对账退役，改成**冻结快照 + `snapshot.json` 指纹**
> （新增 [dev/golden-snapshots.md](dev/golden-snapshots.md)）。
> 2026-10-08 那一轮已把布局改动**落到各份文档的正文**（这一句在 v0.56.85 当时的版本里曾写着
> "`dev/onboarding.md` 的代码地图仍是 Python 参考实现那一份" —— **现在它已整表改成 Go**）。

---

## 4. 这些规矩有测试钉住（防再次过期）

| 测试 | 钉住什么 |
|---|---|
| `tests/test_docs_map.py` | 每份**活**文档（`docs/**/*.md`，**递归但排除 `archive/`**）都必须以**相对路径**出现在本文（如 `use/setup.md`；忘了登记就 fail）；每份都要有「状态：」页眉行 |
| `tests/test_docs_links.py` | 文档里的**相对链接**必须指向真实存在的文件（**递归**，同样排除 `archive/`；死链直接 fail；另禁止链接早年的 `deployfix-v1-design.md` / `web.md`） |
| `tests/test_docs_consistency.py` | **文档漂移三件**：① 正文里的 `src/internal/<包>` / `src/cmd/<入口>` / `tests/<文件>.py` 必须真的存在；② 不许把 Python 时代的命令（`python -m deployfix.*` / `uv run pytest`）当**现行配方**写；③ 写死的计数（金标域 / 验收程序 / 内置工具）必须与仓库实测一致。账本（`roadmap` / `go-lessons`）与**行内已标明是历史**的段落跳过 |
| `src/internal/httpapi/docs_routes_test.go`（**Go**） | `dev/web-api.md` 里列的路由与 `internal/httpapi` 里**真实注册的路由双向一致** + 文档 §2 那句数量说明与实测一致（多一条少一条都 fail） |

> ⚠ **接口面那条守卫 2026-10-08 从 Python 迁到了 Go，旧的已删除**：
> 以前是 `tests/test_docs_web_api.py` 比 `web/app.py`（**已归档的**参考实现，按 `D52` 留在
> `python-reference/`）—— 结果是"文档 51 条 / 真正在跑的 Go **55** 条"长期不一致；
> 而那条 Python 测试的注释里**声称**存在一条 `TestRoutesMatchTheDocumentedTable` 在比 Go 路由，
> **实测全仓零命中**（假声明）。
> 现在比的是**真正注册路由的那段 Go 代码**，且**反证过**（从文档删一条路由 / 把数量改错，都会红）。
> 那条 Python 测试**已 `git rm`**（它测的是归档实现；2026-10-08 起 Python 那套不再跑）。

> **金标数据那一侧另有一条 Go 守卫**（不在 pytest 里）：
> `src/internal/golden/snapshot_test.go` 的 `TestGoldenSnapshots` 钉住
> "`src/testdata/golden/**` 的冻结字节没被悄悄改" —— 改了数据却没重算指纹就是红。
> 机制与刷新命令见 [golden-snapshots.md](dev/golden-snapshots.md)。

> 加新文档时：① 决定它属于 `use/ dev/ release/ remote/ ops/` 哪个目录；② 写「状态：」页眉；
> ③ 在本文 §1 对应分组里登记**相对路径**；④ 跑
> `bash _scratch/ext4.sh pytest tests/test_docs_map.py tests/test_docs_links.py tests/test_docs_consistency.py -q`
> （**这是提交闸门里的那一条**；裸 `pytest` 跑的是归档的 Python 参考实现，不是判据）。

---

## 5. 归档区 `docs/archive/`（历史留档，不随代码更新）

> **为什么单独一个目录**：删掉旧内容会让"当时为什么这么写"永远消失；留在正文里又会把现行事实淹掉。
> 所以规矩是 **「过时 ≠ 删除，一律搬到 `archive/`」** —— 每个归档文件头部都写清
> **归档时间 / 来源 / 归档原因 / 去哪看现行文档**，正文逐字未改。
>
> **它不在守卫范围内**：`test_docs_map.py` 与 `test_docs_links.py` 都**递归但排除 `archive/`**，
> 所以归档文件既不要求登记、也不要求页眉；反过来，**归档文件里的链接也不会被测**。
> 引用归档件时请从**现行文档所在目录**写相对路径（如 `use/*.md` 里写 `../archive/xxx-legacy.md`）。
>
> ⚠ **归档件里的路径是"当时"的写法**：`archive/*` 正文里出现的 `docs/xxx.md` / `../xxx.md` 是
> **2026-09-29 分类之前**的位置，按规矩**不随分类改写**（`go-architecture-history.md` 还有"与 §13 原文
> 逐字节相同"的保证）。要按新位置找，用 §0.1 的分类表或直接按文件名搜索。
>
> **退役规则（2026-10-26 起）**：一次性的**计划**（写完就开始施工）、**实测报告**（数字只代表那一次）、
> 以及「还剩什么没做」的**迁移账本**（迁移已收口）——在它描述的工作做完之后**随该版本归档**：
> `git mv docs/dev/<名>.md docs/archive/` → 在下面这张表加一行（写清「当时核对到 vX」）→ 改本文件与
> 各处的指向。判断标准只有一条：**它还指不指导今天的开发**；不指导就归档，别留在 `dev/` 里冒充现状。

| 归档文件 | 里面是什么 | 现行文档 |
|---|---|---|
| `archive/go-architecture-history.md` | `go-architecture.md` §13 的逐版落地记录（§13.1–§13.63，含多轨并行期的「合并轮注」） | [`go-architecture.md`](dev/go-architecture.md)（§0–§12 + §10.4 开工前硬检查清单） |
| `archive/2026-09-18-prompt-python-to-go-migration.md` | Python→Go 迁移的**提示词工程指南**（迁移已完成；`go-architecture.md` 正文里凡是写 `prompt.md §N` 的都指它） | [`go-migration-notes.md`](archive/go-migration-notes.md) / [`client-packaging.md`](release/client-packaging.md) |
| `archive/go-migration-notes.md` | **Go 迁移欠账与形状差异**（2026-10-26 归档 · 当时核对到 v0.56.85）：本着「不是现状清单」——账目基本都销了，留作"当年怎么迁的"证据 | [`golden-snapshots.md`](dev/golden-snapshots.md) §6：Python 参考实现怎么按需拿回来 |
| `archive/fix-plan-restart-and-entry-url.md` | **一次真实故障的完整审查 + 修复计划 + 施工记录**（2026-10-26 归档 · 核对到 v0.56.105）：四个根因、P0–P2 逐条、以及三处「评估后不做」的理由 | [`roadmap.md`](dev/roadmap.md) v0.56.105–v0.56.107 三行 |
| `archive/kb-retrieval-audit.md` | **知识库检索实测报告**（2026-10-26 归档 · 核对到 v0.56.85）：接线/索引/沉淀三层都好的，失效在查询侧（FTS5 多词 AND）；数字是当时那次实测 | [`roadmap.md`](dev/roadmap.md) 搜「KB」「检索」 |
| `archive/*-legacy.md` · `archive/*-python-era.md` · `archive/*-duplicates.md` | 各份文档里**已被代码推翻**的段落 / 纯 Python 时代那一套（打包、安装、客户端壳…）/ 两处写着同一件事的重复段（只留一处），逐份在头注里写明来源与替代 | 各自的同名现行文档 + [`client-install.md`](release/client-install.md) / [`client-packaging.md`](release/client-packaging.md) |

> 想看"这次整理了哪些、搬走了什么"：`git log -1 --stat -- docs/` 的那次提交，或每份文档页眉下那行「现状」。
