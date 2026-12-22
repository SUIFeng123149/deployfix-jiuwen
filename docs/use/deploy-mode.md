# 部署方式（v0.44.0）：容器化 / 本地 / 自动

> 状态：**内容核对到 v0.56.85**（首次落地 v0.44.0）｜文档地图：[README.md](../README.md)
> **一句话：部署方式（local / 容器 / 远程…）怎么选、用户在哪一步被问到、选错了怎么改。**
>
> **维护（改动时看这段）**：
> - 方式的判定与落点在 Go 侧：环境指纹 `src/internal/envfingerprint`、容器可用性 `src/internal/containerenv`（见 [container-env.md](container-env.md)）；
> - ⚠ 界面文案与 CLI 提示**两处同改**，否则用户看到的与文档不一致；
> - 正文里 `internal/...` 一律读作 **`src/internal/...`**；行号会漂 ⇒ 按符号名搜；
> - 旧内容已归档：[archive/local-deploy-legacy.md](../archive/local-deploy-legacy.md)。

## 1. 三个取值

配置项：`[deploy].mode`（设置页「部署方式与工程 → 部署方式」，或
`deployfix config set deploy.mode=local`，或本次临时覆盖 `--deploy-mode` /
`/api/ask` 的 `deploy_mode`）。

| 取值 | 含义 | 自检怎么变 |
|---|---|---|
| `auto`（默认） | 按项目探测形态（老行为） | 形态需要容器才查 docker/compose/镜像；**容器环境没就绪且项目里有可本机直跑的形态时会如实降级**（v0.56.42，见下） |
| `container` | **只走容器**（compose / Dockerfile / k8s） | 即使形态不明确也按容器查（说了要容器就别指望放行） |
| `local` | **只走本机运行时**（源码直跑，不需要 Docker） | **整套 Docker 检查跳过**（compose / 镜像 / 宿主容器类型都不查；`docker_cli` 那一项**保留**，状态 OK + 说明「已按「本地部署」跳过」） |

`local` 模式的跳过不是"少查一项"：以前用户明确不想用 Docker，自检仍会因"没装 Docker"
给出**阻断**——那正是"不想用 Docker 的人被 Docker 拦住"。

> **v0.56.42 的「自动」降级**（原文没有这条，属**新增行为**）：`auto` + 项目需要容器 + 容器环境
> 没就绪 + 项目里有可本机直跑的源码 ⇒ 自检添一条 `deploy_mode_auto`（WARN）：
> 「容器环境未就绪（…）→ **本次按「本地直跑」继续**」并把 docker 检查一并跳过；
> 若项目**只有**容器产物，则仍然拦下但说清两条出路
> （`src/internal/selfcheck/runselfcheck.go:146-166`）。
> 确认卡那一侧同时会给 `deploy_effective_mode` = `container` / `local`（`src/internal/web/ask.go:636/640`）。

## 2. 形态冲突：明说，不偷偷换

`src/internal/web/deploymode.go::Conflict(mode, deploy_method)` 判定，冲突时**停下并说清**（不进 Agent 循环、
不起会话、不落盘）：

- `container` + 项目是 local/script（没有 compose/Dockerfile）
  → "项目按「local」形态识别…要么把部署方式改回「自动」，要么先给项目补一份 Dockerfile"；
- `local` + 项目是 compose/dockerfile/k8s/helm
  → "项目是「compose」形态（镜像/清单决定怎么跑）…要么改成「自动」，要么改用能本机直跑的目录"；
- 形态探测不到（git URL / 未知）→ **不拦**（宁可放行，别凭空造冲突）。

内置模板**全是容器形态**（生成的就是 docker-compose.yml）：`local` 模式下选模板，
**在落盘之前**就被拒（并说明改法），而不是先建好工程再报错。

> v0.56.85 复核（行号重对）：这几条逐字对得上 `src/internal/web/deploymode.go:76-89`
> （`Conflict` 的两条文案与 `:78`「`method != ""` 才判」、`:83` 只对容器形态判）；
> 模板那条在 `src/internal/web/ask.go:382-397`（`mode == "local"` 就地回 `kind: "clarify"` +
> `mode_conflict`，**先于**任何落盘 —— 真正落盘的 `scaffoldNow()` 在 `:545/:688` 才调）。

## 3. 要求怎么落到 Agent 身上

非 `auto` 时，会话上下文（首条消息）会多一段「部署方式要求（用户设置，硬性）」：

- `container`：用 compose / Dockerfile 起服务；**不要**改成"源码直跑"绕过容器问题；
  容器不可用就如实说明并 `mark_stuck`；
- `local`：用本机运行时直跑（node/java/python/go…），**不要** `docker build` /
  `docker compose up`；缺运行时/依赖要说清（能自动装的走工具链，系统包安装 → `mark_stuck`）。

同时带上探测到的项目形态，避免"要求"与"项目实际"打架时 Agent 自己乱猜。

