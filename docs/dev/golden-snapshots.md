# 冻结契约快照（golden snapshot）—— 现在怎么守行为

> **公开 DEMO 快照说明（2026-12-22）**：本文件记录完整产品开发树的历史设计与开发纪律。
> 公开 DEMO 仓库已移除 `src/testdata/golden/`、`python-reference/` 和历史 `tests/`，
> 因而本文中的重建、提取与旧测试命令仅适用于完整开发树，不能作为本 DEMO 的验证入口。
> 本 DEMO 的判据见 [criteria.md](../jiuwen-demo/criteria.md)。

> 状态：**内容核对到 v0.56.109**（首次落地 v0.56.85；`§5.2 已登记的域级漂移` 与
> `§5.2.1 http 撤出登记表` 分别是 2026-10-12 / 2026-10-13 新增的；v0.56.104 加进第 6 条 `sandbox`；
> v0.56.105 只重算 `webstatic` 的指纹；v0.56.107 加进第 7~11 条 `known_issues` / `templates` /
> `http` / `detect` / `agent`；v0.56.108 加进第 12 条 `llm`；v0.56.109 扩了 `agent` 那一格的内容
> （状态机补入口 + `state_changed.from` 订正），条数仍是 12 条，§10 有记录）｜文档地图：[README.md](../README.md)
> **一句话：行为靠什么守住 —— `src/testdata/golden/<域>/{cases,expected}.json` 是冻结基线，`snapshot.json` 是指纹。**
>
> **维护（改动时看这段）**：
> - ⚠ **冻结基线不许手改**：有意变更契约 ⇒ 先改 Go 行为 → 重建该域金标 → 重算指纹 → **看 diff 并写进提交**（§5.1 纪律）；
> - ⚠ **刷新入口只有一个**：`python3 src/scripts/make_snapshots.py`（`--check` 只校验）。本仓库是独立派生仓库，没有工作区的 `_scratch/`；上级工作区 `D:\.new_project` 里的那份 `_scratch/round_src/make_snapshots.py` 是同源副本（§5 有对照）；
> - 判据：**75 个域**、`--check` 应回 `SNAPSHOT_VERDICT=OK（75 域）`；守卫 `src/internal/golden/snapshot_test.go::TestGoldenSnapshots`；
> - ⚠ **新功能不新增金标域**（新行为没有"当年"，冻它没意义）—— 直接写 Go 断言它的**语义性质**（§7）；
> - 什么还需要 Python 参考实现、怎么拿回来见 §6；架构与选型见 [go-architecture.md](go-architecture.md)。

> **可交互配图（架构图工作台）**：[图：冻结契约快照如何守住行为（工作流图）](../.archify/workflow-frozen-contract-check-20261014-153000/frozen-contract-check.html)
> —— 把"改行为 → 刷新快照 → 75 域指纹 → 守卫判定"这条链画成 standalone HTML，含两条红灯分支与退役的 Python 对账通道。

---

## 1. 一句话

**Go 是唯一实现。** `src/testdata/golden/<域>/{cases,expected}.json` 是**冻结的契约基线**（唯一准据），
每个域另有一份 `snapshot.json` 钉住"这些字节没被悄悄改"；守卫是 Go 侧的
`TestGoldenSnapshots`；要**有意**改契约就跑一次 `make_snapshots.py`，把 diff 写进提交。

**平时开发完全不碰 Python。** 参考实现只在你「要重建某个域的金标」或「要追查当年语义」时才按需解包。

---

## 2. 为什么退役了跨语言对账

2026-09-18 起 Go 重写走的是 **strangler（绞杀者）** 模式：Python 是"参考实现"，
每迁一块就用它生成一份金标（`testdata/golden/**`），再让 Go 逐字节对齐，并由一条闸门
（**当时**是 `tests/test_go_golden.py` + 每个域的 `regen.py --check`，两者均已删除）在**每次提交**上
证明"Go 仍然等于 Python"。

**当时这是对的** —— 两个实现同时在跑，必须证明等价。

**现在不成立了**：Python 冻结归档、Go 是唯一实现 ⇒ 再要求"Go 的实现必须用 Python 写一遍来对账"，
等于**同一个行为写两遍**。用户 2026-10-07 把这件事点名成最讨厌的一点，原话：

> **每加一个功能都要用 Python 再写一遍 `regen.py`，既浪费了时间又浪费金钱，这是我最讨厌的一点。**

`regen.py` 累计 **41,915 行**（2026-10-08 实测：76 个文件合计（2026-12-16 删 `setupgui` 域后为 75）；
上一版写的 32,357 是**旧的迁移期口径** —— 见 §9 第 2 条），而它回答的问题只是"`expected.json` 是不是还等于 Python 的输出" ——
在 Python 已经不再演进之后，这个问题**没有信息量**。

于是跨语言对账退役，换成下面这一套。**行为保护没有减少**，减少的只是"同一件事写两遍"：

| | 迁移期（已退役） | 现在 |
|---|---|---|
| 判据层数 | 3：`regen --check` + Go 重放 + 真机验收 | 2：Go 重放 + 真机验收 |
| 冻结数据的指纹 | 无（每次由 Python 现算） | **1 层**：`snapshot.json`（Go 侧 `TestGoldenSnapshots`） |
| 改 Go 实现时 | `expected.json` 被闸门自动重算 ⇒ 行为变更可能被一条命令**悄悄抹平** | 数据不会被自动重算 ⇒ **改行为必须显式刷指纹并把 diff 写进提交** |
| 加新功能 | Go 写一遍 + Python 写一遍 `regen.py` | **只写 Go**（见 §7） |

最后一格正是要的效果：旧机制下"实现和基线一起变"是常态，新机制把"契约变了"变成一条**必须署名的动作**。

---

## 3. `snapshot.json` 是什么

每个金标域目录下多了一份 `snapshot.json` = **该域里每个"进指纹"文件的 sha256**，格式是：

```json
{
 "_note": "冻结契约快照的指纹清单（唯一准据 = 本目录下的 cases.json / expected.json）。改数据必须跑 _scratch/round_src/make_snapshots.py 显式重算并把 diff 写进提交；Go 侧 TestGoldenSnapshots 会红。*.py（退役的 regen.py）不进指纹。",
 "files": {
  "cases.json": "243c08e0eef8127a5bf69b2d01a3c10acefb07cce440a216dc3a233500588553",
  "expected.json": "35ed33b665f62b073c174605ed9b7fed302a96e9e5278b51d81011d19d317e3d"
 }
}
```

**进指纹的**：域目录下**除 `snapshot.json` 自身与 `*.py` / `*.pyc` 之外**的一切
（`cases.json` / `expected.json` / `allowed_differences.json` / 语料 / 资源副本…），
路径是**域内相对路径**、正斜杠。`__pycache__/` 整个目录跳过。

**不进指纹的**：`regen.py` 与其它 `.py`。原因：它们已**退役**（只留档，见 §6），
改它们不影响任何契约 —— 把它们算进去只会让"翻一份历史脚本"变成一次红灯。

**实测口径**（2026-10-07，`src/testdata/golden/`）：**75 个域**，每个域都有
`snapshot.json` / `cases.json` / `expected.json`（另各有 1 份退役的 `regen.py`）；
`allowed_differences.json` 14 份（只有登记了"有意差异"的域才有）。
**域数一律以 `ls src/testdata/golden | wc -l` 实测为准，别手抄**（历史上多次算错）。

