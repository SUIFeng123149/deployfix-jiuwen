# 工具契约（给 LLM 的那 14 + 4 个工具）

> 状态：**内容核对到 v0.56.190**（首次落地 v0.56.108；v0.56.190 加第 4 个控制类 `ask_user`）｜文档地图：[README.md](../README.md)
> **一句话：模型能看见的每一个工具名、每一句 description、每一个参数都是**契约** —— 名字一改它就不再调用，
> 描述一错它就照着错的方式用；本文逐条写清"现在到底暴露了什么、每个参数的真实语义、边界在哪"。**
>
> **维护（改动时看这段）**：
> - 契约本体只有两处：`src/internal/tools/defaults.go`（14 个内置工具）与
>   `src/internal/agent/constants.go::ControlToolSchemas`（4 个控制类）；**改一个字都要同步本文**；
> - 金标双重钉住：`src/testdata/golden/tools/expected.json` 的 `default_schemas` / `default_names`
>   （逐字节 + 键序）与 `agent/expected.json` 里的控制类 schema 全文；刷新链路见 §6；
> - **schema 描述 = 对 LLM 的契约**（`docs/dev/onboarding.md` §5.5）：行为变了必须同步描述，
>   历史上"`old` 须唯一匹配"与实际不符就是被审计抓出来的（v0.8.5 教训）。

---

## 1. 模型实际看到什么（16 → 18 个工具）

`src/internal/agent/agent.go` 是**唯一汇总点**：

```go
schemas := append(a.deps.Registry.Schemas(), ControlToolSchemas()...)
```

| 来源 | 个数 | 在哪执行 |
|---|---|---|
| `tools.DefaultRegistry()` | **14**（无 KB 时 13，评测用 `DefaultRegistryWithoutKB()`） | 工具注册表 `ToolRegistry.Execute` |
| `agent.ControlToolSchemas()` | **4**（`submit_plan` / `mark_done` / `mark_stuck` / `ask_user`） | **Agent 层拦截**（`agent.go` 的 `switch call.Name`），不在注册表里 |

- **生产路径恒为 14 + 4 = 18 个**，没有按 mission / 部署形态做工具子集裁剪
  （`agent/system.go` 与 `web/web.go` 都调 `DefaultRegistry()`）。
- 注册顺序**就是** schema 数组顺序**就是**契约：
  `read_file, list_dir, search, env_info, logs_fetch, exec_command, fs_patch, verify_probe,
  env_plan, wait_service_ready, service_events, kb_search, known_issue_lookup, http_probe`
  （`kb_search` 仅 `includeKB=true`）。
- 工具名必须匹配 `^[a-z][a-z0-9_]*$`（provider 要求函数名不带点），`Register` 会校验。

> **`list_dir` 是 v0.56.108 新增的第 14 个**：参考实现侧没有对位，它是工具契约审计
> （`_scratch/round_audit_tools/tool-design-audit.md` P1-⑥）补的「列目录」缺口 ——
> 改前 `read_file` 对目录只回 `不是文件: <abs>`，模型没有任何列目录的手段。

---

## 2. 14 个内置工具逐条

> **通用约定**：只读工具零审批；`T0/T1` 指审批分级（见 §4）。
> 所有 schema 都带 `additionalProperties:false`（`env_plan` 这种真·零参工具除外，它保持
> `{"type":"object"}` 的裸形状），**多余的参数不会被静默吞掉**。

### 2.1 `read_file`（T0）

| 参数 | 类型 | 必填 | 说明 |
|---|---|---|---|
| `path` | string | ✅ | 相对项目根的路径 |
| `offset` | integer | | 起始行号（1 起），**默认 1**（`default:1`） |
| `max_lines` | integer | | 最多显示行数，**默认 200**（`default:200`） |

- 白名单**两块**：项目根 + **本会话目录**（`ResolveProjectPath` → 失败回落 `ResolveSessionPath`）。
  越界文案 `路径越界: X（只读工具只碰项目目录与本会话目录）`。
