# 修复计划：「部署成功后再启动后端起不来」+「项目卡默认打开后端端口」

> 状态：**内容核对到 v0.56.105**（首次落地 v0.56.105；§0–§10 是 2026-10-17 的审查结论与计划原文，
> §11 是同一版按这份计划施工完的结果与三处「评估后不做」的理由）｜文档地图：[README.md](../README.md)
>
> 本文 §0–§10 是**审查结论 + 修复计划**（写作时不含代码改动），§11 才是施工记录。
> 取证现场：会话 `scdfe646662`（`D:\LabSystem`，RuoYi 前后端 + MySQL + Redis），
> 登记时间 2026-10-17 15:57:55，取证时间 2026-10-17 16:1x。
> 代码基线：**v0.56.103**（HEAD `265c435`）—— 审查读的就是这份树。
> 之后 v0.56.104（HEAD `abd41ce`）只动了提问闸门（`live.go` / `scopewatch.go` / `sandbox/policy.go`）、
> 设置与金标刷新，**未触及本文涉及的任何一个文件**（已用 `git show --stat abd41ce` 核对）。

---

## 0. 一句话结论

两个现象**不是同一个 bug**，但它们是同一处设计缺陷的两面：

> **`deployed.json` 的 `form` 这一格被迫同时回答两件不相干的事 ——「这套东西怎么起」和「人该点哪里」。**

- 第一件事被压成了 `local` / `compose` 二值 ⇒ **混合形态（中间件 compose + 前后端本地进程）在这个二值里根本表达不出来**，于是「再启动」只起容器、前后端一条都不跑。
- 第二件事被压成了 `port` + `url` 两格 ⇒ **它们只认「机器就绪判据」，不认「人该打开哪个」**，于是默认打开落到后端端口。

修复方向**不是加一层"项目类型识别"**（那会变成第 4 份互相漂移的判据），而是：

1. **把「形态」从登记字段改成运行时三态判定**（容器面 / 本地面 / 中间件面各自独立）—— 老登记自动受益，不动冻结的 22 格；
2. **把「入口」变成一条显式的排序事实**（旁路 sidecar 的数组首元素 = 人该点的那一个），判据按「用户指定 > 前端工程实际监听端口 > 反向后端代理目标排除」三级。

**需要新增的那一步是「入口判定」，不是「类型识别」。** 详见 §5。

---

## 1. 用户报的两个现象（原话）

> 「找出 Deployfix 中最新会话中为什么部署成功后再次启动时后端启动不起来，然后我的项目中的项目卡的打开选项仍然默认是后端的端口，而不是前端，是否需要增加一步识别来确认项目是什么类型的然后再填写打开项后面的默认打开 URL」

拆成两问：

| # | 现象 | 现场证据 |
|---|---|---|
| ① | 部署成功过，之后再点「启动」，后端起不来 | `8080` 无人监听、无 `java` 进程；`3307/6379` 也不在听；卡片仍显示「运行中」 |
| ② | 项目卡「打开」默认指向后端端口 | `deployed.json` 里 `port=3307`、`url=http://localhost:3307`；`access_points[0] = {port:8080, kind:"frontend"}` |

---

## 2. 取证方法与现场事实（全部实测，不是推断）

### 2.1 磁盘与登记

`~/.deployfix/deployed.json` 的 LabSystem 行（关键 8 格）：

```
form        = "compose"
root        = "D:\\LabSystem"
entry       = "D:\\LabSystem\\docker-compose.yml"
port        = 3307                 url = "http://localhost:3307"
ports       = [3307, 6379]
start_cmds  = [["cmd","/c","start","","java","-jar","ruoyi-admin.jar"],
               ["cmd","/c","npm","run","dev"]]
start_cwd   = "D:\\LabSystem\\RuoYi-Vue\\ruoyi-admin\\target"
last_result = "partial"            session_id = "scdfe646662"
```

- `D:\LabSystem\docker-compose.yml` **只有 `mysql`(3307:3306) 与 `redis`(6379) 两个 service**，没有前端、没有后端。
- `D:\LabSystem\.deployfix\` 里**只有 `login-smoke.ps1`，没有 `middleware.json`**。
- `~/.deployfix/sessions/scdfe646662/access_points.json`：

```json
[{"label":"","port":8080,"url":"http://localhost:8080","kind":"frontend"},
 {"label":"","port":80,  "url":"http://localhost:80",  "kind":"frontend"}]
```

- `~/.deployfix/procs.json` **只剩一条**：pid 35452、`cwd D:\LabSystem`、`argv ["cmd","/c","npm","run","dev"]`。
  → 后端那条从来没被记成"妙手起过的进程"。

### 2.2 运行态实测（16:1x）

| 端口 | 谁在听 |
|---|---|
| `::` :80 | pid 28824 = `node ...\vite\bin\vite.js`（前端，活着） |
| `127.0.0.1:8988` | pid 18232 = `DeployFix.exe engine serve`（引擎本身） |
| `8080` | **无** |
| `3307` / `6379` | **无**（Docker Desktop 未起，`wsl docker ps` 报 `failed to connect to the docker API at unix:///var/run/docker.sock`） |

进程树：`35452 cmd /c npm run dev` → `45140 node npm-cli.js` → `22896 cmd /c vite` → `28824 node vite.js`。
`20884`（`bg_pids.json` 里那条）已不存在。

### 2.3 会话 transcript 里的命令真身（`exec_command` 逐条）

| 行 | argv | cwd |
|---|---|---|
| 46 | `docker compose --project-directory D:\LabSystem up -d` | — |
| 56 | `cmd /c mvn -B -DskipTests package` | `D:\LabSystem\RuoYi-Vue` |
| 66 | `cmd /c start "" java -jar ruoyi-admin.jar` | `D:\LabSystem\RuoYi-Vue\ruoyi-admin\target` |
| 72 | `cmd /c npm run dev` （background） | `D:\LabSystem` |
| 68 | `wait_service_ready(port=8080)` | — |
| 74 | `wait_service_ready(port=80)` | — |
| 70 | `http_probe(http://127.0.0.1:8080/captchaImage)` | — |
| 76 | `http_probe(http://127.0.0.1/)` | — |

> **行 68 早于行 74** —— 这一条直接解释了 `access_points.json` 为什么把 8080 写在 80 前面（见 §3.2）。

### 2.4 后端日志时间线（`D:\home\ruoyi\logs\sys-info.log` / `sys-error.log`）

