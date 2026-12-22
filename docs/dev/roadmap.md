# 妙手（DeployFix）路线图与阶段定义

> 状态：**内容核对到 v0.56.187**（首次落地 未标注）｜文档地图：[README.md](../README.md)
> **一句话：一行一个版本的账本（当时做了什么、为什么、验收证据）+ 顶部「当前阶段状态」；只查不改正文。**
>
> **维护（改动时看这段）**：
> - ⚠ **本账本按设计不改历史行**：里面的 `core/agent.py` / 缺 `src/` 前缀的 `internal/xxx` 是**当时的事实**（"当年为什么这么写"正是这份文档的价值）；
> - **换算规则（读任何一行时套用）**：`internal/xxx` ⇒ `src/internal/xxx`；`testdata/golden/` ⇒ `src/testdata/golden/`；`src/deployfix/xxx.py` ⇒ `python-reference/src/deployfix/xxx.py`（按需解包）；
> - ⚠ 金标机制那一行起的描述已换代（`regen.py` / `tests/test_go_golden.py` 退役）⇒ 现行见 [golden-snapshots.md](golden-snapshots.md)；
> - **加新版本**：插一行在本节下方，格式 = 现象 → 定位到的文件/函数 → 修法 → 回归与真机证据；版本号与 `git tag` 同步；
> - 逐版施工细节在 [archive/go-architecture-history.md](../archive/go-architecture-history.md)（§13.1–§13.63）；要查**现在**代码在哪看 [onboarding.md](onboarding.md) §4。

## 怎么读这份文档（约 480KB / 294 行，别通读）

1. **先看下面的「当前阶段状态」** —— 就是最近一个版本干了什么；
2. **想找某功能是哪版做的**：直接搜索关键词（`Ctrl-F`），命中后读那一行的"起因 → 做了什么 → 验收证据"；
3. **想知道还没做什么**：看 [client-roadmap.md](client-roadmap.md) 各阶段的「仍未做」（本文是**已完成的账本**，不是待办池）；
4. **每行的读法**：`起因（用户报的 / 我发现的） → 定位到的文件与函数 → 修法 → 回归测试与真机证据`。
   验收口径一律是"真产物 / 真进程 / 真接口"，没有真机证据的会明写"未做"。

### 版本索引（按主题，方便直接跳转搜索）

| 想找什么 | 搜这些关键词 | 大致版本段 |
|---|---|---|
| 部署形态与识别（compose / local / helm…） | `compose` `local 形态` `deploy_detect` `部署方式开关` | v0.2–v0.10、v0.44.0 |
| 排障与验证（护栏 / 审批 / 快照 / 回滚） | `护栏` `审批` `快照` `verify` `排障能力` | v0.3–v0.9、v0.46.0 |
| 知识库与案例沉淀 | `KB` `kb sync` `BM25` `向量` `案例` | v0.5–v0.13 |
| 引擎协议化与远程 | `协议 v1` `remote` `agent bootstrap` `bootstrap` | v0.13.0、v0.19–v0.21 |
| 客户端化（壳 / 产物 / 安装 / 更新） | `客户端壳` `PyInstaller` `Setup.exe` `更新通道` `自动替换` | v0.15–v0.18、v0.34–v0.37 |
| 三平台客户端（Linux / macOS 状态） | `Linux 客户端` `.deb` `AppImage` `macOS` | v0.32–v0.38（macOS 仍**未做**） |
| apt 仓库 / winget | `apt` `release_repo` `winget` | v0.37–v0.38 |
| 界面与设置（主题 / 设置页 / 自然语言入口） | `主题` `设置页` `自然语言入口` `先问清楚` | v0.40–v0.43 |
| 部署后管理 / 存储位置 / 产物命名 | `部署后管理` `存储位置` `产物命名` `start_cmds` | v0.56.42–v0.56.47 |
| 会话流程排障（启动重复 / 命令形态 / 端口归属） | `start_cmds` `plan_command` `port_owners` `端口占用者` | v0.56.47 |
| 文档体系（地图 / 守卫测试） | `文档地图` `守卫` `docs/README` | v0.56.45 |

## 当前阶段状态：**v0.56.187（参赛版安装器变体 + 内层载荷构建脚本入库 + 版本号三处同步）**

**起因**：用户 m02387「做完发包」+ m02389「发完包顺带替换本机已有的本版」。但仓库里**只有普通版安装器**，
参赛版（`妙手（DeployFix）参赛版`）那两套 exe 是手工打出来的、不可复现；内层 `DeployFix-Setup.exe`
也只有 `_scratch/build_setup_release.sh`（写死另一个仓库 `/mnt/d/.new_project/deployfix`）能编。

**做了什么**：

- `src/packaging/inno/deployfix-jiuwen.iss`（新）：变体脚本，只换 `AppId` / `AppName` / `DefaultDirName` /
  `UninstallFilesDir` / `OutputBaseFilename`；`InnerParams()` 与普通版**逐字相同**；
- `src/packaging/inno/variant/`（新）：`DeployFix-Jiuwen.vbs` / `.cmd` / `DeployFix-Jiuwen-Setup.cmd` ——
  三件都是 ASCII-only，唯一职责是把 `DEPLOYFIX_HOME` 设成 `%LOCALAPPDATA%\DeployFix-Jiuwen-data` 再转发；
- `src/scripts/build-inno.sh`：新增 `--variant normal|jiuwen`（只切 `.iss` 与产物名）；
- `src/scripts/build-setup.sh`（新）：仓库内的内层载荷构建，产出 `DeployFix-Setup.exe` + `deployfix-setup-linux`，
  编完清 `payload/` 里的 zip（否则下一次编会嵌错载荷）；
- 版本号 `0.56.186 → 0.56.187`：`pyproject.toml:3` + `src/internal/webstatic/static/index.html` 的 `UI_VERSION` +
  `src/internal/webstatic/constants.go` 的 `IndexSHA256` + `src/testdata/golden/webstatic/{expected,snapshot}.json`
  （`IndexBytes = 396638` 未变，因为 `0.56.186`→`0.56.187` 等长）。

**为什么数据根搬到 `%LOCALAPPDATA%`**：旧参赛版把数据放 `{app}\data`，而内层覆盖安装会 `RemoveAll` 整个安装根
（`src/internal/install/client.go:511`）⇒ 每次升级演示数据全丢。`DEPLOYFIX_HOME` 是唯一的外部覆盖方式
（`src/internal/install/client.go:102-105`，**没有任何命令行开关**）。
**为什么不改写内层 `DeployFix.vbs`**：`install.json` 逐文件记 sha256，`ClientStatus` 会比对
（`src/internal/install/client.go:1194`），改写会被报成「有文件与安装时不一致」⇒ 变体**铺新文件**。

**真机证据（2026-12-16）**：两版都装到临时根后 `status` 对照 —— 参赛版「暂无会话」、普通版列出 10 条真实会话
⇒ 数据隔离成立；`install.json` 里 `data_dir` 分别是 `…/AppData/Local/DeployFix-Jiuwen-data` 与 `C:/Users/22768/.deployfix`。
重装本机两套为 0.56.187 后，参赛版数据根下 `engine/` / `webview2/` / `sessions.db` 自动生成。

