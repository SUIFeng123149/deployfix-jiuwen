# 容器环境（v0.45.0）：在**选模板之前**就告诉用户"这台机器现在跑不了容器"

> 状态：**内容核对到 v0.56.85**（首次落地 v0.45.0）｜文档地图：[README.md](../README.md)
> **一句话：在选模板之前就告诉用户"这台机器现在跑不了容器"，以及三处提示落在哪（WebUI）。**
>
> **维护（改动时看这段）**：
> - 探测落点 `src/internal/containerenv`（`Probe` 绝不抛；结果按 `CacheTTLS=30s` 缓存，前端 `CONTAINER_ENV_POLL_MS=45000` 只在未就绪时轮询）；
> - 界面三处提示在 `src/internal/webstatic/static/index.html`（模板库警示条 / 当场提示 / 确认卡），改文案要三处同改；
> - ⚠ 判据是 `docker info --format` + `wsl.exe -l -q` 至少列出一个发行版，**不是**"进程是否跑在 WSL 里"（`InWSL`）；
> - §3 那次 v0.45.0 真机 stdout 是**历史证据**（本机是 WSL，量不了，如实标 ⏳）；旧"相关文件"清单已归档：[archive/container-env-legacy.md](../archive/container-env-legacy.md)。

## 1. 探测：`src/internal/containerenv`（参考实现里的模块名是 `deployfix.container_env`）

一次探测把事实查清（结果按 30 s TTL 缓存，`/api/meta` 不会每次刷页面都起子进程）：

| 字段 | 怎么探 |
|---|---|
| `docker_cli` / `docker_path` | PATH 里有没有 docker |
| `daemon_ok` / `ostype` / `server_version` | `docker info --format "{{.OSType}}\|{{.ServerVersion}}"` |
| `desktop_installed` / `desktop_path` | **安装痕迹**：常见安装路径 + 卸载注册表项 + PATH 反推（不看开始菜单） |
| `wsl_available` / `wsl_detail` | `wsl.exe -l -q` **能列出至少一个发行版**（`wsl.exe` 存在 ≠ 可用：未启用时报 `0x8007019e`） |

归一到 7 个状态，每个状态给**能照着做**的步骤：

| 状态 | 含义 | 步骤要点 |
|---|---|---|
| `ready` | 能跑 Linux 容器 | （无） |
| `daemon_down` | 装了但守护进程没起 | 启动 Docker Desktop（自检可自动拉起） |
| `windows_containers` | Docker 处于 Windows 容器模式 | 托盘右键 → Switch to Linux containers |
| `cli_missing` | 装了但 `docker` 不在 PATH | 退出并重新登录让 PATH 生效 / 勾选 Add to PATH |
| `desktop_missing` | 没装 Docker Desktop（**WSL 可用**） | 装 Docker Desktop + 勾 WSL Integration |
| `wsl_missing` | 没装 Docker Desktop **且没有可用 WSL** | **① 先 `wsl --install`（管理员，需重启）** → ② 再装 Docker Desktop |
| `unknown` | 探测失败 | 手动 `docker info` 看报错 |

探测纪律：**绝不抛**（任何一步异常 → `unknown`，不让"体检"带崩主流程）、**不猜**（桌面版是否安装
看安装痕迹而不是 PATH）、**便宜**（TTL 缓存）。

## 2. 三处前置提示（WebUI）

1. **模板库页顶部一条统一警示**（v0.56.62 起；在此之前是**每张卡**各渲染一遍 —— 而 `envWarn`
   来自引擎级的 `/api/meta.container_env`、与模板无关，逐卡 100% 重复）：警示条
   「⚠ 本机容器环境未就绪：<一句话>（所有模板都是容器形态）」+「怎么补」+「重新探测」两个按钮；
   点「用这个模板」时再提示一次（含步骤），**不再让用户走到自检才发现**。
2. **确认卡**：`/api/ask` 返回 `container_env_warning`（状态 + 一句话 + 分层步骤），
   确认卡里渲染成警示块，并说明"继续也可以：会在自检处停下（Agent 不会瞎改机器）"。
3. **首屏横幅**：`/api/meta.container_env` 未就绪时给一条可点开的提示（点开看步骤；点过后按状态
   记在 `localStorage`，不再重复打扰）。**只在真的要跑容器时才提示**——本地部署模式（`[deploy].mode=local`）
   或 local/script 形态项目不会被这条打扰。