```
15:55:07.759  Starting RuoYiApplication using Java 17.0.11 with PID 13652
              (D:\LabSystem\RuoYi-Vue\ruoyi-admin\target\ruoyi-admin.jar started in ...\target)
15:55:17.542  {dataSource-1} inited
15:55:27.198  Started RuoYiApplication in 20.179 seconds        ← 后端真的起成了
15:55:40      vite 起来，监听 :80
15:57:55      写入 deployed.json
15:58:28.857  i.l.c.p.ConnectionWatchdog - Reconnecting, last destination was localhost/127.0.0.1:6379
15:58:34.453  同上
15:58:46.853  同上
15:58:47.681  [http-nio-8080-exec-18] ERROR TokenService 获取用户信息异常 'Redis command timed out'
15:58:57.706  同上
```

⇒ **Redis 在 15:58:2x 被停掉，后端随即崩**。之后再点「启动」，`form=="compose"` 直接短路去 `compose up -d`，**`java` 与 `npm` 两条本地命令一次都没被执行**。

### 2.5 一个很容易看漏的事实：部署成功 ≠ 一键启动能成功

部署时那两条命令是 agent 用 `exec_command` **手工**跑的（transcript 行 66 / 72）。
而「启动」按钮走的是 `deployed.Env.Start` → `localStart`，那是**完全另一条路径**：
它要重新拼 argv、重新算 cwd、重新走存活探针。**部署那次的成功对这条路径没有任何担保。**

---

## 3. 根因清单

### 3.1 问题①「再启动后端起不来」—— 6 条，按致命度排序

#### A. `form=="compose"` 短路：`Start` / `Stop` / `Restart` 三个动作全被容器面吃掉【致命，直接成因】

```go
// deployfix/src/internal/deployed/lifecycle.go:57-60
func (e Env) Start(item *registry.Item) map[string]any {
	if item.Str("form") == "compose" {
		return e.composeAction(item, "up -d")   // ← 后面 100 行全不跑
	}
```

同族三处：

| 动作 | 位置 | compose 分支做了什么 | 漏了什么 |
|---|---|---|---|
| `Start` | `lifecycle.go:57-60` | `compose up -d` | `startMiddleware` / `localStart` |
| `Stop` | `lifecycle.go:528-551` | `composeAction("stop")` | `stopProject(root)`（本地进程不停） |
| `Restart` | `lifecycle.go:602-610` | `composeAction("restart")` | 本地进程完全不重启 |
| `Status` | `actions.go:388-423` | `compose ps` 数 running | 本地进程死活**不可见** |

**为什么 LabSystem 会被打成 compose**：`web/backfill.go:272` + `:349-352`

```go
container := containerForms[factsStr(facts,"deploy_method")]   // :272
form := "local"; if container { form = "compose" }             // :349-352
```

`deploy_method` 只要命中 `compose`/`dockerfile`/`helm`/`k8s`/`deps`/`container`（`:551-555`）整行就记成 `compose`。
而 LabSystem 的 compose 里**只有两个中间件**，前后端是本地进程 —— 这种混合形态在这个二值里无处安放。

#### B. `Status` 只看容器 ⇒ 卡片骗人【高】

`actions.go:418-421`：容器有任何一个 `running` 就回 `{"state":"running","detail":"%d/%d 个服务在跑"}`。
LabSystem 容器 2/2 在跑（部署当时），8080 早就死了，卡片依旧打绿点。**用户没有任何线索去怀疑后端。**

#### C. `start` 命令被包成 `cmd /c start "" java -jar ...` ⇒ 妙手对后端零可见性【高】

- `bg-cmd-8fa119.tmp` **是 0 字节** —— `cmd /c start` 开的是**新控制台窗口**，输出不接管道。
- `lifecycle.go:383-423` `SpawnBackground` 的 1.2s 存活探针在这里**判不出真假**：`cmd.exe` 立刻退出（退出码 0），真正的 `java` 在新窗口里。
- 于是 `procs.json` 里没有后端那条、`listeningDescendants` 也抓不到、日志永远是空的。
- 失败时用户只能看到一句「命令执行了，但 1.2s 内就退出了」——**而那 1.2s 里它是活着的**。

#### D. 中间件 sidecar 读写路径断裂 ⇒ `middlewaresOf()` 生产上恒为 nil【高，是"地基"级别的】

```
写：internal/web/middleware.go:619-654  publishMiddlewareSidecar
      → <sessionDir>/middleware.json          ✅ 写了
      → <root>/.deployfix/start-middleware.cmd ✅ 写了
      → <root>/.deployfix/middleware.json      ❌ 从不写

读：internal/deployed/middleware.go:84      MiddlewareJSONPath(root)
      = filepath.Join(root, ".deployfix", "middleware.json")   ← 只读项目内那份
```