---

## 4. 守卫：`TestGoldenSnapshots`

> **公开 DEMO**：本节及后续章节描述完整产品开发树；公开快照不包含
> `tests/`、`src/acceptance/` 或 `src/testdata/golden/`。DEMO 验证请从
> `integrations/jiuwen` 开始。

公开 DEMO 快照不包含 `src/testdata/golden/`，旧快照守卫不会出现在 DEMO 的
`integrations/jiuwen` 测试模块中。DEMO 验证以 N1-N6 判据为准，缺失的金标不能
写成通过。

它逐域做四件事：

1. 读 `snapshot.json`；**缺文件或 `files` 为空 ⇒ 红**（`files` 空等于"它什么都没冻住"）；
2. 现算该域目录下所有"进指纹"文件的 sha256；
3. 与清单逐条比，分三类列出来 —— **新增 / 删除 / 改动**；
4. 任一类非空 ⇒ 红，并把该跑的命令和该看的 diff 打进失败信息。

失败信息长这样（节选）：

```
cli 的冻结快照与指纹不一致（新增 [] / 删除 [] / 改动 [expected.json]）
  这是**契约数据被改动**：要么回退数据，要么**有意变更**时重算指纹并把 diff 写进提交：
      python3 src/scripts/make_snapshots.py
      git diff -- testdata/golden/cli/
```

> ⚠ 失败信息里的路径是**模块根**（`src/`）视角 —— 这就是"Go 命令一律在 `src/` 里跑"的由来。

**这个守卫守的是"数据没被偷偷改"，不是"Go 的实现对不对"。** 后者由各域自己的 Go 重放测试
（`internal/<包>/golden_test.go` 读 `expected.json` 逐字节比）负责 —— 那批测试**照旧全量跑**，
一个都没退役。

---

## 5. 刷新入口（唯一）

```bash
# 生成 / 更新所有域的 snapshot.json（**唯一的刷新入口**）
# 本仓库是独立派生仓库、没有工作区的 _scratch/ ⇒ 用它同源的仓库内副本：
python3 src/scripts/make_snapshots.py

# 只校验，不写盘（CI / 闸门用）
python3 src/scripts/make_snapshots.py --check
#   → SNAPSHOT_VERDICT=OK（75 个域）
#   → SNAPSHOT_VERDICT=DRIFT（N 个域）+ 逐域列出「新增 / 删除 / 改动」
```

- 脚本本体有两份**同源**副本：工作区的 `_scratch/round_src/make_snapshots.py`（**仓库外**、不进 git，
  上级工作区 `D:\.new_project` 用那份）与仓库内的 `src/scripts/make_snapshots.py`（**本仓库用这份**，
  随仓库走、路径从脚本位置推到 `src/testdata/golden`）；两者对 `_note` 正文与指纹口径逐字一致；
- 它**不需要 Python 参考实现** —— 只算 sha256。这正是"退役写两遍"的直接体现：
  旧入口是每个域的 `regen.py`（要 import Python 实现），新入口是一条与实现无关的指纹计算；
- 非 `--check` 模式下只重写**内容真的变了**的 `snapshot.json`，并打印
  `domains=76 written_or_updated=<N>`。

### 5.1 纪律：有意变更契约 ⇒ 重算 + diff 进提交

改契约数据是**允许**的（那本来就是"行为有意变更"的一部分），但不许无声无息：

```bash
# ① 先改行为（Go 侧）
# ② 让基线跟上：重建该域的金标（需要 Python 参考实现，见 §6），或直接修正数据
# ③ 重算指纹
python3 src/scripts/make_snapshots.py
# ④ **看 diff**：git diff -- src/testdata/golden/<域>/
# ⑤ 提交信息里写清：哪一域、为什么变、变更前后的关键差异
```

**不许**为了让测试变绿而重算指纹却不说清为什么（`snapshot_test.go` 的头注把这条写成了硬纪律）。
"红"在正确用法里是**提醒你"这里发生了一次契约变更"**，不是障碍。

### 5.2 已登记的域级漂移（**历史记录** —— 2026-10-26 起这套对账不进闸门）

> **2026-10-26（`DECISIONS` D98）**：闸门里的 `regen --check` 循环**已退役**（默认不跑；
> `VERIFY_REGEN_CHECK=1` 可恢复）。要追查「某个域和参考实现差在哪」：
> `bash _scratch/regen_drift_report.sh [域…]`。判据从来不是它、现在也不是它 —— 是上面那条
> **sha256 指纹**。下面这张表**留着当线索**：它记录了每一次「Go 侧有意走到参考实现前面」的
> 理由，仍有阅读价值；但**不再要求**新变更往 `REGEN_DRIFT_REGISTERED` 里补登记。

这套对账**曾经**在闸门的输出里常年有 **15 条**红行（2026-10-26 v0.56.145 由 13 条增至 15 条，新增 `toolchain` 与 `services`）（2026-10-15 v0.56.99 起由 2 条增至 5 条；2026-10-17 v0.56.104 增至 6 条；2026-10-18 v0.56.107 由 6 条增至 11 条 —— 新增 `known_issues` / `templates` / `http` / `detect` / `agent` 五条；2026-10-19 v0.56.108 由 11 条增至 12 条 —— 新增 `llm`；2026-10-22 v0.56.113 由 12 条增至 13 条 —— 新增 `wininstall`，**v0.56.112 的有意变更但当时漏登记**）。**这 15 条逐条有据、且都不可修** —— 记在这里，免得下一轮再花时间重查：

