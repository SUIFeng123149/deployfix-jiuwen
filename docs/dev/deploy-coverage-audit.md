# 部署覆盖面审查（2026-12-07 · v0.56.185）

> 状态：**内容核对到 v0.56.185**（首次落地 v0.56.185）｜文档地图：[README.md](../README.md)
> **一句话：把「妙手现在能覆盖多少部署场景」按形态 / 平台 / 交付链拆开，能做的与做不到的逐条写清，供决定下一步方向。**
>
> **维护（改动时看这段）**：
> - 这是**只读审查快照**（2026-12-07，基线 v0.56.185 / HEAD e6dbb44 / 工作区干净），不是待办清单；
> - 「做不到」条目只登记，**没有进** `handoff/CURRENT.md` 的候选池（收敛规则：池子容量 3，来源仅限用户报障 / 真机缺陷 / 用户点名）；
> - 复核方式见 §9：所有计数都给了现算命令，别照抄本文的数字；
> - 正文里的 `src/...` 都是仓库相对路径；行号会漂，按符号名搜。

---

## 0. 这份文档怎么来的

- **触发**：用户 2026-12-07 原话「现在这个项目能覆盖多少部署场景，把能做到的和做不到的都如实写出来，我好看看下一步的方向」。
- **方法**：逐条对着代码 grep / 读行核对（落点写进每一条），不照抄旧文档；计数一律现算（§9）。
- **边界**：只读审查 —— 没有改代码、没有 bump 版本、没有构建、没有动 `dist/artifacts/`。

---

## 1. 一句话结论

**它现在是一个「部署 agent + 验证托底」，不是确定性的部署引擎。** 产品负责：识别形态 → 预检 → 给模型护栏与工具 → 验证 → 记结论 → 回滚 / 启停；真正敲 `docker compose up`、`kubectl apply`、`helm install` 的是模型（`src/internal/llm/prompts/system_up.txt` 教的）。这条定位决定了下面每一条「能 / 不能」。

覆盖面的大致形状：

- **7 种部署形态** × **Linux / WSL2 / 原生 Windows** 三套运行环境闭环；
- **macOS 只有源码能编**，没有任何交付物；
- **「部署后管理」（我的项目）只覆盖 compose / local 两个面**；
- **k8s / helm 的「下发」不在产品里**（模型用 `exec_command` 跑）；
- **`up` / `diagnose` 必须有可用 LLM**，没有「无 LLM 的确定性部署」档。

---

## 2. 按部署形态：能覆盖什么

> 表头五列 = 识别 / 部署动作 / 验证 / 回滚 / 部署后管理。「部署行动作」一列写的是**谁执行**：产品原语，还是模型。