⇒ 除 `middleware_internal_test.go:75` 手工写入外，**生产路径上 `middlewaresOf()` 永远返回 nil**。
现场吻合：`D:\LabSystem\.deployfix\` 里没有 `middleware.json`。

后果：`startMiddleware`（`lifecycle.go:217-236`）按 spec 补脚本那一段永远空转；
`mergeMiddlewareStart` 那条「中间件是后端能连上数据库/缓存的前提」的提示也永远不会出现。

#### E. 中间件采集还漏了一层：`docker compose up -d`（不点名服务）整条被丢【中】

```go
// internal/web/middleware.go:257-272  parseMiddlewareComposeUp
if !upDetached || len(services) == 0 || !isInfraOnlyServices(services) {
	return middlewareSpec{}, false      // ← 现场这条就是不点名 ⇒ 采不到
}
```

现场命令是 `docker compose --project-directory D:\LabSystem up -d`（transcript 行 46），**一个服务名都没点**。

> 注：对 LabSystem 这一次，E 与 D 都不是直接成因（A 先把整条路短路了）。
> 但**修好 A 之后它们立刻变成新成因** —— 非 compose 形态的混合项目会走到 `startMiddleware`，
> 然后发现中间件面是空的，照样起不来。所以 D、E 必须与 A 同一批修。

#### F. `localStart` 没有"前一条失败就不起后一条"【中】

`lifecycle.go:247-355` 的循环是无条件按序 spawn：

```go
for _, argv := range cmds {
	cmdCwd := CommandCwdFor(argv, cwd, cwds)
	ok, message, pid := spawn(argv, cmdCwd, item)
	...
}
```

后端失败照样起前端 ⇒ 起来一个"代理打不通"的假绿壳（`bg-cmd-1fbbae.tmp` 末段那三次
`[vite] http proxy error: /captchaImage` + `AggregateError [ECONNREFUSED]` 就是这么来的）。

界面侧其实**已经想到了这一条**：`index.html:3557` 的 `startClusterComponents` 注释写着
「为什么后端没起来就停：前端的 API 代理指向后端端口…与其起一个假绿的壳，不如当面说清楚」——
但那段只在**多行登记**时生效；LabSystem 是**一行两条命令**，走的是 `localStart` 的循环，没有这个守卫。

---

### 3.2 问题②「打开项默认指后端端口」—— 5 条

#### G. `access_points` 的书写序 = agent 的探测序，后端天然在前【直接成因】

`portCollector.ports` 是**保序 append**（`accesspoints.go:153-156`），而端口来自
`observe()`（`accesspoints.go:183-197`）观察 agent 的工具调用。
transcript 里 `wait_service_ready(8080)` 在**行 68**，`wait_service_ready(80)` 在**行 74**
⇒ `access_points.json` 就是 `[8080, 80]`。

界面 `index.html:3441-3443`：

```js
const endpoints = deployedEndpoints(row);
const primary = endpoints.length ? endpoints[0] : null;   // ← 首元素即"打开"
const addr = (primary && primary.url) || row.url || ...
```

⇒ **首元素是谁，用户点开的就是谁。**

#### H. `kindForPort` 的判据顺序反了：端口表压过一切【直接成因】

```go
// internal/web/accesspoints.go:244-252
func kindForPort(port int, label string) string {
	if frontendPorts[port] { return "frontend" }        // ← 先判端口
	if IsInfraServiceName(label) { return "infra" }
	return "api"
}
// frontendPorts = {80, 8080, 8000, 3000, 4173, 5173, 8081}   // :53
```

**8080 在这张表里** → 永远判成 `frontend`，哪怕它是 Java 后端。
而 80 也在表里 → 两者同级 → 界面 `orderAccessPoints` 的稳定排序**原序保留** → 排序完全不起作用。

#### I. 采集器里的 `label` 全是空的 ⇒ 服务名这条路一点信息都没有【结构性】

`observe()`（`-197`）只带 port，不带 label：

```go
c.seedWith([]accessPointCandidate{{port: pyIntOrZero(port)}})   // label 缺省 ""
```

种子那条链本该补 label，但 `seedAccessPoints` 在 `PrepareProject` **之后**调一次
（`run.go:198`），那一刻 `D:\LabSystem` 还是空目录 ⇒ `intake.AccessPoints(profile)` 为空
⇒ `portsOf()` 空 ⇒ **一个 label 都没种进去**。

现场吻合：`access_points.json` 里两条 `"label":""`，且 **3307/6379 完全没出现**（种子从未生效）。

> 这正是 v0.56.82 那条教训的同族复发：**画像是会话起跑时算的快照，真实端口是 agent 在会话中途
> 才创造出来的**。v0.56.82 把"写盘"从起跑挪到了收尾，但**"补 label"这一步从来没补上**。

#### J. 登记行的 `port` / `url` 只认"机器就绪判据"，没有"人该点哪"这一维【结构性】

```go
// internal/intake/entryport.go:65-84
func EntryPort(targets []models.HealthTarget) (int, string)   // 只跳过 IsInfraService 的名字
// :95-104
func EntryPortFor(targets []models.HealthTarget, current int) int
```

这条链**只有"基础设施 vs 业务"一个维度，完全没有"前端 vs 后端"**。

LabSystem 推演（与现场 `port=3307` 完全对上）：
1. `facts.port` = 第一个非 0 端口 = **3307**（mysql 宿主端口）；
2. `currentIsInfra(targets, 3307)` ⇒ 归属是 `mysql` ⇒ **true** ⇒ 走 `EntryPort`；
3. `EntryPort` 遍历 targets：mysql 命中基础设施 `continue`、redis 也命中 `continue` ⇒
   循环走完 ⇒ `return fallback(3307), ""`；
4. `service == ""` ⇒ `EntryPortFor` **原样返回 current = 3307**。

⇒ **3307 不是"挑错了"，而是"这套事实里没有任何一个面向人的入口可挑"**。这一点很重要：
它说明**改 `EntryPort` 解决不了问题**（那不是 bug，是它只看 compose 里的服务）。

#### K. 登记表冻结 22 格 ⇒ "入口"这件事在 `deployed.json` 里无处存放【约束】

```go
// internal/registry/registry.go:43-55
// DeployedFields 对应 Python `Deployed` 的 22 个字段（顺序必须一致：`Dump()` 按它输出）
var DeployedFields = []Field{
	{"id", str0}, {"name", str0}, {"form", func() any { return "compose" }}, {"root", str0},
	{"entry", str0}, {"port", int0}, {"url", str0}, {"images", anyList}, {"source", str0},
	{"commit", str0}, {"deployed_at", str0}, {"last_result", str0}, {"last_message", str0},
	{"session_id", str0}, {"target", str0}, {"tags", anyList},
	{"start_cmd", anyList}, {"start_cwd", str0}, {"log_hint", str0},
	{"start_cmds", strLists}, {"ports", anyList}, {"env_patches", mapList},
}
```

> 注：`form` 的**默认值是 `"compose"`**（`registry.go:49`，为了对齐 Python 的默认值）——
> 所以一行只写了 `{"id":"x"}` 的老登记，`form` 读出来是 `compose` ⇒ 也会走 §3.1-A 的短路。

**没有 `kind`、没有 `entry_port`、没有 `access_points`。**
`group.go` 的文件头（`:10-14`）已经写死了为什么不能加：

> 那张表是 `registry.DeployedFields` 的**冻结 22 字段**，而 `deployed` 金标域的期望值由
> `regen.py` 跑 **Python 参考实现**生成 —— 参考实现结构上永远吐不出这两个键
> ⇒ 加一格就是两域金标必红、且 `regen` 修不回来。

⇒ **"入口"只能走旁路**（与 `deployed_groups.json` / `access_points.json` 同族）。这一点决定了 §6 的方案形态。

---

## 4. 现有防线为什么一条都没拦住

| 防线 | 位置 | 为什么失效 |
|---|---|---|
| 中间件先起 | `lifecycle.go:217-236` | compose 短路，**这段根本不被执行** |
| 中间件失败要提示 | `lifecycle.go:169-215` | 同上；且 `middlewaresOf` 恒 nil ⇒ note 也是空 |
| 端口归属判定 | `lifecycle.go:61-148` | 非 compose 才跑；且它判的是"端口有没有被**别人**占"，不判"后端起没起来" |
| 启动存活探针 1.2s | `lifecycle.go:38-40` | `cmd /c start` 让探针看不到真进程（C） |
| 前端排序 | `index.html:4777-4795` | 80/8080 同级 ⇒ 稳定排序 = 原序 |
| 服务名分类 | `accesspoints.go:244-252` | 端口表优先，且 label 全空（H+I） |
| 入口端口 | `intake/entryport.go` | 只有基础设施维度，没有前后端维度（J） |
| 金标域 | `deployed` / `detect` / `webapi` | 冻的是"字段与形状"，不冻"混合形态的启动语义" —— 这类缺陷金标结构上看不见 |

**共同点**：所有防线都假定「`form` 说了什么，这套东西就是什么」。**而混合形态不在这个假设里。**

---

## 5. 正面回答：要不要加「识别项目类型」这一步？

**要加的是「入口判定」，不是「项目类型识别」。而且"类型"这一层已经有三份判据了，再加会是第四份。**

### 5.1 现有的"类型"判据（已经三份了）

| 判据 | 位置 | 它说什么 |
|---|---|---|
| `ProjectProfile.Stack` / `Stacks` | `models/models.go:46-59`、`internal/intake` | 技术栈（java / node / go …） |
| `DetectDeployMethod` → `DeployMethod` | `internal/intake` | 部署形态（local / compose / dockerfile / k8s …） |
| `RoleFrontend` / `RoleBackend` | `internal/web/attach.go:46-49`、`:62-75` `canonicalRole` | 组件角色（**只在用户手动"接入另一个仓库"时才写**，且**不落 `deployed.json`**） |

`attach.go:316-329` 的 `buildComponent(role, location, root, options)` 会产出 `{role, location, root, port?, deploy_dir?}`，
写进 `<sessionDir>/attachments.json`。**现场 `~/.deployfix/sessions/scdfe646662/` 下没有 `attachments.json`**
⇒ LabSystem 这次部署**没有任何组件角色信息**，前后端只是同一 root 下的两条命令，角色从来没被记录。

如果再叠一层"项目类型识别"，就会出现：`Stack=node` 但 `DeployMethod=compose` 但前端在 80 但后端在 8080…
**四种判据打架时以谁为准？** 这就是 `go-architecture.md` §10.4 第 198 条点名的病。

### 5.2 真正缺的是一个「入口」事实，按三级证据取

| 级 | 证据 | 可靠性 | 现状 |
|---|---|---|---|
| 1 | **用户显式指定**（确认卡 / attach 的角色） | 最高 | `ask.go:668-683` 的确认卡**只有 `deploy_dir` 与 `port` 两问**，不问"哪个是入口" |
| 2 | **前端工程的实际监听端口**（`vite.config` 的 `server.port` / `NodeDevPort`） | 高 | 已有能力：`intake/ports.go:213 NodeDevPort`、`:279-289 nodeFrontendDefault`（能从 `vite.config.*` 里抠 `port:`）—— **但这条链的结果从来没流到 `deployed` / `access_points`** |
| 3 | **反向后端证据**：前端配置里的 proxy target = "谁**不是**入口" | 高（作为排除项） | 已有能力：`intake/backend.go:189 ProxyTargets`、`:217-249 viteProxyTargets`（现场能解析出 `localhost:8080`）—— **只用在 `requiredservices.go:115 backendHintOf`，没用在入口判定上** |

**结论**：不需要新造识别器。**需要的是把已有的 2、3 两条证据接到"入口"这个判据上**，
并给用户一个第 1 级的显式入口（可选）。

### 5.3 所以要新增的那一步，长这样

```
入口判定（entryPortOf） —— 输入全是既有事实，不新增登记字段
  ① 候选集 = access_points 里的端口（观察到的 + 种子给的）
  ② 剔掉 ProxyTargets 里的端口      ← 反向证据，"后端不是入口"
  ③ 剔掉 IsInfraService(label) 的    ← 已有的基础设施维度
  ④ 剩下的：kind=="frontend" 优先；仍并列时按端口升序（80 < 8080）
  ⑤ 一个都不剩 ⇒ 不猜（回落到老口径，卡片上如实说"没识别出入口"）