- 错误三分：`不存在: <abs>` / `不是文件: <abs>`（**传目录就用 `list_dir`**）/ `疑似二进制文件`（前 8192 字节含 NUL）。
- **输出不带行号**；截断取**头部**（与日志类的尾部截断相反），尾注会说明"共 N 行、已显示第 a-b 行"。

### 2.2 `list_dir`（T0，v0.56.108 新增）

| 参数 | 类型 | 必填 | 说明 |
|---|---|---|---|
| `path` | string | | 相对项目根的目录路径，**默认项目根**；也接受本会话目录下的路径 |
| `max_entries` | integer | | 最多显示多少项，**默认 200**（`default:200`） |

- **不递归**：只列一层。目录名以 `/` 结尾，**空目录也会如实显示**（"挂载点是不是空的"一眼可见）。
- 排序是**目录在前、文件在后，各自字典序**（`ReadDir` 不保证顺序，排序在 handler 里做，保证可复现）。
- 头部行 `目录: <相对路径或 .>（N 项）`；空目录追加 `（空目录）`；超限追加 `[截断 后 K 项…]`。
- 底层新增了 `tools.FS.ReadDir`（第 11 个方法）：`AllFiles` 是 `rglob` 且**跳过目录**，
  空目录在那里完全不可见 —— 「Docker 挂载点是个空目录」正是历史真 bug 的形态，所以列目录必须是独立原语。

### 2.3 `search`（T0）

| 参数 | 类型 | 必填 | 说明 |
|---|---|---|---|
| `pattern` | string | ✅ | 要搜索的文本片段（**纯子串，不是正则**，区分大小写） |
| `include` | string | | glob，**默认 `*`** |
| `max_results` | integer | | 最多返回多少条命中，**默认 50**（`default:50`） |

- 只搜**项目根**（不搜会话目录 —— 与 `read_file` 的可达面不一致，是已知的不对称）。
- 跳过目录：`.git` / `node_modules` / `.venv` / `__pycache__` / `.eval-session`。
- 命中格式 `相对路径:行号: 行内容`（行内容截到 160 字符）；**0 命中回 `ok=false`**
  （`未匹配到 'x'（include=*）`）—— 注意"没找到"与"工具失败"在 `ok` 上同形。

### 2.4 `env_info`（T0）

| 参数 | 类型 | 必填 | 说明 |
|---|---|---|---|
| `refresh` | boolean | | 重新探测当前观测端口，而不是只念接入时的快照，**默认 false**（`default:false`） |

- 默认输出的是**接入那一刻采集的环境指纹**（OS / docker / compose / 运行时 / 占用端口）。
- `refresh=true` 时对"当前观测目标"的端口做**即时探测**（`VerifyEngine.PortOpen` → `verify.PortReachable`，
  双栈 127.0.0.1→::1，探一次就返回、**不轮询不 sleep**），输出三态：
  - `实时探测: 端口 8085 在监听（9000 不在监听）`
  - `实时探测: 端口 A, B 现在都不在监听`
  - `实时探测未执行：<err>`（闸门关着时**如实说没探**，绝不说不通）
- 观测目标 = `ctx.Project.HealthTargets`；没有目标时给两条出路（`wait_service_ready(port=…)` /
  `verify_probe(port=…)`）。
- **不写回 `ctx.Env.PortsInUse`** —— 那是接入快照，是历史证据，不能被实时结果覆盖。

### 2.5 `logs_fetch`（T0）

| 参数 | 类型 | 必填 | 说明 |
|---|---|---|---|
| `source` | string | ✅ | `enum: docker / container / file / systemd` |
| `service` | string | | compose 服务名（`source=docker` 时） |
| `container` | string | | 容器名或 ID（`source=container` 时必填；空则回落 `service`） |
| `unit` | string | | systemd 单元名（`source=systemd` 时） |
| `path` | string | | 项目内日志文件相对路径（`source=file` 时） |
| `tail` | integer | | 取最近多少行，**默认 100**（`default:100`） |
| `grep` | string | | 关键字过滤 |