| 形态 | 识别 | 部署动作 | 验证 | 回滚 | 部署后管理 |
|---|---|---|---|---|---|
| **compose** | ✅ 根目录 + 7 个常见子目录、4 种文件名（`docker-compose.yml/.yaml`、`compose.yml/.yaml`，见 `src/internal/intake/detect.go` 的 `ComposeNames` / `ComposeDirs`） | 模型跑 `compose up -d`；命令形态由 `src/internal/compose` 探测（docker compose → docker-compose → podman → nerdctl） | ✅ **30s 稳定窗口**（全 Up + 重启计数不增长 + 无 unhealthy/paused）+ 端口/HTTP（`src/internal/verify/compose.go`） | ✅ 文件恢复 + `compose down -f` + 回滚后只读核验 / 端口探测（`src/internal/rollback`） | ✅ 状态 / 日志 / 启停 / 删目录 |
| **dockerfile** | ✅ 根 + 子目录，含 `Containerfile`、`Dockerfile.dev/prod/build` | 模型跑 `docker build` + `docker run` | ✅ build → 10s 存活 → EXPOSE 端口映射 + HTTP 深探（5xx / 不可达判失败，`src/internal/verify/dockerfile.go`） | ✅ 文件恢复（镜像保留，明说） | ⚠️ 登记成 compose 面，状态 / 日志 / 启停实际跑的是 compose 命令（见 §7.3） |
| **script** | ✅ `.sh/.ps1/.bat/.cmd`，按平台选（Windows 优先 `.ps1`，`src/internal/shellenv`） | 模型按平台跑（`sh` / `powershell -File` / `cmd /c`，提示词 `system_up.txt` 有逐条写法） | ✅ 端口 / 进程；**无观测目标如实判「未验证」，不空转通过**（`verify/script.go`） | ✅ 文件恢复 + 残留提示 | ✅（归到 local 面） |
| **local** | ✅ 9 种标记：maven / gradle / node / python / go / rust / dotnet / php / make；含 `backend/`、`frontend/` 等子目录多组件（`detect.go` 的 `LocalMarkers` / `LocalSubdirs`，**仅一层**） | 模型按栈构建 + `background: true` 常驻（`src/internal/intake/steps.go` 的 `DeriveLocalSteps`） | ✅ **端口权威 + 进程双验证**；无端口且无后台进程 = 失败（`verify/script.go` 的 `VerifyLocal`） | ✅ 文件恢复 + 后台进程提示 | ✅ 状态 / 日志 / 启停（混合形态两面都算，`deployed/form.go`） |
| **systemd** | ✅ `*.service`（8 个目录，`SystemdDirs`） | 模型 `systemctl`；受权限限制时降级为按 ExecStart 后台起（提示词） | ✅ `is-active` + 端口；宿主无 systemd（WSL/容器）降级为端口探测并说明（`verify/services.go`） | ⚠️ **只给指引**，不自动 `systemctl stop`（`rollback/rollback.go`） | ❌ 不支持 |
| **helm** | ✅ Chart / kustomize / manifests（9 个目录）+ 接入期 `helm template` 渲染预检（`intake/helmrender.go`） | ⚠️ **产品没有 `helm install/upgrade` 调用**（`helmrender.go` 文件头原话），由模型 `exec_command` 下发 | ✅ release 状态 + Pod 就绪深检 + Service / Ingress / 证书 / NodePort（`verify/k8s.go` + `verify/k8sdeep.go`） | ⚠️ 只给指引（`helm uninstall` 要人做） | ❌ 不支持 |
| **k8s** | ✅ 同上（workload kind 子串匹配） | ⚠️ 同上，模型跑 `kubectl apply -k` | ✅ Pod Ready + Service 端点 / Ingress 后端 / TLS 过期 / NodePort 真探；无集群 → **「已交付、未验证」第三态**，不冒充成功（`verify/degraded.go`） | ⚠️ 只给指引 | ❌ 不支持 |
| **依赖编排**（local 专用） | ✅ 静态探测 16 类（mysql / mariadb / postgres / pgvector / mssql / oracle / redis / rabbitmq / mongo / elasticsearch / opensearch / clickhouse / kafka / minio / memcached / qdrant） | ✅ 生成 `deployfix-deps.yml` 并起容器 + 就绪探测（`src/internal/deps`） | ✅ 就绪探测 | — | — |

**一句话**：识别 7/7；验证 7/7（带降级与第三态）；**回滚真下线 3/7**（compose / dockerfile / local）；**部署后管理 2/7**（compose / local）。

> 依赖编排只在 `local` 形态启用（`intake/discover.go`）；compose 项目里的中间件算项目自己的一部分。

---

## 3. 按运行平台与交付物

