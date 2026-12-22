# Go 迁移欠账与形状差异（还剩什么没做 + Python 参考实现怎么拿回来）

> 状态：**内容核对到 v0.56.85**（首次落地 v0.56.55）｜文档地图：[README.md](../README.md)
> ⚠ **2026-10-13 补记**：`D71` ② 那条欠账（Linux `.deb`/AppImage）已在 v0.56.90 关闭（v0.56.91 / v0.56.93 每轮正式档都带它们），
> 见下方「2026-10-13 订正」段 —— **未做全页逐条重核**，页眉版本号照实保留。
> **一句话：迁移期记下的欠账与形状差异（Go 侧有、Python 侧没有，或反之）—— 不是现状清单。**
>
> **维护（改动时看这段）**：
> - ⚠ 逐条判断"现在还算不算欠账"：**判据是现行 Go 代码**，不是本表（表里写着"未迁"的多数早已落地）；
> - ⚠ 迁移**已完成**：新功能**只写 Go**（实现 + 断言），不新建金标域、不写 `regen.py`（见 [golden-snapshots.md](golden-snapshots.md)）；
> - 布局换算：Go 模块根 = `src/`（先 `cd src`）；Python 参考实现在 `python-reference/`，**只作保留备份、不再是改动落点**；
> - 架构与选型看 [go-architecture.md](go-architecture.md)；教训按编号搜 [go-lessons.md](go-lessons.md)。

---

## 目录

1. 产物与落点 ｜ 2. 代码与命令在哪（2026-10-07 新布局） ｜ 3. Python 去哪儿了
4. 还剩什么没做（诚实清单） ｜ 5. 怎么把 Python 参考实现拿回来 ｜ 6. 怎么验 ｜ 7. 已知的坑

## 1. 产物与落点（编出来的东西放哪）

实现**只有一份：Go**。你双击安装器装到机器上的、以及 `dist/gobuild/` 里编出来的，都是 Go 产物：

| 件 | 现在的形态 | 落点 | 谁产出 |
|---|---|---|---|
| 引擎 | `deployfix-engine-<版本>.zip`（包里 `bundle.json` 的 `runtime: "go"` + 两份 `DeployFix` 二进制） | `dist/gobuild/` | `_scratch/round_batch16/blockD/build_engine_release.sh` |
| 客户端 | `deployfix-client-{windows,linux}-x86_64-<版本>.zip`（Windows 包里条目恰为 `DeployFix/DeployFix.exe`、Linux 是 `DeployFix/DeployFix`） | `dist/gobuild/` | `_scratch/round_batch16/blockD/build_client_release.sh` |
| 安装器 | `DeployFix-Setup.exe`（**Go 单文件**，`-H=windowsgui` + `go:embed` 真载荷） | `dist/gobuild/` | `_scratch/build_setup_release.sh` |
| 界面 | `internal/webstatic/static/index.html`（引擎 `go:embed` 的那一份 = **唯一界面源**，`D66`） | 引擎里 | — |

**`dist/gobuild/` 实况**（2026-10-07 实测）：**0.56.75 → 0.56.85 共 11 个版本**的三件
（引擎 zip / Windows 客户端 zip / Linux 客户端 zip），加 D54 ② 提到的 Linux 孪生安装器
`deployfix-setup-linux` 与 `DeployFix-Setup.exe`（合计 35 个条目）。
**Python 版与 Go 版共用同一个数据目录** `~/.deployfix`。

## 2. 代码与命令在哪（2026-10-07 新布局）

**这是本轮最大的结构变化：Go 模块根从仓库根搬进了 `src/`。**

```text
deployfix/                       # 仓库根
├── src/                         # ★ Go 模块根（src/go.mod，module deployfix/src）
│   ├── go.mod  go.sum
│   ├── cmd/                     # deployfix（引擎与 CLI）/ deployfix-client / deployfix-setup
│   ├── internal/                # 全部实现
│   ├── testdata/golden/         # 76 个金标域
│   ├── assets/  scripts/  acceptance/
├── python-reference/            # ★ 新增：Python 参考实现的离线归档
├── tests/                       # 遗留的 Python 测试套件（仓库根，没搬）
├── docs/  kb/  examples/
└── pyproject.toml  uv.lock  .venv/  README.md
```

