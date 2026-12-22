# 知识库检索实测：沉淀的案例到底用上了没有

> 状态：**内容核对到 v0.56.85**（首次落地 v0.56.85）｜文档地图：[README.md](../README.md)
> **这份是"案例沉淀 → 检索 → 用上"这条链的实测报告**：结论、判据、与"下一步该怎么改"。
> 数字都是**当时那次实测**的（会话 15 个、案例 30 条），**不是现状承诺** —— 重跑下面的脚本即可更新。
>
> **一句话结论**：**接线、索引、沉淀三层全是好的；失效发生在最后一步 ——
> 把模型的自然语言查询原样丢给 FTS5。** 信息在库里，是**查询侧**把它挡在门外。

---

## 1. 三层核查

| 层 | 结论 | 判据 |
|---|---|---|
| **接线** | ✅ 全通 | `kb_search` 注册于 `src/internal/tools/defaults.go:191`（13 工具之一）；检索入口 `src/internal/tools/kbsearch.go:37`；沉淀写库 `src/internal/agent/system.go:163`；**write-through 写索引 `src/internal/agent/system.go:178`** |
| **数据** | ✅ 案例已进可检索索引 | `cases` **30 条**；`kb_fts` **209 段**（`self:<案例id>` 即案例）。用案例里的词直查 FTS：`Flink`→11、`Redis`→7、`docker compose`→38、`WinError`→1 |
| **实际使用** | ❌ **4 次调用，0 次命中** | 15 个会话的 `transcript.jsonl` 里 `kb_search` 真实返回仅 **4 次**（`s69fe71c9e7`×2、`s235e4f6a55`×1、`s778e941daf`×1），**全部「知识库无命中」** |

## 2. 根因：查询侧的两个人造门槛

### 2.1 多词默认 AND（词越多越难命中）

| 查询 | 命中 |
|---|---|
| `yudao` | **20** |
| `yudao 芋道 部署 docker compose`（5 词） | 12 |
| `yudao 芋道 部署 docker compose 部署方式`（6 词） | **0** |
| `"yudao" OR "芋道" OR "docker"` | **50** |

模型当时真实发出的查询就是那种 6–7 词的自然语言（例：`yudao 芋道源码 ruoyi-vue-pro 部署 docker compose 部署方式`）。

### 2.2 连字符词被当语法（整条查询作废）

| 查询 | 结果 |
|---|---|
| `ruoyi-vue-pro` | ❌ `no such column: vue` |
| `"ruoyi-vue-pro"`（加引号） | ✅ **11** |
| `yudao-server` | ❌ `no such column: server` |
| `"yudao-server"` | ✅ **12** |

⇒ 项目名带连字符（很常见）**必然让整条查询报废**。

### 2.3 真实任务向检索词的整体命中率

| 词类 | 命中率 |
|---|---|
| 案例自己的词（对照组，验证索引是活的） | **8/9 = 89%** |
| 真实项目名 | 3/9 = 33% |
| 中间件 / 技术栈 | **1/15 = 7%** |
| 通用排障词 | 5/11 = 45% |
| **真实任务向合计** | **9/35 = 26%** |

## 3. 覆盖缺口（另一半问题，但不是主因）

真实会话 14 个、涉及 **21 种**技术栈；案例文本只覆盖 **14 种** ⇒ 缺 **7 种**：

`go`(14 会话) · `postgres`(6) · `helm`(5) · `kafka`(5) · `typescript`(3) · `k8s`(2) · `react`(1)

**但要注意**：缺的是"案例**文本**里没提这些词"，而部署目标里其实有。
案例的「症状 / 根因」写的多是**通用报错**（`[exit=1]`、`shell 操作符`、
`docker: unknown command`、`TASKLIST 无效参数`），**没带上"这是什么项目的什么服务"** ⇒
即使语法正确也难命中，因为语料里没有区分度高的词。

案例 `deploy_method` 分布：`compose` 14 / `local` 12 / `unknown` 4。

## 4. 两处"曾经空白"的地方（对做检索/重排研究直接相关）

1. **`rerank` 在 Go 侧是空操作。** `src/internal/kb/search.go:235-237`：

   ```go
   // rerank 是**参考实现缺 fastembed 时的那条既有分支**（`except ImportError: return hits`）。
   // Go 侧没有 fastembed，所以**永远**走这条分支：原样返回，不改变任何顺序。
   func (kb *KnowledgeBase) rerank(query string, hits []*pyjson.Object) []*pyjson.Object {
       return hits
   }
   ```

   ⇒ **重排的位置是现成的，里面是空的。**