| 平台 | 引擎 | 客户端 | 交付物 | 真机验收 |
|---|---|---|---|---|
| **Linux x86_64** | ✅ | ✅（浏览器档） | zip / `.deb` / AppImage / apt 源 | ✅（`.deb` 装完可跑、AppImage 免 FUSE 真跑，v0.56.87） |
| **WSL2** | ✅（interop 驱动 Windows 命令，`src/internal/winhost`） | ✅ | 与 Linux 同 | ✅ |
| **原生 Windows x86_64** | ✅ 原生引擎（P3，`src/internal/winhost` / `winservice` / `nativewindow` / `tray`） | ✅ WebView2 原生窗 + 托盘 + 三档降级（`clientshell/host.go`：Edge app → 浏览器 → 打印地址） | **Inno 向导（现行正式交付物）** + 自研 Setup（作 Inno 内层载荷）+ 客户端 zip + winget；MSI 只做壳 | ✅ 六项端到端（窗口 / local 自检 / 一键安装 / 脚本退出码 / 免提权自启 / LLM 驱动的 `up`） |
| **远程 Linux 目标** | — | — | 推 Go 引擎包（`DeployFix` + `bundle.json`，不需 Python、不解压，`src/internal/remote/bootstrap.go`） | ✅ 回环跑通（SSH → 通道 → 审批 → 验收）；**跨机未验** |
| **macOS** | ⚠️ 能交叉编译（`darwin/arm64`、`darwin/amd64` 实测 OK） | ⚠️ 无原生窗 / 托盘（`nativewindow.Supported()` 只在 Windows 为真），只能落浏览器档 | ❌ **从未构建过任何 macOS 产物**（`docs/release/client-packaging.md` 原文） | ❌ 无 |
| **Linux / Windows arm64** | ⚠️ 能编 | — | ❌ 发布脚本只出 `amd64`（`_scratch/round_batch16/blockD/build_*.sh` 全为 `GOARCH=amd64`） | ❌ |
| **Windows Server 作远程目标** | ❌ | — | — | ❌（远端通道是 POSIX 口径：`sh -c`、`chmod +x`、`/` 路径，`remote/channel.go` / `remote/bootstrap.go`；引擎包只带 `linux-x86_64` + `windows-x86_64`） |

---

## 4. 交付与安装链

- **Windows**：Inno Setup 向导（`deployfix-setup-windows-x86_64-0.56.185.exe`，85.7 MB，免管理员）、自研单文件 Setup（仍作 Inno 的内层载荷）、客户端 zip、winget 三件套、MSI 壳（文档在 `release/installer-msi.md`，**当前 `dist/artifacts/` 里没有 .msi**）。
- **Linux**：客户端 zip、`.deb`、AppImage、apt 仓库、`release/versions.json` 更新清单（`[update].manifest_url` 默认空 = 不联网检查）。
- **引擎**：单文件 Go 引擎 zip（`bundle.json` + `DeployFix` / `DeployFix.exe`），远端首推与本地 `engine-installer` 共用（`src/internal/install/gobundle.go`）。
- **当前 `dist/artifacts/`（0.56.185）实测 6 件**：engine zip / windows 客户端 zip / Inno setup exe / linux 客户端 zip / `.deb` / AppImage —— **无 macOS 产物**。

---

## 5. 已经做到的强项（不是文案，都有落点）

1. **验证「说真话」**：三态（通过 / 失败 / **确认不了**）；k8s 无工具 / 无集群时写「已交付、未验证」，`mark_done` 也带这层结论（`src/internal/verify/degraded.go` + `agent/actions.go`）；`check` 在缺 docker / systemctl / kubectl 时**不把「没查」记成「通过」**（`src/internal/checker/checker.go` 文件头三条口径，v0.56.176 订正）。
2. **回滚**：dry-run 预览 → 真恢复 → 回滚前「照相」（`before`）/ 回滚后只读核验（`check`）/ 端口探测（`probe`），分得清「还在跑」「进程在但 HTTP 不应答」「别人占了端口」（`src/internal/rollback`、`agent/rollback.go`、`web/sessionrollback.go`）。
3. **审批与护栏**：T0–T3（`config/default_config.toml` 的 `[approval]`）、`sudo`/`su` 直接拒绝（`sandbox/policy.go`）、修复尝试 3 次硬护栏、零输出 180s 看门狗、停止键真杀整棵树（`src/internal/agent` / `src/internal/proc`）。
4. **远程**：SSH + 真协议（`agent --stdio`）、本地审批裁决、`session.replay` 补发、断线重连、多目标并行（2h 上界，`cli/remote_multi.go`）。
5. **工程闸门**：75 个金标域、66 个验收程序（hermetic 49 进闸门 / host 17 单独跑）、闸门里的文档与界面守卫（含验收分档守卫）、18 个评测场景（`tests/eval/scenarios`，**不含** k8s / helm / remote / Windows）。
6. **证据**：`handoff/CURRENT.md` 的「上次全量」是 `go test` 79 包 ok / 0 FAIL（73 包无测试）；验收 hermetic **49 PASS / 0 FAIL**（`_scratch/verify_remote.log`，2026-12-05）；host 档最近一次 **62 PASS / 0 FAIL / 4 SKIP(缺前置)**（`_scratch/accept_sweep/results.tsv`）。

