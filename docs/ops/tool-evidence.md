# 工具取证能力：解码、日志诊断、compose 命令（v0.45.1）

> 状态：**内容核对到 v0.56.108**（首次落地 v0.45.1）｜文档地图：[README.md](../README.md)
> **一句话：三处"让排障走偏"的工具缺陷（中文乱码 / 日志空结论 / compose 命令形态）+ 渲染层与截断的取证纪律。**
>
> **维护（改动时看这段）**：
> - 解码链落点 `internal/proc/proc.go::DecodeOutput`，判据是**解出来不许含 U+FFFD**（UTF-8 → GBK → Big5 → 逐字节替换）；
> - `logs_fetch` 三条分支在 `internal/tools/builtin.go`（docker / file / systemd），空输出那四条提示**别删**；
> - compose 命令形态这条链：`internal/agent/agent.go` 把 `ComposeHint()` 填进 `compose_cmd` → `internal/llm/prompts.go` → `internal/llm/prompts/system_up.txt`（三处同改）；
> - ⚠ 证据标记的完整正则是 `internal/tools/tools.go` 的 `EvidenceRE`（`fatal`/`refused`/`denied`/`错误` 也算）；
> - ⚠ 已知缺口（**v0.56.108 已补齐**）：读线程把 `emit` 包 `suppress(Exception)` 这道防护在 Go 侧的
>   对位落到了 `internal/proc/stream.go` 的 `emit`（`recover` 兜住订阅者的 panic），回归见 §5。

## 1. 输出解码：中文不再变 `�`

**问题现场**：某次真机部署会话（89 次工具调用）的工具输出里出现 **144 个 `U+FFFD`**：

```
������ D �еľ���
������к��� 0000-0000
```

模型据此判断"项目文件缺失"——而那条命令其实是 Windows 中文控制台（GBK/cp936）的输出
被按 UTF-8 解码导致的乱码，文件**根本不缺**。整场会话的结论建立在乱码上。

**修法**：命令输出一律以**二进制**读取，按原始字节解码，逐行解码后再作为 `log_line` 事件发出；
`logs_fetch` 的文件源同样按字节读 + 解码。

**（v0.56.85 复核）** 这一格原来的解码链写作"UTF-8 → GBK(cp936) → **latin-1**"，是**错的** ——
两棵树都没有 latin-1：Python 侧（已归档到 `python-reference/`）是
`_FALLBACK_ENCODINGS = ("utf-8", "gbk", "cp936", "big5")` 之后退 `locale.getpreferredencoding(False)`
（`python-reference/src/deployfix/proc.py`，按 `D52` 只作保留备份）；
**发行链的落点是 Go 的 `internal/proc/proc.go::DecodeOutput`（`:74` 起）**，同一个次序
UTF-8 → GBK → CP936 → Big5 → locale（末档逐字节替换）。两处细节值得写清：
① 代码里只显式调了 `gbkEncoding()` 与 `big5Encoding()`（`proc.go:81`、`:84`）—— cp936 与 GBK 同一族，
所以"CP936"这一档不是独立分支；编码表常量仍是四项
（`proc.go:34 FallbackEncodings = []string{"utf-8", "gbk", "cp936", "big5"}`，与 Python 侧逐字一致）；
② 判据是"该编码能解出**没有 U+FFFD** 的结果才算成功"（`decodeStrict`，`proc.go:92-104`；
x/text 的 GBK/Big5 解码器对非法字节吐 U+FFFD 而不是报错，所以不能只看 error —— 见 `proc.go:71-73`）。
原文里的 `bufsize=0` 是 Python 侧的实现细节，Go 侧的对位是"stdout/stderr 一律收进 `bytes.Buffer`
再 `DecodeOutput`"（`RunText`，`proc.go:159-172`）与流式那条的 `internal/proc/stream.go:138`
（逐行 `DecodeOutput` 后回调）。

**验收**：`tests/test_tool_evidence.py` 的 `test_streaming_decodes_gbk_output` /
`test_streaming_decodes_utf8_output` / `test_streaming_emits_decoded_log_lines`
在 GBK 字节上断言中文可读、无 `U+FFFD`（该文件共 10 个 `def test_`，静态计数核过）。
**（v0.56.85 复核）** 原文在这里点名的 `test_stream_output_decoded_gbk` **不存在** —— 真实名字是上面那三个
（Python 参考套件）；Go 侧的解码判据在 `src/testdata/golden/proc` 与 `src/internal/proc/proc_test.go`、
`stream_test.go`。

## 2. `logs_fetch`：取不到日志时给"下一步"，而不是给结论

**问题现场**：容器明明是 `Up`（`java`、`mysql healthy`、`nginx` 都在跑），
`logs_fetch(source=docker, service=java, tail=400)` 却回了一句