| 旧的写法 | **现在的写法** |
|---|---|
| 模块路径 `deployfix` | **`deployfix/src`**（所有 Go import 都是 `deployfix/src/internal/...`） |
| `go build ./...`（在仓库根） | **`cd src && go build ./...`** |
| `go test ./... -count=1` | **`cd src && go test ./... -count=1`** |
| `gofmt -l .` | **`cd src && gofmt -l .`**（闸门脚本改从仓库根跑 `gofmt -l src/internal src/acceptance src/scripts src/cmd tests`） |
| `go vet ./...` | **`cd src && go vet ./...`** |
| `testdata/golden/<域>/…` | **`src/testdata/golden/<域>/…`** |
| `internal/<包>/…` | **`src/internal/<包>/…`** |

> **一句话**：**所有 `go` 命令都要先 `cd src`。** `gofmt` 是唯一的例外（它按路径扫，仓库根跑也认，
> 但路径得写 `src/...`）。

## 3. Python 去哪儿了

**归档了，不再占据 `src/`。** 用户 2026-10-07 的决定原话：
「**Go 版本已经大幅领先 Python 版本，`src` 不应该继续由 Python 版本占据**」。

| | 归档前 | 现在 |
|---|---|---|
| Python 源码位置 | `src/deployfix/**` | `python-reference/deployfix-python-reference-src.tar.gz` |
| 平时开发 | 要保证与 Go 行为一致 | **完全不碰** |
| 需要它时 | 一直在手边 | `bash python-reference/extract.sh` 按需解包 |
| 它在发行链里的角色 | 无（早就只是"参考实现"） | 无 |
| 它的数据目录 | `~/.deployfix`（与 Go 共用） | 同左（解包后跑起来仍共用） |

**归档件的实测**（抄自 [`python-reference/README.md`](../../python-reference/README.md) 的入档记录，
本轮未重新解包复核）：130 个文件 / 705,553 字节 /
sha256 `f7b9fcaede0104df8000b55021e522fad37ccd4d4828dd8afc16cb27a9215ab0`，清单 `python-reference/SHA256SUMS.txt`。

**为什么要归档而不是删**：`D52` —— 用户 2026-09-22 明令「Python 版的产物不要动，
我要留作备份…以后我想用的时候随时也可以使用」。归档是"按需可用"，不是"清掉"。

### 3.1 跨语言金标对账退役（这条最重要）

迁移期要求"每个功能用 Python 和 Go 各写一遍、逐字节对账"。**Go 成了唯一实现之后，
这个要求就变成了纯重复劳动** —— 用户把这件事点名成最讨厌的一点：

> **每加一个功能都要用 Python 再写一遍 `regen.py`，既浪费了时间又浪费金钱，这是我最讨厌的一点。**

于是现在的口径是：

- **加新功能只写 Go**（实现 + Go 断言：属性 / 结构 / 退出码 / 字节数）—— **不新建金标域、不写 `regen.py`**；
- `testdata/golden/**/{cases,expected}.json` 变成**冻结的契约基线**（唯一准据），不再被自动重算；
- 每个域新增 **`snapshot.json`** = 逐文件 sha256，由 Go 侧
  `src/internal/golden/snapshot_test.go::TestGoldenSnapshots` 钉住（**改数据不改指纹 = 红**）；
- `regen.py` **退役**（只留档，不进指纹）；
- 守卫文件 `tests/test_go_golden.py` **已删除**。

机制细节、刷新命令与纪律（"有意变更契约 ⇒ 重算 + diff 进提交"）见
**[golden-snapshots.md](golden-snapshots.md)**。

## 4. 还剩什么没做（诚实清单）

**账已经基本收口** —— 判据层、装配层、发行链三样都能跑；剩下的是零星在册老账：

- **`.deb` / `.AppImage` 的打包器 2026-10-08 已 Go 化**（第十七批 · T3 轨）：命令体新写在
  `src/internal/install/linux/main.go::RunMain`（`build` / `appimage` / `inspect`，逐字对齐
  `python-reference/src/deployfix/linux_package.py:798-877`），入口 `src/cmd/deployfix-linux-package`，
  判据函数（`BuildDeb` / `BuildAppImage` / `InspectDeb` / `InspectAppImage`）早就在
  `src/internal/install/linux/{deb,appimage}.go`，金标域 `src/testdata/golden/linux_package/`（91 条用例）。
  ✅ **2026-10-13 订正（v0.56.90 首次、v0.56.93 最新，`D71` ② 关闭）**：`dist/artifacts/` 里那两份 Python 时代的
  0.56.55 已随正式档 prune 删除；现在躺着的是**这一对 Go 路产物**，与另四件同版本：
  `deployfix-client-linux-x86_64-0.56.93.deb` 12.4 MB / `…0.56.93.AppImage` 14.6 MB。
  出包用 `bash _scratch/build_linux_packages.sh`（默认落 `_scratch/build/linux_packages/<版本>/`，
  要进 `dist/artifacts/` 才按标准名搬过去；脚本自带"跑前/跑后 `dist/artifacts` 指纹逐字节相同"断言）。