| 域 | 差异实际内容 | 定性 |
|---|---|---|
| `packaging` | 仅 3 处 `hint` 文本：金标写 `bash _scratch/round_batch16/blockD/build_engine_release.sh`，参考实现输出旧的 `python -m deployfix.packaging build --zip` | **有意契约变更**（`e998bb9`） |
| `linux_package` | ① 缺 3 条 `{"chmod": [..., 493]}`（`493 = 0o755`）② `APPIMAGE_RUNTIME_BASE` 是 `…/download/20251108/runtime-{arch}` 而参考是 `…/continuous/…`，两个 sha256 也不同 | **有意契约变更**（`bc35052`，v0.56.87） |
| `verify` | 2 处 `VerifyScript` 的 `ok`：`true` → `false`（`vs_no_targets` / `vs_no_targets_field`，文案逐字不变） | **有意契约变更**（v0.56.99）——"一个健康目标都没有"不许空转成功 |
| `tools` | ① `read_escape` 的 `output` 由 `路径越界或不存在: ../x.txt` 拆成 `路径越界: ../x.txt（只读工具只碰项目目录与本会话目录）`；② `read_not_a_file` 的 `calls` 多一条 `{"exists": "/proj/sub"}`；③ 假件里 `vp_unknown_falls_back_to_script` 的 `verify_script.ok` `true` → `false`（v0.56.99）；④ 同一条用例的 `result.row.output` 尾部**追加**「下一步（三条路…）」那段（v0.56.103，P2-⑦ 判据②：`unknown` + 空健康目标不许只回 false，要给出路）；⑤ **v0.56.110**：**11 条**用例的 `result.approval_used` 由 `false` 变 `true` —— `ToolResult.ApprovalUsed` 从「声明了全仓库零写零读」改成本轮真值（`exec_command` / `fs_patch` / `verify_probe` 三处真的消耗了一次人工审批时置 true），`allowed_differences` 里那两条仍按原样跳过 | **有意契约变更**（v0.56.99 / v0.56.103）——错因拆开 + 会话自有日志可读 + `verify_probe` 同步收紧 + 「无路可走要给出路」 |
| `ask` | 6 处 `register.last_result`：`"ok"` → `""`（`last_message` 仍 `已确认部署`） | **有意契约变更**（v0.56.99）——"刚确认、还没部署"不再预写成功结论 |
| `sandbox` | 5 处 `DecideApproval` 的 T2 结果：`t2_auto_allows`（tier2=auto）由 `action:"user"` 变 `"auto"`，`t2_confirm_once_approved_allows`（tier2=confirm-once + 已批 t2）变 `"auto"`，另新增 `t2_confirm_once_first_asks` / `t2_confirm_always_asks` / `t2_default_without_cfg_asks` 三条；旧 id `t2_always_user_even_with_auto` / `approved_types_do_not_affect_t2` 随之改名 | **有意契约变更**（v0.56.104）——设置页的 `approval.tier2` 以前是**假下拉框**（存得进、行为不变）；T3 仍永不自动放行 |
| `known_issues` | `catalog` / `issues` 由 12 条变 13 条，新增 `db_charset_double_encoded`；`data_sha256` `8c66d84f…` → `233cb805…`、`data_bytes` 23440 → 26736。`match` / `render` / `checklist` **一字未变**（新信号不撞既有 30 条用例；它排在声明序最后，`Render` 末尾那 6 条抽样不受影响） | **有意内容追加**（v0.56.107）——容器没有 `LANG` ⇒ 官方镜像 initdb 用 latin1 客户端导入 UTF-8 种子 SQL ⇒ 全库中文双重编码（真机 RuoYi-Vue3 案例） |
| `templates` | `mysql.toml` 的 `environment:` 多一行 `LANG: C.UTF-8` ⇒ 3 处 compose 文本、`constants.resources_sha256["mysql.toml"]`、2 处 `digests.docker-compose.yml` 全变（新 sha256 `c296af7d…`） | **有意契约变更**（v0.56.107）——同 `known_issues` 那条的治本侧：给容器 locale，别让 mysql 客户端退回 latin1 |
| `http` | 1 处：金标里嵌的那份 compose 文本（同一份 `mysql.toml` 渲染结果）跟着变 | **同一条契约变更的下游**（v0.56.107）。⚠ 与 §5.2.1 撤掉的那条"生成器坐在仓库里"**无关**：那条早已修好，本轮没有重新打开 |
| `detect` | `calls` 里多 4 条 `{"is_dir": …}`（`/dest/x`、`/proj/web.config`、`/proj/serverless.yml`、`/proj/README.md`） | **有意行为变更**（v0.56.106，**当时漏登记**）——`DetectDeployMethodDeep` 在浅版回 `unknown` 时往下一层找项目根（真机 `D:\LabSystem\RuoYi-Vue3` 那种"根下移"形态） |
| `agent` | ① `run_compress_abandoned` 的**语义**变了：压缩由"放弃"变"成功" ⇒ `iterations` 2→3、压缩提示与摘要段变化、工具结果前移到 user 提醒之前；② 另有 13 处 `1`↔`1.0` / `0`↔`0.0`；③ **v0.56.109 起**：每条 `run` 用例的 `calls` 多两组 `store_set_state` + `emit(state_changed)`（`INTAKE→FINGERPRINT` 紧跟 `emit_ctx(session_created)`、`FINGERPRINT→DIAGNOSE` 紧跟 `compose_hint`），且全部 `state_changed.from` 由"恒等于 state"改成**真的来源态**；④ **v0.56.110**：`constants.result.control_tool_schemas` 与每条 `chat` 的 schemas 里 `mark_done` 多出四个可选参数 `url` / `port` / `path` / `service`（**153 处**），且 **30 条** `run`/`guard` 用例的 `report.iterations` 按「工具调用轮次」口径更正（多为 -1，`guard_tiers_one_turn` 2→7 = 一轮 7 个工具调用） | **有意契约变更**：①② 是 v0.56.106（**当时漏登记**，v0.56.107 补上）——修好 `assistant(tool_calls) → user → tool` 的配对顺序后，那轮压缩不再触发协议自检失败。⚠ 那 13 处浮点差**不是语义差**：Go `json.Marshal(float64(1))` 出 `1`，Python `json.dumps(1.0)` 出 `1.0`，而金标冻结的是 **Go 侧**形态。③ 是 **v0.56.109**（架构审查 §2.2/§2.4）——11 态里 `INTAKE` / `FINGERPRINT` 在全仓库**一次 `.Go` 都没有**（时间线永远从 DIAGNOSE 起），`state_changed.from` 在赋值**之后**读 `f.State` ⇒ 恒等于 `state`（参考实现的怪形状，迁移时按"bug 兼容"照抄）。参考实现照旧是那个形状 ⇒ 用它 regen 会把这两处一起倒退 |
| `wininstall` | 5 处 `client_install` 调用的**第三个参数**（force 位）`true` → `false`，其余逐字节不变 | **有意契约变更**（v0.56.112，**当时漏登记**，v0.56.113 补上）——`win.PerformInstall` 传的 `Force: true` 等于替用户在向导里手选的目录删文件；`Force: false` 之后"本安装器的根"（`install.json` / `ClientMarkers`）照样覆盖，别人的非空目录由父层响亮拒绝（`… 已存在且不是本安装器的目录：为避免误删，请换 --root，或加 --force`）。参考实现是 `True` ⇒ 照它 regen 会把"替用户删别人目录"装回去 |
| `toolchain` | 新增 `[cargo]` / `[dotnet]` / `[php]` 三条工具链（`load_specs` 的 `keys` 与 `specs` 各多三段、`toolchain_env` 的 PATH 多三段、`list_installed` 多三行、`project_rust_hint_maps_to_cargo_missing` 由 `[]` 变一条 `kind=none` 的计划）；另 `Resolve` 对"没有可下载归档"的工具链不再给 `install`（改 `container` + 一条 notes） | **有意能力扩表**（v0.56.145，CURRENT.md P5）——参考实现只有 6 条工具链，且那条"将自动安装"的假承诺还在 |
| `services` | `resources_sha256["toolchains.toml"]`：`e9f3a5a9…` → `c97469a7…` | **同一条扩表的下游**（v0.56.145）——文件里多了三条工具链 |
| `llm` | 两份系统提示词文本 + 三处 sha256：`system_v1.txt` 铁律 1 补「先用 `env_info` 取一次环境事实，不要凭印象假设某个运行时已装」、铁律 9 补 Windows 对位 `where <名称>`（并点明本机 Windows 优先、`command -v` 在 cmd/PowerShell 里不存在）；`system_up.txt` 在部署原语顺序最前面插入 `env_info` 那一条。连带 `SYSTEM_PROMPT_V1_SHA256` / `SYSTEM_PROMPT_UP_SHA256` / `resources_sha256` 重算 | **有意契约变更**（v0.56.108，工具契约审计 P0-⑤ + P2-⑰）——`env_info` 是 14 个工具里唯一**两份提示词都没点过名**的（模型只能从 schema 知道它存在）；铁律 9 原文是 POSIX 口径，与产品 Windows 优先自相矛盾。参考实现（D52 冻结）是迁移前原文 ⇒ 用它 regen 会把这两处修复一起删掉 |