- 四条分支：`docker` → `compose logs --no-color --tail N [service]`（超时 60s）；
  `container` → `docker logs --tail N <name>`（v0.56.108 新增，**stdout 与 stderr 合流** ——
  Java/Node 的异常栈常在 stderr）；`file` → 按字节读 + 容错解码（UTF-8/GBK/CP936/Big5）；
  `systemd` → `journalctl --no-pager -n N [-u unit]`（超时 30s）。
- **空输出不给结论、只给下一步**（四条提示：容器名对不对 / 容器真在跑吗 / 是不是被 grep 过滤了 /
  `docker logs <名> --tail 200` 必须带 `--tail`）。

### 2.6 `exec_command`（T0–T3 按命令分级）

| 参数 | 类型 | 必填 | 说明 |
|---|---|---|---|
| `justification` | string | ✅ | 执行目的（一句话） |
| `argv` | array\<string\> | | 命令行数组（**推荐**，逐个元素原样传给进程，不经 shell） |
| `command` | string | | 简单命令字符串（不含 `\|&;<>()` 等 shell 元字符；复杂命令用 `argv`） |
| `cwd` | string | | 工作目录（**默认项目根**，越界拒绝） |
| `timeout_s` | integer | | 超时秒数（**1–7200**，默认取配置 `agent.command_timeout_s`） |
| `background` | boolean | | `true` = 后台启动常驻服务，立即返回 pid |
| `port` | integer | | `background=true` 时顺带登记该进程监听的端口（v0.56.108 补进 schema） |

- **`argv` 与 `command` 至少给一个**（同时给以 `argv` 为准）。二者都不给时实现回
  `需要 argv（数组）或 command（字符串）`。—— v0.56.108 前 `argv` 被列成 `required`，
  严格校验的 provider 会把"只给 `command`"的合法调用拒掉。
- 字符串形态**不走 shell**：命中 shell 元字符直接拒并给替代写法。
- `justification` **只读不校验**（空串不报错），但系统提示词要求必给 —— 它是审批卡上给人看的那句话。
- 结果 `Data` = `{tier, suspect_success, log_index}`；**假绿检测**：退出码 0 但输出里有 PowerShell
  报错字样时会追加 `[!] …不要据此判定成功`。
- 失败分支：闸门关 → `命令未执行（闸门未开：X=1）`（**不伪装成"执行了但失败"**）；
  超时 → `命令超时（Ns）`；可执行文件不存在 → 长 hint（改用 `search` / `findstr` / `docker exec` /
  `tar -xf` / `python -m zipfile` …），并明说"不要重复提交同一条不存在的命令"。

### 2.7 `fs_patch`（T1）

| 参数 | 类型 | 必填 | 说明 |
|---|---|---|---|
| `path` | string | ✅ | 相对项目根的路径（越界拒绝） |
| `old` | string | | 要被替换的现有内容片段，**须在文件中唯一出现**；创建新文件时传空字符串 |
| `new` | string | | 替换后的内容；传空字符串表示删除该片段 |
| `delete` | boolean | | `true` = 删除文件（此时 `old`/`new` **可省略**） |

- 「除删除外 `old` 与 `new` 都必须给」—— schema 无法表达条件 required，所以只有 `path` 是必填
  （v0.56.108 前 `old`/`new` 也被列成必填，删文件时被迫硬塞两个没用的字段）。
- 四道守卫：`old` 多次出现 → 拒（`须唯一匹配（防止误替换）`）；`old` 未找到 → 拒；
  文件不存在但 `old` 非空 → 拒；文件不存在且 `old` 为空 → 新建。
