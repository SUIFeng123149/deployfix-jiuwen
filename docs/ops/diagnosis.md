# 排障阶段：自己识别项目问题、正确修复、验证到成功（v0.46.0）

> 状态：**内容核对到 v0.56.85**（首次落地 v0.46.0）｜文档地图：[README.md](../README.md)
> **一句话：进入排障阶段后"有了证据怎么想、能改到什么程度" —— 排障纪律 + 已知故障模式库 + 归因规则。**
>
> **维护（改动时看这段）**：
> - 故障模式库的**单一事实来源 = `src/internal/kb/known/issues.json`**（现为 **13 条**，key 与本文表同名同序；`evidence_checklist` 6 条）；
>   判据层 `src/internal/kb/known/known.go`（`Issues()` / `Match()` / `Render()`）；
> - 两个工具在 `internal/tools/defaults.go` 注册（`known_issue_lookup` 零审批不出网、`http_probe` 默认 2xx/3xx 通过且不跟随重定向）；
> - ⚠ 出网闸门 = `DEPLOYFIX_TOOLS_ALLOW_NETWORK`，关着时如实回"未发起"（别把闸门打开当修法）；
> - ⚠ 归因纪律逐字在 Go 提示词里（`internal/llm/prompts/system_up.txt` 的铁律 14/15），改纪律先改提示词；
> - 工具侧那三处取证缺陷见 [tool-evidence.md](tool-evidence.md)。

## 1. 真机复盘：走偏的不是"不会修"

对一次真实部署会话（`s14acd3a196`，89 次工具调用）逐条审计后的结论：

| 现象 | 真实原因 | 性质 |
| --- | --- | --- |
| 工具输出 144 个 `�`，据此判"项目文件缺失" | Windows GBK 输出被按 UTF-8 解码 | **工具**（v0.45.1 已修） |
| `docker compose` 报 `unknown shorthand flag`/`unknown command` 后仍反复试 | 本机无 compose 插件，只有 `docker-compose` | **工具/命令形态**（v0.45.1 已修） |
| 容器 `Up` 而 `logs_fetch` 说"容器可能未启动过" | compose 项目名/服务名不符，命令没跑成 | **工具**（v0.45.1 已修） |
| 会话以 ESCALATE 收尾，结论为"项目文件缺失" | 没有拿到异常首行就下结论 | **纪律缺失**（本文修） |

共 159 条命令审计：**0 次** stop/kill/down —— 项目不是"自动关闭"，而是**访问路径本身失败**。

**（v0.56.85 复核）** 上表是**当时那次会话的复盘**（会话 id、89 次工具调用、144 个 `�`、159 条审计
都是历史事实，不改）。表里那三处"v0.45.1 已修"逐条在 Go 侧验证过：① 乱码 → 容错解码链
（`internal/proc/proc.go::DecodeOutput`，`:74`，判据「解出来没有 U+FFFD」在 `:92-104`）；
② compose 命令形态 → 上下文 `compose_cmd` + 提示词
（**`internal/agent/agent.go:586`**、`internal/llm/prompts/system_up.txt:10-15`；原文的 `:576` 是旧行号，
**本轮改正**）；③ `logs_fetch` 空输出
不再下"容器可能未启动过"的结论，改为"日志命令无输出（exit=N）+ 四条排查提示"
（`internal/tools/builtin.go:199-204`）。第 4 行那条"纪律缺失"的修法落在提示词（见 §2 与下注），
在本轮新增的 §4.5 里能查到它在 Go 侧还额外由哪几道代码闸门兜着。

## 2. 三类归因（结论里必须写明是哪一类）

| 类别 | 典型症状 | 可以做 | 不可以做 |
| --- | --- | --- | --- |
| **① 项目自身** | 缺配置项、缺依赖、缺模板/静态资源、视图或路由装配错误 | **属于"修好它"的范围**：改必要配置 / 补依赖 / 补资源 / 改视图装配 → **重建产物** → 重启 → 重新验证。改前说明理由、自动快照，改后报告写清"改了哪个文件、为什么、怎么回滚" | 借机重构、改业务逻辑、改用户明确指定的目录/端口 |
| **② 环境** | 缺 docker/WSL/运行时/权限、端口被占、镜像拉不动 | 能绕则绕（换命令形态、换可用镜像源）；按自检的分层步骤说清"缺什么、怎么装" | 声称自己装好了（无 sudo）；静默换端口/换目录 |
| **③ 命令形态/工具** | `docker compose` 不存在、路径/引号写法、输出乱码、日志取不到 | 改自己的命令/取值方式，固定下来 | **记成项目缺陷**；在两种形态之间反复试 |