- **为什么不可修** —— 十五条都是"Go 侧有意走到了参考实现前面"：`packaging` 的旧 hint 指向
  **Python 时代早已消失的入口**（照它敲只会得到"模块不存在"），所以 `e998bb9` 手改了金标，
  提交信息里明写「**用它会把这次有意的变更改回去**」；`linux_package` 的差异正是 v0.56.87
  那两处修复（启动器权限位 + runtime 从**可变标签** `continuous` 钉成不可变 tag）；
  `verify` / `tools` / `ask` 是 v0.56.99 那批修复（"没有观测目标不许空转成功"、
  "错因拆开 + 会话自有日志可读"、"刚确认不预写成功结论"）；`sandbox` 是 v0.56.104 修好的
  "设置存得进、行为不跟着变"（参考实现把 T2 写死成 `user`，照它 regen 会把假下拉框装回去）；
  `known_issues` / `templates` / `http` 是 v0.56.107 的"中文乱码"治标与治本两侧（参考实现冻结在
  12 条知识、且 compose 模板没有 `LANG`，照它 regen 会把这条知识删掉、把 charset 修复倒退）；
  `detect` / `agent` 是 v0.56.106 的两处有意变更，**当时漏登记**，v0.56.107 补上（照它们 regen 会把
  "根下移"与"400 配对修复"一起倒退）；`agent` 在 v0.56.109 又扩了一条（状态机补入口 + `from` 订正），
  同一格记着；`llm` 是 v0.56.108 工具契约审计给模型补的两处口径
  （`env_info` 点名 + Windows `where` 对位），参考实现里那两份提示词是迁移前的原文
  —— 参考实现是 D52 冻结的旧行为，拿它 regen 等于把这些修复一起倒退；
  `wininstall` 是 v0.56.112 的 `Force: true → false`（**当时漏登记**，v0.56.113 补上）——
  参考实现传的是 `True`，照它 regen 会把「用户在向导里手选一个别人的目录就被 RemoveAll」装回去。
  ⇒ 拿参考实现重新生成，只会把**已完成的修复**倒退回去。
- ⚠ **不要**为此新建 `allowed_differences.json` —— 那个机制是 Go 侧消费物、只用于
  "Go 有意比参考更严/更好"（**加固**），拿它兜"金标该更新"等于把契约降级成例外
  （`docs/archive/go-architecture-history.md:1957` 有这条定调）。
- 闸门侧的处理是**分类**而不是豁免（2026-10-12）：逐域照跑，末尾汇总
  `regen_drift=已登记15（packaging linux_package verify tools ask sandbox known_issues templates http detect agent llm wininstall toolchain services）/ 未登记0`；一旦出现**第 16 个**
  红域，它会以 `★未登记1：<域>★` 单独点名。名字与理由登记在 `verify_remote.sh`
  的 `REGEN_DRIFT_REGISTERED` 与本表 —— **两处要同时改**。
- ⚠ **这一栏现在也印在 `gate_verdict=` 那一行上**（2026-10-22）：v0.56.112 漏登记 `wininstall` 时，
  日志里明明有 `★未登记1：wininstall★`，而结论行照样是 PASS（判据**不判**漂移 —— 分类而不是豁免，
  见 `D34`）。判据一个字没放宽，只是把那一行**搬到人一定会看的那一行**上。
- 🔴 **2026-10-22（v0.56.116）起：未登记漂移直接判红**（用户决策，`CURRENT.md` 候选⑤）。
  `_scratch/gate_verdict.sh` 新增第 ⑥ 档：日志里出现 `^regen_drift=.*★未登记[1-9]` ⇒ `bad=1`，
  `gate_verdict=FAIL（… unregistered_drift）`。三条边界写在那里：计数为 0 的行（`…/ 未登记0`）不红；
  参考实现不在时这一整段不跑（`regen_verdict=SKIPPED`）、日志里没有 `regen_drift=` 行 ⇒ 也不红；
  下面「怎么处置」的说明文案不含 `★`，不会被误当测量值。判据本身用三份合成日志自证：
  `_scratch/round_proc72/probe_gate_drift.sh`（绿 / 红 / 没跑这一段）。

#### 5.2.1 `http` 曾在这一表里 —— 2026-10-13 撤掉（根因是执行面、不是契约）

`http` 域的红**曾经**被定性成"机器环境漂移"（`remote_bundle` 的候选表 23 条 vs 1 条真路径），
当时的结论是"这个域必须在沙盒里跑"。**那个结论是错的**：沙盒 venv 的
`_editable_impl_deployfix.pth` 同样指向**仓库内**那份解包副本，所以沙盒里也一样红。

真正的根因：`packaging.find_engine_bundle()` 的候选表是**从 `deployfix.__file__` 往上数 5 层**
推出来的（`packaging.py:451-457`）。参考实现解在 `<repo>/python-reference/src/deployfix/` 时，
往上第 3 层就命中**仓库自己的** `dist/artifacts/` ⇒ `D52` 冻结的
`deployfix-engine-0.56.61.zip` 被当成真候选，候选表塌成 1 条。那**不是**契约分歧，
只是"生成器坐在了仓库里"。

修法（闸门自己动手，`verify_remote.sh` 的 regen 段）：每次跑之前把 tarball
**解到仓外的 `mktemp -d /tmp/deployfix-gate-ref.XXXXXX`**，且解**两份几何**：

| 落点 | 作用 |
|---|---|
| `$GATEDEST/src/deployfix/` | 几何保真那份（`__file__` 五层深 ⇒ 候选表恢复成 23 条） |
| `$GATEDEST/deployfix/` | 浅的那份：只为让 `_ref.ref_package_dir().parents[2]` 等于 `$GATEDEST`，从而把 `/tmp` 带进 `<REFROOT>` 掩码根（少了它那三条候选会漏成 `/tmp/dist/...`） |

环境变量：`PYTHONPATH=$GATEDEST/src:$REFPY`（**父目录**，不是包目录 —— 插包目录会被 venv
的 `.pth` 压过去）+ `DEPLOYFIX_REF=$GATEDEST`。解包前按 `SHA256SUMS.txt` 校验归档件，
`trap ... EXIT` 清理临时目录；参考实现不在 / 哈希对不上 / 解包失败一律**响亮 skip**。

实证（`_scratch/round_p4/probe_http_fix_design6.sh`）：`http --check` 转绿且**逐字节一致**
（151204 B）；全 75 域在两种口径下的差集里，**"仅现状红、换仓外解包后转绿"的域恰好只有 `http`**，
且换口径**没有把任何原本绿的域弄红**（A 口径 73 绿 / B 口径 74 绿，红的集合从
`http packaging linux_package` 收缩到 `packaging linux_package`）。

### 5.3 与参考实现的有意分歧，但**不进**上面那张漂移表（金标不覆盖该场景）

上面那张表的准入条件是「`regen --check` **会红**」。还有一类分歧**不会红** ——
不是因为它无害，而是因为**冻结金标里没有一条用例走到那条路**。这类分歧照样要登记，
否则下一轮读代码的人会以为是迁移走样，顺手"修回去"。