```
docker compose logs 无输出（容器可能未启动过）
```

于是模型认为"服务没起来"。真实原因是 compose 项目名/服务名与现场不符（本机还有
`docker compose` 子命令缺失的问题，命令本身就没跑成）。

**修法**：空输出不再下结论，而是给出**事实 + 排查提示**。**（v0.56.85 复核：下面这段已按代码逐字对过 ——
原文引的是**三条**提示，现在是**四条**，且内容不同：第一条从"用 `docker ps -a` 拿真实容器名"
改成了"用 `ps` 核对容器名/服务名"，原来那条"日志可能被挂载到宿主目录"已不在。）** 现行输出
（`internal/tools/builtin.go:199-204`；Python 侧同文案那份在归档
`python-reference/src/deployfix/tools/builtin.py`）：

```
日志命令无输出（exit=N）：<实际执行的命令>
stderr 原文：<原文，超 600 字截断；空则写"（空）">
提示：① 容器名/服务名是否对上（`<本机 compose 命令的首词> ps`）；② 容器是否真在跑；
      ③ 是否被 grep 过滤掉了（去掉 grep 再看）；④ 直接取某个容器日志用
      `docker logs <容器名> --tail 200`（**必须带 --tail**：大日志不带它会超时）。
```

同时 `docker` 分支改用 `RunText`（统一编码处理，`builtin.go:168`），`file` 分支按字节读 + 解码
（`builtin.go:213-215`），`systemd` 分支也走 `RunText`（`builtin.go:240`）。

## 3. compose 命令形态：写进上下文，别再让模型猜

**问题现场**：真机会话里出现 2 次

```
[exit=125] unknown shorthand flag: 'd' in -d
[exit=1] docker: unknown command: docker compose
```

这台机器上 Docker Desktop 装了、**compose 插件没装**，只有独立的 `docker-compose.exe`。
DeployFix 内部调用早已用 `resolve_compose()` 自适应，但**模型不知道**——它按提示词里
硬编码的 `docker compose up -d --build` 去试，撞墙后既浪费轮次，又在最终报告里
把"compose 命令不存在"写成了项目缺陷。

**修法**：
- `core/agent.py` 新增 `_compose_command_hint()`：把本机 **解析出来的** compose 命令
  （如 `docker-compose`）作为上下文 `compose_cmd` 传下去；
- `llm/prompts.py`：`build_context_message` 输出「本机 compose 命令」一行；
  系统提示词不再硬编码命令形态，并明确写：`unknown command` / `unknown shorthand flag`
  **是命令形态问题，不是项目缺陷**，立刻改用上下文里那条命令，不要两种形态反复试。

**（v0.56.85 复核：上面两条在 Go 侧逐条兑现，行号已改正）** `_compose_command_hint()` 的对位是
`internal/agent` 的 `Deps.ComposeHint`（**字段声明 `agent/deps.go:330-332`**；生产实现
`agent/system.go:364-383` 的 `composeHint`，捕"探测失败/闸门关着"两档 → `""`），
它在建上下文时填进 `compose_cmd`（**`internal/agent/agent.go:586`**）；`build_context_message` 的对位是
**`internal/llm/prompts.go:187-189`**（`# 本机 compose 命令（执行 compose 一律用它）` + `- <命令>`）；
"不硬编码命令形态 + `unknown command`/`unknown shorthand flag` 是命令形态问题"那句逐字在
`internal/llm/prompts/system_up.txt:10-15`。
**（本轮改正）** 原文那句"全文只剩这一处提到 `docker compose`"**是错的** ——
`grep 'docker compose' src/internal/llm/prompts/*.txt` 有 **3 处**：`:10`（compose 策略那一行）、
`:13`（报错点名）、`:88`（三类归因铁律 ③ 里把 `docker compose` 当作"命令形态/工具"类的例子）。
三处都是**点名错误形态**的用法，没有一处是"硬编码让模型照抄"，结论不变。

**验收**：`tests/test_tool_evidence.py` 断言上下文含 compose 命令、提示词不再硬编码
`docker compose up`、`logs_fetch` 的空输出带提示（Python 参考套件，10 项）。**（v0.56.85 复核）** Go 侧的对位判据：
`src/testdata/golden/llm/cases.json:301-308`（`full_context_every_section`，`compose_cmd` 在 `:308`）
+ `src/internal/llm/assembly_test.go:181`（"证据优先"那条铁律的装配检查）；
compose 命令解析自身的金标在 `src/testdata/golden/compose`（`internal/compose/golden_test.go`）。

## 4. 渲染层不能吃掉证据（v0.46.0 真机验收抓到的致命 bug）

**问题现场**：用 0.46.0 之前的代码对真实项目跑一次排障（`deployfix ask "…500…排查并修好" --yes`），
进程直接以 exit=1 崩掉：