"进程在跑"**不等于**部署成功：`{"status":500,"error":"Internal Server Error"}` 也是"在跑"。
成功标准是**目标 URL 返回预期结果**，并且给出"修改前 500 → 修改后 200"这类对照证据。

**（v0.56.85 复核）** 这两句（三类归因写进结论 + 500→200 对照）在 Go 侧提示词里逐字存在：
`internal/llm/prompts/system_up.txt:79-93`（铁律 14「三类归因必须分清，结论里写明是哪一类」在 `:79-89` +
铁律 15「修完必须验证到'目标 URL 的预期结果'…给出**修改前后的对照**」在 `:90-93`），
另有 `internal/llm/prompts/system_v1.txt:38-45` 的同款表述（含"先调 `known_issue_lookup`"）。两处行号现场核过。

## 3. 已知故障模式库（`src/internal/kb/known/issues.json`，13 条）

纯本地正则匹配（无网络、无 LLM、零审批），每条给出四段：
**判定（含类别） → 定论前必须补齐的证据 → 最小修复（按序） → 验证方法**。

| key | 类别 | 触发信号（举例） |
| --- | --- | --- |
| `circular_view_path` | 项目自身 | `Circular view path [...]` + `Check your ViewResolver setup` |
| `compose_command_form` | 工具 | `unknown command: docker compose`、`unknown shorthand flag: 'd' in -d` |
| `garbled_output` | 工具 | 输出里成片 `\ufffd` |
| `logs_empty_but_running` | 工具 | `日志命令无输出`、`No such container` |
| `path_missing` | 配置 | `NoSuchFileException: /app/...`、`找不到文件` |
| `db_unreachable` | 配置 | `Access denied for user`、`Communications link failure`、`Unknown database` |
| `port_conflict` | 环境 | `Address already in use`、`port is already allocated` |
| `image_pull` | 环境 | `pull access denied`、`manifest unknown`、`ImagePullBackOff` |
| `dependency_resolve` | 配置 | `Could not resolve dependencies`、`npm ERR! code ERESOLVE` |
| `oom_or_killed` | 环境 | `OOMKilled`、`exit code 137` |
| `http_error_while_running` | 项目自身 | `"status":500,"error":"Internal Server Error"`、`502 Bad Gateway` |
| `container_env_missing` | 环境 | `0x8007019e`、`Cannot connect to the Docker daemon` |
| `db_charset_double_encoded` | 配置 | 库里中文成 `ç³»ç»Ÿ` 这类怪串、`character_set_client=latin1`、`Incorrect string value` |

**未命中不等于没问题**：此时返回的是**取证清单**（异常首行 / 响应体 / `docker ps -a` /
失败命令的 exit code 与 stderr / 项目里配置与文件是否真的存在 / 归因结论），
避免"库里没有 = 项目没毛病"的误读。

**（v0.56.85 复核；2026-11-03 补第 13 条）** 上表 **13 行**与 `src/internal/kb/known/issues.json` 的 `issues` 数组**同名同序**
（`circular_view_path`…`db_charset_double_encoded`；前 12 条是 2026-10-08 用 `ConvertFrom-Json` 现场数的，
第 13 条 `db_charset_double_encoded` 是后加的「库里中文双重编码」），
每条的 `scope` 与表格"类别"列逐行对上
（`project`=项目自身、`tooling`=工具、`config`=配置、`environment`=环境；四类的定义在
`issues.json` 的 `scopes` 里）；每条的字段正是本文说的四段：`meaning`（判定）→ `evidence`
（定论前必须补齐的证据）→ `fixes`（最小修复，按序）→ `verify`（验证方法），另有 `signals` 正则与
`notes`。上面那段"取证清单"就是 `issues.json` 的 `evidence_checklist` **六条**（顺序也一致）。
判据层在 `internal/kb/known/known.go`（`Issues()` `:118` / `Match()` `:174` / `Render()` `:262`），
工具层在 §4。
Python 侧那份 12 个 key 是**前 12 条**的同一集合、同一顺序（第 13 条 Go 侧新增，参考实现没有）—— 但**路径已变**：现在在
`python-reference/src/deployfix/known_issues.py`（`src/**` 里已无 `deployfix/` 包，
按 `D52` 只作保留备份，**本轮改正**了原文的 `src/deployfix/known_issues.py`）。

## 4. 两个新工具

### `known_issue_lookup(text, context?, limit?)`

把报错原文粘进来（最好含**异常首行**），返回命中模式的四段内容；未命中给取证清单。
零审批、无网络。

