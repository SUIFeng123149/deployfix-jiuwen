# src/internal 包与文件地图

本页从各包的文件职责开始组织。一个文件属于“生产源码”还是“测试守卫”，看文件名是否以 `_test.go` 结尾；平台文件使用 Go build tag 选择，Windows 和 POSIX 同名函数不表示两者同时运行。

## 基础设施

### pyjson

跨语言的 JSON 保序、缩进与数字表示。核心文件：

- `pyjson.go`：`Object`、字段顺序、构造、取值和紧凑/规范序列化。Python 风格的保序对象是跨层通信的基础。
- `indent.go`：按 Python `json.dumps(..., indent=...)` 口径格式化嵌套输出。

解码在包内私有辅助中完成；跨语言比对和 Python 数字/字符串兼容口径由测试守卫。

`*_test.go`、`assembly_test.go`、`golden_test.go` 验证 API、结构面与
`testdata/golden/pyjson` 的 Python 参考输出。

### pyref

`pyref.go` 提供 Python 兼容语义的小型参考值/转换辅助。它不访问模型或宿主，
主要供其他纯函数层保持一致。

### pytext / pyyaml

`pytext` 迁入 Python 字符串、真值和文本转换语义；`pyyaml.go` 与
`shape.go` 提供 YAML 结构转换。`golden_test.go` 将结果同参考实现比较。

### hostpath

`hostpath.go` 统一宿主路径拼接、清理和跨平台词法；测试锁定边界情况。

### proc

- `proc.go`、`start.go`、`pipe.go`、`stream.go`：统一启动、管道、流和运行入口。
- `encoding.go`、`sysproc_windows.go`、`sysproc_other.go`：编码和平台进程属性。
- `tree_windows.go`、`tree_posix.go`、`tree.go`：发现和清理进程树。
- 本包测试覆盖超时、取消、环境、输出和退出码是否符合契约。

所有业务代码应通过这套进程原语，而不是随处直接拼 `exec.Command`。

### gateenv / errs / events

`gateenv.go` 统一解析允许网络、写盘和子进程的开关；`errs` 提供可比较的错误与边界；`events` 是会话及协作事件的共享类型。

### models

`models.go` 定义跨层使用的最小数据模型（含部署状态类型）。其他包通过
`pyjson.Object` 继续保留 Python 兼容的数据形状。

## 会话、存储与项目管理

### store

- `store.go`、`pystr.go`：SQLite 会话库、表结构、查询/事务与 Python 兼容文本。

数据库 DDL、JSON 载荷和时间格式都与 Python 参考实现保持可互读。
`golden_test.go` 与 `testdata/golden/store` 的读回夹具是有意的跨语言合同测试。

### sessionstate

`sessionstate.go` 是会话状态词表。Agent 状态机、Web worker、历史迁移都经由它，避免每个模块自行发明 `RUNNING`、`CANCELLED` 等字符串。

### storage / gc / artifacts

`storage/storage.go` 解析数据/日志/缓存等落点，`storage/support.go` 是做目录比较的辅助；
`gc.go` 清理过期会话或产物；`artifacts.go` 统一构建产物的类别、平台、架构和文件名，
构建脚本也使用这套口径。

### gates / folderpick

`gates/gates.go` 定义产品入口需要补齐/豁免的开关名；`folderpick` 提供
目录选择、原生实现和注入测试。两者均不代替 `sandbox` 的审批决定。

### deployed

- `deployed.go`、`register.go`、`form.go`：已部署项目的登记表、结构格式与读写。
- `manage.go`、`lifecycle.go`、`actions.go`、`startwrap.go`：项目启停、操作与启动包装。
- `backend.go`、`composeprofile.go`、`dockerfileface.go`：部署后端与 Compose/Docker 事实。
- `middleware.go`、`middleware_scan.go`：中间件发现及生命周期关联。
- `portopen.go`、`pidalive_windows.go`、`pidalive_unix.go`：端口和进程存活证据。
- 其余 `*_test.go`：读取参考注册表并做双向兼容性检查。

### procs