```
rich.errors.MarkupError: closing tag '[/templates/default/pc/message]'
  at position 68 doesn't match any open tag
  File ".../ui/render.py", line 39, in render_log_line
    console.print(f"      [dim]┃ {line}[/dim]")
```

那条日志正是**根因证据**（Spring 的 `Circular view path [/templates/default/pc/message]`），
里面含 `[/…]` 片段 → rich 把它当闭合标签 → `MarkupError`：

1. 读线程被异常打死（后续日志再也收不到）；
2. 异常穿透到 `_run_diagnose` 的兜底 `except` → **整场排障以「内部错误」退出**。

也就是说：**最关键的证据行恰好打不出来，还把排障打断**。三处一起修：

| 位置（Python 时代） | 修法 | Go 对位（2026-10-08 现场核） |
| --- | --- | --- |
| `ui/console_safe.py` | `print` 捕获 `MarkupError` → 降级为纯文本重打（兜住所有调用点，包括将来新增的） | ✅ `internal/ui/console.go:85-99` `(*SafeConsole).Print` |
| `ui/render.py` | 对一切外部文本 `escape()`：日志行、工具输出摘要、状态告警、会话回放、**报告正文（模型输出）** | ✅ `internal/ui/render.go:20-41`（`markupEscapeRe` `:39` + `EscapeMarkup` `:41`） |
| `tools/builtin.py` | 读线程 `events.emit(...)` 包 `suppress(Exception)`：**订阅者异常绝不能中断日志采集** | ✅ `internal/proc/stream.go:143-155`（v0.56.108 补齐，见下） |

**（v0.56.108 补齐）上表三行在 Go 侧现在都有对位**：`internal/ui/console.go:85-99`
（`Print` 捕 `ErrMarkup` → 纯文本重试一次，注释里就写着 v0.46.0 那次真机教训）、
`internal/ui/render.go:20-41`（一切外部文本先 `EscapeMarkup`），以及**第三行这一道**——
`internal/proc/stream.go` 的 `emit` 现在把回调包在 `func(){ defer func(){ _ = recover() }(); opts.OnLine(line) }()` 里。
补之前的样子（v0.56.85 复查记录）：`internal/tools/exec.go` 直接调 `ctx.Events.EmitLogLine(line)`，
`internal/proc/stream.go:128-129` 那个 goroutine 里只有 `defer reader.Close()`、**没有 `recover`**，
而 `internal/events/events.go:8` 明写
**"订阅者抛错向上传播（Python 侧没有 try/except）"**（照抄 `events.py` 的语义）。
后果比 Python 更重：Python 侧只打死读线程、会话还在（原件在归档
`python-reference/src/deployfix/tools/builtin.py`，回归 `tests/test_ui_markup_safety.py:113`），
而 Go 侧那个 panic 起在 goroutine 里 ⇒ **整个进程**。
回归：`internal/proc/stream_test.go::TestRunStreamingSurvivesPanickingOnLine`（真子进程、真管道；
订阅者在 `boom` 那一行 panic，断言「进程不炸 + 之后的行照样回调 + 全量输出不受影响」）。

另外两处真机反馈一并修掉：`exec_command` 遇到可执行文件不存在时（Windows 无 `grep`，
原文只有 `[WinError 2] 系统找不到指定的文件。`）改为明确提示「哪个可执行文件不存在 +
改用内置 `search` / `findstr` / `docker exec`」；`logs_fetch` 的排查提示补上
「直接取容器日志必须带 `--tail`（大日志不带会超时）」。
**（v0.56.85 复核）** 这两条 Go 侧都在：不存在可执行文件的提示在 `internal/tools/exec.go:209-221`
（Go 版还多给了 `tar -xf` / `python -m zipfile` / `docker run … unzip` 三条出路，并明写
"不要重复提交同一条不存在的命令"），`--tail` 那条现在是空输出提示的第 ④ 条
（`internal/tools/builtin.go:203-204`）。

回归：`tests/test_ui_markup_safety.py`（8 项，静态计数核过）——含「给渲染层喂含 `[/templates/…]` 的
证据行不许抛异常且必须打出来」「订阅者炸掉也要把后面的日志收完」。
这是 **Python 参考套件**（`D52`：保留备份、**不是**发行链判据）；Go 侧对位是
`src/testdata/golden/ui` 与 `src/testdata/golden/uireport`（`src/internal/ui/golden_test.go`：
`console_cases` 46 / `approve_cases` 45，两个数现场核过）。

## 5. 证据优先截断：长输出不许砍掉异常首行（v0.46.0 真机验收第二次）

**问题现场**：修掉渲染崩溃后再跑同一条排障，工具/归因都对了（`http_probe` 拿到 500、
`known_issue_lookup` 命中、模型自己说出「This is a project-side view resolver assembly issue」），
但它反复抱怨：