```
known_issue_lookup(text="javax.servlet.ServletException: Circular view path [/templates/default/pc/message]: … InternalResourceView.prepareForRendering …")
```

### `http_probe(url, expect_status?, timeout_s?, body_chars?, follow_redirects?)`

只读 HTTP 探针：**状态码 + 响应头 + 响应体头部**；默认 2xx/3xx 视为通过、默认不跟随重定向、
忽略宿主代理配置（部署探针永远直连目标）。5xx **也会把响应体带回来**——失败也是证据。

```
http_probe(url="http://127.0.0.1:8085/message")     # → HTTP 500 + body（这就是要修的证据）
```

**（v0.56.85 复核）** 两个工具在 Go 侧的真身与本文逐条一致：注册在
`internal/tools/defaults.go:204-253`（`known_issue_lookup`：`text` 必填 / `context` / `limit` 默认 3，
处理器 `internal/tools/extras.go::KnownIssueLookup`（`:19`）；`http_probe`：`url` 必填 / `expect_status` /
`timeout_s` 默认 10 / `body_chars` 默认 400 / `follow_redirects` 默认 false，
处理器 `extras.go::HTTPProbe`（`:54`））。"只读、零审批、不依赖网络/知识库"这句在 Go 侧是
`defaults.go:203` 的分组注释（不是工具描述文本 —— 原文写"说明里写着"，这里说准确一点）。
`http_probe` 的四条行为断言也在：默认 2xx/3xx 通过（`internal/tools/extras.go:70-72`）、
不跟随重定向（`extras.go:91`）、忽略宿主代理（生产原语 `internal/tools/system.go:275-286`）、
4xx/5xx **仍把 body 带回来**（`extras.go:101-105`，注释写着"否则'有报错但无证据'"）。
唯一的额外闸门：`http_probe` 要 `DEPLOYFIX_TOOLS_ALLOW_NETWORK=1` 才真出网（常量
`internal/tools/tools.go:93`；关着时如实回 "HTTP 探测未发起（闸门未开）"，`extras.go:107-113`）
—— 与 `known_issue_lookup` 的"无网络"是两回事。闸门关/开两档的单测在
`internal/tools/assembly_test.go:164-233`。

## 4.5 排障纪律的 Go 落点（本轮新增，2026-10-08 现场核）

§1–§4 说的都是**纪律**（"别拿乱码当证据""结论要写清归因""修到 URL 返回预期结果"）。
纪律除了写进提示词，还有一层**代码闸门**兜着 —— 下面这五行是现行实现，
每条都现场读过源码（行号即本轮核到的位置）。

| 纪律 | Go 落点 | 现场核到的样子 |
| --- | --- | --- |
| **"现在走到哪一步"** —— 状态机 11 态 | `internal/agent/state.go`：`State` 常量块 `:23-35`、声明序 `statesInOrder` `:38-41`、转移表 `AllowedTransitions` `:55-67`、`TerminalStates = {HARVEST}` `:70` | 11 态 = INTAKE / FINGERPRINT / DIAGNOSE / PLAN / APPROVE / EXECUTE / OBSERVE / VERIFY / SUCCESS / HARVEST / ESCALATE。**非法转移只发 `state_warning`、状态原地不动**（`StateFlow.Go` `:151-167`），会话不崩 |
| **"别空转"** —— 护栏 | `internal/agent/agent.go` 主循环 `:440-504`；阈值来自 `[agent]` 配置段（`internal/config/default_config.toml:55-59`） | 现场数出来是**四道**：① 探索护栏 `explore_stop_rounds=10`（`:440-460`，先警示 `explore_warn_rounds=6`）② 写偏航提示 `write_warn_rounds=6`（`:462-482`，注释里自称"护栏 #4"，**只提示不终止**）③ 停滞护栏 `stall_stop_rounds=6`（`:484-504`，连续"相同工具+相同证据"；收口段阈值翻倍、绝不失效 `:486-490`）④ 修复尝试硬护栏（`internal/agent/actions.go:110-124`、计数在 `internal/agent/budget.go::onVerifyFailure` `:309`）。**另有预算闸门** `budgetGate`（`agent.go:506-510`）—— 它不是护栏，是"轮次续期 / token 阈值 / 强制收口"。<br>⚠ 口径订正：任务描述里的"**五道护栏**"在现行 Go 实现里数出来是**四道护栏 + 一道预算闸门**；本文按代码写，不凑数。 |
| **"能改到什么程度"** —— 审批分级 T0–T3 | `internal/sandbox/analyzer.go::AnalyzeCommand`（`:319`）/ `AnalyzeCommandRoots`（`:332`）；判定表 `analyzer.go:47-112`；危险模式 `DangerSources`（`:113`）；`internal/sandbox/policy.go::DecideApproval`（`:46`） | T0 只读（auto/confirm）、T1 项目内写（confirm-once / auto / confirm-always）、T2 系统级/环境外（**每次 confirm**，`:105-106`）、T3 danger（**永不自动放行**：无快照直接 deny `:79`，有快照要用户显式输入 `danger` `:82`）。会话级"同类都允许"只对 **T1 且非危险**生效（`policy.go:58-59`），T2/T3 永不记忆 |
| **"算不算部署成功"** —— 8 种验证策略 | `internal/verify/`（判据写死在包注释 `verify.go:4-17`） | 8 种 = `verify_compose` / `verify_dockerfile` / `verify_script` / `verify_local` / `verify_services` / `verify_systemd` / `verify_k8s` / `verify_helm`；脚本实现分散在 `verify/{compose,dockerfile,script,services,k8s}.go`，Windows 服务那一支在 `verify/winservice.go`。判据一条都不放宽（例：`verify_local` 既无端口也无 pid → **直接失败**，"什么都没启动"不算成功） |
| **"进 Agent 循环之前先自检"** | `internal/selfcheck/`（`runselfcheck.go` / `selfcheck.go` / `fix.go` / `toolchain.go`）；阻断语义由 `[selfcheck].block_on_error` 决定（`internal/config/default_config.toml:119` 段、`:129` 那一行） | 自检 = 分层检查 + **能就地修的就修**（`fix.go`），修不了的才 `BLOCK` + `Manual: true`；工具链缺项的自动装 / 容器 shim 就在 `selfcheck/toolchain.go`（见 [toolchain.md](toolchain.md) §2） |