```

**这一步放在哪**（**两处，缺一不可**，理由见 P0-4 那条 `seedWith` 先到先得的注）：

- **时刻 ①：会话起跑**（`run.go:198` 旁边）—— `seedBackendTargets(profile.Root)`，
  把 `ProxyTargets` 里 `Port > 0` 的端口以 `role:"backend"` 种进采集器。
  **这一笔决定 `kind` 判得对不对**（`kindForPort` 里"先判后端"靠的就是它）。
  ⚠ 但这一刻 `root` 往往还是空目录 ⇒ 种进去的可能是空的，所以还要有时刻 ②。
- **时刻 ②：会话收尾**（`run.go:128` 那段 finally 里，`publishAccessPointsSidecar` 之前）——
  再调一次 `seedBackendTargets(profile.Root)`（此时目录已就位），然后 `entryOrderOf(points)`
  排一次序，**把结果按顺序写进 sidecar**（数组首元素 = 入口）。
- **时刻 ③：读列表时兜底**（`web.go:596-627` `ListDeployed` 里 `deployedRowEndpoints` 之后）——
  sidecar 丢了 / 是老的（kind 全空），用运行态再排一次。

> **为什么排序能靠"数组顺序"表达，而不加字段**：`endpointsFromAccessPoints` 只认数组、
> 且会重算 `kind`（`accesspoints.go:372-398`）。**顺序**是既有结构里唯一还能用的表达力 ——
> 而界面 `primary = endpoints[0]`（`index.html:3442`）正好就认这个顺序。

**不做**：不在 `deployed.json` 加字段、不在 `ProjectProfile` 加"项目类型"、不改 `EntryPort`（金标冻着）。

---

## 6. 修复计划

分三批，**每批一个版本、可单独验收、可单独回滚**。
批次划分的唯一原则：**P0 结束用户报的两个现象就都不再复现**；P1/P2 是防复发。

### P0 —— 止血（一个版本，约 6 个文件）

> 目标：LabSystem 这种「中间件 compose + 前后端本地进程」点「启动」能把三条命令全拉起；
> 「停止 / 重启 / 状态」对本地进程也成立；卡片「打开」默认落到前端。

#### P0-1 把 `form` 二值判定换成运行时三态

**新增** `deployfix/src/internal/deployed/form.go`：

```go
// layoutOf 判断这条登记实际有几个可操作的面（**运行时事实，不是登记字段**）。
type layout struct {
	middleware []middlewareDeps   // 中间件面（修好 D 之后才非空）
	containers bool               // 容器面：form=compose 且 entry 真的在
	local      bool               // 本地面：StartCommands 非空
}