---

## 6. 做不到 / 未覆盖（36 条）

### A. 形态类

1. **serverless**（`serverless.yml` / `vercel.json` / `netlify.toml`）—— 显式「不支持」，只给提示（`intake/discover.go` 的 `ServerlessMarkers` 分支）。
2. **IIS / .NET Framework 服务型** —— 能读 `web.config` 与 `applicationHost.config` 给检查单与状态，**不自动改 IIS**（要管理员，站点归属不归部署目录管；`intake/iis.go` / `iisstate.go`）。
3. **Docker Swarm / docker stack、Nomad、Terraform / Ansible / Pulumi** —— 全仓 0 命中，完全没进识别面。
4. **纯静态站** —— 没有专门形态，落到 local / unknown，靠模型。
5. **compose `profiles`** —— 产品从不传 `--profile`（只在「已部署中间件」解析里认得这个选项，`deployed/middleware.go`），带 profile 的项目默认起不来。
6. **多 compose 文件（`-f a.yml -f b.yml`）** —— 只认一个文件（`intake/detect.go` 的 `FindCompose` 返回单个路径）。
7. **Ruby** —— 技术栈识别有 `Gemfile`，但 `DeriveLocalSteps` 没有 ruby 分支、`services/toolchains.toml` 也没有 ruby / make 规格 ⇒ 构建启动只能靠模型或人工。
8. **k8s / helm 的「下发」不是产品动作** —— 没有 `helm install/upgrade`、没有 `kubectl apply` 的确定性实现；成败取决于模型与提示词。

### B. 平台类

9. **macOS**：无产物、无原生窗、无托盘、无 launchd（服务机制只有 systemd-user / xdg-autostart / Windows 启动文件夹与 SCM）、无验收。
10. **arm64 交付物**：代码能编，发布脚本只出 amd64。
11. **Windows Server 作目标机**：远端通道是 POSIX 口径（见 §3）。
12. **Windows 容器模式**：只能检测并让用户切回 Linux 容器（`containerenv` 的 `windows_containers` 状态），不能部署 Windows 容器。
13. **系统级服务**：POSIX 只装**用户级**（`systemctl --user`）；`sc create` / `nssm` / 系统级 unit **只打印命令、永不代跑**（`winservice/plan.go`，D4：不提供提权 helper）。
14. **提权**：`sudo` / `su` 被策略直接拒绝（`sandbox/policy.go`）；系统包（apt 装 java 等）必须用户自己来。

### C. 验证深度

15. **LoadBalancer 外部地址不做真探**（网络策略不可控，硬探会造假红；`verify/k8sdeep.go` 只判「外部地址未分配」）。NodePort 探不通**不判失败**（只做正面证据）。
16. **TLS 只判过期与能否解析**，不做完整证书链校验（`verify/k8sdeep.go` 的 `checkTLSSecret`）。
17. **无 kubectl / helm / 集群 ⇒ 只能「已交付、未验证」**，不会替你装集群（kind 引导只给命令序列，由模型执行）。
18. **无 systemd 的 WSL / 容器 ⇒ systemd 验证降级为端口探测**。
19. **Windows 服务状态只读**，不能代建。
20. **不做常驻守望**：只有部署完那一刻的体检 + `deployfix check` 复验；没有周期检查、自动重启、告警通道（`README.md` 已知边界第 9 条、`DECISIONS` D110 明确定为定位选择）。

### D. 部署后管理

21. **「我的项目」只覆盖 compose / local 两个面**：k8s / helm / systemd 项目没有状态 / 日志 / 启停（`src/internal/deployed` 里 k8s / systemd 零命中；`Logs` 只有 compose 与 local 两条路）。
22. **回滚不卸载 k8s / helm 资源、不停 systemd unit**，只给指引（`rollback/rollback.go`）。
23. **dockerfile 项目登记成 compose 面**，状态 / 日志 / 启停跑到的是 compose 命令（见 §7.3）。

### E. 环境与依赖