**回归**：`go build ./...` rc 0；`go test ./internal/install/` ok；`go test ./internal/webstatic/` ok；
`gofmt -l internal cmd` 空；`make_snapshots.py --check` = `SNAPSHOT_VERDICT=OK（75 个域）`。

**边界（如实登记）**：

- `go test ./internal/web/` 在本机 **FAIL**（`TestGoldenAsk` / `TestGoldenWebAPI` / `TestSessionDirFromLogHint`）——
  `<HOME>` 归一化没生效，`got` 是 `C:\Users\22768/empty`、`want` 是 `<HOME>/empty`。
  **与本轮改动无关**：在 `628f4e6` 的干净 worktree（`git worktree add --detach`）上同样三条 FAIL；
- `core.autocrlf=true` 让新 worktree 检出 CRLF 的 `index.html`（403819 字节），会打红 `TestRootServesTheEmbeddedIndex`
  —— 本仓库的 `index.html` 是**以 LF 形式入库**的，新 worktree 要先转回 LF 才能跑这条；
- 参赛版旧的 `{app}\data`（17 MB 演示数据）在事故中被卸载删掉，重建为空库。

---

## 当前阶段状态：**M6 完成（无 LLM 的确定性部署档 `executor=direct`）**

**起因**：按 docs/dev/deploy-coverage-plan.md §4.7 的 N5 —— 没有 API key 的机器今天完全用不了 `up`
（LLM 未配置是 BLOCK，自检闸门直接拦住）。这一批补一条**不消耗 token 的执行路径**。

**为什么不是命令行开关**：命令树是冻结契约（根 32 subs / 214 参数 / `testdata/command_tree.json`），
加 `--no-llm` 会打红四个金标 ⇒ 只能走配置 + 环境变量：

- `[deploy].executor = "agent" | "direct"`（**缺键 = agent**，默认模板一个字节没改）；
- `DEPLOYFIX_EXECUTOR=direct` 临时覆盖（优先级最高）；写错的值**响亮报错**并回落 agent。

**防分叉（卡里点名的停手条件）**：

- 新增 `internal/intake/execsteps.go` 的 `DeriveExecSteps` —— **可执行步骤的唯一推导点**
  （compose 走 `compose.Invocation`、script 走 `shellenv.ScriptArgv`、local 复用 `nodePM`/`pyPM`/
  `findPythonEntry`/`makeRunTarget`）；推导不出**唯一** argv 的地方一律如实回错（maven/gradle 的
  `target/*.jar`、静态站端口）。
- `internal/directexec` **一条命令都不拼**：源码守卫 `TestDirectExecPackageAssemblesNoCommands`
  钉住本包源码里不许出现 `"docker"` / `"compose"` / `"npm"` 这类命令字面量。
- 验证与登记**与 Agent 路径同一套**：`verify` 的三个策略 + `deployed.Register`，本层一个判据都不另写。

**连接点**：`runDiagnose` 的第 ⑩ 步（自检闸门）之后、⑪（起会话）之前 —— 上面十步两条路完全共用。
**默认档逐字节不变**：只在 `executor == direct` 且 `mission == bringup` 时返回。

**顺带修的一个真阻塞**：自检第 9 段「LLM 就绪」在无 key 机器上是 BLOCK，`block_on_error` 默认 true ⇒
用户**根本进不到部署**，卡上「无 key 机器能部署」达不到。修法：`selfcheck.Options.SkipLLM`，
**零值 = 老行为**，仅 direct 档置真。

**真机端到端（本机实测，无 API key）**：

```text
DEPLOYFIX_EXECUTOR=direct deployfix up D:\tmp\df-direct --yes
  → 部署前自检 9 通过 / 0 阻断
  → 开始部署（确定性执行档，不调用模型、不消耗 token）：形态 = compose
  → ✓ 第 1/1 步：起容器（docker compose -f ... up -d）
  → [✓] compose 服务运行: 1 服务 / [✓] 端口 18099 监听中
  → ✓ 检查通过 / ✓ 已登记到「我的项目」
curl 127.0.0.1:18099 → 200
```

**判据**：`directexec` 8 条 + `intake` 9 条 + `config` 4 条 + `cli` 5 条（全部 hermetic 假件）；
挖空 6 处（失败即停 / 不猜 / 默认档 / 连接点 / 防分叉守卫 / SkipLLM）全部变红。
闸门 `GATE_VERDICT=PASS`。

**边界**：只覆盖 compose / local / script 三形态；不做排障（失败只报事实 + 指向 `diagnose`）；
local 依赖编排与部署预检表不走；`cli.InjectionPointCount` 121 → 122（新增 `DirectRun`）。

---


## 当前阶段状态：**M3 完成（部署后管理扩面：k8s / helm / systemd 只读面 + 回滚补卸 + dockerfile 面）**

**起因**：按 docs/dev/deploy-coverage-plan.md 的推荐顺序，M3 是「部署完不必回 CLI」。M0 的 P3 已经把
k8s/helm/dockerfile 从「假装 compose」改成「明说不支持」；这一批把其中**能只读看的部分**做出来，
同时把回滚的资源下线补齐。

**D1 我的项目支持 k8s / helm / systemd**（新增 `deployed/backend.go`）：

- k8s：`kubectl get pods -n <ns> --no-headers`（状态）/ `kubectl logs`（日志）；
- helm：`helm list -A --output json` 定位 release → `kubectl get pods` / `kubectl logs`；
- systemd：`systemctl --user is-active`（状态）/ `journalctl --user -u`（日志）；
- **启停边界**：k8s/helm 的 Start/Stop **默认不代跑**（返回可复制命令 + `destructive` +
  `requires_confirmation`，runner 调用 **0 次**）；systemd 用户级单元可 `systemctl --user start|stop`；
- 三态纪律：工具缺失 / 集群不可达 / 静态发现不到目标，一律「确认不了」，绝不回「已停止」。
- `ManageFaces` 一个字未改（k8s/helm/systemd 仍 `FaceNone`）—— 新分流插在 `unsupportedFace` 之前。

**D2 回滚补卸**（新增 `agent/rollback_offline.go` + `rollback/facts.go`）：

- `RollbackOptions{Confirm, Facts}`；`PerformRollback` 变成薄包装（**签名未动** ⇒ 15 条 `rollback_*` 金标逐字节不变）。
- 纯函数 `PlanRollbackOffline(deployMethod, facts)`：k8s `kubectl delete -f <文件>` / helm
  `helm uninstall <release> -n <ns>` / systemd `systemctl --user stop <unit>`（系统级**只印不跑**）。
- **默认仍是「只给指引」**；界面 `POST /rollback` 走新增的 `PerformConfirmed`（该路由本就强制 `confirm:true`），
  CLI 那条仍只给指引（命令树冻结、没有 `--confirm`）。

**D3 dockerfile 独立面**（新增 `deployed/dockerfileface.go`）：

- `form=dockerfile` 的 Status 走 `docker ps -a --filter label=com.docker.compose.project=<项目名>`，
  **绝不跑 compose**；项目名与 web 注入侧同一函数同一标签；算不出名字 ⇒「确认不了」且一次 docker 都不问。
- Start/Stop/Logs 仍是「不支持在界面管理，请用 CLI」（改 `ManageFaces` 会打红两个既有测试，超出该卡价值）。

**判据与反证**：

