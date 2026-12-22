# 本地部署（local 形态）用法

> 状态：**内容核对到 v0.56.46**（首次落地 未标注）｜文档地图：[README.md](../README.md)
> **一句话：已经有源码的项目（Java/Node/Python/Go…）不走容器，直接在宿主机构建、启动、验证 —— 这就是 `local` 形态，本文只讲怎么用。**
>
> **维护（改动时看这段）**：
> - 引擎实现落点：`src/internal/intake`（`discover.go::PrepareProject` 接入 + `detect.go` 形态识别 + `steps.go::DeriveLocalSteps` 步骤推导）与 `src/internal/verify`（`script.go::VerifyLocal`）；
> - ⚠ 组件表是判据：`src/internal/services/services.go` 共 **23 个组件 = 16 类依赖 + 7 个脚手架专用**（见 [dev/flowchart.md](../dev/flowchart.md) 的同一条判据）；
> - ⚠ 页眉版本号**故意留 v0.56.46**：本轮只核了"代码在哪 / 命令怎么跑"这一面 —— §4 的端口证据链、§5 各栈实测列、§7.1 复用表、§9.1 实测段**没有逐条重核**，行号会漂 ⇒ 按符号名搜；
> - §7.2 / §7.3 说的旧事项**已全部落地**（`endpoints` 才是能打开的地址、端口冲突的 `conflicts` 状态已在产品里），读作**已生效的历史交代**；
> - 旧现场经过已归档：[archive/local-deploy-legacy.md](../archive/local-deploy-legacy.md)。

---

## 1. 什么时候用 local

| 场景 | 建议形态 |
|---|---|
| 已有源码仓库（Spring Boot / Express / FastAPI / Go 服务…），想直接跑起来 | **local** |
| 项目自带 `docker-compose.yml` / `Dockerfile` | compose / dockerfile（不用本文） |
| 想让 DeployFix 生成一个工程（你没有现成项目） | 模板库（目前只产出容器形态；见 §8） |
| 需要跟宿主工具链强绑定（JDK 版本、本机 GPU、本机 Ollama） | **local** |

---

## 2. 快速开始

```bash
# ① 直接部署（推荐）：识别 → 构建 → 启动 → 端口验证
deployfix up /path/to/my-project

# ② 自然语言入口（意图自动判定为部署）
deployfix ask "把 /path/to/my-project 在本地跑起来"

# ③ 部署卡住了 / 改了配置起不来 → 排障
deployfix diagnose /path/to/my-project
deployfix ask "这个项目启动就报错" --project /path/to/my-project
```

`up` 会先打印**部署预检表**（部署方式 / 技术栈 / 运行时 / docker / 依赖编排），然后进入 Agent 循环；
过程中的构建、启动命令按审批分级执行（T1 项目内写操作首次确认一次）。

---

## 3. 它自动做了什么

```text
接入（`intake.PrepareProject`）
  ├── 形态识别：compose > dockerfile > script > systemd > helm > k8s > local
  ├── 技术栈：java / node / python / go / rust / dotnet / php / make
  ├── 本地构建步骤（`intake.DeriveLocalSteps`，按栈推导）
  ├── 健康目标：从配置/脚本/入口文件推出端口
  └── 依赖编排（仅 local 启用）：Spring 配了 MySQL 数据源 → 自动起 MySQL 容器并等就绪
        ↓
Agent 循环：按步骤构建 → 后台启动 → 验证
        ↓
验证（`verify.VerifyLocal`）：**端口是权威**（服务可访问=成功）；无端口才看后台进程；
                     既无端口目标又无后台进程 → 直接判失败（防空转）
```

> **可交互配图（架构图工作台）**：[图：部署形态识别与分流（工作流图）](../.archify/workflow-deploy-mode-routing-20261014-144500/deploy-mode-routing.html)
> —— 七类形态的识别优先级与各自的验证判据画成 standalone HTML，含容器/宿主/集群/本机四条运行时分带。