func (e Env) layoutOf(item *registry.Item) layout
```

判据（**全部是既有事实，零新增字段**）：

```go
local      = len(registry.StartCommands(item)) > 0
containers = item.Str("form") == "compose" && entry != "" && fileExists(entry)
middleware = middlewaresOf(item)          // 修好 D 之后才有内容
```

**改** `lifecycle.go:57-60`：

```go
func (e Env) Start(item *registry.Item) map[string]any {
	lay := e.layoutOf(item)
	// 纯容器项目（老行为）—— 逐字节不变
	if lay.containers && !lay.local && len(lay.middleware) == 0 {
		return e.composeAction(item, "up -d")
	}
	... 端口归属判定照旧（只在 lay.local 时才需要）...
	entries, failures, note := e.startMiddleware(item)          // ① 中间件
	result := map[string]any{}
	if lay.containers { merge(result, e.composeAction(item,"up -d")) }   // ② 容器
	if lay.local      { merge(result, e.localStart(item)) }              // ③ 本地
	return mergeStart(result, entries, failures, note)
}
```

`Stop` / `Restart` / `Status` 同族改造，**顺序反过来**（本地 → 容器 → 中间件）。

**硬约束（写进测试）**：
- `form=="compose" && local==false && middleware==[]` 的返回值**必须与 v0.56.103 逐字节一致**
  （这是绝大多数纯 compose 项目的形态，不能因为这次改动回归）。
- `Stop` 对本地进程仍**绝不许 `down`**（`lifecycle.go:527-551` 那条注释的纪律不变 —— 删容器/卷会丢数据）。

#### P0-2 `Status` 对三种面各自说实话

**改** `actions.go:385-423`：compose 分支不再 `return`，改成**先算容器面**再继续算本地面，最后合成：

```
detail = "容器 2/2 · 本地 0/2（后端没起）"
state  = running 仅当参与的所有面都 running；有一面 green 一面红 ⇒ "partial"
```

新增 `state: "partial"`（界面上给黄点 + 一句「部分在跑」）。
`index.html:3222-3231` 的 `DEP_STATUS` 表要加一格（**注意那张表是 `const`，加键不改既有键**）：

```js
// v0.56.104：混合形态（容器在跑、本地进程死了）以前会显示「运行中」——
// 用户报的「部署成功后再启动后端起不来」现场，卡片就是绿的。
partial: { dot: "◐", cls: "block", text: "部分在跑" },
```

> `cls: "block"` 会让圆点变警示色（与 `conflict` 同档）。**别用 `"ok"`** —— 那正是这次要治的假绿。

#### P0-3 `cmd /c start "" X` 归一化（治 C）

**新增** `deployfix/src/internal/deployed/lifecycle.go`：

```go
// StripStartWrapper 把 `cmd /c start "" X` 折成直接起 X。
// 为什么必须折：`start` 开的是新控制台窗口，输出不接管道 ⇒ 妙手对这个进程
// **零可见性**（拿不到 pid、拿不到日志、1.2s 存活探针判不出真假）。
func StripStartWrapper(argv []string) ([]string, bool)
```

识别：`argv[0]` 是 `cmd`/`cmd.exe` 且含 `/c`，`/c` 之后第一个词是 `start`（大小写不敏感），
跳过可选的 `""` 标题参数。

**调用点**：`localStart` 循环里 `argv = StripStartWrapper(argv)`，并在 message 里明说：

> 「后端那条命令原本是 `cmd /c start "" java -jar …`（开新窗口）。已改为直接拉起 ——
> 否则妙手看不到它的输出，进程死了也不知道。」

**风险**：有些程序确实需要 `start` 才能脱离父进程（GUI 程序）。**加一个开关**：
`DEPLOYFIX_NO_START_STRIP=1` 可关；默认折。

#### P0-4 入口判定接到 sidecar 的顺序上（治 G / H / I）

**改** `accesspoints.go`：

1. `accessPointCandidate` 加一格 `role string`（`"backend"` / `""`）；
2. 新增 `func (s *LiveSession) seedBackendTargets(root string)`：走 `intake.ProxyTargets(root)`，
   把 `Port > 0` 的那些以 `role:"backend"` 种进采集器；
3. `kindForPort(port, label)` → 拆成 `kindForAccessPoint(c accessPointCandidate) string`，**判据顺序反转**：

```
role == "backend"            → "api"        ← 先判后端（新）
IsInfraServiceName(label)    → "infra"      ← 再判基础设施（前提：label 真的有值）
frontendPorts[port]          → "frontend"   ← 端口表退到最后，只在前面都不成立时用
否则                          → "api"
```

4. `accessPointsFor()` / `endpointsFromAccessPoints()` 里改调新函数（**后者仍要重算 kind**——
   sidecar 可能被手改，这条纪律不变）；
5. 新增 `func entryOrderOf(points []any) []any`：按 §5.3 的五步排一次，**输出仍是同形数组**
   （不加信封、不加字段 —— 既有读取方 `endpointsFromAccessPoints` 只认数组）。

**改** `run.go`：在 **`:198` 那句 `session.seedAccessPoints(profile, sessionDir, opts.WriteFile)` 旁边**
（不是 `:128` 收尾那一段）调 `session.seedBackendTargets(profile.Root)`。

> ⚠ **为什么必须种在"起跑"而不是"收尾"**：`seedWith`（`accesspoints.go:130-158`）对 label 是
> **先到先得**的 —— `if point.label != "" { if _, seen := c.labels[point.port]; !seen { … } }`。
> 收尾时那些端口早被 `observe()` 以**空 label** 种进去了，再种一遍也补不上 label。
> 这也正是 §3.2-I 那条"label 全空"的机制层原因：**种子链在会话起跑时就空了**（目录还是空的），
> 而观察链永远只带 port。`role` 必须与 label 同一时刻种进去。

> ⚠ **接线守卫**：`accesspoints_internal_test.go:572/586/593` 逐字匹配
> `session.seedAccessPoints(profile, sessionDir, opts.WriteFile)` 与
> `session.publishAccessPointsSidecar(sessionDir, local.WriteFile)`。
> **这两行一个字都不许动** —— 新的调用加在它们旁边，不改它们。

**改** `index.html:4759-4795`：`isFrontendPoint` 改成「**`kind` 有值就以 `kind` 为准**，
`FRONTEND_PORTS` 只在 `kind` 缺失（老 sidecar）时兜底」。这条不改，服务端修好了界面还是不认。

**改** `index.html:3485-3491`：单一「打开」按钮接上已有的 `openButtonText`（`:4722-4730`），
多入口时写「打开 前端 80」/「打开 API 8080」。

> ⚠ **`openButtonText` 目前只有一处调用点**：`index.html:4967`（**部署成功卡**）。
> 「我的项目」卡片（`deployedRowEl`，`:3485-3491`）压根没用它 ——
> 那里永远是两个字「打开」，用户点下去才知道是哪个端口。
> 两个入口的事，两处呈现本该同口径，现在只有一处接上了。

#### P0-5 补一条"入口"的兜底：并列时按端口升序

`orderAccessPoints` 的稳定排序在"同级"时保原序 —— 这条在 G 的现场是致命的。
改成：**前端类内部再按 `port` 升序**（80 < 8080）。这条要写成**最后一道**，
前面几道判据都不成立时才生效。

覆盖测试：`test_ui_frontend_ports_rank_before_api_and_infra`（`tests/test_ui_views.py:1126`）会红，
需要同步改断言 —— **这是预期内的红，不是回归**。

---

### P1 —— 地基（一个版本，约 4 个文件）

> 目标：P0 修好 A 之后，D/E 立刻变成新成因。这一批让"中间件面"真的能工作。

#### P1-1 中间件 sidecar 双写（治 D）

**改** `internal/web/middleware.go:619-654` `publishMiddlewareSidecar`：
在写 `<root>/.deployfix/start-middleware.cmd` 的同一处，**再写一份
`deployed.MiddlewareJSONPath(root)`**（那个函数已经是导出的，`:84`）。

**硬约束**：
- **只在 `len(specs) > 0` 时写**（守住 `middlewaresOf` 那条"文件在 = 真的用了中间件"的判据，
  `middleware.go:100-103` 的注释）；
- 内容与 `<sessionDir>/middleware.json` **同一份 `sidecarText(...)`**，不另造形状。

#### P1-2 采集不漏 `compose up -d`（不点名）与 `docker exec`（治 E）

**改** `internal/web/middleware.go:257-272` `parseMiddlewareComposeUp`：

- 第三条判据从「**必须**点名服务且全为基础设施」放宽成**两档**：
  - 点名了 ⇒ 全为基础设施才收（**老口径不变**）；
  - **没点名** ⇒ 也收，但 `services: []` + `unscoped: true`；
- `planMiddleware`（`deployed/middleware.go:361-439`）对 `unscoped` 的条目**不重放 `up -d`**
  （那样会把业务服务一起拉起来），改用 **`docker start <容器名>`**，容器名来自 `MiddlewareScan`。

**新增**观察点：`docker exec <容器名> ...` 里的 `<容器名>` 若命中 `IsInfraService`，
就以 `containers: [<容器名>]` 收一条。现场有现成证据：
transcript 行 60 / 79 / 80 的 `docker exec labsystem-mysql ...` 与 `labsystem-redis redis-cli dbsize` ——
**这比 compose 解析稳得多**，因为它直接给出了容器名。

#### P1-3 `localStart` 加"前一条失败就不起后一条"（治 F）

**改** `lifecycle.go:247-355`：循环里 `if !ok && isBackendish(argv) { break }`。

`isBackendish` 的判据**不猜** —— 用 §5.3 的第 3 级证据：**这条命令的工作目录 / 端口是否出现在
`ProxyTargets` 里**？出现了 ⇒ 它是"别人要连的那个" ⇒ 它就是后端。
判不出来的话 **不拦**（宁可多起一条，也不误伤）。

并把中断原因写进 message：

> 「后端（%s）没起来，后面的前端**没有起** —— 起了也是个代理打不通的壳。」
> （与 `index.html:3557` 那段注释同一口径，两个入口说同一句话）

#### P1-4 中间件端口不进 `access_points`（治 I 的副作用）

种子为空时，3307/6379 也从未进采集器 —— **这是对的**（用户不该看到 mysql 的链接）。
但要在 `seedBackendTargets` 旁边加一条明确注释：**基础设施端口有意不进 `access_points`**，
免得以后有人"顺手补上"。

---

### P2 —— 收口（一个版本）

| 项 | 位置 | 做什么 |
|---|---|---|
| P2-1 确认卡加一问（可选） | `ask.go:668-683`、`index.html:5943-6062` `confirmCard` | 「打开应用时用哪个地址？」——**默认值来自 §5.3 的判定**，用户可改。⚠ `acceptance/311` 冻着"只有两问"，**这一条要单独评估**，建议先不做（§5.2 第 2/3 级证据已经够用） |
| P2-2 详情面板写清"三个面" | `index.html:3585-3624` `openDeployedDrawer` | 「形态」那一行从「容器 / 本地直跑」二选一改成「容器 2 · 本地 2 · 中间件」 |
| P2-3 启动结果按面呈现 | `index.html:3441-3500` | 启动成功/失败的消息里点名是哪一面失败 |
| P2-4 roadmap 与文档 | `docs/dev/roadmap.md`、本文 | 每个版本一条，写清现象/定位/修法/回归 |

---

## 7. 验收与回归清单

### 7.1 必须先跑的（内循环）

```bash
# Go 侧（模块根 = deployfix/src）
wsl -d Ubuntu-22.04 -e bash -lc 'bash /mnt/d/.new_project/_scratch/inner.sh go test ./internal/deployed/... ./internal/web/... ./internal/intake/...'
# UI 守卫
wsl -d Ubuntu-22.04 -e bash -lc 'bash /mnt/d/.new_project/_scratch/inner.sh python -m pytest tests/test_ui_views.py tests/test_ui_source_of_truth.py -q'
```

### 7.2 会红的守卫（**预期内的红，要同步改断言**）

| 守卫 | 位置 | 为什么红 | 怎么改 |
|---|---|---|---|
| `test_ui_views.py:1126` `test_ui_frontend_ports_rank_before_api_and_infra` | `deployfix/tests/` | `isFrontendPoint` 改成 kind 优先 | 断言改成"kind 缺失时端口表兜底" |
| `test_ui_views.py:1107` `test_ui_open_app_prefers_access_points_then_endpoints` | 同上 | 端点顺序变了（80 在前） | 断言改成"ProxyTargets 排除后 80 在前" |
| `accesspoints_internal_test.go:572-593` | `src/internal/web/` | **不许红** —— 那两行逐字匹配的接线不能被改 | 新调用加在旁边 |
| `registry_test.go:24` `item.Dump().Len() != len(DeployedFields)` | `src/internal/registry/` | **不许红** —— 22 格一格不加 | —— |
| `deployed/golden_test.go` | `src/internal/deployed/` | 纯 compose 项目的返回值不许变 | P0-1 的"纯容器短路"必须逐字节保持 |

### 7.3 新增测试（**每条对应一个根因**）

| 测试 | 钉的是 | 档 |
|---|---|---|
| `deployed/layout_internal_test.go::TestComposeWithLocalCommandsDoesNotShortCircuit` | A | **红→绿**：`form=compose` + `start_cmds` 非空 ⇒ `Start` 必须走到 `localStart` |
| 同上 `::TestPureComposeIsByteIdentical` | A 的边界 | 纯容器项目返回值与 v0.56.103 逐字节一致 |
| `deployed/layout_internal_test.go::TestStatusReportsBothFaces` | B | 容器 running + 本地 0/2 ⇒ `state=partial` |
| `deployed/lifecycle_startwrapper_internal_test.go::TestStripStartWrapper` | C | `cmd /c start "" java -jar x` ⇒ `java -jar x`；`cmd /c npm run dev` 不变 |
| `deployed/middleware_internal_test.go::TestMiddlewaresOfReadsProjectSidecar` | D | 项目内 sidecar 能读回（现在是"只有测试手工写才读得到"） |
| `web/middleware_internal_test.go::TestPublishWritesProjectJSON` | D | 收尾同时写 `<root>/.deployfix/middleware.json` 与 sessionDir |
| `web/middleware_internal_test.go::TestComposeUpWithoutServicesIsCollected` | E | `docker compose up -d` 不点名也收，且 `unscoped` |
| `web/middleware_internal_test.go::TestDockerExecNamesInfraContainer` | E | `docker exec labsystem-mysql ...` ⇒ `containers:["labsystem-mysql"]` |
| `deployed/lifecycle_internal_test.go::TestLocalStartStopsAfterBackendFailure` | F | 后端失败 ⇒ 后面的命令不起 |
| `web/accesspoints_internal_test.go::TestProxyTargetIsNotFrontend` | H | 8080 是 proxy target ⇒ `kind=="api"`（**这条是问题②的核心断言**） |
| `web/accesspoints_internal_test.go::TestEntryOrderPutsFrontendFirst` | G/K | `[8080, 80]` ⇒ 排完 `[80, 8080]` |

### 7.4 真机验收（**必须重跑 LabSystem 这个场景**）

1. 备份 `~/.deployfix/deployed.json` 与 `~/.deployfix/sessions/scdfe646662/`；
2. 起 Docker Desktop（中间件要能起）；
3. 在「我的项目」里对 LabSystem 点「停止」→「启动」；
4. 期望：
   - 结果消息里**容器面 / 本地面两段都在**；
   - `Get-NetTCPConnection -State Listen` 上 **80 / 8080 / 3307 / 6379 四个端口都在听**；
   - `procs.json` 里**有后端那条**（不再是只有前端）；
   - `deployfix/../deploy-logs/` 里后端那条日志**不再是 0 字节**；
   - 卡片「打开」指向 `http://localhost`（**不是 8080、不是 3307**）；
   - 卡片状态绿点（三面全绿）；