| 落点 | 分歧 | 为什么金标抓不到 | 谁来钉住 |
|---|---|---|---|
| `install.clientHashFiles`（`src/internal/install/client.go`） | **跳过 `install.json` 与 `engine.zip`**（参考实现两侧都记） | `install` 域 98 条用例里，唯一带 `keep_root` 的 `cli_install_keep_root_app_present` 是**预期失败**用例（`app/` 还在 ⇒ 提前返回，走不到哈希）；没有任何用例的 `files` 表里出现这两样 | `src/internal/install/keeproot_internal_test.go::TestClientStatusStaysCleanAfterKeepRootUpdate`（真文件系统）+ 源码注释 |
| `web.ResumeWithComponents`（`src/internal/web/sessions.go`） | 续跑会话**继承旧会话的 `mission`**（参考实现 `web/app.py:2651` 的 `resume_session` 传空串） | `http` 域里这条路由是 **uncovered**（注释原话："需要活会话"）⇒ 没有任何用例走到它 | `src/internal/web/group_internal_test.go::TestResumeCarriesMissionIntoTheNewSession` + `TestResumeMission*` 三条 |
| `web.deployedRowGroup` / `deployed_groups.json`（`src/internal/web/group.go`） | 「我的项目」的项目级分组键走**侧车文件**，**不**加进 `deployed.json`（用户原话是"第 23-25 格"） | `deployed` 域期望值由参考实现生成，它结构上吐不出 `group`/`role` ⇒ 加一格就是 `registry`/`deployed` 两域必红且 `regen` 修不回来；`ListDeployed` 在 `httpapi` 金标里是**空表假件**，永远走不到这个适配层 | `src/internal/web/group_internal_test.go`（`TestDeployedListCarriesTheProjectGroup` 等五条，真 `Build` + 真 handler）+ `tests/test_ui_views.py::test_deployed_page_folds_components_of_one_session` |
| `web.BackfillDeployed` 的**组件分派**（`src/internal/web/backfill.go`） | 收尾回填**按 `cwd` 把启动命令派回接入的组件行**（`BackfillInput.Components` 是新加的输入格；主根那一行要把已派走的进程**摘掉**） | `backfill` 域 20 条用例里**没有任何一条**带组件（`cases.json` 里 `components` 出现 0 次）⇒ 走不到分派那一段；`regen --check` 实测仍一致 | `src/internal/web/backfill_test.go::TestBackfillDispatchesCommandsToAttachedComponent`（真 home + 真 `deployed.json` + 真 `procs.json`）+ `backfill_dispatch_internal_test.go` 八条（纯函数）+ `backfill_wiring_test.go::TestRunSessionPassesComponentsIntoBackfill`（接线字面量） |
| `deployed.sessionCommandsFor`（`src/internal/deployed/lifecycle.go`） | `RefreshStartCommands` 吸收会话命令时**按 `cwd` 只收自己那一行的**（参考实现是整会话一锅端） | `deployed` 域 `action_cases` 里 `refresh_start` / `session_open` 六条用例的登记行**都没有组件概念**（一个会话一行）；`start`/`restart` 那 12 条登记行连 `session_id` 都没有 ⇒ 走不到"多行共享一个会话"那一段；`regen --check` 实测仍一致 | `src/internal/deployed/dispatch_v05697_internal_test.go`（正题 + 嵌套 + 五种保守形状 + `RefreshStartCommands` 端到端 + 接线字面量守卫，共 9 条） |

- ⚠ **组件分派只解决"登记表里那一行有什么"，"点启动时并进来的那一堆"是 v0.56.97 才修掉的**：
  `deployed/localStart`（`src/internal/deployed/lifecycle.go:249-251`）在起服务**之前**会调
  `e.RefreshStartCommands(item)`（条件是 `item.Str("session_id") != ""`），而它过去会把
  **整个会话 `SessionOpenCommands(session_id, e)` 里所有还开着的命令**并进**被点的那一行**。
  主根行与组件行**共享同一个 `session_id`** ⇒ 点组件行的「启动」会把主根的命令一起起起来
  （反之亦然）：用户看到的现场是"起了两份、第二个 dev server 端口冲突、前端反而没起来"。
  v0.56.96 当时**只登记未修**（"这是既有行为，不是引入的回归"）；**v0.56.97 修掉了** ——
  新增 `sessionCommandsFor`，归属判据是**这条命令真跑过的 `cwd`**（`Deps.CommandCwds`，v0.56.83），
  规则 = **最深匹配**（与回填分派同一套口径），拿不到事实时**原样返回**（不猜）。
  改的是 `localStart` 调用的那个函数，**不是** `RefreshStartCommands` 的合并语义 ——
  所以 `deployed` 域那三条 `refresh_start` 金标（`refresh_start_merges_session_commands` /
  `refresh_start_idempotent_no_write` / `refresh_start_without_session_keeps_registry`）
  **一条都没动**（它们是一个会话一行，两种写法结果相同）。

- ⚠ **续跑继承 `mission` 有一条已登记的残留缺口**（`resumeMission` 的第二条回落路）：
  函数在旧会话**不在内存里**时会去读 `record.facts.mission`，但**生产路径上没有任何地方把
  `mission` 写进会话库 payload** —— `agent.go:275` 的 `Create` 只写 `{stack, env}`，
  `SetProjectFacts` 写的是 `FactsOf` 的项目事实（`intake/discover.go::factsFields` 里没有
  `mission`），而 `run.go:631` 那个 `pyjson.F("mission", …)` 在 `project_ready` **事件**里、
  **不落库**。⇒ 用户 m14867 的主路径（`attachResumed`，旧会话就在内存里）**是好的**；
  「引擎重启后再续跑」那一档仍会丢 `mission`，**本轮未修**。
  这一条**不许**当成已兜住 —— `TestResumeMissionFallsBackToStoredFacts` 只覆盖"库里真有
  `mission` 时读得回来"这个读口径，用例注释里已如实写明。

- 为什么**必须**跳（v0.56.94 真机抓到）：更新走 `keep_root=True`（`release.ApplyUpdate`
  → `ClientInstallBridge` → `ClientInstallOptions.KeepRoot`），那条路**不清安装根** ⇒
  算哈希时上一代的 `install.json`（以及装机脚本/向导随后要覆盖的 `engine.zip`）**还在盘上**
  ⇒ 被记进 `files` ⇒ 新清单又覆盖它 ⇒ 哈希永远对不上 ⇒ `status` 每次都对用户说
  「有 N 个文件与安装时不一致（**用户改过？**）」，而用户什么都没改。
- 引擎侧**本来就有**这一条（`installer._hash_files` 的 `if item.name in (MANIFEST_NAME,): continue`，
  Go 侧 `engineHashFiles`）—— 客户端的这一半是**漏了**，不是"新增纪律"。
- `engine.zip` 是**装机之后**才铺的**用户可维护载荷**（`win_setup` 的提示原话：
  「要远程部署就把 engine.zip 放到安装根」）⇒ 用户换一份就会被冤枉，所以一并跳过。
- ⚠ **不要**拿 `allowed_differences.json` 兜这一类：那个机制是"**Go 有意比参考更严/更好**、
  且**该用例的 Go 结果与金标确实不同**"的登记处，它按**用例 id** 对账。
  这里**没有**对应用例（所以无 id 可登记），用文档 + Go 单测钉住才是对的形状。