关键点：**依赖编排只在 `local` 形态启用**——`src/internal/deps` 会读你的 `application.yml`/`pom.xml`/`requirements.txt`
静态探测依赖（MySQL/PostgreSQL/Redis/Kafka…共 16 类；组件表在 `src/internal/services/services.go`：
23 个组件 = **16 类依赖** + 7 个脚手架专用），生成 `deployfix-deps.yml` 并启动，
宿主机连 `localhost:<端口>` 即可，不需要你自己装数据库。

---

## 4. 端口从哪来（实测）

识别结果来自以下规则（用真实样例跑出来的）：

| 项目 | 端口来源 | 实测识别 |
|---|---|---|
| Maven/Spring | `application*.yml` 的 `server.port`（或 properties / 源码 `new InetSocketAddress(…)`） | `java / local(maven) → 8080` |
| Gradle | 同 Maven 规则 | — |
| Node | ① `package.json` scripts 的 `PORT=` / `--port ` / `port=` → ② `.env*` 的 `PORT=` → ③ 入口文件 `app.listen(3000)` / `listen(process.env.PORT \|\| 3000)` → ④ 前端框架默认端口 | 见下方**证据链** |
| Python | `app.py`/`main.py`/`server.py`/`run.py` 里的 `port = 8000` | `python / local(python) → 8000` |
| 多模块 monorepo | 主组件 + `backend/`、`frontend/` 等子目录各推一个端口 | `java 8080 + frontend(node) 5173` |

### Node 端口证据链（v0.11.7 起）

按证据强弱依次尝试，**取到就停**：

| 顺序 | 证据 | 例子 |
|---|---|---|
| ① | `package.json` scripts | `"start": "PORT=3000 node server.js"` → **3000** |
| ② | `.env` / `.env.local` / `.env.example` 等 | `PORT=3100` → **3100** |
| ③ | 入口文件（`server.js`/`app.js`/`index.js`/`src/*`/`bin/www`…） | `app.listen(process.env.PORT \|\| 3200)` → **3200** |
| ④ | 前端框架默认端口 | vite **5173** / next·CRA **3000** / angular **4200** / vue-cli·webpack **8080**（`vite.config` 里写了 `server.port` 以它为准） |
| ⑤ | 都没有 | **不猜端口**（返回 None） |

> **历史行为**：v0.11.6 之前，①认不到就无脑返回 5173（Vite 默认值）——纯 Node 服务
> （`"start": "node server.js"`，实际监听 3000）会被拿去探 5173，服务明明起来了也判"未验证通过"。
> 现在只有**确属前端开发服务器**（有 vite/webpack/next/angular 配置或依赖）才回落默认端口；
> 其余情况不再瞎猜：没有端口目标时，验证改以**后台进程是否存活**为准（`§3`）。

```jsonc
// 现在都能正确识别
"scripts": { "start": "node server.js" }        // + .env 里 PORT=3000 → 3000
"scripts": { "start": "node server.js" }        // + server.js 里 app.listen(3000) → 3000
"scripts": { "dev": "vite" }                    // + vite.config.js → 5173
"scripts": { "start": "node server.js" }        // 无任何线索 → 不猜（不误报 5173）
```

---

## 5. 各栈示例

### 5.1 Java（Maven / Spring Boot）

```bash
deployfix up /mnt/d/projects/my-spring-app
```
- 识别：`stack=java`、`local_hint=maven`、端口取 `application.yml` 的 `server.port`（默认 8080）
- 自动步骤：`./mvnw -q -DskipTests package`（项目自带 wrapper 时）或 `mvn -q -DskipTests package` → `java -jar target/*.jar`
- 依赖：`application.yml` 里若有 `jdbc:mysql://localhost:3306/...` → 自动编排 MySQL 容器