- D1：`backend_internal_test.go` 14 条表驱动，假 runner 断言 argv 逐字。反证三连：`BackendKind` 挖空 ⇒ 6 条红；
  k8s Stop 改成代跑 `kubectl delete` ⇒ 那条红；工具缺失折成 `stopped` ⇒ 三态那条红。
- D2：12 条（未确认 ⇒ runner 0 次；确认 ⇒ 真跑；系统级只印不跑）。反证：删 `if !opts.Confirm` 闸门 ⇒ 3 子例红。
- D3：7 条。反证：删 Status 里的 dockerfile 分流 / 改用 `docker compose ps` / 「算不出就瞎筛」各一次红。
- 金标：**零变更**（默认档输出一字未改）。闸门 `GATE_VERDICT=PASS`。

**边界**：真集群 / 真宿主上的端到端属 `acceptance` host 档，本机没有 kind 集群与 systemd 用户单元 ⇒ **未验**；
helm release 名只能从 chart 目录名推断（登记表 22 格冻结，没有 release 字段），推断不出就「确认不了」。

---


## 当前阶段状态：**M2 + M5 完成（组合形态与工具链补齐 + 形态小口子，无 bump）**

**起因**：按 docs/dev/deploy-coverage-plan.md 的推荐顺序，M0 → M1 之后并行做 M2（组合形态 A5/A6/A7/E3）
与 M5（形态与验证深度的小口子 A1/A4/C2）。两批都是「让今天会失败或被误判的形态说真话」。

**M2 · A5 compose profiles**：

- 新增 `compose.Discover()`（compose 工程**唯一**解析器：主文件 / 多文件 / 服务级 profiles），
  `compose.Invocation{Argv, Env}` 纯函数层；`WithFile` 一个字没动。
- 真实 compose 实测「顶层 `profiles:` 不被允许」⇒ 以 `services.<svc>.profiles` 为归属准据。
- `verify` 的 up / ps --format / ps -q **三条命令走同一份** profile argv（只加一条就红）；
  `docker inspect` 不传 `--profile`（不是 compose 子命令）。

**M2 · A6 多 compose 文件**：

- `verify.Deps` 加三条约缝（`RunWithEnv` / `EnvOf` / `ComposeDiscovery`），**`RunFunc` 签名一字未改**。
- 只有**确实多文件**时才设 `COMPOSE_FILE`（单文件不设 ⇒ argv/env 与今天逐字节相同）。
- 只认 compose 自己会加载的四份 override 文件；自定义名不收（多带一份用户没打算带的比少带更危险）。

**M2 · A7 Ruby**：`intake/steps.go` 加 ruby 分支（rails / rack 两支），端口从 `config/puma.rb` 与 `.env` 的
`PORT` 取、**取不到不猜**；`NEED_MAP` 加 ruby；不给 ruby 加 T2 归档（官方只发源码包）。

**M2 · E3 工具链补齐**：`toolchains.toml` 补 `[ruby]` / `[make]` 两段（均 `urls=[]`，只给 T3 容器兜底、
不许愿）；php 8.3.36-1 已 404 ⇒ 换 8.3.37（真下载 34,336,253 B、解包 `php.exe -v` = PHP 8.3.37）；
dotnet 8.0.404 真机解包验 `--version` / `--list-sdks`；**cargo 维持容器兜底**（rustup-init 只装 rustup
本体、拿不到 cargo+rustc，`TestCargoStaysContainerOnlyByDesign` 钉住「不许填 urls」）。

**M5 · A1 serverless 提示**：改成「妙手不做 serverless 部署」+ 三条出路（平台 CLI / 静态站按 local /
有 compose 或 Dockerfile 就交容器形态）。**不做形态**。

**M5 · A4 纯静态站**：local 步骤推导加一支（`python -m http.server` / `npx serve`，端口仍是「不猜」）；
识别复用已有的 `ListDir(entries)` ⇒ **零额外读盘**，detect 金标的 calls 台账零变化；静态站仍记作 local。

**M5 · C2 TLS 证书链**：`checkTLSSecret` 补链校验（`CheckSignatureFrom` 逐级验到根）；断链 / 验不过 /
根池拿不到一律「确认不了」（三态，不判失败 —— 自签与私有 CA 是正常部署形态）；bundle 入口用环境变量
`DEPLOYFIX_VERIFY_CA_BUNDLE`（**不加 `--ca`**：命令树是冻结契约）。

**判据与证据**：

- 新增验收 `acceptance/m2compose`（hermetic）`ACCEPT_RESULT=PASS`：16 条，含「两个真应用层调的是同一个纯函数」。
- 反证：profile 只加在 up 上 ⇒ 红；`COMPOSE_FILE` 无条件设 ⇒ 单文件那条红；挖空 `RubyPort` ⇒ 8 条红；
  挖 `chainVerdict` ⇒ 3 条红；`Backend.Build` 回退 docker ⇒ podman 三条红。
- 金标变更（有意契约）：`toolchain` 21 条（新增 ruby/make 两条 spec 与 NEED_MAP）、`services` 的
  `toolchains.toml` sha256、`detect` 的 `LOCAL_MARKERS`（加 ruby）与 `pp_local_serverless` 文案。
- 闸门：`bash src/scripts/verify.sh` ⇒ `GATE_VERDICT=PASS`。

**边界**：A5 的「用户选 profile」产品面未接（`composeSelectedProfiles` 恒 nil = 今天行为；要接只改那两个函数）；
B 系列（macOS / arm64 / Windows Server）与 M3 / M6 未做。

---


## 当前阶段状态：**M1 完成（容器后端抽象 + 私有镜像凭据 + 离线镜像包，无 bump）**

**起因**：按 docs/dev/deploy-coverage-plan.md 的推荐顺序 M0 → M1。M1 是把「怎么跟容器运行时说话」收进一个包，
并在它之上补两块企业内网能力（私有仓库凭据、离线镜像包）。

**P4′ 容器后端 API**（新增 `src/internal/containercli`）：

- `Backend{Name, ComposeArgv}` + 一组 argv 构造器（`InspectFormat` / `Build` / `Run` / `Rm` / `Images` / `Ps` /
  `PullImage` / `Tag` / `ImageInspect` / `Command`），**纯函数零执行** —— 执行仍走各层的注入原语，子进程闸门不动。
- `verify.Deps.Container` 可空缝：nil ⇒ `containercli.Default()` = 改造前那几条 `docker …` 字面量，
  **逐字节相同**（金标 `compose` / `dockerfile` 域的 `calls` 一个字节没动）；生产装配接真实后端。
- nerdctl 的坑（卡里点名）：`docker compose ps --format "{{.State}}"` 的模板它不认 ⇒ `ComposePsFormat`
  降级成 `nerdctl ps -a` 并返回一句如实说明，调用方必须带给用户。
- `selfcheck` 也接上了这条缝（拉镜像 / `docker load` / `tag` / `image inspect` 在 podman / nerdctl 机器上才走得通）。

**E1 私有镜像仓库凭据**（新增 `src/internal/selfcheck/registrycreds.go`）：

- 配置 `[registry.credentials."<host>"]` 只存**引用**（`env:NAME` / `keychain:deployfix/registry/<host>`）。
- 拉取前摊成一次性 `DOCKER_CONFIG`（0700 目录 + 0600 `config.json`），**一次调用后删除**；
  令牌不进 argv、不进环境变量的值、不进日志（输出过 `maskPullOutput` 脱敏）。