24. **私有镜像仓库**：只在拉取失败时提示「`docker login <registry>`」，**不注入凭据**（`selfcheck/registryauth.go`）；git clone 那条路才有 `[git.credentials]` + keychain + GIT_ASKPASS（`intake/gitcredential.go` / `netproxy/credential.go`）。
25. **离线 / 内网**：只有 `[toolchain].offline_dir`（工具链归档）；**没有镜像离线包**（全仓无 `docker save` / `docker load`）、没有引擎与客户端的离线整包。
26. **工具链 9 种**：maven / gradle / java / node / go / python / cargo / dotnet / php；其中 **cargo / dotnet / php 只走容器兜底**（无归档），**make / ruby 没有规格**；xz / zstd 归档明确拒绝（`toolchain/system.go`）。
27. **podman / nerdctl 只覆盖「能跑」**：compose 命令能探到，但 `verify` 的重启计数写死 `docker inspect`、`dockerfile` 验证写死 `docker build/run/image inspect` ⇒ 纯 podman 机器上 dockerfile 验证必失败、compose 重启计数静默失效。
28. **镜像加速**只对容器 registry 与二进制前缀生效；`pull_policy: always` 只能靠验证时的 `--pull missing` 压一次（`verify/compose.go`）。

### F. 规模化 / 团队

29. **无多用户 / 权限 / 会话共享**（roadmap V2.3 未做）。
30. **无云资源开通**（RDS / OSS / ACR / S3 等识别 0 命中）。
31. **多目标远程部署所有目标共用同一套参数**（`--mission` / `--bootstrap` / `--bundle`）；**Web 界面只支持单目标**（`httpapi` 的 `RemoteSessionStart` 只收一个 `name`）。
32. **仓库无 CI**（`.github/` 实测不存在）。

### G. LLM 依赖

33. **`up` / `diagnose` 必须有可用 LLM**：自检的「LLM 就绪」是 BLOCK 项（`selfcheck/llm.go`），`[selfcheck].block_on_error` 默认 `true` ⇒ 直接「未进入部署循环」（`cli/run_diagnose.go` 的 `selfcheckGate`）。不进入 Agent 循环的命令（`check` / `rollback` / `report` / `replay` / `selfcheck` / `doctor` / `diag` / `gc` / `tools` / `templates`）不依赖 LLM。
34. **LLM 只支持 OpenAI 兼容 + Ollama**，Anthropic 原生不支持（`llm/presets.go` 文件头）。
35. **KB 只吃白名单仓库的 README + issue**，`docs/` 下其它文档不摄取（`README.md` 已知边界第 2 条、D107）。

### H. 发布

36. **无代码签名**（SmartScreen 会拦，`release/client-install.md`）；winget 正式渠道要 https 托管 + 管理员开 `LocalManifestFiles`；Flatpak、macOS `pkg` 未做；MSI 只做壳且不在当前交付目录。

---

## 7. 五处「说的和做的不一样」（用户看得见的假话，建议优先）