---

## 6. 什么还需要 Python 参考实现，怎么拿到

绝大多数开发**不需要**它。真正需要它的只有一类：**跨实现的数据合同** ——
"Go 写的表 Python 还读得回来"、"Python 写的库 Go 读得回来"。这条判据的意义就在于**另一侧是真的 Python**，
所以不能用"冻结的二进制库文件"糊过去。

### 6.1 还活着的跨实现判据（三处）

| 位置 | 判据 | 依赖包 |
|---|---|---|
| `src/internal/registry/golden_test.go` | `procs.json` / `deployed.json` 的**双向读写** | `src/internal/goldentest` |
| `src/internal/store/golden_test.go` | `sessions.db` 的**双向读写** | `src/internal/goldentest` |
| `src/internal/doctor/command_test.go` | 一处 **provenance**（出处）核对 | `src/internal/goldentest` |

（`src/internal/goldentest/goldentest.go` 自己 import `src/internal/pyref`；
`pyref` **只被 `_test.go` 引用** ⇒ `go build ./...` 不会把它带进任何产物。）

**参考实现不在时它们不假装通过、也不静默跳过**：一律 `t.Skip` 并打印可复制的解包命令 ——
"这条判据这一轮没跑"必须在测试输出里**看得见**。

### 6.2 怎么把参考实现拿回来

```bash
# 解包（默认解到仓库外的 /tmp/deployfix-pyref-XXXXXX；会顺手把 venv 的 editable .pth 指过去）
bash python-reference/extract.sh /tmp/pyref

# 让 Go 测试找到它（指到**包含 deployfix/ 的那一层**，或直接指到 deployfix/ 包目录都认）
export DEPLOYFIX_REF=/tmp/pyref
cd src && go test ./internal/registry/... ./internal/store/... ./internal/doctor/... -count=1
```

解析顺序（`pyref.go`，两种指向都认）：`DEPLOYFIX_REF` → `python-reference/src` →
`extracted-python-reference/deployfix` → `/tmp/deployfix-pyref-current/deployfix`。

**归档本体**：`python-reference/deployfix-python-reference-src.tar.gz`
（130 个文件 / 705,553 字节 / sha256 `f7b9fcaede0104df8000b55021e522fad37ccd4d4828dd8afc16cb27a9215ab0`），
清单 `python-reference/SHA256SUMS.txt`（`extract.sh` 解包前会核对）。
公开 DEMO 快照不包含上述 Python 参考实现归档与金标数据；这里是历史开发树的操作记录，
不是该快照的运行前置。

### 6.3 要重建某个域的冻结金标

```bash
bash python-reference/extract.sh /tmp/pyref
export DEPLOYFIX_REF=/tmp/pyref
python3 src/testdata/golden/<域>/regen.py --out-dir src/testdata/golden/<域>   # 生成
python3 src/testdata/golden/<域>/regen.py --check --out-dir src/testdata/golden/<域>  # 只校验
python3 src/scripts/make_snapshots.py                                        # 重算指纹（diff 进提交）
```

`regen.py` 找不到参考实现时会**响亮回错**并打印解包命令 —— 绝不静默当作通过。

---

## 7. 加一个**全新功能**该怎么做（Go-only）

这是本轮改动的**主要目的**。加功能**不再需要**新建金标域、也**不再需要**写 `regen.py`：

1. **只写 Go**：实现落在 `src/internal/<包>/`（或 `src/cmd/`、`src/acceptance/`，看是哪一层）；
2. **补 Go 断言**：断言它的**语义性质**，而不是"某一份冻结字节" —— 常用四类：
   - **属性 / 不变式**（同一个输入两次结果相同、输出必满足某条不变量、越界必报错）；
   - **结构**（返回的 JSON 有哪些键、事件序列的形状、命令树的路径集合）；
   - **退出码**（成功 0 / 业务失败 1 / 未迁移 3 —— 别把三者混成一种）；
   - **字节数 / 哈希**（确实是内容合同的东西才用）；
3. **需要真机才算数的** → 写成 `src/acceptance/<NN>/` 里的独立程序（验收全量**不在提交闸门里**，
   见下方"边界"），判读看 `_scratch/accept_sweep/results.tsv`；
4. **不新增金标域**。金标域是"迁移期冻结历史行为"的产物；**新行为没有"当年"**，冻它没有意义。

**唯一例外**：新功能如果引入了一份**必须与其他实现/其他时期互读的数据格式**
（例如新的持久化文件），那值得为它**单独**冻一份契约数据 + 一个域自己的 `snapshot.json` ——
但**契约数据由 Go 自己产出**，仍然不需要 Python。

> **边界（别混淆）**：`acceptance/**`（真机验收，`go list ./acceptance/... | wc -l` = **66 个包**（65 个目录，`diag/probe` 是子包））
> 自 2026-09-22 起**不在提交闸门里**（`DECISIONS` **D50**）：闸门判断的是
> `gofmt` / `vet` / `build` / `go test ./... -count=1` / 金标重放 / `ruff`。
> 要跑验收就**单独**跑 `bash _scratch/run_all_acceptance.sh`，并在提交信息里如实写"跑了还是没跑"。

---

## 8. 一张速查表

| 我要干什么 | 命令 / 位置 |
|---|---|
| 确认冻结数据没被改 | `cd src && go test ./internal/golden/ -run TestGoldenSnapshots -count=1` |
| 只看指纹有没有漂（不写盘） | `python3 _scratch/round_src/make_snapshots.py --check` |
| **有意**改了契约数据 | `python3 _scratch/round_src/make_snapshots.py` + `git diff -- src/testdata/golden/<域>/` + 写进提交 |
| 跑某域的行为重放 | `cd src && go test ./internal/<包>/ -run TestGolden<域> -count=1` |
| 跑跨实现数据合同 | `bash python-reference/extract.sh /tmp/pyref` → `export DEPLOYFIX_REF=/tmp/pyref` → `cd src && go test ./internal/{registry,store,doctor}/... -count=1` |
| 重建某域金标 | `python3 src/testdata/golden/<域>/regen.py --out-dir src/testdata/golden/<域>`（需参考实现） |
| 加新功能 | **只写 Go**（§7）；不新建域、不写 `regen.py` |
| 全量闸门 | `bash _scratch/verify_remote.sh`（2026-10-08 已跟上新布局，实测 `gate_verdict=PASS`） |

---

## 9. ✅ 核对状态（2026-10-08 二轮：原来这条列的三处**已全部核清**）

> 上一版这里列了三处"未核对 / 已知不一致"。**2026-10-08 二轮已逐条数实/修好**，清单如下（保留原文以便对照）：

1. **闸门脚本 `_scratch/verify_remote.sh`** —— 上一版说它"还没跟上新布局"（仍调已删除的
   `tests/test_go_golden.py`、循环里 `testdata/golden/$dom/regen.py` 少 `src/` 前缀、
   参考实现不在时 `$PY` 置空跑出"命令找不到"）。**现状：已修好** ——
   金标那一档换成 `python3 _scratch/round_src/make_snapshots.py --check`（不碰 Python），
   路径带上 `src/`，参考实现缺席时**响亮 skip**。**实测 `gate_verdict=PASS`**
   （gofmt / vet×2 / windows build / 全量 `go test` / 快照指纹 / 8 个守卫 / ruff）。