> **怎么读这张表**：提示词（`internal/llm/prompts/system_up.txt`）负责"让模型想做对"，
> 这张表负责"让它做不对时有人拦"。两边都改才算改完一条纪律 —— 只有提示词的纪律会在真机上被绕过。

## 5. 真机端到端：`D:\test`（gitee 论坛项目）——从"误判项目缺陷"到"一行挂载解决"

> **（v0.56.85 复核：本节原样保留）本节是 2026 年那次真机端到端的当场记录**（会话 id、89/29 次工具调用、
> 428 个模板文件、500→200 对照表、日志行数 3→0 都是**当时事实**），**不随代码更新、也不改写**；
> 其中的纪律已分别落在 §2（三类归因 / 对照证据）与 §3（`circular_view_path` 条目本身按这次结论写过：
> 先补外部目录挂载，仅在挂载无效时才考虑改源码重建产物）。

现场：三个容器全 `Up`（nginx / mysql healthy / java），`http://127.0.0.1/` 的 SPA 外壳能打开，
但后端所有 HTML 路由返回 500：

```
javax.servlet.ServletException: Circular view path [/templates/default/pc/message]:
would dispatch back to the current handler URL [/templates/default/pc/message] again.
Check your ViewResolver setup!
        at org.springframework.web.servlet.view.InternalResourceView.prepareForRendering(...)
```

### 三次真 LLM 排障会话（这条链路本身也是验收）

| 次 | 结果 | 暴露的问题 / 收获 |
| --- | --- | --- |
| ① | **进程 exit=1 崩掉** | `rich.errors.MarkupError: closing tag '[/templates/default/pc/message]'` —— 那条日志正是根因证据；读线程被打死 + 异常穿透终止会话 → 修渲染层 |
| ② | 拿到 500、调用 `known_issue_lookup`、**自行判定「project-side view resolver assembly issue」**，但被探索护栏判「10 轮未推进」转人工 | 它反复抱怨 "the output is truncated from the front, so I'm missing the exception header"（异常头在前、栈帧在后，尾部截断把首行砍掉）→ 改为证据优先截断 |
| ③ | 29 次工具调用：`http_probe` 拿 500 → `logs_fetch(..., grep=Exception)` 拿**异常首行** → `known_issue_lookup` 命中 → 读 `FreemarkerConfig.java`/`PathUtil.java`/`application.yml`/`Application.java` → 自行得出**部署缺项**结论，正要提交计划时触到 30 轮预算 | 归因正确且比预期更深：**不是**要改代码重建 jar，而是 compose 没提供应用期望的**外部模板目录** |

### 根因与修复（已落地并验收）

- jar 模式下应用从**外部目录**取模板：`application.yml` 的 `bbs.externalDirectory` 为空
  → 默认「jar 同级 `bbs` 目录」，即容器内 `/app/bbs/WEB-INF/foregroundView/`；