5. 再点一次「停止」→ 四个端口全部释放、`procs.json` 清空。

### 7.5 提交前

```bash
wsl -d Ubuntu-22.04 -e bash -lc 'bash /mnt/d/.new_project/_scratch/verify_remote.sh'
# 验收（D50：不在闸门里，要单独跑）
wsl -d Ubuntu-22.04 -e bash -lc 'bash /mnt/d/.new_project/_scratch/run_all_acceptance.sh'
```

---

## 8. 不做什么（明确的边界）

| 不做 | 为什么 |
|---|---|
| **不给 `DeployedFields` 加第 23 格** | 冻结 22 字段，`regen.py` 跑 Python 参考实现，加一格 = 两域金标必红（`group.go:10-14`） |
| **不改 `intake.EntryPort` / `EntryPortFor`** | 金标 `detect` / `entryport_test.go` 冻着；且它**没坏** —— 它只看"基础设施 vs 业务"，这是它的职责边界（§3.2-J） |
| **不改 `Deployed.form` 的取值语义** | 它是回填链与金标的契约。形态判定改到运行时（P0-1），老登记自动受益 |
| **不加"项目类型识别"** | 已有三份类型判据，第四份只会互相漂移（§5.1） |
| **不碰 `access_points.json` 的元素形状** | `endpointsFromAccessPoints` 只认数组、且会重算 `kind`。**顺序**已经是足够的表达力 |
| **不在 `Stop` 里出现 `compose down`** | 删容器/网络/卷，mysql 里有用户数据（`lifecycle.go:527-551` 的既有纪律） |
| **不为了提速把真子进程测试改成打桩** | 这次的两个 bug 都是"假绿"抓出来的；打桩会把它们重新藏起来（`AGENTS.md` 铁律 2） |
| **不在本轮改代码** | 用户要的是**计划**。本文交付后，按 P0 → P1 → P2 分批施工 |