**Maven 不需要你预装**（v0.12.0）：四级自动对齐——项目自带 `mvnw` → 本机 `mvn`（版本够）→
自动装到 `~/.deployfix/tools`（免 root）→ 容器兜底。详见 [docs/ops/toolchain.md](../ops/toolchain.md)。
**JDK 仍需本机具备**（版本要满足 pom 的 `java.version`；容器兜底自带的 JDK 以镜像为准）。

### 5.2 Node

```bash
deployfix up /mnt/d/projects/my-node-app
```
- 自动步骤：`npm ci`（有 lock）→ `npm run build`（若有）→ `npm run dev/serve`
- 端口：按 §4 证据链自动推断（scripts → `.env` → `listen()` → 前端默认）；实在没有线索就**不猜**，
  验证改看后台进程是否存活

### 5.3 Python

```bash
deployfix up /mnt/d/projects/my-fastapi-app
```
- 自动步骤：`pip install -r requirements.txt`（或 `poetry install` / `uv sync`）→ `python main.py`
- 端口：入口文件里的 `port = 8000`

### 5.4 多模块 monorepo（backend + frontend）

目录里同时有 `backend/pom.xml` 与 `frontend/package.json` 时，会**分段给出两套步骤与两个健康目标**：

```bash
mvn -q -DskipTests package
java -jar target/*.jar

# 次级组件（frontend，node）:
npm ci (或 npm install)
npm run dev / serve dist
```
健康目标：`local:8080`（后端）+ `frontend:5173`（前端）。

---

## 6. 部署前环境体检（强烈建议）

```bash
deployfix ask "部署这个项目需要什么环境" --project /path/to/my-project
```

它会从**机器可读源**提取需求并与本机对比（表格 + 缺口清单）：

| 需求源 | 提取内容 |
|---|---|
| `pom.xml` | `<java.version>` / `maven.compiler.source` |
| `build.gradle(.kts)` | `sourceCompatibility` / `languageVersion` |
| `package.json` | `engines.node` / `engines.npm` |
| `.nvmrc` / `.node-version` | node 版本 |
| `pyproject.toml` | `requires-python` |
| `go.mod` | `go 1.x` |
| `Dockerfile` | `FROM <base>:<tag>` |

版本语义是**宽松系列**（需 `17`、本机 `17.0.9` 满足；需 `22`、本机 `18.x` 不满足），
缺口会给"需要准备"清单。

**构建工具链的缺口会自检时直接补齐**（v0.12.0）：`deployfix selfcheck <项目>` 发现缺 `mvn`/版本过旧时，
自动装到 `~/.deployfix/tools` 或写容器 shim；`deployfix tools list` 可随时查看。详见 [docs/ops/toolchain.md](../ops/toolchain.md)。
系统包级安装（apt 装 JDK 等）仍需你手动完成（sudo 被策略禁止）。

---

## 7. 常见坑

| 坑 | 现象 | 处理 |
|---|---|---|
| Node 端口识别不到 | 验证提示"无任何可观测目标"（引擎不再瞎猜 5173） | 把端口写进 scripts（`"start": "PORT=3000 node server.js"`）或 `.env` 的 `PORT=`，也可在入口写 `app.listen(3000)` |
| 缺构建工具链（Maven/Gradle） | 构建报 `mvn: command not found` | **v0.12.0 起自检自动对齐**（项目 wrapper → 本机 → 用户级安装 → 容器）；也可 `deployfix tools install maven` |
| 本机 `mvn` 版本过旧 | 插件/编译行为异常（如 apt 的 3.6.3 对 3.8+ 项目） | 自检会判定"过旧"并自动装新版到 `~/.deployfix/tools`；`tools list` 看当前生效版本 |
| 缺 Node/Python 运行时 | `npm: not found` / `python3: not found` | 这两类暂未纳入自动对齐（属系统包，需你自己装）；先跑 §6 体检看缺口 |
| 首次构建很慢 | 下载依赖几分钟（Maven/前端） | DeployFix 命令超时上限 25 分钟；网慢可先手动预热依赖 |
| 服务没后台启动 | 验证提示"无任何可观测目标" | 让 Agent 用后台方式启动（`exec_command background=true`），或确认端口目标存在 |
| 端口被占 | 启动报 `EADDRINUSE` | `deployfix ask "启动报端口占用"` 让 Agent 定位；或换端口 |
| WSL 里的 Windows 进程 | 进程"已退出"但服务其实在跑 | **以端口为准**（引擎已如此判定）；清理用 Windows 侧 `taskkill` |
| 纯库项目 | 提示"疑似纯库项目（package.json 无启动脚本）" | 指向具体服务子模块目录再部署 |
| 改了配置没生效 | 老进程还占着端口 | `deployfix gc --kill-stale` 清理残留后台进程 |