跨进程登记文件、PID/端口等运行事实的读取与清理。

### registry / capabilities

`registry` 处理服务/项目条目的登记字段与启动命令；`capabilities`
根据宿主事实生成真实可用能力表，包括容器、Shell、工具链、LLM 和 KB。

## 项目识别与部署事实

### stackid

`stackid.go` 识别项目声明的技术栈和镜像，作为 intake 识别之上的补充层。

### envfingerprint

`envfingerprint.go` 对宿主环境做稳定指纹，`system.go` 接入真实平台事实；
用于判断环境是否发生变化，不代替实时健康探测。

### intake

大包，负责“用户给的路径实际上是什么项目”：

- `intake.go`、`locations.go`、`discover.go`、`match.go`：规范位置、发现项目文件、选择根/子项目。
- `detect.go`、`backend.go`、`intent.go`：识别语言、框架、意图和前后端；资源目录见后面的 `catalog.go`。
- `entryport.go`、`ports.go`、`health.go`：从入口、Compose、脚本中推导端口与健康目标。
- `composeplan.go`、`steps.go`、`execsteps.go`、`generate.go`：构造部署计划和执行步骤。
- `deployopts.go`、`goal.go`、`envreq.go`：用户部署选项、目标与前置环境。
- `k8s.go`、`helmrender.go`、`iis.go`、`iisstate.go`：Kubernetes、Helm、IIS 形态。
- `hook.go`、`llm.go`、`gitcredential.go`、`siblings.go`：钩子、模型辅助、凭据和兄弟项目识别。
- `templates/`：可选生成的 Compose、Dockerfile、脚本等模板。
- `value.go`：Python 兼容值处理。
- `toml.go`、`catalog.go`：资源目录与 TOML 读取。

`testdata/golden/templates` 和 `detect` 是该包行为的合同，不能只改 Go 代码而不管金标。

### deployopts / settings / config

`deployopts` 处理端口、目录和部署目标；`settings` 把用户设置目录与 Go-only
扩展叠加，不直接篡改参考实现生成的 `catalog.json`；`config` 读取
TOML 配置、默认模板、路径和编辑操作。

### services / compose

`services` 嵌入版本、工具链、容器后端 TOML；`compose` 解析 Compose
前缀，识别 Docker、Podman、nerdctl、服务状态与文件集合。两者共同为
部署计划提供事实，不替用户批准命令。

### containerenv / containercli / k8senv

`containerenv` 探测 WSL/Docker 等 Linux 容器运行条件；`containercli`
封装不同容器 CLI 的查询参数与限制；`k8senv` 探测 kubectl、集群与命名空间信息。

### selfcheck

`selfcheck` 在真正执行部署前检查：

- `selfcheck.go`、`runselfcheck.go`、`facts.go`：检查入口、执行和汇总事实。
- `files.go`、`fix.go`：检查配置文件/部署文件，并生成受控修复动作。
- `llm.go`、`toolchain.go`、`offlineimages.go`：模型、工具链与离线镜像前置。
- `registryauth.go`、`registrycreds.go`、`registryreach.go`：镜像仓库认证、凭据与可达性。
- `system.go`：真实文件、进程和 HTTP 接入。

### checker

`checker.go` 生成和判断可回归的检查清单；`command.go` 实现
`deployfix check`；`system.go` 接真实探测。输出清单和 GitHub Actions
模板，目标是在部署修复后仍有可重复验证的证据。

## 安全、执行与验证

### sandbox

安全敏感包。`analyzer.go` 解析命令、参数、Shell、危险操作和风险分级；
`policy.go` 根据配置和每次审批
决定是否放行；`snapshot.go` 在需要写操作时记录回滚证据；`system.go`
生产装配和开关；`constants.go` 是命令词表和稳定口径。

`git_directory.go` 专门识别可沿 Git 目录读取的只读命令，`hostpath.go`
统一路径词法，`inline.go` 识别内联程序；测试分别覆盖第二根目录、
项目本地 `deploy.sh`、Git 目录和 T2 策略，避免扩大可执行范围。