4. **后起 Docker 也要能自己发现**（v0.56.62 起）：页面原来只在 `boot()` 取一次 `/api/meta`
   ⇒ 三处提示永不更新，而客户端 ⓪ 档（内嵌 WebView2）窗口没有地址栏，用户只能关掉重开。
   现在 `refreshContainerEnv()`：**只在未就绪时**每 45 s 重探一次（就绪即停）+ 切回窗口/获得焦点
   立刻探一次；**只更新 `S.meta.container_env` 这一格**（不重画入口/模板/版本）。
   引擎侧本来就不粘（`containerenv` 30 s TTL、`/api/meta` 每请求现算），所以这是纯界面改动。

> v0.56.85 复核（逐条对到界面源 `src/internal/webstatic/static/index.html`，**行号重对**）：
> ① 的警示条在 `:1584-1596`（`renderLibraryEnvWarn`，「怎么补」→ `showEnvSteps:1565`、
> 「重新探测」→ `refreshContainerEnv({manual:true})`），"点用这个模板时再提示一次"在 `:1808-1812`；
> ② 的确认卡警示块在 `:5703-5740`，`container_env_warning` 由引擎给
> （`src/internal/web/askhelpers.go:162-180` 的 `askContainerEnvWarning`，**就绪或 `unknown` 都回 nil**）；
> ③ 的首屏横幅在 `:2640-2654`（`checkContainerEnvFirstRun`，`localStorage` 键
> `deployfix-env-notice`，**按 state 记**，同一状态不重复提示），而"只在真要跑容器时才提示"的
> **闸门在引擎侧**：`src/internal/web/ask.go:620-641` 只在"模板形态 或 容器形态项目 或 `mode=container`"
> 时才带 `container_env_warning`（回归 `tests/test_web_container_env.py:104-114`）；
> ④ 的节拍在 `:1603-1636`（`CONTAINER_ENV_POLL_MS = 45000` 在 `:1603`、`startContainerEnvWatch`
> 在**已就绪时一次都不轮询** `:1631`、`refreshContainerEnv` 只写 `S.meta.container_env` `:1614`）
> 与 `:6308-6318`（`boot()` 里 `startContainerEnvWatch()`，`visibilitychange` 转可见 / `focus`
> 各立刻探一次）。

自检文案同步改成按真因分层（`[BLOCK] Docker CLI` 的建议直接来自探测结果），
`capabilities.capabilities_missing` 里那条**过时的** "原生 Windows 上 local/script 不可用"
（v0.25.0 起已支持）换成 `container_env` 缺口；`StartDocker`（Python 那份叫 `_start_docker`）
也先确认装了再启，失败原因说人话（原来没装时会报"WSL interop 被关闭？"，把人带偏
—— 见 `src/internal/selfcheck/fix.go:22-57`（`StartDocker`）与
`src/internal/containerenv/containerenv.go:422-453`（`LaunchDesktop`）
里那条"**不使用别名启动**"的注释；v0.56.85 复核：措辞与落点都是 Go 侧）。

## 3. 实测（Windows 真机 + 源码树引擎）

```
① PATH 剔除 Docker 的 bin（模拟"没装 docker"）：
   /api/meta.container_env → state=cli_missing（本机确实装了 Docker Desktop）
     一句话：装了 Docker Desktop，但 docker 命令不在 PATH 里
   /api/ask 确认卡 → container_env_warning.state=cli_missing，含 3 条步骤；
     warnings: 容器环境未就绪：装了 Docker Desktop，但 docker 命令不在 PATH 里（继续会在自检处停下）
   自检 [BLOCK] Docker CLI：未找到 docker 命令（装了 Docker Desktop，但 docker 命令不在 PATH 里）
       建议：…退出并重新登录…（分层，不再是固定那句）
② 同一台机器上只改探测来源（不动机器）模拟另外两种真因：
   desktop_missing（有 WSL）→ 「① 安装 Docker Desktop for Windows：https://…」
   wsl_missing（没 WSL）   → 「① 先启用 WSL2：**以管理员身份**打开 PowerShell 执行
                              `wsl --install`，然后**重启电脑**（这一步必须有管理员权限，妙手不能代做）」
③ 对照：还原 PATH（本机有 Docker Desktop）→ ready=True、无步骤、无警示
```

回归：`tests/test_container_env.py` 12（状态矩阵 + 分层步骤 + WSL 判据 + 探测不抛 + 缓存）、
`tests/test_web_container_env.py` 8（meta 带字段、探测失败不塌、确认卡警示、local 模式不打扰、
前端三处接线与样式 token）—— ⚠ 这两份 `tests/**` 现在测的是**已归档的参考实现**
（要跑先 `bash python-reference/extract-in-repo.sh`）。全量 1704 passed / 2 skipped。