> **2026-12-08（M6）§8 的 N5 / G1 也处置了：** 新增 `[deploy].executor = "agent" | "direct"` 配置档
> （缺键 = agent，默认模板零改动），无 API key 的机器可用 `DEPLOYFIX_EXECUTOR=direct deployfix up`
> 走确定性路径：预检 → 按 intake 步骤执行 → 同一套 verify 验证 → 同一套 deployed 登记，全程零 token。
> 真机实测 compose 项目端到端通过（18099 返回 200）。G2/G3（Anthropic 原生 / KB 语料扩展）仍等条件。
>
> **2026-12-08（M3）§6 的 D1 / D2 / D3 也已处置：** k8s / helm / systemd 从「界面不支持」升级成**只读可看**
> （状态 / 日志走各自 CLI，启停对 k8s/helm 默认只给命令、systemd 用户级可代跑），回滚补上资源下线一档
> （默认只给指引、确认才执行），dockerfile 项目的状态改走 `docker ps --filter label=...` 不跑 compose。
> 真集群 / 真 systemd 端的端到端**未验**（本机没有 kind 与用户单元）。
>
> **2026-12-08（M2 + M5）§6 的 A5 / A6 / A7 / E3 / A1 / A4 / C2 也已处置：**
> compose profiles 与多 `-f` 走同一个 `compose.Invocation`（verify 三条命令同 argv，多文件才设 `COMPOSE_FILE`）；
> Ruby 有了本地步骤推导（端口取不到不猜）；工具链补 ruby/make 的容器兜底、php 换 8.3.37、cargo 明确不许愿；
> serverless 改成「不做 + 三条出路」、纯静态站按 local 起静态服务器、TLS 补链校验（确认不了仍是三态）。
> 判据与真机证据见 [deploy-coverage-plan.md](deploy-coverage-plan.md) §9 的 A5/A6/A7/E3/A1/A4/C2 行。
> 仍**没有**覆盖的：B 系列（macOS / arm64 / Windows Server 目标，需真机）、M3（部署后管理扩面）、
> M6（无 LLM 的确定性部署档）、A5 的「用户选 profile」产品面。
>
> **2026-12-08（M1）§6 的 E1（私有镜像凭据）/ E2（离线镜像包）/ E4 那一族（容器后端写死 docker）也已处置：**
> 容器后端抽成 `internal/containercli`（podman / nerdctl 真按各自 CLI 造命令，nerdctl 的 compose ps 降级
> 并如实说明）；私有仓库凭据只存引用、一次性 `DOCKER_CONFIG` 用完即删；离线镜像包命中就不联网。
> 判据与真机证据见 [deploy-coverage-plan.md](deploy-coverage-plan.md) §9 的 P4′ / E1 / E2 / E5 行。
> 仍**没有**覆盖的：真私有 registry 上的端到端（本机无此环境，已登记为 host 档待验）、`deps` 包的 compose
> 命令尚未改走新抽象（那张卡没点名）。
>
> **2026-12-08（M0）五处全部处置完毕**：① ② ③ ④ ⑤ 的修法、判据与真机证据见
> [deploy-coverage-plan.md](deploy-coverage-plan.md) §9 进度跟踪表的 P1–P5 行（每条都带判据名）。
> 下表保留**审查当时**的现象与落点（它记录的是修之前的事实），不改成「已修」以免丢掉现场。

| # | 现象 | 落点 | 影响 |
|---|---|---|---|
| 1 | **原生 Windows 上能力表自报 `local=false`、`script=false`** | `src/internal/capabilities/forms.go:37`（`platformLocal` 只认 linux / darwin / WSL），而 P3 真机验收写了「local 工程通过部署前自检」「LLM 驱动的 `up`（local 形态）在原生 Windows 上真实部署成功」 | 远端能力矩阵会据此告诉用户「这台 Windows 不支持本地形态」 |
| 2 | **README 环境要求仍写「Windows 请在 WSL2 运行」** | `README.md:85` | 原生 Windows 引擎 / 客户端 / 安装器早就是正式交付物，文档在劝退用户 |
| 3 | **k8s / helm / dockerfile 在「我的项目」里被折成 `form=compose`** | `src/internal/web/backfill.go:574-578`（`containerForms`）+ `:372-375`（`form := local` / `compose`） | 对这些项目，状态 / 日志 / 启停跑的是 compose 命令：没意义，且不会明说「这一档不支持管理」 |
| 4 | **compose 重启计数写死 `docker inspect`；dockerfile 验证写死 `docker build/run/image inspect`** | `src/internal/verify/compose.go:143`、`src/internal/verify/dockerfile.go:80/107/122` | 纯 podman / nerdctl 机器上：前者静默失效，后者直接失败，而能力表说 dockerfile 可用 |
| 5 | **`check --init --ci` 生成的 GitHub Actions 模板还是 Python 时代口径** | `src/internal/checker/checker.go:105`（`pip install git+https://github.com/your-org/deployfix.git` + `deployfix check .`） | 照它跑在 `ubuntu-latest` 上装不到 Go 版 |

---

## 8. 下一步方向候选（供挑选，**都没进 CURRENT 池子**）

> 每条都按仓库的准入格式写：终点判据（跑什么、看到什么算完）+「不做会怎样」+ 成本。