- 失败文案沿用 `registryauth.go` 的话术，但明确「已尝试用配置里的凭据」；`docker login` 作为手动兜底保留。

**E2 离线镜像包**（新增 `src/internal/selfcheck/offlineimages.go`）：

- 配置 `[mirror].offline_images_dir`。拉取前找 `<镜像短名>[-<tag>].tar`（也认 `docker save` 的默认名），
  命中 ⇒ `docker load -i` + 打回原引用（与「加速源拉完打回原标签」同一形状）；未命中才走现有联网链。
- 三种形态**分开说**：空目录 = 没启用（继续联网）、空文件 = 坏包（如实报错）、非空文件 = 命中；
  坏包**不许**静默回落联网（离线环境里「偷偷联网」会把坏包伪装成网络问题）。

**E5 边界写进文档**：`README.md` 已知边界第 11 条。

**判据与证据**：

- `go test ./internal/containercli ./internal/verify ./internal/selfcheck ./internal/config` 双平台（Linux 全绿；
  Windows 只剩既有的路径分隔符金标差异，改动前就有）。
- 反证：把 `Backend.Build` 挖空成永远 docker 字面量 ⇒ podman 那三条测试全红；删 `defer Cleanup()` ⇒ 临时
  `DOCKER_CONFIG` 残留被抓住；令牌塞进 argv / 摘掉 `maskPullOutput` ⇒ 各自变红；离线包命中后不 return ⇒ 变红。
- **真机验收** `acceptance/m1containers`（host 档）：①–③ 容器后端归一与 argv（docker 逐字节 / podman / nerdctl
  降级）全 PASS；④ 空配置不造凭据 PASS；⑤ 离线包三种形态 PASS；⑥ 真 docker 往返
  （`docker save` → `rmi` → 离线目录 `PullImage` 装回 → 镜像真的回来）PASS。本机无 podman ⇒ 那一条自报 SKIP。
- 金标变更：`config` 域三处（`default_toml_bytes` 9224→10454、`default_toml_sha256`、`defaults_canon` 新增
  `mirror.offline_images_dir` 与顶层 `registry.credentials`）—— 有意契约变更，已重算快照。

**闸门**：`bash src/scripts/verify.sh` ⇒ `GATE_VERDICT=PASS`（gofmt / vet×2 / windows build / go test 全绿 /
`SNAPSHOT_VERDICT=OK 75 个域`）。

**边界**：不发行（只做默认档）；`deps` 包的 compose 命令尚未改走 `containercli`（那张卡没点名，另议）；
E1 的真私有仓库那一条需要一台带私有 registry 的机器（本机没有，已在卡里登记为 host 档待验）。

---


## 当前阶段状态：**M0 完成（deploy-coverage-plan 批次 M0，无 bump）**

**起因**：用户 2026-12-07 要求「按 docs/dev/deploy-coverage-plan.md 逐步推进，每一步确认后再下一部分」。M0 = 口径对账（审查文档 §7 的五处「说的和做的不一样」+ 一处可选 CI）。

**五处口径逐条修完（P1–P5）**：

- **P1 原生 Windows 能力表**（`src/internal/capabilities/forms.go`）：`platformLocal` 追加「原生 Windows」，于是 `forms.script` 报 true；`local` 仍要 `platformLocal && toolchainUsable`（工具链全 `kind=none` 时依旧 false）。金标 `capabilities` 两处 `forms.script` false→true，已在 `docs/dev/golden-snapshots.md` §10 署名。判据 `TestFormsWindowsNativeIsPlatformLocal`（把修复挖空立刻红）。
- **P1b 能力矩阵两格误读**（`src/internal/connections/merge.go`）：旧实现读 `host["systemd"]` / `host["kubectl"]`，而生产能力表把服务管理器放在顶层 `services`、kubectl 在 `forms.k8s` ⇒ 两格永远取不到（Windows 目标明明有 SCM 也报 no；「装了 helm 就算能 k8s」）。改成 `anyTrue(...)` 多证据合成三态，老形状仍作兜底。判据 `TestCapabilityDimensionsReadsProductionShape`（5 条表驱动，挖掉 `windows_scm` 或改回 `forms.helm` 都会红）。
- **P2 README 环境要求**：改成「Windows 原生（推荐）/ WSL2 都支持」，并链到 `docs/ops/windows.md` 的六项真机验收。
- **P3 登记形态**（`src/internal/web/backfill.go` + 新增 `src/internal/deployed/manage.go`）：写入侧按 `deploy_method` 写真实值（compose/dockerfile/helm/k8s/systemd/local），**只扩 `form` 取值、不动 22 格**；读取侧新增 `ManageFaces(form) → containers/local/none`，k8s/helm/dockerfile/systemd 在 Status/Logs/Start/Stop 里明说「这一档不支持在界面管理，请用 CLI」，**绝不跑 compose 命令**。判据 `TestManageFacesMapping` / `TestUnsupportedFormsNeverRunCompose`（假 runner 调用次数必须为 0）/ `TestRegisteredFormWritesRealDeployMethod`。金标 `backfill/k8s_method_is_container_form` 的 `form` compose→k8s。
- **P4 容器后端**（新增 `src/internal/compose/backend.go` + `verify.Deps.ContainerBackend` 可空缝）：`RestartCountsOf` 起 `docker inspect` 前先问后端；非 docker 时**如实降级**（`重启计数：本机后端是 podman，未取重启计数…`），一次 `docker inspect` 都不起，**不静默当 0**；dockerfile 验证在非 docker 后端下补一句说明但不改命令（换命令是 M1）。空缝 = 逐字节走老路 ⇒ 金标零变更。判据 `TestRestartCountsDegradesOnNonDockerBackend` 等 7 条。
- **P5 CI 模板**（`src/internal/checker/checker.go`）：`CITemplate` 从 Python 口径换成 Go 口径（2680 B：`actions/checkout` → `actions/setup-go` → `go build ./cmd/deployfix-client` → `./deployfix check .`），并保留「按你的部署方式改写启动步骤」那段；模板里两条取得二进制路径（源码构建 / release 下载）都写进注释。判据 `TestCITemplateIsAValidGoEraWorkflow`（真 YAML 解析 + 真 `go build`）+ `TestOtherConstantsAreByteIdentical`（其余常量逐字节冻结）。金标 `checker` 两处已署名变更。

**本轮新增的仓库内设施**：

- `src/scripts/make_snapshots.py` —— 金标指纹重算（本仓库是独立派生仓库、没有工作区 `_scratch/`，原先入口不可用）；`--check` 供闸门用。
- `src/scripts/verify.sh` —— 提交闸门：gofmt / `go vet`×2（linux+windows）/ `GOOS=windows go build` / `go test ./... -count=1`（Linux 口径，走 WSL 沙盒）/ 金标指纹，末尾打 `GATE_VERDICT=PASS|FAIL`。

**验收证据**：`bash src/scripts/verify.sh` ⇒ `GATE_VERDICT=PASS`（gofmt 干净 / vet 双平台干净 / windows build 通过 / go test 全绿 / `SNAPSHOT_VERDICT=OK（75 个域）`）；每张卡的两平台包级测试见 `deploy-coverage-plan.md` §9 的 P1–P5 行。