2. **`regen.py` 的累计行数** —— 上一版写 **32,357 行**（迁移期口径，未数）。
   **二轮实测：76 个 `regen.py` 合计 41,915 行**（`find src/testdata/golden -name regen.py | xargs cat | wc -l`；2026-12-16 删 `setupgui` 域后 75 个域）。
   正文（§"为什么退役"那一段）已按实测改成 **41,915**；32,357 作为**旧值**留在这里备查。
3. **归档 tar 的三个数** —— 上一版说"来自 `python-reference/README.md` 的入档实测、本轮未复核"。
   **二轮实测**（`tar -tzvf` + `sha256sum`）：**文件（非目录）条目 130**、
   **字节 705,553**、**sha256 `f7b9fcaede0104df8000b55021e522fad37ccd4d4828dd8afc16cb27a9215ab0`**
   —— **三个数全部对得上**。（tar 里另有目录条目，所以 `tar -tzf | wc -l` 会是 149；
   核"文件数"要 `... | grep -v '^d' | wc -l`。）

---

## 10. 变更记录

- **2026-12-08（M0 · P1，无 bump）**：**`capabilities` 域两条用例的 `forms.script` 由 `false` 变 `true`**
  —— 有意契约变更（`docs/dev/deploy-coverage-plan.md` M0/P1，审查 §7.1）。原生 Windows（`os=windows`、
  `is_wsl=false`）此前被 `Forms()` 的 `platformLocal` 判成「不支持本地形态」，与事实相反：v0.22.0 起
  原生 Windows 就能跑 `local` / `script`，`docs/ops/windows.md` 的六项真机验收里就有两条。
  - 改动：`capabilities/forms.go` 的 `platformLocal` 追加 `(osName=="windows" && !isWSL)`；
    `local` 仍要 `platformLocal && toolchainUsable`（工具链全 `kind=none` 时依旧 `false`），
    `script` 只跟平台判定走 ⇒ 两条用例里只有 `script` 翻真，`local` 不动。
  - 用例：`forms/forms_nothing_available` 与 `capabilities/caps_windows_native_no_geteuid` 的
    `forms.script`：`false` → `true`（其余字段逐字节不变；`caps_windows_native_no_geteuid` 那份整表
    同一处 `script`）。指纹重算 `domains=76 written_or_updated=1`。
  - **不是环境漂移**：两例的 `os_name` 都是**:windows**、`is_wsl` 缺省 false，判据与这台机器无关；
    Linux 口径跑同一个测试同样绿（`internal/capabilities` 双平台实测）。
  - 反证：`TestFormsWindowsNativeIsPlatformLocal` 把修复挖空（`platformWinNative := false`）后立刻红。

- **2026-10-21（v0.56.110）**：**`agent` + `tools` 两个域的红行内容再变（条数不变，仍是 12 条）**
  —— 架构审查 §4 剩下 15 条里挑出的六条「写了却不生效」的假契约，其中三条会动金标：
  - **`agent` ①** `mark_done` 的 schema 补 `url` / `port` / `path` / `service` 四个**可选**参数
    （与 `verify_probe` 同名对位，`actions.go::verifyProbeArgsFromMarkDone` 白名单透传）⇒
    `constants.control_tool_schemas` 整块 + 每条 `chat` 里那三条控制类 schema 的 `mark_done` 一项，
    共 **153 处**替换（其余 14 个内置工具的 schema **必须逐字节相同**，合并脚本对这一点是硬断言）。
    改前 `onMarkDone` 内部那次 `verify_probe` 的参数是**硬编码空对象**，模型在收工说明里写
    「请验 8085」与引擎实际探什么之间没有通路。
  - **`agent` ②** `report.Iterations` 的单位统一成**工具调用轮次**：改前成功路径报工具调用数、
    转人工路径（`escalate`）数 `assistant` 消息条数，而 `ui/render.go` / `web/run.go` / `eval/eval.go`
    三个消费面当同一个数用。**30 条**用例的值随之更正（多为 -1；`guard_tiers_one_turn` 2→7
    是一轮 7 个工具调用的真实形状）。
  - **`tools` ③** `ToolResult.ApprovalUsed` 接上真值（`exec_command` / `fs_patch` / `verify_probe`
    三处「用户真的批准了」的分支），**11 条**用例的 `result.approval_used` 由 `false` 变 `true`。
    同时它进了 `agent` 的 `tool_call` 事件（**只在 true 时多一个键**）—— 这一格不进 `tools` 金标
    的 `calls`（那是工具侧的假件台账），进的是 `agent` 域的 `emit` 台账。
  - 金标重算走 `_scratch/round_arch2/merge_golden.py`（**白名单对账**：只允许
    `constants.control_tool_schemas` / `chat[1]` 里控制类三项 / `report.iterations` /
    `approval_used`；其余任何差异 ⇒ `MERGE_VERDICT=FAIL`，dry-run 先看清单再落盘），
    随后 `make_snapshots.py` 重算指纹（`domains=76 written_or_updated=2`）。
    另有一处**没有**进金标：`contextObject` 里恒空的 `evidence` 格被删掉 —— 它渲染成空段，
    所以 `chat` 的消息文本逐字节不变（`llm` 域的那段渲染器仍在，直接喂数据冻着）。
  - **不是可修项**：`writeWarn` 有意**不**参与 `clampGuards` 的钳制（它没有对应的 stop，
    「告警排在终止之后」的病灶不存在）。实测把它也钳进去会让 `run_rounds_limit_*` 两条用例
    多出一条 `write_warn` 注入 —— 这个实验本身写在 `agent.go::clampGuards` 的注释里。

- **2026-10-21（v0.56.109）**：**`agent` 域的红行内容变了（条数不变，仍是 12 条）** ——
  架构审查（`_scratch/round_audit_tools/architecture-audit.md`）的 ③ 落地，两处有意契约变更：
  - **状态机补入口**：审查发现 11 态里 `INTAKE` / `FINGERPRINT` / `OBSERVE` 在全仓库
    **一次 `.Go` 都没有**（`grep 'flow\.Go(State'` 只有 13 处，全在 DIAGNOSE…ESCALATE 之间），
    而 `Agent.New` 的初值直接是 `StateDiagnose` ⇒ 时间线永远从「诊断中」开始。
    现在初值改 `StateIntake`，`Run` 一进门补记两步（都是**已发生事实**的补记，不改变任何决策）：
    `INTAKE→FINGERPRINT`（会话行已落库 + `session_created` 已发）与
    `FINGERPRINT→DIAGNOSE`（首条上下文消息已带上 `env` 指纹）。
    **`OBSERVE` 仍然没有入口，这是有意的**：本产品的"观察"是模型自己调工具
    （`verify_probe` / `logs_fetch` / `service_events`），没有一段"引擎在观察"的代码可挂；
    硬造入口只会让时间线说谎（见 `agent.go` 那段注释）。
  - **`state_changed.from` 订正**：参考实现里这一句在赋值**之后**读 `self.state`，于是
    `from` 恒等于 `state`（永远等于目标态）。迁移时按"bug 兼容"照抄了。现在改为赋值**之前**
    取来源态 —— `state_changed` 是**唯一**记录"从哪来到哪去"的事件，`from` 退化成副本之后
    这条事件就只剩一个状态名。
  - 金标重算走 `_scratch/round_audit_tools/patch_state_machine_golden.py`（幂等：
    98 组插入 + 109 处 `from` 重写），随后 `make_snapshots.py` 重算指纹。
  - **不是可修项**：参考实现（D52 冻结）里 `_StateFlow.go` 就是那个"赋值后读"的形状，
    照它 regen 会把 `from` 又改回恒等。
