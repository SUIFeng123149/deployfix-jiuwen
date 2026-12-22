# 自然语言入口（v0.41.0）：先问清楚，再动手

> 状态：**内容核对到 v0.56.46**（首次落地 v0.41.0）｜文档地图：[README.md](../README.md)
> **一句话：自然语言入口的契约 —— 用户一句话进来后，引擎按什么规则把它变成动作（以及边界）。**
>
> **维护（改动时看这段）**：
> - 契约的判据在 Go 侧提示词与入口代码（`src/internal/llm/prompts/**`、`src/internal/agent/**`）—— **改契约先改提示词**；
> - ⚠ 本文的"内容核对到"停在 v0.56.46：之后的行号/包名可能已漂，**按符号名搜**（布局换算同 [go-architecture.md](../dev/go-architecture.md)）；
> - 相关：local 形态用法见 [local-deploy.md](local-deploy.md)；界面接口面见 [web-api.md](../dev/web-api.md)；
> - 旧内容已归档：[archive/nl-entry-legacy.md](../archive/nl-entry-legacy.md)。

## 1. 实测发现的 5 个问题（v0.40.0 生产路径 14 条输入实测）

探针：临时 HOME + 真实配置副本 → 真引擎 `engine start` → `POST /api/ask`（12/14 真 LLM 判定）。

| # | 问题 | 证据 |
|---|------|------|
| ① | `classify_intent(config=...)` **收了 config 却从没用过** | provider 链与 `[llm].timeout_s` 对入口无效（永远读默认文件 + 写死 60s 超时） |
| ② | LLM 不可用时**静默**降级成关键词规则 | 用户看到的是"部署项目"，但其实是关键词猜的 |
| ③ | 与部署无关/说不清 → **一律判 deploy** | "帮我订一张机票"、"今天天气怎么样" 都落到部署分支；只因"没路径 + 没模板"才没出事 |
| ④ | 路径问题的提示**不区分原因** | 路径不存在 / 存在但不是项目 / 压根没给，都回同一句"未能确定项目路径，也没有匹配到内置组件模板" |
| ⑤ | 判定完**直接开工** | 说"帮我部署一个 redis"会立刻建工程 + 起会话，用户没有任何确认机会 |
| ⑥ | 部署参数**从不询问**（用户新增要求） | 部署到哪个目录、对外哪个端口，全由程序默认值决定 |

## 2. 现在的入口契约（`POST /api/ask`）

```text
第一遍（confirm 缺省 false）
  意图判定 → 解路径 → 若能匹配模板则只"计划"（不落盘）→ 返回 needs_input
  用户确认卡：部署到哪个目录？（**v0.56.190 起不再问端口**）

第二遍（confirm=true + deploy_dir；port 只在 API 调用方显式给了时才出现）
  这时才：落盘（建工程/创建目录）→ 起会话 → 把要求写进会话上下文
```

返回字段（节选）：

| 字段 | 含义 |
|------|------|
| `intent` / `label` / `confidence` | `deploy` / `preflight` / `debug` / **`other`**；`confidence=rules` 表示走了关键词兜底 |
| `degraded` / `degrade_reason` | **降级可见**：LLM 不可用时把原因（异常类型/消息）带给调用方与 UI |
| `needs_input` / `kind` / `questions` | `kind=confirm`（部署目录）/ `kind=clarify`（说清要做什么 / 项目路径） |
| `path_problem` | 诚实原因：`路径不存在：…` / `… 是一个文件，不是项目目录` |
| `warnings` | 目录为空、不像项目等（**只警告不拦**，用户可能比程序清楚）；端口被占用只在调用方**显式**给了 port 时才探 |
| `plan` | 命中内置模板但**尚未落盘**的计划（模板 key / 目录 / 端口） |
| `deploy_options` | 确认后的部署要求：平时**只有** `{"deploy_dir": ...}`（v0.56.190 起确认卡不再带 `port`），调用方显式给了才有 `"port"`；**v0.56.49** 有可复用事实时多一个 `reuse`（`src/internal/reuse` 的报告），它会随首条消息进会话上下文 |
| `reuse` | **v0.56.49** 复用事实（`skip` = 可跳过的步骤、`env_patches` = 上次的环境补丁、`git`/`build`/`deps`/`advice`）；确认卡文案里写清"这次是增量部署：可跳过 …" |