**边界**：不发行（只做默认档，`dist/gobuild/`）；F4（仓库 CI）本轮跳过，替代物是上面的 `verify.sh`；`selfcheck/fix.go` 的 docker pull/tag 与 M1 的容器后端完整抽象不在本轮。

---


## 当前阶段状态：**v0.56.185 —— Windows 交付物就是 Inno Setup 那版：老的自研 Setup 不再发**

**起因**（用户原话）：「这一轮的windows端的inno版的setup文件呢？ 原来老版的不要了」。

**定位**：v0.56.184 只跑了默认档（`dist/gobuild/`），`dist/artifacts/` 里躺的还是 **v0.56.173** 的旧交付物；
而且那六件里的安装器是**自研 `DeployFix-Setup.exe`**（网页向导），Inno 那版（v0.56.179 做的向导壳）
一直只落 `dist/gobuild/deployfix-inno-windows-x86_64-<版本>.exe`，**从不进交付目录** —— 用户要的正是它。

**修法**：
① 正式档跑一遍：引擎 zip / 客户端 zip×2 / Linux `.deb`+AppImage / **Inno 向导壳** 按标准名落
`dist/artifacts/`，标准名 `deployfix-setup-windows-x86_64-<版本>.exe` **现在就是 Inno 那一版**
（82 MB，内层载荷 = 客户端 zip 14.6 MB + 引擎 zip 28.6 MB）；旧的自研 Setup 不再作为交付物发布。
② `deployfix-win-installer manifest` 新增 `--silent-switch`（默认仍是 `/S`）：Inno **不认** `/S`，
只认 `/VERYSILENT` ⇒ 渠道脚本按新口径传它，winget 清单五处开关才真的静默。
③ 渠道重算（`channels_wsl` / `channels_win`，v0.56.185 脚本）：`versions.json` / apt 索引 / winget 三件套
全部指向 0.56.185，`InstallerSha256` 与盘上 Inno exe 逐字节一致。
④ 覆盖式清理（`prune_artifacts.py 0.56.185`）：`dist/artifacts/` 只剩当前版本。

**回归**：新判据 `TestRunMainManifestSilentSwitchIsInnoAware`（缺省五处 `/S` 一个字节不变；给了
`--silent-switch /VERYSILENT` 时五处全换、且不残留 `/S`）；`go test ./internal/install/...` 全绿；
真机——`deployfix-setup-windows-x86_64-0.56.185.exe /VERYSILENT /DIR=<临时根>` rc 0、装出来的
`DeployFix.exe version` = 妙手（DeployFix）v0.56.185、静默卸 rc 0；随后装进**主安装**
`%LOCALAPPDATA%\DeployFix`（`install.json` = 0.56.185、ARP 只剩 Inno 那条 `{8F2C6D41-…}_is1`、
开始菜单一条）。

**边界**：`src/internal/install`（内层安装动作）一行没改 —— Inno 仍只是壳；自研 Setup 的代码与
`--dry-run/--selftest` 能力保留（内层载荷、MSI 那两份文档照旧）；`dist/gobuild/` 只留最近 3 个版本。

## 当前阶段状态：**v0.56.184 —— 回首页回到带标语那页、清理后再不跳回页首、历史会话按周期才变回放**

**起因**（用户原话，三条一次提的）：
① 「清理临时残留时不要清理完成后直接跳到设置页的最上方」；
② 「从不同页面返回时要返回真正的首页，也就是带标语的那页，而不是那种空会话然后里面显示改了什么，
如果存在进行中的会话那么和原来逻辑一样就也是点击左侧卡片返回」；
③ 「会话不要完成后马上变成那种回放状态，设置一个可供自行选择的周期比如说3天，7天之类的再变为那种
压缩后的回放状态」。

**定位**：
① `cleanupStorage()` 成功后调 `loadSettings()` 整页重渲染，设置页的滚动容器 `#settings` 被清空重建 ⇒
`scrollTop` 归零，看起来像被甩回页首；
② 左侧「← 返回」五个入口（模板库 / 远程目标 / 我的项目 / 设置 / 远程会话）都只 `showView("chat")` ——
回到的是**上一条会话**（或刚清空时 `clearThread` 手抄的那块**没有示例提示**的简版欢迎区），
而那正是用户说的「空会话然后里面显示改了什么」；
③ 历史会话点开一律是「摘要 + ▶ 回放轨迹」（`openHistory` 从来没渲染过完整对话），
会话一结束就只剩回放形态，没有可选的保留期。

**修法**：
① 新 `loadSettingsKeepingScroll()`：重渲染前后抓/贴 `#settings` 的 `scrollTop`，清理完留在原地；
② 新 `goHome()` + `resetChatState()` + `paintWelcome()`：`clearThread` 拆成三块，欢迎区改用
boot 时从静态 DOM 抓下来的 `S.welcomeHTML`（与首屏逐字节同一块，带标语与三条例）；六个 `close*`
统一走 `goHome()`；还在跑的会话记进 `S.templatePrevSession`（`guardRunning` 因此仍认得出"还有会话在跑"），
会话本身不断，点左侧「进行中」卡片照样切回实时视图；
③ 新设置组 `history`（Go-only overlay）：`history.detail_days` = 3 / 7 / 14 / 30 天，默认 **7**；
`GET /api/sessions` 每行多算 `detail_days` / `detail` / `detail_until`（起点取 `updated_at`），
保留期内点开历史会话**先静止摊开完整对话**（`renderFullTranscript`：llm 气泡 + 工具卡，不逐条动画），
过了保留期才回到「摘要 + 回放」。

**回归**：Go —— `TestHistoryDetailDaysIsConfigurable`（目录/默认值/写盘路径/取值回退）、
`TestWorkersListReportsDetailWindow`（昨天 vs 10 天前、周期改 14 天后同一条会话回到完整对话）、
settings 与 web 两域 `go test` 通过；界面 —— `python _scratch/check_ui_js_v05652.py` 全绿、
`tests/test_ui_views.py` / `tests/test_ui_source_of_truth.py` 通过（`ui_pin.py` 重算页面身份）。

**边界**：不动 `catalog.json`（冻结数据，Go-only 项只能放 `overlay.go`）、不动 `/api/sessions` 既有三格；
回放（`replay()`）对已过保留期的旧会话行为一字未变；保留期判据只在服务端算，前端不自己数天数。

## 当前阶段状态：**v0.56.183 —— 覆盖安装前先说清「会删掉什么」**

**起因**（用户原话）：「怎么开始菜单和工具文件夹中的妙手还指向的事.178版本的」，追问后：
「是使用inno那个安装程序，如果选择的目录里面有东西默认是先将其中的内容全清楚再安装吗」。

**定位**：清空目录的不是 Inno（它只做壳），是里面的 `DeployFix-Setup.exe` / `install-client` ——
`internal/install/client.go` 的「既有安装」分支会 `RemoveAll(target)`。那个判断本身是对的
（不先清空，旧 `engine.zip` / 旧启动器会和新版混在一起），**缺陷在于没说**：`--dry-run` 的计划
只描述"从零装"，安装时那句「检测到既有安装，先清理」也像只删我们自己的东西。
真机后果：用户手工留在安装根里的 `DeployFix.exe.bak178` 被一并删掉。