| # | 方向 | 终点判据 | 不做会怎样 | 成本 |
|---|---|---|---|---|
| 1 | **修 §7 的五处口径** | 原生 Windows 上 `/api/v1/capabilities` 的 `forms.local/script=true`；podman-only 机器上 dockerfile 验证与 compose 重启计数给出真实结论；生成的 CI 模板在 ubuntu-latest 上能装到 Go 版并跑通 | 用户被告知「不支持」而实际支持；podman 用户拿到假绿 / 假红；新项目照模板建 CI 直接坏 | 小（1 轮） |
| 2 | **「我的项目」扩到 k8s / helm / systemd** | 部署一个 helm 项目后，卡片能显示 release / Pod 状态、拉 `helm` / `kubectl logs`、停止 / 重启给真实结论；三档各自有明确「支持 / 不支持」，而不是折成 compose | k8s 项目部署完只能回 CLI；界面上的绿点没有意义 | 中（3–5 天） |
| 3 | **macOS 交付物 + 最小可用面** | 在 mac 上构建出 zip、双击能起（浏览器档即可）、跑一次 `up` 到端口验证通过；`launchd` 只做「检测 + 提示」也算过 | mac 用户只能源码跑，产品等于不覆盖 macOS | 中（需一台 mac） |
| 4 | **组合形态：compose profiles / 多 `-f` / 多 compose 文件** | 带 `profiles:` 的项目能按用户选的 profile 起；`-f a.yml -f b.yml` 能原样带上；不再每次让模型手改命令行 | 这类项目每次都要模型现场拼命令，成功率靠运气 | 中（识别 + 自检 + 验证三处同改） |
| 5 | **无 LLM 的确定性部署档（`up --no-llm`）** | 没有 API key 的机器上，`up --no-llm` 对 compose / local 能完成「预检 → 起服务 → 验证 → 登记」，失败只报事实不猜 | 没 key 的用户完全用不了 `up`，只能 `check` | 中大（要新开一条规则执行路径） |

**如果只做一件：第 1 条** —— 全是「说的和做的不一样」，修完用户立刻少踩坑，且不动架构。

---

## 9. 怎么复核这份文档

计数一律现算，别照抄：

~~~bash
# 金标域（有 snapshot.json 的目录数；2026-12-07 实测 76）
cd src && for d in testdata/golden/*/; do [ -f "$d/snapshot.json" ] && echo x; done | wc -l

# 验收程序（go list 实测；2026-12-07 实测 66，其中 hermetic 49 / host 17）
cd src && go list ./acceptance/... | wc -l
cd src && grep -h 'const acceptTier' acceptance/*/tier.go acceptance/*/*/tier.go | sort | uniq -c

# 评测场景（2026-12-07 实测 18）
ls -d tests/eval/scenarios/*/ | wc -l
~~~

其余判据：读对应源码的文件头注释（本项目把「为什么这么做」写在文件头），以及 `handoff/CURRENT.md` 的「已关闭 / 不做 / 等条件」表 —— 那里已经写明**不做**的项（常驻守望、本地会话命令列表等），别把本文的「做不到」误读成新的待办。

---

## 10. 与既有文档的关系

| 想知道 | 读哪份 |
|---|---|
| 支持哪些形态（用户视角） | `README.md` 的「支持的部署形态」与「已知边界」 |
| 部署方式怎么选（auto / container / local） | `use/deploy-mode.md` |
| 本地形态怎么用 | `use/local-deploy.md` |
| 云原生验证判据与边界 | `README.md` 已知边界第 5 条 + `verify/k8s*.go` 文件头 |
| 远程链路与真机验收 | `remote/remote-deploy.md`、`remote/remote-accept.md` |
| 发布/安装形态 | `release/client-install.md`、`release/installer-inno.md`、`release/installer-msi.md` |
| 交付面审计（三面） | `dev/delivery-audit.md` |

> 本文与 `dev/delivery-audit.md` 的分工：后者回答「一次部署到底交付了什么、三面各有没有证据」；本文回答「产品能在哪些场景里做这件事，以及明确做不到哪些」。
>
> **下一步怎么施工**：见 [deploy-coverage-plan.md](deploy-coverage-plan.md) —— 它把本文的 36 条 + 5 处口径拆成 M0–M7 八批、26 张施工卡（落点 / 做法 / 判据 / 边界 / 停手条件），并写明哪些**明确不做**。每批完成后请回填本文对应条目（❌ → ✅ + 一句证据）。