```
The output is truncated from the front, so I'm missing the exception header.
The stack trace is truncated at the front (the exception header is cut off).
```

`java` 容器日志里**异常头在前、栈帧在后**，而"只留尾部"的截断恰好把
`Circular view path [/templates/default/pc/message]` 那一行砍掉。它连换
`docker logs java --tail 400 / 600 / 800 / 300 / 400` 重取 **5 轮**都没拿到首行，
最后被探索护栏判「连续 10 轮未推进」转人工（会话 `s678e6c683e`）。

**修法**（Go 落点：`internal/tools/tools.go` 的 `Tail`（`:363-406`）与 `Cap`（`:348-354`）；
Python 侧原件 `tools/builtin.py::_tail`）：

| 情况 | 行为 |
| --- | --- |
| 文本里有报错标记 | 保留**标记处上下文（`TailHeadRatio`=55%）+ 末尾（`TailTailRatio`=40%）**，标记前先回退 `TailMarkerContext`=120 字，中间只省重复栈帧，并写明"已定位报错标记在第 N 行、中间省 M 字符" |
| 没有标记 | 首 `ReadFileHeadRatio`=25% + 末 75%（开头常是命令回显/条目头，结尾是最新状态），省略处显式标注 |
| 短文本 | 原样返回 |
| 两段重叠 | 直接给尾部（照抄参考实现，连"负数省略量"一起照抄，`tools.go:384-387`） |

**（v0.56.85 复核：标记集合按代码补全）** 报错标记的**真身**是
`internal/tools/tools.go:74-75` 的 `EvidenceRE`（大小写不敏感、多行）：
`exception` / `caused by` / `traceback` / `\berror\b` / `fatal` / `failed` / `refused` / `denied` /
`失败` / `错误` / `异常` —— 原文只列了其中 7 个（少 `fatal` / `refused` / `denied` / `错误`）。
采样上限 `TailSampleChars`=200000 字符（`:67`、`:369-371`），比例常量的定义在 `tools.go:60-69`
（**它们本身是契约**，改一个数字用户看到的省略字符数就变）。

顺带修掉一处误导：`logs_fetch` 在 `grep` 把输出全过滤掉时回的是「日志命令无输出」，
让人以为命令没跑起来 —— 现在明确回「grep 过滤后无匹配：在最近 N 行里没有包含 'X' 的行」
并提示"报错可能更早 → 提高 tail"。
**（v0.56.85 复核）** 这条只在 **docker 分支**生效（`internal/tools/builtin.go:185-190`，判据是
`grep != "" && len(rawLines) > 0`）；现行原文是三段提示：① 去掉 grep 看原始输出；
② 报错可能更早 → 提高 tail 重取；③ 已落盘的话用 `search` 工具按关键字找。
`file` 分支的空结果仍是另一句（`builtin.go:221`「日志文件为空或都被 grep 过滤：<path>」）。

回归：`tests/test_evidence_truncation.py`（6 项，静态计数核过）。

## 回归

| 文件 | 覆盖 |
| --- | --- |
| `tests/test_tool_evidence.py` | 解码（GBK/UTF-8）、compose 命令注入、`logs_fetch` 空输出诊断、提示词硬编码检查（10 项） |
| `tests/test_ui_markup_safety.py` | 渲染安全：MarkupError 降级、外部文本 escape、读线程抗订阅者异常、缺失可执行文件提示（8 项） |
| `tests/test_evidence_truncation.py` | 证据优先截断 + grep 过滤与"没输出"的区分（6 项） |

**（v0.56.85 复核）** 这三份都还在，静态计数与括号里的项数**逐个对上**（10 / 8 / 6，且三份都没有
`parametrize`）；但它们是 **Python 参考套件**（`D52`：保留备份、**不是**发行链判据）。
Go 侧的对应判据（路径逐个 `Test-Path` 核过，全在）：解码链在 `src/testdata/golden/proc`；
工具输出与证据优先截断（`tail_*`）在 `src/testdata/golden/tools`
（`src/internal/tools/golden_test.go:27` 点名这一档；`known_issue_lookup` / `http_probe` 两个分派
在 `:281-283`）；compose 命令解析在 `src/testdata/golden/compose`；compose 上下文那一行在
`src/testdata/golden/llm/cases.json:301-308`；渲染安全与编码降级在 `src/testdata/golden/ui`、
`src/testdata/golden/uireport`（`src/internal/ui/golden_test.go`：`console_cases` 46 /
`approve_cases` 45）。出网闸门关/开两档在 `src/internal/tools/assembly_test.go:164-233`。
括号里的项数**没有运行测试去数**（静态计数不算判据）。

排障纪律与归因（这三处修好之后，还要让模型按正确的方式用它们）见
[diagnosis.md](diagnosis.md)。