**修法**：新增注入点 `install.Deps.WipeNotice`（第 22 个，与 `BundleForm` 同族的**可空缝**）
—— 预演读一眼目标目录，数出「会删掉几项 / 其中哪些不是本次安装铺设的」，`--dry-run` 与安装时
说**同一句话**。判断"我们自己的"用**收窄名单**：宁可多报一项让用户确认，不能少报一项（少报 =
那个文件被无声删掉，正是这条缺陷本身）。**缝为空时一个盘都不读** ⇒ 金标 `calls` 零变化。

**回归**：3 条新判据（`TestPlanWarnsAboutForeignFilesInExistingInstall` / `TestPlanIsSilentForFreshTarget` /
`TestPlanListsOwnFilesAsNotForeign`）+ 真二进制端到端（种一个 `DeployFix.exe.bak178`，`--dry-run` 指名点出它）；
装配守卫与 `acceptance/43` 的 22 项清单同步；金标 `install` 域零变化。

**边界**：只改"说清楚"，**不动任何清空逻辑**（覆盖安装仍然会整根清空 —— 那是既定行为，改了会动
`keep_root` 那一族金标）。`dist/artifacts/` 未动。

## 当前阶段状态：**v0.56.182 —— SSH 审计收官：D6 / D7 修完，D1–D16 全部落地**

**起因**（用户原话）：「可以」—— 承接上一轮末尾那句「只剩 D6 和 D7，要不要现在开」。

**定位与修法**：

- **D6 `channel_eof` 死分支**：`pump` 返回 EOF 之后，编排线还会在**已经死掉的通道**上发 `session.list`（必然失败）。修法是**加法**：`remote.Channel` 读到 EOF 时记一笔（`AtEOF()`，纯观察），编排线用**鸭子类型**先问一句，死通道就直接往重连走。用鸭子类型而不是改接口：金标假件与 `acceptance/51` 的假通道不实现它 ⇒ 行为与今天逐字节相同。
- **D7 `Replayable` 推断**：老口径 `note == ""` 会把任何提示性 note 当成"没缓冲"。改成按**证据强弱**三档：有 `buffered`（`session.replay` 响应里本来就有的字段，以前没人读）⇒ 可重放；只有 note（老对端）⇒ 保持老口径；两者都没有 ⇒ 可重放。引擎"真的没缓冲"时只回 note、不回 buffered ⇒ 不可重放那一档零变化。

**回归与证据**：新增 3 条判据 —— `TestDeploySkipsSessionListOnDeadChannel`（死通道 0 次 `session.list`）/ `TestDeployStillAsksSessionListOnLiveChannel`（不实现 `AtEOF` 的假件照老路问一次，挡"整段删掉"那种改法）/ `TestReplayablePrefersBufferedEvidence`（五档）。金标 `remotedeploy` / `remote` / `connections` 三域零变化；**协议版本与两侧互读契约一个字节没动**。

**边界**：`dist/artifacts/` 未动；只做默认档构建；`src/deployfix/**`（Python 版）没碰。**SSH 审计到此清账**。

## 当前阶段状态：**v0.56.181 —— SSH 审计收尾：16 条只剩 2 条（D9 / D15 / D16 第三条）**

**起因**（用户原话）：「继续吧」—— 承接上一轮答复里那句「D9 和 D15 是这轮之后性价比最高的两条」。

**定位与修法**：

- **D9 建连超时**：`ConnectTimeout=10` 写死在 `sshBaseOpts`，跨洋链路不够用且没有拨盘。**没有**做成 `--connect-timeout`（那要动冻结的 `command_tree.json`）；改成 `Env.ConnectTimeout` 这个调用方拨盘 + `Target.SSHArgvWithConnectTimeout`，**默认档逐字节不变**，显式给值才**原地替换**那一对 `-o`（argv 里永远只有一个 `ConnectTimeout`）。
- **D15 多目标/体检**：① `runRemoteDeployFanout` 的 `wg.Wait()` 没有上界 ⇒ 一台卡死整条命令永不返回、另外几台跑完的结果也拿不回来。改成最多等 `remoteDeployFanoutBudget`（2h），到点把没回来的记 `UNKNOWN` 并保留已跑完的结果（**不硬杀**：那些 goroutine 里是真 ssh / 真容器，外面杀会把半成品留在目标机上）。② `CheckAll` 逐台重写注册表 ⇒ 写盘攒成一次，内容逐字节相同、次数 N→1。
- **D16 第三条（整包读进内存）**：`pushFile` 以前 `os.ReadFile` 把 15–25MB 包读成字符串再喂 stdin。修法是给 `internal/proc` 加 `Options.InputReader`（`io.Reader`），推送时把**文件句柄**直接接给子进程；`RunInput`（字符串档）原样保留（它是金标与既有假件的形状契约），推送改走新增的 `Env.RunInputStream`。

**回归与证据**：新增 10 条判据 —— `TestSSHArgvKeepsContractWhenConnectTimeoutIsZero` / `TestSSHArgvConnectTimeoutReplacesInPlace` / `TestPushFileStreamsThroughTheReaderSeam` / `TestInputReaderStreamsBinaryDespiteTheStringOption` / `TestInputReaderWinsOverInput` / `TestFanoutReturnsWhenOneTargetHangs` / `TestFanoutBudgetIsGenerousEnough`，以及上一轮的 5 条（见 v0.56.180 段）。金标 `remote` / `remotedeploy` / `connections` 三域零变化（默认档 argv 逐字节不变、`check_all` 写回的字节形状不变）。提交闸门见「判据」段。

**边界**：**未修只剩 D6（`channel_eof` 死分支）与 D7（`Replayable` 由 note 推断）** —— 这两条改的是协议语义与结局分布，需要一次单独的、带协议的版本（金标要重算）。只做默认档构建，`dist/artifacts/` 未动。

## 当前阶段状态：**v0.56.180 —— SSH 审计剩下的那半本账：空闲超时 / 注册表权限 / 2FA / 私钥路径**

**起因**（用户原话）：「可以开工」—— 承接 2026-12-04「SSH 部分目前什么状态」的答复：
v0.56.177 的 16 条审计里还有 8 条未修，本轮按「不动冻结契约、改动面最小」先做掉四条。

**定位与修法**：

- **D3 空闲超时打不断阻塞读**（P1）：`pump` 只在 `ReadEvent()` 之后比时间，而读下面是阻塞的 `read(2)` ⇒ `--idle-timeout` 遇到「连上了但远端不说话」永久挂起。修法：加**墙钟兜底**（`time.AfterFunc` 到期调 `Channel.InterruptReader()` = 关写端 + 硬杀），`pump` 读到 EOF 时先问 `tripped()` 再决定报 `timeout` 还是 `outcomeEOF`。**没有**给 `Stream` 接口加读截止时间（那会动全部假件与 `acceptance/remote`）。
- **D10 注册表权限**（P2）：目录 `0777` → `0700`；文件「先 0644 再 Chmod」→ **直接以 0600 创建**；Windows 上 `Chmod` 不算数 ⇒ 新增 `secrets.HardenFile`（复用 D4 的 `windowsACLLoose`/`icacls`）并**读回核验**；核验不过**不回滚**（登记不能丢），改由 `RegistryWarn` 如实说一句并给手工命令。
- **D12 2FA**（P3）：结论是**显式不支持**。`ExplainSSHFailure` 新增分支（排在 `permission denied` 之前），失败时直接说「只答得了密码那一问，请用密钥/ssh-agent」。
- **D16 前两条**（P3）：askpass 秘密文件写失败不清理临时目录 ⇒ 现在走 `cleanupOnFail`，且**只删自己建的目录**，目录权限 `0777` → `0700`；`Entry.SecretStatus` 回整条私钥路径（与 `ListRemotes` 自相矛盾）⇒ 只回末段 `…/id_ed25519`。