- 审批**硬编码 T1** + 写前快照备份 + `Store.AddPatch` 审计。
- 结果 `Data` = `{tier:1, path, action, bytes, applied}`（v0.56.108 补齐结构化回执；
  `action` ∈ `create` / `modify` / `delete`）。

### 2.8 `verify_probe`（compose/dockerfile → T1，其余 T0）

| 参数 | 类型 | 必填 | 说明 |
|---|---|---|---|
| `port` | integer | | 要验证的宿主端口（1-65535） |
| `url` | string | | 要验证的 HTTP 地址（形如 `http://127.0.0.1:8085/message`），端口与路径都被采纳 |
| `path` | string | | HTTP 探测路径（如 `/health`），配合 `port` 使用 |
| `service` | string | | compose 服务名（只用于把日志/状态对到具体服务） |

- **默认只验证接入时采集的观测目标**；上面四个参数会**追加**为观测目标，**不覆盖**已有目标。
- 按 `liveDeployMethod(ctx)` 分派 8 条策略（compose / dockerfile / script / local / services /
  k8s / helm / unknown）；`compose`/`dockerfile` 属写路径，`ensure=true` 需 T1 审批，
  被拒则降级成只读（`ensure=false`）继续检查。
- 形态会**现读磁盘复核**（`ctx.RecheckDeployMethod`）：接入时目录是空的 ⇒ `unknown`，
  而 agent 后来自己写了 compose 起容器 —— 这时按 `unknown` 走 `verify_script` 会恒失败，
  所以现读回具体形态就采纳并推 `state_warning`。
- 验证失败且**没有任何观测目标**时追加 `noTargetNextSteps`（三条真出路：
  ① `wait_service_ready(port=真实端口)` 建目标后重试；② 确认 compose 文件在根目录；
  ③ 本就不对外提供服务 ⇒ 如实写"无服务端口，证据是 X"）。**"无路可走"会把模型推向造假。**

### 2.9 `env_plan`（T0，**零参数**）

- 只读：输出工具链/运行时/集群现状 + 建议命令序列 + **端口冲突预检**（观测端口 ∩ 接入快照里的占用端口）。
- 不"声明"任何东西、不写回 ctx、不影响自检 —— 它是一份**给模型看的规划快照**。
- v0.56.108 起追加一行**实时冲突预检**：只探"快照里没标、但目标端口现在被占用"的那些
  （`⚠ 端口现在被占用（实时探测）: [8085]——接入时未被占用…`）；探测出错只回
  `端口实时预检未执行：<err>`，**不让整条 env_plan 失败**。

### 2.10 `wait_service_ready`（T0）

| 参数 | 类型 | 必填 | 说明 |
|---|---|---|---|
| `app` | string | | k8s 工作负载名（**k8s/helm 形态必填**） |
| `namespace` | string | | 命名空间，默认 `default`（`default:"default"`） |
| `port` | integer | | 监听端口（**非 k8s 形态必填**） |
| `timeout_s` | integer | | 最长等待秒数（**5–900**，默认 180，`default:180`） |

- **`app` 与 `port` 二者必居其一**：k8s 缺 `app` → `wait_service_ready(k8s) 需要 app 参数`；
  非 k8s 缺 `port` → `wait_service_ready 需要 port（服务型）或 app（k8s）`。
- **只等端口与 k8s Pod 两种**，没有 HTTP 等待、没有健康检查等待（那两件事归 `verify_probe`）。
- 端口探通后会 `rememberObservablePort` 把端口登记进 `ctx.Project.HealthTargets`（`Origin:"ports"`）——
  这是**零参 `verify_probe` 获得观测目标的唯一路径**。

### 2.11 `service_events`（T0）

| 参数 | 类型 | 必填 | 说明 |
|---|---|---|---|
| `namespace` | string | | 命名空间，默认 `default`（`default:"default"`） |