> v0.56.85 复核（行号重对）：这段文本的实现落在 `src/internal/web/deploymode.go:93-116`
> （`RequirementBlock`；`auto` 回空串）与它的转发者 `src/internal/agent/textblocks.go:41-60`
> （`DeployModeBlock`，逐字相同 —— 它只是转发 `intake.RequirementsBlock`）；注入位置在
> `src/internal/agent/agent.go:588` → `src/internal/llm/prompts.go:96-97`
> （`deploy_mode` 那一格非空才追加）。

## 4. 形态属于**部署目标机**

`[deploy].mode` 是**目标机器**的偏好：远程部署时以目标机上的配置为准（远程 agent 跑在那台机器上）。
本机设置不影响远端行为——这是语义上的正确做法，也写在这里避免误解。

> v0.56.85 复核（行号重对）：同一口径写在代码里（`src/internal/web/deploymode.go:11`
> 「**形态属于机器**：`mode` 是部署目标机的偏好」）；落定规则是"显式给的 `deploy_mode` >
> 配置里的 `[deploy].mode`"（`src/internal/web/sessions.go:368-378` 的 `sessionDeployMode`，
> `src/internal/web/web.go` 与 `src/internal/web/agentworker.go:66-72` 都走这一份）。

## 5. 真机验收（Windows）

```
1) 设置里改 deploy.mode=local → GET /api/v1/settings 回读 local；
2) 该机器（Windows + Docker Desktop 可用）跑 local 模式自检：
   docker CLI / 守护进程 / compose / 镜像 检查项里只剩一行 docker_cli（OK，说明「已按「本地部署」跳过」），
   平台项写「…部署方式设为**本地部署**：按本机运行时直跑，不需要容器（Docker 相关检查已跳过）」；
3) 换成 container 模式 + 一个 local 形态项目 → 入口明说冲突并停下（不起会话）；
4) 模板 + local 模式 → 拒绝且**没有落盘**；
5) auto 模式行为不变（真机自检 blocked=false，与 v0.42.0 一致）；
6) 新增（v0.56.42）：auto + 容器环境未就绪 + 项目有本机直跑形态 → 自检出现 WARN
   `deploy_mode_auto`「本次按「本地直跑」继续」，且不再被 docker 项阻断。
```

（v0.56.85 复核：第 1 步的端点实为 `GET /api/v1/settings`
（`src/internal/httpapi/httpapi.go:353/356`）；第 2 步按 `src/internal/selfcheck/runselfcheck.go:169-172`
与 `:225-227` 改成了代码里的真实形状与真实措辞。）

回归（⚠ **`tests/**` 现在测的是已归档的参考实现**，要跑先 `bash python-reference/extract-in-repo.sh`）：
`tests/test_deploy_mode.py`（7 个 `def test_`，本轮数过）+ `tests/test_web.py`（+5：模式回传、
坏值 400、冲突拦停、模板拒绝不落盘、preflight 带上模式）+ `tests/test_agent_loop.py`（+2：模式进
首条消息；auto 不加噪音）+ `tests/test_auto_mode_and_docker_launch.py`（v0.56.42 的「自动」降级与
拉起 Docker）。**跑起来的那套**的判据在 Go 侧：`src/internal/web`（deploymode/ask 的装配与金标测试）、
`src/internal/selfcheck`（`runselfcheck` 的用例）、`src/internal/settings`（catalog 守卫）。

（v0.56.85 复核：`tests/test_deploy_mode.py` 里 7 个 `def test_` 对得上。**本轮没有运行任何测试**
（硬规则），只数了函数、对过行号。）

## 6. 相关文件

| 这件事 | 现在的落点 |
|---|---|
| 取值归一 / 冲突判定 / 要求块 | `src/internal/web/deploymode.go`（`Normalize:52` / `IsContainerForm:68` / `WantsContainers:73` / `Conflict:76` / `RequirementBlock:93`） |
| 默认配置新增 `[deploy] mode` | `src/internal/config/default_config.toml:113-117` |
| 设置页「部署方式」项（choice） | `src/internal/settings/catalog.json:26-42` |
| 自检的 `deploy_mode` 输入（local 跳过 Docker / auto 降级） | `src/internal/selfcheck/runselfcheck.go`（`Options.DeployMode` `:74-75`、默认值 `:93`、local 跳过 `:113`、auto 降级 `:149-166`、`docker_cli` 那一行 `:225-235`） |
| 入口贯通（CLI `--deploy-mode`、`POST /api/ask`、会话上下文） | `src/internal/cli/tree.go:357/718`（`--deploy-mode`）、`src/internal/cli/run_diagnose.go:28/31/122/133/235`、`src/internal/cli/run_ask.go:65`、`src/internal/httpapi/ask_http.go:12-33`、`src/internal/web/ask.go:183-195`、`src/internal/web/sessions.go:368-378`、`src/internal/agent/textblocks.go:41-60`、`src/internal/llm/prompts.go:96-97` |
