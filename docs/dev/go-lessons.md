# Go 迁移 · 教训账（`go-architecture.md` `§10.4` 全文，258 条 → **现累计 293 条**；编号最大 294，缺第 203 条）

> 状态：**内容核对到 v0.56.61**（首次落地 v0.56.55）｜文档地图：[README.md](../README.md)
> **一句话：Go 迁移的教训账（每条 = 结论 + 为什么 + 出处）；「§10.4 第 N 条」就指本文第 N 条。**
>
> **维护（改动时看这段）**：
> - ⚠ **别通读**（近 4,000 行）：开工前先过 [go-architecture.md](go-architecture.md) **§10.4 的 12 条硬检查清单**，要具体教训时**按编号搜**（如搜 `158.`）或点清单里的 `#N` 锚点；
> - ⚠ **编号只增不改**：1–194 保持不变（历史引用不断）；同族教训**合并进最早那条**并注"同族第 N 次"（所以编号数 < 实际次数）；
> - ⚠ **本账本按设计不改正文**（同 [roadmap.md](roadmap.md)）：里面的 `xxx.py` / 缺 `src/` 前缀的 `internal/xxx` 是**当时的事实**；
>   换算：`internal/xxx` / `testdata/` ⇒ `src/internal/xxx` / `src/testdata/`；`src/deployfix/xxx.py` ⇒ `python-reference/src/deployfix/xxx.py`；
> - ⚠ 本文**没有 `##`/`###` 小节**（`#` 标题 + 平铺编号条目），下面的「目录」是按编号区间分组的导航；行号会漂 ⇒ 按符号名搜。

---

## 导航（按编号区间）

| 组 | 条目区间 | 跳到 |
|---|---|---|
| §1 | 第 1–35 条 | [`#sec1`](#sec1) |
| §2 | 第 36–70 条 | [`#sec2`](#sec2) |
| §3 | 第 71–105 条 | [`#sec3`](#sec3) |
| §4 | 第 106–140 条 | [`#sec4`](#sec4) |
| §5 | 第 141–175 条 | [`#sec5`](#sec5) |
| §6 | 第 176–210 条 | [`#sec6`](#sec6) |
| §7 | 第 211–245 条 | [`#sec7`](#sec7) |
| §8 | 第 246–294 条 | [`#sec8`](#sec8) |

- **编号里两处已登记的错位**（照原样保留，**未改号**）：① **缺第 203 条**（第 202 条之后直接是
  第 204 条）；② **第 289 / 290 / 291 条排在第 285–288 条之前**（第十三批的三条先落，第 285–288 条随后补）。
- **按编号搜**仍然是最快的用法：搜 `158.` 直接到第 158 条；也可直接点 §10.4 硬检查清单里的 `#N` 链接。

---

<a id="sec1"></a>
<a id="1"></a>
1. **`encoding/json` 会转义 `<` `>` `&` 与 U+2028/U+2029** → 与 Python 输出不一致，且会让
   "帧里出现裸 U+2028 就拒绝"这条不变量**永远不触发**（Python 的 `ensure_ascii=False` 不转义它们）。
   所以 `internal/pyjson` 自己实现转义（`Quote`）；
<a id="2"></a>
2. **键序**：Go 的 map 无序 → 帧用保序的 `*pyjson.Object`（`protocol.Frame` 就是它）；
<a id="3"></a>
3. **大整数**：`float64` 会丢精度 → 解析一律 `json.Number`（`9007199254740993` 逐字保留）；
<a id="4"></a>
4. **尾随垃圾**：Go 的 `Decoder` 默认忽略 `{"a":1} x` 里的 `x`，Python 报错 → 显式再取一个
   token 断言 `io.EOF`；
<a id="5"></a>
5. **数字字面量的"拼写"**（`1e3` vs `1000.0`）只在**构造**方向可能不同（现有构造用例全是整数，
   尚未登记差异）；解析方向由规范化抹平；
<a id="6"></a>
6. **Python 的 falsy 归一**（store 金标抓到的真差异）：会话表读 `stack` 时参考实现写的是
   `str(parsed.get("stack") or "")` —— payload 是 `{}`（或 stack 为 `None`/`""`/`0`/`false`/空容器）时
   结果是 `""`，而"直接 `str(None)`"会给出 `"None"`。Go 侧必须先做 falsy 归一（`isFalsy` + `stackText`）。
   教训：**凡是 `x or 默认值` 这样的 Python 惯用法，迁移时都要当成契约逐条对账**（不是"实现细节"）。
     > **同族续记（第十二批 · S2 轨，2026-09-22）—— 第三次：`pyStr(nil)` 折出的是**字面量 `"None"`****：
     > `deploy_mode or cfg["deploy"].mode` 的语义是"**假值就取另一边**"（`nil` / `""` / `{}` 都算假），
     > 而 Go 侧先 `pyStr(...)` 折成字符串 ⇒ `nil` 变成**字符串 `"None"`**（**真值**！）⇒
     > `web.Normalize("None")` 直接报「部署方式只能是 auto / container / local（收到「None」）」——
     > 一个**永远非法**的值（`internal/cli/run_diagnose.go:244-246` 的 `deployModeValue`，
     > 注释里就写着"不能折成 `pyStr`：`web.Normalize(nil)` 才是 `auto`"）。
     > ⇒ 与正文同一句话、多一条推论：**"折成字符串"与"保留假值语义"是两件事** ——
     > `a or b` 这类表达式在 Go 侧必须**原样传 `any`**（`nil` 才等于参考实现的"假"），
     > 而**任何 `pyStr` / `fmt.Sprintf` 都要放在"假值判定之后"**（第 **11** 条是同族的判据面）。
<a id="7"></a>
7. **`set_summary` 的截断按字符**（`summary[:2000]`）→ Go 用 `[]rune` 而不是字节切片；
   `text[:400]`（KB 工具输出）同理。
<a id="8"></a>
8. **NULL 语义**：`tokens`/`summary`/`exit_code` 可为 NULL，Python 返回 `None`、Go 必须返回 `nil`
   （用 `sql.Null*` 扫描，别用零值）；
<a id="9"></a>
9. **`json.Number` 的传染**：`store.Get`/`ProjectFacts` 返回的对象里数字是 `json.Number`（保精度，
   与 Python int/float 对应），**不是** int64/float64 —— 调用方比较请走 `pyjson.CanonicalString`；
<a id="10"></a>
10. **Python 的 `\w` 与 `\b` 都是 Unicode 语义**（errs 金标抓到的第二类"惯用法"坑）：中文算词字符，
    所以 `错误abc12345678` 里的 hex **不**是词边界、`/home/用户/项目/主文件.py` 要**整段**吃掉。
    Go 侧两处都要显式处理：字符类写 `[\p{L}\p{N}_]`，带 `\b` 的模式（UUID/HEX/IP/VER）走
    **手工边界判定**（`internal/errs/boundary.go`）—— RE2 没有 lookaround，直接用 Go 的 ASCII `\b`
    会在中文旁边误吃 token，而 `sig_hash` 是 KB 表主键，差一个字符就把老案例全丢了；
     **同族第 3 次复现（P3 第十块）**：`\s` 与 `\d` 也在 `intake/deploy_options.py` 与
     `intake/intent.py` 里各踩一次 —— 三个具体的档：① `_PORTS_KEY` / `_PORT_ENTRY` / `_EXPOSE`
     的 `\s`（`ports　:` 这种**全角空格**也算 `\s`，只用 Go 的 `\s` 会漏）；
     ② `intent._PATH_RE` 的 `[^\s"'，。]+`（**不换行空格 / 全角空格**都终止路径，两侧结果不同）；
     ③ `\d` / `str.isdigit()` 认 **Unicode 十进制（Nd）**：`parse_port("８０８０")` 在参考实现里是
     **8080**、`parse_port("٤٤")` 是 **44** —— Go 侧 `[0-9]` + `strconv.Atoi` 会**响亮报错**
     （"看着更安全"，其实是行为分叉）。修法：`\s` → `pySpaceClass`、`\w` →
     `[\p{L}\p{N}\p{M}\p{Pc}]`、`\d` → `pyDigitValue`（Nd 区段按"连续 10 个数字"推值）。
     **不在覆盖范围的那一档如实登记**：`²` 这种"`isdigit()` 为真但 `int()` 抛 `ValueError`"
     的 No 字符 —— 参考实现是**未捕获异常**（入口崩），Go 侧回人话错误。

<a id="11"></a>
11. **`if v` 的真值判定**：`exit_code=0`、空串、`0` 在 Python 里都是假值（`artifact_name` 的版本号、
    `_structured` 的 sig_head 拼接都踩这个）—— Go 侧要显式 `isTruthy`，别用 `!= nil` 代替。
     > **同族续记（第十二批 · S 轨，2026-09-22）**：这一族在**会话表的 `last_probe`** 上又现形一次 ——
     > `run_remote_doctor.go` 的单测拿**空 `last_probe`**（`{}`）的条目，期望 `last_reachable` 是
     > `null` 却得到 `false`：Python 的 `if last` 里**空 dict 是假值** ⇒ "有 `last_probe` 但一个字段
     > 都没有"与"从未体检"在参考实现里落**同一档**（`None`）。Go 侧照抄就得判
     > `LastProbe != nil && len(Fields()) > 0`（**不是** `!= nil`）。
     > ⇒ 与第 **6 / 11** 条同一句话：**`{}` / `[]` / `0` / `""` 全在"假"这一档**，
     > "容器非空"与"Python 眼里的真"是两件事。
<a id="12"></a>
12. **Go 的零值 ≠ Python 数据类的默认值**（services 这一层主动对齐的）：`HealthCheck(retries=20)` 在 Go 里
    若只写 `Test`/`Interval`/`Timeout`，`retries` 就是 **0** —— 类型正确、编译通过、行为变了。
    迁移所有 `@dataclass` / pydantic 默认值时**逐字段抄写**（`internal/services` 用 `defaultHealth(...)`
    收口，`internal/models` 用 `New*` 构造函数收口）。同理：空容器默认值要显式给 `[]`/`{}`，
    Go 的 nil 切片会序列化成 `null`（services 的 `aliases` 就靠这条）。
<a id="13"></a>
13. **两条平行切片必须同增同删**（events 里的真错）：`Bus` 用 `subscribers` + `ids` 两条切片保存
    订阅者与其 id，`Subscribe`/`Unsubscribe` 起初只动了 `subscribers` → 混用 `SubscribeID` 与
    `Subscribe` 时**按 id 退订会退掉别人**。现已把增删收口到唯一入口 `removeAt`，并用
    `_scratch/probe_events_alignment.sh` **反证过**（旧行为下报 `[target anon2]`，期望 `anon1,anon2`）。
    教训：Go 里"平行数组"是手写索引的常见来源，再加订阅入口时优先改成"一个 struct 切片"。
<a id="14"></a>
14. **`\b` 与 `\s` 的 Unicode 语义又踩了一次**（errs 之后是 shellenv）：Python 的 `\b` 是 Unicode
    边界（`错误CategoryInfo` **不**算匹配），Python str 模式的 `\s` 等于 `str.isspace()` 的集合
    （含 `\u00A0`/`\u3000`），而 Go 的 `\b` 只有 ASCII、`\s` 只有 5 个字符。RE2 没有 lookaround，
    所以 `\b词\b` 改写成 `(?:^|[^\p{L}\p{N}_])词(?:[^\p{L}\p{N}_]|$)`（只问"存不存在匹配"时消费
    边界字符是等价的），`\s` 展开成显式字符类。**同一个坑踩两次了 → P2 之前抽一个 `internal/pytext`**
    （Python 语义的 `\b`/`\s`/字符切片/`str or ""`），别再各包手写一遍。
<a id="15"></a>
15. **`pathlib.PurePath.suffix` ≠ `filepath.Ext`**：`.ps1`（点在开头）在 Python 里**没有后缀**
    （`Path(".ps1").suffix == ""`），`a.` 也没有；`filepath.Ext` 会给出 `".ps1"`/`"."` ——
    一个"名字叫 `.ps1` 的文件"会被 Go 误当成 PowerShell 脚本（金标用例 `dotfile_named_ps1` 钉住）。
    `Path.name` 只按 `/` 切，所以 Windows 风格路径在 Linux 上整串就是"文件名"（原因文案里也会体现）。
<a id="16"></a>
16. **`.py` 脚本的解释器是"有意差异"**：Python 用 `sys.executable`（引擎自己的解释器），Go 二进制
    没有"自己的解释器" → `shellenv.SysExecutable` 由宿主注入，为空时按 `python3`/`python` 从 PATH 找。
    金标把两侧都归一成 `<PYTHON>`（用例 `python_script` / `python_script_missing` 证明两侧行为一致），
    真实的解释器由 P2 的引擎在启动时决定。
<a id="17"></a>
17. **正则翻译必须区分"字符类内 / 类外"**（known_issues 金标第一版抓出的两个真错）：
    把 Python 的 `\w` 机械替换成 `[\p{L}\p{N}_]`，遇到 `[\w-]` 就变成 `[[\p{L}\p{N}_]-]`
    —— 类里嵌了方括号，整个类语义**静默废掉**（表现是"某些模式永远不命中"，不报错）；
    `[^\s:]` 同理。所以翻译器要带 `inClass` 状态：类内只展开**类的内容**，
    且 `\W`/`\S`/`\D`/`\b` 在类内**直接报错**（取反与退格没法用 RE2 表达）。
    教训：**"看起来等价的字符串替换"是这一层最危险的写法** —— 它不报错，只是永远不匹配。
<a id="18"></a>
18. **导入期常量 vs 调用期解析**（HTTP 金标抓到的真事）：`config.APP_DIR`/`CONFIG_FILE` 是**导入时**
    算的常量，而 `capabilities.py` 又是 `from deployfix.config import APP_DIR` **按值绑定**的 ——
    于是 `/api/v1/capabilities` 里的 `engine.home` 取决于"谁先导入"：命令行跑 regen 得到 `<TMP>`，
    在 pytest 进程里跑（`capabilities` 早已被导入）得到**真实 home**。金标因此红过一次。
    **Go 侧必须一律"调用时解析"**（`config.AppDir()` 而不是包级变量），否则同一个进程里换 home
    就会报出陈旧的路径 —— 这正是 Python 侧 `config.py` 注释里记着的 v0.31.0 事故（测试 key 写进
    开发机真实配置）的同一类根源。
<a id="19"></a>
19. **金标守卫要打印"第一处 diff"**：原来只有"金标与参考实现不一致：['…']"，查一次要手工 diff
    一次；现在 `tests/test_go_golden.py` 用 `difflib` 打出前 20 行（`-` 金标 / `+` 刚跑的参考实现）。
    这条是给**下一轮的人**省时间的：金标红是常态（每次有意的契约变更都会红一次）。
<a id="20"></a>
20. **CLI 的 prog 名不是一个值**（CLI 面金标钉住的）：同一份命令树，`python -m deployfix --help`
    打印 `Usage: python -m deployfix …`，而 TestClient 式的 `CliRunner` 里是 `Usage: root …`
    （typer/click 从 `sys.argv[0]` 推 prog）。Go 侧用 cobra 时要显式决定 `Use`/`SetArgs` 的取值，
    别让它随"怎么被调用"漂移 —— 已装客户端会拿 stdout 做匹配（`agent_stdio` 与验收脚本会 grep 关键行）。
    另外 `config set` 的形状是 **`path=value`**（不是两个位置参数），漏了 `=` 只报"格式应为 path=value"。
<a id="21"></a>
21. **SSE 帧的细节必须照抄**（HTTP 金标实测）：帧是 `id: <seq>\n` + `data: <JSON>\n` + **空行**；
    **事件类型在 JSON 的 `type` 字段里，不在 `event:` 行**（按 `event:` 找会一条都读不到，本轮探针
    就先踩了一次）；心跳是 `data: {"type":"_hb","seq":0}`；`seq` 从 1 起单调。
    另外**路由覆盖清单必须由 app 自己算**（`app.routes` 排除 FastAPI 那 4 条自带文档路由 = 51）：
    手写清单一定会随功能漂移，而"漏一条路由"在运行时是看不出来的（本轮就把它改成 regen 内的硬校验：
    覆盖 ∪ 逐条写明原因的未覆盖 = 全部，漏一条直接报错点名）。
<a id="22"></a>
22. **"Go 零值 ≠ Python 默认值"第三次出现**（services 的 `retries`、models 的默认容器、现在是 registry
    的 `form="compose"`）：数据类的默认值必须**逐字段抄**，Go 的零值（`""`/`0`/`nil`）默认都**不是**
    Python 的默认值。金标在这三处各抓了一次 —— 这类错误编译通过、类型正确、只有行为变了。
    另外"空容器默认"要显式给 `[]`（Go 的 nil 切片会序列化成 `null`，而 Python 的
    `field(default_factory=list)` 写出来是 `[]`）。
<a id="23"></a>
23. **`proc.RunText` 默认不 check**（与 Python 的 `subprocess.run` 一致）：外部脚本**非 0 退出不算错**，
    所以调用方必须自己看 `result.ReturnCode` 与 `result.Stderr`。数据文件域就被这个坑了一次
    （`readback.py` 其实是 ImportError 退出，但测试只看到"输出不是 JSON：EOF"）——
    金标测试已经改成"先看 returncode，不 0 就打印 stderr"。
<a id="24"></a>
24. **`glob` 不是字面匹配**（gc 金标钉住的）：`kill_pids` 用 `logs_dir.glob(f"bg-{prefix}-*.log")`
    判"这条登记是不是这个进程的" —— glob 把 `[`/`?`/`*` 当**模式**；而且 `glob("bg-*.log")`
    **不区分文件与目录**（同名目录也会被正则取到 pid）。Go 侧：目录**照抄**（`BGPIDsFromLogs`/
    `hasBGPrefixLog` 都故意 **不加** `IsDir()` 过滤），但前缀匹配改用 `regexp.QuoteMeta` 做**字面**
    匹配 —— 这是**记录在案的有意差异**（真 argv0 里不会有 glob 元字符，字面匹配严格更安全：
    不会因为一个 `[` 就匹到别人的日志而误杀）。
<a id="25"></a>
25. **`isinstance(p, int)` 收 bool、但不收 JSON 浮点**（gc 的 `read_bg_pids`）：`json.loads` 把
    `true`/`false` 解成 bool（`int(True) == 1`，所以**要收**），而把 `4321.0`/`4e2` 解成 float
    （`isinstance(4321.0, int)` 是假，所以**要丢**）。因此 Go 侧不能"看值是不是整数"，必须看**字面量**
    —— `pyjson.DecodeObject`（`UseNumber`）+ `pyjson.IntLiteral`，否则 `[4322, true, 4323.0]` 这一条
    就会漏掉 `1`、多出 `4323`（金标 `json_wrong_types` 专门钉它）。
<a id="26"></a>
26. **`json.dumps` ≠ `encoding/json`**（gc 的 `write_bg_pids`）：Python 默认分隔符是 `, ` / `: `
    且**不写尾换行**，Go 的 `json.Marshal` 给的是紧凑形式 —— 而 `bg_pids.json` 是**字节契约**
    （两侧互读对方的文件），所以按同一形状手写：`{"pids": [4321, 4322]}`。同类坑还有
    `str(x)` vs `%v`、`x or default`（空列表是假值 → `read_bg_pids(...) or _bg_pids_from_logs(...)`
    会走兜底）。
<a id="27"></a>
27. **`start_new_session=True` 就是"目录删不掉"的根源**（v0.56.42）：本地启停起的服务是**独立会话**
    的进程，妙手退出后它继续跑、并以项目目录为 cwd —— 而 Windows 不允许删除任何进程的当前目录。
    Go 侧的 `proc.Start` 因此在 POSIX 上给 `Setsid`、在原生 Windows 上**什么都不做**
    （Python 的 `start_new_session` 在 Windows 上同样被忽略），同时沿用 `CREATE_NO_WINDOW`
    （v0.39.0 的闪窗）。**"起服务"与"能删目录"是同一件事的两面**，别在别处再开一个后门。
<a id="28"></a>
28. **`Popen` 成功 ≠ 服务起来了**（v0.56.47）：`_spawn_background` 起完要等 `_SPAWN_PROBE_S`
    （**1.2s**，Go 侧 `SpawnProbeSeconds`，有单测钉住）确认**它还活着**；秒死（端口被占 /
    脚本不存在 / 缺依赖）时**不登记**（否则「停止」会去杀一个早没了的 pid），并把退出码与
    日志尾部带回去当失败原因。Go 侧落成两道判据：`Child.Poll()`（**顺手回收 POSIX 僵尸** ——
    只看 `kill(pid,0)` 会把僵尸当活人）＋ 平台存活原语。
<a id="29"></a>
29. **"起不来"的文案里带 Python 的异常类型名**：`f"启动失败：{type(exc).__name__}: {exc}"`
    是**界面文案**的一部分（真机截图里就是 `FileNotFoundError: …`）。Go 的错误类型名完全不同
    （`*fs.PathError`），所以用 `deployed.StartFailure{Kind, Msg}` 显式承载这两个字段：
    注入侧给什么就原样渲染，生产侧把 `fs.ErrNotExist`/`exec.ErrNotFound` 映射成 `FileNotFoundError`
    （**具体详情是有意差异**，登记在 §10.4 本条）。
<a id="30"></a>
30. **compose 命令不能硬编码子命令形式**（v0.56.41 的守卫抓到的真问题）：本机**没有 compose 插件**
    （`docker compose version` 报 unknown command），只有独立的 `docker-compose` —— 硬编码会让
    start/stop/logs 全部失败。所以"用哪个 compose"是**探测结果**：候选顺序
    `docker compose` → `docker-compose` → `podman compose` → `nerdctl compose`，每个先试
    `version --short` 再试 `version`（`nerdctl` 没有 `compose version` 子命令，只试 `--help`），
    都没探到 → 回落 `DEFAULT_COMPOSE`（= `docker compose`）；**探测自己出错**（不是探不到）才退回
    `["docker-compose"]`（宁可试一把）。四条路径在金标 `compose_cases` 里各有用例，候选顺序由单测钉住。
<a id="31"></a>
31. **长驻服务的日志有两条来源**（v0.56.43）：`procs.json` 的 `log_path`（**优先**，真实路径）与
    `sessions/<id>/logs/bg-*-<pid>-*.log`（兜底 glob），再叠加部署会话的 `*-run.err|out`。
    `_tail_file` 按**行**取尾部、空行丢掉、按**字符**截断。金标把"三段拼起来的整段文本 +
    文件清单"逐字钉住（`logs_local_background_and_session`）—— 只比"有没有输出"就等于没冻结。
<a id="32"></a>
32. **金标的注入数据也要过占位符替换**（本轮金标自己的坑）：`cases.json` 里的 `<HOME>` 原先只替换
    `deployed`/`procs`/`facts`/`args`，`inject` 里会出现在输出中的字符串（文件管理器返回的
    `已用系统文件管理器打开：<HOME>/test`）**漏了** → 金标把 `<HOME>` 当成了真的字面量。
    教训：**凡是从 case 读进来、又会出现在输出里的字符串，都必须与输出走同一套"替换 → 掩码"**，
    否则金标会"绿着骗人"。
<a id="33"></a>
33. **金标冻不住"装配"**（真机验收的根本理由）：这一层所有平台原语都是**注入**的，于是
    "生产装配点忘了把一个原语接上"金标**一点都看不见** —— `deployed.System()` 少写一行
    `ProcDeps: procs.System()`，零值 `procs.Deps{}` 就让 `Verdict` 把**每个**登记进程判成
    `gone`（"0 个已停止 / N 个本就已退出"、`TrackedProcesses` 空表 →「端口归属」全 unknown），
    而全部单测与金标照样全绿。**结论**：每个"生产装配点"都要有一条**显式的非 nil 断言**
    （`internal/procs/system_test.go` / `internal/deployed/system_test.go`），再加一次真机跑。
<a id="34"></a>
34. **WSL 里 `IsWindows` 是 true，但 pid 是 Linux 的**（实测确认，两侧一致）：`winhost.IsWindows`
    = `NativeWindows || InteropOnly`，而 WSL 的 `interop_only` 通常为真 → `procs`/`deployed` 的进程
    原语会走 Windows 分支（`tasklist`/CIM），**看不到 Linux 子进程**。参考实现完全一样
    （Python：`is_windows()=True`、`pid_alive(自己的子进程)=False`、`process_command=''`）。
    所以：**本地启停的"状态/停止"判据必须在原生 Windows 上验收**；在 WSL 里跑只会看到
    "全都不是我们的进程"。例外是 `deployed._pid_alive`（`os.name == "nt"`）—— WSL 里走 POSIX 分支，
    这正是"WSL 上能起服务、但状态/停止不对"的原因。
<a id="35"></a>
35. **PowerShell 的默认格式化会把 DateTime 本地化**（真机验收发现的**两侧同源**缺口，
    **v0.56.54 已修**）：`(Get-CimInstance …).CreationDate` 在中文 Windows 上输出
    `2026年9月19日 10:36:09`（不是文档里记的 `2026/9/15 22:11:19`），于是 `procs.Verdict` 的
    **第一把锁永不触发**。修法是**让命令自己保证文化无关**（`…ToUnixTimeSeconds()` 直接回 epoch 秒），
    而不是去认更多本地化格式；解析器另加"纯整数且在 `1e9..4e9` → epoch"的形式 0（**带范围守卫**，
    14 位 DMTF 串不会被误当 epoch），旧形式全部保留作兜底 —— 命令文本成了**两份实现共用的常量**
    （`winhost._CIM_CREATED_PS` / `winhost.CimCreatedPS`，金标 `commands` 组钉住）。
    教训：**凡是"要程序解析的时间"，命令形态就得自己保证文化无关**（`.ToUnixTimeSeconds()` /
    `.ToFileTimeUtc()` / `.ToString('o')` / `ConvertTo-Json`），别依赖 PowerShell 给谁看的格式；
    另外这条也说明**真样本会随机器/区域设置漂移**，解析器要按"认不出就降级"写（现在就是这样）。
    真机验收脚本：Go 侧 `_scratch/accept_deployed_local.ps1`（那条 `WARN` 变 `OK`）、
    Python 侧 `_scratch/accept_winhost_created.ps1`（起真 Windows 进程 → 把 pid 交给 WSL 里的真
    Python 代码 → 与 .NET 自己算的 epoch 比对）。
<a id="sec2"></a>
<a id="36"></a>
36. **"本机 temp 里现存什么"也会被钉进金标**（v0.56.54 收尾时撞上的第四种"机器状态漂移"）：
    `/api/v1/storage` 的「临时残留」那一组直接列 `/tmp` 里现存的 `deployfix-*`/`_MEI*` ——
    于是金标里出现了 `deployfix-deb-ccj42as5` 这种**随机 mkdtemp 名**，下一次跑就变成
    `deployfix-deb-gae5l954`，守卫随机变红（而且 `junk_count` 与那句带计数的 note 同样在漂）。
    修法与 §11.2 的规矩一致：**在输入侧冻结**（`storage._junk_dirs` 换成两个尺寸确定的假残留），
    而不是把它掩掉 —— 冻结之后"残留清单 → 尺寸 → 话术"的派生仍然是真实现在跑。
    **判据**：http 域连跑两次 regen **逐字节相同**（`HTTP_REPRO_OK`）。

<a id="37"></a>
37. **生成的助手脚本是"逐字节契约"**（keychain 的 askpass 金标钉住的）：参考实现把秘密文件路径
    直接插值进 `_SHELL_HELPER`（`secret=$(cat {secret_file})`），Go 侧第一版"顺手"用
    `shlex.quote` 包了单引号 —— 语义更安全，但**生成物不再相同**（金标比对的是脚本全文）。
    改法是**让 Go 对齐参考实现**（去掉引号），并把理由写进代码注释：这类"顺手加固"属于
    **要单独论证的行为改动**，不是迁移的免费附赠 —— 迁移期的默认答案是"一字不差"。
    教训：**凡是"跑得出一个文件"的层（脚本/配置/登记表），文件内容就是契约的一部分**，
    不只在比对返回值时才叫契约。
<a id="38"></a>
38. **Windows-only 的文件在 Linux 上永远不编译 → 每轮必须 `GOOS=windows go vet/build`**
    （本轮现形）：`creds_windows.go` 里写了 `winCreds{}.Available()` —— 复合字面量上直接取方法
    是**语法错误**（要写 `(winCreds{}).Available()`）。因为构建标签，Linux 上 `go test ./...`
    全绿，而 `GOOS=windows go build` 立刻报 syntax error。同一轮还带出 `go vet` 在 Windows
    目标上的两条 `possible misuse of unsafe.Pointer`（`uintptr` → `unsafe.Pointer` 的转换）
    —— 修法是**改成有类型的指针变量**（`var cred *winCredential` 交给 `CredReadW`、
    `var value unsafe.Pointer` 接 `VerQueryValueW`），转换消失、vet 归零。
    **纪律**：纯 Go 轮里 "`gofmt -l` 空 + `GOOS=windows go vet ./...` 0 + `GOOS=windows go build`
    通过" 三件套与金标同等重要 —— 它们各抓一类 Linux 上根本看不见的错误。
<a id="39"></a>
39. **同一条 Python 文本语义被四处手写 → 抽 `internal/pytext`**（P1 第八包顺手做的收口）：
    `str.splitlines()` 的边界不止 `\n`（还有 `\v \f \x1c \x1d \x1e \x85 \u2028 \u2029`，且 `\r\n`
    算一个、空串给**空切片**）、`repr(str)` 的**引号选择**（没有 `'` 用单引号；有 `'` 没有 `"`
    用双引号）、`shlex.quote` 的 `\w` 是 **ASCII** 语义（中文/emoji 都算"不安全"）。
    这三条原来在 `internal/deployed` / `internal/secrets` / `internal/shellenv` 各有一份，
    现在只有 `internal/pytext` 一份（`shellenv.pyRepr` 变成一行转发）。§10.4 第 14 条欠的账还了一半；
    剩下的"按字符截断"也一并放进 `pytext.TruncateRunes`。
<a id="40"></a>
40. **第五种"机器状态漂移"：PATH 上有没有某个工具链**（本轮实测，两处一起修）：
    ① `/api/v1/diagnostics` 的 `toolchains.json` 走**真** `toolchain.list_installed()`，而它的
    `host` 列是"本机 PATH 上的版本" → 只要跑守卫的那个 shell 把 `go` 放进 PATH（`source
    _scratch/goenv.sh`），Go 那一行的 `host` 就从 `""` 变成 `1.22.12`，守卫立刻变红而**代码一行没动**。
    修法照旧**在输入侧冻结**（http 域 regen 里把 `toolchain.host_tool` 固定成"没探到"，
    行的 key/title/version/顺序与派生逻辑仍是真实现）。
    ② 同一次还撞上"掩码顺序"：`.../bin/python` 是 `.../bin/python3` 的**前缀**，而候选集是 `set`
    （顺序随机）→ 有时掩出 `<PYTHON>3`。修法：**按长度倒序**替换；同时把同一个 venv 里
    `python`/`python3`/`python3.x` **三个名字**都掩掉（`uv run python` 给 `python3`、pytest 给
    `python` —— 金标不该绑死在"用哪种方式跑守卫"上）。
    教训：**"本机此刻的状态"还包括"跑命令的环境变量与 PATH"**，不只是文件系统。
<a id="41"></a>
41. **`splitlines()[-1:]` 是切片，不是取元素**（`remote._explain_ssh_failure` 的兜底分支）：
    参考实现写的是 `f"SSH 失败（退出码 {code}）：{(output or '').strip().splitlines()[-1:] or ''}"`
    —— 末尾那个 `[-1:]` 让**Python 列表的 repr** 进了用户可见文案：`['last line here']`，
    行里带单引号时还会换成双引号（`["it's broken"]`）。`pytext.Repr` 就是为它写的。
    同一条还冻住一个**死代码**：`"permissions are too open"` 这个分支**永远匹配不上** ——
    真实文案是 `Permissions 0644 for 'id_rsa' are too open.`，中间夹着路径，子串对不上，
    于是它落到兜底分支（金标用例 `private_key_refused_without_identity` 就是钉这个的）。
    迁移期不许"顺手修好"：这类行为要单独论证（改它就是改文案契约）。
<a id="42"></a>
42. **写盘的"字节形状"包括键序**（connections 的 `remotes.json`）：Python 的 `json.dumps` 保
    **插入序**（`{"schema", "updated_at", "remotes"}`，每条登记再按数据类声明序），而 Go 的
    `encoding/json`/map 序列化会**排序**——第一版写出来的文件键序完全不同（金标一眼看出）。
    修法与 `internal/registry` 一致：**用保序的 `pyjson.Object`** 逐字段拼（`Entry.OrderedDict()` /
    `Credential.OrderedDict()` / `ProbeResult.OrderedDict()`），别用 `map[string]any` 走序列化。
    同一个坑还在 `last_probe` 上出现（嵌套对象），所以那一列也从 `map` 改成了保序对象。
    附带一条 Python 语义：`d.get(k, default)` 的默认值**只对"缺键"生效** —— `{"enabled": null}`
    在参考实现里是 `bool(None)` = **False**，不是 True（金标用例 `enabled_null_is_false` 钉住）。
<a id="43"></a>
43. **"看似成功、其实什么都没做"的兜底 = 最危险的装配缺口**（本轮真机验收抓到的）：
    `Deps.EnsurePrivateKey` 是注入点，`System()` 里**忘了接** `internal/secrets` 的实现 →
    兜底桩返回 `{"ok": true, "changed": false}`，于是"连之前先收紧私钥权限"这条链**静默失效**：
    金标全绿（那条路是注入的）、单元测试全绿（没人问过装配），而真机上私钥一直是 0644 →
    ssh 一直拒用私钥。**这正是 §10.4 第 33 条的第二次现形**：真机验收程序里那条
    "4.3 独立复核权限已收紧"当场变红，补上 `EnsurePrivateKey: systemEnsurePrivateKey` 后转绿；
    顺手在 `internal/connections/internal_test.go` 里加了"每个生产装配点非 nil"的守卫。
    教训：**兜底桩要么诚实地失败，要么根本不存在** —— "返回成功但什么都没做"的桩等于把缺口藏起来。
    **同族第 3 次现形（P3 第八块，形态不同）**：`web.Handler()` 里 `/` 有**两条**路
    （`Options.IndexHTML != ""` 时走**盘上文件**那条 = `internal/httpapi` 的 `GET /{$}`，
    否则走 `internal/webstatic` 的 `go:embed` 副本）。这里错的不是"漏接一个"（那是本条的第 1 次），
    而是**两个都接上了、判定次序写反** ⇒ 两条路都"看起来能跑"，其中一条
    （"界面改了即生效"那条开发路径 + `http` 域金标里的 `index_html` 用例）**静默失效**。
    判据同样只能是"逐条点名 + 真机逐端点核载荷"——**金标冻不住装配的形状**。
    （详见 `go-architecture.md` §13.12 ④ 与 `_scratch/round_p3_8/docs_section.md` ⑥.4。）
<a id="44"></a>
44. **`check_health` 兜底文案里的异常类名 + `dedupe_events` 的混合类型**（两条边界）：
    ① `detail = f"{type(exc).__name__}: {exc}"` 是用户可见文案的一部分，而 Python 与 Go 的异常
    体系不同（`RuntimeError` vs `*errors.errorString`）→ 按 §10.2 的规矩**只掩类名前缀**
    （`(^|[：:])[A-Za-z_*][A-Za-z0-9_.*]*: ` → `<ERR>: `，两侧同一条正则），消息本身照比；
    ② `dedupe_events` 的排序键是 `item.get("seq") or 0`，**混合类型**（int 与 str）在参考实现里
    会直接抛 `TypeError`（不是"排序怪怪的"，是崩）—— Go 侧给一个确定顺序（按数值键稳定排序），
    这是**记录在案的有意差异**（真补发流里 `seq` 永远是整数）。
<a id="45"></a>
45. **"双向管道"是子进程入口的第二形态**（P1 第十包）：`internal/proc.Start` 只能把 stdout
    重定向到一个 `io.Writer`，而协议通道要**来回**说话（写一帧请求、读一帧响应）。
    新增 `proc.Open`（+`Pipe`）之前，`exec_guard_test.go` 那条"子进程唯一入口"的纪律意味着
    **不能在 `internal/remote` 里自己 `exec.Command`** —— 所以这一层的能力必须长在 `proc` 里。
    文本语义照 Python 的 `_spawn_ssh`：**UTF-8 + `errors="replace"`、stderr 一律丢弃**
    （否则 ssh 的警告会混进协议帧）。注意 Go 的 `strings.ToValidUTF8` 把**一整段**非法字节
    只换一个 U+FFFD，与 Python"每个非法字节一个"不同 → 复用了本包已有的 `replaceInvalidUTF8`。
<a id="46"></a>
46. **握手里的版本号必须注入**（http/cli 域吃过的亏又来一次）：`hello` 的参数里带
    `deployfix-client/<版本>`，钉真版本号会让金标跟着每次 bump 一起红 → 金标里把
    `remote._client_version` 注入成固定值，Go 侧同样注入（`remote.ClientVersion`）。
    教训：**凡是"把自身版本写进契约"的地方，都要能在金标里注入**。
<a id="47"></a>
47. **regen 动过的模块级全局必须还原**（§11.1 的规矩，本轮第二次踩）：
    `connections/regen.py` 把 `connections.local_capabilities` 换成假函数却没还原 ——
    守卫在**同一个 pytest 进程**里按字母序跑所有域，`http` 排在 `connections` 后面，
    于是 http 的 `/api/v1/connections/capabilities` 少了"本机"那一列、金标当场变红
    （而且红的是**上一个包**的域，第一眼很容易误判成"http 又漂了"）。
    判定口径写死：**任何 `patch`/注入都要成对出现 `finally` 还原**，`local_capabilities`
    这类"模块级函数替换"尤其容易漏（它是函数不是属性，看起来像"只在本次用"）。
<a id="48"></a>
48. **"读这台机器"的注入点漏一个，真机状态就进金标**（P1 第十一包，第二种漂移的现形）：
    `diag.Collect` 第一版直接调 `config.ConfigPathOf(environ)` 与 `config.AppDirOf(environ)` 拿
    配置文件/数据目录 —— 而 `injectedDeps()` 里那两个值明明算好了却**接不上**（`_ = configPath`
    挂在函数末尾当装饰）。后果：金标测试跑在开发机（沙盒）上时，`config.redacted.toml` 里装的
    是**这台机器真实的 `~/.deployfix/config.toml`**（默认模板），Go 与参考实现各读各的 →
    逐字节比对红。修法：补两个注入点 `Deps.AppDir` / `Deps.ConfigPath`（与 Python 侧 patch
    `CFG.APP_DIR` / `CFG.CONFIG_FILE` 一一对应）。教训：**`_ = 变量` 是"注了但没接线"的味道** ——
    凡是被 patch/patch 目标的输入，都得有一条断言"这个值真的被用到了"。
<a id="49"></a>
49. **JSON 文件的"文本"也是契约 → 必须走保序对象**（同一个包，第四种漂移的亲戚）：
    诊断包里 `console.json` / `sessions.json` / `selfcheck.json` / `meta.json` / `manifest.json`
    都是 `json.dumps(..., indent=2)` 的**字节**：Python 保**插入序**，Go 的 `map[string]any`
    被 `pyjson.Indent` 按键排序 → 逐字节比对当场红（第一处是 `console.json` 的
    `engine_process`：`platform/frozen/has_console/window_visible` 被排成 `frozen/has_console/
    platform/window_visible`）。修法：① `Bundle.Meta` 的类型从 `map[string]any` 改成
    `*pyjson.Object`；② `Deps` 里所有"最终变成一个 JSON 文件"的钩子（`BuildCaps` /
    `ConsoleState` / `EngineInfo` / `ListToolchains` / `ListSessions` / `RunSelfcheck`）返回
    `any`，让调用方能交保序对象；③ `AddJSON` 本来就认 `*Object`。**map 一律不许流到"要比字节"
    的输出上**（与 §10.4 第 42 条同一个坑，只是这次是"包里的 JSON"而不是"落盘的登记表"）。
<a id="50"></a>
50. **金标掩码要钻进保序对象**（同一个包，第一眼像"金标漂了"）：
    `maskConn` 只处理 `string` / `map[string]any` / `[]any`，`*pyjson.Object` 从 `case` 里漏掉、
    原样穿过 —— 于是 `<TMP>` 没被替换，**临时目录的真名**进了比对文本，看起来像"金标漂了"。
    掩码遍历必须覆盖容器类型：`*pyjson.Object` 也要递归重建（保序）。教训：**掩码的"词汇表"
    是对外承诺，掩码的"遍历"是它能不能兑现承诺的前提** —— 新引入一种容器类型时，掩码与
    比较器都要跟着看一眼。
<a id="51"></a>
51. **`_tail_bytes` 的 200 字节 head 会把尾部吃掉 —— 照抄，不许"顺手修好"**：
    参考实现是 `head = fh.read(200)` 之后 `body = fh.read()`：文件指针已被 head 推走，所以
    `body` 是**这 200 字节之后**的剩余部分 —— 当 `limit <= 200` 时整个尾部窗口被 head 读走，
    包里只剩"（截断点附近：<80 字>…）"那一行预览（Go 侧第一版把 body 写成整个窗口 → 金标
    `diag/tail_bytes` 的 `truncated` 用例当场红）。这是参考实现的**真实行为**，金标
    `collect/sessions_limit_and_tail` 钉住的正是它。真机验收里专门留了一条
    **"5.4 `limit<=200` 时 body 为空（别顺手修）"** —— 改它就是同时改契约与金标。
<a id="52"></a>
52. **`suppress(OSError)` 里只做字符串拼接时，那一句是"无条件"的**：
    `storage.footprint` 的 data 行 note 是 `with contextlib.suppress(OSError): rows[0]["note"] += …`
    —— 块里**没有**文件系统操作，所以"数据目录不存在"时那句"；当前约 X（sessions 占大头时…）"
    照样会加上。Go 侧第一版把它挂在"目录存在"分支里 → 金标 `footprint/default_source` 红。
    教训：读参考实现时**别把 `with suppress(...)` 当成"这段可能不执行"** —— 要看块里到底
    会不会抛，不会抛就是无条件。
<a id="53"></a>
53. **文件系统枚举顺序不是契约，冻结要显式排序**：
    `storage._junk_dirs` 用 `os.listdir`（顺序在同一台机器上稳定、跨机器/跨平台不一定），
    `footprint` 的 children 又用 `sorted(key=lambda p: -size if is_dir else 0)`（**稳定**排序，
    非目录恒按 0 参与）。regen 里显式 `sorted(...)` 之后再比对，Go 侧 `JunkDirs` 本来就
    `sort.Strings` —— 这类"顺序敏感"的东西不写清楚，下一次换台机器就会红。
<a id="54"></a>
54. **诊断包对"日志正文里的裸 token"没有防线**（真机验收抓到的**产品缺口**，不是迁移差异）：
    参考实现的 `scrub()` 只按**值形态**（`sk-`/`ghp_`/`github_pat_…`）与**键名式**
    （`api_key = "…"` / 敏感键递归脱敏）两道防线脱敏；`engine.json` 里的 token 是被**显式**
    `payload.pop("token")` 丢掉的（说明"token 不进包"是设计意图），但**日志正文**里打印出来的
    裸 token 会原样进包、进 zip。Go 侧照抄（金标即契约）；真机验收 `acceptance/diag` 把这段
    造出来并**如实报 `WARN`**（2.2 / 3.4a）+ 登记待办 → 上游加固提案：`scrub()` 再补一条
    "**已知 token 值精确匹配**"（引擎侧 `read_token()` 拿到的值），别只靠形态正则。
<a id="55"></a>
55. **真机验收程序不许做"会打断宿主"的动作**（P1 第十二包，本轮最贵的一条）：
    这台机器的 WSL 是 **mirrored 网络模式**（`/etc/resolv.conf` 的 nameserver 就是 Windows 宿主
    `10.255.255.254`）。`acceptance/netenv` 第一版按"验收就该真跑"的直觉做了三件事 —— 真 TCP
    探测本地代理端口、真 `git clone https://127.0.0.1:1/…`、真 `docker info`（WSL interop →
    Windows 的 `docker.exe`）—— 结果 **DSH Desktop（本次会话的宿主应用）当场断网，只能重启电脑
    才恢复**，连踩两次（日志恰好停在"真 https 回落"那一步）。这与 docs 里早写着的"真自检会
    **尝试拉起 Docker Desktop**（本机副作用）"是同一类事，只是这次代价由宿主承担。
    **规矩（写进 PLAYBOOK §2.3）**：验收程序**默认只做"读"**（读文件/注册表/环境变量、PATH 查找、
    真文件与真子进程的**本地**操作），任何"会产生外部副作用"的动作 —— 出网请求、TCP 探测、
    拉起 GUI/守护进程 —— 一律挂在**显式闸门**后面（`DEPLOYFIX_ACCEPT_ALLOW_NET=1` /
    `DEPLOYFIX_ACCEPT_ALLOW_DOCKER=1`），并在输出里用 `WARN`/`SKIP` 逐条说明"为什么这次没做"。

    **⚠ 环境时态注（2026-09-22 追加，不改上面这段历史结论）**：本条里"这台机器的 WSL 是 mirrored
    网络模式"是**当时的事实**（也是那三次断网的具体机制：WSL 与 Windows **共用网络栈**）。
    **用户已于 2026-09-22 自己把 WSL 切到 `nat`**（`wslinfo --networking-mode` = `nat`；宿主在
    `vEthernet` 网关那一侧）—— 见 `handoff/DECISIONS.md` **D51**。⇒ ① "真 TCP 探测会把宿主拖下水"
    这条机制**弱了**，但**规矩不变**：闸门默认仍关（那是**政策**，D49/D50），因为
    `docker info` 经 interop 拉起 Docker Desktop 这条风险**与网络模式无关**；
    ② 顺带暴露了产品侧一个**与模式相关的**缺口（已登记、留给专门一轮）：
    `internal/netproxy::HostCandidates` 把 `resolv.conf` 的 nameserver 当宿主候选，
    这在 mirrored 下成立、在 **NAT + DNS 隧道**下那个地址**只答 DNS**。
     > **同族续记（第十二批 · V 轨，2026-09-22）—— 登记过的缺口销账时，把"来源可观测"一起做**：
     > 上面那句"已登记、留给专门一轮"在本批**落地**了：`HostCandidates` 补上"**默认路由的网关**"这条来源
     > （`internal/netproxy/netproxy.go:81-92`，读 `/proc/net/route`），并且把"这个地址是从哪来的"
     > **做成数据而不是注释**（`HostCandidateSource`，`:202-242`：三个来源名字只定义一次，金标 / 验收 /
     > 报告都引用它；判据 `acceptance/64` ①）。为什么必须连它一起做：候选表在 **NAT + DNS 隧道**下
     > **少过一个真地址**，而人看着一串 IP **分不出"只答 DNS 的隧道端点"** —— 缺口销了、可读性没销，
     > 下一个人还会踩。⇒ 可复用形状：**"登记一个缺口"时就要写下它的判据长什么样**（这里是
     > `地址 ← 来源` 的逐条点名），否则销账那一轮只会把症状抹平、不会把它变成可读的事实。
     > **同族续记（第十二批 · S2 轨，2026-09-22）—— "验收程序的自我约束"再加一维：**成本（时长）****：
     > S2 轨的会话本体（Agent 循环）**没有**在 `acceptance/61` 里真跑，理由不是"做不到"而是**不值**：
     > 要跑到它就得开 `DEPLOYFIX_AGENT_ALLOW_WRITE`，而 LLM 出网闸门关着时 `internal/agent` 会
     > **指数退避重试 4 次（10/20/40/80s = 150s）**才升级人工（`agent.go:320-332`）⇒ 验收会从 10s
     > 变成 **160s+**。处置：那一段的判据放到**更便宜的判据面**（T 轨 `acceptance/62` 的本地会话装配 +
     > `internal/cli` 的接线单测），并在程序里以 **WARN 明写**"这一段没真跑"（`S2/docs_section.md` §6.2）。
     > ⇒ 与第 **227 / 230** 条同一族（验收程序的自我约束），本条的落点是：**"更真"不是唯一的一维** ——
     > 一条判据的**时长**也是设计约束；该拆走的拆走、该 WARN 的 WARN，
     > **不许为了"看起来更真"把验收拖成十分钟**（那会让没人愿意跑它 ⇒ 第 **221** 条）。
<a id="56"></a>
56. **错误类型名会参与业务判断**（同一个包，第一版就踩）：
    `netproxy` 把"起子进程失败"折成文案时用了 Go 的 `%T` —— 测试替身叫 `*netproxy_test.plainError`，
    里面那个 **`proxy`** 命中了 `_looks_network_error` 的网络词表，于是"git 起不来"被当成
    "网络不通"去满世界找代理（金标 `clone/runner_oserror` 当场点名）。修法：类型名固定成
    **不含网络词的短名**（`OSError` / `Error`），并记牢：**任何会被业务正则/词表扫的文本，
    都不许混进"类型名"这种实现细节**（§10.2 的另一面）。
     > **同族续记（第十二批 · S2 轨，2026-09-22）—— 反面：**类型这一维在跨层传输时被丢掉**，
     > 两条文案就分不开了**：参考实现把 `LLMError` 与其它异常分成两条文案
     > （`LLM 网关错误: {exc}` / `内部错误（会话 {id} 已记录）: {type}: {exc}`），而 Go 侧
     > `internal/llm.Error` 只带 `Message`（口径是 `<EXC>: <消息>`）、`web` 的 `errorResult` 只留
     > `{state, summary}` ⇒ 本层只能打「内部错误…」那一条（`S2/docs_section.md` §3.5，
     > `BLOCKED` 那一档因为语义确定所以分开了）。⇒ 与正文连成一句：**类型名是契约** ——
     > 既不许它**混进**会被词表扫的文本（正文那半），也不许它**在跨层时丢掉**（这半）；
     > 要分档就得把类型**显式带过去**（`llm.Error.PyTypeName()`，或让 `errorResult` 多一个 `kind`），
     > 否则下游只能把两档合成一档，而那**不是等价迁移**（第 **74** 条"两边都缺同一个东西时，缺法要显式"同族）。
<a id="57"></a>
57. **直连超时**不会**触发代理回落**（冻住的真实行为，别顺手修）：
    Python 的超时分支产出的是中文 `超时（90s）`，它**不含任何英文网络词** → `_looks_network_error`
    判成"不是网络问题" → 直接返回、**一个代理都不试**（金标 `clone/direct_timeout_is_not_network_error`
    钉住）。迁 Go 时很容易"顺手修好"（把超时也算网络问题），那会同时改掉契约与金标。
<a id="58"></a>
58. **状态判定里有一条"掉出分支"的真实路径**（container_env）：
    `daemon_ok=true` 但 `ostype` 既不是 `linux` 也不是 `windows` 时，参考实现会**掉出**
    `if docker_cli:` 那个块，继续走"没有 docker 命令"的分支 → 在 Windows 上报 **`wsl_missing`**
    （金标 `decide_state/win_daemon_ok_unknown_ostype` 钉住）。这种"看着像 bug 的既有语义"照抄。
<a id="59"></a>
59. **平台原语与纯解析分离**（本轮两次照做）+ **WSL interop 下 `which docker` 命中 Windows 二进制**：
    `system_proxy` 的**解析**（`host:port` 单写法 / `a=h:p;…` 分写法）是纯字符串逻辑，进金标；
    读注册表是平台原语，收进 `Deps.SystemProxyValues` + `sysproxy_windows.go`（`advapi32` 的
    `RegOpenKeyExW`/`RegQueryValueExW`，**不引新依赖**），非 Windows 恒"读不到"。container_env 的
    卸载注册表同理（`UninstallNames(lister)` 里的"两个根 + 跳过错误"是纯逻辑，枚举是原语）。
    真机那一侧还有一条：**WSL 里 `which docker` 命中的是 `/mnt/c/Program Files/Docker/…/docker.exe`**
    （interop）——执行它就会拉起 Docker Desktop，所以它在验收里必须走闸门（第 55 条）。
<a id="60"></a>
60. **调用选项进契约** + **路径分隔符的比较口径**：
    `netproxy.clone` 的每一次尝试记的不只是 argv，还有 **env**（`GIT_TERMINAL_PROMPT=0`、
    `GIT_ASKPASS` 继承、`NO_PROXY`/`no_proxy`）与 `timeout`（直连 90 / 代理 900）—— 金标逐条钉住，
    Go 侧签名就必须显式带 `(argv, timeout, env)`，不许"内部拼个环境就算了"。
    另一条口径：金标在 Linux 上生成（`filepath.Join` 给 `/`），Go 在 Windows 上跑测试时给 ``
    → 比较前把 JSON 文本里的 `\` 归一成 `/`（**两边都归一**，只有真路径会受影响），
    这样同一条判据在两个平台都成立。
<a id="61"></a>
61. **GUI 原语也要"逻辑 / 平台调用"分离，而且生产装配点必须显式接上**（P1 出口轮）：
    `console_state` / `ensure_hidden_console` / `show_hidden_gui_window` 三条的**判决逻辑**
    （什么时候该动手、什么时候一根汗毛都不许动）是纯逻辑 → 进金标（假 `ctypes` + 注入的
    枚举/显示/睡/钟）；真 `EnumWindows`/`ShowWindow`/`AllocConsole` 是平台原语 → `console_windows.go`
    （`syscall.NewLazyDLL`，**不引新依赖**），非 Windows 一律"拿不到"。顺带把 `Deps.Gui` /
    `Deps.Environ` / `Deps.PID` 三个注入点**在 `System()` 里显式接上** —— 这是 §10.4 第 43 条
    （"忘了接注入点 → 兜底桩静默生效"）的预防式落法：真机验收里要直接读 `deps.Gui.EnumerateWindows()`，
    漏接就是 nil panic，逼着你当场写对。
<a id="62"></a>
62. **`pyjson.Decode` 出来的是保序对象，不是 map**（同一条的第三个面）：
    子进程写一份 JSON、父进程 `pyjson.Decode` 之后按 `map[string]any` 取值 —— **静默拿到空 map**
    （本轮 `p1exit` 的 4.4 与 `diag-accept` 的 6.1 各踩一次，都是"看起来像被测代码没干活"）。
    规矩：`Decode` 的返回值一律走"先判 `*pyjson.Object`"的取值助手（`objAsMap` / `toMap`），
    与第 49/50 条（写文件要保序、掩码要钻进保序对象）是同一条纪律的三面。
<a id="63"></a>
63. **验收程序要认"这一组在当前平台没意义"，而不是报 FAIL**（WSL interop）：
    `p1exit` 第一版在 WSL 里跑「进程四件套」时全红 —— 因为**本进程的 pid 是 Linux 的，而原语问的是
    Windows**（第 34 条那条老教训在验收程序里的样子：`tasklist` 查 Linux pid 必然查不到）。
    正确做法是按 `winhost.InteropOnly(deps)` 分支：**如实记一条 WARN 并说明"这一组只能在原生平台验"**，
    真正的判据留给 Windows 原生那一趟（那一趟逐条 PASS）。教训：**验收程序自己也要"不猜"** ——
    它报的 FAIL 必须是"被测代码有问题"，而不是"我在错误的平台上问了错误的问题"。
<a id="64"></a>
64. **`bool(x)` 的真值判定漏了 `json.Number`**（P2 第八块，宿主 / 工具链那批抓到的）：
    金标里的数字一律走 `json.Number`（保精度），而 `capabilities.truthy` 的 switch 起初**没有这一支**
    → 落到 `default: return true`，于是 `{"kind": 0}` 里的 `0` 被当成"有个值"：
    参考实现 `str(value.get("kind") or "none")` 给 `"none"`，Go 侧却给 `"0"`
    （金标 `row_dict_kind_zero_is_none` / `row_dict_detail_zero_is_blank` 同时点名）。
    修法：`truthy` 显式处理 `json.Number`（`Int64` 判 `== 0`，回落 `Float64`）。
    教训：**"占位符式的 `default: return true`"等于默认"为真"** —— 每引入一种新的标量/容器类型
    （`*pyjson.Object`、`json.Number`、普通 map）都要回来把真值判定过一遍
    （与第 11 条同一个坑，这次是"新类型进来了、判定没跟上"）。
<a id="65"></a>
65. **`PurePosixPath` 的"词法归一"不是 `filepath.Clean`，也不是恒等**（P2 第九块，`_kb_path`）：
    参考实现 `_kb_path` 返回的是 `Path(os.path.expanduser(raw))`，而这串文本会**直接进能力表**，
    还被拿去拼 `chroma` / `kb.db` —— 于是"路径长什么样"是用户可见的契约。`PurePosixPath` 的
    归一既不是恒等也不是 Clean：
    `"" → "."`、`a//b → a/b`、`./x → x`、`/srv/./kb//x → /srv/kb/x`、`/srv/kb/ → /srv/kb`、
    **`a/../b → a/../b`（`..` 原样保留 —— `filepath.Clean` 会吃掉它）**、
    `//x → //x`（恰好两个前导斜杠算 drive）、`///x → /x`、`C:\kb\data` 反斜杠**不是**分隔符。
    修法：`internal/pytext.PosixPathNormalize` / `PosixPathJoin`（后者复刻
    `PurePosixPath(base) / name`，包括 `Path(".") / "chroma" == "chroma"`），
    并把这张表作为金标用例冻住（`kb_path_*` 9 例 + `kb_cases_path_normalized_before_join`）。
    教训与第 37/41/51 条同源：**"顺手换成 Go 里等价的那个函数"是改行为**，先照抄。
<a id="66"></a>
66. **注入面要连"真网络 / 真导入 / sqlite"一起换掉；`finally` 里的 close 也是契约**（P2 第九块）：
    这一批的 `_probe_ollama` 是**真网络调用**（`httpx.get("http://localhost:11434/v1/models")`）、
    `_vector_deps_available` 的 `find_spec` 会**去找可选依赖**、`_kb_cases` 会**打开一个真 sqlite
    文件** —— 三件事一件都不能让金标碰上：跑金标那台机器上有没有 Ollama / chromadb、`~` 展开成
    哪个家目录，都会直接改变契约（第 36/40/48 条那种"机器状态漂移"的同一族）。落地方式：
    `ProbeOllama` / `SpecFinder` / `KBDB`+`KBCounter` / `ExpandUser` / `KBFS` 五个注入点，
    regen 侧换成假件并把**每次调用**（`probe_ollama` / `find_spec` / `sqlite:connect|execute|close`
    / `expanduser` / `file` / `dir`）按顺序记进 `calls`。
    附带一条**照抄 `finally`** 的细节：`_kb_cases` 的
    `try: row = execute(...) except sqlite3.Error: return 0 finally: conn.close()`
    在**两条分支上都会关连接**，而 `connect` 失败时（连接根本没建起来）一次 close 都不该有 ——
    Go 第一版直觉写法（`if err != nil { return 0 }`）会漏掉前者。金标
    `kb_cases_execute_error_still_closes` 与 `kb_cases_connect_error_is_zero` 把两个方向都钉住了。
    还有一条流程上的：这一批动了**五个模块级全局**（`pathlib.Path.is_file`/`is_dir`、
    `os.path.expanduser`、`sqlite3`、`importlib.util.find_spec`、`_probe_ollama`），而
    `capabilities` 在字母序里排在 `cli`/`config`/`connections` 之前 —— 漏一个 `finally` 还原，
    红的是**后面好几个域**（第 47 条的第三次现形，regen 的注入一律成对写）。
<a id="67"></a>
67. **`environ = os.environ` 也是"读机器"**（P2 第十块，`build_capabilities`）：`environ` 在这
    个函数里**不是入参**，是模块里直接读的 `os.environ` —— 于是 `SHELL`（→ `host.shell`）、
    `DEPLOYFIX_API_KEY`（→ `llm.key_env` 与占位符回落）、`WSL_DISTRO_NAME`、`DOCKER_HOST`
    全都会把**跑金标那台机器**的状态冻进契约。金标第一版就点名了：参考侧 `shell: "bash"`
    （沙盒的 `SHELL`）而 Go 侧 `shell: ""`（Go 的 environ 是注入的）。修法：regen 把
    `C.os.environ` 整份换掉（成对还原），并加一份"恶意环境"下的 `regen --check` 当证据
    （`_scratch/probe_caps_env_independence.sh`：`SHELL`/`DEPLOYFIX_API_KEY`/`WSL_DISTRO_NAME`/
    `DOCKER_HOST` 全换掉，金标仍一致）。教训：**"注入面"要从"函数真正读了什么"倒推**，
    不能只看形参表 —— 与第 48 条（`_ = 变量` 是"注了但没接线"的味道）互为反面：这次是
    "接线了但没注"。
<a id="68"></a>
68. **假文件系统不能把"仓库里的数据文件"一起吃掉**（同批，第二处）：`host_injected` 把
    `pathlib.Path.read_text` 换成假件之后，`load_backends()` 读 `container_backends.toml`
    **也走了假件** → 返回空表 → 整张 caps 表的容器段全塌（`backend: none`、
    `forms.compose: false`，`probe_default` 明明给的是 rc 0），而且 `calls` 里冻进了
    **沙盒的绝对路径**（换台机器就红）。修法：`fake_read_text` 对 `BACKENDS_FILE` **例外放行**
    （它是仓库里的数据文件、Go 侧读的是 embed 副本，**不是"这台机器"的状态**），且不进 `calls`。
    教训：**注入粒度按"输入的性质"分** —— "这台机器此刻的状态"要假，"仓库里的常量数据"不能假。
<a id="69"></a>
69. **值类型装箱进 `any` 之后不等于 nil**（同批，装配守卫单测第一版就红了）：
    `BuildDeps.require()` 第一版把六个 `Platform` 函数与四个 `KB` 注入点装进
    `[]struct{name string; value any}` 再判 `value == nil` —— **值为 nil 的函数装箱成接口后
    类型非空**，判空永远为假 → 整张"缺什么"清单静默失效（缺 `Platform.Release` 时报的是子
    探测面的笼统文案）。修法：逐项写 `== nil`。这条正是装配守卫单测的价值所在（金标与真机
    都看不见它）—— 与第 33/43 条同族：**兜底判定本身也可能"看着像成功"**。
    > **族谱续记（第八批 · F 轨治理，2026-09-21）**：**同族第 4 次复现**（69 → 80 → 182 → 本批），
    > 而且是规模最大的一次：`internal/**` 的 **16 个装配守卫文件**里那圈
    > `[]struct{name string; value any}` + `point.value == nil` **全部恒假**
    > （阶段 A 的机械审计：`_scratch/batch8_audit_boxing_blind.py` → **16 文件 / 192 个注入点**；
    > 一手机制证明见 `_scratch/batch8_diag_folderpick_hole.sh`：`any(nil func) == nil` **false**、
    > `any(nil 命名 interface) == nil` **true**）。
    > **⚠ F 轨的订正（重要，别让"192 个真空洞"留在文档里）**：这 **192 条不是 192 个洞** ——
    > 逐行对账（`_scratch/round_guardfix/coverage_vs_require.py`）证明 22 张表共 **235 行全部被
    > `Require()` 的点名清单覆盖** ⇒ 那圈恒假判据在 **15/16 个文件里只是「冗余兜底」**
    > （真防线是装配构造函数里的 `Require()` panic，如 `internal/kb/system.go:51` /
    > `internal/winservice/system.go:61`）；**唯一"判据就是全部防线"的是 `internal/folderpick`**
    > （`System()` 不调 `Require()` ⇒ 实测**丢掉 `LookPath` 后 `go test` 全绿**）
    > 与 `internal/cli` 的同一边界。⇒ 定性口径 = **"1 处真漏洞 + 191 处冗余兜底"**。
    > **治理**：新包 `internal/assemblyguard` 的 `InjectionMissing()` 换成真判据（**22 处**替换），
    > 外加两道结构面守卫（**R1**：装配构造函数必须**函数体里真的调** `Require()`；
    > **R2**：`_test.go` 里不许再出现 `x.value == nil`）+ 例外表**"过期即红"**；
    > 详见 `docs/dev/go-architecture.md` **§13.23**、本批 **D44** 与 `go-lessons.md` **第 222 条**。
    > **本条同时是本批第 220 条"判据对被测对象不敏感"的实体** —— 合并轮的阴性对照 ②′ 就是靠它抓到的。
<a id="70"></a>
70. **缓存命中要"换一份副本"**（同批）：参考实现是 `cached = dict(hit[1])`（浅拷贝）再改
    `from_cache`。Go 侧若图省事直接返回缓存里的 `*pyjson.Object`，命中时写的
    `from_cache=true` 会**改到上一次已经返回给调用方的那一份**（同一个对象）。修法：
    `cloneObject`（浅拷贝、保留字段序）。判据写成单测
    `TestBuildCacheHitCopiesAndSkipsClock`：命中之后**第一次**那份的 `from_cache` 必须仍是
    false（反证第 5 处改掉 `cloneObject` 就当场红）。
<a id="sec3"></a>
<a id="71"></a>
71. **"注入面用参数还是模块级名字"由缓存开关决定**（同批，设计层面的一条）：
    `build_capabilities` 的 `injectable = env is not None or runner is not None or
    toolchains is not None` 决定了"**注入即现算、绝不碰缓存**"。于是想冻 TTL 行为，就只能把
    三个入参**全留空**、改成替换模块级名字（`C._run` / `C.collect_env` / `C.shutil.which` /
    `C.os.environ` / `C.time.monotonic`）—— 于是金标里 `capabilities` 组（参数注入）与
    `cache` 组（模块级注入）是**两条路**：前者的 calls 里一个 `monotonic` 都没有，后者才有，
    而"读了几次时钟"本身也是契约（未命中不读 / 命中读一次 / 写缓存读一次）。教训：
    遇到"某条分支在注入模式下压根不执行"时，**换一层注入**比"给这条分支开个后门"更忠实。
<a id="72"></a>
72. **"闸门关着"不许落进"缺失/不可达"那个形状**（P2 第十一块，真机验收前的第一处）：
    这一轮给容器探测挂了显式安全闸门（真跑 `docker info` 会把本机的网络打断，第 55 条），
    闸门关着时"如实报未探测"这句话落到代码上并不平凡：`container_env.state` 有 `unknown`
    （未探明）可用，但 `container.backend` 只有 `ok / down / absent` 三态。第一版把闸门关着的
    runner 返回 **rc 1** → `_backend_state` 读成 `down` → `Missing` 立刻产出
    「docker、podman、nerdctl **已安装但守护进程不可达**」—— 我们压根没探，那是**凭空的假结论**
    （正是这一层最危险的那种"看似成功"）。修法两条：① runner 在闸门关着时回 **rc 127**（absent），
    候选 `present=false`、note 不拼 `DownNote`；② `ContainerEnv` 单独做一份
    `UnprobedContainerEnv()`（state=unknown + 点名闸门）。教训：**"未探测"必须挑一个能表达它的
    形状**；形状表达不了的地方就如实登记（`llm.local_ollama` 只有布尔位 → 只能是 false，
    不许顺手加字段改契约）。
     > **同族续记（第十二批 · S 轨，2026-09-22）**：这条纪律在 `run_report.go` 被制度化 ——
     > 参考实现把 `OSError`/超时一律**吞成"不打这一段"**，于是"**闸门关着（一次都没试）**"与
     > "试过了、没成"在输出上**长得一模一样**。Go 侧的修法：前者在 **stderr** 上响亮写
     > 「这一步未执行（闸门未开：`DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS`）」并**退出码 1**
     > （`internal/cli/run_report.go:33-37` 的文件头注 + `:70-72` 的判据），后者照参考实现吞掉。
     > ⇒ 第 **72 / 75** 条合起来是一句话：**"没做"必须自己有一个形状**（响亮 + 非 0），
     > 不许借用"做了但结果为空"的形状。
<a id="73"></a>
73. **"未探明"的文案要照事实写，别套用"探测出错"**（同批，真机验收一眼看出来的）：
    `containerenv.StateHeadline[unknown]` 是参考实现给"探测过程真出错了"那句话
    （「容器环境未探明（探测过程出错，详见 detail）」）。闸门关着时直接套用它，用户读到的是
    "探过、且炸了"——与事实**相反**。修法：`UnprobedContainerEnv()` 自己写 headline
    （「容器环境未探测（闸门未开）」），只借用 `unknown` 这个**状态**。教训：状态可以复用，
    **文案不行** —— 文案是给用户的事实陈述。
    > **同族续记（第十三条轨道 · S3，2026-09-22）—— "没得读"也有三种，合成一句就是在骗用户**：
    > 读取失败分三档原因：**流结束（EOF）** / **读不下去（中断、EIO）** / **压根没有交互终端**
    > （`internal/secrets/readline.go:57-64` 的 `LineEOF` / `LineInterrupted` / `LineNoTerminal`）。
    > 本层让命令体**分开报**：`askSayUnavailable`（`internal/cli/run_ask.go:185/199`）把
    > 「没有交互终端（输入流不是 tty）」**单独说出来**，再走参考实现那条"输入流关闭"的收场（退出码 1）
    > —— 合成一句会让 CI 里的用户以为**自己的流坏了**（`S3/docs_section.md` §5-②）。
    > ⇒ 与正文同一句话、多一档：**状态可以复用、文案不行** —— 连"是哪一种没读到"都是**事实**的一部分
    > （正文那次的对照是"未探明 vs 探测出错"，这次是"没有终端 vs 流关了"）。
<a id="74"></a>
74. **Go 二进制没有"自己的解释器"**（同批，装配时才撞上的语义缺口）：
    `platform.python_version()` 报的是**引擎运行时的解释器版本**（金标里是 `3.10.12`）。
    Go 二进制没有这个事实 —— 可选做法只有两种：如实空串，或者去探 PATH 上的 python。
    第二种是**悄悄改掉字段语义**（"引擎的运行时"变成"本机装了哪个 python"），所以选第一种并
    登记在案（`host.python` 为空、`connections` 的 python 维度因此是 `unknown`）。
    与 `shellenv.SysExecutable`（第 16 条）那条差异同族：**"两边都缺同一个东西"时，
    缺法要显式**。
<a id="75"></a>
75. **"未迁移"要响亮，不要静默降级**（同批，三处不同处理，判断标准是"用户认不认得出"）：
    装配这一层有三处依赖还没迁的模块，处理方式**故意不一样**：
    ① `Resolve`（`internal/toolchain` 不存在）→ 返回**点名模块的 error**，于是能力表里
    写着「工具链解析失败（按不可用处理）：工具链解析尚未迁移（internal/toolchain）」——
    用户看得见、接手者知道该做什么；② `FindSpec`（Go 没有 `importlib`）→ 恒 false，
    默认配置（`[kb].vector` 未开）下这一处不可见；③ `CollectEnv`（`env/fingerprint.py`）→
    **空指纹**，而那根本不是缺口：参考实现里"指纹没这个字段"就是"没探过 → 现探"的既有分支
    （第 48 条的另一面），结论仍然真实，只是多读几次机器。判断标准：**这个兜底会不会给出一个
    用户认不出来的结论**。
<a id="76"></a>
76. **验收程序自己的取值助手也要认两种容器**（同批，真机验收第一版就红）：
    `Missing()` 交出来的是 `[]any` + `map[string]any`，**不是** `*pyjson.Object` —— 只认
    `Get(string)` 的助手在它上面**静默拿到零值**，于是"缺项表非空且含 container_env"那条判据
    报 FAIL，看起来像"被测代码没干活"（第 62 条的第四面：`Decode` 出保序对象、这里是纯构造出
    普通 map，方向相反、坑一样）。修法：助手显式接 `map[string]any`（`mapObject` 适配器）。
    教训：**"两种容器"这件事在每一层都要问一遍**，验收程序也不例外。
<a id="77"></a>
77. **"保序"与"紧凑"是两件事**（同批，写 HTTP 响应体时撞上）：
    能力表的键序是契约（第 49 条），而 `encoding/json` 只认 map（按键排序）→ 需要一个保序的
    HTTP 序列化器。`pyjson.Serialize` 正好保序，于是第一版直接用它 —— 结果响应体里全是
    `{"protocol": 1, "engine": {...`：它是 Python `json.dumps` **默认分隔符**（`, ` / `: `）的
    等价物，而 Starlette 的 `JSONResponse` 是 `separators=(",", ":")`（协议帧与 HTTP 响应体
    本来就**不是**同一个口径）。修法：给 `pyjson` 加 `SerializeCompact`（同一套 writer，
    分隔符参数化）。教训：**复用了序列化器 ≠ 复用了口径** —— 一看见"这个包正好有这个功能"，
    先把两边的分隔符/缩进/转义逐条对一遍。
<a id="78"></a>
78. **"未完成清单"要能验证"已完成"那一半**（同批，收尾自查时抓到的洞）：
    `httpapi/golden_test.go` 的 `notYet` 表既放"还没接线 + 原因"，也放"已迁 → 见 envelopeCases"
    这种**说明性**登记；而那条判定只要 `notYet[id] != ""` 就放行 —— 于是"把 `envelopeCases`
    里的一行删掉"会**静默通过**（端点其实已经烂了，闸门却不开）。发现方式很朴素：反证脚本
    第 8 处（"端点已迁但桶里没有它"）**没能让它变红** → 机制有洞。修法：已迁的登记项必须能在
    `exactCases` / `envelopeCases` 里找到自己（`TestGoldenHTTP` 末尾的新检查），同一个反证当场变红。
    教训：**清单机制自己也要有人验** —— 一份"未完成清单"如果无法区分"真没做"与"做完了但桶里
    忘了登记"，那它只是一份说明文档。
<a id="79"></a>
79. **自检脚本自己也要被验一次**（P2 第十二块，收尾自查时抓到的假绿）：`_scratch/verify_remote.sh`
    的输出里 `gofmt -l` 那一段**从来是空的**，而 `acceptance/capsassemble/main.go`（上一轮提交的）
    在 HEAD 上就**不通过 gofmt**（文件尾两个空行）。两个原因叠在一起：① `source goenv.sh`
    （`gofmt` 不在默认 PATH 里）写在 gofmt **后面** → `gofmt: command not found`；② 那一行还带着
    `2>/dev/null` → **连错误证据一起丢掉**，于是"命令根本没跑"看起来与"格式全对"一模一样。
    修法：source 提到最前、`2>&1`、把 `gofmt_rc=$?` 打出来、管道命令用 `${PIPESTATUS[0]}`
    取第一段的 rc（`$?` 只给 `tail`）；顺带把不存在的目录 `cmd` 从参数里去掉（gofmt 会 rc=2 退出）。
    教训：**"输出为空"从来不等于"检查通过"** —— 自检脚本也是一种实现，它自己要有反证
    （把它的失败模式制造出来看一眼），否则它只是给人看的装饰。
<a id="80"></a>
80. **typed nil 装箱还有"反面"：被跳过的是兜底分支**（同批，接回能力表时撞上的）：
    第 69 条记的是"值类型装箱后判空永远为假，于是缺项清单失效"；这一次是**同一个机制的反向**
    —— 生产适配器写成 `return toolchain.Resolve(...)`，于是"认不出的 key"返回的是
    `(*toolchain.Plan)(nil)`，装箱进 `any` 之后 `plan == nil` 为**假** → `ResolveRow` 不走
    "`<key>` 未纳入工具链表"那条分支，而是走对象分支、渲染出 `kind=none / detail 空`
    （用户看到的是**另一句话**）。修法：适配器里显式 `if err != nil || plan == nil { return nil, err }`
    —— **返回未装箱的 nil**；单测 `TestProductionResolverIsReal` 同时断言"接口值真的是 nil"
    与"用户看到的是「未纳入工具链表」"（反证第 8 处）。教训：**"装箱不等于 nil"这件事，
    在"要用 nil 表达一个语义"的地方同样致命** —— 判空失效只是它的一个方向。
<a id="81"></a>
81. **真机验收的断言要认平台差异**（同批，`acceptance/toolchain` 第一版在 Windows 上假红）：
    3.3 断言 `tools_dir` 以 `.deployfix/tools` 结尾，而 Windows 上 `config.ExpandUser` 走
    `filepath.Join`，给的是 `C:\Users\…\.deployfix\tools` —— 被测代码是对的，**断言**错了。
    这其实是第 60 条（"路径分隔符的比较口径"）换了个项目又踩一次。修法：两种分隔符都认，
    并且**两平台各跑一遍**（Linux 侧同源再跑）—— 只跑一个平台的话，这种写死的断言
    要么假红要么假绿，而"假绿"更难发现。教训：**真机验收程序的判据本身也是跨平台代码**，
    凡是拿字符串/路径当判据的地方，都要问一遍"另一个平台长什么样"。
<a id="82"></a>
82. **闸门关着时的"没探到版本"，会落进参考实现里一条"放行"分支**（同批，真机验收观察到的）：
    本机 PATH 上确实有 `mvn`（WSL interop 也算），探版本闸门关着 → `host_version = nil` →
    `version_ok(None, "3.8")` **为真**（参考实现的口径："版本解析不出来按满足处理"，宁可放行也不误判）
    → `kind = host`、detail = 「本机 mvn （版本未知）」。也就是说：装了**低于 `min_version`** 的
    maven 的机器上，闸门关着时给的是 `host`，开了闸门才会变成 `install` / `container`。
    怎么办：① **照抄**这条既有分支（干净的做法是复用它，而不是新造一个"未探测"状态）；
    ② 把差别**显式登记**：docs 这一节 + 验收程序的 `WARN 4.3b`；③ 绝不拿 rc / 错误码去表达
    "没探"（那正是第 72 条那种假结论）。教训：**闸门关着时"最像事实"的那个形状，
    往往就是参考实现里已有的某条降级分支** —— 先把参考实现的降级路径数一遍，再决定借用哪一条。
<a id="83"></a>
83. **Python 的默认参数是"先求值"：`which` 一定会被调用**（同批，金标第一版就红）：
    `missing_runtime = [r for r in spec.requires if not runtimes.get(r, shutil.which(r) is not None)]`
    —— 即使 `runtime_ok = {"java": true}` 已经给了答案，`shutil.which("java")` **每次都会被调用**
    （默认值是 `dict.get` 的第二个参数，调用前先求值）。第一版 Go 写成"给了就查表、没给才 which"，
    金标 `resolve_install_dir_custom` 的 `calls` 里少了一次 `which` → 当场红。修法：照抄
    "每次都调 `Which`，结果再被 map 覆盖"。教训：**契约里"调了几次机器"比"结果对不对"更容易
    被翻译走样** —— 看见一个"多余"的读取，先怀疑自己漏翻了语义，别"顺手优化"掉它。
<a id="84"></a>
84. **放行的仓库数据文件要单独计数；regen 自己要有"还原了没有"的自检器**（同批，两条同族）：
    ① 第 68 条说了"仓库里的数据文件不能被假文件系统吃掉"，但没说**那它的行为怎么进契约** ——
    `toolchains.toml` 走真读之后，`specs()` / `get_spec()` 的"第二次不再读表"就**没有观测点**了
    （真读不进 `calls`）。修法：放行分支上**只数次数、不记路径**（`READS["specs"] += 1`），
    把 `reads` / `reads_total` 放进结果 —— 缓存语义仍进契约，而沙盒的绝对路径一个都不进。
    ② "注入成对还原"（第 47 条）此前只能靠"**排在后面的域**变红"来发现；而 `toolchain` 在字母序里
    排在 `cli` / `config` / `connections` **之后**，泄漏打到的是 `winhost`（看起来像"那个域自己坏了"）。
    修法：regen 收尾加 `_assert_restored()`（拿导入期的 `ORIGINALS` 逐个比**身份**），漏一个立刻在
    **本域**炸；反证第 4 处把两层都验了（自检器先响；关掉自检器后 `winhost` 红）。
    教训：**"还原"这件事要有自己的断言** —— 靠别的域变红来兜底，等于把发现问题的成本
    外包给了一个不相干的模块。
<a id="85"></a>
85. **替换"原语"时必须连"记录的层级"一起对齐**（P2 第十三块，`extract` / `install` 两组）：
    参考实现的解包是 `_safe_extract_tar` **一个整体**（读条目 + 逐条落盘），Go 把它拆成
    "纯裁决 `SafePlan`" + "注入的 `Extractor`（整体一次调用）"。第一版差点把"落盘"也交给通用的
    假 `WriteFS` —— 那样 `calls` 里会多出**每一条一条 `write`**，而参考实现记的是 `tar_extract`：
    金标当场红。教训：**"换掉哪个原语"要连它的副作用在 `calls` 里长什么样一起定**；
    层级拆错时，行为可能对、契约一定对不上。
<a id="86"></a>
86. **从 `Path(x)` 起步的每一次问法都要过词法归一，哪怕入参看起来"就是一条 URL"**（同批）：
    `install` 里那条"本地路径就直接拷"的判据是 `Path(url).is_file()`，而 `Path("https://x/y")`
    的字符串是 **`https:/x/y`**（空分量丢掉）—— 于是远程 URL **永远**不满足它，老老实实走下载器。
    Go 第一版把裸 `url` 交给 `IsFile` → 金标 `file` 那一条对不上（`https://` vs `https:/`）。
    教训：**`Path` 的词法归一是一个"看不见的转换"**，凡是参考实现写了 `Path(x)` 的地方，
    Go 侧都得显式走一遍 `PosixJoin`（第 65 条记过 `PurePosixPath` 的语义，这是它的第二处伏击）。
<a id="87"></a>
87. **`calls` 是"读了哪些机器"的清单，不是"执行了什么"的流水账**（同批，设计层面的一条）：
    第一版把 `Path.as_uri()` 也作为假文件系统的一部分记进 `calls`，结果逼得 Go 必须造一个
    `Deps.AsURI` 注入点 —— 而它是**纯计算**（字符串 → 字符串），不是"读机器"。
    修法是**删掉这条记录**：URI 的转义规则（`%20`）已经逐字出现在
    `say "下载 …：<uri>"` 与 `fetch [<uri>, …]` 里，进 `calls` 只是噪音。
    教训：**注入面清单的每一格都要能回答"它读/写了这台机器的什么"** —— 答不上来的那格，
    要么删掉记录，要么承认它是纯函数。
<a id="88"></a>
88. **参考实现自己"不确定"的地方，契约要先把它确定下来**（同批，`remove` 那组）：
    `remove` 遍历的是一个 **set 字面量**（`{shim_path(...), shim_dir()/exe, shim_dir()/exe.cmd}`），
    迭代顺序由**哈希随机化**决定、进程间不同 → 直接冻 `calls` 会随机红。
    修法：用例显式声明 `"sort_calls": true`，regen 用 `json.dumps(sort_keys=True,
    separators=(",", ":"))` 排序，Go 侧用 `pyjson.SerializeCompact` 排**同一套序** ——
    冻的是**集合**，顺序不是契约。教训：**"金标随机红"的第一嫌疑是"参考实现用了 set/dict
    迭代序"**；把它显式排序，并在注释里写明"为什么这里不比顺序"。
<a id="89"></a>
89. **分块读的粒度不值得进契约，"打开了哪个文件"值得**（同批，`_sha512`）：
    参考实现是 `fh.read(1 << 20)` 循环喂 hashlib，Go 一次读完 —— 于是 Go 的注入点设计成
    `ReadBytes(path)`。教训：把"读机器"（进契约、进注入面）与"怎么算"（纯实现细节）分开，
    否则会为了对齐一次 `read(n)` 的调用次数而造出一个假的文件句柄抽象。
<a id="90"></a>
90. **`PATH` / 目录的路径代数在 Windows 上会给出"混合分隔符"，而且真机上真的会因此坏掉**
    （同批，真机验收第一版三个假红 + 一处**真缺口**）：`ToolsDir` / `InstallDir` / `ShimDir` /
    `ShimPath` 走的是 `pytext.PosixPathJoin`（POSIX 词法），而 `config.ExpandUser` 在 Windows 上
    给的是**反斜杠**的宿主路径 → 结果是 `C:\…\tools/maven-3.9.9`。参考实现在 Windows 上用
    `WindowsPath`、给的是全反斜杠：功能等价（Windows API 两者都认，写/读/删都落在同一个文件上），
    **显示不一致**（登记在 §12.12）。
    但真机验收 7.6c 顺带抓到一个**真缺口**：`systemWriteFS.ListDir` 原本用 `filepath.Join` 拼，
    Windows 上给反斜杠形式，而 `pytext.PathName`（= `PurePosixPath.name`）**只按 `/` 切** →
    `child.name` 变成整串 → `java-17` / `node-20` 这些**版本化安装一个都认不出来**，
    `toolchain_env` 的 `JAVA_HOME` 整个消失（Linux 金标与单测**都看不见**：那里全是正斜杠）。
    修法：`ListDir` 改用本层统一的 `PosixJoin` 拼；顺带把 `AsURI` 补上 Windows 盘符形态
    （`file:///C:/…`，照 `_WindowsFlavour.make_uri` 的 `'file:///%s/%s' % (drive, quote(rest))`）——
    否则 `ExpandUser("~/offline")` 在 Windows 上给的是 `C:\…`，**离线目录这个功能会直接报错**。
    同一趟还踩了两次断言：`filepath.Join("tools","maven-3.9.9")` 在 Windows 上给反斜杠（假红）、
    `info.Mode().Perm() == 0o755` 在 Windows 上永远不成立（`chmod` 只翻转只读位 ——
    参考实现的 `Path.chmod` 也一样，所以那里应当 `WARN` 而不是 `FAIL`）。
    教训：① 这是第 60/81 条的**第三次** —— 凡是拿字符串/路径/权限当判据的地方，都要先问一遍
    "另一个平台长什么样"；② **"路径词法"必须整层统一**（要么全 POSIX、要么全宿主），
    混用会在**唯一看不见的地方**（Windows 真机）静默失效 —— 而这一层恰恰是"只读机器"时
    最像"没有 bug"的那一层；③ 断言要拿**被测代码自己产出的值**做基准，别自己再拼一份。
<a id="91"></a>
91. **"靠后面的域变红来兜底"在注入面重叠时会整段失效**（P2 第十四块，反证第 6 处实测，
    而且是**阴性对照**才看出来的）：第 84 条说"漏还原要有自己的断言"，理由之一是"排在
    后面的域会跟着红"。这一轮把那条理由**证伪了一半**：`templates` 在字母序上排在
    `toolchain` 之前，可漏还原 `pathlib.Path.expanduser` 之后**一个域都不会红** ——
    因为后一个域 `toolchain` **自己就注入了同类原语**（`Path.*` 全套 + `os.path.expanduser`），
    它一进 `tools_injected` 就把泄漏盖掉了；而 `winhost` 的 `artifacts()` 根本不碰文件系统。
    也就是说：**注入面重叠的域之间，"后一个域"什么也看不见**。修法不是改域序（那是碰运气），
    而是承认 `_assert_restored()` 是**唯一**的警报，并且在反证脚本里加一条**阴性对照**
    （把某个泄漏造出来、确认它确实没人管 —— `probe_p214_templates.sh` 的第 6 处）：
    没有这条对照，你会一直以为"后一个域"在帮你看着。教训：**兜底机制也要验"它的兜底范围"**
    ——"某处漏了会有人发现"这句话必须能被反证，否则它只是一句安慰。
<a id="92"></a>
92. **同一个"遍历"要认三种切片：`[]any` / `[]map[string]any` / `[]string`**（同批，金标第一版
    就红）：参考实现只有一个 `for item in (data.get("params") or ())`，而两侧喂给它的东西
    完全不是一个形状 —— JSON 金标里是 `[]any`，**TOML 的 `[[params]]` 解出来是
    `[]map[string]any`**。Go 侧第一版只认 `[]any` → 真表走的是另一条 → **整张参数表变空**：
    `Param.public` 全空、`{port}` 占位符一个都不替换、`port` 全变 `null`、`catalog` 里的
    `default` 全消失 —— 而这一切**看起来完全正常**（16 行还在、镜像 tag 还对、键序也对）。
    它跟第 76 条（两种 dict）同族，但这次是**切片**：教训是**"Python 的 list 不区分元素类型"
    这件事要在每一个边界都问一遍**，尤其是"解码器换了"（JSON→TOML）的时候。
<a id="93"></a>
93. **短路顺序也是契约：`--force` 为真时 `iterdir()` 照样被调用**（同批，`generate_*` 那组）：
    参考实现写的是 `if root.exists() and any(iter(root.iterdir())) and not force:` ——
    Python **从左到右**求值，所以即使 `--force` 为真，`iterdir()` 也会被调用一次。
    Go 第一版按"性能直觉"写成 `if Exists(root) && !Force { ListDir(...) }` → 金标
    `generate_root_not_empty_force` 的 `calls` 里少一条 `iterdir`，当场红。教训：
    **"先求值、后判断"是 Python 布尔运算的顺序语义**（与第 83 条"默认参数先求值"是同一件事的
    两面）；把条件重排成"看起来更省一次 IO"的写法，就是在改契约。
<a id="94"></a>
94. **标准库的"隐藏调用"不该进契约**（同批，`load_templates` 那组）：假 `glob` 里包着真
    `Path.glob`，而 `Path.glob` 自己会调一次 `Path.is_dir()` → 计数变成 2（脚手架显式 1 次 +
    pathlib 内部 1 次）。那个"2"不是脚手架的语义，是 pathlib 的实现细节 → 契约里**删掉**
    `dirs`，只留"列了几次目录 / 读了几份模板"（`globs` / `reads`）。这是第 87（`as_uri` 是纯
    计算）/ 89（分块读的粒度）条那条纪律的**第三次**：**观测点要落在自己代码的调用上**，
    包在标准库里的那一次不计入 —— 否则你冻住的是 Python 的实现细节，换个小版本就可能变。
<a id="95"></a>
95. **`gofmt -l` 的 rc 恒为 0 ——「输出为空」才是判据**（同批，读 `verify_remote.log` 时抓到的）：
    日志里 `gofmt_rc=0` 与两行文件名（`internal/httpapi/golden_test.go`、`internal/intake/intake.go`）
    **同时**出现 —— 只看 rc 会得出"格式全对"，只看输出才知道有两份没格式化。第 79 条修的是
    "命令根本没跑"（`source` 写晚了 + `2>/dev/null`），这一条是它的**下一层**：
    `gofmt -l` 这个开关**本来就不表示"有没有问题"**（它列出问题、rc 只表示"跑没跑成"）。
    教训：**自检脚本的每个判据都要写清"空/非空哪一边算通过"**，别把 rc 当成结论；
    读日志时要**逐行读**，不要只看那几个 `*_rc=0`。
    **⭐ 同族再现代（第九批 · P5 轨，2026-09-22）—— 第三种形态：管道里取到的 rc 不是被测程序的 rc**：
    H 轨的反证 ③b **第一遍"没红"**，查清后是**判红命令自己写错了**：命令写成
    `acceptance/50 | grep -E 'ACCEPT_RESULT|FAIL'` —— **管道的退出码是最后一个命令（`grep`）的**，
    而这一处缺陷恰好让程序打出了含 `FAIL` 的行 ⇒ `grep` **命中** ⇒ rc=0 ⇒ "命中 FAIL" 长得像**绿**。
    改成走 `accept_50_linux.sh`（把 `acceptance/50` 的**原退出码**带出来）之后立刻先红后绿。
    与本条（`gofmt -l` 的 rc 恒 0）、第 79 条（命令根本没跑）、第 210 条（红了也要看红的是什么）
    是同一条纪律的三个面：**判据要的 rc 必须是被测对象自己的 rc** ——
    管道里那一个是 `grep` 的。所以判红命令要么不套管道，要么显式取 `${PIPESTATUS[0]}`。
<a id="96"></a>
96. **PowerShell 5.1 会把原生命令的 stderr 当成致命错误**（同批，真机验收第一版假红）：
    被测程序往 stderr 写一行进度（`[secrets] 已保存 …（icacls:仅本人/SYSTEM/管理员）`），
    而验收脚本开头是 `$ErrorActionPreference = 'Stop'` + `& $exe 2>&1 | Tee-Object …` →
    PS 把那一行包成 `NativeCommandError` 并**直接中断脚本**（连 `ACCEPT_RESULT` 都没打印，
    看起来像"程序崩了"）。修法：跑程序那一段单独放宽到 `Continue`，stderr **单独**
    `2> 文件` 收走（PS 不会为文件重定向抛错）再追加进日志，只看 `$LASTEXITCODE`。
    教训：**"原生命令 + `Stop` + `2>&1`"是一条必炸的组合**；真机验收脚本必须容忍被测程序
    往 stderr 写东西（那一份还要留档 —— 它常常正是"为什么这次结果不一样"的线索）。
    另一条同族的：`Tee-Object` 在 PS 5.1 里默认写 **UTF-16**，日志用 `grep` 会一个字都匹配不到
    （本轮 `grep -c '^PASS'` 给 0、`Get-Content -Encoding Unicode` 给 29）—— 读日志前先确认编码。
    **⭐ 同族第三条（第九批 · 阶段 A，2026-09-22，本批实测踩到并当场修回）**：
    **PS 5.1 的 `Set-Content -Encoding UTF8` 会写 BOM，而且它会顺手把整个文件的 LF 改成 CRLF**。
    本批只是为了"删掉一个空行"用了 `Get-Content` + `Set-Content`，
    结果 `handoff/DECISIONS.md` 整篇变成 **BOM + CRLF**（66 行全部换行符被改）；
    靠 `head -c 3 <file> | xxd`（`efbbbf` = BOM）与 `grep -c $'\r'`（66）**当场量出来**，
    再用 `_scratch/round_batch9_a/fix_decisions_encoding.sh` 修回 **UTF-8 无 BOM + LF**
    （修后 `first3=2320e5`、`CR=0`，与 `handoff/` 其余四份文件一致）。
    ⇒ 纪律：**改文本文件一律走编辑工具（或 python `Path.write_bytes` 显式控字节），
    不要用 PS 的 `Get-Content`/`Set-Content` 做"小修"**；改完 handoff / 文档后**逐字节核一眼**
    （首三字节 + CR 计数）—— 这类损坏在**内容** diff 里看不出来（要么整篇变红、
    要么被 `core.autocrlf` 抹平），而**任何 pytest 文档守卫都不会红**。
      **⭐ 同族第 4 次（第十批 · B 轨，2026-09-22）—— PowerShell 5.1 的 `>` 重定向写 UTF-16LE**：
      证据脚本用 `… > log.txt` 收日志，之后**跨语言 grep 那份日志什么都找不到**
      （不是没跑，是编码不同：UTF-16LE + BOM）。⇒ 纪律：`.ps1` 里要落日志就显式写一份 UTF-8 副本
      （`[System.IO.File]::WriteAllText(..., UTF8Encoding($false))`，与 `run_windows_accept.ps1` 同款）。
<a id="97"></a>
97. **"只掩 error 分支"的脱敏口径会把成功返回值里的类名冻进契约**（P2 第十五块，金标第一版就红）：
    `ollama_model_status` 把异常类名**写在正文里**（`Ollama 未运行/不可达（ConnectError: …）`），
    而它是**成功返回的一句话** —— `dispatch` 只对 `except` 那一半调 `mask_exc`，于是
    `ConnectError:` 被逐字冻进了 `expected.json`，Go 侧按 `<EXC>` 实现 → 当场对不上。
    修法：掩码施加在**整棵结果树**上（`mask_tree` 递归所有字符串），不只 error 分支。
    教训：**"用户看得见的那一半"不是按"成功/失败"分的**，一个函数把它要报的异常名拼进正文，
    它就已经是用户可见文案了 —— 掩码的**作用域**要按"输出面"划，不是按控制流划。
<a id="98"></a>
98. **密钥有"打印面"：假件记录的请求头、验收的证据格式、`fmt.Sprint` 的默认行为都要一起设计**
    （同批，两处，第二处是**我自己的守卫把我自己弄红**）：① Go 侧金标重放的假 HTTP 把
    `Exchange.Headers` **原样**记进 `calls`，而 regen 侧施加了 `Bearer <MASKED>` 掩码 →
    两侧文本必然对不上（金标红）。修法是**两侧同一条掩码规则**（掩码属于金标信封，
    真实值由"金标文件里不许出现用例里的 key"那条守卫盯着）。② 真机验收里我写的
    `!strings.Contains(fmt.Sprint(headers), key)` —— `fmt.Sprint` 一个指针会**把整个结构体
    打出来**（含 `Bearer sk-…`）→ 这条断言**自己**把 check 判红了。
    教训：**"不打印密钥"是一条要写进证据格式的纪律** —— 断言只比"取出来的那一个字段"，
    别把容器直接 `Sprint`；反过来说，这种"自伤"其实是好事：它证明那条守卫是真的。
<a id="99"></a>
99. **参考实现"必然抛"的地方不许静默返回空集**（同批，金标当场抓住的一次近乎失手）：
    `_providers_from_config` 遇到 `providers` 不是表数组时会去迭代它（字符串按字符 / dict 按键），
    每一项都要过 `p.get("model")` → **必然** AttributeError。Go 第一版写了"两者都命不中
    `isinstance(p, dict)` → 结果同样是空表"（看起来很像忠实翻译，其实是错的），
    于是"配置坏了"与"没配 provider"在用户那里**分不开**（前者该报错、后者该提示去 init）。
    金标 `cfg_providers_is_string` 的 `allowed_differences` 写着 `go_result: error`，
    那一条差异是**要求失败**、不是"允许不失败" → 红。教训：**"参考实现会抛"是一等公民**，
    翻译它时先问"失败在这里意味着什么"，再决定返回什么形状；`allowed_differences` 的
    `go_result` 是**断言**（"Go 必须失败"），不是免死金牌。
<a id="100"></a>
100. **跨调用状态在 Go 里是 unexported 字段 → 金标重放要用内部测试文件**
     （同批，设计层面的一条）：sticky 顺位（`_cursor`）与直连记忆（`_no_proxy`）在参考实现里
     可以直接摆起始位置（regen 就摆了），而 Go 的 `Gateway` 把它们藏在包内 ——
     外部测试包（`package llm_test`）够不着。三条路里选的是**内部测试**（`package llm`，
     文件仍叫 `*_test.go`）：为测试加导出 setter 会让人以为生产也该用，改域序则是碰运气。
     教训：**"状态怎么摆"要在写实现之前就定下来**（这决定了测试包的可见性），
     它跟"注入面清单"是同一类设计决策。
<a id="101"></a>
101. **"流读到一半断了"必须有显式的观测位，否则会退化成"没读到"**（同批，流式那组）：
     参考实现是 `for line in resp.iter_lines()` —— 异常**在迭代中途**抛出，此前吐出去的字
     已经进了回调；Go 的出网原语是"一次交换返回全部行"，如果"中途断了"也用 `(Response{}, err)`
     表示，调用方就分不清"一个增量都没吐"（该静默退回非流式）与"已经吐了半截"（该如实报错）。
     修法：`Response.LinesError` —— 已送出的 `Lines` 照常处理，处理完再交出去。
     教训：**把"流"折成"一次性返回"时，要连同"它在哪一刻坏掉"一起折进去**；
     折丢了那一维，用户看到的就是"内容重复了一遍"。
<a id="102"></a>
102. **阴性对照的两种结果都要如实写**（同批，第 91 条那条教训的**范围**实测）：
     `llm` 域漏还原 `os.environ` + 关掉 `_assert_restored()` → pytest 的**全量**守卫里
     `winhost` 域红了（它读 `os.environ`）。也就是说本域的"兜底"**确实存在、只是迟到**
     （本域不报、跑在后面的域报），与第十四块 `templates` 那次"一个域都不红"**结论相反**。
     两种都写进 §12.14、脚本里两种都打印，不做"预期它一定绿"的假设 ——
     教训：**阴性对照的意义是量出兜底的真实范围**，不是"证明兜底不存在"；
     它的结论会随注入面的重叠关系变化，所以每轮都要**重新量**，不能沿用上一轮的结论。
<a id="103"></a>
103. **Python 的 raw string 里 `\"` 会同时留下反斜杠与引号 —— "看起来一样"的常量也要逐字对**
     （P2 第十六块，`constants` 段当场抓住）：参考实现写的是
     `URL_STOP = r"\s\"'，。、…"`。raw string 不处理转义，但 `\"` 里的**反斜杠保留**
     （正则字符类里 `\"` 就是 `"`，**语义完全等价**），于是这个常量的正文比"我以为的"多一个 ``。
     Go 侧按语义等价写 → `TestDetectConstants` 整张表比对时红在一个引号上。
     修法：**逐字节照抄**（并在注释里写清为什么多一个反斜杠），不是"改成等价写法"。
     教训：**常量表也是契约**；"正则语义相同"不等于"文本相同"，而 `constants` 段存在的
     理由正是"把语义之外的那层文本也钉住"。
<a id="104"></a>
104. **"层内宿主语义"与 POSIX 词法混用，会在 Windows 真机上静默变形**（同批，第 90 条的新实例）：
     `find_systemd_units` 返回的是 `f.stem`（`Path.stem` —— **宿主语义**的基名去后缀）。
     Go 侧我用了 `pytext.PathName`（POSIX，只按 `/` 切）→ Linux 上完全正确、金标 220 例全绿、
     单测全绿；**Windows 原生验收**里单元名变成整串路径去掉扩展名
     （`C:\Users\…\systemd\deploy\app`）—— 因为 `filepath.Join` 给的是反斜杠，基名取不到。
     修法：这一层整层改用 `filepath.Base`（宿主语义），并在验收里加一条"七种样例的结论
     两平台逐字相同、只有分隔符不同"的断言。教训：**"这一层用什么路径词法"要在开写前定死**
     （§10.4 第 90 条的正面表述），而且它**只有 Windows 真机量得出来** —— 金标跑在 Linux，
     连"哪一侧错"都看不出来。
      **同族再次现形（P4 第五块，又一次"只有 Windows 真机看得见"）**：ARP 那两条卸载命令里
      `joinPath` 已归一成 posix，而 `--root "{opts.Root}"` 直接用**宿主形态** ⇒ 真机 Windows 上
      写出来的是**混合分隔符**。修法：边界上**归一要归彻底**（`ARPScript` / `ARPValues` 现在把
      root 也过一次 `posix()`），并在验收里把"契约是 posix"留成一条**如实标注的 WARN**
      （`acceptance/45` ⑦.5）。教训同第 90 / 104 条：**边界上的形态转换只许有一处，且要在真机上量。**

<a id="105"></a>
105. **"闸门"要按"危险原语"划，不是按"模块名"划**（同批，设计层面的一条）：
     上一轮交接里写着"形态识别很可能要探端口 / 起子进程 / 读真项目目录 → 一律挂显式闸门"。
     实际把三个模块读完之后，**它们没有探端口、没有子进程、没有出网、没有写盘** ——
     只读"调用方指过来的那个项目目录"，那正是功能本身（与 `capabilities` 读 `/proc`、
     `which`、注册表同一档，那一批当初也没挂闸门）。所以本轮**没有新增闸门**；
     取而代之的是：① 把"这一层不许碰外部原语"变成可执行判据（落痕哨兵 `ExternalCalls()==0`）；
     ② 唯一会碰外部原语的那条路（`derive_health_targets` 的 YAML 装载点）**响亮**交回调用方
     （`ErrYAMLNotMigrated` 原样上抛；只有"参考实现自己的解析失败 → 静默 `[]`"那条**既有**分支
     才吞）。真正要挂闸门的是**下一块**：`discover.prepare_project` 会 `git clone` /
     起 `git rev-parse` 子进程（`DEPLOYFIX_INTAKE_ALLOW_CLONE` 之类）。
     教训：**闸门是"危险原语"的属性** —— 给一层纯读的代码加闸门，只会让"闸门"这个词贬值；
     但"不许碰"的那一半仍然必须有观测点（哨兵 + 守卫单测）。
<a id="sec4"></a>
<a id="106"></a>
106. **阴性对照的第三种结果：泄漏一个"只有本域 import 的模块属性"，关掉自检器后一个域都不红**
     （同批，第 91 / 102 条的第三次实测）：本域故意漏还原 `deploy_detect.yaml`（那是
     `deploy_detect` 这个模块自己的属性，别的域不会去读它）→ 自检器**立刻**红；
     再关掉 `_assert_restored()` → 全套 96 条守卫**一个都不红**（进度行里一个 `F` 都没有）。
     与第十二块 `toolchain`（泄漏 `pathlib.Path.expanduser` 时"靠后面的域变红"整段失效）、
     第十五块 `llm`（泄漏 `os.environ` → `winhost` 迟到地红）凑成三种：
     **"兜底存不存在"完全取决于泄漏的那个名字有没有第二个读者**。
     教训：`_assert_restored()` 不是冗余 —— 它覆盖的正是"没有第二个读者"的那一类泄漏，
     而这一类在成品里**永远不会有人替你发现**。
<a id="107"></a>
107. **`CanonicalString` 抹平键序 → 顺序类契约在金标里"零红"**（P2 第十七块，反证第 ③a 处实测）：
      `facts_of` 的十二格键序是响应体契约，可把 `endpoints` 与 `warnings` **换位**之后，
      **302 例 detect 金标一条都不红**（金标比对走 `CanonicalString`，它按 key 排序）——
      只有 `TestFactsOfKeepsKeyOrder`（顺序单测）与 `/api/v1/detect` 的文本前缀断言抓得住。
      这是第 49 条（"map 不许流到要比字节的输出上"）的**反向现形**：那一轮防的是"用 map 丢了顺序"，
      这一轮量到的是"**用 CanonicalString 比就看不见顺序**"。
      教训：**"顺序是契约"这句话必须落成一条显式的单测**（比对序列化后的**文本前缀**，
      或逐字段比对 `Fields()`），别指望值级金标 —— 反过来，反证脚本里也要专门留一处"只改顺序"的
      缺陷，否则你会以为金标替你看着顺序。
<a id="108"></a>
108. **闸门放在"业务分支"还是"生产原语"，决定了金标能不能复现**（同批，设计层面的一条）：
      这一层真的会出网（`git clone`）与起子进程（`git rev-parse`），按第 55 条必须挂闸门。
      第一版把闸门写在 `PrepareProject` 的 git URL 分支里 → 金标重放（`GateEnv` 恒空）会**在
      进门第一步就返回**，于是"克隆失败文案 / `git rev-parse` 的 argv"这些**契约**根本跑不到，
      除非每个用例都声明一次闸门状态。改法：闸门跟着**注入的原语**走
      （`Runner` / `CloneRepo` 的生产实现自己查闸门），业务分支只留一处"进门第一步"的显式拒绝。
      这样金标重放天然是"开着时走真原语（**假件**）"那一档，而"关着时一个原语都不碰"由单测 +
      真机验收单独钉（`ExternalCalls()==0`）。
      教训：**"危险动作"与"契约覆盖"不是二选一** —— 把闸门下沉到原语，两个都要得到；
      反过来说，闸门写在业务逻辑里会**悄悄缩掉契约的覆盖面**（那一轮的金标会"很绿但很空"）。
<a id="109"></a>
109. **`str(Path(x))` 不是 `filepath.Clean(x)`**（同批，第 90 / 104 条的第三次）：
      注入点记录的是 `str(self)`（`expanduser` / `resolve` 的参数、`exists` 的路径），而参考实现
      先把字符串**构造成 `Path`** 再调方法 —— 于是 `""` 要变成 `"."`（`Path("")` 是当前目录）、
      `"a//b/"` 要变成 `"a/b"`，而 `"a/../b"` 必须**原样保留**（`filepath.Clean` 会吃掉 `..`，
      那是**改行为**，与第 37/41/51 条同一族）。Windows 上还要按宿主词法给反斜杠形态。
      修法：这一层专写一个 `hostPathStr`（宿主语义的 pathlib 字符串形态），并配一张**表驱动单测**
      （`TestHostPathStrFollowsPathlib`）钉住 `""` / `..` / `//` 这几条。
      教训：**"把字符串交给注入点之前先归一"这一步本身就是契约**，别用 Go 的现成函数想当然 ——
      它与 Python 的等价性要一条一条列出来（本轮就是把 `..` 那条列出来才发现 `Clean` 不行的）。
<a id="110"></a>
110. **只读接口不许长写方法，"克隆那两个动作"要另找一层**（同批，接口设计）：
      `DetectFS` 从第十六块起就是**只读**的（多一个写方法就等于给那一层开了一条不该有的路）。
      这一轮 `prepare_project` 的 git URL 分支偏偏要 `mkdir`（克隆缓存目录）与
      `rmtree`（失败后清半成品）→ 第一反应是给 `DetectFS` 加两个方法，那会把"只读"的承诺作废。
      改法：写动作走**已有的** `FS`（那一层本来就是"读/写这台机器"），只给它补一个
      `RemoveAll = shutil.rmtree(p, ignore_errors=True)`；假件也跟着分两面
      （`detectTree` 只读、`discoverFS` 包一层写）。
      教训：**接口的"能力边界"是给别人看的文档**，别为了方便把只读面改成读写面 ——
      要写就去写的那一层（顺便让"哪一层会写盘"变得可 grep）。
<a id="111"></a>
111. **沙盒里 `gofmt -w` 是白做的（"改代码"包括格式化）**（同批，一次真实的时间浪费）：
      我在测试沙盒里跑了 `gofmt -w`，然后在沙盒里跑测试全绿，可 `verify_remote.sh` 的
      `gofmt -l`（读 **D: 权威副本**）照样列出那两个文件 —— 沙盒是**单向副本**，
      格式化也是"改代码"（AGENTS.local.md 早写了"别在沙盒改代码"，但"格式化不算改代码"是个想当然）。
      教训：**任何"改文件"的动作都要在 D: 上做**（编辑器、`gofmt -w`、`python - <<` 改文件都算），
      沙盒只用来**跑**；判据是 `gofmt -l` 的**输出为空**（读的是 D:，第 95 条）。
<a id="112"></a>
112. **阴性对照的第四种结果：由"排在**前面**的域"红（同一个名字，另一个读者）**（同批，第 91 / 102 /
      106 条的第四次实测）：关掉 `_assert_restored()` 之后，我量了两个泄漏 ——
      ① 泄漏 `discover.config.APP_DIR`（**只有本域读**）→ 全套 96 条守卫**一个都不红**（同第十六块）；
      ② 泄漏 `subprocess.run`（**有另一个读者**：`proc` 域的 regen 自己也要换掉它）→ 红的是
      **`proc` 域**（`test_golden_matches_reference_implementation[proc]`），不是 `detect`、也不是
      `http`。注意 `proc` 在字母序上**排在 `detect` 前面**（pytest 按 `sorted(DOMAINS)` 跑），
      所以这一形态与第十五块"迟到地红"正好相反：**不是"后面的域替你兜底"，而是"前面的域先撞上"**。
      而 `http`（它真的会经 `discover._head_commit` 读 `subprocess.run`）**没红** ——
      因为假件返回的 `CompletedProcess(rc=0, stdout="")` 与"临时目录不是 git 仓库"的真结果**同形**。
      教训：① "有没有兜底"要按**泄漏的那个名字有几个读者、那些读者排在哪**分别量，
      结论**每轮都不同**（这一家族四轮四次，四次都不一样）；② 反过来，`detect`/`http` 这种
      "假件与真结果同形"的域**永远发现不了**这类泄漏 —— `_assert_restored()` 仍是唯一警报。
<a id="113"></a>
113. **PyYAML 与 `yaml.v3` 是两套类型语义 —— 引库时要分清"借它的哪一半"**（P2 第十八块，
      设计层面的一条）：参考实现用 `yaml.safe_load`（YAML 1.1），而 yaml.v3 按 YAML 1.2
      解析。实测差异（都进了金标）：`yes`/`no`/`on`/`off`（v3 字符串、PyYAML 布尔）、
      `1e3`（v3 浮点、PyYAML **字符串** —— PyYAML 的指数**必须带符号且必须有小圆点**）、
      `1:30`（v3 字符串、PyYAML **90**，六十进制）、`0o17`（v3 整数、PyYAML 字符串）。
      这些差异会进入用户可见行为（`restart: no` 的真值判定、端口写法、k8s 的 `namespace: no`）。
      修法：`internal/pyyaml` 把 v3 的隐式标签**整个丢掉**，只借它的**结构**
      （节点树 + 引号/块标量 style + `Node.Style&TaggedStyle`），类型按**逐字照抄**的
      `yaml/resolver.py` 表自己算；`TaggedStyle` 那一档是 v3 唯一比 PyYAML 多给的信息
      （区分"显式标签"与"隐式解析"—— `!!str yes` 是字符串、`yes` 是布尔）。
      教训：**"用成熟库"不等于"用它的默认值"**；借结构、自己定语义，才能与参考实现对齐。
<a id="114"></a>
114. **库的"方便默认值"会吃掉契约的一整档**（同批，实测）：`yaml.Unmarshal` 对**多文档**
      静默只给第一份，而 PyYAML 的 `safe_load` 报 `ComposerError`（"多文档不是一份合法输入"
      是契约的一部分——`k8s_parse` 先用 `\n---\n` 切开，正是因为下游只接受单文档）。
      修法：`Decoder` 显式再 `Decode` 一次，拿到第二份就报错（`io.EOF` 才算单文档）。
      同一族的还有**合并键 `<<`**：PyYAML 的 `flatten_mapping` 会展开它（列表形式还要
      `submerge.reverse()` —— 实测结论是**列表里靠前的映射优先**），而 v3 只在"解码进
      map/struct"时做、解成 `Node` 时不做 → 必须自己实现。
      教训：**逐条问"参考实现这条路会抛吗"**，别让库的容错替你做决定（第 99 条的同族）。
<a id="115"></a>
115. **阴性对照的第五种结果：泄漏一个 pytest 自己也在用的原语 → 不是某个域红，而是
      `INTERNALERROR`**（同批，第 91/102/106/112 条的第五次实测，一次量了两组）：
      ① 漏还原 `os.scandir` + 关掉自检器 → **六个域**迟到地红
      （`secrets` / `settings` / `shellenv` / `storage` / `store` / `winhost` —— 它们的 regen 都
      跑到真参考实现里用 `os.scandir` 的地方），reuse 域自己反倒"绿"；
      ② 漏还原 `pathlib.Path.stat` + 关掉自检器 → **pytest 整个进程崩**：
      `sessionfinish` 写缓存时 `cacheprovider` 调 `self._cachedir.is_dir()` → 真 pathlib →
      被换掉的假件 → `TREE` 已是 None → `INTERNALERROR: AttributeError`。
      教训：**"兜底"既可能没有、也可能以"测试进程崩掉"的形式出现**；三种形态（迟到地红 /
      多域红 / 进程崩）都指向同一个事实 —— 只有 `_assert_restored()` 会在**同一次运行里**
      把矛头指向真正的泄漏者。
<a id="116"></a>
116. **验收程序的取值助手又一次假设了"容器只有一种"**（同批，第 76 条的第七次同族）：
      `access_points` 返回的是**保序对象**（`label`/`port`/`url`/`kind` 键序是契约，第 77 条），
      而我在验收里写成 `points[0].(map[string]any)` → 断言里的 `url` 恒为空串（**假红**），
      同一份数据在 `facts_of` 那一条（走 `CanonicalString`）完全正常。
      教训：**验收程序的助手函数也要认两种容器**；而且假红最贵 —— 它和真红一样花掉一轮定位。
     > **同族续记（第十二批 · W 轨，2026-09-22）**：第 **76** 条那一族又现形一次，这次是**切片**：
     > 断言"跨语言写出来的数组表有两行"写成 `.([]any)` ⇒ 报"实为 0 行"的**假红** ——
     > `internal/config` 解出来的是 `[]map[string]any`。修法两条：**两种形状都认**，
     > 并把 `%T` 打进 detail（`acceptance/65/main.go:372-374`，判据 `①.8`）。
     > ⇒ "认两种容器"这条纪律要**按形状列全**：保序对象 / `map` / `[]map` / `[]any` 都出现过。
<a id="117"></a>
117. **参考实现里的"死条目"也要照抄**（同批，常量表）：`reuse._BUILD_FILES` 里写的是
      `"Cargo.toml"`（**大写 C**），而查表前 `name = entry.name.lower()` —— 这一条
      **永远不命中**（Rust 项目的 `Cargo.toml` 不被当"构建清单"）。Go 侧第一版"顺手修好"成
      `cargo.toml` → `constants` 段当场红（金标里连这个死条目都冻着）。
      教训：**常量表是契约**（第 103 条的第二次）；"看起来是 bug"不构成改它的理由 ——
      先问"用户可见行为会不会变"，再决定是改它还是登记它。
<a id="118"></a>
118. **同一道闸门在不同调用点，正确处置可以相反**（同批，`prepare_project` 的复用分支）：
      `same_origin` 要真跑 `git -C <dest> rev-parse`；闸门关着时把它折进参考实现那条
      "不是 git 仓库"的既有分支（像 P2 第十七块的 `head_commit` 那样），会让用户看到
      "该目录已存在且非空：git 项目要克隆到空目录/新目录，请换个目录"—— **一个假结论**，
      而且直接拒绝。修法：那一处**进门第一步**查闸门、回 `ErrReuseGateClosed`（点名闸门 +
      "关着时不猜"）。而 `head_commit` 那处**继续折进既有分支**（它只是附加信息）。
      教训：**判据是"折进去之后用户看到的是不是假结论"**，不是"闸门一律怎么处理"。
<a id="119"></a>
119. **"同一道闸门挂多层"要有一条常量相等守卫**（同批）：子进程闸门现在挂三处
      （`internal/intake` 的 `systemRunner`、`internal/compose` 的 `systemRun`、
      `internal/reuse` 的 `systemRunner`），三处各有一份环境变量名常量 —— 改一处忘一处
      就会出现"开了一个闸门、另一个还在挡"的怪现象（而且很难查：两层都"正常工作"）。
      修法：装配守卫里加一条三处字符串相等的断言（一行，永久有效）。
      教训：**重复的常量要么收口、要么加守卫**，别指望"下次记得改"。
<a id="120"></a>
120. **"调用次数"本身是契约 —— 别顺手复用一次求值结果**（P2 第十九块，
       `packaging.find_engine_bundle` 那组金标当场抓住）：参考实现里 `Path.cwd()` 写了
       **三次**（glob 的基、`Path.cwd() / "dist" / "engine.zip"`、`Path.cwd() / "dist" / "engine"`），
       而 Go 侧第一版很自然地写成 `workDir := d.Cwd()` 复用一次 → `calls` 里少了两笔，
       五条用例一起红。同一族还有 `_ports_from_ss` / `_windows_listener_ports` 里对
       `winhost.native_windows()` 的两次调用、`_proxy_env` 的短路。
       教训：**`calls` 是"读了哪些机器"的清单，读几次就是几次** —— "省一次求值"是**改行为**；
       反过来，把 `calls` 当执行流水账（记录纯计算）也是错的（第 83 条）。
<a id="121"></a>
121. **`re.split` 的捕获组要自己补，Go 的 `Split` 不给**（同批，`sandbox.analyzer`）：
       参考实现用 `_COMPOUND.split(command)`（模式里有一个捕获组）拿到
       `[段, 分隔符, 段, …]`，Go 的 `regexp.Split` **只给段**。第一版直接用 `Split`
       会静默丢掉"分隔符"这一档，`_split_segments` 的过滤条件（`part in ("&&","||",...)`）
       再也命中不了 —— 复合命令的切分会与参考实现不一样（而单段命令一切正常）。
       修法：用 `FindAllStringSubmatchIndex` 自己拼（`[last:loc[0]]` + `group1` + 尾部）。
       教训：**"标准库同名函数"不等于"同语义"**，`re` 与 `regexp` 的差异要逐条列一遍
       （同族：`pattern.match` vs `MatchString` 的**锚定**差别 —— 那一处也当场红过）。
<a id="122"></a>
122. **"多层 pathlib 代数"会在第三份拷贝出现时开始漂移**（同批，一次设计上的**已知欠账**）：
       宿主路径词法（`str(Path(p))` / `.name` / `.parents` / `.is_relative_to`）本轮被写了
       **三份**：`internal/intake` 一份（P2 第十七块）、`internal/sandbox` 一份（本轮）、
       `internal/packaging` 用 `filepath.Clean` + `filepath.Dir` 凑了第三份。
       三份的**口径差**已经能列出来（`..` 保不保留、双前导斜杠当不当 drive、
       Windows 上比不比大小写），而且**各自只被自己那一域的金标盯着**。
       本轮把它们如实登记进 §12.18，**没有**在同一个提交里收口（那会同时动三个域的金标）；
       下一轮若再出现第四处，**先收口到 `internal/hostpath` 再写新代码**。
       教训：**"照抄一份"的代价是隐性的** —— 它不违反任何一条当下的判据，只在**下一次**
       有人比较两份时暴露；所以要么当轮收口，要么当轮登记（别装作没有）。
<a id="123"></a>
123. **验收程序自己造的样例路径也要按平台造（真机验收抓到的一次"假红"）**（同批）：
       `3.4 项目根之外的绝对路径 → 至少 T2` 那条判据，样例是第一版用
       `filepath.Join("/", "etc", "hosts")` 拼的 —— 在 Windows 上那是 `\etc\hosts`，
       而**没有盘符的 rooted 路径在 Windows 上不是绝对路径**（`Path.is_absolute()` 给 False，
       Python 与 Go 一致），于是"升档"这条判据根本没被走到：Linux 绿、Windows 红，
       而**两边实现都是对的**。修法：样例按平台造（Windows 用 `C:\…`，POSIX 用 `/…`）。
       教训：这是第 76/116 条（"验收程序的助手假设容器/形状只有一种"）的**第八次同族**，
       而且是最隐蔽的一次 —— 假红与真红一样贵，但假红会让人去改**正确的**代码。
<a id="124"></a>
124. **同一条"注入面"要有一条用例真的喂进敏感值，否则掩码等于没测**（同批）：
       `envfp` 域的全部输入都是**编造**的假值（假 platform / 假路径），于是那条
       "把 home / 用户名 / 主机名换掉"的掩码**一次都没被用过** —— 掩码代码删掉，
       金标照样绿（因为假值里根本没有真 home）。修法是加一条用例：regen 把
       `<LIVE_HOME>` 占位符换成**跑 regen 这台机器**的真 home 再喂进去，
       于是掩码坏了 → 真 home 进 expected.json → 收尾自查当场抛（反证 P4 就是这一处）。
       Go 侧那条用例也要**换同一个值**再**施加同一套掩码**（两边比的是"掩码之后"的文本）。
       教训：**"有掩码代码"与"掩码被验证过"是两件事** —— 判据要有一条用例把真值喂进去。

<a id="125"></a>
125. **`str(x)` 不是"JSON 表示"—— 差一步就把整条判定链打偏**（P2 第二十块，实测）：
     参考实现把 `argv` 的每个元素 `str(a)` 化（`["cmd","/c","dir"]` → `cmd` / `/c` / `dir`），
      我第一版顺手用了 `pyjson.CanonicalString` —— 它给字符串**加引号**，于是 argv 变成
      `"cmd"` / `"/c"` / `"dir"`。后果不是"输出里多了引号"，而是 **`sandbox.analyzer` 的正则
      一条都不命中**：`docker compose up -d` 从 T1 掉成"未知命令 T2"、`sudo rm -rf /` **不再被
      拒**、`rm -rf build` 不再是 T3 —— **20 多条金标一起红**，而且红的样子像"策略错了"。
      教训：**Python 的 `str()` / `repr()` / JSON 是三套文本口径**，Go 侧要各有一个显式函数
      （`pyStr` / `pytext.Repr` / `CanonicalString`），"看起来等价"的那个会把**判定**打偏，
      而不只是把文案打偏。
<a id="126"></a>
126. **键序会在"写金标"这一步被抹掉**（同批，第 107 条的同族第二次，但这次在**写侧**）：
      13 个工具的 schema 是**给 LLM 的契约**，`{"type":…,"function":{…}}` 的键序也是它的一部分。
      我写了一条 `TestDefaultSchemasKeepKeyOrder` 去比 `expected.json` —— 全红：`regen.py` 的
      `render()` 用的是 `json.dumps(..., sort_keys=True)`，**对象键序在金标文件里早就没了**
      （比的是"排过序的键序 vs Go 的键序"）。
      修法：把键序**编码成数组里的字符串**（`"order": [[["type","function"],["name",…]]]`）——
      数组顺序不会被 `sort_keys` 动。
      教训：第 107 条说的是"`CanonicalString` 在**比**的时候抹平键序"，这一条说的是
      "**金标文件本身**就已经抹平了" —— 顺序类契约要冻，必须选一种**不依赖对象键序**的编码。
<a id="127"></a>
127. **`or` 的假值语义会吃掉一整档取值**（同批，实测两处）：参考实现里
      `args.get("body_chars") or 400`（**设了 `0` → 实际用 400**）、
      `args.get("argv") or args.get("command")`（**空数组算"没给"** → 走 command 分支）。
      Go 侧第一版用"取到就用"（`argInt(args,"body_chars",400)`）→
      ① `http_no_body` 那条用例：我以为它"不读 body"，金标里却是 `http_read: 401`；
      ② `exec_argv_empty` 的文案是"需要 argv（数组）或 command（字符串）"而不是"argv 为空"。
      `float(args.get("timeout_s") or 10)` 同族（0 → 10）。修法：Go 侧显式写 `if x == 0 { x = 默认 }`
      与 `isFalsy()`，**别指望零值语义相同**。
      教训：**Python 的 `or` 是"假值表"，不是"有没有这个键"** —— 逐条问"这个参数取 0 / "" / [] 时
      参考实现走哪一支"。
<a id="128"></a>
128. **收口时最危险的是"顺手换一个等价函数"**（同批，`internal/hostpath`）：
      把 `internal/sandbox` 的 `hostPathStr` 搬进新包时，我把
      `os.IsPathSeparator(uint8(r))` 写成了 `r == '/' || r == '\\'` —— 在 **POSIX 上前者是
      "只有 `/`"**，于是 `Path("a\\b")`（POSIX 下是**一个**分量）被切成两段。三域金标当时全绿
      （没有那条用例），是**收口时把两份实现逐字对照**才发现的。
      教训：收口的第一动作是**逐字并排读两份实现**，而不是"看着一样就简化"；
      路径分隔符、大小写、`..` 这三处尤其容易"顺手"。
<a id="129"></a>
129. **反证脚本的注入必须"可编译且绝不接触真实原语"**（同批，一次险些踩雷）：
      "闸门被绕开"那一处的自然写法是把 `if GateClosedSubprocess(getenv)` 删掉 ——
      可那会让 `TestGateClosedNeverStartsProcessOrConnects` **真的去跑** `docker compose logs`
      （本机明令禁止：interop 会拉起 Docker Desktop 并把 DSH Desktop 断网）。
      改成"把落痕哨兵挪到闸门**之前**"：哨兵计数失真（测试照样红：`ExternalCalls()` 不再是 0），
      而**一个进程都不起**。
      教训：**注入缺陷也是"执行代码"** —— 反证里的每一处都要问一句
      "跑起来之后，它会不会真的碰到机器/网络"，答案必须是"不会"。
<a id="130"></a>
130. **用例的每个输入字段都要走同一套展开/掩码**（同批，第 76/116/123 条的同族**第九次**）：
      http 那条用例的 body 我用了长文本的紧凑写法 `[["p",500]]`，而 `regen` 的 **HTTP 假件**
      没走 `parts()` 展开 → 金标里冻的是 **Python 列表的 repr**（`[['p', 500]]`），
      而 Go 侧按"500 个 p"比 → 看起来像 Go 错（其实是假红）。
      教训：**新增一种"紧凑输入写法"时，要把所有消费它的假件都过一遍** ——
      同族已经九次了，形态从"容器假设"到"展开不一致"各不相同，唯一不变的是
      **假红与真红一样贵**。
<a id="131"></a>
131. **自检器的"键名撞车"会让它失明 —— 而且伪装成"别的域红"**（P2 第二十一块，实测）：
      `tools/regen.py` 的 `_snapshot()` 是**一张 dict**：`pathlib.Path.resolve` 与
      `toolchain.resolve` 本来是两个不同的模块级名字，我给后者也写了键名 `"resolve"` ——
      Python 字典**静默去重**（只剩后一个），于是：
      ① 还原时 `pathlib.Path.resolve = saved["resolve"]` 把**工具链假件**装到了 `pathlib` 上；
      ② `_assert_restored()` 比的是**同一张表**（键集与身份都对得上）→ **它一声不响**；
      ③ 警报来自别处：`pytest` 里排在后面的 `verify` / `winhost` / `yaml` **三个域红**，
      而 `regen --check`（每域一个独立进程）**全绿** —— 红的样子完全不像"泄漏"。
      修法：`_snapshot()` 改用显式 `put()`（撞车当场抛），自检器再加一条"键集必须一致"。
      教训：**自检器自己也要有判据** —— 它比"表对不对"，而"表有没有被静默压缩"是另一件事；
      同族的读法：**先问"这个漏还原为什么只让别的域红了"**，别急着去改那个"红了的域"。
<a id="132"></a>
132. **注释不是契约：参考实现里"看着宽松"的判据可能根本走不到**（同批，`_http_status`）：
      `verify/dockerfile` 的注释写着"401/404/3xx = 服务在响应（算活）"，代码却是
      `if status.startswith("失败") or "HTTP 5" in status` —— 而 `_http_status` 用的是
      **CPython 默认 opener**：`HTTPRedirectHandler.http_error_302` 在没有 `location` 时
      `return None`，落到 `HTTPDefaultErrorHandler.http_error_default` → **抛 `HTTPError`**
      （读的是本机 `/usr/lib/python3.10/urllib/request.py:691,642`）。
      于是 3xx/4xx/5xx **永远**回 `失败: http:HTTPError`，注释里那条"算活"是**死分支**。
      修法：假 opener 照这个语义实现（`status >= 300` 抛 `HTTPError`），Go 侧生产原语
      （`net/http` 把 4xx 当**正常响应**）也显式折成 `PyNetError{Name:"HTTPError"}`。
      教训：**判据要读代码 + 读它调用的那个库**；"注释说的"与"代码做的"不一样时，
      **代码是契约**（这一条会让"看起来更合理"的那版实现直接判错）。
<a id="133"></a>
133. **测试自己搭的桶不算桶**（同批，`internal/tools` 金标）：
      `tools/defaults.go` 里 4 个工具的处理器换成了真实现，可 `golden_test.go` 原来
      自己 `NewToolRegistry()` + 硬编码处理器 → 反证⑧b（把 `env_plan` 换回未迁移桩）
      **照样绿**（"已迁但桶里没有"这条根本没被发现）。
      修法：金标重放改用**真的** `tools.DefaultRegistry()`（先 `registry.Get` 断言在册，
      再用 `registry.Execute` 走真处理器）。
      教训：凡是"注册表 / 工厂 / 分派表"这类东西，测试要重放**生产那一份** ——
      否则测的是"测试自己的那张表"，而缺陷正好可以藏在两者的差里。
<a id="134"></a>
134. **跨包的源码守卫只有全量 `go test ./...` 才看得见**（同批，一次真实的红）：
      `internal/verify` 与 `internal/k8senv` 的第一版各自 `exec.CommandContext(...)` 起子进程
      —— 编译绿、`go vet` 绿、`go build` 绿、**本包单测也绿**；红的是
      `internal/proc` 里那条**扫描全树**的守卫 `TestNoBareExecOutsideProcPackage`
      （"子进程只能从 `internal/proc` 起"：容错解码 + 隐藏控制台 + 超时 + 杀子进程只有一处实现）。
      修法：两个新包都改走 `proc.RunText`（并把 `os/exec` 换成 `shellenv.LookPath`）。
      教训：**新增一层"读机器"的原语前，先 grep 有没有"只能从某包起"的源码守卫**；
      "本包绿"从来不等于"没违反架构约束"。

     > **同族续记（第十二批 · W 轨，2026-09-22）**：**新写的文件也照样被点名** ——
     > W 轨的 `acceptance/65/main.go` 第一版裸用 `exec.Command`，`go test ./internal/proc`
     > 当场红；修法照旧：子进程一律走 `internal/proc.RunText`（顺带白拿容错解码 + Windows
     > 隐藏控制台 + 超时），要例外就写**紧邻** `exec.Command` 的 `//proc-allow-exec: <理由>`。
     > 同批 W 轨报的另一处（`acceptance/61/main.go`，S 轨）**合并轮复核时已不成立**：
     > 该文件现在没有裸 `exec.Command`，只剩 `:374-375` 的一行说明注释（S 已改）——
     > 这本身就是第 **212** 条"报告 ≠ 实测"的又一次现形。
     > ⇒ 提醒的落点：**加新验收程序时第一件事就是 grep 这条守卫**，不是等它红。
<a id="135"></a>
135. **`json.Number` 漏一档不是"少一个分支"，是"整段静默不生效"**（P2 第二十二块，实测）：
      `pyjson.Decode` 为保精度把数字一律解成 `json.Number`（第 3 条），而 `_sync_meta_ports`
      的端口翻译在 Go 侧写成了 `switch value.(type) { case int / int64 / float64 / string:
      …; default: return }` —— **数字全是 `json.Number`**，于是每一次端口同步都走了
      `default: return`：**不写盘、不报错、返回值也不变**（用户看到的是"端口改了但
      `.deployfix-scaffold.json` 还是老端口"）。
      参考实现里 `int(p)` 对**任何**数字都成立，所以这不是"少一个 case"，是**一条判据整段消失**。
      教训：**凡是从 JSON 进来的数字，第一时间问一句"它是什么类型"**；
      Go 侧数字有四种口径（`int`/`int64`/`float64`/`json.Number`），
      而"漏一档"在这类 `switch` 里的表现形式是**静默成功**，不是编译错。
<a id="136"></a>
136. **假件记录的"调用选项"本身就是契约 —— 没有对应物就照参考实现写死**（同批，实测）：
      `_probe_ollama` 调的是 `httpx.get(url, timeout=2.0, trust_env=False)`
      （**显式忽略宿主代理**）。Go 侧的生产原语是 `http.Transport{Proxy: nil}` ——
      "没有 `trust_env` 这个参数"，我第一版就让假件记 `trust_env: true`（"Go 侧不传"的意思）。
      于是金标里冻住的是**假件的假设**，而不是参考实现的选择；等将来有人给生产原语接上
      宿主代理，这一维**不会红**。
      教训：注入面里"Go 没有对应物"的那一半，假件要**照参考实现写死**（这里是 `False`）——
      **假件不是"随便记一个"的地方**（同族：第 130 条的第十次）。
<a id="137"></a>
137. **复刻 `sorted()` 的那一层不能是假件**（同批，一次真实的"契约恒等"）：
      `_check_files` 的契约是 `sorted(Path(root).rglob("*.sh"))[:50]` —— **排序与上限都在契约里**。
      我第一版把排序写进了 `FS.GlobSH`（生产实现），而金标重放走的是**假件**：
      假件返回什么顺序，`CheckFiles` 就按什么顺序处理，于是"排序"这一维**在 Go 侧恒等**
      （把 `sorted()` 删掉也不会红）。
      修法：排序挪进 `CheckFiles`（= 复刻 `sorted()` 的那一层），`FS.GlobSH` 只负责
      "枚举到哪些文件"（顺序不是契约）。
      教训：**契约里的每一个变换，都要放在"被测代码"那一侧**；放在假件里等于把它从契约里删掉
      （与第 133 条"测试自己搭的桶不算桶"同族）。
<a id="138"></a>
138. **参考实现里的"函数参数"与"模块级原语"是两条缝，不能合成一条**（同批，设计层面）：
      `_check_llm(config, prober, env_key)` 用的是**参数** `prober`，而 `run_selfcheck` 的默认是
      `_probe_ollama`（内部才 `import httpx`）。Go 侧第一版只留了 `ProbeLLM`（裸 HTTP）：
      于是金标里 `_check_llm` 那一组记的是 `{"prober": "http://127.0.0.1:11434"}`，
      而 Go 记的是 `{"httpx_get": ["…/models", 2, false]}` —— **"探了哪个地址"与"发了哪个请求"
      被混成了一张表**（粒度不同，两边的 `calls` 永远对不上）。
      修法：`Deps` 里两条缝都留（`ProbeLLM` = 裸 HTTP 原语，`Prober` = `_probe_ollama` 形状）。
      教训：**参考实现"把什么当参数传进来"，就是一条缝** —— 它标记的是
      "这一层愿意被替换到多细"（第 71 条"注入面由缓存开关决定"的另一面）。
<a id="139"></a>
139. **闸门关着时的"没探到"会流进参考实现的既有分支 —— 而且这一次要换**两处**原语**（同批）：
      `run_selfcheck` 把**自己的 runner** 传进 `container_env.probe(runner=…)`，
      而 `internal/containerenv` 的 `ProbeWSL` 用的是 `deps.Run`（**不是** `options.Runner`）——
      只换 `ProbeOptions.Runner` 的话，`wsl -l -q` 会**绕过闸门**在真机上跑（Windows 上就是
      一个真子进程）。装配里必须 `deps.Run = 注入的 runner` **并且** `ProbeOptions.Runner`
      也给它（两个都换）。
      同时业务层要在**进门第一步**问 `GateClosedSubprocess(GateEnv)`：否则探不到 → `daemon_ok=false`
      → 落进参考实现那条"守护进程不可达"的 BLOCK，用户看到的会是**没量过的结论**（第 82 条同族）。
      教训：**"闸门挂在生产原语上"要连"这个原语被哪几个字段持有"一起查**（第 108 条的补丁）。
<a id="140"></a>
140. **同一份代码里"存在"有两种语义：`exists()` 与 `is_file()`**（同批，注入面按最细的划）：
      `_needs_linux_containers` 判的是 `Path(compose_path).exists()`（**目录也算**），
      而 `_remap_compose_port` 的入口判的是 `is_file()`。Go 侧的 `FS` 第一版只有 `IsFile` ——
      于是"compose_path 指向一个目录"这一档判据分叉（金标里那条用例会红）。
      教训：**注入面按被用到的**最细**语义划**（`Exists` 与 `IsFile` 两条都留）；
      "差不多的接口"会把一整档输入悄悄吃掉（与第 127 条"`or` 的假值语义"同族）。

<a id="sec5"></a>
<a id="141"></a>
141. **`except Exception` 的兜底会把"regen 自己写错"伪装成"参考实现抛异常"**（P2 第二十三块，实测）：
      `run_case` 里那句"异常分支只冻类名"（`except Exception: result = {"error": "<EXC>"}`）
      本来是**脱敏**手段，可它同时是一个**异常汇聚点** —— 我在 `parse_simple_kv` 组里写了
      `list(D._parse_simple_kv(raw))`（**dict 的默认迭代是键**，应当是 `.items()`），
      于是 `for k, v in pairs` 去解包一个 21 字符的字符串 → `ValueError`。
      结果：**那一组 12 条用例整组冻成了 `{"error": "<EXC>"}`**，而 Go 侧（写对了的实现）
      在报告里看起来像"Go 少了一整组结果"。
      教训：**`<EXC>` 掩码会把"参考侧自己崩了"与"参考实现真的抛了这个异常"压成同一个形状**
      —— 跑完 regen 要**扫一眼有没有哪个组整组是 `<EXC>`**（那通常是 regen 的 bug，不是契约）；
      同族：`list(dict)` vs `list(dict.items())` 差的是**值那一整维**，
      而它的表现形式是"整个组一起消失"。
<a id="142"></a>
142. **"字节形状"这一类契约有三处不看源码就会写错的地方**（同批，`pyyaml_dump.go`，实测两处）：
      参考实现 `yaml.safe_dump` 的产物：
      ① **文档末尾恒有一个换行**（`expect_document_end` 里那句 `write_indent()`）——
        少了它，每个产物差**一个字节**，十几条逐字节比较全红；
      ② **折行的缩进 = "值所在映射"的缩进 +2**，不是"与键对齐"：`write_plain` 折行调的是
        `write_indent()`，用的是**当前 `self.indent`**（嵌套映射里已 +2），
        所以 `      MYSQL_DATABASE: aaaa…` 的续行是 **8** 个空格；
      ③ **空容器走 flow 形状**（`services: {}`）：一条依赖都没有与有一条的产物**形状完全不同**
        （`check_empty_mapping`），"`{}` 是空字典的普通写法"这个直觉在这里正好对上，但顺序反了。
      教训：这一类契约（**序列化产物的字节**）必须**先读那个库的 emitter 源码**再动手 ——
      拿"看着一样的 YAML"当交付，用户 `git commit` 进去的就是另一个文件。
<a id="143"></a>
143. **验收程序的"逐条对账"要连金标 `calls` 里的路径一起按平台换**（同批，Windows 原生实测）：
      `acceptance/p223` 在 Linux 上全绿、到 Windows 上 5 条假红：金标的 `run` argv 是
      `["docker","compose","-f","/proj/deployfix-deps.yml","up","-d"]`，而 Windows 上
      `deps.ComposePathFor("C:\\proj")` 是 `C:\proj\deployfix-deps.yml` ——
      验收程序自己造的假件按 argv 拼串查表，于是就查不中（`rc=0` 兜底 → 走了"成功但等待超时"那条路）。
      这是 §10.4 第 123 条("验收程序自己造的样例路径也要按平台造")的**新形态**：
      上一次是"样例路径进了**输入**"，这一次是"样例路径进了**期望值**"——
      **对账的两侧都要换**（输入侧 + 金标 `calls` 侧）。
      教训：**路径一旦出现在金标的 `calls` 里，"逐条对账"就必须先做平台替换**；
      判据是"这条断言在另一平台上还说得通吗"，而不是"Linux 上绿了就行"。
<a id="144"></a>
144. **从产物里抽"表"的断言要落在结构位置上，不是"长得像"**（同批，实测）：
      `acceptance/p223` 的"端口递增表"第一版只认"缩进 + 以 `- ` 开头 + 含冒号"，
      于是 `healthcheck.test` 里的 `- localhost:9092`、`- http://…/_cluster/health`
      **全被当成端口映射**混进表里（探测命令里当然有冒号），而这张表是要与金标逐条比的。
      修法：判据落在**结构位置**上（"`ports:` 键下面、缩进 4 的那些 `- `"），
      `healthcheck.test` 在缩进 6 所以天然出局。
      教训：**断言里的"提取器"自己就是判据**——它松一格，红的东西会变成绿的（或反过来）；
      抽表时先问"我要的是**这个键下面**的东西，还是**所有长得像**的东西"。
<a id="145"></a>
145. **金标取值助手要先判 nil —— 否则崩溃会掩盖真正的诊断**（同批，实测一次 panic）：
      `acceptance/p223` 里我按 `"sb_" + kind` 拼用例 id 去查金标，可 `cases.json` 里的 id 是
      `sb_mysql_defaults` / `sb_redis_no_environment` / … —— 一个都没命中，
      而 `golden.Value(nil, "cases")` 直接 **segfault**（`pyjson.Object.Get` 不判 nil 接收者）。
      崩栈把我引向"金标装载"那条线，真正的毛病（**id 对不上**）要翻两层才看得到。
      修法：取值助手先判 nil（返回 nil，由调用方报"金标缺失"），并改成**遍历 `fn == "service_block"`
      的用例**而不是拼 id。
      教训：**"拼 id 去查表"这种写法要配一条"一个都没命中"的判据**（这里是 `missing` 列表）；
      否则"查不到"与"值是 nil"在下游长得一模一样。

<a id="146"></a>
146. **写面与读面在同一张表上：假件要"只记 Go 侧也会执行的那一半"**（P2 第二十四块，设计层面）：
      参考实现的 `KBStore.__init__` / `BM25Index.__init__` 会 `CREATE TABLE` + `_migrate_legacy_fts`
      + `commit()`，`db_path.parent.mkdir()` 还会**真建目录**；而 Go 侧这一层**只读**（写面根本没迁）。
      第一版我把 `calls` 在"构造完之后清一次" —— 结果连**构造期的真契约**（连接的 DSN、
      向量后端的构造调用）一起丢掉了（金标里 `vector_store` 那一维直接消失）。
      修法：**按语句分类** —— DDL / 迁移探测 / `commit` / `mkdir` **不记**（Go 侧没有这一半），
      查询与 `connect` **照记**。
      教训：**假件的粒度不是"按调用点"，是"按两侧都存在的那一半"**；
      "清空 calls"这种一刀切会把契约里最有价值的那几行一起洗掉（与第 137 条同族）。
<a id="147"></a>
147. **`h.get(k, 默认值)` 与 `h.get(k) or 默认值` 是两档不同的输出**（同批，实测一次假红）：
      `_kb_search` 里相邻三行的取值口径**不一样**：`title = (h.get("title") or "")[:90]`、
      `snippet = (h.get("text") or "").replace(...)`（None → 空串），
      而 `f"- {title} | {h.get('url', '')} | …"`（**没有** `or`）→ 键在、值是 `None` 时
      Python 打印的是字符串 `None`。Go 侧第一版三处都按"or"口径写成空串 →
      金标 `kb_hits_render` 红（`| None |` vs `|  |`）。
      教训：**照抄一段拼字符串的代码要逐字符看**，不要"统一处理"——
      同一个 dict 上相邻两行的取值口径可以不同（第 127 条"`or` 的假值语义"的同族，第三次）。
<a id="148"></a>
148. **"值 → 文本"这一层要显式分档，否则文案会悄悄变形**（同批，设计层面）：
      `f"score={h.get('score')}"` 走的是 Python 的 `str()`：int `5` → `"5"`、
      float `5.0` → `"5.0"`、`None` → `"None"`。Go 侧从 JSON 进来的是 `json.Number`
      （第 135 条同一个坑的另一面）：不带"整数分支"就会打成空串或 `"5.0"` 里错的那一个。
      修法：`pyScoreText` 先判 `pyjson.IntLiteral`（整数原样输出），再回落 `FormatFloat`。
      教训：**第 135 条是"漏一档 = 整段静默不生效"，这一条是"漏一档 = 文案悄悄变形"** ——
      同一个 `switch value.(type)` 的坑，一个伤判据、一个伤用户可见文本。
<a id="149"></a>
149. **"为了安全而引入的差异"要收在生产原语里，否则它会污染整层契约**（同批，设计层面）：
      参考实现 `sqlite3.connect(db_path)` 传**裸路径**（而且连接是**可写**的 —— 它要建表落案例）；
      Go 侧这一层必须只读（`file:…?mode=ro`）。第一版想在业务层就把 DSN 拼好 →
      金标 `opens` 里记的 DSN 与参考实现不同，整批用例都要登记差异。
      修法：业务层照参考实现传**裸路径**，转换放进**生产原语** `ReadOnlyDSN` ——
      金标逐字对上，而"只读"由 `TestReadOnlyDSNAndWritesRejected` 与真机验收在**真 sqlite** 上钉
      （`CREATE TABLE` 必须被拒 + 跑完 sha256 未变）。
      教训：**安全差异要收在"只有生产实现才有的那一层"**；放在业务层等于把差异写进契约。
<a id="150"></a>
150. **`urllib.parse.quote` 不是 `url.QueryEscape`**（同批，实测一次"看着等价"）：
      前者默认 `safe='/'`（`/` 保留、空格 → `%20`、大写十六进制），后者把 `/` 编成 `%2F`、
      空格编成 `+`。这条 URL **逐字进金标**（也决定 GitHub 怎么解释 `repo:owner/name`）。
      教训：**跨语言拼"会进契约的字符串"时，先找 Python 那个函数的确切语义**（`quote(safe='/')`）
      再动手；`QueryEscape` / `PathEscape` / `encodeURIComponent` 三个"差不多"里没有一个是它
      （同族：第 103 条"正则语义等价"、第 117 条"大写死条目"）。
<a id="151"></a>
151. **阴性对照第七次实测：漏还原只有自检器看得见**（同批，实测）：
      漏还原 `deployfix.kb.search.os`（`KS.os`）之后，`regen.py --check` 直接抛
      `AssertionError: regen 没有还原这些模块级名字：search_os`；
      而**同一个泄漏 + 关掉 `_assert_restored()`** → `--check` 照样打印
      "金标与参考实现一致（1 个文件）"、`pytest tests/test_go_golden.py` 也全绿 ⇒
      **`_assert_restored()` 是唯一警报**（与第 106 / 112 / 115 条同族，第七次同一结论）。
      教训不变：**凡是"注入成对还原"的地方自检器不能省**；
      反证的证据里必须包含这一组"关掉自检器 ⇒ 全绿"的对照，否则"还原写对了"这件事没被量过。

<a id="152"></a>
152. **金标的"放行桶"同时是"不执行桶"**（P3 第一块，反证第 ⑥ 处实测）：
      `TestGoldenHTTP` 的 `switch` 是"在桶里 → 发请求并比对 / 在 `notYet` 里 → **什么都不做**"。
      于是"把一条已经接线的用例从 `exactCases` 里删掉"（= 登记成"已迁"却不在桶里）的后果
      **不是"少比一条"**：那条请求根本不发，**后面的用例跟着红**（`connections_create` 没了 →
      `connections_patch` 回 400「修改失败」、`connections_delete` 回 404），
      而真正的诊断（"端点悄悄腐烂了"）排在最后，被几条不相干的失败淹没。
      教训：**读这类守卫的日志要从不相关的失败往回读**（最后一条往往才是根因）；
      另一半是设计层面的 —— 一个既"放行"又"不执行"的桶本身就是陷阱，
      新接线的端点**必须挪进桶**，`notYet` 只该放"明确不接线 + 原因"。

<a id="153"></a>
153. **"活流"也能冻成有限帧序列 —— 只要它是"排空 + done 就 break"的有限形态**（同批，实测）：
      三条 SSE 都是 `while index >= len(queue) and not done: wait()` → `if done and index >= len(queue): break`。
      所以只要在**打请求之前**把队列/缓冲填好并置 `done=True`（真 `SessionWorker` / `ProgressJob` /
      `_RemoteBridge` 对象，不启动线程），`TestClient` 就毫秒级拿到**完整帧序列**：
      既不违反"不真跑自检 / 不真连远端"（第 55 条），又比"整段 sha256"强得多
      （摘要看不出帧形状哪儿变了 —— 反证 ① 只改了一个空格，8 条 `sse_*` 用例全红）。
      教训：**"冻不住"往往不是因为它无限，而是因为没人去找它的终止条件**；
      找终止条件的收益是"活流的一整层契约进了逐条对账"。

<a id="154"></a>
154. **`if seq and seq <= after` 里的假值语义会漏掉一整档游标**（同批，设计层面）：
      远端桥的补发过滤写的是 `if seq and seq <= after: continue` ——
      **`seq=0` 的事件永远不参与过滤**（`?after=1` 时照样补发，反证/金标各钉一次）。
      Go 侧写成 `if seq <= after` 就少一档，而它在真机上表现为"重连后事件重复"（很难归因）。
      这是第 127 条（`or` 的假值语义）的**第三次同族**，但藏得更深：它不在文案里，
      而在**游标过滤**里。教训：**凡是从 JSON 取出来的标量参与比较，先问"0/空串算不算值"**。

<a id="155"></a>
155. **`text/event-stream` 的 JSON 用 Python 默认分隔符，不是 HTTP 响应体的紧凑分隔符**（同批）：
      同一份 `web/app.py` 里两套 `json.dumps`：HTTP 响应体走 Starlette 的 `separators=(",", ":")`，
      而 SSE 帧走 `json.dumps(item, ensure_ascii=False)` 的**默认**（`, ` / `: `）。
      Go 侧对应 `pyjson.SerializeCompact` 与 `pyjson.Serialize` —— **用错哪一个，帧就逐字节不同**
      （第 77 条的姊妹条，方向相反）。
      教训：**"同一个库的两种写法"要在调用点各写一行注释点名**，否则下一个人只会记得"用的是 pyjson"。

<a id="156"></a>
156. **"模块迁了"不等于"它的每个路由体胶水都迁了"**（同批，装配层面）：
      `internal/secrets` 迁了权限收紧与 OS 凭据库，但 `web/app.py::_import_private_key`
      （清洗文件名 + 落 `~/.deployfix/keys/` + 复查权限）与 `_store_secret` 是**路由体胶水**，
      它们没有"模块"可迁。Go 侧的处理：`ConnectionsWiring.Require()` 把这四条缝**逐项点名**
      （`Deps` / `Run` / `GateEnv` / `ImportPrivateKey` / `StoreSecret`），
      `SystemConnections` 给生产实现 —— 缺一个就 panic，而不是"登记成功但密码只写进内存"。
      教训：**缝要按"这个路由体用到了什么"划，不是按包名划**；包迁完了照样可能有胶水没家。

<a id="157"></a>
157. **测鉴权要选对路径族 —— 拿遗留路径测"必须 401"会得到 200**（同批，测试自己的坑）：
      `/api/selfcheck/*` 与 `/api/sessions/*` **不在 v1 中间件范围内**（金标
      `sessions_without_token` 钉过这条契约）。第一版鉴权测试拿 `/api/selfcheck/{id}/events`
      断言"无 token → 401"，实测回 200 —— 看上去像"鉴权失效"，其实是**选错了路径族**。
      修法：v1 面的断言全部改用 `/api/v1/remote/sessions/{id}/events`，
      并把"遗留路径不过中间件"另立一条**正向**断言（差异也是契约）。
      教训：**断言失败时先怀疑断言的输入，再怀疑被测代码**（与第 123 / 130 / 143 条同族）。

> **第 158–174 条是「三轨并行 + 合并轮」（P3 第二块 CLI / P4 第一块 release / P4 第二块 linux_package
> + 一次 `internal/settings` 修补）提出的新真教训，由合并轮**统一编号并去重**：
> `json.Number` 那一族被报过四次（第 64 / 135 / 148 条 + 本轮）⇒ **合并成第 158 条并升级为"开工前硬检查项"**
> （该族此后仍在第 173 / 178 条与本轮复现 ⇒ 第 158 条表头已更新为"**同族第 7 次复现**"）；
> "漏还原 + 关掉自检器 ⇒ `--check` 照样一致"被三条轨道各报一次 ⇒ **合并成第 163 条**。

<a id="158"></a>
158. **【开工前必看·硬检查项】"漏一档" = 静默失效 —— 同族第 7 次复现，靠"记住 §10.4"已经拦不住了**
      （P4 修补提交 `1cbe568`；合并第 64 / 135 / 148 条，此后又复现于第 173 / 178 条与本轮
      ——**同族第 7 次**）：
      这一族每次都是**同一个形状**，面已经数到第五个：① 真值判定漏 `json.Number` → `0` 被当成"有个值"（第 64 条）；
      ② `switch` 落 `default: return` → 整段静默不生效（第 135 条：端口同步**既不写盘也不报错**）；
      ③ "值 → 文本"漏分档 → 文案悄悄变形（第 148 条）；④ 本轮：`internal/settings.providersOf`
      只认 `[]any`，而真 `[[llm.providers]]`（**数组表**）被 `toml.Decode` 解成 `[]map[string]any`
      → 「当前值」整列**静默变空**、Rich 表宽 80→71，**并且** `NormalizeProviders` 拿不到旧值 ⇒
      v0.50.0 那条"空 `api_key` = 保持原值"的安全网**一起失效** ⇒ 用户在设置页保存一次就把已配好的
      密钥抹掉（"会毁数据"级别）。关键区分：**标量数组**（`[kb] github_repos` /
      `[mirror] container_registries`）仍是 `[]any` ⇒ **不是"到处都错"，只有数组表这一类**；
      ⑤ 本轮（P3 第四块 `internal/agent`）：**`json.Unmarshal` 默认把数字解成 `float64`** ——
      真机验收读回 `transcript.jsonl` 的 `t_ms` 再回写，`11` 会变成 `11.0`、`0` 会变成 `0.0`，
      **逐字节比对当场红**；必须 `decoder.UseNumber()`（`acceptance/34/main.go:816` 就地留了
      注释）。它与 ① 是**同一档**（"真解码器给什么形状，就得按什么形状用"），所以**不另开新条**。
      **为什么升级成硬检查项**：第 64 / 135 / 148 条都写在 §10.4 里，而它照样第四次发生
      （此后又有第 173 / 178 条与本轮）——
      说明"教训式记录"对这一族无效。**开工前逐项过（不是读一遍）**：
      · 这一层从哪儿取值？`pyjson.Decode` / `toml.Decode` / `json.Unmarshal` / HTTP body /
        金标装载 —— **入径形状不同**（`json.Unmarshal` 那一档还必须 `UseNumber`，见 ⑤）；
      · 取值的形状列全了吗？（`json.Number` / `int` / `int64` / `float64` / `[]any` /
        **`[]map[string]any`** / `map[string]any` / `*pyjson.Object`）—— 逐档写 `case`，
        **两条分支都不许删**（`1cbe568` 的注释原话）；
      · 有没有"值 → 文本"的助手？（`str()` 的 int/float/None 三档 + **容器的 repr**，见第 173 条）；
      · **回归走的是真解码器还是手写形状？** —— 这才是它长期没被发现的原因：`internal/settings`
        的金标喂的是**手写 JSON 形状**的假配置，两侧都"对"；只有真 `toml.Decode` 才解出
        `[]map[string]any`。修法 = 新增 `providers_toml_test.go`，三条判据**全部走真
        `config.ParseTOML`**（形状事实 + 用户可见的 `value` + 空 `api_key` 的密钥回退），
        并**反向**钉住"别删 `[]any` 那支"（同一内容换 JSON 形状 → 规范串逐字节相同）。
      教训：**"金标喂的形状"本身就是判据的一部分** —— 假件省掉的那一层，正是真机会踩的那一层；
      这一条与"金标冻不住真实解码器"是同一个洞（第 169 条同族）。

      **第 8 次复现（P4 第五块，这次是"功能红"）**：`pyInt` 少一档 ⇒ 金标里的 `42` / `10485760`
      静默变成 0 ⇒ `EstimatedSize` **整项消失**、结果 dict 的 `files` 变 0。金标是**字面量数字**
      （保精度，见 ①）⇒ 这一族**每写一个取值助手都要重走一遍**本条的清单。

<a id="159"></a>
159. **rich 复刻：`rstrip_end(size)` 比的是码位个数、不是格数**（P3 第二块，实测）：
      rich 的渲染链路是"先切、再 `rstrip_end`、再补、最后 `truncate`"，而 `rstrip_end(size)`
      按**码位个数**比较 —— 所以一条"码位没超、格数超了"的中文行**不会被削**，随后 `truncate`
      因为格数超了才加 `…`。金标 `help_top` 里 `replay` 那一行（`…（与 We…` + 次行 `回放同源）。`）
      是唯一的证据，第一版就是按"格数"写的。
      教训：**照抄一个排版库要顺着它的调用链逐段读**（"先 rstrip 再截"读起来天经地义，实测不是）。

<a id="160"></a>
160. **rich 复刻：列的默认 overflow 是 `ellipsis`，裸 `Text` 的默认是 `fold`**（同批，实测）：
      `Text.truncate` 默认 `fold`（硬裁/折行），而**列**（`Table` 的 cell）默认 `ellipsis`；
      `ellipsis` 下"没有空格的长串"**不折行、直接省略**（`divide_line(fold=false)` 不产生断点 →
      一行 → `set_cell_size(w-1) + "…"`）。金标里 `setup --yes` 的"不装任何东…"与 `tools list` 的
      `maven:3.9-eclipse-temur…` 都是这一条；而面板标题超宽是**硬裁**（不是 `…`）。
      教训：**同一个库的两条默认值要分开看**（"文本怎么截"与"表格单元怎么截"是两套）。

<a id="161"></a>
161. **金标的折行位置依赖"未掩码的输入长度"**（同批，实测）：
      `config set` 那条 `配置：<home>/config.toml｜备份：<home>/config.toml.bak` 在**未掩码**时是
      82 格 → rich 在 80 格处折行；掩码把 `<home>` 换成 `<TMP>` 之后，断点看着"莫名其妙"。
      所以重放必须造**同长度**的临时 home（`/tmp/df-cli-XXXXXXXX`，恒 20 字符），否则测的是
      "输入不同"。（Windows 上造不出 20 字符路径 ⇒ 那一条**如实 WARN**，只比首/末行。）
      教训：**掩码是输入变换，凡是"输入长度影响输出"的层，掩码后必须把长度补回去**
      （与第 123 / 143 条同族）。

<a id="162"></a>
162. **"未迁移"必须自己占一个退出码 —— 混用 1 / 2 会让脚本读成"做了但失败"**（同批，设计层面）：
      CLI 里"业务失败"是 1、"用法错误"是 2，而 Go 侧"这个命令还没做"用 **3**（并点名模块）。
      对用户与脚本，"这一步没做"和"做了但失败"含义相反：混用会让上游把"没做"当"失败"重试/告警。
      断言：`TestNotMigratedCommandsAreLoud` + 计数钩子（未迁移命令**一个注入点都不碰** ——
      "半跑"比"完全没跑"更危险）+ 真机验收 ②.3。
      教训：**"响亮登记"要连"进程退出码"一起定义**（只说 stderr 不够，脚本只看码）。

<a id="163"></a>
163. **阴性对照第九次实测：漏还原 + 关掉自检器 ⇒ `regen --check` 照样报"一致"**（本轮**三轨各复现一次，
      合并成一条**）：
      `_assert_restored()` 是"注入成对还原"的**唯一警报**：漏还原模块级名字时 `--check` 直接抛
      `AssertionError: regen 没有还原这些模块级名字：…`（CLI 轨道 1 组、P4 两条轨道各 1 组，本轮共 3 组）；
      而**同一个泄漏 + 关掉 `_assert_restored()`** → `--check` 照样打印"金标与参考实现一致"、
      `pytest tests/test_go_golden.py` 也全绿。
      **计数口径**：§10.4 的账在第 151 条记到"第七次"，P3 第一块是第八次；本轮三轨**并行发生、
      各自的计数不可比**（两条轨道都自记"第九次"）—— 按既有账，这一批是**第八次之后的三组**。
      教训不变（第 106 / 112 / 115 / 131 / 151 条同族）：**凡是"注入成对还原"的地方自检器不能省**，
      且反证证据里必须包含这组"关掉自检器 ⇒ 全绿"的对照，否则"还原写对了"这件事**没被量过**。

      **第六批合并轮再复现 1 次，并且第一次量到「漏还原也可能连警报都看不见」**（域 `wininstall`：
      漏还原 `WS.Path` ⇒ 自检器当场红；关掉自检器 ⇒ `--check` 假绿 —— 同形第 10 次）。
      **新量到的一档（域 `deployed` —— 它没有 `_assert_restored`，唯一的警报就是 `--check`
      的逐字节比对本身）**：实测 4 个「漏还原」候选，结论分三档 ——
      ① 删 `register_case` 的 `D.uuid, D._now = saved_uuid, saved_now` ⇒ 红了，但红的是
      **IndentationError**（`finally` 后面空了）⇒ **编译错不算证据**（第 210 条）；
      ② 删 `D.save = saved_save` ⇒ **没红**；③ 删 `COMPOSE.invalidate_cache()` ⇒ **没红**；
      ④ 删**整个 `saved` 还原循环** ⇒ 红（真的输出不一致）。
      ⇒ 教训：**阴性对照的第 (a) 步（「只漏还原 ⇒ 必须红」）本身也要挑候选** ——「漏还原」
      不等于「**可观测的**漏还原」；挑到 ②③ 那种会得出「这个域根本没有警报」的**错误结论**
      （警报没问题，是那个泄漏本来就不影响输出）。选候选的方式与第 210 条同一句：
      **红要看得见是什么红**。（实测脚本：`_scratch/merge6/exp_deployed_leak.sh`。）

<a id="164"></a>
164. **反证脚本里"关掉自检器"的正则要连**定义行**一起避开 —— 探针本身也要被探针验**（P4 第二块，实测）：
      `_assert_restored()` 这个名字在 `regen.py` 里出现**两次**（`def _assert_restored` 与调用）。
      第一版探针只匹配"这一行"，于是它改掉的是**定义**行 → `SyntaxError`（看上去像"还有别的警报
      看得见它"，其实是探针打歪了）。
      教训：**改一行源码的探针，先 `grep -c` 这一行出现几次**；阴性对照要求"改完必须假绿"，
      探针自己红/崩一律算"**没量到**"（不得记成"负面对照通过"）。

      > **同族续记（第十二批合并轮 · 父代理现场闯的祸，2026-09-22）—— `replace_all` 的命中面是**隐式**的**：
      > 现场：`_scratch/round_batch12/b12_merge_docs.py` 的 `note_block` 里那句归属注有两处事实错误
      > （写"本批**四轨**并行"、顺序串写 `S → T → U → V → W`；实际是**五轨 + S2 收尾**，
      > 而 doc 的节序是 `S → W → T → U → V`）⇒ 用 `replace_all` 去改那条串 —— 而**同一条串全文有 8 处**：
      > 4 处是第十二批（§13.36–§13.39），另 **4 处是第十一批的 §13.32–§13.35**（`docs/dev/go-architecture.md`
      > 的 `:10348 / :10672 / :10847 / :10997`），它们写"四轨并行"是**对的**（第十一批就是 E/G/F/H 四轨）
      > ⇒ **一句假话被写进了已经提交过的旧内容**。
      > 救回来靠的是"**改完数了一遍命中数**"：期望各 4 处，实测"本批五轨并行"= **8**、"本批四轨并行"
      > 还剩 **4** ⇒ 当场发现不对。**注意：第十批的 §13.28–§13.31 没中招，靠的是它们那句里 `产出`
      > 两侧有 `**`（格式差异），不是谁的小心** —— 把"碰巧没打到"当成保险，正是下一批还会再踩的原因。
      > 修法与证明：用**动手前存的 doc 备份**（`parent/go-architecture.md.before_v_remerge.bak`）
      > 逐条取回第十一批那 4 行原文、按 § 号还原；再写 `parent/verify_doc_only_intended.sh`
      > 把当前 doc 与备份**逐行 diff** ⇒ 差异只落在 §13.36–§13.40（意图之内）、第十一批那四行与备份
      > **逐字节一致**；同时把生成器 `note_block` 本身也改了（`:114-115`，否则下次 `--only` 又生成错注）。
      > **现况复核（合并轮收尾实测）**："本批四轨并行、产出都没有单独提交，"在 doc 里剩 **4** 处
      > （= §13.32–§13.35，正确），"本批五轨并行" **6** 处。
      > ⇒ 与正文同一句话的加强版：① 按模式改写（`replace_all` / `sed -i` / 脚本替换）要按
      > "**期望命中数**"做**前后两次**断言，不符就**当场停**（正文说的是动手前 `grep -c` 一次；
      > 这次证明**改完还要再数一次**）；② **动手前先备份** —— 未提交的并入 `git checkout` 救不回来
      > （与第 **249** 条同一条纪律）；③ 证明"只改了意图之内"要用**逐行 diff 到备份**，
      > 不是"我看了一遍觉得对"；④ **"这次没中招"如果不是你刻意设计出来的，就不算保险**
      > （第 **234** 条族"工具默认行为偷偷改字节"同理）。
<a id="165"></a>
165. **假件的"记账粒度"要按参考实现的**那一步**划 —— 复用上层助手会把内部动作也记进 `calls`**
      （P4 第一块，实测：16 例差异的第一个根因）：
      `RunningInstallRoot` 调了 Go 的 `HasInstallManifest`（**读**清单 → 记 `is_file` +
      `read_install_manifest`），而参考实现那一步只是 `(candidate/"install.json").is_file()`
      （**只判存在**，记一条 `is_file`）。同族第二处：假 `run` 把 `cwd` **写死成 null** ⇒
      "扫描器必须在仓库根跑"这条判据在 Go 侧**恒等**（第 137 条"假件记录的调用选项也是契约"的新形态）。
      修法：`RunningInstallRoot` 改走 `deps.FS.IsFile(...)`；假 `HasInstallManifest` 只记
      `read_install_manifest`；假 `run` 照 `RunOptions` 记 `timeout`/`cwd`。
      教训：**缝要划在"参考实现那一步做了什么"，不是"Go 里哪个函数能做这件事"** ——
      复用上层助手 = 把参考实现**没做**的事记进契约。

<a id="166"></a>
166. **"展开 + 掩码"是两步，不能合成一步**（同批）：
      参考实现是 `live_expand`（`<LIVE_HOME>` → 真 home）跑完，再由 `_mask_obj` 掩回 `<HOME>`；
      Go 侧第一版直接把 `<LIVE_HOME>` 换成 `<HOME>`（一步）⇒ `calls` 里记的是掩码后的路径，
      而参考侧记的是真 home（3 例 `form_*` 红）。
      教训：**掩码是"输出侧的后处理"，不是"输入侧的替换"** —— 合成一步就改了 `calls` 的内容。

<a id="167"></a>
167. **同一份数据"复用一次"与"独立调用三次"是两种判据**（同批）：
      `build_repo` 里 `sum(deb.stat().st_size …)` 与两次 `{control_fields(deb) for …}` 是
      **三次独立调用**（所以 `stat` 与四次 `read_bytes` 有确定的**次序**，`calls` 里能看到三遍）；
      Go 侧图省事复用了一次 `fields` ⇒ 三次调用只记一次、次序也对不上。
      教训：**"能不能复用"是 Go 的自由，"参考实现调了几次"是契约** —— 结算类逻辑要按参考实现的
      调用次数写（多算一次金标看不出来，少算一次就红，而真机上是"少刷一遍状态"这类隐蔽行为）。

<a id="168"></a>
168. **两侧都不算错时，登记 `allowed_differences`，而不是把差异硬吃掉**（同批，实测）：
      `Packages.gz` 的**压缩字节**：参考侧走假 `gzip.GzipFile`（`zlib.compressobj(9,…)`），
      Go 走 `compress/gzip`（`BestCompression`）—— 同级同输入下 zlib 与 Go `compress/flate`
      的**收尾编码**不同（实测 768 B 输入：zlib 296 / Go 299）。**判据本身两侧一致**：`calls` 逐条
      相同（含 `stat → sha1 → sha512 → md5 → sha256` 的读序）、gzip 头 `mtime=0` 与 trailer 的
      CRC/长度相同、**未压缩的 `Packages` 逐字节相同**。要复刻得自写一个 zlib 兼容编码器
      （= 给契约加一条参考实现里不存在的判据）。
      教训：**登记差异时要把"判据一致"的正面证据一起写进理由**（否则下一个人会以为是偷懒）；
      同时**不许登记"没有差异的用例"**（第三例 `build_repo_scanner_failure_is_exc` 在读回
      `Packages` 之前就失败 ⇒ 压缩字节没有分歧，**没登记** —— 登记假账比不登记更坏）。

<a id="169"></a>
169. **regen 没顶掉的那一层会去问真机器**（同批，实测）：
      `_stage_and_probe` 那一步是**真 `shutil.copytree`**（regen 只顶了 `pathlib` / `gzip` /
      `subprocess`），它拿**假路径**去问真机器 → `FileNotFoundError`（"包是目录"的两条用例）。
      Go 侧没有"真机器 vs 假目录"这条缝隙 ⇒ 它照用例声明的虚拟状态往下走，**答得比参考侧更自洽**
      （复制出空目录 → 找不到可执行文件 → 如实回"更新包里没有可执行文件"）。
      修法：登记进 `allowed_differences.json`（逐条写根因与"Go 的 `calls` 与参考侧逐条相同"）；
      要根治得在 `regen.py` 里把 `shutil` 也换成假件、或把用例改成"包是**文件**"（两处都在金标侧 ——
      **本轮不许改金标**）。
      教训：**"假件覆盖了哪些模块"要逐条列出来** —— `PATCHES_TABLE` / `INJECTED_TABLE` 之外的那一层
      会去摸真机器，而它的失败看起来像"被测代码错了"。

<a id="170"></a>
170. **`big.Float.Int()` 是"按舍入模式取整"，但实测按截断走**（P4 第二块，实测）：
      `0.9536…×10 = 9.5367` 给 **9**（Python `round(0.9536…×10)` 该给 10）—— `big.Float` 的默认
      模式在这条路上不产生进位。复刻 Python `round()` 要用 `big.Rat` + 显式的"**半值取偶**"
      （`math.RoundToEven` 只对 `float64` 有效；链路上已经是十进制字面量时必须走 Rat）。
      教训：**"等价的标准库函数"要用**边界值**各量一次**（`x.5` 与"刚好进位的 .99…"两个都要量）。

<a id="171"></a>
171. **Go 的 `os.FileMode` 与 POSIX `st_mode` 不是一套**（同批，实测）：
      类型位在高位（`ModeDir = 1<<31`）vs POSIX 的 `0o040000` / `0o100000`；而 **zip 的
      `external_attr` 与权限判据都要 POSIX 那一套**。Go 侧写 `posixMode()` 显式换算，
      **别直接 `uint32(mode)`**。
      教训：**跨到"另一套位编码"的边界必须有一个具名换算函数**（散落的强制转换看不出错）。

<a id="172"></a>
172. **`archive/zip` 只在 `CreatorVersion>>8 == 3`（Unix）时才按 Unix 权限位解释 `ExternalAttrs`**
      （同批，实测）：不写那一个字节，`engine` 的**可执行位会静默丢掉**（`Mode()` 回的是 FAT 属性）
      —— 这正是 `zip_bundle` 文档里"实测踩到 Permission denied"那个坑。Go 侧写
      `CreatorVersion = 3<<8`；Windows 原生**没有 POSIX x 位** ⇒ 那条断言**只在 Linux 侧判定**，
      Windows 侧如实 WARN。
      教训：**"写进去的字节"与"读的人怎么解释"是两件事**（半个字节的元数据决定一次静默降级）。

       > **同族续记（第十二批 · V 轨，2026-09-22）—— 这次"权限位不可信"发生在 Windows 的 `which` 上**：
       > `_make_shortcut` 一路"找不到 PowerShell：跳过"（**静默降级**），根因是 Go 在 Windows 上给普通
       > 文件合成的 `Mode().Perm()` 是 **`0666`** ⇒ `info.Mode().Perm()&0o111` **恒 0** ⇒ 所有 POSIX 式
       > "可执行"判据在 Windows 上**恒假**；而 `shutil.which` 在 Windows 上看的是**扩展名（`PATHEXT`）**、
       > **不看权限位**。修法：`whichCandidates` / `whichIsExecutable` 分平台
       > （`internal/install/system.go:408` / `:473` / `:493`；判据 `acceptance/64` ③.0）。
       > ⇒ 与正文同一句话：**"权限位"是 POSIX 的概念，换个平台就等于"那个字段不存在"** ——
       > 而且这个缺陷**只有 Windows 原生才看得见**（Linux 上结构性不可见，第 **235** 条）。
<a id="173"></a>
173. **`str()` 家族再添一档：容器的 repr 也是契约**（合并轮，实测）：
      `config list` 的「默认值」列是 Python 的 `str(item["default"])[:22]` —— providers 的默认值是
      **列表套字典**，于是参考侧打 `[{'name': 'api', …`，而 Go 侧 `BurntSushi/toml` 解成
      `map[string]any`（**无插入顺序**）后打 `[map[api_key:sk-… …`。
      **修掉 `internal/settings` 之后，这条差异从"73/77 行不一致（表宽 71）"降到只剩这 2 行** ——
      `cli` 域 `cliNotYet` 已按实测改登记、`maxDifferentLines` 的放大已撤回（见 §13.2 ⑤）；
      剩下的修为留给下一轮（`internal/cli/pyvalue`）。
      教训：**"值 → 文本"这一层不止标量**（第 148 条的延伸）：`list[dict]` 的 repr、键序、引号风格
      全是用户可见文本 —— Python 的 `str()` **没有跨语言等价物**，只能一档一档补。

<a id="174"></a>
174. **内循环/沙盒的两条基础设施坑（本轮实测，是 D30 的补充）**：
      ① **已持锁的入口再调 `ext4.sh` 必须 `EXT4_NO_LOCK=1`** —— `inner.sh` 先拿 flock 再调
      `ext4.sh`，不关掉它的自锁就**自己等自己**（实测等满 1800s 超时）。这是"把锁下沉到唯一咽喉"
      的必然副作用（D30）：凡是"持锁 + 再调咽喉"的入口（`inner.sh` / `verify_remote.sh` / 未来的
      `probe_*.sh`）都要显式跳过自锁。
      ② **只做"同步 + `go test`"会拿到"同步之前"编出来的缓存产物**（P4 第一块实测，为此烧了
      十几轮 ⇒ 表现是"改了没效果"）：`inner.sh` 的 `go` 那一路改成**先显式 `go build ./<包>/...`
      让编译产物落定、再 `go test`**；**仍然不加 `-count=1`**（吃缓存是内循环的既定设计，
      提交闸门 `verify_remote.sh` 才加）。
      教训：**提速手段自己会带新的"假绿/假红"通道** —— 每加一条提速（缓存 / 锁 / 跳过自锁），
      都要同时写下"它失效时表现成什么"（这一条与第 163 条是同一族：调快的东西最容易盖掉警报）。

<a id="175"></a>
175. **参考实现的"防 pid 复用"锁只读 `/proc` ⇒ 在 Windows 上从来没生效过**（P3 第三块，实测）：
      `engine.py::stop()` 用 `_cmdline(pid)` 读 `/proc/<pid>/cmdline` 判"这个 pid 还是不是当初那个
      引擎"（防 pid 复用误杀），而 Windows 上那条路径**永远读不到** ⇒ 取到空串，那把锁
      **从来没扣上过**（与 v0.56.42 / v0.56.54 那两批"静默失效"同一类）。
      Go 侧改用 `winhost.ProcessCommand`（`internal/engine/platform_windows.go`）把它真正扣上；
      取不到时仍回 `""`（保守跳过，**不误杀**）—— **只收紧安全性，不改任何用户可见文案**
      （金标冻的是"拒绝且不清文件"这个结论，不是"拿什么去查"）。
      教训：**"参考实现里有这段保险"不等于"这段保险在目标平台上真的生效"** —— 迁一层平台相关的
      安全判据时先问"它读的那个东西在我这个平台上存不存在"；**不许假装等价**（要么真扣上，
      要么如实登记成"参考实现上本来就是空转"）。

<a id="sec6"></a>
<a id="176"></a>
176. **没有原语可挂的闸门不许造**（P4 第三块，设计层面，实测）：
      `internal/install` 这一层**没有出网面**（读环境 / 起子进程 / 解 zip / 写用户目录，一次网络
      调用都没有）⇒ 明确**不**新增 `DEPLOYFIX_INSTALL_ALLOW_NETWORK`；本层只挂两道（写盘
      `DEPLOYFIX_INSTALL_ALLOW_WRITE` 本层新增 + 子进程沿用 `DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS`）。
      教训：**闸门的价值全在"它挂在一个真实的生产原语上"** —— 造一个没有原语挂着的闸门常量，等于
      在"已防护"这张账上记一笔**假账**（下一轮接手的人会以为这一层的出网面已经有人守）。
      判据：**先数原语，再定闸门数**；`GateClosed*` 文案里点名的环境变量必须能在生产装配里找到
      唯一一个挂点（装配守卫有相等断言）。**宁可少一道，也不许挂空。**

      **反面同样成立（P4 第五块）**：**能分开的两层机器状态，不许合成一道闸门** ——
      注册表（HKCU 的 ARP 条目）与文件系统是两种不同的机器状态，所以本层**新增**一道
      `DEPLOYFIX_WININSTALL_ALLOW_REGISTRY`，同时**复用**父层的写盘 / 子进程两道
      （同一个安装根、同一批文件 ⇒ 那两道本来就该同开）。合成一道的后果正是本条的反面：
      "开了一道"会被读成"两层都防护了"（一道**假的"已防护"**）。

      **同族第 3 次（第十一批 · E 轨更新/应用链，2026-09-22）—— 这次是"**给读面原语挂写闸门**"**：
      E 轨一口气给四条新原语都配了闸门（"整齐"），但 `FileSystem.InstallManifest` 是**读面**
      （列清单，不落盘）⇒ 那道闸门**没有原语可挂**，正是本条要禁的假账；收尾时按"先数原语再定闸门数"
      撤掉。**另一个面（跨层闸门）**：`apply_update` 的落盘要经**两层**原语（`internal/release` 本层
      + 安装器那一层）⇒ **两道闸门都得开**，"只开本层"必须**点名另一道 + 零落点**（判据钉在真机上，
      不是写在文档里）。这与上面 176 / 193 的两面一起构成"**先数原语，再定闸门数；先数层数，再看开几道**"。
      判据与第 105 条同一句：**按"危险原语能不能分开"划闸门**。

      > **同族续记（第十二批 · V 轨，2026-09-22）—— "数原语"数的对象是**危险动作**，不是"实现"**：
      > 要拿"默认路由的网关"这一格数据，有两条路：起一次 `ip route show default`（**凭空多一条子进程
      > 原语 + 一道子进程闸门**），或者读 `/proc/net/route`（`ip` 命令自己读的就是它 ⇒ **只多一条只读
      > 原语、闸门数 0**）。V 轨选了后者并把理由写进注释（`internal/netproxy/netproxy.go:90-92`
      > 那句"先数原语、再定闸门数"）。⇒ 本条的加强版：**"先数原语"之前先问一句"这一格数据能不能用更
      > 不危险的方式拿到"** —— 数据来源是**可选**的，选错了会凭空长出一条原语和一道闸门；读一个 procfs
      > 文件不是危险动作，别给它挂闸门。反过来也成立：**能用只读文件拿到的数据，不该为了它造一条
      > 子进程原语**（第 **193** 条"按层数"是同一句话的另一面）。
<a id="177"></a>
177. **"函数默认参数"是一条缝，顶掉模块属性对它无效**（P4 第三块，实测）：
      `def find_runtime(explicit="", *, which=shutil.which)` 的默认值在**定义时**就绑定了真
      `shutil.which`；regen 第一版只顶掉 `EI.shutil` ⇒ 金标里 `find_runtime` **一条 `which` 都没有**，
      而真 `which` 去查了**跑 regen 那台机器**的 Python（金标跟着机器变、换个平台重放必红）。
      修法：把 `__kwdefaults__` 一起顶掉（并登记进 `_snapshot` 供 `_assert_restored()` 还原）。
      教训：**"参考实现把什么当参数传进来"要连默认值一起数**（第 138 条"函数参数与模块级原语是
      两条缝"的加强版）—— 默认值是**定义期绑定**的缝，运行期换模块属性拦不住它。

<a id="178"></a>
178. **「值 → 文本」与假值表的档位还在漏 —— 同族第 7 次复现**（P4 第三块，实测）：
      `f"…{changed[:3]}…"` 印的是 `repr(list[str])`（单引号、逗号后空格；字符串里同时含两种引号时
      Python 会**换引号**），`manifest.get("file_count") or len(files)` 的假值表有 `0` / `""` /
      `[]` / `null` **四档**。Go 侧为这两处补了 `pyListRepr` + `pyOr` / `isFalsy` 的逐档 case。
      这一族已记到第 64 / 135 / 148 / 158 / 173 条（**本次只留这一条，不另开新条**）——
      **第 7 次（P3 第五块 `internal/agentstdio`，实测）**：`-32003`（`unsupported protocol`）
      那一帧的 message 在参考实现里是 `f"…{required!r}"` ⇒ `protocol=true` / `"1"` / `null`
      三种入径**必须**渲染成 `True` / `'1'` / `None`，而 `internal/protocol` 那个方法用的是
      Go 惯例的 `%v` ⇒ 本包**重建了这一句**（`pyRepr(required)`，常量部分仍取
      `protocol.ErrUnsupported`），并由 `TestUnsupportedProtocolMessageMatchesProtocolError`
      钉住"整数与浮点两种入径两侧逐字节相同"防格式漂移（容器入径只对平了数组 `[1]`；
      对象入径的 repr 词法不同，由单测覆盖、**不进金标** —— 如实登记的差异）。
      教训不变：**`str()` / `or` 这一层没有跨语言等价物**，Go 侧每遇到一个"值 → 文本"或"假值兜底"
      的新形状就要**显式补一档 case**，别指望语言默认行为对得上。

<a id="179"></a>
179. **`for … in generator` 与 `[… for … in generator]` 的记账次序不同**（P4 第三块，实测）：
      引擎那份 `_iter_files` 是**生成器** ⇒ `is_file` 与 `read_bytes` **逐文件交错**；客户端那份
      `_install_files` 是**列表推导** ⇒ 先物化，所有 `is_file` 先记、`read_bytes` 后记。
      照抄"业务逻辑"没用，**必须照抄容器形态**（否则每一条 install 用例都红）。
      教训：**假件 `calls` 的顺序是契约的一部分**，而它由"参考实现用什么容器"决定 ——
      生成器 / 推导式 / `list()` 包装是**三种不同**的记账形状。

<a id="180"></a>
180. **dict 字面量的求值次序也是契约**（P4 第三块，实测）：
      `install.json` 里 `installed_at: time.strftime(…, time.gmtime())` 在**前部**求值，而
      `files: _hash_files(target)` 是**最后一项** ⇒ "读时钟"必须发生在"逐文件哈希"之前。
      Go 侧第一版把 `files` 算在 `NewObjectFrom(...)` **之前**，于是 `gmtime` / `strftime` 跑到哈希
      后面去了 —— 三处 `calls` 次序对不上。
      教训：**字面量的键序 = 求值序 = 契约序**（与第 171 条不是一族：那条讲权限位，这条讲次序）。

<a id="181"></a>
181. **假件的"读回"要覆盖两张表**（P4 第三块，实测）：`copy2` 落进**文本**表、zip 解包落进
      **二进制**表，而 `read_text` 只查文本表 ⇒ "刚解包出来的 `bundle.json` 读不回来"，表现成
      "参考实现读不到自己的产物"。修法：假文件系统统一成"一张表 + 两种视图"。
      与第 146 条"假件的粒度不是按调用点、是按两侧都存在的那一半"同族。

<a id="182"></a>
182. **类型化的 nil 会让金标比对段错误**（P4 第三块，实测）：`(*pyjson.Object)(nil)` 装进 `any`
      之后 `CanonicalString` 直接取 `x.fields` ⇒ 崩溃。崩溃会**伪装成"被测代码有问题"**，真正的
      问题是**测试自己的形状**（与第 145 条同族）。测试侧要有 `nilify` 这一层。
      教训：**Go 的 `nil interface` 与 `typed nil` 是两件事** —— 任何"装箱进 `any` 再判 nil"的
      装配守卫 / 比对器都要显式处理（也就是装配守卫里"值类型钩子 → `!= nil` 恒真"那条的姊妹条）。

<a id="183"></a>
183. **`parseDigits` 的第二个返回值是"成功"不是"出错"**（P4 第三块，实测）：第一版把
      `majorNumber, majorErr := parseDigits(...)` 里的 `majorErr` 当错误用 ⇒ `3.10` 这种**能解析**的
      输入被判成失败 ⇒ `find_runtime` 永远找不到 Python。
      教训：**布尔 / 次返回值的语义要在调用点再读一遍** —— `ok` / `err` 一字之差，行为整个反过来；
      这类错误不报编译错，只会**静默走错分支**。

<a id="184"></a>
184. **假件记账要记"符号名"不记"位值"**（P3 第三块，实测）：`os.open` 的 `flags` 在 regen 里以
      `O_WRONLY|O_CREAT|O_TRUNC` 的**符号名**进 `calls`，而不是那个位值 —— 位值随平台 / 实现变，
      记位值就是给金标埋一条"换台机器就红"的假红（`chmod` 记 `384` 可以，那是契约里本来就写死的
      十进制；**库常量一律折算符号名**）。
      教训：**凡是"由标准库定义的常量"进契约，先问它跨平台是否同一个值**；不确定就折算成名字。

<a id="185"></a>
185. **掩码自查要覆盖"运行期真生成的值"，不能只有静态常量表**（P3 第三块，实测）：
      `engine` 域的 token 由假件**真生成**（真 `secrets.token_hex`）⇒ `build()` 的泄漏自查把
      "**这次真生成过的每一个 token**"也算进禁用词，于是"掩码坏了"**当场抛**；金标里
      **零个 32-hex 长串**（真机验收再算一遍）。
      教训：**静态禁用词表只能挡"写死的密钥"** —— 运行期生成的值（token / 临时路径 / 随机 id）
      必须由**生成点**登记进自查，否则掩码失效时金标会**静静地把真值提交进去**。

<a id="186"></a>
186. **"半接线"的连带失败必须是可诊断的**（P3 第三块，设计层面，实测）：
      `internal/engine.Serve` 的**流程**已迁，但 `web/app.py::create_app` 的生产装配面还不存在
      ⇒ CLI 的 `engine serve` 一条都不接（响亮报未迁移、退出码 3）。**连带效应**：闸门开着时
      `engine start` 会把 `<产物> engine serve …` 拉起来，而那个子命令以退出码 3 结束 ⇒ `start`
      以"引擎启动超时 + `engine.log` 尾部"失败 —— 这是**可诊断的失败**（日志尾部就是那句"这一步
      没做"），**不是静默成功**。
      教训：**部分接线时，要把"上游看起来成功、下游其实没做"这条链写进文档，并保证它留下可读的
      痕迹**（退出码 + 日志尾部 + 点名模块）；否则用户看到的是"引擎起不来"，去查 `ss -tlnp`
      查到底也查不到"是因为 `create_app` 还没迁"。

**第 187–194 条是「两轨并行（第三批）+ 合并轮」（P3 第四块 `internal/agent` / P4 第四块
`internal/clientshell` + 客户端产物面）提出的新真教训，由合并轮**统一编号并去重**：
`json.Unmarshal` 默认把数字解成 `float64` 那一档**没有另开新条** —— 它与第 158 条是**同族**
（`json.Number` / "值 → 文本"那一档）⇒ **合并进第 158 条并升级为"同族第 7 次复现"**。

<a id="187"></a>
187. **业务层先拦闸门 ⇒ 原语层的"哨兵次序"看不见（反证自身可能失效）**（P3 第四块，设计层面，实测）：
      `internal/agent` 的业务层（`Run` / `PerformRollback`）在**进门第一步**就查闸门，所以
      "原语的哨兵次序写反"（**先落痕、再看闸门**）在业务层**完全看不见** ——
      `TestGateClosedNeverTouchesPrimitives` 照样全绿（它压根没走到原语）。而恰恰是原语层那一次改动
      会让"闸门关着也照写盘 / 照起进程"变成**静默的假防护**。
      修法：专门加一条 `TestProductionPrimitivesOweTheGates`（`internal/agent/assembly_test.go`）——
      **绕过业务层直接调生产原语**（`FS.OpenAppend` / `RunSubprocess`），断言 ① 闸门关着时原语
      **自己**回错、② 落痕哨兵在动作**之前**（关着时三组恒 0）。反证 `probe_34_agent.sh` ⑧
      改的就是这里（把闸门判断挪到落痕之后）—— **只打这一条测试才红**。
      教训：**"业务层已经拦住了"会让原语层的反证失效** —— 每一道闸门都要问"**谁在守它**"，
      **业务层与原语层各要一条反证**；只有一条时，那条反证的绿说明不了另一层。
      （与第 163 条同族："包一层 / 调快"最容易盖掉警报。）

<a id="188"></a>
188. **`CanonicalString` 抹平键序 ⇒ 键序契约必须由"被序列化成字符串的那条路径"承载**（P3 第四块，实测）：
      `internal/agent` 的金标重放用 `pyjson.CanonicalString` 逐条比对（键序无关，避免"键序不同但
      内容相同"的假红）。**副作用**：三条键序判据（`budget_state` 的 12 个键、控制工具 schema 的
      `type,function` 与 `name,description,parameters`）在 canonical 之后**全部消失** ——
      键序被人改掉，金标照样"逐条一致"。
      修法：键序**单独钉**（`TestBudgetStateKeepsKeyOrder` / `TestControlToolSchemasKeepKeyOrder`，
      用 `keysOf()` 逐位比 `budget.go` / `constants.go` 的字段序），并在源码里写明
      "`CanonicalString` 会抹平键序，所以这几条必须单独钉"。
      教训：**比对用的规范串会消掉它自己的判据** —— 凡是"序列化成字符串再比"的路径，
      **只有那一串里还留着的东西才进契约**（键序、缩进、重复键、数字形状 都不在了）；
      被抹掉的那一档要**另立断言**，别指望主比对覆盖。
      **第 6 次复现（P3 第六块 `internal/httpapi` / `internal/web`，实测）**：反过来的一面 ——
      写响应时 `writeJSON` 把 map **按键排序**，于是 `{session_id, done, result}` /
      `{ok, cancelling}` 这些**用户可见**的键序会被 Python 的 dict 顺序打乱 ⇒
      `/pending`、`/sessions/{id}` 的活会话分支与五条会话写接口**必须**改用
      `writeJSONOrdered`。教训：**键序契约在"读"和"写"两侧各有一道门**
      （读侧被 canonical 串抹平、写侧被 map 排序抹平），任一侧只守一处就会出现
      "金标全绿但用户看到的顺序变了"。

<a id="189"></a>
189. **`from deployfix import X` 绑定的是"父包上的属性"，不是 `sys.modules` 那张表**（P4 第四块，实测）：
      `client.run()` 里写的是函数内 `from deployfix import winhost`、`engine_health_ok` 里写的是
      `import urllib.request` —— 两处都**不经过**模块顶层的那个名字。第一版 regen 只顶掉了模块顶层
      的 `client.winhost`，探活那一处则干脆换成了一个假 `engine_health_ok`（等于把真实现整段绕开）：
      ① `cl_run_*` 的 `calls` 里**没有** `ensure_hidden_console`（那次调用打到了**真** `winhost`）；
      ② `cl_engine_health_ok_200` 的 `calls` 是**空的**、结果是 `false` —— 它**真的去连了一次
      `127.0.0.1:8988`**（那儿什么都没在听，于是 `URLError` ⇒ false）。
      修法：把 `deployfix.winhost` / `urllib.request` / `urllib.error` 三个**父包属性**一起顶掉
      （`sys.modules` 那张表也要顶，两处都要）。教训：**假件要按"参考实现真正怎么取那个名字"来划**
      （第 138 条"函数参数与模块级原语是两条缝"的同族第三次；第 177 条"函数默认参数"是同族的第二种形态）。

<a id="190"></a>
190. **假件的"次返回值语义"会静默走样，而金标照样生成得出来**（同批，实测）：
      regen 里 `HEALTH["seq"]` 被写成 `[bool(item) for item in …]`（`500/200` 全变 `True`），
      于是 `fake_urlopen` 回的 status 是 `1` ⇒ `engine_health_ok` **永远判未就绪**，
      `cl_open_ui_real_ready_after_two` 冻出 **40+ 次轮询**的"就绪不了"。金标**生成得出来**
      （不抛、不红），只有"逐条读一眼 outcome"才看得见。这与第 141 条（`except Exception` 把
      "regen 自己写错"伪装成"参考实现抛异常"）是同一族：**改假件字段之后，先跑一条答案已知的用例对一眼**。

<a id="191"></a>
191. **验收程序的取值助手不能假设 `result` 是对象**（同批，Windows 原生实测）：
      `acceptance/44` 第一版写的是 `expectedOf(...) *pyjson.Object` —— 而这一域的 `result`
      有一大半是**标量**（字符串 / bool / 数组）。`objField(item,"result").(*pyjson.Object)`
      对它们全回 `nil` ⇒ 21 条真机复算**全判成"金标缺条"**（Linux 侧 6 项 FAIL，真因却只有一个）。
      修法：取值助手回 `(any, bool)` ——"取到了"与"值是 null"是两件事。
      同族第 145 条（"金标取值助手要先判 nil"）第三次复现：**取值助手要按"这一域的 result 形状"泛化**。

<a id="192"></a>
192. **落点类断言跨平台：期望值要按宿主造（或者 ToSlash 之后比）**（同批，Windows 原生实测）：
      `artifacts.ArtifactPath` 在 Windows 上给的是反斜杠路径，而金标在 Linux 上生成
      （`/proj/dist/artifacts/…`）。修法：真机复算那一组把两侧都 `ToSlash` 之后再比
      （`posixify`），而"真源码树上生成 `client.spec`"那一条**必须按宿主形状断言**——
      参考实现里 `f"    [r'{entry}'],"` 写出来的就是 `D:\…\__main__.py`（raw string + 反斜杠），
      只有 `datas` 那一半才统一走 `as_posix()`。这是第 143 条的**第三次**：
      "金标里的期望路径必须按宿主造"。

<a id="193"></a>
193. **没有原语就没有闸门 —— 在"客户端壳"上要**按层**数，不能按模块名数**（同批，设计层面）：
      `internal/clientshell` 只有两个危险原语（探引擎 `/api/v1/health`、打开系统浏览器）⇒ **只有两道**
      闸门，而且**都不新增**（分别是 `internal/engine` 与全仓库共享的那两个环境变量）；
      客户端产物面只有"起子进程 / 写盘"⇒ **两道**，也都与构建面同一道。
      两处都**没有**"为了对称而造一个闸门"（第 176 条的同族第二次）：先数原语，再定闸门数；
      `assembly_test.go` 里有"与既有每一道都不同名"的相等/不等断言 —— **撞名 = 用户开一道连带开了另一道**。

<a id="194"></a>
194. **全树级检查（源码守卫 / `gofmt -l`）不属于任何一个包 ⇒ 只跑 scoped 的轨道看不见它们**（同批，
      合并轮实测，**这是本批唯一一条"功能红"而不是 lint 红**）：
      `TestNoBareExecOutsideProcPackage` 住在 `internal/proc`，却扫**整棵树**（`filepath.WalkDir(root)`）；
      `internal/clientshell` 的轨道只跑 `go test ./internal/clientshell/...` ⇒ 它**永远不会**跑到这条
      守卫。于是"标记写在多行注释的**第一行**"这个错误一路活到合并轮：`internal/clientshell/system.go:175`
      的 `exec.Command` 被点名（守卫只查调用行与**紧邻的上一行**，`exec_guard_test.go:52-57`），
      `FAIL deployfix/internal/proc 2.697s`。同一机制的第二个面：`gofmt -l internal acceptance tests`
      也是全树级，轨道只对自己新写的文件跑过 gofmt ⇒ `acceptance/34/fake.go` 的结构体字面量对齐
      漂到合并轮才暴露（`gofmt -l` **输出非空**，而 `gofmt_rc` 仍是 0 —— 只看 rc 会当成通过）。
      修法：把解释段提到标记**之前**、让 `//proc-allow-exec:` 成为紧邻 `exec.Command` 的那一行；
      `gofmt -w acceptance/34/fake.go`（纯对齐，零语义改动）。
      教训：**"谁扫我"要和"我跑谁"一起列** —— 一条检查的**执行位置**（哪个包）与它的**作用域**
      （扫哪里）不是一回事；只按"我改的包"挑 scoped 测试，会漏掉所有"住在别处、扫到我"的检查。
      （与本批前两条机制代价同源：D31 的 3 处 `PERF401` / D32 的 1 处 `F401` 都是 **lint**；
      这一条是**功能守卫**——`go test` 真红，说明"全量推迟"的代价不只在风格上。）
       > **族谱续记（第七批合并轮，2026-09-21）**：这一族此后又现形 ——
       > 第五批的 `webstatic` 哨兵/装配红、**第六批的 `ruff I001`**（两条轨道各自只对自己点名的
       > 文件跑 ruff）、**第七批的"注册动作暴露顺序依赖"（第 216 条，新形态）**。
       > ⇒ 截至第七批，**"前置检查红到合并轮才第一次暴露" = 第 7 次**（D31–D39 的账 + 本批）。
       > 共性一句话：**"轨道只跑 scoped 检查"省下的时间，会在"合并轮第一次跑全量的那一刻"付账**
       > —— 所以合并轮的第一件事永远是**先跑全量、再改文档**，不是反过来（本批就是这么做的：
       > 注册两个新域之后立刻跑 `pytest tests/test_go_golden.py -q`，当场抓到第 216 条那处顺序依赖）。
       > **第二面（第七批合并轮补记）**：这一条讲的是"**检查住在别的包**"；
       > 同一族的第二个面是"**判据住在别的执行面 / 它的分支被上游短路**"
       > （`internal/web` 的 `askDeps` 生产装配只有真机验收看得见；`WriteText` 的闸门分支
       > 被 `MkdirAll` 短路）⇒ 见 **第 218 条**。

        > **族谱续记（第八批合并轮，2026-09-21）**：**第 8 次**现形，形态**回到 lint** ——
        > `testdata/golden/backfill/regen.py:241` 与 `testdata/golden/folderpick/regen.py:125`
        > 两处 **`PERF401`**（A 轨本批新建的两棵金标树，都是**未跟踪新文件**；B 轨 / D 轨的文件干净，
        > 全树 `ruff` 只剩这两处）。
        > **成因（本批特有的那一条，值得记）**：A 轨**在跑 ruff 之前被 WSL 整体卡死打断**
        > （`wsl -d Ubuntu-22.04 --exec /bin/echo` 也超时，用 `wsl --shutdown` 恢复后才接着干；
        > D 轨 `docs_section.md` ⑥ 末尾把那次卡死如实记了）⇒ "轨道自己跑一遍 ruff"这一步
        > **根本没执行**，红项直接落到合并轮。这把该族的**必要条件**说清楚了：它不是
        > "轨道不小心"，而是 **"全树级检查没有任何一条属于轨道自己的包"** —— 只要轨道那一趟
        > 被**任何东西**打断（本批是环境级卡死），红项就**必然**推迟。
        > 处置照旧：**纯风格等价改写**（`for` + `append` → 推导式 / `extend`）、**不许放宽检查**
        > （D31 定的），两个 `regen.py` 里各留一行
        > `# （纯风格：原来是 for + append 的循环 —— ruff PERF401，改成等价的…）`；
        > 契约文件（`cases.json` / `expected.json`，两域共**四条** —— A 轨文档 ⑤ 记了 sha256 前后一致）
        > **逐字节未变**；修完全树 `uv run ruff check src tests testdata` → **`All checks passed!`**。
        > ⇒ 截至第八批，**"前置检查红到合并轮才第一次暴露" = 第 8 次**
        > （第 7 次见 **第 216 条**，那次是"注册动作暴露顺序依赖"的新形态）。

> **第 195–197 条是「两轨并行 + 合并轮」（第四批：P3 第五块 `internal/agentstdio` /
> P3 第六块 `internal/web` + `web/app.py` 剩余面）提出的新真教训，由合并轮**统一编号并去重**：
> 三条都是**单独成立**的新判据（不是既有族的新形态）⇒ 各占一条；
> 同族**合并、不另开新条**的两处：`-32003` 的 repr 词法并入 **第 178 条**（升级为"同族第 7 次复现"）、
> `writeJSONOrdered` 的键序并入 **第 188 条**（注明"同族第 6 次复现"）。
> 两条轨道自己写的 `§13.9` 撞了号 —— 合并轮定稿：**`agentstdio` = §13.9、`webapi` = §13.10**。

<a id="195"></a>
195. **"把半帧当 EOF"是流读取口径的判据分叉 —— 同一个输入，"正常收尾"在两层的含义不是一回事**
      （P3 第五块，实测，`internal/agentstdio` **因此自己拥有行读取**）：
      `protocol.read_message` 把"没有 `\n` 结尾"判成 `ValueError` ⇒ 回一帧 `-32700` 并**继续服务**；
      而 Go 侧 `protocol.ReadMessage` 把**同一输入**折成 `io.EOF`（它的契约就是"读到流尽头就回 EOF"）
      ⇒ agent 会**少回一帧然后退出**。协议包那一层**没错**（`protocol` 域的金标按 `result: "error"`
      只判"非 nil"），错的是**把半帧当 EOF**。
      修法：`internal/agentstdio/agent.go` 自己实现 `readLine` / `readFrame`（**不用** `ReadMessage`），
      超长/半帧的文案由 `TestOversizeTextUsesProtocolConstants` + 金标
      `frame_oversize_twice_pins_the_limit` / `frame_half_frame_is_not_eof` 逐字节钉住。
      教训：**"这一层怎么算读完了"是判据，不是实现细节** —— 上游包按自己的契约把"异常"折成"哨兵值"
      （EOF / nil / 空串）时，下游若直接吃那个哨兵值，就会把**上游的正常收尾**当成**自己的正常收尾**；
      两层的口径必须**各自显式写出来**（`DECISIONS.md` **D29「判据分叉纪律」**的又一例）。
      代价如实登记：超长/半帧的报错文案在本包是**第二处**拷贝（常量仍取
      `protocol.ErrOversize` / `protocol.MaxLineBytes`），顺手补齐了协议包在超长那条路上丢掉的字节数
      （`读到 N 字节，上限 8388608`）。
      （与第 158 条"入径形状不同"是同一个问句的另一种形态：**先把"值/状态从哪来、怎么算完"数清，
      再谈这一层的行为**。）

<a id="196"></a>
196. **`pyjson.FormatFloat` 的 `'g'` 指数阈值与 Python `repr(float)` 不同 —— 这是共享序列化层的差异，
      不是某个域的实现差异**（P3 第五块发现、**P3 第七块已修**；`DECISIONS.md` D35 ①）：
      **发现时（第五块）**：`strconv.FormatFloat(f, 'g', -1, 64)` 在 `shortest` 且 `'g'` 时把
      **指数阈值定成 6**（`|exp| ≥ 6` 就走指数形式），而 Python `repr(float)` 到 `exp ≥ 16` 才转
      ⇒ `1700000000.5` 两侧分别是 `1700000000.5` / `1.7000000005e+09`。
      `internal/agentstdio` 的 `ping.ts` 是**纪元量级**，第五块把假时钟的取值刻意留在 `|exp| < 6`
      （`1234.5` / `42` / `99999.5`）—— 那是**回避**，不是修好。
      影响面：`pyjson` 的输出是**用户可见字节**（`expected.json` 逐字节金标 + 帧 payload），
      所以任何"大浮点进 JSON"的地方都会两侧对不上（第五块真机验收里 `ping` 的 `ts` 就是那个量级）。
      **修法（P3 第七块，销 D35 ①）**：`internal/pyjson` 自己拥有"有限值 → 文本"这条口径
      （`formatFiniteFloat` 先用 `'e'` 档取**最短往返数字串**，再按 `decpt` 决定定点还是指数 ——
      阈值**逐字**写成 `reprDecptMin = -4` / `reprDecptMax = 16`，即 **`decpt <= -4 || decpt > 16`**
      才走指数；指数段复用 `strconv` 的 `e±NN` 写法；定点档补 `.0`、保留 `-0.0` 的符号位）。
      **非有限值**走 `json.dumps` 的**字面量** **`NaN` / `Infinity` / `-Infinity`**
      （**不是** `repr()` 的小写 `nan` / `inf` —— 那是另一层契约，`json/encoder.py::floatstr` 两条分支不同）。
      证据：新金标域 `pyjson`（**57 例**）+ 独立交叉验证 **33554 个值**（2 万随机位型 + `10^n` / `2^k`
      全档 + 阈值 ±3 ulp + 十进制半整数族）与真 CPython `json.dumps` **逐字节一致、不一致 0 条**
      （`_scratch/round_p3_7/xcheck_float.log`）+ 52 个既有域金标**全部不受影响**
      （`regen_all.log` / `go_test_all.log` 双双 `PASS`）。
      教训：**共享序列化层的"格式细节"会被误当成"某个域的实现差异"** —— 它在哪里露头就先记在哪里，
      但必须再问一句"这是**这一层**的问题，还是**所有走这条路**的层的问题"。
      **修完之后的下一句问句**见 **第 198 条**：共享原语一改对，**第二实现会立刻变成新的不一致源**。

<a id="197"></a>
197. **真机验收抓到的"形状错误"：一个端点一条钩子 ≠ 一个对象**（P3 第六块，实测，`internal/web`）：
      `httpapi.Deps` 的钩子在 P3 第一块把 `/api/sessions/{id}`（实时状态）与
      `/api/sessions/{id}/pending`（未决询问）**合成了一条** `LiveSession` —— 那时**还没有活会话**，
      两个端点回同一个载荷是看不见的。真机验收 ③.5 一跑就现形（"两个端点回同一个载荷"）。
      修法：`SessionPending` 从 `LiveSession` 里**拆出来**（钩子账本 **31 → 38**，本轮 **+7**：
      `SessionPending` / `SessionsCreate` / `SessionCancel` / `SessionResume` / `SessionApprove` /
      `SessionDelete` / `SelfcheckRun`）；`LiveSession` 的语义**一个字没变**（不改已冻结的行为），
      `/pending` 换新钩子，http 金标里 `sessions_unknown_pending` 的 404 文案仍是「会话不存在」
      （测试里两条钩子都显式回"没有活的"）。
      教训：**钩子/接口的粒度必须等于参考实现里"对象的粒度"** —— 合并不是"更整洁"，
      它是**把一个判据塞进另一个判据的返回值里**；只有当**两个端点都不存在活会话**时这种合并才隐形
      （P3 第一块正好是那个状态，于是它躲过了那一轮的全部检查）。
      **金标冻不住钩子粒度**（金标喂的是"给定这条钩子返回什么"，钩子少一条它照样绿）
      ⇒ 只有**真机验收逐端点核载荷**才看得见（与**第 33 条**"金标冻不住装配"同族：
      注入面本身的**形状**不在被测行为里）。

> **第 198–202 条是「两轨并行 + 合并轮」（第五批：P3 第七块 `internal/pyjson` 浮点文本 /
> P3 第八块 `internal/webstatic` + `engine serve` 接线）提出的新真教训，由合并轮统一编号并去重**：
> 五条都是**单独成立**的新判据（不是既有族的新形态）⇒ 各占一条；
> 同族**合并、不另开新条**的一处：`web.Handler()` 里"两条回同一路径的路不许打架"并入
> **第 43 条**（"静默失效的接线缺口"族，注明同族第 3 次现形 —— 形态不是"漏一个"而是"两个都接上、次序错"）。
> 两条轨道**又都建议了 `§13.11`** ⇒ 合并轮按落地顺序定稿：**`pyjson` = §13.11、`webstatic` = §13.12**。

<a id="198"></a>
198. **共享原语修对之后，"第二实现"会立刻变成新的不一致源 —— "多处写法相同"不是一致性证据，
      是同一个缺陷的多份拷贝**（P3 第七块，实测；`DECISIONS.md` D29「判据分叉纪律」族）：
      同一个判据"float → 用户可见文本"在本仓库里有 **8 份**实现：修好的共享原语
      `pyjson.FormatFloat` **一份**，另外 **7 份各自重写了一遍同一件事**
      （都是 `strconv.FormatFloat(x, 'g', -1, 64)` + "没有 `.`/`e` 就补 `.0`"）：
      `internal/web/helpers.go:42`（`pyTextValue`）、`internal/httpapi/helpers.go:154`
      （`pythonFloatText`）、`internal/store/pystr.go:79`（`pyFloatStr` —— 非有限值用
      `nan`/`inf`，与 `str()` 同层）、`internal/settings/settings.go:671`、
      `internal/llm/providers.go:318`、`internal/deps/pyyaml_dump.go:281`、
      `internal/cli/pyvalue.go:97/99`（`pyStr` —— 就是 `cliNotYet["config_list"]` 那 **2 行**
      repr 差异的根，第 173 / 178 条同族）。
      **为什么以前看不见**：这 7 份与共享原语**错得一模一样**（都是 Go `'g'` 档的阈值 6）⇒
      任何"两侧对账"的金标都**一致** —— **错得一致 = 一致**。P3 第七块只把共享原语那一份修对，
      这 7 份**当场**从"与 Python 一致（其实是都错）"变成"与 `pyjson.FormatFloat` 不一致"。
      **现有金标还没有覆盖**：没有一条用例落在 **`|exp| ≥ 6`**（大浮点）上 ⇒ `go test ./...`
      修完仍然**全绿** —— **绿不代表收敛了，只代表这一层没被测到**。
      教训/判据：① **修共享原语之前先数"同一判据有几个实现"**（这是**第 176 条**"先数原语、再定
      闸门数"的同一问句，数的是**实现**而不是闸门）；② **收敛要单独一轮**，且必须与
      "给相关路径补 `|exp| ≥ 6` 的金标用例"**绑在一起做**（否则修完仍然只有共享原语那一份被覆盖）；
      ③ 反向的推论更值钱：**"很多地方都这么写"从来不是"这么写是对的"的证据** ——
      它的代价在**修其中一份的那一刻**才到期，而且到期时**没有任何一条测试会红**。
      断言者：**待收敛清单**（`DECISIONS.md` **D36**，含 7 个文件:行号）+ `handoff/CURRENT.md` 下一步第 1 条。

<a id="199"></a>
199. **交叉编译会把源码路径烘进二进制 ⇒ 真机验收程序不许用 `internal/golden.Load` 定位金标**
      （P3 第八块，实测）：
      `internal/golden.Load` 靠 `runtime.Caller` 找仓库根 ⇒ **编译期的源码路径**进了二进制。
      在沙盒里（`/home/suifeng/new_project/deployfix`）交叉编译出 Windows 版 `38-accept.exe`，
      拿到**真机**上跑：`golden.Root()` 给的是 `\home\suifeng\new_project\deployfix\...`
      ⇒ 读 `testdata/golden/<域>/*.json` 直接 `open` 失败（**验收程序在"装配自查"那一步就红**，
      业务判据一条都没跑到）。
      纪律（`acceptance/32` 起就有，本块第一次把"**为什么**必须这样"写成实测证据）：
      **验收程序一律按 cwd（仓库根）读 `testdata/golden/<域>/*.json`**，不用 `internal/golden.Load`。
      教训：**"定位从哪来"也是环境的一部分** —— 凡是靠**编译期常量**承载的定位
      （`runtime.Caller` / Python 的 `__file__` / `go:embed` 的相对根 / 写死的工作目录），
      **交叉编译 + 换机器**就会变；单测里它永远对（编译与运行在同一棵树），只有**真机**才现形
      （与**第 194 条**"全树级检查不属于任何一个包"同一问句的另一面：那条问"检查住在哪"，
      这条问"**路径从哪来**"）。

<a id="200"></a>
200. **框架的默认行为也是契约的一部分 —— "用最接近的 Go 写法"在方法判定上就是错的**
      （P3 第八块，金标 + 真机实测）：
      Starlette 这一版**不给** `GET` 路由自动加 `HEAD` ⇒ 参考实现 `HEAD /` 是
      **`405` + `Allow: GET` + `{"detail":"Method Not Allowed"}`**；而 Go `ServeMux` 的 `GET`
      模式**会**匹配 HEAD（`GET /{$}` 照样服务 HEAD）⇒ 直接照搬会回 **`200` + 首页 254152 字节**。
      修法：方法判定**自己写**（`internal/webstatic.MethodNotAllowed`），判据取**金标里那条实测响应**
      （`index_head` / `index_post` / `index_put` / `index_delete` 四档），**不是**"框架文档说应该差不多"。
      教训：**"两边框架的默认行为"是迁移差异的固定产地** —— 与**第 1 条**（`encoding/json` 会转义
      `<`/`>`/`&` 而 Python 不转）、**第 4 条**（Go `Decoder` 忽略尾随垃圾、Python 报错）同族：
      **迁移时对齐的是"参考实现实测出来的字节"，不是"两边最像的 API"**；
      "最像"这个直觉恰好会在**默认行为**这一层失效（那里两边都"没写代码"，于是没人去看）。

<a id="201"></a>
201. **产品命名（可执行文件名）是行为判据的一部分 —— `engine stop` 的防 pid 复用靠的是
      "cmdline 里出现 `deployfix`"**（P3 第八块，探针实测）：
      `internal/engine` 的 `stop` 在杀进程前核"这个 pid 真是我们的引擎吗"，判据是
      **目标进程的 cmdline 里出现 `deployfix`**（防 pid 复用）。探针把 CLI 编成
      `/tmp/df-webstatic-cli`（名字里没有 `deployfix`）之后：`engine stop` 回
      `不是 DeployFix 引擎，拒绝终止（可能是 pid 复用）`、`rc=1`，而**引擎残留在端口上**
      （下一轮 `engine start` 于是撞端口）。
      影响：真机验收用的 CLI **必须**叫带 `deployfix` 的名字（`build_38.sh` 产出 `38-deployfix` /
      `38-deployfix.exe`），验收程序另加一道"残留进程"兜底。
      教训：**改名 / 换位时要问一句"有没有哪条判定在认这个名字"** —— 名字在这里当**身份**用
      （安全护栏的一半），不是装饰；它同时也是"产物名 = 契约"这类改动的隐藏耦合面
      （与 `internal/release` 的"改名换位"那一半、**第 33 条**"金标冻不住装配"同问句：
      **判据住在装配层，而装配层的输入里有名字**）。

<a id="202"></a>
202. **`inner.sh go` 不支持多包 —— 脚手架的位置参数语义就是它自己的契约**
      （P3 第八块，工具纪律）：
      `inner.sh go <包> [测试名]` 的**第二个位置参数是 `-run` 的测试名**，所以
      `inner.sh go ./internal/a ./internal/b` 会把第二个**包名**当成 `-run` 的过滤串 ——
      要么一条都匹配不到、要么**静默少跑**（**少跑 ≠ 红**）。
      一次跑多个包只有 **`inner.sh vet ./a ./b`** 这条入口（它本来就收多个包）。
      正确形状：多包内循环 = 对每个包各跑一次 `inner.sh go`。
      教训：**不要把"另一个模式收了多包"外推成"这个模式也收多包"** —— 参数位相同 ≠ 语义相同；
      这类误用的输出长得像"通过"（与**第 194 条**"只跑 scoped 的轨道看不见全树检查"同族：
      代价都是**静默少跑**，判据都是"**我到底跑了什么**"而不是"跑出来了什么"）。

      **同族第 3 次（P4 第五块）**：探针脚本把 `-run` 的测试名**多打了一个字母** ⇒
      `go test` 回 "no tests to run"、输出只剩 `ok deployfix/… 0.006s` ⇒ 被当成"没红"
      （**"少跑 ≠ 红"又一次兑现**）。修法：探针只许用**能被 `-v` / `--collect-only` 证明
      跑到了**的测试名，并且每次打红前先确认"这一条测试真的存在"。

<a id="204"></a>
204. **"登记里的归因"也要像判据一样实测复核 —— 一条错误的归因会让整轮做错地方**
      （P3 第九块，**本轮最重要的订正**）：`DECISIONS.md` D36 与 `§13.11` ⑤.6 把
      `cliNotYet["config_list"]` 那 2 行差异的根写成"`internal/cli/pyvalue.go:97/99` 的**浮点文本**"。
      P3 第九块照它做之前先实测：把 `config_list` 挪进 `cliCases` 后 `TestGoldenCli` **当场红**，
      而差异是 `[{'name': 'api',` vs `[map[api_key:sk-…` —— 那是 **dict repr**（Python 保插入序 +
      单引号 vs Go `map` 无插入序），`config_list` 的 77 行里**一处浮点都没有**。
      ⇒ 登记照原样写着"浮点"，而**真正的判据是"有序 TOML 解码 + dict 形状"**（另一条判据、另一轮）。
      教训：**"未迁移 / 待收敛"的登记里有两种东西 —— 事实（哪一行、多少例）与归因（为什么）——
      前者可以直接信，后者必须像判据一样复核**。写登记的人当时可能只看了症状
      （"这两行对不上"）就归了因（"浮点文本"），而**归因错 = 下一轮白做**。
      **同族第 2 次复现（P3 第十块，同一族的另一半）**：登记里的**前置条件**也会过期 ——
      `agentstdio` 的 `Classify` 登记写着"卡在 `intake/intent.py`"，本轮 intent 迁完后
      它就**可接了**（只更新理由不接线 ⇒ 登记变成"过期理由"）；而 `/api/ask` 的登记也写着
      "卡在 `intent.py` + `deploy_options.py`"，三件都迁完后实测**还缺 ask 本体 + 6 个 helper**
      ⇒ **"卡在谁身上"那一栏必须逐轮复核**（复核方式：顺着登记的模块名去看它**还**缺什么，
      而不是照抄上一轮的结论）。

<a id="205"></a>
205. **"一个助手同时服务两个判据"比"两份实现"更隐蔽 —— 读起来像复用，其实判据错**
      （P3 第九块，顺手抓到的第 8 处）：
      `internal/settings.formatNumber` 的 float 档原来**转调** `formatG`（= `{:g}`）。
      而参考实现 `settings.py:212` 的 f-string 里 `{number}` **没有格式说明符** ⇒ 那是
      `str(float)`（= `repr`）—— **同一个 f-string 里两个判据同框**：
      `{item.minimum:g}` 是 `{:g}`、`{number}` 是 `str()`。
      读代码时 `formatNumber → formatG` 看起来是"复用已有助手"（比"抄一份"干净得多），
      所以它**在"两份实现"的审计口径下根本不会浮出来** —— 直到把共享原语 `FormatFloat`
      修对之后，`|exp| >= 6` 与"多于 6 位有效数字"两处才开始**真的写错**（第 198 条兑现）。
      教训：**审"同一判据有几份实现"时，要按"判据"去找它的每个消费者，而不是按"函数名像不像"**
      —— 一个函数被两个判据共用时，它服务谁取决于**调用点那一句的语义**
      （这里是"f-string 有没有格式说明符"），不取决于函数名。
      **同族**：第 195 条（`FormatFloat` 的阈值）与第 198 条（多份第二实现）是同一条链上的三件事
      —— **判据先数清（几层）、再定位实现（几份）、最后查"谁在替谁做决定"（谁被谁转调）**。

<a id="206"></a>
206. **"没进过任何迁移清单"的模块会一直缺席 —— 迁移清单要按"引用者"反查，不能只按调用链枚举**
      （P3 第十块）：P2 第十八块"补盲"才查出三个**从来没进过清单**的模块
      （`intake/intent.py` 177 行 / `intake/deploy_options.py` 329 行 / `intake/env_requirements.py`
      277 行）。它们**不在任何一条链的中间** —— 只出现在 `/api/ask`、CLI（`doctor` / `ask`）
      与 Agent 入口（`agent_stdio.py`）**三条不同入口的第一跳**；而迁移清单是**按链**枚举的
      （protocol → config → … → engine → CLI → stdio → Agent），链上没有它们的位置。
      代价：`web/app.py` 的 `notYet` 与 `internal/cli/notmigrated.go` 各挂了一条
      "卡在补盲模块"的登记，**挂了整整三块**（P2 第十八块 → P3 第十块）。
      判据：**枚举迁移面时，"按链"只能覆盖主干**；补全覆盖面的可靠做法是**按引用者反查** ——
      列出"被两处以上入口引用、且自身不在任何链的中间"的模块（这三个的引用者分别是
      `cli/main.py` / `web/app.py` / `agent_stdio.py`）。
      落地形状（本轮）：一模块一金标域（三个域），每个域都从**真参考实现**生成；
      并把"谁引用它"写进 `DOMAINS` 的注释（下一轮查"还能不能接"时有据可依）。

<a id="207"></a>
207. **探针"没红"必须先查清是「判据有洞」还是「参考实现的分支冗余」——两者结论相反**
      （P3 第十块）：本轮两个本该变红的探针没红，查下去是**两种完全不同的原因**：
      ① **判据有洞**：把 `ComposeHostPort` 的"离开 `ports:` 段"判定从 `indent <= keyIndent`
      改成 `indent < keyIndent`，既有 12 条 compose 用例**一条都没覆盖到**那个差异
      （`ports:` 后面紧跟的 `image:` 反正不匹配端口写法，两侧结果一样）⇒ **补一条用例**
      （`compose_host_port_same_indent_key_exits`：同缩进的键后面跟一行**深一层**的
      `- "7777:7777"`），探针立刻变红；
      ② **参考实现的分支冗余**：`env_requirements._satisfied` 的 `if ">=" in need_spec` 那一支
      与"系列语义"那一支**数学等价** —— `have[:len(need)] >= need` 与 `have >= need` 在
      元组比较下结果恒同（前缀全等时一个说"等长即真"、另一个说"更长即真"，都真）⇒ 这一处
      **不可能**被任何探针打红。正确处置：**如实登记"这两个分支是冗余的"**（写进 docs），
      **不是硬造一条用例假装它有意义**，也不是换个地方再打一遍。
      教训：**探针的价值不只是"拦住缺陷"，还是"给判据面做体检"** —— "没红"这个信号必须
      解释清楚（覆盖缺口 → 补用例；分支冗余 → 记进文档），**不许**用"换个探针"糊过去。

<a id="208"></a>
208. **「用例声明不全 ⇒ 判据空转」：假件少喂一张表，判据一次都没被走到（看着绿、其实什么都没判）**
      （P4 第五块，反证时抓到的；**值得单列**）：
      `win_setup.payload_zip` 的判据是"四个 glob 的**优先级** + 按内容确认（里面真有 `DeployFix.exe`）"，
      形状是 `[p for p in glob(...) if p.is_file()]`。那 5 条用例在假文件系统里**声明了 `glob`
      的返回值、却没声明 `files` 那张表** ⇒ 候选表**恒空** ⇒ `_looks_like_payload` **一次都没被
      走到**。金标照常生成、`regen --check` 照常"一致"、Go 侧重放照常 `ok` —— **两侧一致地什么都没判**。
      为什么它比"断言写松"更隐蔽：断言还在、用例还在、金标还在、覆盖计数也还在，
      唯一的问题是**输入让判据空转**（"先过滤再判定"那条链上，过滤面是空的）。
      做法（三条）：① 凡"先过滤再判定"的判据，**过滤面必须是显式的假件字段**（这一层是 `files`），
      不许让它跟着上一个字段的默认值走；② 每个这样的判据至少要**一条用例让过滤面非空**
      （本轮补的就是这一条）；③ 反证要**打到过滤面**上（候选"声明了 `glob` 但 `files` 里没有"
      ⇒ 探针必须红）。
      同族：第 68 条（"假文件系统不许吃掉仓库里的数据文件" ⇒ 判据全空）、第 190 条（"假件的
      次返回值语义会静默走样"）—— 那两条是"假件**喂错**"，这一条是"假件**少喂**"。

      **⭐ 已升级为「开工前必看」级（第七批合并轮，2026-09-21）—— 同一坑第 2 次现形**：
      P3 第十二块（`/api/ask`）的反证 ① **第一遍"没红"**，查清后是**真实的判据空洞** ——
      `_location_warnings` 的"特征文件交集"分支（`internal/web/askhelpers.go` 的
      `for _, name := range AskProjectMarkers { if names[name] { marker = true; break } }`，
      `marker == false` 时才吐那句"目录里没有检测到项目特征文件"的诚实提醒）
      **一条用例都没走到**：30 条用例的假文件系统里，那几个特征文件名**一个都没声明**
      ⇒ 循环体从未进入、`marker` 恒 false、**那条判据一次都没被判过**。
      补一条用例 `location_no_project_markers`（**29 → 30**）后**立刻先红后绿**。
      与第 208 条**同一个坑**（"用例声明不全 ⇒ 判据空转"），只是这次的"空转面"是
      **假文件系统的文件集合**，上一次是"`glob` 的候选表"。
      ⇒ **纪律（开工前必看）**：**反证第一遍不红，先怀疑"判据没被走到"，而不是先怀疑"探针写错了"**。
      顺序反了会付出两种代价：把**覆盖漏洞**写成"参考实现分支冗余"（第 207 条那种结论 ——
      那个结论有时是对的，但必须有证据），或者"换个探针再打一遍"把洞留下（**假绿**，
      第 91 / 102 / 151 / 163 条同族）。
      回答"判据到底走没走到"的唯一可靠做法是**看它读的那一面是不是空的**
      （候选表计数 / 假件里声明了几个特征文件 / 让分支真的走两次），
      **不是**看测试绿不绿（第 95 条 `rc ≠ 判据`、第 210 条"红了也要看红的是什么"是同一族的两面）。

      **⭐ 同族第 3 个形态（第九批 · P3 第十五块，2026-09-22）—— 「假件给恒等输入」与「判据去看异步中间态」**：
      桥表单测 `internal/web/remotebridge_test.go` 第一版有两处**看着绿、其实在量空气**的判据
      （该文件 `:22-27` 与 `:116-120` 的注释就是这一课落下的）：
      ① **假 `NewID` 永远回同一个 id** —— `id` 是桥表 `items` 的**键** ⇒ 后一条桥**覆盖**前一条 ⇒
      一串"应该有 N 条桥 / 某条桥还在"的判据其实**只在一条桥上看**：全绿，而它想量的事一件也没量到；
      改成计数器（`fmt.Sprintf("%010x", serial)`，形状仍是 `r` + 10 位十六进制）之后判据才落到对象上。
      ② **被测对象是异步收尾的**：`RemoteBridges.Start` 只负责起 goroutine、`done` 是**稍后**落的
      ⇒ 第一条判据变成"看调度快慢"的（沙盒里实测红过一次：不是代码错，是判据在竞态）；
      补 `waitBridgeFinished()`（轮询到 `Done()` 为真、5 秒上限）才把判据钉在**事实**上。
      与原始形态同源：**"绿"说的是"这条判据没被触发"，不是"它管的那件事是对的"** ——
      原条是"假件**少喂**一张表"、第 2 形态（第七批：假文件系统里一个特征文件名都没声明）是
      "**空转面**换了个地方"，本形态是"假件喂**恒等值**"与"判据去看**异步中间态**"。
      处置口径与第 208 条原条一致：把那个**空转 / 不确定的面**变成**显式的、可控的输入**。

<a id="209"></a>
209. **跨包「实现已迁、登记没销」：父层拿不到子层实现时，正解是「谁装配谁注入」，不是造第二份**
      （第六批合并轮结清的一笔跨包旧账；**D29 族的新形态**）：
      `win_setup.unregister_arp` 的真实现从 P4 第五块起就在 `internal/install/win/arp.go`，
      而父层 `internal/install` 的 `Deps.UnregisterARP` **一直是个回 `NotMigratedError` 的桩** ——
      于是"Windows 卸载时清 ARP 条目"这条路**看起来是"未迁移"，实际是"已迁但没接"**。
      根因是**导入方向**：`internal/install/win` 已经 import 父层（四个客户端动作 + `ExtractZip`
      薄转发），父层反过来 import 它就是一个**包环**（Go 不允许）。
      **唯一错的做法**是"为了销账造第二份删除实现"（D29：造一条参考实现里不存在的判据 / 实现）。
      两条正解：① **调用方装配处注入**（本轮落地：`win.System` 里
      `wireParentUnregisterARP(&base, deps)` 覆盖父层那一格 —— 闭包捕获的是**同一个变量**
      `base`，赋值发生在任何调用之前 ⇒ `install.ClientUninstall` 走的就是注入后的那一份）；
      ② 父层改动（给 `SystemOptions` 加一个可选钩子 —— 本轮**没**这么做：那会把"装配处漏注入"
      变成一条只在运行时才发现的默认值，而现有形状下漏注入会**响亮**回错）。
      **登记怎么处置：不删、订正。** 它从"功能没迁"降级成「**装配缺省**」（父层 `System()` 那份
      仍在，谁不注入就拿到响亮的 `*NotMigratedError`）；**删掉它反而是假账** —— "归零"会把
      "这里还有一个必须由调用方填的洞"一起抹掉。
      **守卫（缺一不可）**：结构面（`go/parser` 断言 `System()` 调了那个注入函数）+ 行为面
      （注入前父层那格是"未迁移"、注入后**不再是**）+ 本层登记表里**不再**出现 `unregister_arp`
      （跨平台同判据：Linux 回 `nil`、Windows 闸门关着回 `GateClosedError`，两者都不叫"未迁移"）。
      教训升级：**"未迁移"这个标签本身也要能被证伪** —— 每轮收尾问一句"这条登记里的实现，
      全树里真的不存在吗？"（`grep` 一次就够）。第 204 条证伪的是"**归因**"，这一条证伪的是"**登记**"。

<a id="210"></a>
210. **反证「红了」也要看红的是什么：编译错误 / 打错名字都不是"判据拦住了它"**
      （P3 第十一块，反证首版的两处瑕疵，如实记一笔）：
      本轮把"`env_patches` 合并顺序反了"改坏之后，探针**确实红了** —— 但红的是**编译错误**
      （改法多了一个未使用的变量），不是断言失败。**编译错误不算证据**：它证明的是"这段代码
      不合法"，而不是"这条判据认得出这个缺陷"；正确形状是**改法能编译、只有断言能发现**
      （本轮因此把改法换成"旧值优先"重打了一遍）。
      同族另一半在反方向：探针的 `-run` 测试名**多打一个字母** ⇒ `go test` 回 "no tests to run"，
      而输出长得像绿 ⇒ 被当成"没红"（**P4 第五块**，处置见**第 202 条**的同族合并）。
      两条合起来是一条纪律：**反证脚本要同时打印"跑了什么"与"红在哪一行"**，并且每次都回答
      "这次的绿 / 红是哪一条判据给的" —— `少跑 ≠ 红`（第 202 条）、`rc=0 ≠ 通过`（第 95 条）
      是它的另外两面。

     > **同族续记（第十二批 · S/T/U/W 四轨，2026-09-22）—— 四条新面孔，都是"这次的红/绿不是那条判据给的"**：
     > ① **判读器自己用子串匹配**：U 轨的 `probe_u.sh` 第一版写 `[[ $verdict == *"=PASS"* ]]`，
     >    而失败行里带着**判据自己的名字**、其中一条判据就叫 `SETUP_SELFTEST=PASS` ⇒ **FAIL 行也判成 PASS**，
     >    变异态的红被记成"没红"。修法：**整行精确比对**（`== "ACCEPT_RESULT=PASS"`）并把整行原文写进留档
     >    （`U/probe_u.sh:126-129`）。
     > ② **环境造成的编译失败被当成"红"**：多轨并行时别的轨的临时状态（`undefined: …`）让被测程序
     >    **编不出来**，而"没有 `ACCEPT_RESULT=PASS`"与"判据红"长得一样 ⇒ **假证据**。修法：反证脚本
     >    先分辨 `BUILDFAIL` / `undefined:`，命中就记 `ENV-INCONCLUSIVE` 并**退出 2**（不计数、不算红；
     >    `U/probe_u.sh:79-83`）—— 这是本条正文"编译错误不算证据"的**归因面**：还要问"**这个编译失败是谁弄的**"。
     > ③ **并发轨道的现场：两向污染**。W 轨的长跑 `-race` 放在**共享沙盒**里，跑到一半被别的轨
     >    `rsync --delete` 抹掉 ⇒ **白跑/假绿**（修法：换本轨私有快照目录 `~/new_project/w_race`，
     >    `W/race.sh:7-11`）；反向那面是 T 轨的**假红** —— 快照式 `race.sh` 拍快照时**不持 flock**
     >    （锁保护不了它），与 T 自己正在跑的变异探针并发 ⇒ `t_racefix_r2` 那一轮 `internal/web`
     >    红在**变异体**上（`FAIL TestApprovalHandlerPrefersLocalPolicy`），干净那轮是 `t_racefix_r3`。
     >    ⇒ 判读法：**先看红在哪一条判据上**，红在"我正在变异的那条判据"上 = 假红。
     > ④ **源树没同步的"红"也不是红**：T 的 `probe_t.sh::sync_and_test` 每次跑测试**之前**先 `cmp`
     >    D: 与沙盒里那一份，不一致就判「判据不可信」并 `rc=9`（与"测试真的失败"分开）。
     > ⇒ 四条合起来是本条正文的加强版：**"这次的绿/红是哪一条判据给的、在哪个源树上给的"**
     >    要成为每条反证脚本的**必答项**（与第 **212 / 232** 条同族）。
<a id="sec7"></a>
<a id="211"></a>
211. **假件要照抄「被引用的名字」，还要按「求值时机」数方法 —— 两条都只在假件上才看得见**
      （P4 第五块，⑧ 的第 3 与第 5 条合成一条）：
      ① **少一个属性，`except` 子句自己会抛**：假 `zipfile` 少了 `BadZipFile` ⇒
      `except (OSError, zipfile.BadZipFile)` 在**求值异常元组**时抛 `AttributeError` ⇒
      整组用例变成 `{"error":"<EXC>"}`，看起来像"参考实现在这一条上坏了"。
      ⇒ 假件要照抄**被引用的**名字（属性 / 异常类 / 常量），不只是**被调用的**名字。
      ② **默认参数会被提前求值**：`getattr(sys, "_MEIPASS", Path(__file__).resolve().parent)`
      里那个 `Path(__file__).resolve()` **每次都算**（`getattr` 的默认值是**普通实参**）⇒
      假 `Path` 上少一个 `resolve` 就让整组用例红。
      ⇒ 数"假件要实现哪些方法"要按**求值时机**（源码里会被走到的那一行），
      不是按"结果用不用得到"。
      同族：第 68 条（假文件系统）、第 190 条（次返回值语义）、**第 208 条**（少喂一张表）。

<a id="212"></a>
212. **「二手信号」不可信：报告 / 汇总 / 状态栏都是转述，判据必须落回一手观测**
      （第七批合并轮，2026-09-21 —— **同族第 6 次现形**，按本族已有编号计：
      第 95 / 204 / 208 / 209 / 210 条 5 处 + 本条 = 第 6 处）：
      这一族此前各自以不同面貌现形（`rc=0 ≠ 通过`、归因被证伪、判据空转、登记与实况不符、
      "红了"要看红的是什么），本批量到**两个新面**，本质都是"把转述当成观测"：
      ① **「轨道报告了」≠「轨道停下来了」**（本批最贵的一处）：一条并行轨道发了**完整的
      阶段报告**、成果也已提交，父代理据此**启动了合并轮** —— 而它**还在继续写**
      （之后又落了 `acceptance/40/main.go` 的 ⑫.6 结构守卫）。"两个写手同树"的后果是具体的：
      `git add -A` 会把半成品一起提交、全量闸门会读到不完整的代码（本批因此把合并轮的顺序
      改成"先做不碰它在写的那几个文件的部分"）。
      ⇒ **判据只能是父代理侧一手查询**：`list_agents` 显示该轨道 **`ready`**（或轨道侧显式
      声明停止）。**"我收到报告了"不是判据**。
      ② **报告里的字面结论 ≠ 实测**：同一批的报告里"守卫 **182** 条"与"`winservice` **14 个
      函数**"都被实测证伪 —— `pytest tests/test_go_golden.py --collect-only -q` 实测 **180**
      （60 域 × 3）、`grep '^def ' winservice.py` 实测 **24 个函数 + 2 个 dataclass**。
      ⇒ 凡**数字类**结论，只认**当场跑出来那条命令的输出**（本批把"以 `--collect-only` 实测为准、
      别照抄报告口径"写进了 `_scratch/verify_remote.sh` 的文件头注）。
      做法（三条）：① 任何"要不要进入下一步"的判据都写成**一手查询**
      （`list_agents` / `--collect-only` / `grep -c` / `sha256sum` / 文件 mtime），
      不写"某人说 / 某报告写 / 状态栏显示"；② **转述只能当线索**，落盘（提交 / 写文档 / 报结论）
      之前必须自己复现一次；③ 复现不出或口径对不上时，**按实测订正登记**（订正、不删 ——
      与第 209 条同一处置）。
      **本条不另开多个号**："报告 ≠ 停止"与"报告里的数字 ≠ 实测"是同一个坑的两个面。
       > **同族续记（第十三条轨道 · 合并轮，2026-09-22）—— 派活时写的**命令**也是转述**：
       > 合并轮在任务书里写 `ACCEPT_ONLY=32,60,61`（语法上"看着对"），而那个脚本当时只认**单个子串**
       > ⇒ **一个程序都不会跑**（现场与修法见第 **224** 条的续记；`run_all_acceptance.sh:168-169`
       > 把那句旧口径留了痕）。给别人的命令**没被跑过**，它就和"报告里的数字"一样是**二手信号**。
       > ⇒ 第 ② 条（"报告里的字面结论 ≠ 实测"）扩一维：**"我写在任务书里的命令"也是字面结论** ——
       > 给出去之前**自己跑一次**（哪怕只跑"选择 / 匹配"那一段，像
       > `_scratch/round_batch13/verify_accept_only.sh` 那样把匹配逻辑摘出来独立跑），
       > 或者把**解析口径**逐字写清（子串？多值？分隔符？大小写？）。

<a id="213"></a>
213. **守卫自身也有「强度上限」：判据是字符串字面量时，死代码照样绿 —— 要如实登记它拦的是什么**
      （P3 第十二块实测 + 第七批合并轮登记）：
      `acceptance/40` 的 `routeRegistered()` 用 `go/parser` 在 `internal/httpapi` 里找
      `"/api/ask"` 这个 `BasicLit`。⑫.5 那条守卫**翻过来**（"路由必须注册"）之后，它拦的是
      "**谁把注册删了**"；但把注册改成 `if false && …`（成了**死代码**）时它**照样绿** ——
      字符串还在 AST 里。
      ⇒ 纪律：**每条结构守卫都要能回答"它拦的是哪一类缺陷、拦不住哪一类"**，并把答案写进
      守卫自己的注释与 docs（本条即该登记）。**处置不是"再加一条更花哨的判据"** ——
      "端点真的没注册"要靠**跑起来**判：`http` 域金标重放（`ask_bad_payload` 的 **404 ≠ 422**）
      + 真机 `acceptance/311` 真发一次 `POST /api/ask`。
      同族：第 194 条（全树级检查不属于任何一个包 ⇒ scoped 轨道看不见）、第 96 条
      （PS 5.1 的静默早退）—— 都是"检查在，但**覆盖面比你以为的窄**"。
      **"绿"只证明"这条判据没被触发"，不证明"它管的那类缺陷不存在"。**

<a id="214"></a>
214. **结构面白名单要连「落点」一起判：同一个函数名既能合规也能违规**
      （P4 第六块，D4「提权步骤永不代跑」的结构守卫）：
      规则是"实参里出现 `…ElevatedSteps` 的调用，被调用者必须在白名单内" ——
      白名单含 `append`（把提权步骤**列出来**是正当的）。但 `append(result.Ran, …)` 同样是
      `append`，**却是 D4 违规**（把提权步骤塞进"已执行"那个列表）。
      只判"被调用者名字"的白名单**会把这条违规放过去** ⇒ 白名单条目必须带**落点**维度：
      是 `append` 时，要求落点是 `…Blocked`（本轮 `guard_test.go` 的
      `TestElevatedStepsAreNeverExecuted` 就是这么写的）。
      教训：**"名字级"白名单天然可被同名滥用绕过**；写白名单时逐条问
      "这个函数名在**别的落点**上会不会变成违规"。
      这也是反证 ① 打的那一处（`probe_46_winservice.sh`：把落点从 `Blocked` 改成 `Ran`
      ⇒ 结构守卫必须红）。

<a id="215"></a>
215. **「未迁移」的类型名本身会变成假账：实现全迁完之后要删掉它，换成"真在报的那件事"**
      （P4 第六块销的两笔账之一）：
      `ErrWinserviceNotMigrated` 是 P2 第二十一块留下的"其余机制未迁"的响亮错误。
      P4 第六块把 `winservice.py` 的六种机制**全部**迁完之后，这个类型名就成了**假账** ——
      代码里再也走不到它，但读者（尤其是下一轮接手者）看到它就会以为"这里还没迁"。
      ⇒ 处置：**删掉它**，换成 `ErrWinserviceUnknownMechanism`（**拼错的机制名** ——
      那才是这一层真的会报、且用户能看见的事）。
      与第 209 条的分工：**209 是"登记没销"**（文档 / 登记表里那句话与实况不符），
      **本条是"实现在，但标识符自己还在说谎"**（代码里的名字成了假账）。
      判据：每轮收尾问一句"**这个名字现在还能被走到吗？走不到 ⇒ 它是登记还是假账？**"
      —— 与第 209 条的"这条登记里的实现，全树里真的不存在吗？"是一对。

      > **同族续记（第十二批 · V 轨，2026-09-22）—— 假账不止在"名字 / 判据"上，还在**产品数据字段**里**：
      > `install.json` 的 `runtime_managed_by_uv` 一直写死 `false` —— 因为 `--from-uv` 整条路原来是
      > "未迁移"，**那一格没人管**；落地后它必须等于 `from_uv`（更新器 / 卸载按它决定动不动 uv 的托管
      > 目录）。抓到它的不是人，是**金标第一次接线那一跑**（`testdata/golden/install` 的
      > `eng_install_from_uv`；反证 ③）。⇒ 新面：**"某条路未迁移"的代价会顺着数据契约传染** ——
      > 沿途每一个"反正在这条路上，先写死 / 先跳过"的格子都成了假账，而它们**不在任何判据的视野里**。
      > 所以销账的动作是**逐格重看这条路上的所有契约**（不只是删掉那个类型名 / 登记），
      > 并且**优先靠金标接线判据去撞**（与第 **221** 条同族）。
<a id="216"></a>
216. **顺序依赖的注入「单域绿、全量红」：顶掉一个模块要连「包属性」一起顶**
      （第七批合并轮把新域注册进 `DOMAINS` 之后**第一次实测到**；同族：第 47 / 151 / 163 条。
      **本条同时是「红项被推迟到合并轮才第一次暴露」那一族的第 7 次现形** ——
      族谱见 **第 194 条**（D31 的 3 处 `PERF401` → D32 的 1 处 `F401` → D33 的
      `internal/proc` 源码守卫 + `gofmt` → 第六批的 `ruff I001` → **本批**），
      而这一条记的是该族的**新形态：不是 lint、不是全树守卫，而是"注册动作本身"**）：
      `testdata/golden/winservice/regen.py` 原来只顶 `sys.modules["deployfix.winhost"]`。
      参考实现 `winservice.status()` 里写的是 **`from deployfix import winhost`** ——
      这条语句走的是**包对象上的属性**（`deployfix.winhost`），**属性命中就不查 `sys.modules`**。
      ⇒ 只要同一趟进程里**别的域**先 `import` 过真的 `deployfix.winhost`（`diag` / `engine` /
      `envfp` / `gc` / `toolchain` / `verify` / `winhost` / `clientshell` … 的 regen 顶层都写着
      `from deployfix import winhost`），包属性就留着**真模块** ⇒ `status()` 打的是真 winhost
      （Linux 上回 `NOT_INSTALLED`）⇒ 本域金标红。
      **症状的形状值得记**：**单域跑绿、全量 `pytest` 红** —— 第一次跑
      `pytest tests/test_go_golden.py -q` 只有 `winservice` 一条红，把它单独选出来跑就绿。
      **为什么拖到这一刻才现形**：本域在第七批合并轮之前**根本没注册进 `DOMAINS`**
      ⇒ 它从来没有"在同一进程里跟在别的域后面跑"过 —— 这是"红项被推迟到合并轮才第一次暴露"
      （D31–D39 那笔机制代价）的**新形态**：不是 lint、不是装配，而是
      **"注册动作本身暴露出来的顺序依赖"**（登记进 `DOMAINS` 才第一次真的被跑）。
      处置（照抄 `clientshell` 域已有的同一条处置）：**包属性与 `sys.modules` 两项都要顶、
      都要还原**，并把它**登记进 `_snapshot()`**（本域 9 项 → **10 项** —— `_assert_restored()`
      的键集自检跟着就看得见它）；"原来没有这个属性"要用**哨兵对象**表示、还原时 `delattr`
      （**不是**塞一个 `None`：那会把"属性不存在"变成一个存在的假属性，下一轮就分辨不出来）。
      判据（缺一不可）：① 修完**全量** `pytest tests/test_go_golden.py -q` 绿；
      ② 契约文件（`expected.json` / `cases.json`）**逐字节未变**（sha256 前后相同 —— 修的是
      **注入面**，不是契约）；③ `ruff` 对该文件干净。
      教训升级：**"这个域注册之后还会不会绿"本身就是一条判据** —— 新域单跑绿**不等于**
      注册后在全量进程里绿（与第 212 条"报告 ≠ 一手观测"同一个方向：**单域绿也是二手信号**）。

<a id="217"></a>
217. **命令的副作用会落在仓库根：`.gitignore` 挡得住 `git status`，挡不住"仓库里真的多了个东西"**
      （第七批合并轮实测 + 两次同族历史，**合并成一条**）：
      本批的形态：`go build ./internal/… ./acceptance/40` 这类**多包构建**会把 **main 包的产物
      写到 cwd** ⇒ 仓库根多出裸编译产物 `40`（**16.5 MB** ELF）与 `40.exe`（**16.7 MB**）。
      两个产物的**可见性不一样**，这才是坑：
      * `40`（没有扩展名）在 `git status` 里是 `?? 40` —— 看得见；
      * `40.exe` 被 `.gitignore` 的 **`/*.exe`** 挡住 ⇒ **`git status` 里什么都不显示**。
      ⇒ 只看 `git status --porcelain` 会得出"工作区干净"的结论，而仓库里躺着 16.7 MB。
      **同族历史（至少三次，同一个形状）**：
      ① `.gitignore` 自己留着的实证 —— **v0.24.0**：Windows 构建工具把**未展开的环境变量**
      `%SystemDrive%` 当目录名写进仓库根（所以有一条 `%SystemDrive%/` 的忽略规则）；
      ② 父代理记录里的 `=799`（同一类"命令落点没写死"）；
      ③ 第六批 P4 第五块的 `45`（同样是 `go build ./acceptance/45` 的裸产物）。
      做法（三条）：① **构建命令显式给 `-o`**（落到 `_scratch/` 或 `/tmp`），**不要**把多个包
      塞进同一条 `go build` 让它自己决定落点；② 收尾检查**不能只有 `git status`** ——
      加一层**一手列举**：`ls -la` 仓库根 / `git status --ignored --porcelain` /
      `find . -maxdepth 1 -newer <某个锚>`，因为**被忽略的路径是 `git status` 的盲区**；
      ③ 已经落下的产物**先删再提交**（本批 `40` / `40.exe` 都不在提交里；`git ls-files` 里
      没有任何被称为 `40` 的路径）。
      教训一句话：**"工作区干净"这个结论只在"你问的是哪一类东西"确定之后才成立** ——
      `git status` 是**一个视角**，不是仓库根文件清单本身
      （与第 212 条"报告 ≠ 一手观测"、第 194 条"scoped 看不见全树"同向：**换一个更窄的观测面
      就会看不见东西**）。

<a id="218"></a>
218. **"假设守卫在，但那条分支从头到尾没被走到" —— 反证会当场把它抓出来；补法是"逐个原语直接判"**
      （第七批合并轮两处实测；与**第 208 条同一个坑的第三面**，也是**第 194 条**的第二个面）：
      ① **判据在，分支没被走到**：`internal/winservice/system.go` 的写面**三个原语**
      （`MkdirAll` / `WriteText` / `Unlink`）各自都有"闸门关着 ⇒ 如实回 `ErrWriteGateClosed`
      + **零落痕**"这条判据，但 `TestGateClosedNeverTouchesPrimitives` 走的是 `Files` 那条路 ——
      `Files` 路径**先在 `MkdirAll` 上失败**就 `return` 了 ⇒ `WriteText` 的"闸门关着"那一支
      **一次都走不到**（`Unlink` 只有 `Removals` 那条路才走得到）。
      反证实测（`probe_batch7_negative.sh` ③）：只把 `WriteText` 的哨兵次序改坏
      （`writeCalls.Add(1)` 挪进"闸门关着"那一支）—— **没有红**。
      **补法（不是放宽探针）**：同一个测试里**逐个原语直接调用**，各自判"如实回闸门错" +
      "零落痕"（哨兵必须在闸门判定**之后**）。补完之后同一条探针**立刻先红后绿**。
      ② **判据住在另一个执行面**：`internal/web` 的 `/api/ask` **生产装配**（`Build()` 里的
      局部变量 `askDeps`）**在 `go test` 里没有"逐项非 nil"判据** ——
      `TestAskDepsWiresEveryInjectionPoint` 验的是**金标假件装置造出来的 deps**
      （`newAskFixture`），**不是 `Build()` 装的那一份**。实测：删掉 `web.go` 里
      `ReadMeta:` 那一行，`go test` **全绿**（只有 `acceptance/40` ⑫.6 的 `go/parser`
      扫描 + 真机 `acceptance/311` 看得见）。这是**如实登记**而不是"补一条测试了事"
      （补它要给 `Build()` 开一个"只给测试看的"取 deps 的口子 = 动生产代码）。
      教训：**"这条判据存在吗"要连三件事一起问** ——
      **①它在哪一层**（生产装配 vs 测试夹具）／**②它在哪个执行面**（`go test` / 真机验收 /
      内循环）／**③它那条分支真的被走到吗**（上游一个失败就会把下游整段短路）。
      同族三面：第 208 条 = "假件少喂"、第 194 条 = "检查住在别的包"、
      本条 = "**判据住在别的执行面 / 被上游短路**" —— 都是同一句话：
      **"绿"只说明"这条判据没被触发"，不说明"它管的那件事是对的"。**

> **第 219–221 条是「三轨并行 + 合并轮」（第八批：P3 第十三块 `internal/{httpapi,web,deployed,folderpick}`
> / P3 第十四块 `internal/kb` 写面 + Agent 的 W5 / W6 接线 / D 轨 `internal/diag` 脱敏加固）
> 提出的新真教训**，由合并轮**统一编号并去重**。三条都是**单独成立**的新判据 ⇒ 各占一条；
> **同族合并、不另开新号的一处**：「**红项被推迟到合并轮才第一次暴露**」的**第 8 次**现形
> **并入第 194 条**的族谱续记（那里已经是该族的账本；第 216 条那次是"注册动作"的新形态，
> 本批这次回到 **lint** 形态 —— 本批新增的 219 / 220 各自还有**近亲**，见各条末尾的"同族"）。

<a id="219"></a>
219. **「读面绿 ≠ 写面绿」：游标接口没有 `Close` ⇒ 结果集没收尾 ⇒ 同一条连接上的下一条**写**被池分到第二条连接、撞 `SQLITE_BUSY`**
      （P3 第十四块**第一次真跑写面**就撞到；B 轨实测，`internal/kb`）：
      `internal/kb` 的 `SQLiteCursor` 接口只有 `FetchOne` / `FetchAll`，**没有 `Close`**。
      Go 的 `database/sql` 里"行没读完 / 没关"就等于**那条连接一直被占着** —— 于是同一个 `kb.db` 上
      **紧接着**的写语句被**连接池**分到**第二条连接**，而 SQLite 同一时刻只允许一个写者 ⇒
      `SQLITE_BUSY: database is locked`。
      **为什么读面从没暴露它**：读面（`GetCaseBySignature` 等）的用法是"读完就 `Close()` **整条连接**"
      （连接一关，行集自然释放）⇒ 这条缺陷在只跑读面的十几轮里**一次都没现形**。
      写面不一样：**同一条连接上连着好几条语句**（建表 → 探测 → 三条写）⇒ 第一条 `FetchOne` 的行集
      还开着，第二条语句就来了；**第一次真跑写面**（真 sqlite 临时库）当场红。
      修法两条（**都不是契约**）：① **生产游标** `systemCursor.FetchOne` **读完一行即收尾**
      （`rows.Close()`）—— 纯 Go 侧的连接管理；② 可写 DSN 的 `busy_timeout` 设 **5000ms**
      （对位 Python `sqlite3.connect(timeout=5.0)`）。**读面的 `ReadOnlyDSN` 刻意不动**
      （它的形状有真机验收钉着：`?mode=ro` 结尾）。
      判据：`acceptance/48` ③.5（真机）+ 本轨反证 ⑦（把"读完即收尾"删掉 ⇒ **真机验收当场红**）。
      金标记的是 `fetchone` **这一次调用**本身（契约逐字节未变）⇒ 这条缺陷**只能靠真原语测试抓**。
      教训一句话：**"这一层一直绿"可能只说明"它的用法恰好绕过了缺陷"** —— 读面 / 写面对
      "连接生命期"的用法不同，绿的范围就不同。
      同族：第 **208 / 218** 条（"'绿'只说明这条判据没被触发"）—— 本条是它的**又一个面**：
      **同一条判据，换一个调用形态（读 vs 写）就失效**。

<a id="220"></a>
220. **判据对被测对象「不敏感」：按登记表「换算参考值以对齐有意差异」这一步对**两侧对称** ⇒ 摘掉规则两侧一起退化、照样逐字节相等**
      （D 轨脱敏加固实测**两处**；**第 213 条（守卫的强度上限）的同族第 2 次**，也是第 208 条的近亲）：
      背景：`diag` 域**新建**了 `allowed_differences.json`（**1 条**），Go 金标
      `internal/diag/golden_test.go` 的 `applyAllowedSwaps` 按登记把参考值里那段 `?token=<32hex>`
      **换算**成 Go 的 `?token=***`，再逐字节比对。
      ① **第一版反证的"金标用例"没红** —— 查清后是**判据本身的性质**：`applyAllowedSwaps` 对
      **参考值与 Go 值是对称的**（两边都换），所以**换算之后的比对对"规则在不在"完全不敏感**：
      把 `tokenQueryValueRe` 摘掉时两侧**一起**退化成"未脱敏"，**照样逐字节相等**。
      修法（**判据必须落在换算之前**）：`checkScrubRuleIsLive` 拿**换算之前**的 `got`，**反向**断言
      "那段 `token=<hex>` 真的没了 / `token=***` 真的在 / `token=abc` 真的没被误伤" ⇒ 摘掉规则**立刻红**。
      ② **第一版契约用例的形态选错了**：那时 `engine_log_text` 里写的是 `engine token=<值>`
      （键名式，**不归这条规则管**）⇒ 规则摘掉也毫无差别（**判据空转**，第 208 条同族）。
      修法：用例必须携带**真形态**（`?token=<32hex>`，取证自本机真 `engine.log` 的 3 条命中）。
      教训（两条，都可复用）：**①"判据存在"要连"它对被测对象敏不敏感"一起问** —— 凡是
      "按一张登记表**换算**之后再比"的判据，当换算函数**对两侧对称**时，**规则被摘掉是看不出来的**
      （对称操作会把差异抹平）⇒ 这类判据必须在**换算之前**加一条**单向**断言
      （"该抹的没了" **+** "不该抹的还在"）。**② 用例的形态必须来自取证**，不能凭"这里应该会出现
      token"写一个键名式的假形态 —— 形态错了，规则就永远测不到。
      与第 213 条的分工：**213 是"判据的强度上限"**（字符串还在 AST 里 ⇒ 死代码照样绿），
      **本条是"判据的对称性"**（换算把两侧抹平 ⇒ 规则没了照样绿）—— 都是
      **"'绿'不证明它管的那类缺陷不存在"**。
      处置落点：`testdata/golden/diag/allowed_differences.json`（1 条）+ `internal/diag/golden_test.go`
      的 `checkScrubRuleIsLive` + `acceptance/diag` 的 **1.9a 反空转**判据 + `acceptance/diag/probe`
      （未脱敏现场必须**真的含**那段明文）。
      同族：第 **208** 条（假件少喂 ⇒ 判据空转）、第 **213** 条（强度上限）、第 **218** 条
      （判据住在别的执行面 / 被上游短路）。

       **⚠ 同族第 2 个形态（第八批合并轮的阴性对照当场抓到，跨包）**：判据"对被测对象不敏感"还有
      **另一种成因 —— 装箱把 `nil` 抹掉了**：`internal/**` 的 16 个装配守卫文件那圈
      `[]struct{value any}` + `check.value == nil` **恒为假**（一手机制证明：`any(nil func) == nil`
      → **false**、`any(nil 命名 interface) == nil` → **true**，见 `_scratch/batch8_diag_folderpick_hole.sh`）。
      **本批实测**：`internal/folderpick` 丢掉 `LookPath` 之后 `go test` **全绿**
      （合并轮阴性对照的 ②′ "判据空洞登记"）。
      **教训的归属与订正**：这条的**根因属于第 69 条那一族**（"装箱后判空恒假" —— **同族第 4 次复现**；
      族谱续记、"235 行全部被 `Require()` 覆盖 ⇒ 15/16 个文件里只是冗余兜底、真漏洞只有 `folderpick`"
      的**订正**，都在**第 69 条**）；本条（220）只保留它作为"**判据不敏感**"的一个实例。
      **F 轨已在 `§13.23` 里治本**（真 `nil` 判据 + R1/R2 结构面守卫 + 例外表过期即红 ⇒ **D44**）。

      **⭐ 同族第 3 次（第十批 · B 轨，2026-09-22）—— 判据对环境**敏感错了方向**：**
      金标里的 markup 文本是**编码无关**的（它是参考实现的输出），而真机验收拿它与真实输出比时，
      必须先过**本机降级链**（`ui.SafeText` 一遍）：Windows 原生第一趟红在 `✓`→`OK`、`⏎`→`?`
      —— **不是实现错，是判据把「正确降级」当成了不一致**。
      ⇒ 与前两次的「对称退化」不同，这一次是**参照物少了必要变换**：跨平台复算金标文本时，
      期望值那一侧要走**同一套环境相关变换**。
<a id="221"></a>
221. **验收程序会**长期**腐坏，因为全量闸门根本不跑它：`verify_remote.sh` 里 `acceptance/**` 只被 `gofmt` 扫过、一个验收程序都没被执行**
      （E 轨本批独立体检确诊；第八批合并轮登记）：
      **一手事实（本合并轮复核过）**：`_scratch/verify_remote.sh` 里出现 `acceptance` 的**只有一行**
      （`gofmt -l internal acceptance tests`）—— 而 `go test ./...` **不覆盖 `acceptance/NN` 的 `main` 包**
      （它们是**程序**不是测试：要 `go run ./acceptance/NN` 才会执行）⇒ 全量闸门从头到尾**没有一步
      运行它们** ⇒ 每条 `acceptance/` 判据只在**它自己那一轮**被人跑过一次，之后**没有任何机制**再跑。
      **腐坏的两条（`acceptance/32`，E 轨确诊）**：
      ① **`①.1` 注入点表**：程序里**手抄**了一张 **9 项**的表，而 `cli.InjectionPointCount()`
      早就涨到 **15** ⇒ 判据腐坏成"永远对不上"（或被人改成永远对得上 —— 两种都是假账）；
      ② **`②.5`**：过期地要求 `engine start|stop|status|serve` 四条在未迁移登记表里**逐字点名
      `internal/engine`** —— 而 `internal/engine` 在 **P3 第三块**就迁完、`engine serve` 的整条链在
      **P3 第八块**接通，四条命令早就在 `implementedCommands` 里 ⇒ 这条判据说的是**已经不成立的旧真相**。
      **E 轨的处置（在工作树里，未提交 —— `acceptance/**` 归 E 轨独占）**：`acceptance/32/main.go` 的
      `①.1` 改成**消费 `cli.InjectionPoints()`**（不再手抄）+ 与包自报数**相等对账**；`②.5`
      **按今天的真相重写**（代码里留注释写明"旧判据过期"）。
      ⇒ **教训（本条的通用部分）**：**"验收程序"必须被全量闸门覆盖，否则它们会静默过期**；
      而"验收跑过"与"验收**现在还成立**"是两件事 —— 判据里凡有**写死的清单 / 数量 / 名单**，
      都要**从被测对象现算**（本条 `①.1` 的正确形状就是 `cli.InjectionPoints()` 对账），
      否则下一次改包就会把它变成假账。
      同族：第 **194** 条（全树级检查不属于任何一个包 ⇒ scoped 轨道看不见它）、
      第 **209 / 215** 条（"登记没销" / "类型名变成假账"）—— 三条同一句话：
      **"没有人在跑"的判据 = 不会红的判据 = 迟早变成假账。**
      > **待办（如实登记，由父代理补）**：E 轨的**完整报告**（`acceptance/**` 全量体检的逐条结论、
      > 以及是否还有**第三处以上**腐坏）在本条落笔时**尚未收口**。本条的"两条"= 任务书交下来的
      > 确诊结论 + 本合并轮从**只读面**复核到的证据（`acceptance/32/main.go:142-148` 的 `①.1` 注释、
      > `:235-240` 的 `②.5` 注释、`:337` 的判据文案）。E 收口后由父代理把数字与剩余项补进本条。
      > **✅ 第九批复核（2026-09-22）：该待办已由第八批合并轮结清** —— E 轨完整结论见
      > `docs/dev/go-architecture.md` **§13.22**：**修前 33 PASS / 7 FAIL → 修后 39 PASS /
      > 0 FAIL / 1 SKIP**（`winlocal` **程序自报**），10 条过期判据逐条修掉、**真缺陷 0**；
      > "验收全量"已**接进全量闸门**（`DECISIONS` **D43**），那份期望口径也写进了 `PLAYBOOK.md` §3.1。

      **⭐ 同族再现代（第九批，2026-09-22）—— 三条轨道各撞一次（`acceptance/{32,35,36}`），
      而这一族的正确形状 = 「断言不变式」，不是「抄一份名单」**：
      · **`acceptance/32` 又腐坏一次**：它按**手抄的注入点表**数数，而 P5 轨把 `internal/cli` 的
        注入点 **15 → 18** ⇒ 当场红（本批 G 轨在别处见到的是同一种形状："单测列了 23 个、包自报 29"）。
        **H 轨就地补的判据 = ①.4**：拿 `cli.InjectionPoints()` 那**唯一一份清单**现算、逐格点名漏项
        ⇒ 判据从此**从被测对象长出来**（而不是从作者记忆里长出来）。
      · **`acceptance/36` ④.2/④.3** 原来钉的是"`remote_deploy` 必须 **404**（未迁移不许看起来像接上了）"
        —— 它把**缺陷状态**写成了**正确行为**；P3 第十五块接线后翻成"**必须已注册**"，
        同时保留"不存在的桥如实 404"这条（不许翻成"能开桥但事件流 404"）。
      · **`acceptance/35` ③.9** 原来要求"上游缝**指名道姓**在未迁移登记表里"；W7 接上后翻成**不变式**：
        「每条上游缝**要么真实现且返回非空、要么响亮登记并点名模块**」（不是"≥0"、也不是删掉，
        并且**显式钉住当前档位 1/1**）；⑤.13 同批翻成"`session.start` 回 result + 非空 `session_id`"。
      ⇒ **通用形状（这条才是本族要记住的）**：判据**不许枚举"现在哪些没做"**（那份名单一定会过期），
      也**不许把"未迁移 / 404 / 报错"当期望值**；只能断言**不变量**：
      **每条缝要么真实现、要么响亮登记**（"要么真实现、要么响亮登记"就是这条的判据模板）。
      翻转本身有**机器证据**：把旧 ⑤.13 的语义（期待 `-32603`）注回沙盒副本 ⇒ `acceptance/35` 当场红；
      逐字节复原 ⇒ `PASS 项数：41`（`_scratch/round_p3_15/probe_accept35_flip.sh`，`PROBE_ACCEPT35_FLIP=PASS`）
      —— 也就是说：**旧判据成立的唯一状态就是"W7 没接线"那个缺陷状态**。

       > **同族续记（第十二批 · S 轨 + 合并轮，2026-09-22）**：**`acceptance/32` 又腐坏一次，形态又不同**：
       > S 轨给 `cli.Deps` 加了 **20 个新钩子**、`Deps.Require()` 逐项点名，而 `acceptance/32` 里那套
       > **手拼 deps**（`countingDeps` + `checkEngineCommands` 的 `cli.Run`）没跟着长 ⇒
       > `ACCEPT_ONLY=32` 从 PASS 变成 **rc=2 panic**（`panic: cli: 注入点没接上：<20 项>`，
       > `acceptance/32/main.go:528`；原始日志 `_scratch/accept_sweep/raw/32.log`）。
       > **新面（本批要记的正是这一条）**：`acceptance/32` 是**单写手**文件、按分工"由合并轮改"，
       > 而**命令可达性只由 `implementedCommands` 决定** ⇒ "账本归合并轮"的分工与"本轨的验收要真跑命令"
       > **天然冲突**：轨道自己不跑这条程序，就不可能知道自己的 20 个钩子把它打红了。
       > 父代理的处置是给它开**窄例外**（只许改手拼 deps / ②.1 的锚 14→8 / 临时目录清理），
       > 于是"手拼表跟着长"由**最知道语义的那一轨**做（复绿 `RESULT 32 rc=0 PASS`、`/tmp` 净增 0）。
       > ⇒ 可复用形状：**判据里的"手拼表"与它的被测对象之间有一条必须有人来抬的桥**；
       > 桥由谁抬要写进**任务书**（谁改包谁抬，或谁跑谁抬），否则它就静静腐坏 —— 呼应本条正文
       > "凡有写死的清单 / 数量 / 名单，都要从被测对象现算"。
       > **同批 V 轨又添两例（2026-09-22）**：`acceptance/43` ⑤.1/⑤.2 原来钉的是 `IsNotMigrated`，
       > V 轨落地 `--from-uv` 之后改成三条**行为**判据（闸门关着 ⇒ 未执行 + 零落点 / 找不到 `uv` ⇒
       > 逐字文案 / 找到但不可用 ⇒ 逐字文案；`acceptance/43/main.go:1164-1177`），`acceptance/45` ⑦.4
       > 那句过期的"`_make_shortcut` 未迁移"同样订正（`:738-743`）。⇒ 又一次印证本条的正文：
       > **判据里的"未迁移"是当时的真相** —— 销账的人若只改实现、不回头改判据，红与绿两边都会变成假账。

> **第 222 条是第八批第二阶段（E / F 两轨的验证层加固）提出的**：F 轨在治"装配守卫判据恒假"
> （**第 69 条**那一族）时发现的**新形状** —— `any` 擦掉**静态**类型、`reflect` 只看**动态**类型。
> 它与 69 / 80 / 182 的"**值**判错"不同（那三条是"值判错"，本条是"**类型**判错"）⇒ **单列一条**。

<a id="222"></a>
222. **`any` 擦掉的是「静态」类型 —— `reflect` 只能看「动态」类型；「静态类型可不可 nil」只能静态判**
      （第八批 F 轨实测；**第 69 条那一族的"治理侧"新条**）：
      修"装配守卫逐项非 nil 判据恒假"（第 69 条族）时，第一版把 `if check.value == nil` 换成
      "**不可 nil 的 Kind（string / bool / 数值 / struct）就报错** + 可 nil 的 Kind 才判 `IsNil()`"。
      结果 **22 个包里 16 个当场变红、25 处报错，其中 23 处是误报**：那些字段的**静态类型是命名 interface**
      （`agent.Deps.FS FS`、`kb.Deps.SQLite SQLiteDB`、`install.Deps.ZIP ZIPArchive` …），
      而**装进去的是具体实现结构体**（`agent.gatedFS`、`kernel.SQLiteDB`、`install.systemZIP` …）
      ⇒ 运行时 `reflect.Kind` 看到的是 **`Struct`**，"静态类型不可 nil"的**运行时**判据
      把 23 个**合法**注入点全报了。
      **判据（一句话）**：`any` 装箱**只保留动态类型**；"静态类型可不可 nil"是**编译期**事实
      ⇒ 只能由 `== nil`（编译期类型检查）或 **AST / 类型检查**来判，**运行时 `reflect` 判不了**。
      **修法与处置**：真判据只留"可 nil 的 Kind `IsNil()`"这一半（`internal/assemblyguard.InjectionMissing`）；
      静态那一半交给**结构面守卫**（R1 / R2，走 AST）；并且把"**移出非 nil 表并写明理由**"做成
      一次**显式的、逐条的**处置 —— 本轮真发现只有 **2 处**（`folderpick.Deps.GOOS`、
      `web.AskDeps.Home`，都是 `string`：它们的"缺"是**空串**不是 `nil` ⇒ 改成 `== ""` 并断言
      `!assemblyguard.Nilable(...)` 钉住"类型没被改成可 nil 的"），两处都保住
      "**表内 `nil` 判据 + 表外零值判据合计仍等于 `InjectionPointCount`**"（计数对账没有放松）。
      可复用的形状：**"运行时的值"与"编译时的类型"之间那道缝** —— 凡是"按值的动态形态**推断**静态类型"
      的判据（`reflect` / 类型断言 / `%T`）都要问一句"**它看得见静态类型吗**"；看不见的（本条）
      就只能**编译期或 AST** 判。
      同族：**第 69 / 80 / 182 条**（装箱与 typed nil）—— 那三条讲"**值**判错"，本条讲"**类型**判错"，
      所以单列而不是并入。

> **第 223–224 条是「三轨并行 + 合并轮」（第九批 · 阶段 A，2026-09-22：P3 第十五块远端编排链
> / P4 第七块 `win_setup` 入口面 / P5 开箱向导）提出的新真教训**，由合并轮统一编号并去重。
> 两条都**单独成立** ⇒ 各占一条；**同族合并、不另开新号的三处**：
> ① H 轨"探针判据写错（管道 rc 是 `grep` 的）"**并入第 95 条**族谱续记；
> ② I 轨"桥表单测的假 `NewID` 恒等 + 异步收尾"**并入第 208 条**族谱续记；
> ③ H / I 两轨各撞一次的"验收程序把『未迁移』钉成正确行为"**并入第 221 条**族谱续记
> （那里已经是该族的账本，并补写了**正确形状 = 断言不变式**）；
> ④ 本批自己踩到的"**PS 5.1 `Set-Content` 写 BOM + 把 LF 翻成 CRLF**"**并入第 96 条**
> 族谱续记（PowerShell 5.1 的编码陷阱那一族）。

<a id="223"></a>
223. **金标覆盖不到「默认值」那一档：27 条用例全部显式给参数 ⇒ "没给时用什么"从来没被冻住**
      （第九批 · P3 第十五块，反证第一遍抓到；`internal/connections/deploy_internal_test.go:5-15`
      的文件头注释就是这一课的落点）：
      背景：`remote_deploy.deploy` 的入参是**带默认值的数据类**（`mission="bringup"` /
      `auto_deploy=True` / `max_reconnects=2` / `max_events=20000`），Go 侧的对位是
      `DeployOptions` 上的**指针**（nil = 没给 ⇒ 用参考实现的默认值；显式 0 = 不限）。
      反证 ④ 把兜底从 `20000` 改成 `19999` —— **金标一声不响**：27 条用例里
      `max_events` / `max_reconnects` / `mission` / `auto_deploy` **全是显式给的**
      （那是**对的**：每条用例的意图要自足），于是"没给时用什么"这一档**在金标里根本走不到**。
      处置（**不是**给金标补一条"什么都别给"的用例 —— 那会让用例意图变成"看默认值"）：
      另开 `TestDeployDefaultsMatchReferenceDataClass`，**直接**钉四个默认值 + "显式 0"的两种语义
      （掉线即停 / 不限）；反证 ④ 的判据换成它之后**立刻先红后绿**。
      **可复用的形状**：金标冻的是"**用例声明出来的那些输入**"的输出 —— 凡"某参数**不给**时走哪一支"
      这类分支，**默认值那一档不在金标覆盖面内**（用例越自足越盖不到）。所以每迁一个
      **带默认值的数据类**，都要单独问一句："**这一档谁在钉？**"（Go 零值 ≠ Python 默认值，
      `§10.4` 第 12 条）—— 答案不能是"金标里总有一条不给参数吧"。
      同族：第 **208 / 218** 条（"判据在、分支没被走到"）—— 本条是它的**又一个面**：
      这次不是假件少喂，而是**用例太完整**（每条都把参数给全了）⇒ 缺省分支同样走不到。

<a id="224"></a>
224. **「反空转判据」的正确形状 = 可达清单不变式（而不是"这条分支不可达"的断言）—— 第一遍就红、红得对**
      （第九批 · P5 轨起草时实测；**正面用法**，与第 223 条恰好互补）：
      起草 `container_step` 的守卫时，我写的是"`provisioning_plan` 的 `manager` 那一支在当前数据表下
      **不可达**"这条**不变式** —— **守卫第一遍跑就红了，而且红得对**：`[remote.install]` 那三条配方
      （`setx DOCKER_HOST …` / `export DOCKER_HOST=…`）的**首 token 既不是包管理器、也不需要提权**，
      而 Windows 上 `setx` 是**真 exe**；`deployfix setup --backend remote` 又是用户可以给的值
      ⇒ 这一支**可达**。于是处置分两步（**这才是"反空转判据"该有的形状**）：
      ① **补三条金标用例**把可达性**冻住**（`plan_win_remote_setx_no_winget` /
      `plan_linux_remote_export_no_aptget` / `plan_macos_remote_export_no_brew`）；
      ② 守卫从"断言**不可达**"改成**可达清单不变式**
      （`TestManagerMissingBranchIsReachableOnlyViaRemoteRecipes`：除 `remote` 那三条之外，
      其余配方都必须满足"首 token == 包管理器 ∨ 需要提权 ∨ 是说明文本"）。
      对照面：另一处 `container_step` 的 `plan == nil`（当前平台没有配方）**确实不可达**
      —— 但结论不是"写一句不可达就完了"，而是 `TestInstallPickAlwaysHasRecipe` **按真数据表算**不变式
      （`install:<pick>` 只可能落在 docker/podman/nerdctl，三者三平台都有配方），**表一变就红**。
      **可复用的形状（三句话）**：① **"这条分支走不到"是个可被证伪的断言** ——
      它必须**从被测的数据表/枚举现算**，不能从作者记忆里来；
      ② 一旦证伪（可达），**先补金标用例把可达性冻住，再改判据**（顺序反了就是把洞留下）；
      ③ 守卫的最终形态一律是**清单不变式**：**已冻结的可达集合**必须**恰好**等于现算出来的可达集合
      （少一个红、多一个红），而不是"看不到就算了"。
      同族：第 **208** 条（判据空转的反面）、第 **213** 条（守卫自身强度上限）、
      第 **218** 条（判据住在另一个执行面）—— 本条记的是**怎么把一条空转的守卫改对**。

      > **同族续记（第十三条轨道 · S3 + 合并轮，2026-09-22）—— 空转假绿的**工具面**：**筛完 0 个对象****：
      > `_scratch/run_all_acceptance.sh` 的 `ACCEPT_ONLY` 原来是**单个子串**过滤器：
      > `ACCEPT_ONLY=32,60,61` **一个程序都不会跑**（名字里不含 `32,60,61` 这个串），而脚本照样
      > **rc=0**、`results.tsv` **清空后只剩表头** ⇒ **"跑了 0 个"与"全绿"在 rc 上完全同形**
      > （`S3/docs_section.md` §7-7）。**已修**：多值（逗号或空格分隔）+ 一道 guard —— `matched` 计数为
      > 0 时**响亮失败并 `exit 91`**（`run_all_acceptance.sh:168-177` 与 `:206-213`；自测脚本
      > `_scratch/round_batch13/verify_accept_only.sh:11-23` 把匹配逻辑摘出来独立跑过一遍）。
      > ⇒ 与正文（判据空转）同一句话，本条记的是**工具面的第三个位置**：① 判据里的列表为空（正文）；
      > ② 用例没声明对象（第 **208** 条）；③ **过滤器筛完为空**（本条）—— 三处都是"循环 0 次所以 PASS"，
      > 处置也一样：**把"我到底跑了几个"变成一条显式断言**（这里是 `matched == 0 ⇒ exit 91`）。
<a id="225"></a>
225. **「自指比较」的断言 = 判据对被测对象不敏感：拿输出跟**同一个常量**比，常量改了它跟着改**
      （第十批 · 合并轮反证**第一次就抓到**；`internal/doctor/command_test.go:116`）：
      背景：`doctor.AllFailedMessage`（"所有 provider 均不可达：…"，**用户可见**）是这一层的一句话术。
      合并轮的批次反证把它改了一个词（均→都）—— **没有任何判据变红**。
      查清：`command_test.go` 那句断言是 `rendered[len(rendered)-1] != doctor.AllFailedMessage`，
      **左边是渲染结果、右边是同一个常量** ⇒ 常量改名/改词，两边一起变，**永远绿**。
      与 `internal/cli` 的既有先例对照（那里是对的）：它把 `cliNotYet` 的措辞冻在**金标**里
      （`testdata/golden/cli` 的 invocation），所以改一个字当场红。
      ⇒ **可复用形状（三句话）**：① 断言里**不许**同时出现"被测对象"与"它的期望值"来自**同一个符号**
      （常量 / 变量 / 函数返回值）；期望值要么是**字面量**，要么来自**另一条独立通道**（金标文件、
      `Constants()` 冻进金标域、或验收程序里的手写期望）；② 自查手法：把被测那句话说出来的常量
      **改一个词再跑一遍** —— 不红就是本条；③ 这条与第 **213** 条（守卫自身强度上限）、
      第 **220** 条（判据对被测对象不敏感）同族 —— 前两条讲"守卫太弱/两侧对称退化"，
      本条讲"**期望值就长在被测对象身上**"。
      **处置（如实登记，本批未修）**：正确修法 = 把那一句换成**字面量**断言，或把 `AllFailedMessage`
      冻进金标域 `doctor` 的 constants 档；换完批次反证的那一处立刻先红后绿。
      不修的理由：那是 C 轨刚交付的文件、且这个形状**不是本批引入的缺陷类**——
      按"一处细节只写一次、下一轮照登记做"处理。

<a id="226"></a>
226. **注册是共享资源，而"已注册的域被扩了组"是**看不见**的：金标守卫只比对 `DOMAINS` 里**列出来的**组**
      （第十批 · 合并轮注册时抓到；差一点让 **6 条用例没人守**）：
      背景：A 轨的 P1 给**上一批已注册**的 `setupgui` 域新增了第 4 组 `p1_cases → p1`（6 例），
      而 `DOMAINS["setupgui"]` 里只有 `plan_cases / host_cases / auth_cases`。
      守卫 `test_expected_covers_every_case` 的实现是 `for cases_group, expected_group in groups:` ——
      **只遍历清单里那几对** ⇒ 新组存在但没人查，**全绿**。
      ⇒ **可复用形状**：① "域注册"这件事必须由**合并轮**做（本仓库的既定纪律），因为
      **只有合并轮同时看得见四个域**：轨道既看不见别人、也看不见"自己扩了一个已注册域"——
      A 轨的报告里写的是"domain 67→68 域"，它**只知道自己的域**（同族的"只看自己那个域的算术"
      已在本仓库反复登记）；② 每轮注册时**用实测数据对账**（`cases.json` 的顶层键 vs `DOMAINS` 的组清单），
      而不是只跑 `--collect-only` 看条数（条数只数守卫条目数 = 域数 × 3，**与用例条数无关**，
      所以新组漏注册**不会**改变 `--collect-only`）；③ 与第 **208 / 218** 条同族（"判据在、分支没被走到"），
      本条记的是**"清单本身漏了一项"**这个面 —— 守卫会老实地只守清单里的事。
      证据：`_scratch/round_batch10/golden_probe_r9.log`（`p1_cases → expected.p1: 6 例`）+ 合并轮的补注册 diff。

       > **同族续记（第十二批 · T 轨，2026-09-22）—— "第二份名单"的姊妹面：第二份**装配****：
       > Web 轨把"怎么跑一条会话"的装配说明写在注释里（`internal/web/localsession.go:22-28` 引述
       > `System.RunnerOptions` / `System.AgentDepsFor`），而 CLI 侧**照着注释把 `Build` 那十几行
       > 子装配抄了一遍** ⇒ 两处必然分叉（缺一个 `RefreshFacts`、少一个 `Events` 接线）。
       > 修法：把"跑一条会话"需要的装配输入**留一份在 `System` 上**（`RunnerOptions`），本地会话**复用它**；
       > `SystemOptions` 直接复用、**不新造 options 结构体**（判据：`acceptance/62` ①.8
       > 「`System.RunnerOptions` 被留了一份（Home/Config/AgentDepsFor 都在）」）。
       > ⇒ "注释里的那一份"不算一份：**要么是同一个结构体，要么就是两份** ——
       > 与第 **133** 条（"测试要重放生产那一份表"）同一句话，本条记的是**生产内部**的两份。
       > **同族续记（第十二批 · S2 轨，2026-09-22）—— 第三面：事实源被**跨层借用****：
       > `~` 展开要的是**用户家目录**，而 CLI 的 `Home` 是**数据目录**（`~/.deployfix`）—— 两者混用会把
       > `~` 展开进数据目录里。S2 轨当时只能**借** `internal/release.HomeDir()`（全树唯一一处**导出的**
       > `os.UserHomeDir` 访问器），并在 docs 里写明"建议给 `internal/hostpath`（或 `internal/config`）
       > 一个自己的家目录事实源"（`S2/docs_section.md` §3.2）。
       > ⇒ 与正文同一句话：**"只有一个源"不是靠自律，是靠"谁都拿不到第二个"** —— 借用别层的访问器是
       > **临时状态**，要当**登记**写下来（否则家目录事实源会悄悄变成"谁先写的那个"）。
       > ⚠ 并且记牢本仓库的词义：**`Home` 指数据目录，不是家目录**。

<a id="227"></a>
227. **验收程序不许用 `golden.Load`：它按**编译时源码路径**找数据，交叉编译出来的 exe 换台机器必红**
      （第十批 · B 轨实测，Windows 原生第一趟就红）：
      背景：`internal/golden.Root()` 走 `runtime.Caller(0)` ⇒ 路径被**编进二进制**。
      验收程序在 **ext4 沙盒**里交叉编译，拿到 Windows 上跑时它去找
      `/home/suifeng/new_project/deployfix/testdata/…` ⇒ `FileNotFound`。
      ⇒ **可复用形状**：① 验收程序一律认**运行时相对路径**（`os.Getwd()` + `filepath.Join("testdata", …)`），
      因为"运行 cwd = D: 权威副本的仓库根"是**闸门与两平台跑法共同的约定**（D43）；
      ② `golden.Load` / `Root()` 只给**包内单测**用（那是在源码树里跑的）；③ 这条同时解释了
      为什么"交叉编译能过"**不等于**"真机能跑"—— 编译期常量与运行期 cwd 是两件事。
      与第 **55** 条（验收程序不许做打断宿主的动作）同属"验收程序的自我约束"那一族。

<a id="228"></a>
228. **「每条都要做的那一步」不许放在分支里 —— 分支 `return` 会把收尾动作吃掉**
      （第十批 · B 轨实测，金标当场红：`calls` 里少了 `{"sleep": 0.15}`）：
      背景：`ReplayTranscript` 第一版把 `time.sleep(0.15)` 写在 `switch rec["kind"]` 的**每个分支末尾**，
      而 `run_start` / `llm` / `tool` 三个分支**直接 `return`** ⇒ 那一觉**一次都没睡**。
      ⇒ **可复用形状**：① 收尾/节流/记账这类"**每条路径都要发生**"的动作，写在**分支之外**
      （循环体末尾 / `defer` / 统一的 `finally` 位置）；② 判据要**直接断言那个动作发生过**
      （本域记 `calls` 里的 `sleep` 条目），而不是只断言"输出对了"—— 输出对而动作没做，
      在真机上就是"回放没有节奏"（用户可见）；③ 与第 **220** 条（判据对被测对象不敏感）相邻：
      这里不是判据弱，是**被测代码把动作放错了层**，判据反而是唯一发现它的东西。

       > **同族续记（第十二批 · S 轨 + 跨 agent 现场，2026-09-22）—— 三个新面**：
       > ① **收尾动作被"成功"那条路吃掉**：S 轨把 `os.Exit(1)` 全换成带收尾的 `exitWith(1)` 之后，
       >    `acceptance/32` 跑一次**仍然净增 4 个临时家目录** —— 因为 **PASS 那条路是 `return`**、
       >    根本不走 `exitWith`。⇒ 两条推论：收尾必须在**每一条**返回路径上；并且
       >    **`defer` 对 `os.Exit` 无用、对 `panic` 有用** ⇒ 两样都要（`defer` + 显式出口）。
       > ② **退出码被"打印"吃掉**：`remote deploy --json` 恒回 0（业务失败也算成功）—— 参考实现是
       >    "先打（或不打）JSON，**最后统一** `Exit(0 if ok else 1)`"，而 Go 侧写成
       >    `return writeJSON(deps, result.ToDict())` ⇒ 退出码没了。**退出码与输出格式是两件事**
       >    （真机 `acceptance/61` ⑦.2 抓到）。
       > ③ **收尾动作的现场被第三方清掉**（本条最新的一面，而且是**父代理**造成的）：
       >    T 轨的反证脚本把 `.bak` 放在**仓库里**，父代理清理未跟踪文件时**把它删了** ⇒ `trap` 的复原
       >    **静默失败**（当时的写法是 `[ -f "$BAK" ] || return 0`）⇒ **变异版本（`racyTicks`）
       >    留在了 `remotebridge_test.go` 里**，之后所有判据都在跑变异体上。
       >    ⇒ 这比"没复原"更糟：**没有任何一条判据会红**。三条可复用纪律：
       >    备份一律放仓库**外**（`/tmp/probe_t_bak/`）；复原函数对"备份不存在"**响亮报错**、
       >    绝不当成"复原成功"；`trap` 缺备份时打 stderr（`T/probe_t.sh:25-29` 与 `:77-85`）。
       >    并且：**清理未跟踪文件之前先确认它不是别人的探针备份** —— 跨 agent 的现场不属于你
       >    （同批还有"顺手删别人在用的 `/tmp` 目录"那条老纪律，第 **55** 条一族）。
       >    与第 **233** 条连读：233 是"探针的注释没人验过"，本条 ③ 是"**探针的现场没人管**"。
<a id="229"></a>
229. **「从第三方库抄来的纯函数」要先用**真库**量一遍再写：`rich.markup.escape` 的真口径不是"给每个 `[` 加反斜杠"**
      （第十批 · B 轨，**金标第一次跑就抓到**）：
      背景：真口径是 `(\\*)(\[[a-z#/@][^[]*?\])` —— **只转义"像标签"的段**（`[` 后必须紧跟
      `[a-z#/@]`）、**已有反斜杠要翻倍**、**奇数结尾再补一个**；第一版 Go 写成"见 `[` 就加反斜杠"
      ⇒ 金标用例 `renderer_state_warning_escapes`（`[PLAN]` 原样、`[bad]` 才转义）当场红。
      ⇒ **可复用形状**：① 凡"复刻某个库的纯函数"，先写一个**量法脚本**把真库的输出打出来
      （B 轨留在 `_scratch/round_p4_8/_probe_escape.sh`），再照它写 Go；"我读过文档/我记得语义"
      **不是判据**（本节第 **177** 条"默认参数是定义期绑定"是同族）；② 量出来的**反例**要进金标
      （本条的 `[PLAN]` 原样就是那个反例 —— 没有它，两版实现都"绿"）；③ 与第 **164** 条
      （探针也要被探针验）同一精神：**参照物本身要先被验过**。

      > **同族续记（第十三条轨道 · S3，2026-09-22）—— 同一个库里**有两套形状**，量一个不等于量了另一个**：
      > 提示语的形状是**两套**的 —— `typer.prompt(text, default=d)` ⇒ **`<text> [<d>]: `**
      > （click 的 `_build_prompt`），而 `rich.prompt.Confirm.ask(p, default=True)` ⇒ **`<p> (Y/n) `**
      > （`render_default` + `console.print(prompt, end=" ")`，**尾随一个空格**）；密值那一格是
      > `console.input` 的**原字符串**（**没有** `: ` 后缀）（`S3/docs_section.md` §5-④，对位
      > `src/deployfix/cli/main.py:467-473` / `545-556`）⇒ **凭印象写必错一处**。
      > ⇒ 本条再加两条：① **"查库源码"要按"这一格走的是哪个库的哪个函数"查**（同一个项目里 click 与
      > rich 混用是常态，"我读过文档"在这里必错）；② 既有调用方的口径与它们**不同**时，
      > **如实登记、不顺手统一**（S3 没去改 `Deps.SetupPrompt` 的调用方 —— 判据面没有 golden 冻
      > `ask` 的提示语，改了就是凭空改行为）。
<a id="230"></a>
230. **轨道自报的「局部绿」不等于全量绿 —— 检查口径差一个字母就算没跑**
      （第十批栽在 ruff、第十一批写进任务书，2026-09-22）：
      背景：第十批四条轨道各自 `ruff check <自己那几个文件>` 全绿，合并轮**第一次跑全量**
      `ruff check src tests` 当场红 5 处（`F841`×2 / `I001`×2 / `C416`×1，全在新增的 `regen.py` 里）
      ⇒ 闸门红过一轮、修完才提交。
      ⇒ **可复用形状**：① 「轨道自报绿」的强度**等于它跑的那条命令**，不等于闸门的强度；
      局部命令与闸门**差一个字母都算没跑**（第十一批把「**全量** `ruff check src tests`」逐字写进
      `_scratch/round_batch11/TRACK-BRIEF.md`，并明写"不许只跑自己那几个文件"）；
      ② 合并轮**不许引用任何"我这块绿"**——闸门只跑一次（D28/D30），且必须是**全量那一条**；
      ③ 与第 **212** 条②（报告里的数字 ≠ 实测）同族，本条的新面是「**口径本身也可以是二手信号**」：
      **数字报对了、命令跑错了，一样是假绿**。

<a id="231"></a>
231. **注册只改两条账：域数 +1、守卫数 +3 —— 用例条数是**域自己的账**，不能拿去加守卫**
      （第十一批 · G 轨与 F 轨**同一天各犯一次**，2026-09-22）：
      背景：本批新增 4 域，G 报「216 → **247**」、F 报「216 → **276**」——
      `247 = 216 + 31`（`kbingest` 用例数）、`276 = 216 + 25 + 35`（`session` + `uireport` 用例数），
      两轨都把**用例条数**当成**守卫条数**加了。正确口径：每域恒 **+3 条**守卫 ⇒ 74 域 / 222 条；
      四域全上的合并轮 `--collect-only` 实测 = **76 域 / 228 条**（`228 = 216 + 4×3`）。
      **`_scratch/verify_remote.sh` 的文件头本来就写着**「两条账别混：域数 +1 / 守卫数 +3；用例条数是域自己的账」
      —— 两轨都读过，还是算错了。
      ⇒ **可复用形状**：① 真正要手工维护的只有**域数**（`DOMAINS` 一行 + `for dom` 一行），
      **守卫数是导出量**（= 域数 × 3），**用例条数只活在 `regen.py`/`cases.json`/`expected.json` 里**，
      既不进闸门口径也不进守卫数；② 一切"现在多少条"的结论**以 `--collect-only` 实测为准**
      （第 **212** 条②的第二次现形）；③ 与第 **226** 条同族：注册是共享资源，
      而"**注册里到底有几条账**"是共享**口径** —— 口径写进文件头不算完，得让每条轨道**复述一遍**才算落地。

<a id="232"></a>
232. **反证探针的锚点必须含标识符 —— 只按文案匹配会把改动打在文档注释上，制造"没红"的假绿**
      （第十一批 · G 轨反证第 ⑥ 处**第一遍假"没红"**，2026-09-22）：
      背景：G 轨要证「`reindex` 的降级分支被正确判到」，探针按**中文文案**去 `sed` 改
      `internal/kb/reindex.go`；而那段文案在文件里**第一次出现是在文档注释里** ⇒ 改动落在了注释上，
      被测行为没变、判据当然不红（第二遍把锚点换成**含标识符**的整行，立刻真红）。
      ⇒ **可复用形状**：① 变异注入的锚点写**标识符级**片段（`func X(` / `const Y = ` / `if err != nil {`），
      文案只做**辅助定位**；② 探针**注入后要自证改到了**（`grep` 一次确认命中的是代码行而不是注释行），
      否则"没红"这件事本身不可信；③ 与第 **164** 条（探针也要被探针验）、第 **210** 条
      （"红了"要看红的是什么）连成一套：**"没红"也要看"改到了什么"**。

> **第十一批的两条「同族续记」**（按本账纪律**不另开号**，续在最早那条里）：
> ① 第 **212** 条（二手信号）**同族第 7 次现形**：E 轨在中期报告里写「已同步改了
> `internal/install/assembly_test.go` 的对应断言」，合并轮逐字 `git diff` 复核**不成立**
> （它只改了一句 `Why` 措辞，判据一个字节没动）⇒ **轨道自己撤回了那句话**。新面是：
> **"我改过了"是一句断言，不是事实** —— 判据面的改动**只能靠 `git diff` 认**，
> 报告里的"已改"和报告里的"数字"一样是转述。
> ② 第 **219** 条（读面绿 ≠ 写面绿 / 连接池把相邻语句分到不同连接）**同族第 2 次**：
> G 轨在 `internal/kb/system.go` 里把**写连接钉在同一条 `*sql.Conn` 上** —— 动机同族但方向相反：
> 这次不是"行集没关"，而是 `SELECT changes()` / `cursor.rowcount` 这类**"上一条语句的结果"**
> 必须与**写语句同连接**才有意义（`database/sql` 的连接池不保证相邻两次调用同连接）。
> 只读面**刻意未动**（`pin == nil`），`acceptance/{p224,48}` 真跑 PASS 守住。

       > **同族续记（第十二批 · W 轨，2026-09-22）—— 变异打中位置的第二种错法：打崩了被测面**：
       > W 轨的 M3 第一版把 `produce.py` 的 `write_text` encoding 改成 `utf-8-sig`，结果 Python
       > **自己在后面读回时被 BOM 噎住**（`ConfigError`）⇒ **红是红了，但红在 ①.0「生产失败」
       > 而不是 ①.4「无 BOM」** —— 按纪律**不算证据**（`W/probe_W.sh:142-152` 的注释）。
       > 改成"所有 Python 处理都做完之后再补一个 BOM"，才精确命中编码判据。
       > ⇒ 与正文连成一句：**锚点要含标识符（改在代码行上），改法还要"让程序能跑起来"** ——
       > 变异的目标是"**只**让目标判据红"，凡是把程序弄崩的改动，红的那条判据都不是你要证的。
       > **同族续记（第十三条轨道 · S3，2026-09-22）—— 自证这一步的**口径本身**会假绿**：
       > S3 的探针第一版用 `grep -F` 去自证"锚点打上了"，而 `grep -F` 把**多行 pattern 的每一行当成
       > 独立 pattern**（OR 语义）⇒ **一个都没匹配上也看着像命中**：`PATCHED` 打印了，文件其实没改。
       > 救回来的是**下游判据** —— 它报"没红"，才没把这次假的自证变成假证据（`S3/probe_s3.sh:77-79`
       > 把这条写进了注释）。修法：自证改成"**注入后再从文件里读一次**" —— `text.count(repl) == 1`
       > 断言 + 打印行号与首行原文（多行 repl 另标 `（…+N 行）`，`:80-89`）。
       > ⇒ 本条 ② 的加强版：**自证要自证"改到了哪一行"，而"哪一行"必须用不会退化成 OR 的口径去算** ——
       > 多行锚点直接**按整段计数**（`count(整段) == 1`），别丢给按行匹配的工具；
       > 并且与第 **164** 条连读：**探针本身也要被探针验**，而"探针那个自证工具"同样要被验 ——
       > 同一条规则在 T 轨的 `probe_t.sh` 里已经落成纪律（锚点必须**恰好出现 1 次**，否则
       > `PATCH-FAILED` + `rc=9`），本条记的是"**自证工具自己**第一次真的假绿了"这个面。
<a id="233"></a>
233. **探针"没红"还有第三种解释：两层保险里那一层**单缺陷原理上不可观测** —— 判据没错，是"形状保险"打不到**
      （第十一批合并轮 · G 轨的 `db.Conn(ctx)` 钉连接，2026-09-22，**实测出来的**）：
      背景：`internal/kb/system.go` 的写面把连接钉在一条 `*sql.Conn` 上（第 **219** 条的同族第 2 面），
      而 `internal/kb/write_test.go::TestWriteStorePinsOneConnection` 的注释**自称**
      「把 `db.Conn(ctx)` 去掉，这条会红」。合并轮的反证真把那一步删掉 ⇒ **它照样 PASS**
      （12 轮"写→数→读"全绿、一条不红）。
      **为什么**：第 **219** 条的修法①（游标**读完一行即收尾**）已经把那条连接**立刻还回池子**，
      于是同一个 `*sql.DB` 上的下一条查询照旧落到**同一条**连接、池子始终只有一条
      ⇒ "钉住"与"不钉"在这个用法下行为**逐字节相同**。
      ⇒ **可复用形状**：① 探针"没红"有**三种**解释，不许只猜前两种（第 **207** 条给了两种：
      判据有洞 / 参考实现分支冗余）—— 第三种是「**两层保险，单层不可观测**」：
      判据钉的是**行为面**（真库上写→数→读对得上），而变异打的是**形状保险**那一层
      （"与参考实现的单连接语义同形"）；② 处置**不是**删掉 `pin`、**也不是**硬造一条假判据，
      而是**登记 + 改掉那条不成立的注释**（本轮做的正是这两件，注释里现在写着实测结论）；
      ③ 由此得到一条纪律：**注释里的"删掉它这条会红"是断言、不是事实** ——
      与第 **212** 条（二手信号 / 报告里的字面结论）同族，这次的新面是「**自证式注释**」：
      写注释的人和写判据的人是**同一个**，于是那句断言**没人验过**，
      而它偏偏是最容易被后来者当证据引用的一句话。

<a id="234"></a>
234. **「工具默认行为」会在源码首字节偷偷塞一个 BOM —— `go build`/`vet`/`test` 全绿，只有 `gofmt -l` 看得见**
      （第十一批合并轮实测，2026-09-22，**同一天同一形状两次**）：
      背景：E 轨新建的 `internal/install/main.go` 首三字节是 `EF BB BF`（UTF-8 BOM）⇒
      `gofmt -l` 点名它、`gofmt -d` 的 diff **只有一行**（`-package install` / `+package install`）；
      而那一轮 `GOOS=windows go build ./...` **rc=0**、双平台 `go vet` **0+0**、`go test ./...` 里
      `internal/install` 也是 **ok** —— 也就是说这个缺陷**只有 `gofmt -l` 这一条判据**看得见。
      同一天我自己也犯了一次：用 PowerShell `Set-Content -Encoding UTF8` 改 `docs/dev/go-lessons.md`
      时被加上 BOM（`git diff` 的内容行看不出，只有首字节变了），发现后用
      `[System.IO.File]::WriteAllText($p,$t,(New-Object System.Text.UTF8Encoding($false)))` 去掉。
      ⇒ **可复用形状**：① 在 Windows 侧用"工具/编辑器默认行为"写**任何**源码或数据文件之后，
      **复查首字节**（PowerShell：`[System.IO.File]::ReadAllBytes($p)[0..2]`；WSL：`head -c3 f | xxd`）；
      ② Go 源的 BOM 是**纯噪声**（`go` 工具链容忍它，但 `gofmt` 不容忍），`gofmt -w` 顺手清掉；
      ③ 与第 **227 / 230** 条同族：**"构建 + 测试全绿"覆盖不到的面，只有那条专门的判据看得见** ——
      所以提交闸门里 `gofmt -l`（输出必须为空）那一条**不许省**，它被列在第一位不是形式主义。

      **同族第 2 次（第十一批合并轮当场又踩一次，2026-09-22）—— 这次是"行尾"**：
      我用一个 Python 脚本（`_scratch/round_batch11/b11_d51_wording.py`）批量订正 16 个 Go 文件里的
      一句注释，写回时用了 `Path.write_text(..., encoding="utf-8")` —— **在 Windows 上 `newline=None`
      会把每个 `\n` 翻成 `os.linesep` = `\r\n`** ⇒ 那 16 份文件的行尾**全被换掉**，
      `gofmt -l` 立刻把 16 个文件全点名，而 `gofmt -d` 的 diff 是**整份文件每一行都变**
      （看上去像"格式全崩"，其实是行尾）。修法：`open(..., newline="\n")` 或 `write_bytes`；已用
      `gofmt -w` 复原。⇒ **同一句话**：**"工具默认行为"会在你以为只是改了一行的时候，改掉整个文件的字节**
      （BOM 在文件头、行尾在每一行）。**批量改文件之后，第一件事就是 `gofmt -l` / `git diff --stat` 复核。**

       **同族第 3 次（第十二批 · 父代理侧，2026-09-22）—— 这次是"工具新建的文件缺 BOM"**：
       AI / 工具（本轮的 `write` 工具）新建的 `.ps1` **默认无 BOM** ⇒ PowerShell **5.1 按 GBK 解析**，
       中文全烂甚至语法错。一手实测：同一份 `_scratch/round_batch12/parent/ssh_evidence.ps1`，
       **无 BOM** 时整份日志是乱码（`鈶?娌欑...`）、`$(if …)` 插值原样打出来；补上 BOM
       （`[System.IO.File]::WriteAllText($p,$t,(New-Object System.Text.UTF8Encoding($true)))`）后立刻正常。
       ⇒ **可执行判据**：**在 Windows 上跑 `.ps1` 之前，先看首三字节是不是 `EF BB BF`** ——
       `PLAYBOOK` 里那条"生成的 `.ps1` 必须带 BOM"从前是写给**版本脚本生成器**的，
       本条把它的责任面扩到"**任何新建脚本这件事本身**"。

       **同族第 4 次（同一天 · 合并轮文档侧）—— 这次是"转义事故"**：合并轮注入的编号注里
       `D:\test` 被写成了 `D:<TAB>est`（重排清单时那串里带了 `\t`，被当成**真制表符**）。
       处置：把注文改成 `D:/test`（正斜杠 ⇒ 不可能再有转义歧义）并**按 ord 级复核**
       （`D`,`:`,`/`,`t`,`e`,`s`,`t`，无 TAB）。
       ⇒ 同一句话的第三种字节：**"我以为在写一个字面量，工具在替我解释转义"** ——
       生成"要落进别人文件里的文本"时，**别用带转义语义的容器**，写完**按字节复核**
       （`git diff` 看不出 TAB 与 `\t` 的差别）。
       **同族第 5 次（第十二批 · V 轨，2026-09-22）—— 同一个坑的第三种表现：脚本"什么都不打印"**：
       V 轨真机复现：`_scratch/round_batch12/V/read_lnk.ps1`（**带中文注释、无 BOM**）在 PS 5.1 下
       **一个字符都没输出、直接静默早退** —— 不是"乱码"那种显眼的坏，是"跑完了、什么都没发生"。
       修法：该轨 4 个 `.ps1` 全部补 UTF-8 BOM（`V/q_ps1_bom.sh`）。⇒ 判据再加一句：
       **"脚本跑完没输出"先怀疑编码，别怀疑逻辑** —— `.ps1` / `.py` 带 BOM、`.sh` 不带。
       （同一形状里"PS 5.1 + ANSI"的那一半在第九批已并入第 **96** 条的族谱续记；本条这边的账继续记在 234。）
<a id="235"></a>
235. **「形态」类缺陷在单平台上是**结构性不可见**的 —— 金标两侧都是 posix，只有两平台真机验收能抓**
      （第十一批 · **Windows 原生验收实测**，2026-09-22 —— **两处真 bug、用户可见**）：
      背景：`acceptance/57` 在 Linux 上 PASS、在 **Windows 原生**上红。根因两处，都在
      `internal/release` 的**生产代码**里、都只在 Windows 现形：
      ① `apt.go::relativeTo` 做的是**原始字符串前缀匹配**，而 `FindArtifactExe` 回的是 **posix 形态**
      （`joinPath` → `AsPosix`）、调用方（命令行 `--root` / 下载落点）给的是**宿主形态**
      ⇒ `C:/x/stage/DeployFix` 对 `C:\x\stage` 算不出相对路径 ⇒ `_prepare_deferred_apply`
      **在 Windows 上永远返回空**（"退出后自动替换"整条失效，用户只看到"挪不动旧安装"）；
      ② `store.go::systemFS.Move` 的**退化支**（`os.Rename` 失败时）是 `os.ReadFile(source)` ——
      对**目录**必然失败，而 `.update/payload` 那一步**就是搬目录**、且**可能垮卷**（staging 在临时目录、
      安装根可能在另一个盘；参考实现自己的注释就写着"跨卷时自动退化成拷贝"）⇒ 同一个空串（静默失败）。
      **为什么金标抓不到（这才是本条的重点）**：金标与假件里的路径**两侧都写成 posix**
      （`calls` 也是逐字节比）⇒ "`/` 与 `` 的写法差"在 Linux 上**根本不存在**；而参考实现用 `pathlib`
      （两种写法都算分隔符，**从来不会**因写法不同算不出来）⇒ 单平台上这个缺陷**结构性不可见**，
      **只有两平台都真跑**才会现形（合并轮实测：Linux 52/52 绿，Windows 原生 52 个里 **2 红**，
      红的正是两条新程序的新面）。
      ⇒ **可复用形状**：① 每条判据都要问一句「**这两个入参写法不同但语义相同时，还成立吗**」——
      E 轨把这条固化成单元级判据（`TestRelativeToNormalizesEquivalentForms` /
      `TestPrepareDeferredApplyAcceptsEquivalentPathForms`：`staging` 写成 `<home>/./stage/`，
      **Linux 上也能钉住同族**）与真机判据（`acceptance/57` ④.13「认等价路径形态」）；
      ② **两平台验收不是形式**：本批 Linux 全绿而 Windows 抓出 **3 处真红**（本条两处 +
      `acceptance/58` 的跨平台比较口径 + `acceptance/56` 的过期断言）；
      ③ 与第 **227** 条（验收程序不许用 `golden.Load`）同族，区别是 227 是**程序自己**写错，
      本条是**被测代码**的形态分叉被程序**正确地**抓出来 —— 所以别把"Windows 红"先当成程序的问题。

       > **同族续记（第十二批 · U + S 轨，2026-09-22）—— "形态"不止路径写法，还有链接器与文本**：
       > ① **PE 子系统**（U 轨）：`-H=windowsgui` 是**链接器开关**，编错了**不报错** ——
       >    产物在、大小也对、`--selftest` 全绿，只有读 **PE 头**（`MZ` → `e_lfanew` → `PE\0\0` →
       >    可选头偏移 68 的 `Subsystem`）断言 `== 2` 才会红（`acceptance/63/main.go:645-655` 的
       >    `peSubsystem`；反证第 ⑤ 处：去掉 `-H=windowsgui` ⇒ `FAIL ④.3 子系统 = 3（不是 GUI）`）。
       >    ⇒ **"文件存在 + 体积对 + 自检绿"覆盖不到产物形态**，形态判据要读到**二进制头**。
       > ② **文本形态**（S 轨）：`acceptance/61` 在 Linux 全绿、Windows 原生红 2 项 ——
       >    一项是符号降级链（`✓`→`OK`，这一半第 **220** 条已记），另一项是**长路径被 80 格折行**
       >    （`恢复: <长路径>` 折成两行）⇒ 修法是**断言"标签与值分开断、标的两档都收"**，
       >    不要对"一整行渲染结果"下断言。
       > ⇒ 可复用的问句再加一句：**"这条断言依赖终端宽度 / 字符宽度吗"**（与第 **227 / 230** 条同族：
       >    判据自己也是有平台的）。
       > ③ **同一批的第二个程序上又现形一次**（S2 轨，`acceptance/61` ⑧/⑨ 组：Windows 原生首版红
       >    **4 项**，且全是**验收程序自己的形态假设**）：① 临时目录形态（`/tmp/df-acc61-…` vs
       >    `C:\Users\…\AppData\Local\Temp\…`）**并且** rich 把表格标题按**内容宽度**折行（长路径被切开）；
       >    ② `项目: <root>` 在 Windows 上被折成两行；③ `internal/install` 打印的是 **posix** 形状
       >    而 `filepath.Join` 给反斜杠。修法三条（**可复用**）：**标签与值分开断**、**路径先归一**
       >    （`posixOf()`）、**别把路径写进断言** —— 改用**内容特征**证明"这张表说的是**我们这个**项目"
       >    （例：compose 里的 `web:8081`，`acceptance/61/main.go:824/830/867`）。
       >    ⇒ 形态判据的"两档都收"要落到**三个动作**上：分开断、先归一、用内容而不是路径。
       > ④ **Windows 控制台的一条硬规矩**（S3 轨真机**两次 WARN** 才逼出来）：**打开
       >    `ENABLE_ECHO_INPUT` 要求 `ENABLE_LINE_INPUT` 也是开的** —— 否则 `SetConsoleMode` 直接回
       >    `ERROR_INVALID_PARAMETER`（「The parameter is incorrect.」）；而"父进程把控制台留在原始模式
       >    （行输入关 + 回显关）"恰恰是自动化里的**常态**（PSReadLine / 管道）。两位一起置之后才 PASS
       >    （`internal/secrets/readline_windows.go:43-56` 的注释与 `:110-150` 的四步自证；
       >    判据 `acceptance/61` ⑩.a1 在 `CONIN$` 上的 `EchoRoundTrip`；`S3/docs_section.md` §7-1）。
       >    ⇒ 形态类缺陷又一面：**平台 API 里"参数之间的隐含前提"不在文档上、只能被真机逼出来** ——
       >    那两次 WARN 都是**被测环境的真话**（处置是**去掉前提**，不是把 WARN 改判 PASS，见第 **254** 条）。

<a id="236"></a>
236. **假件挂不上去：被测代码在**函数体内** `import` ⇒ 假件静默失效，而"还原自检"看不见（因为什么都没被顶替）**
      （第十一批 · E 轨交付时实测，2026-09-22）：
      背景：`release.py` 的应用段**每个函数体内**都写着 `import shutil` / `import os`
      ⇒ 金标 `regen.py` 在模块顶层顶替 `M.shutil` **完全无效**：参考实现拿到的还是**真模块**、
      真去碰盘，而 `except OSError: pass` 把失败静静吞掉 ⇒ 金标里"清理/删除"那一档**从来没发生**
      （`cleaned: []` / `removed: []`），**两侧一致 ⇒ 判据不红**。
      **为什么这条比"漏还原"更阴**：漏还原会被 `_assert_restored()` 抓住（第 **106** 条那一族），
      而"假件没生效"是**没有任何东西被顶替** ⇒ 自检器**结构上看不见**（它只能看见"顶过又没还"）。
      ⇒ **可复用形状**：① 写假件前先看**被测代码怎么拿到那个依赖**：`import` 在函数体内 ⇒
      要么顶**真模块的成员**（`shutil.rmtree = fake`），要么把注入面挪到调用点；
      ② "假件生效"本身要有一条判据 —— 本批做法：让假件**记账**，再断言账上**有东西**
      （账是空的就说明假件一次都没被走到）；③ 与第 **211** 条（假件要照抄被引用的名字 + 按求值时机
      数方法）同族，本条的新面是「**连名字都没轮到**」：不是名字写错，是**那条路根本没走假件**。

      > **同族续记（第十二批 · V 轨，2026-09-22）—— 第二种"挂不上去"：**顶错了模块****：
      > `provision_runtime_with_uv` 的签名是 `runner=None`，于是**真正的原语是 `deployfix.proc.run_text`**
      > （函数体里 import 的那个），而 `regen.py` 第一版顶的是 `installer.subprocess` ⇒ **完全无效**：
      > 第一次 regen 的那 5 条用例全是 `<EXC>`（等于没覆盖）。修法：顶**真正被引用的那个模块**
      > （`testdata/golden/install/regen.py` 的 `fake_run_text`）。⇒ 与正文同一句话、多一个问句：
      > 写假件之前先数"**参考实现是怎么拿到这个依赖的**"（模块级 `import` / **函数体内 `import`** /
      > **当参数传进来**）—— 三条缝各顶各的（第 **138 / 177** 条同族）。
<a id="237"></a>
237. **装配面上没有"默认行为"：写下一条只对一种运行形态成立的出口，另一种形态就只剩静默降级**
      （第十二批 · T 轨，2026-09-22 —— 反证 P1/P2 实测）：
      背景：`internal/web/run.go` 把审批出口**写死**成 Web 审批桥（等前端点一下）⇒ CLI 侧跑一条会话时
      屏幕上没有任何东西提示"审批器没接上"：要么等 **300 秒超时**、要么一问就拒。修法两层：
      ① 出口**按会话**定（`live.go:158` 的 `approvalHandler()` 本地策略优先；`localsession.go:96` 的
      `LocalPolicy.Require()` 缺项**当场点名 panic**）+ 运行期 fail-closed（`localsession.go:115-117`：
      缺 `Approver` ⇒ 按**拒绝**处理**并出声说明**）；② 姊妹面是"**刻意不做**"与"**忘了接**"长得一模一样：
      给注入面传空结构体时那条链的 `Require()` panic 会被上一层的 `recover()` 吞掉 ⇒ 静默 no-op；
      修法是做成**显式开关**（`run.go::SessionRunnerOptions.BackfillEnabled`）并把"哪些形态做、哪些不做"
      的依据（参考实现行号）**写进字段注释**（判据 `acceptance/62` ①.9 / ①.10 分别钉住 Web=true、CLI=false）。
      ⇒ **可复用形状**：① 装配面上不该有"碰巧能用"的默认值：每条链要么被显式喂满（`Require()` 逐项点名），
      要么被**显式**关掉（布尔开关 + 注释里的理由）；② **静默降级是最坏的一种兜底** ——
      超时/拒绝看起来像"用户没答"，用户与接手者都读不出"装配缺了"；③ 与第 **43 / 48** 条
      （"看似成功、其实什么都没做"的兜底 / 读机器的注入点漏一个）同族，本条的新面是
      "**兜底给出的结论看起来像正常的业务结论**"（43 讲的是兜底"什么都没做"，本条是兜底"做了另一件事"）。

<a id="238"></a>
238. **`range(0)` 与 `for attempt < 0` 都"一次都不做"，而结论里只剩一句空话 —— 零次尝试本身就是缺陷**
      （第十二批 · T 轨，2026-09-22，第一次真机调用就撞上）：
      背景：`RetriesPerProvider=0` 时 Go 的 `for attempt := 0; attempt < 0; attempt++` **一次都不跑**，
      却回一句「所有 LLM provider 均失败：（空）」—— **结论里没有任何信息**，用户看不出"根本没试"。
      参考实现是 `range(retries)`，行为**一致**（所以这不是 Go 的 bug，是**调用方**不许传 0）；
      T 轨在验收里显式写 `1` 并把这条坑写进注释（`acceptance/62/main.go:482`，判据 `③.3`）。
      ⇒ **可复用形状**：① "重试 / 轮询 / 尝试"类参数，**先量参考实现在 0 上的行为**再定调用方契约
      （`range(0)` 与 `attempt < 0` 都等于"什么也没发生"，不是"至少试一次"）；② **"空结论"本身要有一条判据**：
      "均失败：（空）"这种句子里没有一个可核对的事实 —— 与第 **72 / 75** 条同族（"没做"必须自己有一个形状，
      不许借用"做了但结果为空"的形状）。

<a id="239"></a>
239. **`typer.Option("bringup")` 是"带默认值的字符串选项"：默认值要按「参数名」查，不能按「flag 名」查**
      （第十二批 · S 轨，2026-09-22）：
      背景：`remote deploy` 的默认档整条行为不对 —— Go 侧把"没给这个选项"当成选项值 ⇒ `mission=""`
      ⇒ `auto_deploy=False`（参考实现那里是 `"bringup"`）。两处错叠在一起：① 选项**有默认值**
      （空串 ≠ 没给）；② **flag 名 ≠ 参数名**（`--idle-timeout` 的参数名是 `timeout`）。修法：加
      `stringValue(values, name, fallback)`（`internal/cli/parse.go:383`）并**按参数名**查。
      ⇒ **可复用形状**：① 迁移 `typer`/`click` 这类选项表时，**默认值 / 参数名 / flag 名是三个不同的东西**，
      要逐个抄进 Go（与第 **177** 条"默认参数是定义期绑定"同族）；② "解析结果为空"必须能区分
      **"没给"与"给了空值"**，否则默认值永远走不到。

      > **同族续记（第十二批 · S2 轨，2026-09-22）—— 布尔开关的**双名**形态**：
      > `typer.Option(True, "--check/--no-check")` 是一个**默认 True** 的开关，而写成 `flagValue` 之后
      > 默认变成 **False**（"没给"与"给了假"又一次混成同一档）。修法照本条：**默认值显式给** ——
      > `flagValueDefault(values, "check", true)`（`internal/cli/run_update.go:79`），并且**按参数名查**。
      > ⇒ 补一句：`--x/--no-x` 这种"**一对 flag 名对应一个参数**"的写法，正是"flag 名 ≠ 参数名"最容易
      > 翻车的地方 ⇒ 迁移时先把参考实现**签名里的默认值**抄下来，再谈怎么解析。
<a id="240"></a>
240. **夹具 / 单测替生产装配"补上缺的钩子" ⇒ 生产路径的缺口永远不会红（单测全绿、真机 panic）**
      （第十二批 · S 轨 + U 轨同一天各踩一次，2026-09-22）：
      背景两处、方向相反但同一根因：
      ① **S 轨**：接线单测往 `cli.System(...)` 注入假钩子 ⇒ 走不到生产闭包 ⇒ 单测全绿而命令体在真机上
      一跑就 panic（`agentstdio: System 需要 Version`；`acceptance/61/main.go:220` 的钩子清单 +
      `:259` 的生产 deps，判据 `⑤.7`）。
      ② **U 轨**：`internal/setupgui/helpers_test.go` 的夹具给"安装动作底座"注入了纯函数之后，本包单测
      **不再经过** `install.System()` ⇒ `internal/install` 的注入点从 18 涨到 20 而装配没跟上时，
      **本包测试照样绿**（生产路径会 panic）。U 轨第一版就是这么写的，**自己撤掉**了（改成只让别的轨修自己）。
      ⇒ **可复用形状**：① **"接线单测"钉不住生产装配本身** —— 注入面越大，测试越容易只测"我自己拼的那份"，
      而**生产那一份**只有真机验收看得见（第 **133** 条"测试要重放生产那一份表"的同族）；
      ② 夹具的职责边界 = **外部世界**（宿主探针 / 提权 / 网络），**不是别的包的装配**；
      ③ 要有一条"**生产装配路径被真的走到**"的判据（`cli.System` / `install.System` 真被调），
      否则"注入点多了一个"这种变化在本包永远是绿的。

      > **同族续记（第十二批 · S2 轨，2026-09-22）—— 同一机制的**第二面**：它不是"真机 panic"，而是"探针没红"**：
      > 反证探针把 `Auto: opts.Yes` 改成 `false`（`internal/cli/system_session.go:217`），**没红** ——
      > 因为那一格直接写在 `AgentSessionRun` 的**生产闭包**里，而接线单测注入的是**替身钩子**
      > （**整份替换** `AgentSessionRun`）⇒ 闭包内的接线**没有任何判据在看**
      > （`system_session.go:197` 的注释自己就写着"改成 `Auto: false`，一个测试都不会红"；
      > `S2/docs_section.md` §4.3 的 ⑥）。呈现出的症状是"没红"，解释那一族在
      > **第 207 / 233** 条（本条的机制是它们 (a)"判据有洞"的一个**新来源**）。
      > 处置**不是换锚点凑绿**（那是把一次真发现换成一次漂亮的绿灯），而是**补判据 + 让那一格可判**：
      > 把策略构造抽成 `sessionPolicy(console, ask, opts)`（**入参收整个 `opts`**，
      > 让"命令体那一格 ⇒ 策略的 `Auto`"落在**同一个可判表达式**里），再补包内行为判据
      > `session_policy_internal_test.go::TestSessionPolicyAutoFollowsYes`（`:44`：`--yes` ⇒ 非危险
      > **不问就放行** + **T3 仍不放行** + 交互档会问、EOF 按拒绝）与 `TestSessionAskFoldsEOFIntoErrEOF`
      > （`:92`），最后把**原来那个锚点**加回探针，拿到先红后绿（`S2/probe_s2.sh` ⑥）。
      > ⇒ **新面（值得单独记的形状）**：**"不可判"常常不是"忘了写判据"，而是"接线埋在一个没法单独调用的
      > 闭包里"** —— 遇到"探针没红"时，除了问"判据有没有洞"，还要问"**这一格能不能被单独调用**"；
      > 不能 ⇒ 先把它**抽成可判表达式**（纯函数 + 显式入参），再补判据。
<a id="241"></a>
241. **借来的生产原语在「构造期」就把流 / 环境捕获成字段 ⇒ 事后改 `deps` 只换掉一半（不报错也不生效）**
      （第十二批 · S 轨 + 安装侧同一形状，2026-09-22）：
      背景：① S 轨的验收脚手架第一版先 `cli.System(...)` 再改 `deps.Stdout` ⇒ 回放输出看着是空的；
      改成**在构造时**给流才对（`acceptance/61/main.go:233-274` 的 `streamDeps` / `acceptDeps`）。
      ② 安装侧同形：`install.System()` 的原语**在构造期捕获 `getenv`** ⇒ 验收要关闸门必须"**从头关**"
      （只改 `Deps.GateEnv` 只影响业务层那几句）—— 这正是第 **108** 条"闸门挂在生产原语上"的直接后果。
      ⇒ **可复用形状**：① 装配函数一旦把"环境 / 流 / 路径"落成字段，**事后再赋值就是无效操作**
      （不报错、也不生效 ⇒ 最坏的一种）；② 因此验收脚手架的写法是**"把值传进构造函数"**，不是"装配完再补"；
      ③ 读别人写的装配时第一件事是问**"这个字段是什么时候被捕获的"**（与第 **108** 条同族）。

      > **同族第 2 次（第十二批 · V 轨同一天独立撞上，2026-09-22）—— 撞的是同一条 `install.System()`**：
      > V 轨的验收要关闸门时发现："事后改 `Deps.GateEnv`"**关不上原语的闸门** —— 每条原语都在**构造时**
      > 捕获了 `getenv`，事后覆盖只影响业务层那几句 `GateClosedXxx(deps.GateEnv)` ⇒ 只能**从头关**
      > （`acceptance/43/main.go:387/393` 的 `tempDepsClosed`，`:1176-1177` 的注释点名第 108 条）。
      > ⇒ 与正文同一条：**注入的"环境"在装配那一刻就被固化**，验收脚手架的写法必须是"**构造时就给对**"
      > （两条轨道各自独立撞上同一面 ⇒ 这个形状记 2 次不算多）。
<a id="242"></a>
242. **基址带尾斜杠 ⇒ 拼出 `//api/…` 被 Go 1.22 的模式路由「规整」成 301：自检假红，看着像"接口没实现"**
      （第十二批 · U 轨，2026-09-22）：
      背景：产品的 `--selftest` 在自己刚起的 HTTP 面上红 —— `GET /api/setup/plan` 回
      **`301 Moved Permanently`**、body 是 `<a href=…>`。根因：`Service.URL()` 回的是
      `http://127.0.0.1:PORT/`（**带尾斜杠**），拼上 `"/api/setup/plan"` 得到 `//api/setup/plan`
      ⇒ 路由做**路径规整**并 301。修法：基址一律 `strings.TrimSuffix(url, "/")` 再拼
      （`cmd/deployfix-setup/selftest.go:418`）。
      ⇒ **可复用形状**：① 拼 URL 前**先归一基址**（尾斜杠是"看起来无害"的那一个字符）；
      ② 判据要落在**状态码**上（301 ≠ 200 一眼就懂），否则后来者会把"路径规整"读成"接口没实现" ——
      与第 **73** 条"状态可以复用、文案不行"相邻：**故障的形状也要自己能说话**。

<a id="243"></a>
243. **Windows GUI 子系统进程不附父控制台：`$out = & exe …` 拿不到任何输出（连 `$LASTEXITCODE` 都是空的）**
      （第十二批 · U 轨，2026-09-22 实测）：
      背景：跨编出来的 `-H=windowsgui` 产物在 PowerShell 里"什么都没输出"，而**同一份 exe 用管道跑就有输出**
      （`--selftest | Select-Object …`）。原因：GUI 子系统进程不附到父控制台，**赋值 / 捕获不给它管道**
      ⇒ 它没有 stdout 可写（起进程的一方也不等它）。产品自己这边的解法是
      `internal/install/win.AttachParentConsole`（参考实现同一个坑）。
      ⇒ **可复用形状**：① 验收**必须走真管道**（`internal/proc.RunText` / `run_windows_accept.ps1`），
      **不许用赋值捕获**（`$out = & …`）—— 它会把"进程没输出"与"我没接上管子"混成同一个空串；
      ② 判据里凡是"**空输出**"，先问一句"**是它没说，还是我没听**"（与第 **236** 条"假件连名字都没轮到"
      同一族：**静默的两种来源要分清**）。

<a id="244"></a>
244. **验收的产物可能比源码旧 ⇒ 整条验收在验「上一轮的代码」（假绿）：判据要自己比新鲜度**
      （第十二批 · U 轨，2026-09-22）：
      背景：`acceptance/63` 验的是 `go build` 出来的 `DeployFix-Setup.exe`，而源码随时在改 ——
      产物是旧的，验收就全绿在一个**不存在的版本**上。修法：验收自己比"产物 mtime vs
      **这个 exe 真正链接的那几块源码**的最新 mtime"，旧了**当场重编**（POSIX 侧；Windows 侧
      **只找不编**，缺了给构建命令并 FAIL）—— `acceptance/63/main.go:503` 与 `:524-525` 的 `artifactStale`。
      ⇒ **可复用形状**：① "验证产物"的判据必须含**新鲜度**这一维（否则它验的是历史）；
      ② 比的对象是**被测对象的输入**（那几块源码），不是"整个仓库的最新 mtime"（后者会被无关文件搅得永真）；
      ③ 与第 **221** 条同族：**"跑过"与"现在还成立"是两件事**。

<a id="245"></a>
245. **用"没发现 X"当结论之前，先造一个必然触发 X 的样例 —— 阴性结论没有阳性对照就是空转**
      （第十二批 · W 轨，2026-09-22）：
      背景：W 轨长跑 `go test -race`（十几分钟）拿到"0 条 data race"，而这一结论本身**可能是空转**
      （跑的不是我改的那棵树 / `-race` 没生效 / 探针没在看）。做法：先写一个**必然的 race** 确认探针有效
      （`W/race_positive_control.sh:3`：造一个必然的竞争，要求 `-race` 真的报 `WARNING: DATA RACE`），
      再跑真目标。
      ⇒ **可复用形状**：① **阴性 / 零结果类判据一律配阳性对照**（"没红"必须先证明"能红"）—— 与第 **164** 条
      （探针也要被探针验）、第 **210** 条（"红了 / 绿了是哪条判据给的"）同族；② 阳性对照要**必然**触发
      （自己造缺陷），不许"跑一遍看有没有"；③ 对**长跑 / 高成本判据**尤其值 —— 十几分钟的"绿"如果是空转，
      那是最贵的一种假绿。

<a id="sec8"></a>
<a id="246"></a>
246. **跨进程验收里别选"会变的东西"当判据：整文件哈希（WAL 会改写）与并列排序取下标**
      （第十二批 · W 轨，2026-09-22，一处第一版就红）：
      背景：① 要证明"这份 SQLite 数据是**对方**写的"，第一版拿**文件 sha256** 比 ⇒ **必然不符**：
      SQLite 开着 WAL，页与文件头在关闭 / 检查点时会被改写（实测：Python 自报的 sha256 与 Go 事后现算
      **必然**不同）。改成两条**可观测事实**：文件头是 `SQLite format 3` + 里面躺着对方那条记录（逐字段）
      （`acceptance/65/main.go:271-277`；判据 `①.2b` 在 `:311`）。
      ② 同一批另一处：列表接口里"两条记录时间戳只到秒"却用 `ORDER BY created_at DESC` 取 `[0]`
      ⇒ 并列时顺序不定、**偶发假红**；改成**按主键取**（`get(id)`），不靠下标（`testdata/interop/consume.py` 的注释）。
      ⇒ **可复用形状**：① 判据不许建在**会变的东西**上（文件级哈希、并列键的相对顺序、临时目录名、时间戳），
      换成**内容 / 不变量**（魔数 + 记录字段、主键）；② "证明来源"这类元判据尤其容易选错 ——
      **换一个进程读同一份文件，字节就可能不同**；③ 与第 **210** 条同族：**偶发假红比真红更贵**
      （它会教你去改正确的代码）。

<a id="247"></a>
247. **"两个引擎各自都对" ≠ "合起来能跑"：跨语言互读必须双向真跑，冻对方字节进金标是假绿**
      （第十二批 · W 轨，2026-09-22 —— 这也是本轨**不新增金标域**的理由）：
      背景：金标冻的是**同一进程内的确定性比对**（Python 与 Go 各跑一遍、逐字节比 calls / 输出）；
      而"两种实现能不能读同一份磁盘数据"是**另一件事**：Python 写 → Go 读、Go 写 → Python 读，
      两个方向都得**真跑**（`acceptance/65`、`testdata/interop/`）。如果只把对方生成的字节冻成
      `expected.json`，冻住的是**那一刻的产物**，而不是"读得懂"这个能力 ⇒ 假绿。
      ⇒ **可复用形状**：① 跨语言契约分两类判据：**同一输入下输出相同**（金标能做）与
      **同一份数据双方都认**（只能双向真跑，金标做不了）；② 别用前者的手段伪造后者的证据
      （"我把 Python 的输出冻进去了"不等于"Go 读得懂 Python 写的"）；③ 与第 **229** 条
      （抄库函数要先量真库）同族：**参照物本身要先被验过**，而且**被验的必须是能力、不是快照**。

<a id="248"></a>
248. **一个装配字段不许当两种语义用：`GateEnv` 兼作 `Environ` ⇒ 注入闸门顺手把"环境读面"也换掉，
      而它只在注入侧现形 —— 产出的假结论看起来像真缺陷**
      （第十二批 · V 轨，2026-09-22，真机第一次跑就抓到）：
      背景：`internal/install/system.go:41` 写着 `getenv := opts.GateEnv`，`:50` 又把它当
      `Environ: getenv` —— **两条不同语义的缝被合成了一条**：调用方为了"关闸门"注入 `GateEnv` 时，
      顺手把**进程环境读面**也换掉了，于是真机判据第一次跑出的是**假结论**「没有 APPDATA：跳过开始菜单」
      （而那个变量明明在）。**产品行为没错**：生产侧 `GateEnv == nil` 时两者恰好都是 `os.Getenv`
      ⇒ 这个错**只在注入的调用方身上现形**（验收 / 单测）。处置：V 轨选了"保持现状 + 调用方显式覆盖"
      （`acceptance/64/main.go:486` 一行 `realDeps.Environ = os.Getenv`），另一条路是让 `System` 里
      `Environ` 恒取 `os.Getenv`。
      ⇒ **可复用形状**：① **一个字段一种语义**：注入面之间的**别名**会把"我只改这一件事"变成"我改了两件"
      —— 与第 **226** 条（"第二份名单"）是同一个病的两个方向：那里是一件事两份，这里是**两件事一份**；
      ② 这种错**在产品侧不可见**（生产路径上两个语义恰好重合）⇒ 只会在**验收 / 测试**里现形；
      所以看到"注入之后的行为不对"时，先问**"我这次注入到底改了几件事"**，再怀疑被测代码；
      ③ 与第 **241** 条（构造期捕获）、第 **138 / 177** 条（缝在哪里）连成一套：
      **数缝的时候要同时数"这一条缝被几个语义共用"**。

<a id="249"></a>
249. **"已经并入过 ⇒ SKIP"判的是**存在性**、不是**新鲜度**：轨道在并完之后又更新自己的原文，
      doc 就留下**过期快照**，而且**没有任何东西会响** —— 丢掉的恰好是"如实交代"**
      （第十二批合并轮 · 父代理现场抓到，2026-09-22 —— **流程/工具面**，不是代码缺陷）：
      背景：合并轮的 `_scratch/round_batch12/b12_merge_docs.py:146-150` 有一条**重复保护** ——
      "`### {n} 已完成：` 已在文里 ⇒ 打印「已并入过 ⇒ 不重复追加」并 `MERGE_DOCS=SKIP`"。
      它**防住了重复追加**（这是对的），但它判的是**存在性**；V 轨在**并完之后**又更新了自己的
      `docs_section.md`（本次实测该文件 **183 行**）⇒ 脚本照样 SKIP，而 `--check` 只报"节数齐不齐 /
      有没有 `【必须填】` 残留"，**从不报"这一节与原文是否还一致"** ⇒ `docs/dev/go-architecture.md` 的
      `§13.40`（`:12051` 起）成了**过期快照**：少 **30 行**，少掉的恰好是
      ①「真 `uv python install` 两次真跑都失败（Linux 下载超时 / Windows 9m32s 退出码 1）」的平台对照表；
      ②「**真桌面那一次**」的证据块 —— 其中含「开始菜单那条 `.lnk` **本来就存在**（9/15 17:15）、
      本次被覆盖成 Go 产物目标、**覆盖前没有备份**」这句**如实交代**；③ 教训候选 ⑧⑨ 两行。
      **量法**（父代理新写的 `parent/check_sec_drift.py`：逐节比"本节正文 vs 轨道原文"，并滤掉合并轮会用
      自己的归属注替换掉的引导块）：S / W / T / U 各差 **3 / 3 / 3 / 7** 行（**全是引导块 ⇒ 非实质**），
      **只有 V 差 30 行 ⇒ 实质** —— 光看"节数齐不齐"永远分不出这两种。
      **修法与三条保险**（`parent/rebuild_v_section.py`，可复用的形状）：① **只在目标是最后一节时才动手**
      （其后若还有 `### 13.x` 就拒绝 —— 否则会把后面的节切掉；`:27-30`）；② **写回前断言该标题在全文里
      恰好出现 1 次**（`:53-56`）；③ **写之前先备份** —— 理由很硬：doc 那 1100+ 行并入**还没提交**，
      `git checkout` 救不回来，写坏了只能靠这份备份（`:59-63`）。并且**写完要留痕**：那一节的合并轮注里
      明写「**⚠ 本节在合并轮里并了两次**（原因：轨道事后更新）」`docs/dev/go-architecture.md:12055-12057` ——
      **不要悄悄替换掉、假装一次并成**。
      顺手一条：**备份别放在仓库里** —— `rebuild_v_section.py:60` 的备份路径就是 `DOC.parent`，也就是
      `deployfix/docs/` 里面；而本仓库的提交路径是 `git add -A`（`_scratch/commit_*.sh`）⇒ 这份 `.bak`
      **会被顺手提交进版本库**（父代理现场判定：它正是"提交脚本白名单前缀 `docs/*`"会命中的那一类）；
      事后已移到仓库外 `_scratch/round_batch12/parent/go-architecture.md.before_v_remerge.bak`。
      ⇒ **可复用形状**：① 合并 / 发布的收尾**必须有一条"逐件漂移检查"**（本节正文 vs 轨道原文），
      而不是只看"齐不齐 / 有没有占位残留"；② 一个"已经做过"的标志只要能靠**存在性**满足，
      它就**永远看不见"后来变了"** —— 判据要问"**现在还一致吗**"（第 **221** 条"跑过 ≠ 现在还成立"、
      第 **244** 条"产物比源码旧"是同一族的另两面；**本条的新面**是：这一族这次发生在**流程工具**与
      **交付文档**上，而不是判据上）；③ 后果**不是"文档少几行"**：丢掉的是**诚实记录**
      （真跑失败、真桌面被覆盖且无备份）⇒ 与"判据恒真 / 报告 ≠ 实测"（第 **212** 条）是同一种严重性；
      ④ 任何"重建 / 整段替换"的脚本都配那三条保险（**只对最后一节动手 + 标题唯一性断言 + 先备份**），
      且备份**放仓库外**。

       > **同族续记（第十三条轨道 · 合并轮，2026-09-22）—— 兄弟面：**证据的落点用了固定名**，
       > 后一批跑同一脚本就把上一批的证据**无条件覆盖****：合并轮的闸门辅助脚本
       > `_scratch/round_batch12/parent/rerun_gate.sh:10/19` 把日志写死成
       > `round_batch12/gate_run1_ruff_failed.log` / `gate_run2.log` ⇒ 第十三条轨道再跑一次，那两份文件
       > 的时间戳变成 **23:19 / 23:25**（第十二批自己的 `gate_run3.log` 是 22:35，故完好）
       > ⇒ **第十二批那两份证据静默失效**：交接文档里的**指针还在、文件名也还在**，只是"我去看那份日志"
       > 这条路已经指向别人的东西（事实本身仍在 `git show e9e62da` 与 `handoff/LOG.md` 里）。
       > 修法已成纪律并写进脚本头注：**证据文件名必须带批次**（`_scratch/round_batch13/rerun_gate_b13.sh:2-10`
       > 产出 `gate_<标签>.log`）。
       > ⇒ 与正文同一句话的另一种现形：**"文件在"满足的是存在性，"里面是哪一批的"没人查** ——
       > 所以凡是"文档里指过路的证据"，落点要么**唯一化**（带批次 / 时间戳 / 内容哈希）、要么**只增不改**
       > （机制面见第 **252** 条"无条件覆写"）。
<a id="250"></a>
250. **「做了 / 刻意跳过 / 没做成」是退出码的三个语义档，要逐条量参考实现 —— 不许按"命令跑完了"的直觉统一**
      （第十二批 · S2 轨，2026-09-22，两处都是先按直觉写、再被参考实现纠正）：
      背景：① `update --from <AppImage>` 在"当前不是 AppImage 在跑"时退出码是 **1 而不是 0** ——
      参考实现构造 `UpdateApplyResult(applied=False)` 之后统一 `Exit(0 if result.ok else 1)`，而
      `ok = applied and not error` ⇒ **"没应用"就是失败**（`internal/cli/run_update.go:177` 的
      `applyDownloaded`；判据 `run_client_update_install_test.go:302` 的
      `TestUpdateFromPackageDispatchesByForm` ④）。② 反方向的两档**都是 0**：`update` 的
      "未配置更新源"与 `--no-check` 在参考实现里都是 `Exit(0)`（它们是"**跳过**"，不是"失败"）——
      别按直觉把它们改成非 0（`acceptance/61/main.go` 的 ⑨.2，`:938-940`）。
      ⇒ **可复用形状**：① 迁移命令体时"退出码"是**契约**、不是实现细节，而且它有**三档**语义
      （做了 / 刻意跳过 / 没做成）—— 每一档都要在参考实现里找到那句话（这里统一在
      `Exit(0 if ok else 1)`，而 `ok` 的定义里藏着语义）；② **"命令跑完了" ≠ "这件事做成了"**
      （同族另一面见第 **228** 条：`return writeJSON(...)` 把退出码整条吃掉）；
      ③ 验收要把这几档**分开断**（S2 就是分开的：⑨.2 断 0、⑨.5/⑨.6 断非 0）。

<a id="251"></a>
251. **`--dry-run`（干跑）与"真跑"是**两档不同的判据**：前者的"成功"证明的是**没碰盘**，不是"能用"**
      （第十二批 · S2 轨，2026-09-22）：
      背景：`install-client --dry-run` 在**闸门全关**的机器上**也能成功**（判据层 `plan_install` 只读源
      目录 + 拼 `steps`，**一个字节都不写**），而"真装"在同一台上**必失败**（写盘闸门关着 ⇒
      逐字原文 + 非 0）。这不是矛盾，恰恰是"干跑不碰盘"的**一手证据**
      （`acceptance/61/main.go` 的 ⑨.5 与 ⑨.6，`:958-975`）。
      ⇒ **可复用形状**：① 凡带 `--dry-run` 的命令，"成功"这个词在两个档位上**指的不是同一件事** ——
      干跑的成功是关于**副作用**的断言（零落点），真跑的成功才是关于**结果**的断言；
      ② 所以判据必须写成两条（干跑：**成功 + 目标目录不存在**；真跑：**闸门原文 + 非 0**），
      否则"闸门关着时干跑成功"会被读成"功能可用"；③ 与第 **72 / 75** 条同族：
      **"没做"要能自己说话** —— 这里"没做"恰好是干跑的**正确行为**，所以更要说清是哪一档。

<a id="252"></a>
252. **同一件事**两层都会做**：后写的那个**无条件覆写**会把真数据抹成空；重复执行的那个会造出"第二遍"的边界**
      （第十二批 · S2 轨，2026-09-22，两处都是"命令体按参考实现做一遍、会话层自己也做一遍"）：
      背景：① `write_bg_pids` 那一半 S2 **故意不做** —— 参考实现的 `finally` 是
      `write_bg_pids(...) + prune_sessions(...)`，而 Go 侧 `web.RunSession` 收尾时**已经**用**真 pids**
      写了 `<sessionDir>/bg_pids.json`（与 `gc.WriteBGPIDs` 逐字节同形，`internal/gc/gc.go:40`），
      而 **`gc.WriteBGPIDs` 是**无条件覆写**的** ⇒ CLI 若再调一次
      `agent.FinalizeSession(..., nil, …)` 就把那份真清单**覆盖成空**（`gc` / `rollback` 后续据此漏掉
      后台残留）。处置：命令体**只做 `prune_sessions` 那一半**，并在注释里写清"同一份文件、同一形状的
      另一半由**手里有真 pids 的那一层**做"（`internal/cli/system_session.go:148-159` 的
      `finalizeLocalSession`）。② `up` 的自检闸门与依赖编排**各跑两遍**（命令体一遍、
      `web.RunSession` 里又一遍）：两边都**幂等** ⇒ 无害，但多花时间，而且"**第二遍报了新阻断**"
      （终态 `BLOCKED` → 退出码 1）是 Go 侧独有的边界（`S2/docs_section.md` §3.6）。
      ⇒ **可复用形状**：① 迁移前先问"**这件事有几层会做**"：同一份状态有**两个写手**时，看后写的那个
      是不是**无条件覆写**（是 ⇒ 真数据会被抹掉 ⇒ 宁可**只做该做的那一半**并把归属写进注释）；
      ② 幂等 ≠ 无代价：重复执行会带来**新的边界**（第二遍的结论、多花的时长）⇒ 要么显式说明、
      要么登记成"有意差异"；③ 与第 **226** 条（第二份装配 / 第二份名单）是同一族的两个方向：
      那里是"一件事两份**定义**"，这里是"一件事两个**执行者**"。

<a id="253"></a>
253. **读行原语里 EOF 必须是**独立的一档** —— 折成空串会让"非法输入就重问"变成管道 / CI 里的死循环**
      （第十二批 · S 与 S2 两轨各自撞上同一处，2026-09-22）：
      背景：参考实现用 `typer.prompt` 的 `EOFError` / `Abort` 区分"**用户回车（用默认值）**"与
      "**输入流关了（取消）**"两档；而 Go 侧唯一那口读行 `Deps.SetupPrompt` **把 EOF 折成空串**
      ⇒ 两档分不开。后果不是理论上的：`internal/ui.InteractiveApprover` 对**非法输入是"重问"**，
      管道 / CI 里拿到空串就会**无限重问**（S 轨把它写成交接配方里的"真风险"；S2 轨的 `ask` 缺的
      正是"带 EOF 语义的读行"这块原语 —— `S2/docs_section.md` §6.1 与 §3.7）。修法与判据：CLI 侧把
      空串**当场折成 `ui.ErrEOF`**（`internal/cli/system_session.go:225-251` 的 `sessionAsk`，注释里
      就写着"两者一撞就是一个在管道 / CI 里无限重问的死循环"），并补行为判据
      `session_policy_internal_test.go:92` 的 `TestSessionAskFoldsEOFIntoErrEOF`。
      ⇒ **可复用形状**：① 交互原语的**输入档位**要照参考实现的异常面数全 ——
      **回车 / EOF / 中断是三档**，"空串"只等于第一档；② 一旦下游会对"空输入"做**重试**，
      这个缺口就从"体验问题"升级成**死循环** ⇒ 迁移交互命令前先问"**EOF 在这条路上是什么语义**"；
      ③ 缺这块原语时**不硬接** —— 第 **176** 条"没有原语不许造闸门"的同族：
      这里是"**没有原语不许造命令体**"（`ask` 因此在册，并把配方交足）。
      > **同族续记（第十三条轨道 · S3，2026-09-22）—— 这一条**被真的实现出来了**，而且落成了**四档**：
      > `internal/secrets/readline.go:57-64` 的 `LineKind` = `LineInput`（**空行也走这一档** = 用户直接
      > 回车 ⇒ 用默认值）/ `LineEOF`（**一个字节都没有**的流结束）/ `LineInterrupted`（读不下去，`Err`
      > 带原因）/ `LineNoTerminal`（**没有交互终端 ⇒ 一个字节都不读**，绝不 hang）。分界点写在
      > `readOneLine`（`:194-201`）：`io.EOF` 且 `text == ""` ⇒ `LineEOF`，否则那一行照样算 `LineInput`
      > （末行无换行也算一行 —— 与 Python `input()` 同义）。反证 ① 打的正是这一处（把
      > `return LineResult{Kind: LineEOF}` 改回"折成空行" ⇒ `readline_internal_test.go:29` 的
      > `TestReadLineEOFSeparatesEmptyLineFromEOF` 红，`S3/probe_s3.log:4-16`）。
      > **新面（本条要补的）**：① **"非 TTY"还要再按"这一步要不要问到真人"分档**
      > （`Stream.Interactive`，`readline.go:36-49`）：读脚本喂进来的输入**照读**（流一关就交回
      > `LineEOF`，**不存在"等一个永远不来的换行"这种静默 hang**）；`ask` 的四段对话框**必须问真人**
      > ⇒ 非 TTY 时**一个字节都不读**、直接 `LineNoTerminal`；密值那一档**任何调用方**在非 TTY 下都不读
      > （读了就是把密值念到屏幕上）。② 所以完整形状是：**先分语义档（空行 / EOF / 中断），再分环境档
      > （有没有终端），而且每一档都要有名字** —— `LineNoTerminal` 参考实现里**没有**，是本层的**加法**
      > （如实登记，不当成对齐）。

<a id="254"></a>
254. **自证要把"事实"摆出来：阴性断言的**观测点**要选对（证"没读"就得把那个字节留在同一个 reader 里），
      而自证的**前提**不许依赖被证对象的初始状态（自己摆出待证状态，事后再逐字节还原）**
      （第十三条轨道 · S3，2026-09-22 —— 两处都是"自证"这一件事）：
      背景：① **"一个字节都没读"是可观测的**：不要只断言返回值，而要把**同一个 reader** 交给下一次
      （非终端）读，验证那个字节**还在** —— `internal/secrets/readline_internal_test.go:122` 的
      `TestReadLineEOFNonInteractiveNeverReads`（`S3/docs_section.md` §6）。"没做"比"做了"更难自证：
      返回值说的是"我没读"，而**字节还在**才是事实。② `EchoRoundTrip` 第一版的前提是"控制台初始回显
      必须是开着的"，真机当场给它一句 WARN（「控制台初始状态回显就是关着的（自证的前提不成立）」）——
      处置**不是把 WARN 改成 PASS**，而是**去掉那个前提**：自证四步 = 记原样 → **摆成"开"** →
      关掉并查 → 恢复并查 → **还原原样**（`internal/secrets/readline_windows.go:106-150` 与
      `readline_other.go:147`；`S3/docs_section.md` §7-1）。
      ⇒ **可复用形状**：① **证"没发生"要给出一份"它没发生"的实物证据**（未被消费的字节、没被写的文件、
      没被调的钩子），别拿返回值当证据；② **你的前提不是你的权利**：环境是别人的（用户 / 自动化 /
      父进程都可能改过它）⇒ 先**把待证状态摆出来**、事后**逐字节还原**（"改过就还原"比"假设它没被改过"
      可靠）；③ 与第 **245** 条（阴性结论要配阳性对照）、第 **229** 条（参照物本身要先被验过）、
      第 **106** 条（漏还原只有自检器看得见）同一族 —— 本条记的是"**自证自己那一步**该怎么写"。

<a id="255"></a>
255. **同一个 fd 上挂两个缓冲读入器 = 静默丢字节 —— 对话框是**循环**问的，谁现造 reader 谁丢**
      （第十三条轨道 · S3，2026-09-22，单测第一版就红）：
      背景：`ask` 的四段对话框是**循环**读的，而 `internal/secrets` 的 `Stream` 契约里写死
      "`Reader` 是 `In` 之上**唯一**的那个缓冲读入器（调用方造一次、反复用）"
      （`internal/secrets/readline.go:96-117`，`:102` 的 ⚠ 注释就是这件事）。第一版**每次现造**一个
      reader ⇒ 第一次读把后面几行**预读**进那个临时缓冲、随它一起丢掉 —— 表现是"用户输了三行、
      第二行凭空消失"（判据 `readline_internal_test.go:195` 的 `TestOneReaderSurvivesTheWholeDialog`）。
      顺带一处**装配级**的修法：`SetupPrompt` 从 `wizardDeps.Prompt` 改成走**同一个 `lineStream`**
      （`internal/cli/system.go:210/225/323-329`；`:383-385` 的 `LineStream`）—— 因为 `ask` 的 `deploy`
      分支会调 `runDiagnose` → `deployOptionsFlow` → `SetupPrompt`，两处各持一个 reader 就是同一个 fd 上
      两个缓冲（`S3/docs_section.md` §3 与 §5-⑤；`internal/setupwizard` **一个字节没动**）。
      ⇒ **可复用形状**：① **同一个 fd（或 socket / `io.Reader`）上只许有一个缓冲层**：缓冲读入器会
      **预读**，谁后造谁把前面预读的字节吞掉，而且**没有任何东西会报错**；② 判据要钉"**一个 reader 走完
      整个会话**"，而不是只钉"单次读对了"；③ 与第 **226 / 240** 条同族（装配面"一件事两份"），
      但本条的根因在**缓冲层的预读**、不在判据面 —— 所以它连单测都骗得过去，只有"一次喂多行"才现形。

<a id="256"></a>
256. **机器读的输出通道上多一行「人话」= 调用方解析失败，而且它只会报「自检失败」**
      （第十六条轨道 · 块 D，2026-09-23，**真机向导安装**当场红）：
      背景：`cmd/deployfix-client` 每次启动把「本次给缺省开着的闸门补上：…」写到 **stderr**（如实、不静默）。
      而**装机链的装后自检**（`internal/install/client.go:907` 的 `runClean`）回的是
      **`proc.Stdout + proc.Stderr` 拼接**，`_looks_like_templates` 又「从第一个 `[` 解析到**结尾**」
      ⇒ `<exe> templates --json` 的 14415 字节 JSON 后面跟着那行中文 ⇒ **解析失败** ⇒
      `✗ 自检失败` ⇒ `ClientInstall` **整装回滚**（`Verify: true` 是向导 / 更新器 /
      `install-client` / `installer` 四条生产路的默认）。
      修法：那句通知**只在「人直接用的那条路」上打**（`clientRunIsInteractive(argv)`：argv 里没有具名命令字）
      —— 闸门照旧**全都补**，这条只决定「说还是不说」。
      ⇒ **可复用形状**：① **判「输出通道」先问「谁读它、怎么读它」**：把两条流拼起来再解析的调用方，
      会被任何额外一行打红；② 症状与病因**不同形**（报的是「自检失败」，真因是「多了一句人话」）⇒
      查这类红要**先把调用方拿到的原文打出来**（`log_tail` 里那句 `$ … templates --json → 0: <通知>` 就是线索）；
      ③ 与第 **254** 条同族（「没做的」要响亮）但**方向相反**：那一条要求「该说的必须说」，
      这一条要求「**不该说的一个字都不许说**」—— **通道决定哪一条适用**。

<a id="257"></a>
257. **「参考实现里没有的东西」必须由产品入口补回来 —— 否则装出来的产品少做一截**
      （第十六条轨道 · 块 D，2026-09-23，`G-A`/`G-B` 两个缺口）：
      背景：`DEPLOYFIX_*_ALLOW_*` 这一族闸门**是 Go 迁移期给自动化通路加的保险** ——
      全树 grep `src/deployfix/**` 的 `DEPLOYFIX_*_ALLOW_*` **0 命中**（参考实现里根本没有闸门）。
      于是「人双击 → 起引擎 → 开界面 → 装东西」这条路上：闸门默认全关 ⇒ 向导回
      `写盘未执行（闸门未开：DEPLOYFIX_INSTALL_ALLOW_WRITE=1）`、`update --from` 回
      `未执行（闸门未开：DEPLOYFIX_RELEASE_ALLOW_WRITE=1）` —— 而 Python 版那条路是**能真装**的。
      修法：产品入口（`cmd/deployfix-client` / `cmd/deployfix-setup`）在**人走的那条路**上
      给缺省闸门补 `=1`（只补环境里没有的、用户设过的一个字不动、补了哪几个如实说一行），
      机制收成**一处**（`install.FillGateDefaults`）。
      ⇒ **可复用形状**：① 迁移期新加的「保险」必须在**产品入口**处**回到参考实现的默认**，
      否则「迁移完成」是假的（判据：装出来的东西能做完参考实现能做的每一件事）；
      ② 这类缺口的共同特征是「**历史上所有证据都没走到那一步**」（`--selftest` PASS、「双击真起向导」
      都不等于「装得动」）⇒ 判据必须走到**最后那一下真动作**；③ 与第 **250** 条同族
      （「做了 / 刻意跳过 / 没做成」要分开），但本条问的是「**该谁来做**」。

<a id="258"></a>
258. **同名的一条路径有两层含义（包内 / 装完）时判据必须分开写 —— 混起来 = 更新链找不到 exe**
      （第十六条轨道 · 块 D6，2026-09-23，真机 A/B 第二跑）：
      背景：新产物 zip 里放的是 `app/DeployFix/DeployFix.exe`（两层），装完之后**也是**
      `<root>/app/DeployFix/DeployFix.exe` —— 看起来「一致」，于是判据与文档都当成了同一条契约。
      真机 A/B 当场拆穿：**更新器**走 `release.FindArtifactExe`，候选第一项是
      `<摊开根>/DeployFix/DeployFix.exe`；兜底的 `Glob(root, "**/DeployFix.exe")` 在生产实现里是
      `filepath.Glob`（`**` **只当一层**）⇒ 两层布局**根本找不到 exe**，回
      「更新包里没有可执行文件（不像客户端产物）」。而参考实现那份客户端 zip 的条目正是
      `DeployFix/DeployFix.exe`（一手对照：1503 条，`DeployFix/_internal/…`）。
      修法：**改包，不改产品代码** —— zip 里一层 `DeployFix/`，装完仍是 `<root>/app/DeployFix/…`。
      ⇒ **可复用形状**：① 当一个名字同时描述「输入形态」与「输出形态」时，**分别给判据、分别写清**，
      别用「看起来一样」当契约；② 「**上游认不认这个形状**」要拿**上游自己的代码**去问
      （候选表 + glob 语义），不能只看下游装得出来的结果；③ 与第 **221** 条
      （验收会长期腐坏）同族：这条判据是「真跑一次换版本」才现形的。

<a id="259"></a>
259. **名字是行为的一部分：给二进制改名 = 改行为**（第十七条轨道 · Go 引擎包，2026-09-23，`acceptance/67` ④ 当场红）：
      背景：Go 引擎包第一版照参考实现的**目录形态**惯性，把包内那份二进制命名成 `engine`
      （`entrypoints.posix = "engine"`）。`acceptance/67` ④ 立刻抓到：`engine start` 回 rc=0、
      `/api/v1/health` 也 200，可 `engine stop` 回 **rc=1**、端口还在应答 200 ——
      原文「pid N（…/engine/engine engine serve …）不是 DeployFix 引擎，拒绝终止（可能是 pid 复用）」。
      根因在 `internal/engine/lifecycle.go:285-288` 的 **pid 复用防护**：它按"目标进程 cmdline 里
      含 `deployfix`"认人（参考实现同形）⇒ 那份进程**自己认不出自己**。
      修法：包里两份命名成 `DeployFix` / `DeployFix.exe`，`entrypoints`/`platforms`/启动器模板/
      远端落点跟着一起改；反证 R1 把名字改回 `engine` ⇒ 同一处**必红**。
      ⇒ **可复用形状**：① 凡"按名字/字符串找人"的机制（pid 复用防护、进程表过滤、按名杀进程、
      自检脚本）都把**名字当契约**，改名时要连着判据一起改；② 这类缺陷**替身测不出来**
      （单测里那份"引擎"是个 shell 脚本，装得上、跑得动，只是没人问它能不能停）⇒ 见第 **262** 条；
      ③ 症状是"停不掉"，病因在"名字"，两者**不同形** ⇒ 先看**目标进程的 cmdline 原文**。

<a id="260"></a>
260. **"自带解释器"的收益要按"目标机上有什么"算，不是按包体积算**（第十七条轨道，2026-09-23）：
      背景：Go 引擎包 **27,886,309 B**（26.6 MiB；未压缩 47.7 MB），Python 引擎包 **6,880,475 B**（6.56 MiB）
      —— 单看体积 Go 版是 **4 倍**，很容易被当成"退化"。真实账是：
      Python 那条路要求目标机**已有 Python ≥3.10**，否则 `--from-uv` 要在目标机**联网自举一份 ~30 MB 的 CPython**；
      而**远端首推那条路连自举的机会都没有**（`probe.Python == ""` ⇒ `blocked`）。
      Go 版把"目标机上有没有解释器"从**前提**变成**无关**（`sh` + `chmod` 就够），
      代价是包里多带两份二进制。⇒ **可复用形状**：① 比体积要连"目标机为了跑起来还得再拉多少东西"一起算
      （自举的解释器、运行时、依赖下载）；② "前提"与"成本"是两种东西 —— 一个能把功能判死，一个只是慢/大，
      别用同一个数字衡量；③ 交付物名字不变（同名 zip 换内容）时，**必须在文档里把"同名不同物"写清**，
      否则下一个人拿旧认知解释新产物。

<a id="261"></a>
261. **"多读一眼"要能关掉：形态判定这类附加动作必须走**可空缝**，否则金标红在"多出来的那次调用"上**
      （第十七条轨道，2026-09-23，第一版当场红）：
      背景：Go 形态的判定要读 `bundle.json` 的 `runtime`。第一版直接在 `EnginePlanInstall` 里
      eager 读一眼 —— 而金标域重放的是**参考实现**那一份行为、逐条对账 `calls`
      （每一次 `read_text` / `read_zip` 都算数）⇒ 凭空多出 `is_dir`/`read_text` 两次调用，金标当场红。
      修法：形态判定走注入面 `Deps.BundleForm`（**空缝 = 这个装配不认形态** ⇒ 老路径一个调用都不多做），
      生产装配（`install.System`）才接上 `systemBundleForm`；`InjectionPointCount()` 20 → 21。
      ⇒ **可复用形状**：① 新形态/新分支的**探测动作**要放在一条**可以不被接上**的缝上，
      这样"老路径的调用序列"逐字节不变；② "读到空值"与"压根没读"必须分得开
      （那条缝的第二个返回值就是干这个的）；③ 与第 **254** 条同族（阴性断言要有观测点），
      但这条问的是"**能不能不观测**"。

<a id="262"></a>
262. **替身能判"装得上"，判不了"停得掉"：名字 / 身份这类契约只有真二进制端到端才现形**
      （第十七条轨道，2026-09-23）：
      背景：`internal/install/gobundle_test.go` 用一份 POSIX shell 脚本当"引擎"，装了、跑了启动器、
      过了装后自检、卸得干净 —— **全绿**；而真产物（`acceptance/67`）第一次跑就红在
      "`engine stop` 拒绝终止"（见第 **259** 条）。差别只有一个：**真进程有自己的 cmdline**，
      而 pid 复用防护正是按 cmdline 认人的（替身脚本的 argv[0] 叫什么，那个机制根本不看）。
      修法：单测继续用替身（快、判装/卸/清单），**名字与身份那一段交给 `acceptance/67` 的真二进制**
      （两平台各 20 条判据）。
      ⇒ **可复用形状**：① 替身能覆盖"我的代码怎么调用别人"，覆盖不了"**别人怎么看待我**"
      （进程名、argv[0]、文件身份、可执行位、PE 子系统）⇒ 前者单测、后者必须真产物；
      ② 判据分层时问一句"这条断言里，**主语是谁**"；③ 与第 **258** 条（包内/装完两层含义）同族：
      都是"看起来一样，其实被两次读取"的地方。

<a id="263"></a>
263. **"补缺省"的名单也会漏：只写"补哪几道"而没有"全树对账"，漏的那道是**静默少做一截****
      （第十九条轨道，2026-09-23，用户报的缺陷逼出来的）：
      背景：`cmd/deployfix-client` 的产品入口从第十六条轨道起给"用户双击那一次要用到的闸门"补缺省，
      名单里列了 8 道。**少了 `DEPLOYFIX_LLM_ALLOW_NETWORK`** ⇒ 引擎里每一次大模型调用都在
      `gateway.Chat` 的第一行被挡回，用户看到的是「意图判定已降级为关键词规则（模型调用失败（`<EXC>`））」
      —— 而代码、单测、金标**全绿**（闸门这一族在参考实现里 0 命中，两侧金标都没有它）。
      修法：名单补到 30 道（按"用户可见路径"逐层点名用途）+ 新增**刻意不补**表
      （`productGateExclusions()`）+ 一条**可达清单不变式**守卫（扫全树 `EnvAllow* = "DEPLOYFIX_…"`，
      每一条必须落在某一边；排除表里的过期条目同样红）。
      ⇒ **可复用形状**：① 「补缺省」这类**名单**天生会漏 —— 必须配一条"全树对账"的守卫，
      而不是靠人记得加；② 判据的口径是"**哪一边都要有理由**"（第 **224** 条那条不变式的第二次应用：
      上次是"每条缝要么真实现、要么响亮登记"，这次是"每道闸门要么补、要么写明为什么不补"）；
      ③ 与第 **75 / 72** 条同族（静默降级最危险）。

<a id="264"></a>
264. **参考实现读的是"当前"，快照式装配把"新会话生效"变成谎言**
      （第十九条轨道，2026-09-23，用户报的第二个缺陷）：
      背景：设置页里每一项都标着"生效范围"（`session` / `engine`），而 Go 侧两处把配置**在装配期读一次**：
      `web.SelfcheckWork` 干脆写死成 `map[string]any{}`、`RunSession` 用 `Build` 时那一份快照
      ⇒ 用户在设置页存了 api_key，新会话里 LLM 那一行照样是「没有可用的 LLM provider」。
      参考实现两处都是 **在 `work()` / 每条会话里** `_load_cfg()`。
      修法：`SelfcheckWork` 增 `config` 入参（调用点按请求现读）+ `SessionRunnerOptions.LoadConfig`
      + `CurrentConfig()`（每条会话现读；**局部副本**，不写回共享结构 —— 多条会话是并发的）。
      ⇒ **可复用形状**：① "生效范围"这种**对用户的承诺**要有落点（写在目录里、也要真的每条会话读一次）；
      ② 装配期快照在"进程长活"的形态（引擎服务）里必然过期，短命进程（CLI）看不出来；
      ③ 判据要钉"**两次读能读到不同值**"，而不是"读到了一次对的值"（后者在快照实现下也绿）。

<a id="265"></a>
265. **控件画了 ≠ 提交了：前端有 id、后端有字段，中间那一行没人管**
      （第十九条轨道，2026-09-23，用户报的第三个缺陷）：
      背景：向导页从 P2 起就画着「安装完成后自动打开妙手」的勾选框（`index.html` 里
      `<input id="open_after" … checked>`），后端也有装完拉起应用的参考行为；**`setup.js` 的请求体
      里没有这一格**、`InstallRequest` 里也没有 ⇒ 勾了等于没勾。三处分散在三个文件里，谁都不"错"。
      修法：请求体加这一格 + `InstallRequest.OpenAfter` + 生产壳按需 `win.LaunchClient`。
      判据**分成两条互不替代的**：① 后端那条（勾了才开、预演不开、开不起来不改判定）；
      ② **页面那条**（判据落在"内联进页面的那份脚本"上：`open_after` 必须出现在
      `/api/setup/install` 的请求体里）。
      ⇒ **可复用形状**：① "UI 控件 → 请求体 → 后端字段"是**三段**，判据要覆盖每一段
      （只测后端会全绿而功能不可用）；② 前端判据落在**真发出去的那份字节**上（内联后的页面），
      而不是源文件名；③ 与第 **208** 条同族（判据在、路没走到）。

<a id="266"></a>
266. **自己造的资源段：判据要落在"链接器认不认"上，结构单测只能保证"我写对了格式"**
      （第十九条轨道，2026-09-23）：
      背景：Go 产物没有 PE 资源段（图标不显示），而本机拉不到 `rsrc` / `go-winres` / `windres`
      ⇒ 自己写生成器（`.ico` → `.rsrc` → COFF `.syso`）。格式单测（目录树、段头、符号）**全绿**
      **并不能**说明链接器会收下这个段：段名、段特性、段符号的 `issect()` 三条、重定位类型
      （`ADDR32NB`）任一不合，链接器**静默丢掉整个段** —— 那正是"图标不显示"的原形状。
      修法：结构单测之外，**真交叉编一次 Windows exe，按 PE 数据目录第 3 项核资源段在不在**，
      再用 `.NET ExtractAssociatedIcon` 把图标取回来（真机）。
      ⇒ **可复用形状**：① 生成物是**给某个消费者吃的**（链接器 / shell / 别的进程）时，
      判据要打到那个消费者的行为上；② 与第 **262** 条同族（"别人怎么看待我"只有端到端才现形）；
      ③ 生成物入库时必须配 **drift 守卫**（"与源逐字节一致"），否则改了源不重生成 = 假绿。

<a id="267"></a>
267. **判据的"期望图"必须与"实测图"同源：拿另一条渲染路径当基准会得出假红**
      （第十九条轨道第二批，2026-09-23）：
      背景：验收"Edge 应用窗口的任务栏图标 = 妙手 logo"时，第一版把
      `new System.Drawing.Icon('assets/deployfix.ico', 16, 16).ToBitmap()` 当"期望图"，
      与 `WM_GETICON` 取回来的窗口图标逐点比 ⇒ 报 **96.9% 不同**（差点当成产品缺陷，
      而人眼一看那张图就是妙手对勾）。根因：`.NET` 的这个构造对**多尺寸 ico** 会挑错条目 /
      用另一套重采样，32x32 渲染出来是**噪点**（实测平均色 `132,130,130`、像素 `A=4` 的杂色）。
      修法：期望图改成**同源**取法 —— `ExtractAssociatedIcon(<同一个 exe>)`（同一份美术资源、
      同一条 shell 提取路径），并把比较退到**粗粒度 8x8 平均色指纹**（重采样差异被抹平，
      换一张图标照样分得开）：实测差异 **0%**、与 Edge 图标 **81.2%**。
      ⇒ **可复用形状**：① "两张图不一样"先问**它们是怎么渲染出来的**，再问产品对不对；
      ② 比图形/文本/字节这类东西，**两侧要走同一条路径**（同源 or 冻结同一份基准）；
      ③ 与第 **229** 条（"从第三方库抄来的纯函数要先用真库量一遍"）同族：**工具的行为也是判据的一部分**。

<a id="268"></a>
268. **平台开关在"命令被转交给已有进程"那条路上会被吞掉：此时要用页面自己的能力**
      （第十九条轨道第二批，2026-09-23）：
      背景：用户要"应用默认 16:9"。第一版给 Edge 加 `--window-size=1280,720`，**单测绿、代码对**，
      可真机上窗口还是 `1010x1084`：Edge 已经在跑的机器上，`msedge --app=<url>` 是**把命令转交给
      已有浏览器进程**（启动器自己立刻退出），那个开关**被忽略** —— 换 `1600,900` 一样、加
      `--user-data-dir` 也一样（同一进程接手）。修法：**加载页里一句 `window.resizeTo(1280,720)`**
      （实测三次采样都是 `1280x720`、导航到界面之后尺寸保持），`--window-size` 照发当提示。
      ⇒ **可复用形状**：① 命令行开关的**生效前提**要单独验（"我们发出去了" ≠ "它被采纳了"）；
      ② 进程间转发（单实例应用、D-Bus/命名管道转发、shell 激活）会吃掉一部分参数 ——
      这条路上**页面/服务端自己的能力**更可靠；③ 与第 **262** 条同族：判据要打在**消费者**的行为上。

<a id="269"></a>
269. **不变量的"独立副本"放进验收程序时它就不在闸门里 —— 改装配面必须跑验收全量**
      （第十九条轨道第二批，2026-09-23）：
      背景：`internal/webstatic` 的注入点清单有**三份** —— 包内 `InjectionPointCount()`、
      单测 `assembly_test.go`、**`acceptance/38` ①.1/①.2 的逐项表**（第三份是**有意**保留的独立副本，
      作用正是抓住"新加了一个注入点却没人登记"）。第二批给 `Deps` 加了第 4 个注入点 `Favicon`，
      前两份当场改掉、`go test ./...` **全绿**；而 `acceptance/38` 那份只在**验收全量**里跑
      （`D50` 之后它不在提交闸门里）⇒ 它**悄悄红掉**：`①.1 注入点逐项非 nil（3 项，与包自报 4 对账）`。
      本次是收尾时单独跑 `_scratch/run_all_acceptance.sh` 才现形（第一遍 `PASS 58 / FAIL 1 / SKIP 1`；
      补上第 4 项后 **`PASS 59 / FAIL 0 / SKIP(自报 winlocal) 1 / 共 60`**）。
      ⇒ **可复用形状**：① **"闸门 rc 全 0"不等于"验收全绿"** —— 两者是两套判据、两段时间
      （`D50` 明说了这件事，本条是它的第一次实际兑现）；② 凡是**清单/条数类**改动（注入点、闸门名单、
      注入点表、域清单），跑完单测后**必须问一句"还有哪份副本不在这条命令的覆盖里"**；
      ③ 与第 **224** 条（可达清单不变式）第 **263** 条（补缺省名单要全树对账）同族：
      **清单的每一份副本都要有它的执行者，否则它只是在等一个没人跑的命令**。

<a id="270"></a>
270. **适配层"认不出来就跳过" = 静默丢行：面上一片正常，两套假件全绿**
      （第十九条轨道第三批，2026-09-24）：
      背景：用户报「部署完成项目没出现在我的项目页面中」。真机取证（全程只读）：
      `~/.deployfix/deployed.json` 里**有 1 行**（1366 B，无 BOM，JSON 合法），
      `GET /api/v1/deployed/<id>`（详情面）**200 + 完整那一行**，而 `GET /api/v1/deployed`（列表面）
      回 **`{"deployed":[]}`**；把真文件喂进 Go 读取链（`internal/registry` / `internal/deployed`）
      也是 `rows=1`。根因在 `internal/web/web.go` 的 `ListDeployed` 适配层：

      ```go
      rows := deployedEnv.ListWithStatus()          // []any，元素是保序对象 *pyjson.Object
      for _, row := range rows {
          if item, ok := row.(map[string]any); ok { // ← 每一行都断言失败
              out = append(out, item)               //   每一行都被丢掉
          }
      }
      return out, nil                               // ← 照样回 (空表, nil)，一声不响
      ```

      **为什么三套判据都没抓住**：① `internal/httpapi` 的金标假件直接写
      `ListDeployed: func() … []map[string]any{}` —— 形状"对"但是**空表**，
      **把适配层整段短路掉**；② `internal/deployed` 的金标验的是这一层算出来的行（本来就对）；
      ③ `acceptance/65`（专测"两个引擎互读数据目录"、注释里写着"用户看到的就是『我的项目不见了』"）
      验的是 `registry` 能读 Python 写的表 —— **也到不了适配层**。
      ⇒ **可复用形状**：① **类型断言 + 跳过 ⇒ 空表是一个"合法返回"**，调用方看不出任何异常：
      凡是"把一批东西逐项转成另一种形状"的适配层，**默认分支必须是响亮回错**（点名第几项 + `%T`），
      **不许 continue / 不许裸 ok 判断**；② **同一个文件的相邻两个面给出不同结论**（详情有、列表没有）
      时，先怀疑**适配层/形状**，别急着怀疑数据与写面 —— 数据那条路只要有一个消费者是通的，
      写面就基本是好的；③ **假件的形状要跟生产者一致**（假件回"目标类型"会让适配层永远不被执行，
      这是这类 bug 最喜欢的温床，与第 **158⑤/169** 条同族：形状对不上就整批丢）；④ 判据要打在
      **真装配（`web.Build`）+ 真数据（磁盘登记表）+ 真 handler** 上，并且**按条数对账**
      （"2 行必须回 2 行"），**不是**"至少有一行"；⑤ 反证要把**旧的静默形状**打回去 ——
      本次 R1（摘掉响亮回错、留旧的丢行）⇒ 两条新判据**都必红**，且红的正是
      `登记表里 2 行，只回了 0 行`。

<a id="271"></a>
271. **自调用契约跨了二进制就失效：`[selfExe, 子命令]` 必须**每个**产品 exe 都认**
      （第十九条轨道第四批，2026-09-24）：
      背景：用户向导页点「浏览…」得到「选择器没有返回结果（退出码 2）：**✗ 认不出的参数：
      pick-folder …**」。根因不是选择器坏了，而是**契约的主语错了**：`internal/folderpick`
      的 argv 只有一种形状（冻结产物那一支）`[selfExe, "pick-folder", <初始目录>]`，
      而向导的「浏览…」走 `setupgui.systemPickFolder → folderpick.ChooseFolder` ⇒ 它起的是
      **`DeployFix-Setup.exe` 自己**；那个入口只认 8 个开关，**不认 `pick-folder`**
      ⇒ 子进程回 2 + 用法文本。参考实现里没有这一档（Python 的向导**在进程里**
      `filedialog.askdirectory`，从不起自己）⇒ 是 Go 侧把"引擎侧起子进程"的契约照搬到了
      另一个二进制上。修法：装机器也认这条隐藏子命令（两行，先于 `parseArgs`、机器档）。
      ⇒ **可复用形状**：① 凡是"**起自己**再传子命令"的契约（`selfExe + 子命令`、
      `os.Args[0] + 子命令`、测试二进制的双身份 `TestMain`），**每个会用到它的二进制都要有一条
      判据**（"它认这个子命令"）；② 这类失败**长得像功能不好用**（"弹不出来""没反应"），
      而根因在分发/入口，不在功能本身 —— 看到"选择器/更新器/自检**没有返回结果**"先去看
      **子进程的 stderr**（这次那句"认不出的参数 + 用法"就是全部答案）；
      ③ 判别性判据可以做到**零 UI 副作用**：把 PATH 砍到"选择器弹不出来"是**预期**的
      ⇒ 修好的必须回 `rc=2 + 一行 JSON + stderr 空`，坏的会回"认不出的参数 + 用法"。

<a id="272"></a>
272. **"说不清"绝不能当成"没问题"：破坏性步骤前的预检要有三档，且**次序**就是判据**
      （第十九条轨道第四批，2026-09-24）：
      背景：用户报「没装成功：`remove D:\DeployFix\app\DeployFix\DeployFix.exe: Access is denied.`」。
      真相比"没装成"坏得多：`ClientInstall(Force:true)` 的第二步是
      「检测到既有安装，先清理：`os.RemoveAll(<root>)`」，而 `os.RemoveAll` **尽力而为** ——
      正在运行的 exe 删不掉，于是**其余文件已经全删了**（`install.json` / `engine.zip` /
      卸载脚本 / 启动器），旧安装被删成半残、新安装也没装上 ⇒ 用户既没得用、连退路都断了。
      修法：在**任何删除之前**先停掉**这个根**里在跑的进程（`Get-CimInstance` 按
      **可执行文件路径前缀**判归属 → `taskkill /T /F` → **再列一次复核**）；
      拿不到 PowerShell / 命令失败 / 复核还有剩 ⇒ **一个文件都不删**地失败。
      ⇒ **可复用形状**：① 破坏性步骤（删根、覆盖、迁移）前的预检必须是**三档**
      （确定没有 / 确定有⇒处理掉 / **说不清⇒停手**），"说不清"那一档最容易被写成"当成没有"；
      ② **次序本身是判据**：`[stop, install]` 与 `[install, stop]` 是"旧安装完好"与"旧安装删残"
      的区别 —— 判据要断言**调用次序**，不是"调过没有"；③ 判定归属要用**路径前缀**
      （并先去掉尾部分隔符，否则 `D:\App` 会连 `D:\AppX` 一起杀）；④ 同类风险的另一个面：
      正在运行的产物会**锁住构建输出**（本轮 `go build` 写 `dist/gobuild/DeployFix-Setup.exe`
      报 `permission denied`，因为用户的向导进程就是那个文件）—— 编之前先确认没有在跑的旧产物。

<a id="273"></a>
273. **"新版本没应用上"要先证伪：装机脚本给的环境会被**应用继承**，症状长得像产品缺陷**
      （第十九条轨道第四批，2026-09-24）：
      背景：用户说「你改动后的新版本好像没应用上，因为我看组件模板显示 docker 未启动，
      然后 git 找不到 %PATH%」。三步事实先摆出来：新 exe 的 sha256 已换、`install.json`
      的版本已是 0.56.55 ⇒ **新版本应用上了**；真正的差异在**环境**。做法：
      ① 读**运行中进程**的环境块（`NtQueryInformationProcess` + `ReadProcessMemory`，
      只打白名单键）⇒ `PATH` 正是我那条自动化装机脚本为了让向导走第 ③ 档（不弹浏览器、
      把一次性交换码留给脚本）而临时设的那三个目录，被 `open_after` 拉起的客户端与它起的引擎
      **一路继承**；② **A/B**：同一个引擎二进制 + 两个临时 `DEPLOYFIX_HOME` + 两个端口，
      **只换 PATH** ⇒ 被砍过的：`docker_cli=false`、`forms` 全 false；正常的：`state=ready`、
      compose/dockerfile/k8s 全 true；③ 结论：**产品是如实的**（它就按自己的 PATH 探），
      错在"谁给了它这份环境"。
      ⇒ **可复用形状**：① "某功能没生效"先分三层：**产物换没换**（sha256/版本）、
      **进程起没起**（跑的是哪份 exe）、**它看到的世界对不对**（环境/PATH/数据目录）——
      这次是第三层；② 自动化脚本改过的进程环境会**跟着子进程一路走**
      （装机脚本 → 向导 → 客户端 → 引擎 ⇒ 四个进程），所以"临时改一下环境"必须在**收尾**
      用**正常环境**重启一次（`explorer.exe <桌面 .lnk>` 继承 Explorer 的环境），
      并把 `capabilities` 的 `container_env` / `forms` 两行做成装机收尾判据；
      ③ 与第 **270** 条同族：判据要打在**消费者看到的东西**上（这里是引擎的能力表），
      不是"我们发出去了什么"。

<a id="274"></a>
274. **窗口宿主的判据要打在"窗口"上，不是"进程 argv"上 —— 同一个坑第二次踩**
      （第十九条轨道第五批，2026-09-24）：
      背景：换客户端壳（内嵌 WebView2 原生窗口）的真机验收里，判"降级链还在不在"的第一版
      判据是"活动进程的 `msedge.exe` 命令行里有没有 `--app=`" ⇒ 报 **FAIL**（0 个）。
      真相当场可查：**Edge 已经在跑**，`msedge --app=<url>` 是把命令**转交给已有浏览器进程**、
      启动器自己立刻退出 ⇒ 活着的 msedge 进程命令行里**根本没有** `--app=`；而屏幕上
      **明明有一个** Edge 应用窗口（`class=Chrome_WidgetWin_1`、标题「妙手 · DeployFix 部署 Agent」、
      `pid` 属于 msedge）。改成按**窗口**判（标题 + 属主进程名）⇒ 通过。
      ⇒ **可复用形状**：① "某个程序被拉起来了"要按**它的产物**判（窗口 / 端口 / 文件 / 服务状态），
      **不要**按启动命令的痕迹判 —— argv 是"我们说出口的话"，窗口才是"对方做出来的事"；
      ② 这条**与第二批第 268 条是同一个物理事实的第二次现形**（那时是 `--window-size` 被吞，
      这次是 `--app=` 在进程表里看不见）：凡"单实例应用 + 进程间转发"的宿主
      （Edge/Chrome、D-Bus、命名管道、shell 激活），**命令行都不是可靠证据**；
      ③ 假红的代价与假绿一样大：它让人去查一个**根本没坏**的降级链（本轮为它多花了一轮真机）。

<a id="275"></a>
275. **决策里的"环境前提"会过期：写决策时把前提连**日期与复测条件**一起记下来**
      （第十九条轨道第五批，2026-09-24）：
      背景：`D45`（2026-09-22）淘汰"WebView2 内嵌窗口"的理由之一是"**本机拉新依赖会超时**
      （`proxy.golang.org` 连不上）"。两天后复测：`GOPROXY=https://goproxy.cn,direct`
      ⇒ `go get github.com/jchv/go-webview2@latest` **1 秒**、交叉编 **1 秒**、模块 MIT/纯 Go/
      `go:embed` 自带 loader ⇒ 那条前提**已经不成立**，用户于是拍板换壳。
      ⇒ **可复用形状**：① 决策文本里的"做不到"分两种：**原理性**（cgo 会毁掉交叉编、
      WebView2 在**安装之前**不可保证存在）与**环境性**（本机网络、某个缓存、某台机器的状态）；
      环境性前提**必须**写清"什么时候量的、怎么复测"，否则下一位接手者会把它当原理性禁令；
      ② 复审这类前提的成本通常是**一条命令**（`go get` + 一次交叉编），收益可能是整条路打开 ——
      所以"用户提新方案"时，**先复测被淘汰方案的否决前提**，再谈要不要推翻结论；
      ③ 与第 **250** 条族（"结论要带证据与日期"）同源：结论可以留，前提必须可复审。

<a id="276"></a>
276. **尺子本身也必须是准的：DPI unaware 的探针量 DPI aware 的窗口，量到的全是虚拟化数字**
      （第十九条轨道第六批，2026-09-24）：
      背景：用户报「界面内容特别糊，分辨率感觉特别低」。改完（进程加 PerMonitorV2 清单 +
      尺寸按 DPI 缩放）之后，产品自己的日志写着 `窗口DPI=120 ⇒ 1600x900 @(480,240)
      SetWindowPos=1（成功）`，而我的探针量出来是 `1280x720@(384,192)` ⇒ 判据报 **FAIL**。
      真相：`1280x720@(384,192)` 正好是 `1600x900@(480,240)` **÷1.25** ——
      **探针（PowerShell，DPI unaware）拿到的是被系统虚拟化过的坐标**，产品其实是对的。
      修法：探针开头先 `SetThreadDpiAwarenessContext(PER_MONITOR_AWARE_V2)`；
      截图同理（unaware 进程 `CopyFromScreen` 截出来的也是虚拟化后的画面）。
      ⇒ **可复用形状**：① 判据要知道**自己站的那把尺子**受不受被测对象那套缩放/坐标系影响
      （DPI、虚拟屏、多显示器、容器里的 cgroup 限额、时区、locale …）；
      ② 出现"产品日志说 A、探针说 B"时，**先怀疑探针**（产品日志是它自己视角的第一手），
      再去看两边坐标系/单位是否同源；③ 与第 **267** 条（期望图必须与实测图同源）同族：
      **两侧都要走同一条路径**，否则差异来自工具而不是被测对象。

<a id="277"></a>
277. **换了宿主，就丢了宿主"白捡的性质"：换代时要列一张"旧宿主替我做了什么"的清单**
      （第十九条轨道第六批，2026-09-24）：
      背景：客户端壳从 Edge 应用模式换成内嵌 WebView2 之后，用户报"界面特别糊"。
      根因不是 WebView2 的毛病，而是**我们自己的 exe 没有 DPI 清单**：Windows 按"不感知"处理，
      把整个窗口位图放大 1.25×。**Edge 档从来没有这个问题，唯一原因是 `msedge.exe` 自己声明了
      PerMonitorV2** —— 那份声明是旧宿主"白捡"给我们的，换壳时没人想起它。
      ⇒ **可复用形状**：① 换代（换框架/换宿主/换运行时）时，除了"新宿主能做什么"，必须问
      "**旧宿主替我做了什么**"（DPI 感知、单实例语义、快捷键、右键菜单、字体回退、
      cookie/代理设置、崩溃恢复…）；② 这类性质**没有代码**、也没有判据，只存在于旧组件的
      清单/默认值里 ⇒ 只能靠**用户报告**或**换代前的属性盘点**发现；③ 判据要能直接量那个性质
      （本轮：`GetProcessDpiAwareness` == 2，改之前是 0）—— 别用"看起来清楚了"当判据。

<a id="278"></a>
278. **"参考实现"与"产品"分家的那一刻，所有"以参考实现为源"的判据都要重新定锚**
       （P0 界面换锚，2026-09-24）：
      背景：Go 版独立之后产品的界面是引擎 `go:embed` 的那一份，可**界面守卫仍然全部指着 Python
      备份那一份**（8 个 pytest 文件 + `acceptance/38` ④.9 + `regen.py` 的"拷副本" + 界面 JS
      语法自检）—— 于是"改了产品界面，一条守卫都不会响"。**它不是判据失效，而是判据的对象消失了**：
      那些测试**继续变绿**，绿的理由是"那份文件没人改了"。
      ⇒ **可复用形状**：① 任何"以别的东西为源"的判据（金标、drift 守卫、跨树逐字节比对）
      都要写下**它锚在谁身上**，并在"那个源不再是源"时**成批重定锚**；② 定锚之后要**再钉一条
      "锚点守卫"**（本轮的 `tests/test_ui_source_of_truth.py`：谁读哪一份 + 批量扫全树 + 例外逐条
      带理由与"必须存在的标记"）—— 否则下一个人会把某条判据写回旧源，而**没有任何东西会红**；
      ③ 判据搬家时要**先问"这条判据在消费什么事实"**：如果是"产品自己的字节"，它就不该住在
      "参考实现的记录"里。

<a id="279"></a>
279. **"不许手改金标"遇上"参考侧已冻结"时，出路是把判据搬到它该在的那一层，不是破例手改**
       （P0 界面换锚，2026-09-24）：
      背景：`regen.py --check` 的口径是"跑一遍 Python 参考实现再与已提交的金标比" ⇒ 只要 Go 那份
      界面与 Python 那份分叉，`INDEX_BYTES` / `INDEX_SHA256` / HTML 响应体的 `bytes`/`sha256`/
      `content_length` 就**永久红**（手改 `expected.json` 也救不回来 —— `--check` 重算的是 Python 的值）。
      ⇒ **可复用形状**：① 先分清"这条判据冻的是**行为**还是**某个实现里的字节**"：
      行为（状态码 / 头 / 路由方法 / 404 形状）该留在金标里；"某个具体文件的字节"要**搬到它的主人那一层**
      （本例 = Go 侧单点 `constants.go`，并由 `ui_pin.py` 做唯一写面）；② 搬完让 regen **从新主人算**
      （`ui_source_bytes()`）⇒ `--check` 重新自洽，而判据**一条没少**（还多了真机 `acceptance/38` 那两条）；
      ③ "掩码"比"改期望值"干净：不记某一格 ≠ 放宽判据，前提是**那一格在别处有更硬的判据**；
      ④ 写死的值一律配脚本（`ui_pin.py`），手改必漏 —— 历史上同一组数曾被抄在 5 个文件里。

<a id="280"></a>
280. **"登记成有意差异"的那一条，要用用户的时间尺度复查一遍**（P2，2026-09-25）：
      背景：`exec_command` 的"实时流"从 P2 第二十块起就登记成**有意差异**（内容对、时间点不对），
      一路绿到 2026-09-24 —— 因为**所有判据都是短命令**（金标假件是同步逐行回调、真机自检也都秒级）。
      用户一句「长达 1 个小时的任务会存在误认为程序卡住的问题」才把它翻出来；真机取证是
      "两个日志文件之间 **28 分 19 秒零字节**"。
      ⇒ **可复用形状**：① 登记"有意差异"时**连它的后果一起估个量级**（这里是"几十分钟零事件"），
      量级大就不能只登记、要排进计划；② 凡"时间点 / 时延 / 顺序"这一类差异，判据必须**用真时间**量
      （本轮 `internal/proc/stream_test.go`：命令末尾 `sleep 1.2`，断言第一条输出比进程退出早 ≥0.6s）；
      ③ **短命样例永远照不出这类差异** —— 验收要专门造一条"够久"的样例。

<a id="281"></a>
281. **无界 join 会把"超时"变成"等它自己结束"**（P2，2026-09-25）：
      背景：`RunStreaming` 第一版在 `cmd.Wait()` 之后**无界**等读线程；而 kill 的只是**直接子进程**，
      `sh -c "sleep 30"` 在某些 shell 下 fork 出的**孙进程仍攥着管道写端** ⇒ 读线程得等它自己退出，
      于是"0.7 秒的超时"**30 秒才回来**（`TestRunStreamingTimeout` 当场打印 `30.001995681s`）。
      ⇒ **可复用形状**：① **收尾永远要有界**（参考实现是 `reader.join(5)`；我们取 1s 并做成
      `StreamOptions.DrainGrace` 写在注释里）；② **kill 一个进程 ≠ 它的子孙都死** —— 要管道 EOF
      就得处理子孙（进程组 / 或有界放弃，并把"放弃"写清楚）；③ 这条也只有**真子进程**测得出来。
      ⚠ **2026-10-22 补（v0.56.113）**：这一条当时只修了 `RunStreaming`，`RunText` 那条路**一行都没改**
      —— 同一个坑在 2026-10-22 的 `se12c916940` 现场又咬了一次（300s 拖成 878s）。字段现在挪到
      `Options.DrainGrace`、两条路共用，见第 **295** 条。

<a id="282"></a>
282. **让新特性对老契约"零副作用"，比给它加例外更省事**（P2，2026-09-25）：
      背景：`边跑边落盘` 第一版在启动时就 `mkdir`、收尾前又 flush ⇒ `tools` 金标**立刻红**
      （那一域把每一次 FS 调用逐条记进 `calls`）。改法不是去改金标，而是把它设计成
      "**只有跑得久的命令才在运行期写盘**"（2s / 64 行节流；跑完即结束的命令**一个字节都不多写**）
      —— 于是老契约**一个字没改**，而用户要的效果（运行期点详情看得到输出）照样有。
      ⇒ **可复用形状**：① 撞上"新行为 vs 老契约"时先问"这个行为对**短场景**有正收益吗" —— 没有就把
      触发条件收到真正需要的场景上（体验与契约同时保住）；② 反过来：**别为了让判据变绿去改判据**，
      要改的是"**什么时候**做这件事"。

<a id="283"></a>
283. **同一份事实有两个来源时，"成功分支"要挑对那一个 —— 而判据必须钉在**接线**上**（P3a，2026-09-25）：
      背景：参考实现的两个分支用**两份不同的**项目事实 —— `app.py:706`（被自检阻断那条）用
      `facts_of(profile)`（接入那一刻），`app.py:727`（**成功**那条）用 `facts_of(ctx.project)`
      （agent 刷新之后）。Go 侧两处都写成了 `profile`，而 `profile` 全程没被重新赋值 ⇒
      **当场那张成功卡**永远显示"接入时空目录"的旧事实（`unknown`/端口 0），
      而**刷新页面或从历史打开反而是对的**（历史读库里落的那份 = 刷新后写的）。
      更糟的是它**零金标覆盖**（那一域的 `session` 只冻 SSE 帧序）⇒ 悄悄腐化了两轮。
      ⇒ **可复用形状**：① 迁移一个"有两条相似分支"的函数时，**逐个分支核对它读的是哪一份状态**
      （尤其 `x` 与 `ctx.x` 只差一个前缀的那种）；② "函数算得对"证明不了"调用点传得对" ——
      判据要**两条都有**：值级单测（喂哪份得哪份，**判别性**：两份结论必须不同）+ **源码级接线守卫**
      （断言终局那格传 `&agentCtx.Project`、被阻断那条仍传 `profile` —— 两侧都是契约，别"顺手统一"）；
      ③ 用户看得见的那张卡如果"当场错、刷新后对"，第一嫌疑就是**写盘的那一份比读盘的那一份旧**。

<a id="284"></a>
284. **修"已知错"要把作用域收窄到只覆盖那一种，别顺手改成"更聪明的规则"**（P3a，2026-09-25）：
      背景：主端口取"compose 声明序里第一个 service 的宿主端口"⇒ 芋道现场 `mysql(13306) → redis(6379)
      → server(48080)` 让访问地址指向**数据库**。第一版改成"**永远**排除基础设施后取第一个业务服务"
      —— 金标 `port_from_facts_wins_over_procs` 当场红（它冻着"`facts.port` 优先于进程端口"，
      `port 7777` 被换成了 3000）。改成 `EntryPortFor(targets, current)`：**只有当前主端口确实
      落在基础设施服务上时**才换，其余（含"说不清归属"）**一个字不动** ⇒ 用户那个 bug 照样修好，
      而金标一条没动。
      ⇒ **可复用形状**：① 遇到"某个判据挑错了"，先问"它错在**哪一种输入**上"，把新规则的作用域
      限在那一种上（`已知错才改` 比 `换个更聪明的默认` 安全得多）；② 判据最值钱的用法是**当反例**：
<a id="289"></a>
289. **"动态内容"要做成**取回来**，不是**抄一份**：跨语言的表只有一份，界面运行时去取它**（P4，2026-09-25）：
      背景：供应商预设（8 家 + 自定义）要同时给"界面下拉框"和"后端取模型"用。第一条路是
      在 `index.html` 里再写一张 JS 表（上一批"组件角色表"就是那么做的 —— 靠一条**两侧对账**
      守卫把两份钉在一起）。这一批换了做法：表放 Go（`internal/llm/presets.go`），界面启动时
      打 `GET /api/v1/llm/presets` 取。两种做法的差别不是"省一条守卫"，而是**漂移的可能性本身
      消失了**：对账守卫只能保证"你改的时候当场红"，取回来则是"根本没有第二份可改"。
      ⇒ **可复用形状**：① 能"运行时去取"的跨语言数据，优先取回来（只有当那条路被闸门/离线/性能
      挡住时才退回"两份 + 对账"）；② 反证要写成**审计式**的 —— 这一批的守卫是"界面源码里**不许
      出现任何一家的接口地址**"（一出现就说明有人又抄了一份），比"表里这几项必须相等"更难绕；
      ③ 抄一份最容易发生在"顺手写个 placeholder"的时候 —— 这一批真被抓到一处
      （`placeholder: "如 https://api.deepseek.com/v1"`），改成了中性的 `api.example.com`。

<a id="290"></a>
290. **"补迁移"要连**调用方**一起验：路由补上了，按钮却早已不在 DOM 里**（P4，2026-09-25）：
      背景：界面「测试连接」打 `POST /api/v1/llm/verify`，而 Go 侧**从来没注册**这条路由
      （Python 侧有）⇒ 保存 key 之后必然显示"测试失败：HTTP 404"。这一批把路由补上了（复用
      `internal/doctor` 那条路），顺手想把按钮也摆回来 —— 结果发现**按钮在 v0.48.0 就被删了**，
      而挂按钮的那句 `if ($("llmVerifyBtn")) ...` 写在脚本**顶层**：面板是 `renderLlm()` 动态
      生成的，脚本跑那一刻按钮还不存在 ⇒ 即使把按钮写回模板，事件也**永远挂不上**。
      ⇒ **可复用形状**：① 补一条端点的迁移，判据要一路查到**用户点得到的那一点**（模板里有 +
      事件真挂上），只查"路由注册了"会漏掉这一整类；② 动态生成的 DOM，**事件要在生成处挂**
      （"脚本顶部统挂一次"这种写法对动态节点是死代码 —— 用 `if (el)` 包着更让它静默）；
      ③ 一句 `if ($("x")) el.onclick = …` 是"看起来在接线"的典型：守卫要判**它在哪个函数里**。

<a id="291"></a>
291. **"内容物是不是最新版"要**三层一起核**：产物名 → 包内版本 → 装完的字节；而"构建失败"的第一嫌疑是
      **上一轮的产物还被进程攥着**（正式档，2026-09-25）：
      背景：用户问「setup 的内容物换为最新版的了吗」。查法不是看文件名，而是**跑安装器自己的自检**：
      `DeployFix-Setup.exe --selftest` 里那行 `payload.embedded — 客户端 …-0.56.55.zip + 引擎
      deployfix-engine-0.56.55.zip` 才是"肚子里到底是什么"的唯一实据（文件名只能说明我们**打算**
      装什么）。同一个动作还验了 `PE subsystem == 2`（GUI）—— 少了它双击会"响亮回 2 却看不见"。
      ⇒ **可复用形状**：① "最新版"= **产物名 / 包内自报版本 / 装完之后的文件字节与 sha** 三层都要对
      （这一轮三层: `-0.56.61` 名 → selftest 里的 0.56.61 载荷 → `install.json` 0.56.61 + 装好的 exe
      与 `engine.zip` 的 sha256 == 交付物）；② 正式档的**第一件事是先停掉上一轮的残留**
      —— 这一轮 `go build -o dist/gobuild/DeployFix-Setup.exe` 直接 `permission denied`，
      根因是**两天前那次构建留下的向导进程**（`pid 13636`）还开着、攥着那个 exe（PID 一停，重编秒过）；
      ③ 同一个坑还有第二面：**装完重启应用要用正常环境的那条路**（桌面快捷方式 → Explorer），
      不要用自己 shell 里"为了别的目的砍过 PATH"的进程去拉它 —— 否则引擎会以为这台机器没装
      docker/wsl（这一轮实测：砍过 PATH 拉起时看不到，走快捷方式重启后 `docker,wsl` 都在）。


<a id="285"></a>
285. **要给一个"只有一个"的东西加第二份时：先问能不能收在它里面；非要放宽，就把"放宽什么"与
      "怎么判"分开，并给老形态留一条**逐字退化**的路**（P3b，2026-09-25）：
      背景：`exec_command` 的 cwd 白名单原来是**一个**项目根（`hostpath.IsRelativeTo(cwd, root)`），
      而"前后端分离两仓"天生要两个目录。三种走法里，把第二个仓库 clone 到主根**里面**
      （`<root>/components/…`）看着最省事，但 agent 常见的 `git clean -fdx` / 重建目录会把它连根
      清掉；放会话目录里则会随会话删除而失效（`deployed.json` 那条登记指向一个不存在的目录）。
      最后选了"根集合"（`internal/tools/roots.go` 的 `RootSet`），做法上有三条**可复用**的：
      ① **只放宽"有哪些根"，不放宽"怎么判"** —— 判定仍是同一个 `IsRelativeTo`（同一个词法口径）、
      路径照样先 `Resolve` 归一、落在集合外**照样拒**；② **nil = 老形态**：`ToolContext.RootSet`
      为 nil 时就退回"只有 `Project.Root`"，于是金标/单测/CLI 那些**字面量造上下文**的老路径
      行为逐字不变（这一条让"多根"不必去动任何既有判据）；③ 下游那条"根外绝对路径 → 至少 T2"
      的判定加了**加法入口**（`sandbox.AnalyzeCommandRoots`，老的 `AnalyzeCommand` 一个字节没改），
      并写一条单测把"同一个根、两种入口必须同结论"钉住 —— 否则"新增一条更宽的入口"很容易变成
      "悄悄换掉老入口的语义"。
      ⇒ **可复用形状**：加"第二个 X"时，先写下**三条**：放宽的只是**数量**还是也包括**判定**；
      老形态（只有第一个 X）走哪条路退化；多形态那条路怎么与老路**逐条对账**。

<a id="286"></a>
286. **同一张表要在多处用，就把它做成**一个导出函数 + 一条两侧对账守卫**，别各写一份**（P3b，2026-09-25）：
      背景："组件角色"这张表要服务三处：Go 拼首条上下文消息（`llm` 包）、Go 拼 attach 那条用户消息
      （`internal/web`）、界面标角色并决定启动顺序（`index.html` 的 JS）。第一版在 `llm` 里写了
      未导出的 `componentRolePair`、又在界面写了一小张 JS 表 —— 那意味着"改了 Go 忘了界面"会
      **静默**变成"上下文里叫前端、消息里叫 web"。做法：Go 侧导出 `llm.ComponentRolePair` 让
      `internal/web` 调**同一个函数**（跨包 import 不构成环），界面那张 JS 表则用
      `tests/test_ui_views.py::test_component_role_table_matches_backend` **逐条对账**
      （从 Go 源码里抠 `return "<标签>", "<id>"` 与 JS 的 `{id, label, rank}` 比集合，兜底那一格
      `component` 单独钉）。
      ⇒ **可复用形状**：① 跨语言做不到"同一个函数"时，退而求其次的正确形态是**被对账的两份**
      （守卫从两边源码抠表来比），而不是"两份都靠人记得改"；② 对账守卫要**从源码抠**、别在测试里
      再抄一份表（抄的那份也会漂）；③ 表以外还有**语义**要对：这里是"后端排前面"（rank）——
      顺序这种东西不加判据就会被下一个人"顺手排成字母序"。

<a id="287"></a>
287. **新端点要顺着**老的错误通道**走一遍：没有 `HTTPStatus()` 的错误会掉进 500**（P3b，2026-09-25）：
      背景：`POST /api/sessions/{id}/attach` 要复用建会话那套部署要求校验（`normalize` 端口/目录），
      而它返回的是 `*intake.OptionsError` —— 这个类型**只有 `Error()`、没有 `HTTPStatus()`**，
      而 `httpapi.respondError` 正是按 `HTTPStatus()` 认"这条错误自带状态码"的 ⇒ 不折的话
      用户看到的是 500「内部错误」，而不是真正的理由「端口 99999 超出范围 1-65535」
      （写单测时才发现：断言 `*HTTPError` 直接失败，暴露了这条迁移缺口）。修法：`optionsStatusError`
      把 `*OptionsError` 折成 400 + 原样文案，**两条路都补**（attach 与建会话）。
      ⇒ **可复用形状**：① 新端点"复用老判据"时，把**老判据的错误类型**当成接口来核对一遍：
      它带状态码吗？`respondError` 认它吗？（"复用了函数"不等于"复用了状态码"）；
      ② 单测里对错误的断言要问"**用户会看到什么**"（状态码 + 原样文案），不要只断"有错返回"；
      ③ 顺手发现的老缺口（这里：建会话那条路也有同一个问题）**一起补上并写进 roadmap 行**，
      别留给下一个人再查一遍。

<a id="288"></a>
288. **"这个位置被占了吗"不能只看文件系统 —— 还没落盘的东西也算占**（P3b，2026-09-25）：
      背景：给组件挑落位（`<父目录>/<仓库名>`，重名依次 `-2`/`-3`）时，第一版只 `stat` 候选目录
      是否存在。但"仓库地址"那条路的目录是**agent 稍后才 clone** 出来的 —— 同一个会话里连
      接两个同名仓库（`x/repo` 与 `y/repo`）会**双双选到同一个目录**（单测里 `repo-2` 变成了
      `repo`，当场红）。修法：候选是否被占 = `stat` **或**"本会话已登记的组件根里已经有它"。
      ⇒ **可复用形状**：① 分配"落位/编号/端口"这类**唯一资源**时，判据要覆盖**全部的占用来源**
      （已落盘的 + 已登记未落盘的 + 别人正在用的），别只覆盖最容易想到的那一种；
      ② 时间差是这类 bug 的温床：凡是"先登记、后落盘"的流程，问一句"这段时间里别人能不能挑到同一个"；
      ③ 单测要造**同名**的两个输入 —— "不同名不会撞"这种用例永远绿。

<a id="292"></a>
292. **判据取值必须**锚定行首**：同一份日志里的说明性文案会把判据喂成假绿**（闸门，2026-10-16）：
      背景：提交闸门 `_scratch/verify_remote.sh` 在 `gofmt -l` 那一段先印**测量行**
      `gofmt_listed=1`，紧接着印一句**说明性文案**「上面为空 **且** `gofmt_listed=0` 才算通过」。
      判据（`_scratch/gate_verdict.sh`）当时用**不锚定**的
      `grep -oE 'gofmt_listed=[0-9]+' "$LOG" | tail -1` 取值 ⇒ 取到的是**文案里的那个 0**，
      不是测量值 ⇒ **这一档永远绿**。当日真事：`acceptance/66/main.go` 确实没过 `gofmt`
      （`gofmt_listed=1`），闸门却打出 `gate_verdict=PASS`。反证见
      `_scratch/round_p3/probe_gofmt_falsegreen.sh`：合成一份「测量行 7 + 诱饵行 0」的日志，
      判据回 `bad=0 why=` —— 假绿做实；判据改成锚定 `^` 之后同一份日志回 `bad=1 why= gofmt_listed=7`。
      ⇒ **可复用形状**：① 判据从**日志/输出**里取值时，一律锚定行首（`grep -qE '^KEY=0'`）——
      测量行是行首印的，说明性文案不是；② 更要紧的是**别把判据的 KEY 写进文案**：
      改完判据顺手把 `verify_remote.sh` 那句文案也改成 `` `gofmt_listed` 那一行是 0``（两道保险）——
      地雷拆了，将来别人写出不锚定的 grep 也不会再被同一颗雷炸；③ 这个坑的形状是
      "**同一份输出里既有测量值又有提到测量值的散文**"，凡是有"打印量 + 解释这个量"的地方都要查一遍
      （本仓已核对：全部 key 的未锚定匹配数都是 1，见 `_scratch/round_p3/gate_dup_keys.sh`）；
      ④ 自测脚本（`selftest_gate_verdict.sh`）**当时就已经能抓到它**（case4/case5 红），
      但没人跑 ⇒ 判据的自测要么进闸门、要么每轮显式跑一次，否则它只是"写了"。

<a id="293"></a>
293. **生产装配里写死的降级值，会让装出来的脚本变成空调用**（`Frozen` 恒 `false`，2026-10-16）：
      背景：处置机器上残留的 v0.56.85 旧装（`D:\DeployFix`）时跑它自带的 `uninstall.cmd`，
      `rc=0`、目录确实删了，但**应用和功能里的条目还在**。根因：`src/internal/install/texts.go:255-256`
      有两条 runner 模板 —— `runnerFrozenTemplate = "{exe} uninstall-client --root {root} {extra}"`
      （**对的**）与 `runnerSourceTemplate = "{python} -m deployfix.client_installer uninstall --root {root} {extra}"`
      （Python 时代写法）；走哪条由 `client.go:896-899` 传的 `deps.Frozen()` 决定，而
      `src/internal/install/system.go:56` 生产装配**写死** `Frozen: func() bool { return false }`
      ⇒ 装出来的 `uninstall.cmd` runner 是 `"<exe>" -m deployfix.client_installer uninstall …`，
      而编出来的 Go 客户端**不认 `-m`**（实测 `rc=2` + `✗ 认不出的参数：-m …`）。
      同一台机器对照：`DeployFix.exe uninstall-client --root <不存在>` ⇒ `rc=1` +「未安装（检查位置：…）」
      —— 那条模板是对的。还有两层把信号吃掉：`uninstall.cmd` 用 `start "" cmd /c` 起新窗口（退出码丢了）、
      末尾 `rd /s /q` 照跑 ⇒ 用户看到的就是"卸载了但条目还在"。
      ⇒ **可复用形状**：① 生产装配里凡是"检测当前运行方式"的钩子（这里是"我是不是冻结产物"），
      写死一个常量就等于**永久选错分支**，而错的那条路往往只在**装机之后**才走到
      （单测/验收都不跑它）—— 这类值要么真检测、要么让两条模板**同形**；
      ② 卸载/安装脚本的判据要包含"**它到底调了谁**"：本仓有现成的正确参照
      （`src/internal/install/win/arp.go:47-62` 优先用安装目录里的 `uninstall.cmd`），
      但没人核对过**生成出来的那份**是否可执行；③ 用户报"卸载不干净"时，先看 runner 那一行，
      别急着怀疑 ARP 注册表那一侧。

<a id="294"></a>
294. **卸载按"我记过的名字"删快捷方式，不看它现在指着谁**（在册候选 ⑦ 同族，2026-10-16）：
      背景：`src/internal/install/client.go:1174-1187` 的 `ClientUninstall` 读 `manifest["shortcuts"]`
      里记的路径，`deps.FS.Exists(path)` 就 `Remove` —— **不看那条 `.lnk` 现在的 TargetPath**。
      机器上的实例：残留旧装 `D:\DeployFix\install.json` 记的两个快捷方式与**现役主安装完全同名**
      （桌面根那条 + 开始菜单那条）⇒ 跑旧装卸载器**会删掉用户正在用的入口**。本轮实测它们没被删，
      但那是因为 runner 是空调用（见第 293 条）导致卸载**只跑了 `rd /s /q`** ——
      **是侥幸，不是设计**。同族反面参照：`ClientMakeShortcut` 认"名字即所有权"
      （`client.go:606` 的 `shortcutLinkName`）本身没错，错的是**删的时候不验指向**。
      ⇒ **可复用形状**：① "名字即所有权"要分**写**和**删**两种口径：写的时候按名字找是安全的
      （只碰自己会建的那条），**删**的时候必须再验一次"它现在指向的 exe 是不是我的安装根"——
      同一个机器上装第二份旧版是**必然发生**的事（本机就是）；
      ② 报"卸载器可能会删错东西"时，判据是**清单里记的路径 + 该路径当前的指向**两个字段一起看，
      只看清单（"这是我建的"）永远看不出来；③ 这类删除动作要在**真机**上验
      （`win/` 子包的金标不覆盖 Windows 这一半，同 `install/regen.py:40` 记的口径）。

---

<a id="295"></a>
295. **同一个"收尾无界"往往有两三条路，修了一条不等于修好了**（P1，2026-10-22）：
      背景：`RunStreaming` 在 2026-09-25（第 281 条）就用 `DrainGrace` 把"超时后等读线程"收到 1s，
      但 `RunText` 那条路（`cmd.Stdout = &bytes.Buffer` + `cmd.Run()`）**一行都没改**。2026-10-22 现场
      `se12c916940` 里它把 300s 的 `compose up` 拖成 **878s**：kill 的是 `docker.exe`，而插件
      `docker-compose.exe` 攥着同一个管道写端，`Wait()` 要等内部拷贝 goroutine 读到 EOF。
      ⇒ **可复用形状**：① 修"某个原语的收尾"时，先把**同一个包里的所有出口**列一遍
      （`RunText` / `RunStreaming` / `Start` / `Open` / `Pipe`），每条写一句"它怎么收尾"；
      ② Go 早就给了刹车：`exec.Cmd.WaitDelay`（1.20+），**不要**自己写管道 pump —— 计时起点是
      "ctx 取消 **或** 进程退出"，到点关内部管道并回 `ErrWaitDelay`；
      ③ `ErrWaitDelay` **只在"进程已正常退出"时**出现（非零退出走 `*ExitError`）⇒ 退出码是 0 时
      **不许**把它当失败，否则一次成功的部署会被说成"工具执行异常"（正是这个产品最恨的那种假话）；
      ④ 判据要**两两对照**：同一个孙进程形状，一条给超时（要快）、一条不给超时（要慢）——
      少了后者，"快了"可能只是因为孙进程根本没继承句柄（Windows 的 inherit flag 与 POSIX 的 fd
      继承不是一回事，所以 `acceptance/69` 要两平台各跑一遍，且 ①.3 就是那条对照）。

---

---

<a id="296"></a>
296. **杀一棵树时，「先拍照、再动手」的顺序本身就是判据**（P1，2026-10-22）：
      背景：v0.56.114 实现"超时砍整棵树"。第一版**杀法**是对的（POSIX `Setpgid` + `kill(-pgid)`，
      Windows job object + `TerminateJobObject`），但把"找后代"放进了一个自己起的
      `go func(){ <-ctx.Done(); kill() }` —— 于是和 `exec.CommandContext` 默认的 `Cancel`
      （`Process.Kill()`）**抢跑**。谁先谁后决定成败：默认 Cancel 先杀根 ⇒ 根内后代立刻被 reparent
      到 init（ppid=1）⇒ "按 ppid 找后代"的快照一条都捞不回来 ⇒ 跑出进程组的后代**活下来**。
      实测：同一份代码，`acceptance/70` 的 ①.1 与 ①.4 一条红一条绿（同形判据，只是谁先跑抽到了哪个分支）。
      ⇒ **可复用形状**：① 要**接管**、不要**并行** —— `cmd.Cancel` 是标准库给的唯一官方插入点，
      把"拍快照 + 杀"放进去顺序就确定了（返回 `nil` = 我已收掉；返回 `os.ErrProcessDone` = 早就结束了，
      Wait 不会多报一个错）；② **进程组不是全部**：`kill(-pgid)` 只覆盖"没 setsid 的后代"，
      而本仓库 `proc.Start` 恰恰是 `Setsid` 起步的（「妙手退出、服务还在」）⇒ 必须再按 ppid 扫一遍
      `/proc`，而且**快照必须在杀之前**（根一死就找不回来了）；③ Windows 的 job object 天生覆盖后代
      （成员资格是创建时继承的，与进程组/会话无关），但**别设** `KILL_ON_JOB_CLOSE` —— 那会把
      "命令退出、服务继续跑"改成"服务一起死"；只在超时那一刻显式 `TerminateJobObject`；
      ④ **判定本身也要验**：验收最初红在"正常结束后孙进程还活着"，查出来是**判定**的 bug ——
      WSL 里 `winhost.PidAlive` 走 interop 查的是 **Windows 进程表**，Linux pid 永远查不到
      （"永远判死"）⇒ "该红的"和"该绿的"会一起歪。验收要**直接问本平台**（`kill(pid,0)` / `tasklist`），
      并且必须保留"正常结束 ⇒ 后代还活着"这条锚点：没有它，"杀得干净"和"杀过头"分辨不出来。

---

<a id="297"></a>
297. **同一个「环境里找不到 X」往往有两个入口：修了安装器，不等于客户端也修了**（P1，2026-10-22）：
      背景：用户 2026-10-21 的现场是「PATH 里一个 PowerShell 都没有 ⇒ Setup 第一步就失败」，
      v0.56.111 给**安装器**补了第三档（按 `%SystemRoot%\System32\WindowsPowerShell\v1.0\` 这个
      固定落点再找一次）。可**客户端**建快捷方式那条路（`ClientMakeShortcut` → `deps.Which`）
      一行都没改 ⇒ 同一台机器上桌面/开始菜单两条 `.lnk` **静默**少掉，用户只看到一句
      「找不到 PowerShell：跳过快捷方式」，而那台机器上 PowerShell 明明就在。
      ⇒ **可复用形状**：① 修"环境里找不到某个工具"时，先 `grep` 这个工具名的**所有**查找点
      （`Which("powershell")` / `powershell.exe` / `pwsh`），逐个写一句"它有没有第三档"；
      ② **第三档只对有"固定落点"的工具开**（PowerShell、`taskkill`）：给 `winget` / `git` 也硬兜，
      就等于把"没装"说成"装了"，下游会去跑一条不存在的命令；
      ③ 问到**具体版本**时不许偷换：问 `pwsh`（7）就只能回 7 的那几条，别拿 5.1 顶上 ——
      两者的语法/参数并不等价；④ 判据要成对：一条"**PATH 被裁掉后仍找得到**"配一条
      "**别的工具仍然找不到**"，少了后者，"什么都兜"也能让前者变绿（`acceptance/71` 的 ①.2 与 ①.3 就是这对）。

---

<a id="298"></a>
298. **改金标时要能证明「只多了该多的那几行」**（P2，2026-10-22）：
      背景：v0.56.116 让 `mark_done` 内部那次 `verify_probe` 也落一条轨迹（候选③）。
      agent 金标里有 11 条用例会走到 `onMarkDone`，而金标记的是**逐条调用**
      （`{"monotonic":N}` / `{"now_utc_iso":…}` / `{"open":…}` / `{"write":…}` / `{"close":…}`）——
      多一次落盘 = 每条用例多 5 条记录，且**之后所有** `monotonic` 值 +1、`t_ms` +1000。
      ⇒ **可复用形状**：
      ① 金标是「从参考实现冻下来的」，**不许**用被测实现整份重算 expected.json（那是自己给自己打分）；
      ② 正路是给金标测试加一个**只读的 dump 钩子**（`GOLDEN_DUMP=<目录>`，平时一个字节都不写），
         把每条用例的**实际** `{calls,result}` 落成文件；
      ③ 再写一个**不变量脚本**：只允许「插入 N 个可识别的记录块 + 每块之后 monotonic +1 + t_ms +1000
         + `result` 逐字不变」，其它任何差异**一律拒绝**；脚本绿了才写回 expected.json；
      ④ 写完再跑一遍金标 —— 这一遍绿的含义是「差异就是脚本放行的那几处」，不是「测试通过了」；
      ⑤ 两个坑：JSON 里 `1.0` 与 `1` 的**数值类型**差异会让「全都没变」看起来像「全变了」（比较前先归一）；
         而「尽力而为的旁路」（`logTurn`）碰到没装时钟 / 没装 FS 的单测装配要**跳过**，
         否则一条诊断轨迹就能把只调局部函数的单测打崩（v0.56.116 实测崩在 `a.deps.Clock.Monotonic()`）。

---

<a id="299"></a>
299. **验「GUI 程序弹框时不挡主流程」，先得让框真的弹出来**（P2，2026-10-22）：
      背景：向导第 3 档（没有窗口宿主 + 没有控制台）会弹一个模态框告诉用户「请手动打开这个地址」；
      v0.56.116 把它的弹框挪到后台线程，好让自退看门狗先跑起来。单测只能覆盖 `visible` 这一层，
      真机判据第一版**三条里错了两条**，全是**量具**的问题、不是产品的问题：
      ① **`Start-Process` 起 GUI 子进程，它会继承父进程的控制台句柄** ⇒ `hasConsole` 仍为真 ⇒
         `pops()` 为假 ⇒ **框根本没弹**，而进程 5.9s 自退（看起来"通过"）。正解：把 stdout/stderr
         重定向到文件（子进程的标准句柄不再是控制台）——那时框才会弹，日志也顺便有了。
      ② **`Start-Process -PassThru` 配重定向时 `ExitCode` 读出来是空的**（`WaitForExit()` +
         `Refresh()` 都不行）。正解：直接 `[System.Diagnostics.Process]::Start($psi)` 拿进程对象，
         `WaitForExit()` 之后 `ExitCode` 才有值。
      ③ **「框真的弹了」是可观测的**：弹框是进程的主窗口，轮询 `(Get-Process -Id $p.Id).MainWindowTitle`
         就能抓到标题（本例抓到「DeployFix-Setup：没有窗口宿主（向导仍在运行）—— 请手动打开下面这个地址」）。
         只断言"进程退了"是**假绿**：框没弹时进程当然也会退。
      ⇒ 通用形状：**验证一个"弹框不该阻塞"的修复，必须同时断言「框弹了」与「流程走完了」**；
         只验一头，就会把"什么都没弹"当成"弹了也不卡"。

300. **把「一次性脚本」立成正式验收程序时，有三件事缺一不可**（P1，2026-10-22）：

   v0.56.117 的向导自退证据是一份 `_scratch` 里的 PowerShell 脚本 —— 它绿了，但「绿」只是人读输出时的判断；
   v0.56.118 把它立成 `src/acceptance/72`。立的这个过程暴露的常识，比脚本本身值钱：

   ① **前提缺失必须自报 SKIP，不能 PASS**。这个程序要一份带真载荷的 `DeployFix-Setup.exe`；没有它、
      或者跑在非 Windows 上，都走不到判据。此时打印 `ACCEPT_RESULT=SKIP` —— 一份「没测」的报告比
      「green」诚实得多（`accept_sweep` 也把 SKIP 和 PASS 分开计数）。
   ② **必须有「非假绿锚点」**。只断言「进程 5 秒内退出」是不够的：如果那一档压根**没弹框**（比如宿主判定有
      控制台），进程同样退得很快 —— 于是「弹框不再阻塞」这条修复反而会在「没弹框」时被判成通过。
      所以要多判一条「窗口真的出现过」（枚举该 pid 的顶层窗口，抓标题）。脚本时代就踩过这个假绿：
      `Start-Process` 让 GUI 子进程继承了控制台句柄 ⇒ `hasConsole` 为真 ⇒ 不弹框，而进程照退。
   ③ **产物路径要能被环境变量覆盖**。`dist/gobuild/DeployFix-Setup.exe` 在本机实测会被安全软件偶发吃掉
      （第一次跑 72 时它就已经不在了，脚本却还留着上一次的 PASS 记录）⇒ 找产物要支持 `DEPLOYFIX_SETUP_EXE`，
      并且「找不到」要说得像人话（把构建命令写进 SKIP 的理由里）。

   两条附带经验：验收程序里的窗口枚举复用 `winhost` 的 `Gui.EnumerateWindows`（别在 acceptance 里再写一遍
   `EnumWindows`）；子进程的输出要**重定向**（`proc.Start(..., out)`），否则 GUI 子进程会继承控制台句柄，
   判据直接失去意义。
301. **「按这次的参数算」—— 校验逻辑不许另算一套**（P2，2026-10-22）：

    `composeFormPreflight` 要给用户预测「这次 `up` 会不会撞名字」，于是它自己算了一遍容器名。
    算名字需要项目名，而它当时只看了 `config --format json` 的 `name` 和部署目录名 —— **命令行 `-p` 没看**。
    结果：给了 `-p` 的部署，预检按目录名比，比出来的名字根本不是这次 `up` 会建的那个。
    （v0.56.119 修：`projectNameFromArgs` 先看 `-p` / `--project-name`，再退回 `name`、目录名。）

    ① **凡是要「预测某个命令会做什么」，就必须读那个命令的 argv 本身**，别在旁边另写一份推导。
    两份推导一定会在某个参数上分叉 —— 而且分叉时**没有任何报错**，只有一条看起来很有道理的错提示。
    ② **推出来的值要标注是「写死的」还是「猜的」**：候选名分 `explicit`（compose 文件里的 `container_name`）
    与默认名（`<project>-<service>-1`，项目名靠猜）。只有前者能拿来下结论；猜出来的名字撞上别人的项目时
    **必须闭嘴** —— 猜错的时候这次 `up` 根本不会用到那个名字，报了就是假警报（假警报的代价是把正常部署吓停）。
    ③ **同名 ≠ 冲突**：同一个项目名的容器本来就会被 `up` 重建。判断「冲突」要看**归属**（项目名 + compose 文件），
    而不是看名字撞不撞。这条和 #296「先拍照、再动手」是同一族：判据要落在真正的因果上，不是看着像。
    ④ 验收程序别写死产物文件名：`acceptance/72` 只认 `DeployFix-Setup.exe`，发行链交付物叫
    `deployfix-setup-windows-x86_64-<版本>.exe` ⇒ 产物换个名字，判据从 PASS 掉成 SKIP，而 SKIP 很容易被读成「没事」。
    扫目录 + 按 mtime 取最新 + 环境变量可覆盖，三件一起做才算稳。

    > 证据：`internal/verify` 的 `TestComposeFormPreflightHonorsProjectFlag` / `…SilentForGuessedNameWithForeignProject` /
    > `…NotesDifferentComposeFile`；`acceptance/72` Windows 原生 PASS 4/4。

302. **“手工核一次”的判据等于没有判据 —— 而且别拿“总判 PASS”当分项结论**（P2，2026-10-22）：

`--selftest` 的 `payload.embedded` 在 PLAYBOOK 里挂了很久，写法是“人工核它是 ok 还是 warn”。这类条目的结局是可预期的：前几次真核，之后照着上一版的结果抄。它最要命的失败形态又恰恰**不会让总判红** —— `selftestPayload` 在缺载荷时只 `add(stateWarn)`，而 `Result()` 只在有 FAIL 时回 FAIL ⇒ **“肚子里没货”的 exe 自带一个 PASS**，双击后“响亮地回 2 却什么都看不见”。

四条可复用的：

① **判据要盯具体那一条**，不是总判：`acceptance/73` 断言 `payload.embedded` 的 `state == "ok"`，而不是“退出码 0”。凡是“某一项可以让整体变黄/变绿”的设计，验收就得按项断言。
② **验收要能自己取证**：不想为了读 PE 头去要求机器上装 `dumpbin`/`objdump`（那等于把判据换成“你装了没装工具”），就照 Win32 规范自己读 `e_lfanew(0x3C)` → `PE\0\0` → COFF 头 → 可选头 `Subsystem(0x44)` 与机器类型 `0x8664`，三十行代码。
③ **“别人拿不到的东西”恰恰是要报的**：有人提议用 `--filter label=com.docker.compose.project=<我方>` 只查本项目容器 —— 但显式 `container_name` 的冲突正是**别人的**容器占着名字，按本项目过滤会把要报的全滤掉。过滤的前提是“目标集合恰好是过滤后的集合”，这里不是。
④ **读环境变量也要注入点**：直接 `os.Getenv` 看起来最省事，但进程环境是全局的，同一条 `go test` 里前一个用例的 `t.Setenv` 会漏到后一个用例 —— 该加第 16 个注入点就加，“15 个注入点”是个记账数字，不是不可动的契约（`Require()` 与 `assembly_test.go` 的表一起改）。

证据：`acceptance/73` 在 0.56.119 的 Setup 上 6/6（`payload.embedded=ok`、detail 点了客户端产物名、`subsystem=2`、`machine=0x8664`），Linux 沙盒自报 SKIP；`TestComposeFormPreflightIssuesSinglePsCall` 把“多服务也只调一次 `docker ps`”钉住。

303. **“跳过”必须在汇总里长得不像“通过” —— 而旧产物会自洽到骗过所有自检**（P1，2026-10-22）：

两件事叠在一起才危险：

① **口径**：`acceptance/72` / `73` 在缺产物时自报 `ACCEPT_RESULT=SKIP`（诚实），exe 的退出码是 0（必须）。可 Windows 侧的汇总脚本只写了 `if ($rc -eq 0) { $pass++ }` ⇒ SKIP 与 PASS 在汇总里**完全同形**。Linux 侧 `run_all_acceptance.sh` 早在 2026-09 就分了三档（PASS / SKIP(程序自报) / FAIL），两边口径不一致时，人只会看那个更短更舒服的。修法：三档计数 + 把 SKIP 的程序名单独列一行并写明「不是通过」。

② **自洽的旧产物**：`findExe` 找不到 `dist/gobuild` 的新 exe 时会退到 `dist/artifacts` 里的**发行档**。那份旧 exe 的自检是**自洽**的 —— 它报自己的版本，载荷也是那个版本的 zip ⇒ “载荷 state=ok”“载荷版本与 exe 版本一致”**全绿**，可被测的根本不是本轮构建。实测：藏掉 gobuild 的 exe 后，73 拿着 0.56.110 的发行档、对着 0.56.121 的引擎包，前七条全绿。

可复用的三条：

● 判据要么**指出被测对象是谁**，要么就等于没测：①.8「被测的安装器就是这次构建的」用 `dist/gobuild` 里最新的引擎包当期望版本（那个包只有构建才会产生），才是把“这次”钉死的办法。
● 反证要**真跑**：这两条都是靠“把文件藏起来 / 换成旧版本”跑出来的，不是想出来的。藏文件比改代码更省事、更接近真实故障（产物被安全软件吃掉、构建失败没产物）。
● 跨平台脚本里的中文：PowerShell 5.1 按 cp936 读**无 BOM** 的 `.ps1`，中文汇总行会变成乱码（实测 `SKIP(绋嬪簭鑷姤)`）—— 这类工具脚本一律写 ASCII，或存成带 BOM 的 UTF-8。

证据：`src/acceptance/73/main.go` 的 ①.7 / ①.8；`_scratch/round_acceptsweep/run_windows_accept.ps1` 的三档汇总；两次反证（`FAIL=1` 与 `SKIP(self-reported)=1`）。

304. **一句被金标冻住的报错，就往后补、别改字 —— 而「没测」也得有自己的退出码**（P2，2026-10-22）：

    v0.56.122 三条都是「说实话」的活：一句报错只说对了自己知道的那一半、一条验收缺前提时自报 SKIP、一份证据文件每次被覆盖。可复用的三条：

    ① **被断言冻住的文案不要重写，要追加**。`AllPortsBusyTemplate` 的第一句「端口 8988-8998 全部被占用」被 `acceptance/33` 的 ②.8 与 `assembly_test.go` 的 `TestGateClosedPickPortWalksTheRealBranch` 当成「走的是真实分支」的锚点 —— 改了字就等于把一条反证判据弄红。正解：**首句逐字不动**，在其后补第二解（Windows 的 TCP 排除段会整段罩住，`net.Listen` 报的是「访问权限不允许」）。动手前先 grep 两处：谁断言这句话、金标里有没有它。
    ② **同一条消息里的「另一个原因」，要么能区分、要么别写**。同一批改动里我原本还想给 `OccupantNoInfo`（单端口的归因）补一句「也可能没人听」，被 engine 金标当场拦下 —— 单端口被占时我们**确实不知道**原因，补那句话是在猜。最后只在「11 个候选全被占」这条（真的探了 11 次都失败）里说系统保留。
    ③ **「没测」必须长得不像「通过」，也不像「失败」**。`acceptance/72/73` 缺安装器时自报 `ACCEPT_RESULT=SKIP`（rc 0），runner 若只按 rc 分档就与 PASS 同形（v0.56.121 修的）。可即便如此，「谁负责让产物存在」还是没人答：于是 `run_windows_accept.ps1` 加了前置检查 —— 缺产物就把那两条记成 `SKIP(precondition-missing)`、**不跑**、印出构建命令，并**以 rc 2 退出**（rc 1 才是「测出来失败」）。三类结论三个出口：**通过 / 失败 / 没测**。
    ④ **每天覆盖的证据文件等于没有证据**。`run_all_acceptance.sh` 每次 `: > results.tsv`（构建阶段的 SKIP 行要写进去），于是「上次全量什么结论」在磁盘上留不下来 —— 能查到的最远一次全量还是 2026-10-08 的 54/3/1/2，而程序数早已从 60 变成 65。修法不是改造 tsv 的语义，而是**跑完再存一份带时间戳的副本**（`accept_sweep/runs/<平台>-<UTC>.tsv`）并在汇总里印路径：最新一份照旧可预测，历史可追溯。判据：一条「证据」只要不能回答「哪天跑的、跑了多少个」，它就只是日志。
305. **破坏性动作的三道关：确认要看类型、装配只留一份、过程文本别改写**（P2，2026-10-23）：

    v0.56.123 给界面补「会话回滚」入口（此前只有 CLI 能回滚），顺手清掉四处文档/默认值漂移。可复用的四条：

    ① **给破坏性动作加确认时，别用 Python 的"真值"语义**。路由里原本写成 `if !truthy(bodyField(body, "confirm"))`，单测拿 `{"confirm": "no"}` 一打就是 200 —— 因为非空字符串 `"no"` 在 Python 里是**真**，"用户说了 no" 被当成"用户同意了"。要用**真正的布尔解析**（Go 侧 `pyBoolValue`），判据就是那条单测：字符串、数字、`false`、缺键**一律 400**，且**钩子一次都不许被调用**（"没做"比"做坏了"更容易被漏测）。
    ② **同一个装配只许有一份**。`agent.PerformRollback` 的 7 个注入点原本只在一个地方拼（`cli/run_rollback.go`）；给 Web 加入口时最省事的写法是复制那 20 行。可它一旦拼错，症状是**「回滚说成功、文件没回来」** —— 一种安静的错误结论。正解：抽出 `internal/rollback.Perform`，CLI 改委托，两边共用一份；跨层签名缺口（`RollbackFiles()` 没有 error）的适配器一起搬过去，**错误不许折成「无已备份文件」**（有单测钉住：快照文件读坏了要**点名 `snapshots.jsonl`**）。
    ③ **界面别把过程文本改写成"更好的说法"**。回滚返回的是 `agent.PerformRollback` 的契约行（「恢复: <path>」「compose 服务已下线…」「注意：git 工作区变更请人工确认」）；界面若解析成「恢复了 N 个文件」，就等于造了**第二套口径** —— 两边一旦漂移，用户看到的那份永远比真实的乐观。结果卡直接 `textContent = lines.join("\n")`。
    ④ **Windows 上 PowerShell 改 UTF-8 文本会加 BOM，`tomllib` 会当场拒绝**。`(Get-Content -Raw) -replace … | Set-Content -Encoding UTF8` 写出来的是**带 BOM** 的 UTF-8，`pyproject.toml` 于是报 `Invalid statement (at line 1, column 1)`，闸门 `pytest_rc=4` —— 而 `git diff` 只显示「改了一个版本号」，看起来完全无辜。改这类文件用 `[System.IO.File]::WriteAllText($p, $t, [System.Text.UTF8Encoding]::new($false))`，或干脆用改文件的工具（它会按 UTF-8 无 BOM 写）；改完先验字节与 `tomllib.load`。
306. **「跑哪些」应该由被测对象自己声明；分档的判据要能被机器重复检验**（P2，2026-10-23）：

    v0.56.124 把 66 个验收程序分成 `hermetic`（47 个，进提交闸门）与 `host`（19 个，仍只单独跑）。可复用的五条：

    ① **名单会漂，声明不会**。闸门要"每次提交都跑一部分验收"，最省事的写法是 runner 里手写一个包名清单 —— 但新增程序时没人会记得加，漏跑与全绿在退出码上同形（教训 221/249 一族）。正解：档位写在**被测对象自己的源码**里（`src/acceptance/<名>/tier.go` 的 `const acceptTier`），runner 与守卫都只**读**它；`go list ./acceptance/...` 是唯一权威枚举。代价是 66 个两行文件，收益是"漏声明"变成**编译期可见的缺失**而不是静默跳过。
    ② **判据要能回答「换台干净机器还能不能跑」**，不是"看起来不碰网"。落地判据只有一句：hermetic = 只碰临时目录与进程内假件（允许 loopback **临时**端口）；只要出现 `DEPLOYFIX_ACCEPT_ALLOW_*`、`_scratch/build`、`dist/gobuild`、真 ssh、固定端口，就归 host。这条能写成守卫，才有意义 —— 写成"我觉得它不联网"就只是注释。
    ③ **守卫第一次跑就抓到了作者自己**：`acceptance/68` 用了 `dist/gobuild` 的产物却被判成 hermetic，是 `tests/test_acceptance_tiers.py` 报出来的。规则的第一次价值往往不是约束别人，而是把"我没检查就下的判断"变成红灯。
    ④ **用产品入口去验「拒绝」，必然是假红**。38 的 ②.3 要证明"闸门关着时 `engine serve` 一步都不做"，而 `cmd/deployfix-client`（产品入口）的职责就是**给门闸补缺省** ⇒ 拿它去跑这条判据，结论一定相反。反过来，用裸 CLI `cmd/deployfix` 去验"产品该有的默认值"也一样假红。**判据的入口与被验的入口必须是同一个**。
    ⑤ **别在跑全量验收的途中改被测面**。本轮一边跑全量一边 bump 版本，沙盒里的二进制是 0.56.123、程序读的是 D: 上已变成 0.56.124 的源码/`pyproject.toml`/产物目录 ⇒ `38`（嵌入字节 vs 源）、`66`（载荷版本）、`67`/`68`（找 0.56.124 的包却只有 0.56.123 的）**集体假红**，看起来像这一版把四件事弄坏了。要 bump 就等全量跑完，或者先 bump 再编再跑；**"跑的那份"和"改的那份"必须是同一个快照**。
307. **读代码得出的"缺陷"要拿行为证据复核；改的是规则形状时说清楚它今天不改变什么**（P2，2026-10-23）：

    v0.56.125 做架构审查 R3（状态机收尾）。审查结论写的是「每轮把状态压回 DIAGNOSE ⇒ PLAN 活不过一轮」。可复用的四条：

    ① **"会抹掉状态"与"能观察到被抹掉"是两件事**。`PLAN` 在 `onSubmitPlan` 里是**同步**解决的（立刻转 APPROVE 或回 DIAGNOSE），`VERIFY` 只在 `onMarkDone` 内部短暂出现 —— 所以那条 re-pin 实际上几乎打不着。删掉它之后 **`agent` 金标一字未变、90 条用例全绿**。这是好事（说明改动没有偷偷改变任何既有轨迹），但**不能**把它吹成"修好了一个用户可见的缺陷"；roadmap / 提交信息里要写"对现网行为零差异，改的是规则的形状"。
    ② **删一条规则前，先弄清它当初为什么在**。那句 re-pin 的动机不是随手写的：冻结的转移表里只有 DIAGNOSE / APPROVE 有 →EXECUTE 的边，而写操作必须落到 EXECUTE —— 于是"每轮先抹成 DIAGNOSE"等于用状态的真实性换转移的合法性。正解不是删了就算，而是**在真正需要那一步时搭桥**（`goState`：直连边不存在就先回 DIAGNOSE，两步都发事件）。少了这一步，PLAN 状态下的一次写操作会变成"只发一条非法转移告警、状态原地不动、文件照样落盘" —— 比 re-pin 更坏的假结论。
    ③ **"没发生转移"必须真的不发事件**。旧写法每次压回都调 `Go(DIAGNOSE)`；`Go` 对同态是早返回，所以只有真的从 PLAN/VERIFY 压回才发 —— 但那种事件的语义是"引擎强制回诊断"，在时间线上和一个真实的转移长得一模一样，读的人无从分辨。判据要立在**事件语义**上，不是"有没有 emit 调用"。
    ④ **源码守卫要剥注释**。为了留住来龙去脉，`agent.go` 的注释里**引用**了被删掉的那行 `if a.flow.State != StateApprove && a.flow.State != StateExecute {`；守卫若直接 `strings.Contains` 全文，就会把"注释里的历史"当成"代码里又写回来了"。正确姿势是先剥整行注释再判（v0.56.124 的 `tier.go` 守卫踩过同一族坑：规则第一次生效往往先误伤作者自己的说明）。
308. **「三套词表」先问各自回答哪个问题；终态漏一个 = 那类会话永远不回收**（P2，2026-10-23）：

    v0.56.126 做架构审查 R4（数据边界）。审查原文说「同一列三套词表（11/6/5）」，读下来是**三个契约**而不是一处坏味道。四条可复用：

    ① **同名不同义要拿"取值范围"证伪**。`agent.TerminalStates` 只有 `HARVEST`；`connections.TerminalStates` 有 `DONE`/`TIMEOUT` 却没有 `SUCCESS`/`HARVEST`/`ESCALATE`；本机库那个 6 项表又两者都不像。三个集合的差集互相排斥 —— 这已经证明它们不是同一份知识的三份拷贝，合并会同时改坏状态机退出条件与远程帧判据。
    ② **真正的缺陷藏在"没人写"的那一格**。审查盯着"词表有三份"，实际出事的是 `ERROR`：agent 只写状态机那 11 态，worker 三条结局里只有 `CANCELLED`/`BLOCKED` 有专门的写库函数，`ERROR`（panic 兜底与准备阶段失败）**从来不落盘** ⇒ 会话停在 `DIAGNOSE`：界面说「诊断中」、gc 永不回收、残留 pid 不清。**"这个词表里有它"不等于"真有人写它"** —— 查缺口要顺着写点走一遍，别只比对常量表。
    ③ **对 `UPDATE` 型存储，静默丢弃比写错更坏**。想加"写入白名单"时先问后果：`SetState` 是 UPDATE，被丢掉的那个值会让会话**永远停在运行中**（gc 不回收、`bg_pids.json` 不清），而写进一个错值至少还能被看见。所以判据放读取侧（`sessionstate.Terminal`），写入侧只做"来源可信"（调用方从同一包取值）+ 测试钉。
    ④ **"不造行"要写成明确决定**。收尾写库用的是 UPDATE，行不存在就是空操作 —— 这不是"忘了插"，是刻意的：准备阶段就失败的会话连 `project_root` 都没有，硬造一行假记录会让「我的项目」里出现一条查不到源的条目；那种残留交给 `gc.PruneOrphanDirs` 的年龄闸门（v0.56.101）。写进注释，否则下一个人会顺手加个 `EnsureCreated` 把它"修好"。

309. **「预览」必须和执行共用同一份判据；它回答的是「现在做会怎样」，不是「哪里不一样」**（P2，2026-10-23）：

    v0.56.127 给会话回滚加只读预览（`GET …/rollback/preview`）。四条：

    ① **预览与执行各写一套判据 = 两套谎**。最容易的写法是「预览自己扫一遍 `snapshots.jsonl` 判断会恢复哪些文件」，那样只要执行侧的规则一改（比如以后加了「备份缺失就删新建文件」），预览就开始说一套、做一套。正解是把**动作判据**抽成一个函数（`rollbackActionFor`），预览只负责「列」、执行只负责「做」。判据有了唯一出处，才谈得上"预览可信"。
    ② **预览不该查闸门**。闸门（`DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS`）拦的是「别真去动系统」；而"只读地算一遍会发生什么"恰好是**最该在闸门关着时也能看**的东西 —— 关着时用户更需要知道"如果我开了闸会发生什么"。做法是照常回清单，只在载荷里带 `gate.open=false`，由界面禁掉「确认」按钮；拦截仍留在执行入口第一句。
    ③ **预览的语义是「现在做会怎样」（幂等），不是「差异」**。第一版验收我写了「回滚之后预览里应该没有待恢复的文件」，结果红 —— 备份文件还在，再执行一次确实会再恢复一遍（文件不变坏）。这不是缺陷，是语义没说清：想展示「已经和快照一致」就得逐文件比内容，那是另一件事，而且一比就与执行的判断分叉。**判据的措辞要能直接翻译成行为**：如果一句话既能读成「差异」又能读成「动作」，迟早会有人按另一种读法写测试。
    ④ **别为了预览去改公共接口**。给 `agent.SnapshotRollback`（`RollbackFiles() []string`）加个方法很自然，但它会波及金标、`acceptance/34` 与 7 个注入点的装配守卫 —— 而预览只需要一个**具体类型**的能力。让装配层（`internal/rollback`）持有具体 `*sandbox.SnapshotManager` 即可，接口保持最小。

310. **验收红账的三条来源：判据写错、判据指向已死的对象、验收自己破了章程**（P2，2026-10-23）：

    v0.56.128 清掉 `45` / `p220` / `p224` 三条长期红。三条都不在产品里，各是一种典型：

    ① **期望与金标相反 = 验收在说谎**。`p220` 要求 `verify_probe` 在"无观测目标"时回 `ok=true`，而金标 `verify/expected.json::vs_no_targets` 冻的是 `ok=false`（"没验过就别说验过了"）。**金标是今天的真相**，验收与它相反时要改验收，不能反过来把产品改坏 —— 判断依据就是：哪一方的行为有独立证据（这里金标 + 输出里那句「未检测任何服务可访问」）。
    ② **判据指向一个已经删掉的文件**。`p224` 打开 `kb/kb.db`，而 `kb/` 在 v0.56.75 被当死重量删了 —— 于是它三年如一日地红。修法不是把文件恢复回去（删它是对的），而是换成**用生产建表常量现造一份空库**：断言的实质（生产 schema 能否被生产只读原语打开并查询）一点没变，依赖却从"仓库里恰好躺着某个文件"变成"生产代码自己建的表"。
    ③ **验收自己破了章程**。`45` 头部写着"零出网、零真子进程、零 docker"，⑤.3 却直接调 `Deps.DockerPlan/Detect/Install`（绑生产 runner）⇒ 真跑 docker；机器上 Docker 没起时每次等满 30s，三次叠过 150s 被 kill。正解不是放宽超时（那会把"慢"变成"看不见"），而是给真实现**注入假 runner**：判据验的是分支与回执，不是这台机器装没装 docker。同族做法见 v0.56.127 的「预览与执行共用判据」。

    附带一条分档经验：**红项修好之后要回头看它该在哪一档**。`p220` / `p224` 修完就是纯 hermetic（零出网、零子进程、可重复），升档后提交闸门从 47 个程序变 49 个；`45` 修好了超时但**仍然**是 host —— 它验的是这台机器的安装链，"能跑"不等于"该进闸门"。

311. **「事后核验」先问它对不对得上这件事的语义：回滚之后服务连不上是**预期**，不是失败**（P2，2026-10-23）：

    v0.56.129 给回滚加「停完之后核验一次」。四条：

    ① **最直觉的实现是错的**：回滚把服务停掉，紧接着跑健康探测，必然得出「连不上」⇒ 一个恒假失败。**核验的判据必须与动作的语义一致**：回滚的语义是"退回去"，所以核验只能问「还有没有没退干净的东西」（compose 还在跑的容器、残留 pid 记录），不能问「服务健康吗」。写任何"事后检查"之前先写一句话："这件事做完之后，世界应该是什么样？" —— 判据必须能从这句话读出来。
    ② **「没跑」必须与「跑了且没问题」长得不一样**。结论里带 `Ran` 不是洁癖：`dockerfile`/`systemd`/`k8s` 这些形态**没有**可自动核验的服务面，闸门关着时也跑不了 compose；如果只回一个 `ok:false`，用户分不清"有问题"还是"没查"；只回 `ok:true` 则是撒谎。三档分开（跑过且干净 / 跑过但有残留 / 没跑 + 原因），界面才能给出对应的颜色和话。
    ③ **核验失败不许把成功改判成失败**。回滚已经做完了，此时核验报错只说明"结论拿不到"，不说明"回滚没发生"。把 error 上抛成 500 会让人重试一个已经执行过的破坏性动作 —— 降级成一行 `reason` 才是如实。
    ④ **为了一个只读结论去动冻结的注入面，通常不划算**。`agent.RollbackDeps` 是 7 点严进严出的装配（有计数守卫、金标、两个验收程序盯着），而它缺的只是 stdout。正确做法是**换一层实现**（在 `internal/rollback` 用 `verify.System(...).Run` 拿到完整 `RunResult`），而不是把冻结的接口撬开一格。

312. **「跳过」要说出缺什么；一次都没跑 = 没有结论**（P2，2026-10-23）：

    v0.56.130 把验收程序的「前置条件」从代码里搬到声明里。四条：

    ① **`SKIP` 不是结论，是"没结论"**。四个程序长期打印 `ACCEPT_RESULT=SKIP`，汇总里只剩一句「自报 SKIP 的：71, 72, 73, winlocal」—— 读者既不知道缺的是安装器还是平台，也就没法判断"下一次该准备什么"。**灰比红更容易被忽略**：红会有人管，灰只会一直灰着。所以灰也得说清楚它缺什么。
    ② **把判定从程序里搬到声明里，跑之前就能判**。声明是数据（`const acceptRequires = "platform:windows,artifact:..."`），求值只有一份（runner）。好处不只是省一次构建：结论的形状变得**稳定**（`SKIP(缺前置) <名> 缺产物 dist/gobuild/*setup*.exe` 是机器可读的一行），而程序内部的措辞可以继续人话。程序里那层 SKIP 保留当双保险。
    ③ **两种"跳过"必须分开计数**。runner 判的（缺前置）与程序自报的（自己发现跑不了）成因不同、修法不同；混在一起就又回到"一句话说不清"。
    ④ **`rc=0` + 空结果是假绿的经典形态**。`ACCEPT_ONLY` 选中的程序如果**全部**被前置挡住，本轮一次都没跑 —— 这与"全都通过了"在退出码上不能同形。给了独立退出码 95（与"一个都没匹配上"的 91 分开）。教训 221/249 那一族：**"跑了 0 个"与"全绿"必须长得不一样**。

313. **「被占用」是断言，不是观察 —— 报错要写你**看见**了什么，再列可能的原因**（P2，2026-10-23）：

    v0.56.131 修引擎的端口报错。四条：

    ① **`bind` 失败 ≠ 有人占着**。`net.Listen` 失败的原因至少两种：真的被人 listen 着，或者系统把这段端口**保留**了（Windows TCP 排除段，报 WSAEACCES「访问权限不允许」）。旧文案把观察（bind 失败）直接翻译成结论（「被占用」），于是用户去 `ss -tlnp` 找一个**根本不存在**的进程。报错的第一句应该是**观察**，原因要分开列。
    ② **把「排查动作」也写进报错**。只说「被占用」等于让用户自己猜；写清「`netsh interface ipv4 show excludedportrange protocol=tcp` 能看到；自己 bind 也会报「访问权限不允许」」才叫可执行。同理，给出路的报错要具体（`--port 19188`），不要只说「换个端口」。
    ③ **单一入口改了不算完，要顺着「用户会怎么试」走一遍**。全被占用那条 v0.56.122 就补了解释，但用户最常见的动作是「照提示自己指定 `--port`」，而**显式端口**那条模板仍是老话术 —— 用户的第二次尝试照样被误导。改文案时按「他会按哪句提示去试」追一遍，比按函数列一遍准。
    ④ **冻结的文案只能追加，不能改写**。`acceptance/33` 与 `assembly_test.go` 靠首句认「走的是真实分支」，金标还逐字钉着 `OccupantNoInfo`。所以：**首句逐字不动，解释另起一行**。同一个字符串既要给机器认、又要给人读时，机器认的那部分就该被冻结在最前面。

314. **「事后验一下」的期望常常是反的；代理指标要跨得过所有形态**（P2，2026-10-24）：

    ① **先想清楚"好"是什么样子**。回滚之后跑健康检查看着很自然，其实必然假失败 —— 回滚就是要它停。同一个词（"验证"）在"部署后"和"回滚后"里指的是相反的事，**别复用一个判据**。
    ② **代理指标的价值在于跨形态**。`compose ps` 数容器、`bg_pids.json` 数残留 —— 都只覆盖一档；三档之外只能回一句"没法核验"。**端口**是这些形态共有的东西，于是同一句判据能覆盖四档。挑代理指标时先问："它在每一种形态下都存在吗？"
    ③ **要在正确的时刻记录事实**。健康目标在准备阶段算过却从没落库，于是事后只能重新解析 —— 而那时文件已经被回滚，解析出来的是**另一个时刻**的项目。要么记下来，要么如实说"没记"。
    ④ **歧义就说歧义**。"端口有人应答"可能是自己没停干净，也可能是别的程序占了 —— 这句不许写成断言（和 #313「被占用是断言不是观察」同族）。

315. **一旦能「问出来」，就别再写「多半」；但没问过的事不许写成问过了**（P2，2026-10-24）：

    v0.56.133 给端口报错加了「再 bind 一次、只认错误码」的诊断。四条：

    ① **含糊的话术不是终点，是「当时只能到这儿」**。v0.56.122/131 写「多半是系统把这段端口保留起来了」是对的——因为 `PortFree` 把 `bind` 的错误丢了，只能按经验猜。一旦把证据接回来，**同一句话就该升级**：不许一边能问出来、一边继续写「多半」（那会让确定的结论看起来像猜测，用户还得自己去试）。
    ② **压缩成一个 `bool` 的代价，往往要过几轮才还清**。`PortFree` 只回「能不能绑」，把 `WSAEADDRINUSE`（该停进程）与 `WSAEACCES`（该换端口）抹成同一个 `false`。两种修法完全相反，用户却被同一句话支使去查 `ss`。**接口丢掉的区分度，最后总要在文案或 UI 里补回来，而且补不回来**——只能在失败路径上再问一次。
    ③ **诊断与判据必须分开**。`PortFree` 决定「能不能用」，`PortDenied` 只决定「用哪档措辞」；诊断不参与选端口、闸门关着恒 `false`。一旦诊断开始影响决策，就会在闸门关着的测试环境里造出「没试过但声称知道」的假结论。
    ④ **同一份用例，不许随机器变**。`acceptance/33` 闸门开着那段原本会真 bind 8988 —— 在「8988 恰好在排除段」的机器上结论不同。**这类用例必须把诊断也换成假件**，否则它测的是这台机器的网络配置，不是代码。

> **316. **「端口通不通」答不完「为什么」；凭证要落在事情发生的那一刻**（P2，2026-10-24）

    v0.56.132 的端口探测只能给出「端口还答不答应」，端口有人应答时它必须同时说两种可能：
    「可能是这套服务没停干净」和「也可能是别的程序占了这个端口」。听起来很诚实，实际上把判断推回给了用户 ——
    这两种情况的处置方向相反：前者要再停一次服务，后者要换端口或去找那个人。

    ① **歧义不是终点，是"还没问到"**。同一句话（「可能是 A 也可能是 B」）在只有一条证据时是诚实，
    在有第二条证据时就是偷懒：再发一次 HTTP 就能分开 —— 有状态码是这套服务在跑，没有状态码是进程还在但不服务。
    拿到新证据就要升级判据，别把上一版的措辞当契约供着（同族 #313、#315）。

    ② **凭证要在事情发生的那一刻落下来**。`profile.HealthTargets` 只在准备阶段存在过、从未持久化，
    于是"部署时暴露了哪些端口/路径"这件事，回滚之后已经无迹可寻。补救办法不是"回滚后再读一遍项目文件"，
    那等于拿恢复后的现场冒充部署时的现场；只能在开始时写进会话行。**两个时刻的事实不许互相顶替**。

    ③ **只读重算要单独开口**。把结论只塞在破坏性动作的响应里，用户想再看一眼就只能再做一次破坏性动作。
    任何"事后要再看一眼"的结论，都该有一个只读、幂等、可反复调用的入口（同族 #309 的预览）。

    ④ **探本机的 HTTP 必须绕开代理变量**。默认客户端会读 `http_proxy`，本机常常指向一个没起的 Clash，
    于是"本机端口探不通"会被"代理连不上"顶替 —— 结论假得毫无痕迹。显式 `Proxy: nil` + 不跟重定向。

317. **「同一个现象」不等于「同一个原因」：先记下事发那一刻的现场，再谈归因**（P2，2026-10-24）

    回滚后探测到「端口没有应答」，这话同时包含两件事：**被回滚停掉了**（正常，收工）与**它本来就没起来**
    （部署失败，得去看日志）。两种处置方向完全相反，而现象一模一样。v0.56.132–134 的措辞只能把两种可能
    并列说出来，把判断推给用户。

    ① **归因需要「第二个时刻」的现场**。只测「现在」永远分不开这两者；必须在**部署结束那一刻**记一条基线
    （`health_baseline`：端口 → 通/不通），回滚时对照。这也是为什么基线记在**收尾**而不是开始：开始时
    服务还没起来，那时记的「不通」会让每一次正常部署都被读成「部署失败」。

    ② **两种时刻的事实不许互相顶替**。老会话没有基线，就不能拿回滚后的现场去倒推部署时 —— 措辞退回含糊版，
    并在文档里写明「那时没记」。硬编一个「多半是被回滚停掉」看起来更友好，实际是把证据换成猜测。

    ③ **基线只记它回答得了的那一件事**。「那时有没有人在听」是 TCP 一次连接；「服务好不好用」是 HTTP 语义。
    前者可以随手记（400ms、只连回环、最多 12 个），后者要健康目标、要闸门、要区分「该停」与「起不来」——
    别让便宜的探测量去冒充贵的结论（同族 #313 的「观察不是结论」）。

    ④ **记账不是闸门**。写基线失败一律吞掉：它只影响措辞的精度，不影响回滚是否成功。把附加信息
    做成硬失败，会让一次正常回滚因为「账没记上」而报错（同族 `persistTerminalState`，v0.56.126）。

    ⑤ **测试要钉两种时刻的组合**。只测「有基线」会漏掉「没基线」那条路：四个组合（通→通 / 通→静 /
    静→静 / 静→通）里，`静→通` 最容易被写成「没停干净」，其实它更可能是**别人占了这个端口**。

318. **「用户说保存不上」先去看那个页面还能不能跟后端说话 —— 令牌是会过期的，而页面记不住这件事**（P1，2026-10-24）：用户原话「设置页保存配置全都保存不上」。四轮假设（后端拒收浏览器形状 / 写了但读的是启动缓存 / 编辑器收集坏 / 提示写进脱层节点）全被实测推翻；真相是**页面整页 401**，一个控件都没渲染，点保存自然是「没有改动」。

    ① **先复现"用户看到的画面"，别急着读代码**。把真机页面用 CDP 连上去，头两条命令就能看到：`document.getElementById("setBody").textContent` 是「读取失败：缺少或错误的 X-DeployFix-Token」、`loadSettings()` 后 `.set-row` 计数 0。**"全都保存不上"这种全域失败，多半在比业务逻辑更前面**（鉴权 / 连不上 / 缓存），逐条试字段只会试到天亮。

    ② **两条各自合理的设计叠加成死路，要先找出"谁破坏了哪条前提"**。引擎每次 start 重发令牌是安全设计；把令牌写进 URL 是简单设计。两者本身都没错，合起来就有：「页面活多久，令牌就得活多久」。死路一旦成立，症状会晚到（用户点保存那一刻才爆），所以必须**在导致重启的那一步**（这里是托盘「打开界面」）补出口，而不是指望用户会想到重启客户端。

    ③ **"读不到就别乱动"要写成代码，不是写成注释**。现读令牌可能失败（没起过引擎 / 权限 / 目录不对）；失败时只把窗口叫回来、保持老行为 —— 绝不能因为读不到令牌就把用户正在编辑的页面导航掉。判据里要有一条「读不到 ⇒ 只 Show」。

    ④ **错误要翻译成人话，而且"不是业务错误"要单独认**。`TypeError: Failed to fetch` 和 `HTTP 401` 都不是业务错误：前者说引擎没在跑，后者说页面令牌过期。原样抛给用户等于让他自己查；翻译成「连不上引擎（连接被拒绝）」+「从托盘选『打开界面』会带新令牌重新载入」，用户才知道下一步做什么。

    ⑤ **改代码撞到分层守卫是好事，说明位置错了**。第一版把 `os.ReadFile` 放在 `internal/cli`，被 `TestLayerOwnsNoPrimitive` 当场判红（cli 不许持机器原语）—— 正解不是给它开例外，而是把那次读盘移到 `internal/engine`（`TokenOnDisk`），cli 只调。**守卫拦下来的每次，先问"我是不是把活儿干在了错的层"**。

319. **进程退出了不等于「输出写完了」；「慢」也不是唯一解释**（P1，2026-10-25）：

    ① **收尾必须和「谁来关管道」对齐**。`proc.RunStreaming` 原来在 `cmd.Wait()` 回来后走无界 `<-pumped`。子进程退出只说明它自己不写了；`cmd /c start "" "…Docker Desktop.exe"` 拉起的 GUI 继承了写端 ⇒ EOF 永不到来，`exec_command` 实测卡 30 分钟，而 `command_timeout_s=1500` 一点用没有（卡的已经不是 `Wait()`）。修法：**有超时的调用**收尾也按 `drainGrace` 有界等读线程；超界要**说出来**（`StreamResult.DrainCut` = 「尾巴可能缺」，但退出码与已收输出都是真的，**不是失败**）。无超时保持老语义 —— 金标冻着「输出一个字节不少」。

    ② **哨兵用 `errors.Is`，不要用字面量匹配**。`isProcTimeout` 只认 `deadline exceeded` / `timed out`，而 `proc` 的超时是 `fmt.Errorf("%w（%s）", ErrTimeout, …)` —— 文本里根本没有那两个词。于是真跑了 10 分钟的 `docker compose build` 被报成「命令无法启动（10m0s）」，用户以为命令没执行。字面量匹配只配当最老版本的兜底。

    ③ **「慢」和「要登录」是两种病，处方相反**（换网络 vs `docker login`）。默认加速源回 `{"errors":[{"code":"UNAUTHORIZED",…}]}`，产品却说「拉取超时（300s）」。判据只能取注册表自己的原话（401 / UNAUTHORIZED / authentication required / denied）；**没有证据时保持沉默** —— 换成另一种猜测只是把误判挪个位置。

    ④ **生成给 shell 的脚本要考虑目标控制台代码页**。agent 自写的 `.deployfix\run.cmd` 带中文注释，cmd 在 cp936 下把注释也按字节解码 ⇒ 脚本直接跑坏。产品不代写内容，但要在「模型写了 `.cmd`」的那一刻把代价说出来。

    ⑤ **验这件事必须真子进程、真管道、真时间**：`echo before; sleep 6 & echo after` 就是最小复现 —— 缺陷恰好发生在「父进程已经退了」之后，打桩测不到。
320. **「看上方」这句话，只有在真的印了东西时才成立**（P2，2026-10-25）：

    ① **移植一句话，要先移植它成立的前提**。参考实现的 `stream=True` 是**继承终端 stdio**（docker pull 的进度真的印在屏幕上），Go 侧统一走 `proc.RunText`（不继承）⇒ 同一句「见上方输出」在两边含义相反：一边是诚实指路，一边是让人去看空白。移植消息时把「它依赖哪个前提」写下来。

    ② **真因往往已经被捕获，只是被丢掉了**。`docker pull` 的失败原因就在 `result.Stderr` 末尾（`Error response from daemon: …`），`Run` 却整段丢弃、只回一个固定字符串。先看手上有没有数据，再谈「取不到」。

    ③ **兜底要挑「更不误导」的那一档**。stdout 首行是 `Using default tag: latest`，拿它当失败理由比原文案更糟 —— 宁可退回原文案，也不要用一条**看起来像原因**的噪音。

    ④ **金标冻的是「判定序列」，不只是字符串**。给 `PullImage` 加 `docker image inspect` 会让 pull 用例的 `calls` 多一条，而 selfcheck 金标由**已退役的 Python 参考实现**重算 ⇒ 那是跨版本契约变更，不是「顺手加个优化」。

321. **「拉不动」不等于「没有」：先分清是连不上还是没这个标签**（P2，2026-10-25）

    2026-10-25 复测 compose 线时，三个镜像源全失败、部署停在自检的「镜像就绪」；而镜像其实**早就在本地**
    （加速源名字下那份，381MB），只差一次 `docker tag`。参考实现把「拉不动」一律当「本地没有」，
    是因为它没遇到「加速源飘了 + 本地有缓存」这种组合 —— 不是它错，是它的假设在这里不成立。

    - ① **判据要挑「只有这种病才会出现的证据」**：回退分支只在失败原因含传输层标记
      （`context deadline exceeded` / `dial tcp` / `no such host` / `x509:` / `connectex` …）时才进；
      而 `failed to resolve reference` 这种**两边都会出现**的措辞必须排除 —— 它在 `manifest unknown` 时也有，
      认了就会拿旧镜像顶替一个「源是通的、只是没这个标签」的正常失败。
    - ② **金标冻的是 `calls` 序列，不只是字符串**：往 `PullImage` 里加一条 `docker image inspect`，
      所有 pull 用例的 `calls` 都会多一条 ⇒ 漂移。解法不是改金标，而是让新分支挂在**金标里不存在的证据**上
      （金标里 pull 失败的原因只有占位串「见上方输出」，不含任何标记 ⇒ 分支根本不进，零漂移）。
      同族先例：v0.56.137 的 401 措辞、v0.56.138 的 stderr 末行。
    - ③ **回退只能放在「所有源都试过之后」**：前面还有能用的源时用旧镜像 = 用陈的顶替新的，
      而且会让「换个源就好了」这条路永远走不到。顺序本身就是判据的一部分。
    - ④ **回退必须承认自己可能过时**：返回文案写「（可能不是最新）」，不假装等价于刚拉的。
    - ⑤ **真机证据要能自己构造，别等天灾**：镜像源挂不挂不由我们决定，于是用「临时 HOME + 不存在的域名
      `docker.invalid.local` + 本地预置镜像」造出确定性的对照 —— 结果可复现，且不依赖网络运气。
    - ⑥ 顺手清干净：验证用的临时 tag（`nginx:1.99-demo` 等）用完立刻 `docker rmi`，别留在本机镜像库里冒充资产。
322. **要问「当时怎样」，就得在「动手之前」问**（P2，2026-10-25）

    回滚这条线花了四版把「事后」问清楚：该停的停没停（v0.56.129）、停下来的是不是这套服务（v0.56.134）、是不是回滚造成的（v0.56.135 基线）。但用户真正要的下一句是「我回滚掉的这套东西，当时到底能不能用」—— 这个问题**事后问不出来**：回滚已经把服务停了，再探只能得到「连不上」这个必然结论，看起来像证据，其实是自己刚造的因。

    ① **因果顺序决定证据能否存在**。破坏性动作一旦执行，「动作前的状态」就永久丢失，只能靠当时记下的东西。所以判据不是「探得准不准」，而是「探的时机在不在」。凡是「这个动作到底有没有用/值不值」的结论，都必须挂在动作之前的那次观测上。

    ② **两个时刻的观测必须是同一把尺子**。`before` 与 `after` 都用会话行里的 `health_targets`、都走 `httpProbe`（绕代理、不跟跳转）、都是 400ms、都只连回环 —— 尺子不同，两张相就没法对照，读者只能看见两个各自成立的句子，看不出它们矛盾。

    ③ **「有人在听」和「服务在跑」必须分开计数**（D84 的老纪律，这里第二次用到）。所以 `ServingProbe` 同时给 `serving` 与 `listening`：只连得上、没记 HTTP 路径时，一个请求都不许发（发了就是把「有人占着端口」写成「服务在跑」），文案也只能说「确认不了」。把两件事压成一个 bool，等于把两种下一步压成一种。

    ④ **补充信息不许改写主结论**。`before` 是附加格：它探失败只降级成一行 `reason`，`ok` 与回滚结论一个字不动。否则「照相失败」会被读成「回滚失败」，用户会对一个已经做完的破坏性动作再点一次。同理，`SessionRollbackCheck`（重新核验）**不加** `Serving` —— 那时 `before` 已经是历史，硬塞只会造出一个假的「现在」。

    ⑤ **判据要能被「同一端口、两个时刻」证明**。`acceptance/74` 的 ①.5s 拿一个安静端口同时断言：`before` 说「当时就不通」、`after` 说「停干净了」。同一端口出现两个相反的结论，才排除了「两次探的其实是同一件事」这种假绿。只断言字段存在，证明不了时序。

重复条目审计（2026-09-29 排版整理，v0.56.75）**：全文 293 条（编号 1–294，缺 203）逐条比对过**开头 60 字**
> 与**整段文本**，**没有**同一编号出现两次、也没有整段重复的条目 —— 所以**没有**条目被搬进
> `archive/go-lessons-duplicates.md`（该文件未创建）。编号、正文、结论一个字节都没动。