- **只支持 k8s/helm**；其他形态回 `service_events 当前支持 k8s/helm 形态；其他形态请用 logs_fetch 查看服务日志`。
- 把事件归类成可行动建议（镜像拉取失败 / OOM / 崩溃循环 / 调度 / 挂载等）。

### 2.12 `kb_search`（T0，仅 `includeKB=true`）

| 参数 | 类型 | 必填 | 说明 |
|---|---|---|---|
| `query` | string | ✅ | 检索词：报错原文/异常首行/构建失败信息，可直接整段粘贴 |

- 输出形状固定：`错误签名: <hash>（<kind>）` / 自建案例（根因 + 修复步骤）/ 参考来源
  （`- 标题 | URL | score=…`）/ 项目自身 GitHub Issues（实时检索）。
- **没有 `limit` / `top_k`** —— 返回条数由实现决定。

### 2.13 `known_issue_lookup`（T0）

| 参数 | 类型 | 必填 | 说明 |
|---|---|---|---|
| `text` | string | ✅ | 报错原文（最好含异常首行；可整段日志） |
| `context` | string | | 补充上下文（部署形态/项目类型） |
| `limit` | integer | | 最多返回几个模式，**默认 3**（`default:3`） |

- 命中即给「判定类别（项目自身/配置/环境/工具）+ 取证要求 + 最小修复 + 验证方法」。
- 命中会 `NoteRootCause`（进收口段：通用护栏不再因为"没推进"而终止会话）。
- 未命中**也会**给取证清单（"未命中不代表没问题"）。

### 2.14 `http_probe`（T0）

| 参数 | 类型 | 必填 | 说明 |
|---|---|---|---|
| `url` | string | ✅ | 目标地址（无 `://` 会自动补 `http://`） |
| `method` | string | | `enum: GET / POST / PUT / PATCH / DELETE / HEAD`，**默认 GET** |
| `headers` | object | | 自定义请求头（对象形式），如 `{"Authorization":"Bearer xxx"}`；User-Agent 默认已带 |
| `body` | string | | 请求体原文（**仅 POST/PUT/PATCH 有效**）；JSON 请自己序列化 |
| `expect_status` | integer | | 期望状态码（默认 2xx/3xx 通过） |
| `timeout_s` | number | | 超时秒数，**默认 10**（`default:10`），clamp 到 1–120 |
| `body_chars` | integer | | 响应体回传字符数，**默认 400**（`default:400`），clamp 到 0–4000 |
| `follow_redirects` | boolean | | 是否跟随重定向，**默认 false**（`default:false`） |

- 回状态码 + 响应头 + 响应体头部；**4xx/5xx 也会拿到 body**（排障要的就是它）。
- **不解析 JSON、不提取关键字段** —— 字段判断由模型自己从 body 里读。
- `method` / `headers` / `body` 是 v0.56.108 新增：改前只能发 GET（`HTTPRequest` 结构体里
  根本没有 `Method` 字段），"需要登录/提交才能验证的接口"在工具集里没有通道，而 `curl` 属 T2 审批。
- 非法 method、GET/HEAD 带 body 都在**出网之前**拒（不浪费一次网络往返）。
- 输出首行：GET/HEAD 保持 `HTTP <状态码> <url>`（历史形状），非 GET 才 `HTTP <METHOD> <状态码> <url>`。

---

## 3. 4 个控制类工具（Agent 层拦截）

| 工具 | 参数 | 语义 |
|---|---|---|
| `submit_plan` | `steps`（array\<string\>，必填）+ `verification`（string，可选） | 确认根因后提交修复计划；用户批准后按计划执行 |
| `mark_done` | `summary`（string，必填）+ `url` / `port` / `path` / `service`（可选，v0.56.110） | 修复已验证成功时汇报总结（**仅限 `verify_probe` 通过后**） |
| `mark_stuck` | `reason`（string，必填）+ `evidence_gaps`（array\<string\>，可选） | 证据不足/无法推进时请求人工介入 |
| `ask_user` | `question`（string，必填）+ `options`（array\<string\>，可选） | **v0.56.190**：部署中需要用户拍板时直接问他（阻塞等答案，答案原样回到上下文） |