> v0.56.85 复核：① 上面那段**真机快照本身没有重跑**（本轮是文档轮，不许跑真机/测试）——
> 逐条能核的是它引用的文案与步骤**都还在代码里**：`cli_missing` 的一句话 = 代码里的 headline
> （`src/internal/containerenv/containerenv.go:51`）；分层建议第 1、2 条 = 代码里的 steps
> （`:227-231`，含「退出并重新登录」与「Add to PATH」）；`desktop_missing` 的
> 「① 安装 Docker Desktop for Windows：https://…」= `:233-238`；`wsl_missing` 的
> 「① 先启用 WSL2：**以管理员身份** … `wsl --install` … **重启电脑**」= `:241-250`；
> 自检那条 `[BLOCK] Docker CLI：未找到 docker 命令（<headline>）` = `src/internal/selfcheck/runselfcheck.go:236-241`。
> ② 两个测试文件的用例数**数得对**（各 12 / 8 个 `def test_`）。
> ③ **"全量 1704 passed / 2 skipped" 是 v0.45.0 当时的数**：最近一次全量（v0.56.66）实测
> **2405 passed, 65 skipped**（`_scratch/full_05666.log`，用时 770.49s；转记在 `handoff/CURRENT.md`
> 的 AUTO 段「上次全量测试」）。
> 本轮**没有跑任何测试**（硬规则），只换了引用的那份数字并标明版本。

## 4. 边界（如实）

- 本机装了 WSL，"真正没有 WSL"的这一支**只在单测与"模拟探测来源"里验证过**，
  没有第二台干净 Windows 机器做端到端；
- Docker Desktop 的安装痕迹检查覆盖常见路径 + 卸载注册表项 + PATH 反推；**自定义目录安装**且
  注册表项缺失时可能判成"没装"（此时给的是"装 Docker Desktop"建议，用户会发现其实装了）；
- 妙手**不能代做** `wsl --install`（需要管理员权限与重启）与 Docker Desktop 安装 —— 这是策略边界，
  文档与提示里都写明了"需要你手动完成"。

> v0.56.85 复核：三条都仍成立 —— ① "真正没有 WSL"那一支的代码只在
> `platform` 以 `win` 开头时才走（`src/internal/containerenv/containerenv.go:338-341`），本轮也没在
> 第二台干净 Windows 上端到端跑过（与页眉那句同口径）；② 安装痕迹的三种找法就在
> `:313-332`（`WindowsDesktopPaths()` 常见路径 → `DesktopFromDockerPath()` PATH 反推 →
> 卸载注册表项 `DisplayName` 含 "docker desktop"），"自定义目录 + 注册表项缺失"那条**成立**
> （此时回的是「注册表：已安装…」或干脆判"没装"）；③ 措辞更准确一点：提示里写的是
> 「这一步必须有管理员权限，妙手不能代做」（`containerenv.go:241-242`），
> 而"**需要你手动完成**"那句是**自检的 CLI 分区标题**
> （`src/internal/cli/run_selfcheck.go:156`，口径见 `src/internal/selfcheck/selfcheck.go:14`）。

## 5. 相关文件（v0.56.85 的落点）

| 这件事 | 现在的落点 |
|---|---|
| 探测 + 状态 + 分层步骤 | `src/internal/containerenv/containerenv.go`（TTL 30 s `:58` / `Probe:261` / `DecideState:181` / `StepsFor:208-256` / `wsl.exe -l -q` 判据 `:334-365` / 不抛 `:274-281`） |
| `capabilities.container_env` 字段 + 缺口文案 | `src/internal/capabilities/capabilities.go`（`platformMissing:229`，`key: "container_env"` 在 `:242`） |
| 执行环境 / Docker CLI 文案分层、`StartDocker` 先探测再启 | `src/internal/selfcheck/runselfcheck.go`（执行环境 `:168-216` / Docker CLI `:218-243`）、`src/internal/selfcheck/fix.go:22-57`（`StartDocker` 在 `:30`，先 `LaunchDesktop` 再轮询） |
| `/api/meta.container_env`、`/api/ask.container_env_warning` | `src/internal/httpapi/httpapi.go:763`、`src/internal/web/askhelpers.go:162-180` |
| 模板库警示条 / 确认卡警示块 / 首屏横幅 / `refreshContainerEnv()` | `src/internal/webstatic/static/index.html`（`:1584-1596`、`:2640-2654`、`:5703-5740`、`:1603-1636`、`:6308-6318`） |

> v0.56.85 复核：上表五行逐条对过代码（第 1 行的行号见括号内；第 2 行
> `capabilities.go:229-248` 的 `platformMissing`，`key: "container_env"` 在 `:242`；
> 第 3 行的 `StartDocker` 在 `fix.go:30`（注释 `:22-29`）；第 4、5 行的行号见括注）。

> 旧内容（钉在 `src/deployfix/*.py` 上的那份"相关文件"清单）已归档：[archive/container-env-legacy.md](../archive/container-env-legacy.md)。