---

## 7.1 重复部署同一个项目：增量复用（v0.56.49）

同一个项目第二次、第三次部署时，**已经做完的事不会再做一遍**。会话开始前妙手会只读地扫一遍
目标目录，把"上次的成果还在不在"变成事实，写进会话上下文（确认卡上也会先说一句）：

| 探测项 | 判据 | 成立时会发生什么 |
|---|---|---|
| 代码已在 | 目录是 git 仓库、且来源与本次一致（`origin` 归一化后比较） | **跳过 `git clone`**（要更新就 `git fetch` / `git pull`） |
| 已构建 | Maven `target/*.jar` / Gradle `build/libs/*.jar` 比源码新；前端 `dist/`、`build/` 同理 | **跳过构建**（`mvn package` / `npm run build`） |
| 依赖已装 | `node_modules`（带包数）或 `.venv` 存在，且锁文件不比它新 | **跳过装依赖**（`npm install` / `pip install`）；真需要时用增量安装，别删目录重来 |
| 环境补丁 | 项目启动脚本里（`.deploy/*.bat`、`scripts/*.sh`…）与上次会话命令里的 `JAVA_HOME` / `NODE_OPTIONS` / `MAVEN_OPTS` 等 | **直接照用**，不再每条会话重新试错 |

纪律（写在提示词里，也写在这一节）：

- **跳过的前提是事实成立**：源码比产物新、`node_modules` 被删、jar 不在 → 该重建就重建，
  并在结论里说明为什么没复用（不会为了省时间假装复用）；
- 环境补丁要作用于**真正执行构建/启动的那条命令**（写进项目启动脚本或同一条命令里），
  不假设系统全局已经配好（一台机器上可能装了多个 JDK/Node）；
- 只记**工具链/运行时**键：`PATH`、业务密钥一律不记（铁律：密钥永不落盘）。

从 git 仓库部署时，**同一个仓库的已有克隆不再是错误**：以前要求"空目录或不存在"，
否则 409 让你换目录；现在直接复用那个目录（= 增量部署）。换成另一个仓库的地址、
或目录里是别的东西，仍然拦下并说清原因（"该目录当前是另一个仓库：…"）。

相关实现：`src/internal/reuse`（`reuse.go`：只读探测 `Inspect` + 渲染成会话上下文块 `Render`）、
`src/internal/intake/deployopts.go::RequirementsBlock`（拼进首条消息）、
`src/internal/deployed`（`register.go` 的 `RegisterOptions.EnvPatches`，
补丁跨会话沉淀，界面「我的项目 → 详情 → 环境补丁」可核对）。

---

## 7.2 访问地址从哪来（`endpoints`）

local 项目常常是**多组件**的：后端 8080 + 前端 9527。要分清两个不同的东西：