- `mark_done` 会**内部强制跑一次 `verify_probe`**（不计入工具调用数），把
  `[verify_probe] <输出>` 作为结果回给模型；验证不过就驳回，并提示"或提交新的根因假设"。
- v0.56.110：这次内部验证的**目标可以指定**了 —— `mark_done` 的 `url` / `port` / `path` /
  `service` 会**原样透给** `verify_probe`（同名参数，语义见 `applyExplicitTargets`：只补不覆盖
  接入期采集的观测目标）。改前那次调用的参数是**硬编码空对象**，于是"模型说验 8085"与
  "引擎实际探什么"之间没有通路（v0.56.108 刚给 `verify_probe` 加了显式目标，却在**唯一**的
  终局验证路径上不可用）。不写这四格 = 老行为（空对象），`summary` **不**会递给工具。
- 验证通过后还有**交付面闸门**：`required_services` 里点名的外部服务没到齐就**不许收工**
  （第一次拒 → 回诊断并注入缺口清单；第二次仍缺 → 转人工，并把模型自己的收工说明原样带上）。
- `submit_plan` 的 `verification`（v0.56.108 新增）会进审批卡与 `plan_approved` 事件的负载
  （**只在非空时出现** —— 事件是前端消费面，多一个空字段等于改所有人的订阅形状）。
- `mark_stuck` 的 `evidence_gaps`（v0.56.108 起**真的**接进 `escalate`）：非空时以
  `缺失的证据：\n- a\n- b` 追加在终局摘要后面，直接给用户看。
- `ask_user`（v0.56.190）是**阻塞**的：Web 形态推一张 `kind == "question"` 的卡，用户答了
  才继续；答案以 `用户回答：…` 的 tool 结果 + 一条 `user` 消息回到模型手上，并额外发一条
  `user_answered` 事件（`question` / `answer` 两个键，前端与审计用）。
  · **没答**（CLI / 远程宿主没有这条路、用户点跳过、超时）一律如实回"用户没有回答这个问题"，
    并让模型自己做一个可回滚的决定或 `mark_stuck` —— **绝不伪造答案**；
  · 它借审批通道（`LiveSession.AskUser`）但不吃审批语义：`kind == "question"` 的勾选**不会**
    被当成"用户确认了交付范围"喂给模型（`RequestApprovalChecked` 里那一格显式排除）；
  · `options` 只是省打字：用户在卡上可以自由写，候选按模型给的顺序展示。
- `NUDGE`：模型连续一轮只输出文本不调工具时注入一句"请继续：只通过工具行动…"；
  连续两轮 → 直接转人工。

---

## 4. 审批分级（`internal/sandbox`）

| 级别 | 含义 | 默认决策 |
|---|---|---|
| T0 | 只读（`ls`/`cat`/`grep`/`docker ps`/`kubectl get`/`journalctl`…） | `auto` |
| T1 | 项目内写（`npm install`/`docker compose up`/`docker build`/`git commit`/`make`…） | `confirm-once` |
| T2 | 系统级或**项目外绝对路径**（`apt`/`systemctl`/`kill`/`chmod`/**裸 `curl`/`wget`**/`ssh`…） | `confirm-always` |
| T3 | 危险（`rm -rf`/`dd`/`docker system prune`/`git reset --hard`/`find /`…） | 必须显式确认且**无快照直接拒绝** |

- **`sudo`/`su` 出现在 argv 里一律 deny**（连族记忆都不看）。
- 族记忆（"同类命令都允许"）只对 `tier<=1` 且非 danger 生效；T2/T3 每次必问。
- T3 的确认词是字面量 `danger`（`y`/`d` 不算）；审批超时（默认 300s）→ 自动拒绝。
- **都没命中 → T2**（不是 T0）。