---

## 9. 证据索引（复现用）

| 证据 | 路径 |
|---|---|
| 登记行 | `~/.deployfix/deployed.json` → name=`LabSystem` |
| 会话命令与 cwd | `~/.deployfix/sessions/scdfe646662/transcript.jsonl`（行 46/56/66/68/72/74/76） |
| 访问点 sidecar | `~/.deployfix/sessions/scdfe646662/access_points.json` |
| 进程台账 | `~/.deployfix/procs.json`（只有 pid 35452） |
| 前端日志 | `~/.deployfix/sessions/scdfe646662/logs/bg-cmd-1fbbae.tmp`（末段三次 ECONNREFUSED） |
| 后端日志文件名 | `~/.deployfix/sessions/scdfe646662/logs/bg-cmd-8fa119.tmp`（**0 字节**） |
| 后端真日志 | `D:\home\ruoyi\logs\sys-info.log` / `sys-error.log` |
| 项目内 sidecar | `D:\LabSystem\.deployfix\`（**只有 `login-smoke.ps1`，没有 `middleware.json`**） |
| 「打开」走哪条链 | `deployfix/src/internal/webstatic/static/index.html:3441-3443`、`:3485-3491` |
| 形态二值 | `deployfix/src/internal/deployed/lifecycle.go:57-60` |
| 状态骗人 | `deployfix/src/internal/deployed/actions.go:388-423` |
| sidecar 断链 | `deployfix/src/internal/web/middleware.go:619-654` × `deployfix/src/internal/deployed/middleware.go:84` |
| 分类顺序反了 | `deployfix/src/internal/web/accesspoints.go:244-252` |
| 入口无前后端维度 | `deployfix/src/internal/intake/entryport.go:65-104` |
| 冻结 22 格 | `deployfix/src/internal/registry/registry.go:43-73` |

---

## 10. 施工顺序（一句话版）

```
P0: lifecycle.go(form二值→三态) → actions.go(Status三面) → lifecycle.go(start归一化)
    → accesspoints.go(kind顺序反转 + seedBackendTargets + entryOrderOf)
    → index.html(isFrontendPoint + 接上 openButtonText)