- **发布侧的 CLI 入口 2026-10-08 已补齐**（第十七批 · T1/T2/T3 轨）：新增五个 Go 进程入口 ——
  `src/cmd/deployfix-release`（对标 `python -m deployfix.release`）、
  `deployfix-release-repo`（`release_repo`）、`deployfix-installer`（`installer`）、
  `deployfix-client-installer`（`client_installer`）、`deployfix-linux-package`
  （`linux_package`：`build` / `appimage` / `inspect`，命令体新写在
  `src/internal/install/linux/main.go::RunMain`），构建脚本
  `_scratch/round_p4/build_dev_tools.sh`（产物落 `dist/gobuild/`）。
  ⚠ 它们**不是** `deployfix` 命令树的子命令 —— 参考实现里 `release` / `installer` 这一族
  从来不是子命令，冻结树（`src/internal/cli/tree.go`，根 32 个 `subs`）因此一个字没动。
  符号降级走 `src/internal/ui/safewriter.go::SafeWriter`（`harden_streams` 那一半按
  `internal/ui.NotNeededSteps` 的口径**不需要**）。
- **2026-10-12 补第六条 + 渠道脚本改调 Go**（在册候选 ②）：`src/cmd/deployfix-win-installer`
  （对标 `python -m deployfix.win_installer`）—— 命令体新写在
  `src/internal/install/win/main.go::RunMain`（`manifest` 接早已迁完的
  `win.WingetManifests` / `win.ValidateManifest`；`build` **响亮回未迁移**，因为参考实现
  那一步是 PyInstaller 编排、Go 版没有也不造，见 `WinInstaller` 那节的 `NotNeededModules`）。
  同轮修掉一个**存量真 bug**：`win.NotMigratedFor` 原先按**逐字相等**在 `NotMigratedModules`
  里找登记，而那张表的 `Function` 是给人看的（名字后挂`（说明）`、多个用 ` / ` 并成一格）
  ⇒ 调用点写裸函数名时**一条都匹配不上**，用户看到的是假的"（未登记）"欠账；
  现在新增 `isListedAs` 按 `（` 切说明段、按 `/` 拆条目、用第一段的模块前缀补全后再比。
  渠道脚本 `_scratch/channels_wsl_v05687.sh` / `channels_win_v05687.py` 从
  `python -m deployfix.release|release_repo|win_installer` 改成调 `dist/gobuild/` 里这几个
  Go 工具（老脚本在 `src/deployfix` 归档后是**死链**）；
  `_scratch/mk_version_scripts.py` 的渠道先例跟着换成上面两份（否则下一版生成出来还是死链）。
- **其它几张未迁移表**（都是"入口/装配"或"有意不做"，**响亮回错、绝不静默返回成功值**）：
  - `src/internal/release/notmigrated.go`：**已归零**（`NotMigratedIsEmpty()` 回真）——
    原"`release.main` / `release_repo.main` 两个 CLI 入口"一条随上面两个 cmd 入口销账。
    ⚠ 销账时必须**同时**翻 `src/acceptance/41` ⑤.1（那里原先断言的是"表**非空**"，
    不翻就会"真把欠账还清了反而报红"）；
  - `src/internal/install/notmigrated.go`：**1 条**（`win_setup.unregister_arp` 的装配注入；
    原 `installer.main` / `client_installer.main` 进程入口一条已随上面两个 cmd 入口销账）；
  - `src/internal/install/win/notmigrated.go`：**4 条**（图形安装向导的界面形态、提权重跑、
    `win_installer.build_setup` 的构建编排与命令体）—— 原"快捷方式"一条是**陈旧矛盾**已删
    （父层早在第十二批 V 轨就销了它：`internal/install/shortcut.go` + `ClientMakeShortcut` +
    闸门 `DEPLOYFIX_INSTALL_ALLOW_SHORTCUT`，判据 `acceptance/64`）；
    同文件另有一张 `NotNeededModules`（**7 条"Go 版不需要"**，不是欠账）——
    其中 `render_setup_spec` 那条原先注着"PerMonitorV2 DPI 清单仍然欠着"是**陈旧残留**：
    `internal/winres/winres.go:78-98 ManifestBytes()` 早已实现，
    守卫 `internal/winres/winres_test.go:95-106`；
  - `src/internal/clientshell/notmigrated.go`：**2 条**（真 pywebview 原生窗 / pystray 托盘）——
    ✅ **2026-10-08 三/二轮**：原"托盘菜单里的「导出诊断包」"一条已落地销账（第十七批 T4 轨：
    `internal/tray` 的 `Menu()` 三项 + `Actions.Diag` + `Shell.exportDiag` +
    `src/internal/cli/run_client.go::clientDiagExport` 生产闭包）；原"`cmd/deployfix` 无参数默认动作"
    一条也随第十七批 **T5 轨**销账 —— 它**从来不是缺口**：参考实现的 `cli/main.py:51` 是
    `no_args_is_help=True` 且**没有** `@app.callback`，"裸跑起壳"在 `__main__.py:36`
    （而 Python 版客户端 exe 的 PyInstaller 入口就是 `__main__.py`）；Go 侧把它拆成
    `src/cmd/deployfix`（控制台 CLI，无参数按冻结树打帮助，与参考树逐字节对平）+ 
    `src/cmd/deployfix-client`（`-H=windowsgui` 产品入口，`clientArgv` 无参数补 `client`）
    两条路承接。两处计数断言都**同时**翻了：
    `internal/clientshell/assembly_test.go:386` 与 `src/acceptance/44/main.go:790`
    （并新增 ⑥.4 双向判据：销账的条目不许回到表里）。
    容易看岔的是它第 ① 条
    "真 pywebview 原生窗"：它说的是**客户端壳里的那条路径**（`Webview.Available()` 回 false、
    降级链落到浏览器 / 打印 URL 档）；而**那个原生窗口本身已经用 Go 另做了一份** ——
    `src/internal/nativewindow`（WebView2，见 [`release/client-shell.md`](../release/client-shell.md)）。
    两者不是一回事，所以"表里有这条"与"Go 有原生窗"**同时成立**，不是不一致。
