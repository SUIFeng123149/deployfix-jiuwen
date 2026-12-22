# python-reference/ —— Python 参考实现的离线归档

> 归档时间：**2026-10-07**（仓库 v0.56.85）｜归档时的 HEAD：`a649fec`
> 来源：`deployfix/src/deployfix/`（原 Python 参考实现，110 个 `.py` + 19 个 `.toml` + 1 个 `.html`）
> 决策依据：用户 2026-10-07 明确「**Go 版本已经大幅领先 Python 版本，`src` 不应该继续由 Python 版本占据**」；
> 以及「**每加一个功能都要用 Python 再写一遍 `regen.py`，既浪费时间又浪费金钱**」。

---

## 1. 一句话

**Go 是唯一实现，Python 参考实现转为离线归档。** 平时开发完全不碰这个目录；
只有「重建某个冻结金标」或「追查当年语义」时，才用 `extract.sh` 按需解包。

## 2. 里面是什么

| 文件 | 内容 |
|---|---|
| `deployfix-python-reference-src.tar.gz` | 原 `src/deployfix/` 的**逐字节归档**（已排除 `__pycache__` / `*.pyc`，确定性打包） |
| `SHA256SUMS.txt` | 归档件的 sha256（`extract.sh` 解包前会核对；**路径相对仓库根**，所以校验要在仓库根跑） |
| `extract.sh` | 解包脚本（默认解到 `/tmp/deployfix-pyref-XXXXXX`，不污染仓库；顺手把仓库 venv 的 editable `.pth` 指过去） |
| `_ref.py` | **参考实现的解析层**（`DEPLOYFIX_REF` → `/tmp/deployfix-pyref-current/deployfix` → 仓库内解包副本）；`regen.py` 用它，找不到时**响亮回错** |

**入档时的实测**：130 个文件 / 705,553 字节；
解包后与源树**逐文件 sha256 完全一致**（`ARCHIVE_VERIFY=PASS`）。

## 3. 为什么不再需要它（退役"写两遍"）

2026-09-18 起 Go 重写走的是 **strangler（绞杀者）** 模式：Python 是"参考实现"，
每迁一块就用 Python 生成一份**金标**（`testdata/golden/**`），再让 Go 逐字节对齐。
**当时这是对的** —— 两个实现同时在跑，必须证明等价。

**现在不成立了**：Python 冻结、Go 是唯一实现 ⇒ 再要求"Go 的实现必须用 Python 写一遍来对账"，
等于**同一个行为写两遍**。用户 2026-10-07 把这件事点名成最讨厌的一点，原话：

> **每加一个功能都要用 Python 再写一遍 `regen.py`，既浪费了时间又浪费金钱，这是我最讨厌的一点。**

（`regen.py` 累计 32,357 行 —— 该数字抄自迁移期口径，**未重新核对**。）

于是从本版起：

| 部件 | 现在的角色 |
|---|---|
| `testdata/golden/**/expected.json`（6.4 MB / 76 域） | **冻结的契约快照** —— 唯一的"当年输出"证据，逐字节保留 |
| `testdata/golden/**/cases.json` | 冻结的输入用例（38,831 行） |
| **Go 侧金标重放测试**（92 个文件 import `internal/golden`） | **仍然全量跑** —— 它自己读 `expected.json` 逐字节比，**不碰 Python** |
| 每个域的快照指纹（`snapshot.json`） | **新增** —— 钉住"冻结的字节没被悄悄改"（Go 侧 `internal/golden/snapshot_test.go::TestGoldenSnapshots`） |
| `testdata/golden/**/regen.py` | **退役** —— 已随本归档一起冻结；平时不参与任何流程、**不进指纹**（`*.py` 一律跳过） |
| 加新功能 | **只写 Go**：实现 + Go 断言（属性/结构/退出码/字节数）。**不再新建金标域、不再写 `regen.py`** |

> ⚠ **2026-10-07 起路径都多了一层 `src/`**（Go 模块根搬进 `src/`）：
> 上表里的 `testdata/golden/**` 现在是 **`src/testdata/golden/**`**；Go 包是
> **`src/internal/golden`**；Go 命令一律先 `cd src`。机制全文见
> [`../docs/dev/golden-snapshots.md`](../docs/dev/golden-snapshots.md)。

**行为保护没有减少**，减少的只是"同一件事写两遍"：
以前 3 层（`regen --check` + Go 重放 + 真机验收），现在 2 层（Go 重放 + 真机验收）+
1 层快照指纹。差别只在"改 Go 实现时，`expected.json` 不再被自动重算"——
这正是要的：**改行为必须显式刷快照并把 diff 写进提交**，而不是被一条命令悄悄抹平。

## 4. 什么时候用它（三种场景）

```bash
# 场景一：要看某个域当年参考实现是怎么算的（读 regen.py 的语义细节）
bash python-reference/extract.sh
# → 解到 /tmp/deployfix-pyref-XXXXXX
#   regen.py 在 **src/**testdata/golden/<域>/regen.py（仍在仓库里，读得到；只读它不需要解包）

# 场景二：要重建某个冻结金标（该域行为要有意变更）
bash python-reference/extract.sh /tmp/pyref
export DEPLOYFIX_REF=/tmp/pyref          # 指到**包含 deployfix/ 的那一层**（extract.sh 打印的是 /tmp/pyref/deployfix，两种都认）
export PYTHONPATH="$PWD/python-reference"  # 让 regen.py 能 import 到 _ref.py
python3 src/testdata/golden/<域>/regen.py --out-dir src/testdata/golden/<域>
python3 _scratch/round_src/make_snapshots.py    # ★ 必须：重算指纹，否则 Go 侧 TestGoldenSnapshots 红

# 场景三：要跑 Python 时代的测试（tests/ 里那批"测 Python 实现"的）
bash python-reference/extract.sh /tmp/pyref
PYTHONPATH=/tmp/pyref pytest tests/ -q
# 具体命令见仓库根 README 的「Python 参考实现」一节
```

> ⚠ **`DEPLOYFIX_REF` 指到哪一层**：两种指向都认 ——
> **包含 `deployfix/` 包的那一级**（推荐），或**直接指到 `deployfix/` 包目录本身**
> （`extract.sh` 打印的就是后者）。`_ref.py` / `src/internal/pyref` 会替你归一。
> `regen.py` 找不到参考实现时会**响亮回错**并打印解包命令 —— **绝不静默当作通过**。

## 5. 与其它备份的关系（别搞混）

| 备份 | 是什么 | 谁维护 |
|---|---|---|
| `D:\.new_project\python-backup-0.56.53/`、`python-backup-0.56.55/`、`python-backup-0.56.55-pre-go-client/` | **Python 版的发行产物**（六件交付物 + 渠道，共 1.88 GB） | 用户（`D52`：一个字节都不许动） |
| **本目录** | **Python 版的源码**（原 `src/deployfix/`，705 KB） | 归档新增（源码归档，可按需解包） |
| `dist/artifacts/**` 里的 `.deb` / `.AppImage` | Python 时代的 **0.56.55** 产物（在册未 Go 化，`D71` ②） | 冻结保留 |

## 6. 相关文档（现行口径）

- 迁移现状一页纸：[`docs/archive/go-migration-notes.md`](../docs/dev/go-migration-notes.md)
- 架构与选型：[`docs/dev/go-architecture.md`](../docs/dev/go-architecture.md)
- 金标快照机制：[`docs/dev/golden-snapshots.md`](../docs/dev/golden-snapshots.md)
- 文档地图：[`docs/README.md`](../docs/README.md)