P1: middleware.go(双写项目内 json) → middleware.go(采集放宽 + docker exec)
    → lifecycle.go(失败即停)
P2: 界面文案 + roadmap + 真机验收记录
```

**每一批都跑 §7.1，提交前跑 §7.5，真机验收跑 §7.4。**

---

## 11. 施工结果（v0.56.105，2026-10-17）

| 计划项 | 结果 | 落点 / 说明 |
|---|---|---|
| P0-1 三面 `layout` | ✅ | `src/internal/deployed/form.go`（新）+ `lifecycle.go::Start/Stop/Down/Restart` + `mergeContainerLocal` |
| P0-2 `Status` 两面合成 | ✅ | `src/internal/deployed/actions.go::statusFace` / `mergeStatusFaces`，新增状态 `partial` |
| P0-3 折 `cmd /c start ""` | ✅ | `src/internal/deployed/startwrap.go`（新）+ `localStart` 循环（**先查 cwd 再折**） |
| P0-4 `kind` 判据换代 | ✅（`entryOrderOf` 未做） | `web/accesspoints.go::kindForAccessPoint` / `roles` / `seedBackendTargets` / `deployedRowEndpointsWith`；排序在界面层做，服务端再排一次是两份判据 |
| P0-5 界面排序与按钮 | ✅ | `index.html::isFrontendPoint` / `pointPortOrder` / `openButtonText` / `deployedRowEl` |
| P1-1 中间件 sidecar 双写 | ✅ | `web/middleware.go::publishMiddlewareSidecar` 多写 `deployed.MiddlewareJSONPath(root)` |
| P1-2 `compose up -d`（不点名）放宽 | ⛔ 未做 | 见下面「两条不做的理由」第 2 条 |
| P1-2 `docker exec` 采集 | ⛔ 未做 | 见下面「两条不做的理由」第 1 条 |
| P1-3 「前一条失败就不起后一条」 | ⛔ 未做 | 见下面「两条不做的理由」第 3 条 |
| P1-4 基础设施端口不进 `access_points` | ✅ | `accesspoints.go::seedBackendTargets` 里写成明确注释 |
| P2-1 确认卡加一问 | ⛔ 未做 | 本就把"建议先不做"写在计划里（`acceptance/311` 冻着"只有两问"） |
| P2-2 详情面板写清三个面 | ✅ | `index.html::deployLayoutText` / `deployLayoutBadge`（**中间件那一面登记行里没有 ⇒ 不写**，宁可少说一句） |
| P2-3 启动结果按面呈现 | ✅（随 P0-1 落地） | `mergeContainerLocal` 的 `① 容器面 / ② 本地面` + `mergeMiddlewareStart` 的「先起中间件…」 |

### 两条**不做**的决定与理由（下一轮别当遗漏）

1. **`docker exec <中间件容器> …` 不当成中间件线索**。
   `src/internal/web/middleware_internal_test.go::TestMiddlewareCriterionRejectsNonMiddleware`
   的 `exec 进容器` 那一条是**有意的判据**：`exec` 不是"起服务"，收它会污染
   「这个部署用了哪些中间件」的语义。而现场那个项目登记是 `form=compose`，
   容器面本来就跑 `docker compose up -d` —— 再收 exec 只会多一条重复记录，
   「先起中间件（2 条命令）」的文案会对不上真实情况。
   真要做得先改那条测试，并在 `planMiddleware` 里把"容器名"与"要重放的 argv"分开处理。

2. **`compose up -d`（不点名）也没放宽**。
   放宽要在 sidecar 上加一格 `unscoped`（`web/middlewareSpec` + `deployed/middlewareDeps`
   + `planMiddleware` 三处同改），而它对**本次报的那种形态没有增量**：混合形态里容器面
   本来就跑那条 `up -d`。收益只在"本地表单 + 中间件由不点名的 compose 起"这一种组合上，
   且没有现场证据。

3. **`localStart` 不做「前一条失败就不起后一条」**。
   `SpawnProbeSeconds = 1.2`（`lifecycle.go:38`）——现场那条 `java -jar` 在 1.2 秒窗口内
   **还活着** ⇒ `ok == true`，规则根本不触发；而"哪条是后端"只能靠 `ProxyTargets` 的端口，
   可 `java -jar ruoyi-admin.jar` 的 argv 里**没有端口** ⇒ 判不出来，只能猜。
   现场症状的真正成因是根因 A（compose 短路），已由 P0-1 修掉；
   "起了但十几秒后自己退出"这件事由 P0-2 的 `partial` 状态 + 日志承担（状态灯从绿变黄，
   用户点「日志」就能看到 `Communications link failure`）。