- **`go test -race ./...` 全量与性能对比表**（体积 / 冷启动 / 内存 / 并发 SSE）**仍未重测**
  —— 口径与脚本在 `_scratch/round_batch12/W/perf.sh`，留给"机器安静"时跑一次。
- **Python 侧遗留套件**（`tests/**`，测的是归档那份参考实现）：最近一次全量数字沿用历史口径，
  本轮**未重跑**；它**不再代表发行链的健康度**。

**值得读的一次历史快照**：`handoff/ARCHIVE/MIGRATION-GAPS.md`（2026-09-21 的写面缺口审计）
—— 里面写着"未迁"的绝大多数**早已落地**，读它要带这个前提。**现行口径只看
`handoff/CURRENT.md` 的「下一轮候选 / 在册老账」段。**

## 5. 怎么把 Python 参考实现拿回来

**只有三种场景需要它**（其余时候一行都不用敲）：

```bash
# 解包（默认解到仓库外 /tmp/deployfix-pyref-XXXXXX；会顺手把 venv 的 editable .pth 指过去）
bash python-reference/extract.sh /tmp/pyref
```

```bash
# 场景一：追查当年某个域是怎么算的 —— 读 src/testdata/golden/<域>/regen.py
# 场景二：重建某个冻结金标（该域行为要有意变更）
export DEPLOYFIX_REF=/tmp/pyref
python3 src/testdata/golden/<域>/regen.py --out-dir src/testdata/golden/<域>
python3 _scratch/round_src/make_snapshots.py        # ★ 重算指纹，diff 进提交
# 场景三：跑 Python 时代的测试
PYTHONPATH=/tmp/pyref pytest tests/ -q
```

**解析顺序**（Go 的 `src/internal/pyref/pyref.go` 与 Python 的 `python-reference/_ref.py` 同口径）：

1. 环境变量 `DEPLOYFIX_REF` —— 指到**包含 `deployfix/` 的那一层**（推荐），或直接指到 `deployfix/` 包目录；
2. `python-reference/src`（仓库内解包副本）；
3. `/tmp/deployfix-pyref-current/deployfix`（`extract.sh` 的约定落点）。

找不到时**两边都响亮回错/skip**并打印解包命令 —— 绝不静默当作通过。

> ⚠️ **参考实现与 Go 共用 `~/.deployfix`，不要同时跑两个引擎去写同一个数据目录**
> （会话库、项目登记表会互相覆盖）。要做互读/对账，先设一个临时数据目录
> （`DEPLOYFIX_HOME` 指到别处），或先拷一份副本再动。

## 6. 怎么验

**日常开发（Go，唯一实现）**：

```bash
cd src && go build ./...
cd src && go test ./... -count=1        # 含各域金标重放 + TestGoldenSnapshots（快照指纹）
cd src && gofmt -l . && go vet ./...    # 格式（输出必须为空）+ 静态
python3 _scratch/round_src/make_snapshots.py --check   # 只校验冻结快照指纹（SNAPSHOT_VERDICT=OK）
```