### 2.1 四种意图

- `deploy`：想部署并跑起来（含"装一个 redis"这类要新建组件的）；
- `preflight`：想知道要先准备什么环境/组件；
- `debug`：部署卡住/失败/无法推进；
- **`other`（新增）**：与部署无关（闲聊、问天气），或信息不足（"你好""帮个忙"）
  → **反问澄清**，不硬塞进 deploy。

规则兜底（LLM 不可用时）同样是四向：`debug > preflight > deploy > other`；
只说组件名（"redis"）不算"没说清"——能匹配到内置模板就按部署处理。

## 3. 部署前确认：只问部署目录

- **默认值只是建议**：`intake.Suggest()`（`src/internal/intake/deployopts.go:466`）给出工程目录；
- **端口不问用户了**（v0.56.190，用户第 1 条：前后端共存的仓库本来就该有多个端口）：
  确认卡上只有目录，`deploy_options` 里**连 `port` 这个键都没有** ⇒ 提示词里那段端口硬要求
  整段消失，由模型按项目实际定（多组件就有多个访问地址，终局报告的 `access_points` 本来就支持多个）。
  部署中真遇到"只有用户知道"的约束（例如这个项目对外只能用 6300-6400），模型用 `ask_user`
  当场问用户，答案原样回到它的上下文；模型没问、也没有先验证据时按项目默认/空闲端口决定，
  并在终局报告里写明。
- **调用方显式给了 port 时仍然是硬要求**：API（`POST /api/ask` 的 `port`）与 CLI（`--port`）
  给的端口照样进提示词的铁律 11（`src/internal/llm/prompts/system_up.txt`）与首条消息的
  「用户指定的部署要求」段（`src/internal/agent/agent.go:587` → `prompts.go:92-93`）
  ——必须真的被监听、要给证据、**禁止静默换端口**；这条路上端口占用仍然当场提示；
- **模板工程更强**：端口直接写进模板参数（redis 的 `port`、flink 的 `ui_port`），
  **生成的文件里就是用户要的端口**（比提示词更硬的保证）；
- **目录语义**：模板新建 → 工程就生成在该目录；本地项目 → 默认项目目录，
  改成别处则在别处部署（不动原项目文件，UI/提示词都写明）；git URL → 该目录就是**克隆目标**
  （v0.56.49 起：**里面已是同一个仓库**的克隆 → 直接复用 = 增量部署；别的仓库/杂物仍然 409，
  且消息里点名"该目录当前是另一个仓库：…"）；
  > **v0.56.46（用户报的 #1/#3）**：git URL 只是「代码从哪来」，**克隆到本机**该目录 ——
  > 它**不是**"另一台机器"（`/api/ask` 的 `remote` 因此恒为 `False`，「浏览…」照常可用，
  > 回包另有 `source_kind` 分档；**v0.56.190 起不再发 `source_note` 那句解释**）；
  > URL 也**绝不写进「我的项目」的工程目录**
  > （`src/internal/deployed/register.go` 的登记入口直接拒收网址，回填时按实际落地目录登记）；
- **端口占用当场提示**：用 `bind` 试探（毫秒级、**不起子进程**——Windows 无控制台产物起子进程会闪窗）；
  只在调用方显式给了 port 时探（确认卡不再带端口 ⇒ 平时这一探根本不存在）。
- **接入期的告警是"那一刻的实况"，项目就位后会被撤回**（v0.56.52，用户问的「未识别到
  docker-compose.yml…这句是残留还是设计」）：目录还空着时（代码要等会话里 clone/构建）说的是
  「目录还是空的…接入时无法识别部署形态，代码就位后会自动重新识别」，项目真的就位后
  `intake.RefreshFacts`（`src/internal/intake/discover.go:566`）把旧话清掉，界面补一条绿字
  「✓ 项目就位后重新识别：接入时那句…已不成立」。
  非空但确实认不出形态的目录，才保留原句「未识别到 docker-compose.yml / Dockerfile / 启动脚本」
  —— 那是真的"V1 不支持这种形态"。