| 字段 | 长什么样 | 语义 | 用在哪 |
|---|---|---|---|
| `health_targets` | `local:8080`、`frontend:9527` | **服务标签**（compose 网络里的服务名；local 形态下退化成子目录名 / `local`） | 健康探测、"起了几个组件"的判断 |
| `endpoints` | `http://localhost:8080`、`http://localhost:9527` | **真能打开的地址** | 结果卡「访问地址」、`打开应用` 按钮 |

`endpoints` 由后端按形态给出：local/script 是宿主上的服务 → `http://localhost:<port>`；
容器只有 `ports:`（宿主映射）才给；`expose:`、k8s、systemd **一律不给** —— 拿不准就不给
一个点不开的链接。多组件时按端口给多个按钮（`打开 8080` / `打开 9527`）。
字段的完整形状（含 `conflicts`）见 [web-api.md](../dev/web-api.md) §2.4。

> 旧的"结果卡把 `health_targets` 当地址"那段经过与当时的原文已归档：[archive/local-deploy-legacy.md](../archive/local-deploy-legacy.md)

## 7.3 端口冲突：两个项目不能同时用同一个端口

`D:\test`（8080/9527）与 `D:\test2`（8080/5173）**都声明了 8080** 时，先起一个、再起另一个必然失败
（而且失败时最容易发生的坏事是"去动对方进程"）。判据分两层：**登记重叠**（纯比较，免费，没启动也能
看出"将来会撞"）＋ **真占用者**（`netstat`/`ss` → pid → 命令行 → 顺父链认出是不是妙手自己的项目；
只在端口真的有人应答时才去查，列表页不为每个端口跑一遍 netstat）。想彻底避免：给其中一个项目换端口
（compose 改 `ports:` 映射；local 改启动脚本/配置）。v0.56.190 起部署确认卡**不再问端口**
（仓库前后端共存时本来就该有多个端口），端口由模型按项目实际定；要限定范围就在部署中
回答模型的提问，或用 CLI / API 的 `--port` / `port` 显式指定。

界面怎么摆、状态怎么判（`conflict` 状态、"别人的端口"不算"你在跑"、启动被拦下、不重复起）
见 [web-api.md](../dev/web-api.md) §2.4 的 `/api/v1/deployed` 两行。两条铁律：
**绝不替你停掉别人的服务**；结束占用进程前**必须核对命令行**（防 pid 复用误杀）。

> 旧的两段现场经过（v0.56.52 的列表红标签/抽屉按钮、v0.56.53 的状态与启停归属）已归档：
> [archive/local-deploy-legacy.md](../archive/local-deploy-legacy.md)

---

## 8. local 与容器形态的取舍

| | local | compose/dockerfile |
|---|---|---|
| 需要宿主工具链 | 是（JDK/Maven/Node/Python…） | 只需 Docker |
| 构建速度 | 首次慢（下依赖），后续快 | 每次镜像构建较慢，但可缓存 |
| 环境一致性 | 依赖本机（版本漂移风险） | 强（镜像固定） |
| 验证方式 | **端口权威** + 进程 | 容器 Up/健康检查 + 端口/HTTP |
| 依赖服务 | 自动编排成容器（仅 local 启用） | 同 compose 网络内 |
| 适合 | 开发/联调、GPU、需要本机资源 | 交付/复现/生产 |

> 想用容器化交付但当前是 local 项目？可以先让 DeployFix 用 local 跑通并排障，再据此写 Dockerfile——
> 排障沉淀的案例会进知识库，后续遇到同类项目可直接命中。

---

## 9. 部署完的收尾

```bash
deployfix status                    # 会话状态 / 耗时 / tokens
deployfix report <session_id>       # Markdown 审计报告（命令表 + patch diff）
deployfix replay <session_id>       # 终端回放
deployfix rollback <session_id>     # 回滚文件快照（local 会提示残留后台进程）
deployfix gc --kill-stale           # 清理残留后台进程 / 孤儿目录
```

### 9.1 「我的项目」里的本地形态（v0.56.43，界面侧）