约束重点：危险命令不能静默升格为自动批准；`sudo`/`su`、破坏性命令、
T3 路径和越出项目根的原因都要在分析或策略层显式拒绝。

### directexec

`directexec.go`、`approve.go`、`run.go`：不经过高层 Agent 的受控直接执行路径；
`system.go` 接真实依赖。它仍复用进程和闸门，不能绕开安全原语。

### tools

工具注册和执行的核心：

- `registry.go`、`defaults.go`：工具注册、schema 与默认工具集。
- `exec.go`、`tools.go`：命令工具、只读工具、统一 `ToolRegistry.Execute` 与输出边界。
- `ctx.go`、`roots.go`：工具上下文、项目根和越界校验。
- `system.go`：把真实文件、HTTP、进程、时钟注入到工具依赖。
- `builtin.go`、`kbsearch.go`、`envplan.go`、`extras.go`：文件/目录/搜索、案例搜索、环境计划、HTTP 和问题查询工具。
- `verifytools.go`：部署后探针的桥接；`verify.go` 才是验证引擎。`RequireOwnedProbe` 路径返回结构化结论 `{verified, execution_plane, port}`。
- `runlog.go`、`justification.go`：运行日志、审批理由与脚本证据。
- `diff.go`、`codec.go`：输出差异与 UTF-8/行处理。

`approval` 是工具层的审批请求形状；`sandbox` 负责风险分析和策略，工具层不能另起一套放行逻辑。

### sandboxadapter