2. **评测原先不覆盖检索。** `internal/eval/eval.go` 写死 `deps.BuildRegistry(false)`
   （= 参考实现的 `include_kb=False`）。**2026-10-09 已打开这道门**：
   `DEPLOYFIX_EVAL_WITH_KB=1` ⇒ 见 §6。

## 5. 当时的量化基线（供后续对比）

| 指标 | 值 |
|---|---|
| `kb_search` 历史调用 | **4 次 / 15 会话**，命中 **0** |
| 真实任务向检索词命中率 | **9/35 = 26%** |
| 案例自己的词命中率（对照） | **8/9 = 89%** |
| 案例总数 / 状态 | **30 条，全部 `candidate`**（无一被提升；`votes` 全 0） |
| `error_sigs` 表 | **0 行**（错误签名命中计数从未写入） |
| 覆盖缺口 | 21 种真实技术栈 vs 14 种案例覆盖，缺 7 种 |

## 6. 已经改掉的那一件：把检索接进评测

```bash
DEPLOYFIX_EVAL_WITH_KB=1 deployfix eval run --filter compose-
```

- **缺省仍是关**（与参考实现逐字一致，金标 `evalrun` 的 18 处 `"registry": false` 不变）；
- 置真才把 `kb_search` 放回工具集 ⇒ **检索层进评测**；
- 实现：`internal/eval/gates.go` 的 `EnvWithKB` / `WithKBRequested`、
  `SystemOptions.IncludeKB` / `Deps.IncludeKB`、`eval.go` 的 `BuildRegistry(deps.IncludeKB)`；
- **为什么用环境变量而不是 `--with-kb` 开关**：`eval run` 的参数集与参考实现的命令树逐项对账
  （`src/internal/cli/testdata/command_tree.json` + `tree_test.go` 钉着参数总数），
  加开关要动那条对账，而这一档只是"多给模型一个工具"。

⚠ **仍未做完**：Go 的 `eval` 目前**跑不了场景** —— `internal/eval.System` 的 `RunAgent`
没注入（`notWiredRunAgent` ⇒ 响亮回 `ErrRunAgentNotWired`）。所以这一档
**打开了开关、没跑出数字**。要真量出"检索帮没帮上忙"，还差**把 `internal/agent` 的装配
接进 eval**（另一件更大的活）。这一点**没有假装做完**。

## 7. 可行动的下一步（按性价比排序）

| # | 动作 | 为什么 | 成本 |
|---|---|---|---|
| 1 | **查询侧加固**：分词 + 连字符词加引号 + 多词降级（先 AND 后 OR） | 直接解决 0 命中；改动单点、可立刻验证 | 低 |
| 2 | **案例文本补"项目/服务/形态"字段** | 给检索提供区分度高的词（现在全是通用报错） | 中 |
| 3 | **把实例装配接进 eval** | 否则一切检索改动**无法证明**（见 §6 的边界） | 高 |
| 4 | **给案例打"命中/采纳/采纳后成败"埋点** | 重排的**监督信号**；现在完全没有 | 中 |
| 5 | 案例状态提升（`candidate` → 已验证） | 让检索能区分"真修复"与"候选" | 低 |

> **#1 与 #5 是低垂果实**（不改数据、只改查询与过滤，几小时能出前后对比）；
> **#3 与 #4 是算法研究的前置**，不做的话 #1/#5 的效果也只能靠离线指标说。

## 8. 复现方式

证据与脚本在仓库外的工作区 `_scratch/round_docs/`（**不进版本控制**）：

| 脚本 | 作用 |
|---|---|
| `check_kb_usage.py` | KB 表结构与行数、会话里 `kb_search` 痕迹 |
| `kb_search_stats.py` | 全量 `kb_search` 调用与命中统计 |
| `probe_kb_fts.py` | 用案例里的词直查 FTS（验证索引是活的） |
| `and_semantics2.py` | **多词 AND / 连字符语法错的机制实验** |
| `retrieval_hitrate.py` | 真实任务向检索词命中率 |
| `coverage_actionable.py` | 覆盖缺口（可行动版） |
| `check_harvest_wiring.py` | 沉淀链在生产装配里的接线 |

数据来源：`~/.deployfix/sessions/*/transcript.jsonl`（15 个真实会话）、
`~/deployfix-data/kb/kb.db`（活的知识库）。