- **2026-10-22（v0.56.113）**：**漂移表由 12 条扩到 13 条（新增 \`wininstall\`）—— 上一轮漏登记的那一条**。
  本轮闸门跑出 \`★未登记1：wininstall★\`（\`_scratch/verify_remote.log\` 的 \`regen_drift=\` 行），
  逐域定性：**不是环境漂移，是 v0.56.112 的有意契约变更**。差异只有 5 处 \`client_install\` 调用的
  **force 位** \`true\` → \`false\`（\`win.PerformInstall\` 不再替用户删别人的非空目录；参考实现传 \`True\`），
  其余逐字节不变 —— 复现命令见 \`_scratch/round_proc69/check_wininstall.sh\`（regen 到 \`/tmp\` 再 \`diff\`）。
  - **为什么当时会漏**：v0.56.112 的金标改动走的是「手改 force 一位 + 重算 snapshot 指纹」，
    而没有同步改 \`REGEN_DRIFT_REGISTERED\` 与本节 —— 那两处是**同一个事实的两个落点**，
    少改一处就只剩"日志里一行没人看的红字"。
  - 连带：\`verify_remote.sh\` 的 \`gate_verdict=\` 行**现在带上 \`regen_drift=\` 那一栏**（判据不变，
    只是把"已登记 N / 未登记 M"搬到人一定会看的那一行）；\`已登记13\` 之后，「第 14 个红域」才会被点名。

- **2026-10-19（v0.56.108）**：**漂移表由 11 条扩到 12 条（新增 `llm`）** —— 全量闸门跑出
  `★未登记1：llm★`。逐域定性：**是契约变更，不是环境漂移**。起因是工具契约审计
  （`_scratch/round_audit_tools/tool-design-audit.md`，18 条修复清单）的 P0-⑤ 与 P2-⑰：
  - P0-⑤ `env_info` 在两份系统提示词里**一次都没被点名**（14 个工具里唯一如此，模型只能从
    schema 知道它存在）⇒ `system_v1.txt` 铁律 1 补一条「环境层面的已知事实（OS / docker /
    运行时 / 接入时占用的端口）先用 env_info 取一次，不要凭印象假设某个运行时已装」；
    `system_up.txt` 在「部署原语顺序」最前面插入 env_info 那一条（`env_plan` 由"先调"改"再调"）。
  - P2-⑰ `system_v1.txt` 铁律 9 原文是 **POSIX 口径**（`command -v` / `which`），而产品是
    Windows 优先 ⇒ 补 `where <名称>` 对位，并点明「`command -v` 在 cmd/PowerShell 里不存在，
    别拿它当结论」。
  - 连带：`llm/expected.json` 的 `SYSTEM_PROMPT_V1_SHA256`（→ `995c4036…c26376`）/
    `SYSTEM_PROMPT_UP_SHA256`（→ `054097f2…8e954`）/ `resources_sha256` 三处重算；
    `agent/expected.json` 里冻结的提示词全文替换 151 处、压缩触发字符数 `3036→3138` /
    `3651→3753` 两处。
  - **不是可修项**：参考实现（D52 冻结）里那两份 txt 是迁移前的原文，照它 regen 会把
    「给模型的环境事实入口」与「Windows 命令对位」一起删掉。
- **2026-10-18（v0.56.107）**：**`known_issues` 由 12 条增至 13 条**（§5.2 表新增一行）——
  模式库加 `db_charset_double_encoded`（容器没有 `LANG` ⇒ 官方镜像 initdb 用 latin1 客户端导入
  UTF-8 种子 SQL ⇒ 全库中文双重编码，真机 RuoYi-Vue3 案例）。**不是与参考实现的分歧而是内容追加**：
  参考实现（D52 冻结）只有 12 条 ⇒ `regen --check` 必然红，故登记进
  `REGEN_DRIFT_REGISTERED` + §5.2。金标重算走 `_scratch/round_p3/kb_regen_expected.py`（带
  「`json.dumps` 重排现有文件逐字节一致」安全闸），`expected.json` 54738 → 58335 字节，
  只有 `data_sha256` / `data_bytes` / `catalog` / `issues` 四处变，`match` / `render` / `checklist`
  **一字未变**（新条目的 signals 不撞既有 30 条用例；它排在声明序最后，`Render` 末尾那 6 条
  抽样不受影响）。同步 `known_test.go` 的硬断言 12 → 13。
- **2026-10-18（v0.56.107）· 同版第二次登记：漂移表由 7 条扩到 11 条** —— 全量闸门跑出
  `★未登记4：http templates detect agent★`，逐域定性后全部登记（§5.2 表新增四行）：
  - `templates` / `http` —— **本轮 ① 的预期后果**：`mysql.toml` 加 `LANG: C.UTF-8`，金标
    `templates/expected.json`（3 处 compose 文本 + `resources_sha256["mysql.toml"]` +
    2 处 `digests.docker-compose.yml`）与 `http/expected.json`（1 处内嵌 compose）由
    `_scratch/round_p3/patch_tpl_golden.py --apply` 重算。
  - `detect` / `agent` —— **v0.56.106 的有意变更，当时漏登记**（不是本轮改出来的）：
    `detect` 是 `DetectDeployMethodDeep` 多问 4 次 `IsDir`；`agent` 是 `run_compress_abandoned`
    的压缩由"放弃"变"成功"（`iterations` 2→3、工具结果前移）。
    ⚠ `agent` diff 里另有 13 处 `1` ↔ `1.0` / `0` ↔ `0.0`，那是 Go `json.Marshal(float64(1))`
    出 `1` 而 Python `json.dumps(1.0)` 出 `1.0` 的**编码习惯差**，不是语义差 —— 金标冻结的是
    Go 侧形态，**不要**为此改金标。
  - 闸门汇总行随之变成 `regen_drift=已登记11（… known_issues templates http detect agent）/ 未登记0`，
    「第 12 个红域」才会被单独点名。
- **2026-10-17（v0.56.105）**：**`webstatic` 域只动数据、不动行为** —— `UI_VERSION` bump 到
  `0.56.105` 后重算 `internal/webstatic/constants.go` 的 `IndexBytes` / `IndexSHA256`
  （**360612 字节 / `f19604fe2bbd3cf2d3195904b7f2107c09752f86e2ea546d0c3a6034a903cc4c`**），
  于是 `expected.json` 这两格变了 ⇒ 跑 `python3 _scratch/round_src/make_snapshots.py` 重算指纹
  （diff 只有 `webstatic/expected.json` 的两格 + `webstatic/snapshot.json` 一行）。
  **不是与参考实现的分歧**：闸门里 `webstatic: 金标与参考实现一致（1 个文件：expected.json）`，
  `regen_drift` 仍是已登记的 **6** 条（`sandbox packaging tools verify linux_package ask`），
  §5.2 的表**不需要**扩写。
- **2026-10-15（v0.56.99）**：**12 条审计修复落到金标上的影响面**（数据 + 指纹都动过）——