**真机验收**（独立面，**不在提交闸门里**，`DECISIONS` **D50**）：

```bash
bash /mnt/d/.new_project/_scratch/run_all_acceptance.sh            # 全量
ACCEPT_ONLY=<名> bash /mnt/d/.new_project/_scratch/run_all_acceptance.sh   # 只跑一个
powershell -NoProfile -ExecutionPolicy Bypass -File D:\.new_project\_scratch\round_acceptsweep\run_windows_accept.ps1 <名>  # Windows 原生（先跑上一条）
```

- **判读看 `_scratch/accept_sweep/results.tsv`，不看退出码** —— 每个程序自己打
  `ACCEPT_RESULT=PASS/FAIL`，脚本的退出码不表达"这一条到底过没过"；
- 验收里的**真网络 / 真 docker 闸门默认全关**。要"真出网"的证据，得**单独跑那一条程序**
  并显式开闸（`DEPLOYFIX_ACCEPT_ALLOW_NET` / `…_ALLOW_DOCKER`），同时写清"跑了什么、看到什么"（`D49`）。

> ⚠ **闸门脚本 `_scratch/verify_remote.sh` 还没跟上新布局**（2026-10-07 读文件核实，
> **本轮文档改动没有修改它** —— 它在仓库外的工作区 `_scratch/`）：它仍在跑已删除的
> `tests/test_go_golden.py`，并且循环里的 `testdata/golden/$dom/regen.py` 少了 `src/` 前缀
> ⇒ 闸门里"金标"那一档目前会红。**这一档请直接用上面那两条单独的命令判断**；
> 处置建议与逐条证据见 [golden-snapshots.md](golden-snapshots.md) §9。

## 7. 已知的坑（你会直接撞到的那种）

1. **`go` 命令写错目录**：忘了 `cd src` 会得到 `go: cannot find main module`（或更糟：静默地什么都没跑）。
   这是新布局下**最高频**的一脚。
2. **WSL 现在是 NAT 模式**（2026-09-22 自己切的，见 `D51`）：宿主上绑 `127.0.0.1` 的代理，
   **从 WSL 里连不上**，只能走 vEthernet 网关那一侧。NAT 下 WSL 里的 `127.0.0.1`
   指的是 WSL 自己，不是 Windows —— 探本机服务时别被这一点骗了。
3. **绝对不要改 WSL 的网络配置**（`/etc/resolv.conf`、`wsl --set-networking-mode`、
   `.wslconfig` 的网络段、代理环境变量、`iptables`/`netsh`/防火墙）—— 那会让宿主断网（`D49`）。
   反过来，**真** HTTPS、**真** ssh、**真**端口探测、**真** docker 本身是允许的。
4. **界面地址会把回环令牌放在查询串里**（`http://127.0.0.1:<端口>/?token=…`）。
   这是本地回环的**有意设计**（浏览器的 SSE 不能自定义请求头）。⇒ **那条 URL 别外传、别贴进工单**。
   它的副作用是：本机 `~/.deployfix/engine/engine.log` 会把整条 URL 记下来
   （**诊断包那一路已经加固**：`internal/diag` 的 `tokenQueryValueRe` 会把自由文本里
   `token=<≥8 位 hex>` 抹成 `token=***`，逐条登记在 `testdata/golden/diag/allowed_differences.json`）。
   同族的**有意差异**：**向导（Setup.exe）服务不接受 `?token=`**，
   只认 `Authorization` 头或同源 `HttpOnly` cookie（`D45` 的安全口径）。
5. **数据目录可以搬家**：设置页 / `storage` 那条链会把 `~/.deployfix` 整体复制到别的盘，
   而且**失败不动原数据**（先写目标；哪一步失败就把目标清掉，原目录一个字节没碰）——
   想换盘就放心用界面换，别手动 `mv`。
6. **归档目录别乱动**：`python-reference/**` 是"按需解包"的源，`dist/artifacts/**` 里的
   Python 时代产物按 `D52` 一个字节都不许改/删。要验证互读，用临时 `DEPLOYFIX_HOME`。

---

> 本页 2026-10-07 按"迁移已结束 + 新布局 + 金标换代"重写（对应 v0.56.85 / HEAD `a649fec`）。
> 上一版（2026-09-29，v0.56.75）的前提是"两个实现并存、要证明等价"—— 那个前提已经不成立，
> 所以本文不是改几个数字，而是换了立论。旧版里仍然有效的部分（验收三条命令、五个坑）逐条搬了过来。