**回归与证据**：新增 5 条判据（`TestPumpIdleTimeoutInterruptsBlockingRead` / `TestPumpWithoutIdleTimeoutKeepsWaiting` / `TestSaveRegistryDirectoryIsNotWorldReadable` / `TestSaveRegistryReportsUnverifiedPermissions` / `TestSecretStatusHidesPrivateKeyDirectory`），`go test ./internal/connections` 与 `./internal/remote` 全绿；金标 `remotedeploy` / `remote` / `connections` 三域**零变化**；提交闸门 `_scratch/verify_remote.sh` 见下方「判据」一段。

**边界**：仍未修 D6（`channel_eof` 死分支，会改 `EndReason` 分布）/ D7（`Replayable` 要协议加字段）/ D9（`ConnectTimeout` 要动命令树金标）/ D15（多目标要 context）/ D16 最后一条（`pushFile` 整包进内存要动 `internal/proc` 接口）。只做默认档构建，`dist/artifacts/` 未动。

## 当前阶段状态：**v0.56.179 —— 安装向导换成 Inno Setup 6；界面按用户口述做黑白纯色重设计（Lucide 图标 + 动效）**

**起因**（用户原话，两条）：①「主要是我想给整个deployfix的界面美化一下」→「C，但是要有效果控件和动效，然后图标改用 https://lucide.dev/icons/ 这个成熟的图标库，安装向导要改成直接使用 Inno Setup 这个成熟的轻量化安装程序，但是安装向导原有的功能项和配置项一个都不能少」；②「开始页面中间“把项目交给妙手”和“用一句话描述要部署或排查的项目…”要居中，然后主题色我评价为不如改成纯色也就是黑白配色」→「保留彩色更好，运行中用那种圆形的加载中图标更不错，然后成功用绿色圆点，失败用红色圆点」→「不需要文字来描述成功失败还是运行中，另外我说的运行中的加载图标是那种空心圆，然后里面有一个灰色条一直转那种」。

**① 界面**（`src/internal/webstatic/static/index.html`，仍是单文件自包含）：

- 色板换成**黑白纯色**两套 token（深色 `#0a0a0b` 底 / 浅色 `#f6f6f7` 底，主按钮 = 近白 / 近黑填色 + 反色字），颜色**只从 token 出**（`tests/test_web_theme.py` 扫写死颜色）；删掉渐变 / 毛玻璃 / 发光；字号收敛到 12 / 13 / 15 / 26 四档。
- 图标**全部换 Lucide**（内联 SVG sprite，MIT）：品牌、三级导航、欢迎页三张能力卡、工具条、发送按钮、主题切换按钮、历史行状态位；**emoji 清零**。
- 状态位改成**纯图标**：成功 = 绿色实心圆点、失败 = 红色实心圆点、运行中 = **空心圆里一段灰条持续旋转**（`@keyframes` + `prefers-reduced-motion: reduce` 全关）；**不再有「成功 / 失败 / 运行中」文字**。
- 欢迎区（「把项目交给妙手」+ 一句话描述）**水平居中**；示例提示改成可点的小胶囊，点了直接填进输入框。

**② 安装向导**（新增 `docs/release/installer-inno.md` + `src/packaging/inno/deployfix.iss` + `src/scripts/build-inno.sh`）：

- 用 **Inno Setup 6.7.4** 的原生向导壳（语言选择 / 欢迎 / 安装位置 / 任务 / 进度 / 完成五页 + `/VERYSILENT` + Inno 自己的 ARP 与卸载项），**安装动作一行不改**：在 `PrepareToInstall` 里调编好真载荷的安装器（`/S --root <用户选的目录> --no-shortcut [--with-docker|--no-docker]`）—— D29/D34：判据只有一份。
- **原有功能项一个不少**：安装位置（含浏览）/ 桌面快捷方式 / 装完自动打开 / 启动 Docker / 免管理员 / 中文文案 / 覆盖安装前先停掉正在跑的妙手 / 引擎分发包铺到安装根 / 卸载保留数据目录 —— 逐条对照表在专题文档 §2.2；刻意没搬的两项（「以管理员身份重跑」按钮、Docker 子结果完成卡）写进 §5「已知边界」。
- 两次实测换来的时序：内层安装**必须**放 `PrepareToInstall`（放 `ssPostInstall` 抛异常会变成 `Runtime error (at 5:802)`；放 `ssInstall` 时临时目录里的 `dontcopy` 载荷还没摊开）；失败时返回**一句人话**，让向导停在 Inno 自己的错误页、可退回上一步改目录。
- 引擎包要单独 `dontcopy` 带一份并摊到内层安装器旁边 —— 否则内层找不到它，安装根里**没有 `engine.zip`**（实测）。

**③ 判据（真机实测，2026-12-04）**：

- 构建 `bash src/scripts/build-inno.sh` ⇒ 81 MB，内层 `payload.embedded = ok`（客户端 14.6 MB + 引擎 28.6 MB）；
  **2026-12-07 本仓库重验**（v0.56.185）：`bash src/scripts/build-inno.sh 0.56.185` ⇒ 88 MB；静默装/静默卸各 rc 0，
  装出来的 `DeployFix.exe version` = v0.56.185，卸完 ARP 无残留（临时根 `D:\tmp_inno_verify`，装完即卸）；
- **静默装**（临时根）rc 0 ⇒ 安装根里有 `app\DeployFix\DeployFix.exe`、`install.json`、`uninstall.cmd`、**`engine.zip`（28.6 MB）**，开始菜单两条 + 桌面一条；`DeployFix.exe version` ⇒ 妙手（DeployFix）v0.56.179；ARP 只剩 Inno 那条（内层那条被清掉）；
- **静默卸** rc 0 ⇒ 安装根清空、开始菜单目录删除、两条 ARP 都没了；
- 界面：`verify_remote.sh` 的 `gate_verdict=PASS`（含 `tests/test_web_theme.py` 与金标）；`ui_pin.py 0.56.179` 重算页面指纹 + `regen webstatic` 重算金标；离线预览渲染深/浅两套核对落点（截图在 `_scratch/ui_shots/`）。

**边界**：`dist/artifacts/` 未动（产物全在 `dist/gobuild/`，D52 ④）；`src/deployfix/**`（Python 版）一行未碰；本轮只做**默认档**构建（用户没说要正式发行）。

## 当前阶段状态（上一版）：**v0.56.178 —— 开始菜单双击 / 托盘叫回全白：启动器窗口样式 + `Show()` 原语**

**起因**（用户原话）：「现在哪个是最新版本，为什么在windows开始菜单中搜出来的deployfix双击后不打开页面，手动在托盘打开页面之后也是全白完全不显示页面」。