---

## 5. 工具结果怎么回到模型

| 层 | 行为 |
|---|---|
| handler | 自己 `Cap`/`Tail` 到 `ctx.ToolOutputChars`（bringup **4000** / 排障 **12000**，兜底 `MaxOutput=6000`）；`read_file` 取**头部**、日志类取**尾部**；命中报错标记（`exception`/`caused by`/`traceback`/`error`/`fatal`/`refused`/`denied`/`失败`/`错误`/`异常`）时保留"标记前 120 字 + 末尾"并**显式标注省略字符数** |
| 注册表 | 统一补 `log_index`：有 `ctx.IO` 时把完整输出落 `logs/<NNN>-<工具名>-run.err`，前端「详情」据此取回全文（`exec_command` 自己落盘，注册表跳过）。`Data` 里 `log_index` 供 `tool_call` 事件使用 |
| agent | `toolResultMsg` 再 `truncateRunes(output, toolOutputChars)` 一次（**硬砍尾**），前缀加 `[工具名]` |

> ⚠ **两层截断的数字可能不同**（工具层 6000 vs agent 层 4000）⇒ bringup 会话里
> 工具输出在 4000 字符处会被再砍一刀，**末尾的报错行有被切掉的风险**。
> 想看全文永远走 `log_index`（前端「详情」）。

---

## 6. 改契约的完整流程（缺一步就红）

1. **改代码**：`src/internal/tools/defaults.go`（参数用 `prop` / `propDefault`，整个 parameters 用
   `toolParams(properties, required)` —— 它自动加 `additionalProperties:false`）；
2. **同步金标**：
   - `src/testdata/golden/tools/expected.json` 的 `default_schemas` / `default_names`
     （临时 main `go run ./scratch_dumpschemas tools <out>` → `python _scratch/round_audit_tools/apply_schemas.py <out>`）；
   - 控制类改动 ⇒ `refresh_control_schemas.py`（同时改 `constants` 与每条用例 `chat` 里的控制类项）；
3. **重算指纹**：`python _scratch/round_src/make_snapshots.py`（`--check` 只校验）；
4. **改提示词**（如果连带改了 `system_v1.txt` / `system_up.txt`）：`refresh_prompt_numbers.py`
   刷 sha256 与"对话过长（N 字符）"，必要时 `patch_prompt_snippet.py` 整段替换 agent 金标里的提示词全文；
5. **加/删工具**：`golden_test.go` 的 `len(wantOrder) != 14`、`assembly_test.go` 的
   `len(registry.Names()) != 14`、`acceptance/p220` 的 2.1/2.2、`acceptance/p224` 的 ⑦.2 —— 四处硬计数；
6. **同步本文**与 `docs/dev/onboarding.md` §4.3/§5.5/§6.1。

---

## 7. 已知不对称 / 有意为之的取舍

| 现象 | 为什么这样 |
|---|---|
| `read_file` 有两块白名单，`search`/`list_dir` 只有项目根 + 会话目录（`search` 只搜项目根） | `search` 的语义是"找项目内容"；会话目录里的日志用 `logs_fetch` 取 |
| `search` 0 命中回 `ok=false` | 参考实现如此；代价是"没找到"与"工具失败"同形 |
| `exec_command` 的 `justification` 不校验非空 | 它是给人看的审批上下文，不是安全边界（安全边界是分级 + 审批） |
| `http_probe` 不解析 JSON | 工具只负责把证据原样带回来，判断由模型做 |
| `env_info(refresh)` 不回写 `Env.PortsInUse` | 那是接入快照 = 历史证据，被实时结果覆盖会毁掉"当时是什么样" |
| 内部 `verify_probe`（`mark_done` 触发那次）也会落一份 `logs/<NNN>-verify_probe-run.err` | 前端按前缀匹配取字典序第一个，多一份只让"老会话连续序号"兜底更保守（退化为 404），**不会给错文件** |