部署成功后它会出现在左侧「我的项目」页，界面上这几件事**真的能用**（都能定位到代码）：

| 界面动作 | 实现（Go） | 说明 |
|---|---|---|
| **看日志** | `src/internal/deployed/lifecycle.go` 的 `Env.Logs()` → `localLogs()` | 汇总两处**真实来源**：该项目的后台服务输出（`procs.json` 里记的日志路径）与部署会话的命令输出（`sessions/<id>/logs/*-run.err\|out`），分段标注并给出文件路径；找不到就如实说「没留下日志」 |
| **启动 / 停止 / 重启** | `src/internal/deployed/lifecycle.go` 的 `Env.Start/Stop/Restart` | 本地形态按**登记的全部启动命令**（`start_cmds`）**逐条**起来（后端+前端…），并再次登记进 `procs.json`（所以「停」停得掉）；没记录启动方式 → 明说「请点重新部署」，不假装。**v0.56.46 修的真 bug**：以前只记/只起"最后启动的那一条"（= 前端），点「启动」永远拉不起后端，而登记的端口是后端的 → 界面显示「未知状态」 |
| **打开目录 / 打开日志目录** | `src/internal/deployed/lifecycle.go` 的 `Env.OpenFolder()` / `Env.OpenPath()` + `POST /api/v1/open-folder`（`src/internal/httpapi/httpapi.go`） | 真调系统文件管理器（Windows `cmd.exe /c start ""` / macOS `open` / Linux `xdg-open`，见 `lifecycle.go:718-728`）；**远程目标**如实拒绝。工程目录永远是「部署到哪个目录」那一项 —— **仓库地址（git URL）绝不进 `root`**（`register.go` 会直接拒收，v0.56.46）；老版本留下的"工程目录 = https://…"假登记会在会话收尾回填时自动清掉，界面上也会当面标出 |
| **结束占用进程** | `src/internal/procs/procs.go::Holders()` + `POST /deployed/{id}/stop-holders` | 针对**不是妙手启动的**进程：界面先展示完整命令行，确认后逐个**核对命令行**再杀（对不上就跳过，防 pid 复用误杀） |

> 「启停不再失效」的关键在**会话收尾回填**：部署会话结束时把真实端口 / 启动命令 / 启动脚本 /
> 日志位置写回登记（`src/internal/web/backfill.go::BackfillDeployed`）—— 在此之前本地形态登记里的端口常常是 0、
> 也没有启动方式，界面上的按钮点了当然「没反应」。
> **v0.56.46 补齐**：回填写的是**全部**端口（`ports`，来自全部健康目标 + 本次真的起过的服务）
> 与**全部**启动命令（`start_cmds`，按真实启动顺序；本次会话优先，再补还活着的历史服务），
> 状态按全部端口探活（`1/2 个端口在监听` 会把没起来的那个点名）。
> 更早的登记（v0.56.43 那版回填只留了"最后启动的那一条"）**不必重新部署**：
> 第一次点「启动」时会从会话库 `sessions.db` 的 `commands` 表里把 **`exit_code IS NULL`**
> 的命令（= 会话结束时仍在跑的常驻服务）补进登记并落盘（`src/internal/deployed/lifecycle.go` 的
> `Env.RefreshStartCommands()`，事实来源、不猜）。用户机器实测：`D:\test2` 的老登记只有前端一条，会话记录里后端+前端两条
> 的 `exit_code` 都是 `NULL` → 点一次「启动」两条都会起来。

> 注：`local` 形态目前**没有**"生成工程"的内置模板（模板库 16 个全是容器形态）。
> 如果你希望模板库也能产出 local 骨架（node/python/spring-boot 等），可以按 `docs/dev/onboarding.md` §6.6
> 加模板：只写源码骨架 + 构建标记文件（`pom.xml`/`package.json`/`requirements.txt`）且**不写 compose**，
> 形态就会自动被判为 local——无需改引擎。