**现象**（真机复现，2026-12-03）**：两个症状同源 —— ① 从开始菜单点「妙手（DeployFix）」后，任务栏里出现按钮但窗口不出来（有时是一个 159×27 的最小化残影）；② 从托盘点「打开界面」，窗口出来了但**整片纯白**，标题栏正常、`PrintWindow` 截图 9.3 KB 全白。引擎侧完全正常：`GET http://127.0.0.1:8988/` 返 200、378,921 字节、`UI_VERSION` 正确。

**定位**（`src/internal/nativewindow/nativewindow_windows.go` + `src/internal/install/texts.go`）：

1. **启动器 VBS 用 `SW_HIDE` 起进程**：安装目录的 `DeployFix.vbs` 是 `shell.Run(q & target & q, 0, False)` —— 第二个参数 `0` = `SW_HIDE`，这是 pywebview 时代为了藏黑窗留下的。它把「隐藏本进程第一个窗口」写进 `STARTUPINFO.wShowWindow` ⇒ `go-webview2` 建窗时那次 `ShowWindow(SW_SHOW)` 被改写成隐藏 ⇒ **WebView2 controller 建在「窗口不可见」那一刻**。
2. **Chromium 因此永不合成**：CDP 实测 `document.visibilityState == "hidden"`、`document.hidden == true`，页面 DOM 完整（`body` 250,346 字节、`innerText` 429 字）、`Page.captureScreenshot` 返回空。窗口是白的不是空的 —— 这是「不可见窗口不合成画面」的必然结果。
3. **托盘叫不回来**：`Show()` 只发 `ShowWindow(SW_SHOW=5)`；对隐藏/最小化的窗口，`SW_SHOW` 只改可见位，**controller 收不到可见性变更**，页面仍是 `hidden`。真机日志那一行 `show-window cmd=5 ok=0` 里的 `ok` 是 `ShowWindow` 的返回值 = **调用前的可见状态**，0 只说明「之前是藏着的」，不代表这次真把窗口摆出来了。

**修法**：

- `src/internal/install/texts.go::clientLauncherVBStemplate` 的 `shell.Run` 窗口样式 **0 → 1**（`SW_SHOWNORMAL`）。客户端是 `-H=windowsgui`（GUI 子系统），**根本没有控制台可闪** —— 老注释里「0 = 隐藏控制台」是从 PyInstaller 时代抄来的。
- `src/internal/nativewindow/nativewindow_windows.go::Show()` 改用 `SW_RESTORE(9)`（最小化时先 `IsIconic` 再补一次），不再依赖 `SW_SHOW`；建窗后再确认一次 `IsWindowVisible`，不可见就用 `SW_RESTORE` 摆出来（兜底，救不回 controller 已定死的情形，但至少别让用户对着一个点不动的任务栏按钮）。
- 新增判据 `TestClientLauncherVBSUsesShowNormal`（`src/internal/install/assembly_test.go`）：钉住模板里必须是 `q, 1, False`、且不许再出现 `q, 0, False`。
- 参考实现（`python-reference` 的 `client_installer._LAUNCHER_VBS`）**保留 0** —— pywebview 那条路没有「controller 建在不可见窗口上」这个问题，它靠应用侧 `_ensure_window_shown` 兜底；差异登记在 `src/testdata/golden/install/allowed_differences.json`（带理由），归档测试 `tests/test_client_installer.py` 同步注明两边为什么不同。

**判据与真机证据**（2026-12-03，同一份 exe、同一个 `DEPLOYFIX_HOME`）：

- VBS 样式 **0** ⇒ `visibilityState=hidden`、`PrintWindow` 9,561 字节全白；VBS 样式 **1** ⇒ `visibilityState=visible`、`PrintWindow` 79,535 字节且界面完整（侧栏 / 会话区 / 「还没有配置 LLM key」提示都在）。
- 托盘路径：对 `hidden` 窗口手工发 `SW_RESTORE` ⇒ `visibilityState` 变 `visible`；只发 `SW_SHOW` ⇒ 仍 `hidden`（这就是本版改 `Show()` 的依据）。
- 生效验证：把 `DeployFix.exe` 换成含本版改动的构建、启动器 VBS 用新模板 ⇒ 从 VBS 起的窗口 `visibilityState=visible`、界面完整渲染。
- `go test ./internal/install/... ./internal/nativewindow/... ./internal/webstatic/...` 全绿（含新增判据）。

**边界**：① 不动 `SplashHTML` 加载页与三档降级链；② 不把窗口样式做成可配置项（这是「GUI 子系统 + 内嵌 WebView2」的固定要求，不是偏好）；③ 已装过的机器要**重装**（用新的 `install-client` 或 MSI）才会写入新启动器 —— 老 `DeployFix.vbs` 不会被自动改写；④ `singleinstance_windows.go` 里那份重复的 `swRestore` 常量合并到 `nativewindow_windows.go`（两处各写一遍迟早漂移）。

---

## 当前阶段状态：**v0.56.177 —— Windows 出原生 MSI 安装包；SSH 远程层按 16 条审计清单修复**

**起因**（用户原话）：「详细审查代码并同步写入设计和施工文档完成以下内容：1.将windows版本的安装程序改为系统原生的安装程序或者你挑选比较成熟的安装程序， 2.着重修复和完善ssh远程连接部分的功能」。

**定位与修法（两条线，各自逐条见专题文档）**：

1. **安装器**：交付物只有自研 Go 单文件 `deployfix-setup-windows-x86_64-<版本>.exe`（`go:embed` 载荷 + 自带 HTTP 向导），不是 Windows Installer 产品 —— 没有 `msiexec` 标准开关、没有等价于 `/f` 的修复语义、组策略/SCCM/Intune 认不出、winget 只能「下 exe 再静默跑」。**新增一份真 MSI**（WiX 7，`_scratch/build_msi_release.sh` + `_scratch/wix/gen_wxs.py`），与原 exe **并存**。
2. **SSH 远程层**：逐行审计 `internal/remote` + `internal/connections` + `internal/secrets` + `cli remote`，列出 D1–D16；本轮修 8 条（D1/D2/D4/D5/D8/D11/D13/D14），其余 8 条如实写进册 + 前置条件。

**两条线共同的设计纪律**：**新东西不抄第二份实现**。MSI 只做壳、真安装仍走 `internal/install`；SSH 的修法一律「在入口挡/在判据层折」，不动冻结的金标 argv 与命令树。

**修法要点（安装器）**：

- `Scope="perUser"`（per-machine 无提权直接 1603；`ALLUSERS=2`+`MSIINSTALLPERUSER=1` 在 UAC 合规包里会被忽略）；`InstallScope` 属性在 WiX v7 已移除。
- MSI 自己的文件落 `%LOCALAPPDATA%\DeployFixMSI\payload\`，**不进安装根** —— 否则 `ClientInstall` 覆盖安装的 `RemoveAll(root)` 会把 MSI 组件删掉（实测踩到）。
- 三个自定义动作：`InstallClient`（`Return="check"`）、`CopyEngineBundle` / `UninstallClient`（`Return="ignore"`）。
- **安装根必须写进 HKCU 并在卸载时 `RegistrySearch` 搜回来**：卸载是另一条进程，拿不到安装命令行；不这么做时自定义 `DEPLOYFIXROOT` 装的包卸载会回落到默认根、**删掉用户真实安装**（本轮真机事故，已用 `setup.exe /S --root` 恢复）。

**修法要点（SSH）**：