- **「部署目录与项目目录不同」只在真不同时说**（v0.56.52）：`location` 是 git URL 时**不比**
  （网址不是项目目录，克隆目标本来就该是部署目录）；同一目录只差大小写/结尾斜杠也不算不同。

CLI 同源：`deployfix up/ask --deploy-dir <目录> --port <端口>`；交互终端还会提示确认
（回车即默认），非交互（`--yes`/管道）**不发明要求**——只带用户显式给的。

## 4. 边界（诚实地写在文档里）

- `agent --stdio` 的 `session.start` **不实现**脚手架与部署参数询问：调用方（编排程序）
  自己给 `location`；这条路径的定位是"给定项目路径开会话"，越界能力归 Web/CLI 入口。
- 确认卡只在 **bringup（部署托底）** 前出现；纯诊断会话（`debug`）先只读，
  写操作仍有审批闸门，所以不额外拦一道。
- 意图判定仍是"单次轻量 LLM 调用 + 关键词兜底"：**判不准时会问，不会保证一定判对**。
- 端口要求（只在调用方显式给的时候存在）靠提示词 + 模板参数落地；compose 无法从命令行覆盖
  ports，所以"跑了别的端口"这种情况靠 Agent 自证 + verify 环节发现。
- `ask_user` 在 CLI / `agent --stdio` / 远程宿主里**没有通道**（那里没人能答卡）：模型会收到
  一句如实的"这个环境里问不到用户"，然后自己做一个可回滚的决定或 `mark_stuck` —— 不伪造答案。

## 5. 相关文件（现行 Go 对位）

> 参考实现那一列是**归档副本**的路径：要看得先 `bash python-reference/extract-in-repo.sh`
> 解包到 `python-reference/src/`（已 gitignore）。

| 这一段讲什么 | 现行代码（Go） | 参考实现（归档，`python-reference/src/`） |
|---|---|---|
| 意图判定（四意图 + `degrade_reason`） | `src/internal/intake/intent.go`（`Intents` / `MaskDegradeReason:339`） | `deployfix/intake/intent.py` |
| 路径/端口的建议、校验、渲染 | `src/internal/intake/deployopts.go`（`Suggest:466` / `ParsePort:92` / `RequirementsBlock:597`） | `deployfix/intake/deploy_options.py` |
| 复用事实探测（`reuse`） | `src/internal/reuse/reuse.go` | `deployfix/intake/reuse.py` |
| `/api/ask` 的"问—确认—执行" | `src/internal/web/ask.go`（路由在 `src/internal/httpapi/httpapi.go`） | `deployfix/web/app.py` |
| `up/ask --deploy-dir/--port` 的确认流程 | `src/internal/cli/tree.go`（`--deploy-dir`/`--port`/`--deploy-mode`）+ `src/internal/cli/run_diagnose.go`（`deployOptionsFlow:468`） | `deployfix/cli/main.py` 的 `_deploy_options_flow` |
| 「用户指定的部署要求」段 + 铁律 11 + `ask_user` 段 | `src/internal/llm/prompts/system_up.txt`（嵌入在 `src/internal/llm/prompts.go`） | `deployfix/llm/prompts.py` |
| 确认卡（`.confirm`）+ 降级横幅 | `src/internal/webstatic/static/index.html` | `deployfix/web/static/index.html` |

守卫/回归：`src/internal/web` 的 ask 金标与装配测试、`src/internal/httpapi` 的 `/api/ask` 接线测试；
参考实现侧的 `tests/test_intent.py`、`tests/test_deploy_options.py`、`tests/test_web.py` **仍在仓库里**
但测的是**已归档的参考实现**（要跑先解包）。

> 旧内容（v0.41.0 时的参考实现路径清单）已归档：[archive/nl-entry-legacy.md](../archive/nl-entry-legacy.md)