源码在 `integrations/jiuwen/internal/sandboxadapter`。它把已在引擎侧批准的
T2+ 命令交给 Python 沙箱桥；源码包不负责批准。细节见 [openJiuwen 集成](04-jiuwen.md#sandboxadapter)。

### verify

- `verify.go`、`degraded.go`、`containerbackend.go`：按部署方式选择策略并识别降级结论与容器后端。
- `probe.go`：端口、HTTP、原始协议应答（`ProbeProtocol`，非 HTTP 服务如 Redis RESP）和空闲端口探测。
- `compose.go`、`k8s.go`、`k8sdeep.go`：Compose/Kubernetes 健康证据。
- `composeprofile.go`、`dockerfile.go`、`winservice.go`：Compose profile、Dockerfile 暴露端口、Windows 服务计划转发。
- `services.go`：systemd、Windows SCM 状态。
- `script.go`：脚本和本地构建启动型验证。
- `system.go`：真实探测装配及闸门。

验证必须以实际检查得到的证据为依据。网络/命令闸门关闭时应明确无法验证，而不是把“没执行”写成健康。

### rollback / reuse

`rollback` 汇集文件、容器、服务等回滚事实；`reuse` 探测可复用资源与环境。
两者将决策与机器操作分开，回滚仍受写盘/子进程闸门约束。

### diag

`diag.go` 进行诊断信息整理与问题识别，`support.go` 是纯辅助。
它与 `agent` 的状态机和 `tools` 的执行分开，只给出证据/问题。

## Agent、协议与编排

### agent

- `agent.go`：ReAct 主循环、模型/工具消息和报告。
- `state.go`、`constants.go`：状态机、允许转移、控制工具 schema。
- `actions.go`：`submit_plan`、`mark_done`、`mark_stuck`、`ask_user`。
- `budget.go`、`compress.go`、`config.go`：预算、上下文裁剪、Agent 配置。
- `delivery.go`、`required_services.go`、`required_gaps.go`：前后端/依赖服务的交付对账。
- `deps.go`、`system.go`：生产依赖和碰机器的注入面。
- `rollback.go`、`rollback_offline.go`：回滚执行与离线资源下线计划。
- `session.go`、`textblocks.go`：会话路径/数据库和首条消息内容。

Agent 负责决定“下一步要做什么”，不直接改写沙箱和审批策略。

### agentstdio

- `agent.go`：stdin/stdout JSON-RPC/NDJSON 会话循环。
- `entry.go`：决定本次入口是否走 `agent --stdio`。
- `deps.go`：worker、store、clock、分类器、自检端口。
- `constants.go`：方法表、帧上限。
- `system.go`：生产装配、初始化资产和会话处理。

该协议与 MCP 是两条独立传输路径，不能假设 stdout 可以打印调试信息。

### protocol

`protocol.go` 定义 JSON-RPC/帧错误和消息基础，测试防止协议 constants 漂移。

## 客户端、外壳与 Web

### registry（领域登记表）

这里的 `registry` 是服务/项目条目登记表：`registry.go` 定义 `Field` 和
去重/格式规则，`commands.go` 解析启动命令与端口尾巴。不要把它同
`tools.ToolRegistry`（工具可执行项）混淆。跨语言的 deployed/procs 登记文件
实际在 `deployed` 和 `procs` 包中处理。

### clientshell

`clientshell.go` 负责客户端外壳流程；`host.go` 选择原生窗口或其他显示；
`foreground_windows.go`/`foreground_other.go` 切换前台；`closing.go` 收尾；
`splash.go` 处理启动画面；`deps.go`/`gates.go`/`system.go` 是注入、闸门与生产装配；
`notmigrated.go` 明确尚未迁移的平台能力，不假装成功。

### engine

`engine.go`/`lifecycle.go` 启停引擎、管理进程与健康就绪；
`portranges*.go`、`portdenied*.go`、`platform*.go` 解析端口与平台行为；
`token.go` 处理本地连接授权；`deps.go`/`system.go` 是注入和生产装配。
客户端看到的是这一步的结果，不是猜测的 URL。

### cli

`cli` 是主命令树和执行体的大包：

- `cli.go`、`system.go`、`tree.go`：命令契约、系统注入、生产装配和命令/参数树。
- `parse.go`、`run.go`：click 兼容的 argv 解析和实际 dispatch。
- `help.go`、`rich.go`、`richtable.go`、`pyvalue.go`、`cellwidth_table.go`：帮助文本、表格、宽度和 Python 输出兼容。
- `run_*.go`：各命令的实现，例如 `run_diagnose.go` 诊断、`run_up_check.go` 部署/检查、`run_remote*.go` 远端、`run_kb.go` 知识库、`run_gc.go` 清理、`run_report.go` 报告。
- `notmigrated.go`：尚未迁移的命令必须响亮失败，不能静默返回成功。
- `difflib.go`：click 近似命令名的 `Did you mean`。
- `assembly_helpers.go`：几个命令共享的值转换辅助。
- `engine.go`、`remote_multi.go`：引擎命令和并行远程目标。

所有 `run_*.go` 都应当调用已迁移的领域层，而不是在 CLI 文件里重新实现判断。

### jiuwenbridge

`bridge.go` 监督嵌入的 openJiuwen Python 运行时：定位 Python/MCP 运行时、
启动子进程、按行解析状态事件、记录 Agent 步骤与最终项目验证状态，并限制
崩溃/残留进程。`bridge_test.go` 验证注入与协议行为。

它只监督 Python 进程，不执行部署工具；工具仍经 `deployfix-mcp` 和主引擎。

### nativewindow / folderpick / tray / ui

`nativewindow` 打开原生窗口；`folderpick` 选择目录；`tray` 提供托盘菜单；
`ui` 是 CLI/UI 输出、审批、提示和安全降级。`ui` 的输出通道不能用来伪装测试通过。

### httpapi

- `httpapi.go`：路由与组装，`helpers.go` 请求/响应工具。
- `ask_http.go`、`sessions_http.go`、`sessions_write.go`：自然语言部署和会话 API。
- `deployed*.go`：我的项目、启停和回滚接口。
- `connections_http.go`、`remotes.go`：远端连接。
- `jiuwen.go`：openJiuwen 自动启动/集成相关的 HTTP 适配。
- `sse.go`、`sse_routes.go`：会话事件流。
- `docs_routes_test.go`、`wiring_test.go`：路由文档对账、装配和安全响应守卫。
- 其余测试：设置/模型载荷、SSE、附件与回滚兼容性。

HTTP 层做输入、状态码和序列化适配；实际业务判断在 `web`、`agent` 等决策层。

### web

Web/会话业务比 HTTP 传输更厚：

- `web.go`：生产 `Build` 和依赖装配。
- `ask.go`、`askhelpers.go`：自然语言入口的意图、路径和模板处理。
- `live.go`、`run.go`、`agentworker.go`、`sessions.go`：活会话、worker、取消、事件。
- `localsession.go`、`remotebridge.go`：本地和远端会话计划。
- `attach.go`、`backfill.go`、`group.go`：附加组件、历史回填、项目分组。
- `accesspoints.go`：找出可打开的前端/后端入口。
- `middleware.go`、`middlewaregroup.go`：中间件生命周期与容器分组。
- `deploymode.go`、`deployoptions.go`：部署方式和目录/端口选项。
- `llmapi.go`、`selfcheck.go`：模型配置接口与部署前报告。
- `sessionrollback.go`、`scopereality.go`、`scopewatch.go`：会话回滚、范围事实与轮询。
- `requiredservices.go`：把外部服务需求落到计划。
- `helpers.go`：Python 兼容值小工具。

### webstatic

`webstatic` 用 `go:embed` 嵌入 `static/index.html` 和 `favicon.ico`，
提供静态文件读取和嵌入式前端响应。`constants.go` 固定路径与 MIME 相关常量。

## 安装、发布与远程

### install

引擎安装主包：

- `main.go`/`installer.go`/`client.go`：入口、引擎与客户端安装流程。
- `gobundle.go`、`constants.go`、`texts.go`：Go 分发格式、常量与启动文本。
- `shortcut.go`、`desktop_*.go`：快捷方式/桌面入口。
- `deps.go`、`gates.go`、`system.go`：依赖注入、开关和真实安装原语。
- `notmigrated.go`：未迁移安装能力要明确失败。
- `win/`：Windows 安装参数、注册表、Docker、停止占用进程、内层 Setup、回滚。
- `linux/`：`.deb`、AppImage 和内层 Linux 打包。
- `*_test.go`：安装回滚、菜单、校验等真机和安全边界。

`win` 中最关键的分工：

| 文件 | 具体职责 |
|---|---|
| `args.go` | 解析安装参数、根目录 |
| `setup.go`、`setup_main.go` | 前置检查与实际安装执行 |
| `system.go`、`deps.go`、`gates.go` | 真实依赖装配与开关 |
| `stoprunning.go`、`stoprunning_windows.go` | 仅停止安装根下的 DeployFix 进程 |
| `arp.go`、`registry*.go` | 添加/撤销卸载登记与注册表项 |
| `docker*.go` | Docker Desktop 安装/启动及网络开关 |
| `payload.go`、`packaging.go` | 嵌入载荷与 Setup/ZIP 命名 |
| `launch.go`、`console*.go` | 安装完成后启动客户端/挂接控制台 |
| `cancel.go` | 安装取消边界与必须等待的安全步骤 |
| `notmigrated.go` | 明确未实现而非静默跳过 |

`linux` 中最关键的分工：`deb.go` 生成 Debian 包内部树，`appimage.go` 生成
AppImage 及 `AppRun`/desktop，`main.go` 分派 build/appimage/inspect，
`system.go` 接真实运行与 HTTP 原始操作。

安装器不能只用“进程退出 0”证明成功；文件、快捷方式、登记项和后续自检都要有证据。

### setupinstall / setupwizard

`setupinstall` 是 Inno 内层安装器的纯计划逻辑；`setupwizard` 在新版本的设置交互中处理 API Key 写入等动作，并明确闸门和降级。

### release / releaseapply

`release.go`、`publish.go`、`apt.go`、`main.go`：发行格式、发布、apt 仓库和命令入口；
`apply.go`、`update.go`：更新检查和应用；`store.go`/`system.go`：持久化和真实网络/文件；
`installer.go`：安装清单；`notmigrated.go` 登记尚未迁移操作；`artifacts` 参与产物命名。

### remote / connections / netproxy

`remote` 描述 SSH 远端与部署记录；`connections` 提取连接配置、审批/反馈；
`netproxy` 处理代理、连接闸门与网络事实。这三者不存储明文凭据。

### deps / toolchain

`deps` 由项目依赖/清单推导启动前后需要准备的东西；`toolchain` 负责
Java/Node/Go 等的版本选择、下载标识、解包类型与安装探测。工具链执行须走 `proc` 和闸门。

### packaging

`build.go`/`build_system.go` 构建发行包内容；`client.go`/
`client_system.go` 处理客户端分发包；`packaging.go` 是通用压缩/清单；
`client_access_*.go` 是平台文件权限；`notmigrated.go` 暴露尚未迁移的打包能力。
`cmd` 和 `scripts` 是实际入口。

### secrets / shellenv

`secrets` 包装 Windows Credential Manager、ACL、askpass 等凭据传递；
`shellenv` 将命令文本/argv 正确拆分并解析 Shell。两者都是高风险的“边界适配层”，不能把密钥写入命令参数或日志。

### winhost / winservice

`winhost` 提供 Windows 工具、进程、窗口、服务与内存原语；`winservice`
生成可审阅的启动/服务安装计划，真正执行高权限操作要单独获批。
`winres` 将 `.ico`/Manifest 打包成 Go 可链接的 `.syso` 资源。

### doctor

`doctor.go` 定义 Provider 及检查错误，`command.go` 输出诊断报告，
`system.go` 通过可测网络接口检查模型/Ollama。测试覆盖全部失败措辞、
网络闸门和真实注入，不会把“配置了 Provider”当成“服务已验证可用”。

## 知识与模型

### models

`models.go` 定义诊断、部署、服务和工具共享的数据形状；其余测试校验它与
Python 参考结构及黄金样本的一致性。

`llm`、`tools`、`sandbox` 和 `intake` 是当前体量最大的逻辑包。阅读时先查
文件表，不要把 `internal` 当成一个独立的“内部应用”；它是一个由多个
有明确依赖方向的可复用 Go 包组成的 module 内部目录。

### kb / kbeval

`kb` 是 SQLite 案例库、文档切片/入库、BM25/混合检索、案例收集与重建层；
`kbeval` 评价命中、可回答性和检索质量。`kb` 不擅自替沙箱做审批。
项目已知问题查询由 `tools/extras.go` 的 `KnownIssueLookup` 接入。

### llm

`llm.go`、`gateway.go`、`providers.go`：模型请求、供应商与重试/超时；
`models.go`、`presets.go`、`ollama.go`：模型列表、预设和本地模型发现；
`status.go` 是对外状态；`prompts.go`、`prompts/` 是系统提示词；
`system.go` 接真实网络。

模型输出必须通过结构化解析/工具协议，不能用正则猜回一个可信判断。

### eval / kbeval / demo

`eval` 负责评估执行、评分及指标；`demo` 内置可失败样例用来演示从接入、部署失败到修复的闭环；仅作为演示，不代替真实项目验证。

## 其他纯工具包

| 包 | 文件职责 |
|---|---|
| `assemblyguard` | 检测生产装配漏注入 nil、守卫例外表 |
| `capabilities` | 把外部事实汇总为能力清单 |
| `doctor` | 环境、Provider、Ollama 等依赖诊断与报告 |
| `golden` / `goldentest` | 黄金文件加载、规范化、测试帮助 |
| `hostpath` | 路径拼接/清理 |
| `netproxy` | 代理与网络环境 |
| `nativewindow` | 原生窗口调用 |
| `pyref` / `pytext` / `pyjson` | Python 兼容语义 |
| `ui` | 输出、审批、降级 |
| `winres` | Windows 资源生成 |

## 阅读单个 src/internal 包的固定方法

1. 文件头部与主类型：确认业务边界和输入/输出。
2. `System`/`Build`/`New`：看真实原语怎样接线。
3. 同名 `*_test.go` 和 `assembly_test.go`：看不可退让的约束。
4. 若测试引用 `src/testdata/golden/<域>`：看该域的 `cases.json` 与 `regen.py`，而不是猜 Go 输出。