- 而 compose 只挂了 jar 与日志 → 容器内 `/app/bbs/WEB-INF` 只有 `data`/`log`，**没有 `foregroundView`**
  → 视图解析失败 → 落到通用转发解析器 → 500；
- 模板本身都在 jar 里（`BOOT-INF/classes/WEB-INF/foregroundView/**`，共 **428 个 `.html`**）。

修复（**部署层一行挂载，未改项目一行代码**）：

1. 从 jar 解出模板到宿主 `D:\test\bbs\WEB-INF\foregroundView\`（428 个文件）；
2. compose 的 java 服务加 `- ./bbs:/app/bbs`（备份为 `docker-compose.yml.bak-deployfix`）；
3. `docker-compose up -d --force-recreate java`（**注意**：配置变了但只 `up -d` 时 compose 回的是
   `Container java Running`，不会重建 —— 必须 `--force-recreate`）。

验收（修改前 → 修改后）：

| URL | 修改前 | 修改后 |
| --- | --- | --- |
| `http://127.0.0.1:8085/` | 500（`{"status":500,…}` JSON） | **200**（11 KB 渲染 HTML） |
| `http://127.0.0.1:8085/message` | 500 | **200** |
| `http://127.0.0.1:8085/login` | 500 | **200**（17 KB HTML） |
| `http://127.0.0.1:8085/admin/` | 500 | **200** |
| `http://127.0.0.1/`（nginx SPA） | 200 | 200 |

服务日志：`Circular view path` 行数 3 → **0**，该时段 ERROR **0**。

### 结论与教训

- `known_issues.circular_view_path` 已按真机结论改写：**先补"应用期望的外部目录"挂载**
  （从产物解出模板 + compose 加挂载 + `--force-recreate`），**仅在挂载无效时**才考虑改源码重建产物；
  早期版本把"改源码 + 重建 jar"当主路径，是**错的**（真机证明一行 volume 即可）；
- 反证实验也留在模式库里：注入 `SPRING_FREEMARKER_*`（loader path/suffix/enabled）后 500
  **逐字节相同** → 模板根由应用自己的配置决定，别在外部属性上耗轮次；
- 排障链路上每一环都必须"证据可达"：**解码正确 → 日志取得到 → 首行不被截断 → 渲染不崩**。
  这四件事任何一件坏掉，Agent 就会在真机上"看起来很努力但结论发虚"。

## 6. 回归

| 文件 | 覆盖 |
| --- | --- |
| `tests/test_known_issues.py` | 模式命中与归因（含"命令形态不得记成项目缺陷"）、未命中给清单、`known_issue_lookup` / `http_probe` 行为与提示词纪律（25 项） |
| `tests/test_ui_markup_safety.py` | 渲染安全：MarkupError 降级、外部文本 escape、读线程抗订阅者异常、缺失可执行文件提示（8 项） |
| `tests/test_evidence_truncation.py` | 证据优先截断（异常首行必须保留）+ grep 过滤与"没输出"的区分（6 项） |
| `tests/test_tool_evidence.py` | 解码、compose 命令注入、`logs_fetch` 诊断、提示词硬编码检查（10 项） |

**（v0.56.85 复核）** 这四份都还在，静态计数与括号里的项数**逐个对上**（8 / 6 / 10，以及
`test_known_issues.py` 18 个 `def test_` + 1 处 `parametrize`）；但它们是 **Python 参考套件**
（`D52`：保留备份、**不是**发行链判据）。
Go 侧的对应判据（路径逐个 `Test-Path` 核过，全在）：模式库与归因在 `src/internal/kb/known`
（`src/internal/kb/known/golden_test.go`）+ `src/testdata/golden/known_issues`；两个工具的行为在
`src/testdata/golden/tools`（`src/internal/tools/golden_test.go:281-283` 点名
`known_issue_lookup` / `http_probe`）与 `src/internal/tools/assembly_test.go:164-233`（出网闸门关/开两档）；
渲染安全在 `src/testdata/golden/ui`；解码链在 `src/testdata/golden/proc`。
§4.5 那张表的四层判据各有自己的单测：`src/internal/agent/golden_test.go`（护栏档位）、
`src/internal/sandbox/golden_test.go`（T0–T3 真值表，含 `TestT3IsNeverAutoApproved` `:104`）、
`src/internal/verify/golden_test.go`、`src/internal/selfcheck/golden_test.go`。
括号里的项数只做了**静态计数**核对（`grep '^\s*def test_'`），**没有运行测试去数**。
