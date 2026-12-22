# 客户端打包：从源码到「妙手.exe」

> 状态：**内容核对到 v0.56.85**（首次落地 v0.16.0）｜文档地图：[README.md](../README.md)
> ⚠ **2026-10-13 补记**：`dist/artifacts/` 的实况（§2）、prune 口径（§2.1）与已知限制（§7）
> 已按 v0.56.90 / v0.56.91 / v0.56.93 三轮正式档更新 —— **未做全页逐条重核**，页眉版本号照实保留。
> **一句话：从源码到四件产物（引擎包 / Windows 客户端 zip / Linux 客户端 zip / Setup.exe）的打包链 —— 全是 Go 交叉编译。**
>
> **维护（改动时看这段）**：
> - ⚠ **产物名字与路径的唯一实现 = `src/internal/artifacts`**（`ArtifactName` / `ArtifactPath` / `BuildPath`）；§1/§2 的标准仍现行；
> - 界面单一事实来源 = `src/internal/webstatic/constants.go` 的 `SourceRelativePath`；
> - ✅ **`build_engine_release.sh` 与 `build_client_release.sh` 已跟上 2026-10-07 的布局变更**（`MODROOT=$REPO/src` + `cd "$MODROOT"`）：直接跑就能出包，落 `dist/gobuild/`；§3 仍保留等价手工命令（脚本坏了时有退路）；
> - 壳本身见 [client-shell.md](client-shell.md)；装与更新见 [client-install.md](client-install.md) / [release.md](release.md)。

---

## 目录

1. 三种产物，别搞混 ｜ 2. 产物命名与目录标准（含「构建分两档」）
3. 构建（Go） ｜ 4. 包内那一层与装完那一层，是两件事
5. 数据文件（界面 / 模板 / 服务定义） ｜ 6. 冒烟（构建完必须跑真产物） ｜ 7. 已知限制

## 1. 三种产物，别搞混

| | 客户端产物（`client`） | Setup.exe（`setup`） | 引擎分发包（`engine`） |
|---|---|---|---|
| 产物 | `deployfix-client-<平台>-<架构>-<版本>.zip` | `deployfix-setup-windows-x86_64-<版本>.exe` | `deployfix-engine-<版本>.zip` |
| 里面是什么 | **一个 `DeployFix/DeployFix.exe`**（Go 单文件；`_internal/` 那一层已不存在） | `go:embed` 的真载荷（客户端 zip + 引擎 zip）+ 图标资源段 | `bundle.json` + `DeployFix` + `DeployFix.exe` |
| 目标机要有 Python 吗 | **不要** | **不要** | **不要** |
| 谁消费 | 安装器 / 更新器 / `install-client` | 用户双击 | 远程首推引擎 / 安装器内嵌 |

> **客户端 zip 实际上有两份**（`build_client_release.sh` 同一次编出）：Windows 的
> `deployfix-client-windows-x86_64-<版本>.zip` 与 Linux 孪生
> `deployfix-client-linux-x86_64-<版本>.zip`（条目 `DeployFix/DeployFix`）。
> 上表第 1 列是按平台展开的同一类产物，命名规则见 §2。

**引擎包与平台无关**（名字里不带平台/架构）：它**同时**带 `linux-x86_64` + `windows-x86_64` 两份二进制
（`D56` ⑦ 只带这两个；别的 OS/架构**响亮回错**并点名包里带了哪些平台）。

## 2. 产物命名与目录标准

- **规则只有一条、实现只有一处**：**`src/internal/artifacts`** 的
  `ArtifactName(kind, version, platform, ext)` / `ArtifactPath(...)` / `BuildPath(...)`
  （行为等价迁移自参考实现的 `artifacts.py`；Python 那份按 `D52` 留档不动）。

```text
deployfix-<kind>-<platform>-<arch>-<version>[.<ext>]
```

| 片段 | 取值 | 例子 |
|---|---|---|
| `kind` | `client` / `setup` / `engine` | `client` |
| `platform` | `windows` / `linux` / `macos` | `linux` |
| `arch` | `x86_64` / `arm64` | `x86_64` |
| `version` | 与 `pyproject.toml` 一致，**必填**（没有"无版本"的产物） | `0.56.85` |

> ⚠ **`arch` 这一格留在标准里、但 `ArtifactName` 不收它**（见下面的有意差异①）——
> 现在的产物名里**没有 arch 段**，实测就是 `deployfix-client-windows-x86_64-<版本>.zip`
> 这种形状（`x86_64` 来自 `platform` 那一段的 `PlatformKey`，不是独立的 arch 参数）。

与 Python 的两处**有意差异**（写在 `src/internal/artifacts/artifacts.go` 的文件头里，别当成 bug）：
① `ArtifactName` **没有 arch 参数**（Python 侧的 `arch=` 从来没用过），所以名字里也不加 arch；
② "当前平台"取自 `runtime.GOOS/GOARCH`（Python 用 `platform.system()/machine()`），归一后两者同值。

- **引擎分发包不带平台**：`deployfix-engine-<版本>.zip`；
- **两个目录**（`internal/artifacts/artifacts.go` 的两个常量 `ArtifactsDir` / `BuildDir`，
  外加 `D52` ④ 给 Go 侧单独留的开发产物目录）：
  **交付物** `dist/artifacts/`（能直接给人下载的 + `release/`/`apt/`/`winget` 清单目录）、
  **中间产物** `dist/build/`（构建期临时树，不进发布）、
  **Go 侧开发产物** `dist/gobuild/`（`D52` ④：Go 侧构建**默认**落这里，绝不写进 `dist/artifacts/`）；
  > 现场实况（**2026-10-13 v0.56.93 正式档之后**）：`dist/artifacts/` 里是**清一色的 0.56.93 六件**（v0.56.90 是 Linux 两件首次进正式档，v0.56.91 是界面重设计那版，v0.56.93 是删入口那版）
  > （引擎 zip / Windows 客户端 zip / Linux 客户端 zip / Go 单文件安装器 / `.deb` / AppImage）
  > + `release/`（含 `versions.json`）`apt/` `winget/`，共 **15 个文件**；
  > `dist/gobuild/` 里是开发产物（含六个构建机工具）；`dist/build/` **当前不存在**（随时可删）。
  > > **2026-10-08 那次的实况**（历史）：`…0.56.55.{deb,AppImage}`（Python 时代那一对）
  > > + 0.56.61 的四件 Go 交付物 —— 那两份 Python 产物已由 2026-10-13 的 prune 删掉，
  > > 备份在仓库外 `python-backup-0.56.61/`（`D52`）。
- 平台词表统一 `windows|linux|macos` + `x86_64|arm64`：`darwin` 归一成 `macos`、`aarch64`
  归一成 `arm64`。**老键仍然认**（`PlatformAliases` + `PlatformCandidates` 的别名回退）——
  已经装出去的客户端 `install.json` 里写的是 `darwin-arm64` 这类旧词，改名不能把它们变成"更新不了"；
- 唯一例外是 `.deb`：**文件名**走我们的词表（…`-linux-x86_64-0.56.93.deb`），
  **包内部的 `Architecture:`** 仍然是 Debian 的 `amd64`（那是 dpkg 的规范，不是我们的）；
- **装完之后的名字是另一套合同**：一键安装器把肚里的引擎包铺到安装根时仍然叫
  `<安装根>\engine.zip`（界面「首次推送引擎」与 `/api/v1/remote/bundle` 就认这个名字），
  引擎分发包自己的交付物名只在"分发/下载"这一侧成立。

### 2.1 构建分两档（用户 2026-09-18 定：中间版本不发行）

- **默认档（每轮收尾）**：产物落 **`dist/gobuild/`**，用这份做真机验收；**不碰 `dist/artifacts/`**；
- **正式档（用户点名"正式构建/出包/发行"）**：按标准名落 `dist/artifacts/`，加渠道与装机，
  最后做覆盖式清理。

> ⚠ **`dist/artifacts/` 曾是 Python 版那份保留备份**（`D52`，用户 2026-09-22 明令「python版的产物不要动」）：
> **2026-10-13 v0.56.90 正式档之前**，里面躺的是 **0.56.55 的 `.deb` / `.AppImage`** 与
> **0.56.61 的 Go 四件**。那次正式档按 `D52` 先把整棵目录备份到仓库外
> `python-backup-0.56.61/`（20 文件 / 476M + `BACKUP-MANIFEST.json`，**不许删**），
> 之后才写新产物并跑覆盖式清理 ⇒ 现在里面全是 Go 路的当前版本（v0.56.90 → v0.56.91 → v0.56.93 三轮），**Python 版那两份只在仓库外备份里**。
> 正式档**只做用户点名的那一次**；`_scratch/prune_artifacts.py`（覆盖式清理）默认**不执行**。

**只留当前版本**（正式档的最后一步）：产物名带版本号 ⇒ 每次正式构建都会**新增**文件，
所以 `dist/artifacts/` 全树（含 `release/` 副本、`apt/pool/` 里的旧 deb、`winget/`）只保留
**当前版本**。
> ⚠ **`D71` ③ 那条"窄口径"已经作废（2026-10-13 v0.56.90）**：它当时要求 prune **放过**
> `*.deb` / `*.AppImage` / `apt/**` / `versions.json.*.bak`，理由是那两件**由冻结的 Python 树编**、
> 只能产出 0.56.55，删了就再也做不出来。现在 `.deb` / AppImage 已是 **Go 路产物**
> （`_scratch/build_linux_packages.sh`，见 `D71` ② 的关闭），能随时重出当前版本 ⇒
> **prune 恢复全口径**，`_scratch/prune_artifacts.py` 一条规则跑到底：**文件名里出现 `X.Y.Z`
> 且不是当前版本就删**（无版本号的清单文件不动）。v0.56.90 那次实跑即按此删掉了
> 0.56.55 的两个 Linux 包（`D52` 的备份已在仓库外）。`_scratch/round_p4/prune_v05661.py`
> 只在**读历史**时才是那轮的实现，**不要再照它跑**。

```bash
python D:\.new_project\_scratch\prune_artifacts.py <版本>            # 真删（默认档不要跑）
python D:\.new_project\_scratch\prune_artifacts.py <版本> --dry-run  # 只报告
```

## 3. 构建（Go）

**在 WSL 里编**（`_scratch/goenv.sh` 备工具链）；脚本各管一件事，
**产物都落 `dist/gobuild/`**（`D52` ④）：

```bash
WS=/mnt/d/.new_project
REPO=$WS/deployfix

# ① 引擎包（--verify = 真起一次 / 真停一次，临时 DEPLOYFIX_HOME，过了才回填 bundle.json.verified）
bash $WS/_scratch/round_batch16/blockD/build_engine_release.sh --verify

# ② 客户端（Windows zip + Linux 孪生；Windows 那份带 -H=windowsgui）
bash $WS/_scratch/round_batch16/blockD/build_client_release.sh

# ③ 安装器（真载荷：本轮客户端 zip + 本轮引擎 zip；-H=windowsgui + 图标资源段）
DEPLOYFIX_CLIENT_ZIP=$REPO/dist/gobuild/deployfix-client-windows-x86_64-<版本>.zip \
DEPLOYFIX_ENGINE_ZIP=$REPO/dist/gobuild/deployfix-engine-<版本>.zip \
  bash $WS/_scratch/build_setup_release.sh

# ④ 一把梭（默认档三件一次编完；另有"把 Windows 客户端 exe 摊出来给真机探针"这一步）
bash $WS/_scratch/round_p3/build_products_p3b.sh
```

> ✅ **①② 两支脚本已于 2026-10-08 跟上布局变更**（都显式定义 `MODROOT=$REPO/src` 并 `cd "$MODROOT"`），
> 上面三条命令**直接可跑**。下面这段手工命令是**退路**（脚本坏了 / 想只编一份时用）：
> 2026-10-07 起 Go 模块根在 `src/`（`src/go.mod`，模块路径 `deployfix/src`），
> `cd "$REPO"` 再 `go build … ./cmd/…` 会报 `go: cannot find main module` ——
> **`cd src` 是唯一实质差别**：
>
> ```bash
> source $WS/_scratch/goenv.sh
> cd $REPO/src && go run ./scripts/mkwinres
> VER=$(sed -n 's/^version *= *"\(.*\)"/\1/p' $REPO/pyproject.toml | head -1)
> # Windows 客户端（和 build_client_release.sh ① 同一份 ldflags）
> GOOS=windows GOARCH=amd64 go build -trimpath \
>   -ldflags "-H=windowsgui -X main.version=$VER" -o /tmp/DeployFix.exe ./cmd/deployfix-client
> # 引擎包的两份二进制（控制台子系统，**不带** -H=windowsgui）
> GOOS=linux   GOARCH=amd64 go build -trimpath -ldflags "-X main.version=$VER" -o /tmp/DeployFix     ./cmd/deployfix-client
> GOOS=windows GOARCH=amd64 go build -trimpath -ldflags "-X main.version=$VER" -o /tmp/DeployFix.exe ./cmd/deployfix-client
> ```

脚本自带的**自证**（别跳过）：`go run ./scripts/mkwinres` 重生成图标资源段 →
`pe_rsrc_check.py` 验 PE 数据目录第 3 项 + `RT_ICON`/`RT_GROUP_ICON` → 打印内嵌 exe 的
PE 子系统（`2` = GUI）；`build_setup_release.sh` 还会**先验载荷布局**
（客户端 zip 的条目必须**恰好**是 `DeployFix/DeployFix.exe`），编完即清 `payload/` 里的 zip。

> **哪一条脚本带哪一步**（现场核对，别混）：`mkwinres` 与 `pe_rsrc_check.py` 在
> **`build_client_release.sh`（L50–65）** 与 **`build_setup_release.sh`（L86–94）** 里；
> **`build_engine_release.sh` 不带这两步**（它只编两份二进制 + 打 zip + 可选 `--verify`）——
> 引擎包里那份 `DeployFix.exe` 是**控制台子系统**，本来就不需要图标资源段与 GUI 子系统判据。

**引擎包内的两份二进制必须叫 `DeployFix` / `DeployFix.exe`**（`D56` ③）：`engine stop` 的
**pid 复用防护**按 cmdline 里的 `deployfix` 认人，叫 `engine` 会"装上停不掉、端口还留着"
（`acceptance/67` ④ 一手实测）。

## 4. 包内那一层与装完那一层，是两件事

| | 是哪一层 | 为什么 |
|---|---|---|
| **zip 里** | `DeployFix/DeployFix.exe`（**一层**） | **更新器**认这一层（`release.FindArtifactExe` 候选第一项；兜底的 `filepath.Glob` 里 `**` 只当一层），**安装器**走 `install.FindPayload` → `locateExe` |
| **装完之后** | `<root>/app/DeployFix/DeployFix.exe` | ARP 卸载串、延迟替换脚本的 `IMAGENAME eq DeployFix.exe`、启动器全按它算 |

把 zip 打成两层（`app/DeployFix/…`）会让更新那条路**找不到 exe**，回
「更新包里没有可执行文件（不像客户端产物）」——`build_setup_release.sh` 的载荷形态守卫
就是让这种包在**编安装器这一步**就红（`D55` ②）。

## 5. 数据文件（界面 / 模板 / 服务定义）

⚠ **界面源码的单一事实来源是 Go 那份**：**`src/internal/webstatic/static/index.html`**
（引擎 `go:embed` 的就是它，`src/internal/webstatic/webstatic.go` 的
`//go:embed static/index.html static/favicon.ico`；`DECISIONS` `D66`）。
Python 那份 `web/static/index.html` 只作**历史留档**（现在只在归档的 `python-reference/` 里），
8 份 pytest 界面守卫与 `acceptance/38` 都改读 Go 那份了
（`tests/test_ui_source_of_truth.py` 钉着这条锚点；
`internal/webstatic/constants.go` 的 `SourceRelativePath = "internal/webstatic/static/index.html"`
就是那条锚点的机器可读形态）。

同样进包的还有这些 `go:embed` 的**数据文件**（全树现场清单）：
`internal/intake/templates/*.toml`、`internal/services/{versions,toolchains,container_backends}.toml`、
`internal/config/default_config.toml`、`internal/kb/known/issues.json`、
`internal/llm/prompts/*.txt`、`internal/settings/catalog.json`、
`internal/webstatic/static/index.html`
—— **不是**靠"遍历源码树"（那是 PyInstaller 时代的做法，见归档）。
判据：`acceptance/38` ④.9 要求 `GET /` 回的字节与**界面源**逐字节相同
（它同时核 ④.7 字节数 == `webstatic.IndexBytes`、④.8 sha256 == `webstatic.IndexSHA256`）。

## 6. 冒烟：构建完必须跑真产物

| 检查 | 证明什么 | 在哪 |
|---|---|---|
| `DeployFix version` | 产物能启动 | `build_engine_release.sh --verify` |
| `engine start` → `/api/v1/health` == 200 → `engine stop` 后端口不再应答 | **起得来 且 停得掉**（过了才回填 `bundle.json.verified`） | 同上（临时 `DEPLOYFIX_HOME`） |
| Windows 客户端 zip 里内嵌 exe 的 PE 子系统 == 2（GUI） | 双击不弹黑框 | `build_client_release.sh` ④ |
| `<setup> --selftest` 的 `payload.embedded` == `ok` | 肚子里真有安装包（`warn` = 双击"响亮回 2 却看不见"） | `D54` 判据五条之一；`acceptance/66` ⑥ |

## 7. 已知限制

- **Python 产物仍只能目标平台本机构建**（PyInstaller 不交叉编译）——这条对**在册未 Go 化的
  `.deb` / AppImage** 那两件仍然成立；
  **Go 侧可以交叉编**：四条发行链脚本用的都是 `GOOS=windows|linux GOARCH=amd64 go build -trimpath`
  （`CGO_ENABLED` 保持默认即可 —— 唯一的原生依赖 `modernc.org/sqlite` 是纯 Go、`go-webview2` 也是零 cgo），
  这也是两平台产物能在同一台 WSL 上编出来的原因。**macOS 产物至今没有构建过**。
- **未签名**：交付物会被 SmartScreen 拦一次（ADR-8b，见 [client-shell.md](client-shell.md) §6）。
- **icon 资源段要重生成**：`assets/deployfix.ico` 改了不跑 `go run ./scripts/mkwinres`
  ⇒ 编出来的 exe 还用旧图标（`internal/winres` 有 drift 守卫会在测试里红）。
  ⚠ 这一步目前只在 `build_client_release.sh` 与 `build_setup_release.sh` 里 ——
  **`build_engine_release.sh` 不跑它**（引擎包里的 exe 是控制台子系统，不带资源段判据）。
- **`.deb` / AppImage 的打包器 2026-10-08 已 Go 化**（`src/internal/install/linux/main.go::RunMain`
  + 入口 `deployfix-linux-package`；原 `python -m deployfix.linux_package`）；
  2026-10-11 v0.56.87 真出过包（`.deb` 与 AppImage 都在 WSL 里真构建成功并在真机核过，
  详见 [client-install.md](client-install.md) §5 与 roadmap v0.56.87 行）；
  ✅ **2026-10-13 v0.56.90 起每轮正式档都带它们进 `dist/artifacts/`（最新一轮 v0.56.93）** —— `D71` ② **关闭**。
  可复用生产者 `bash _scratch/build_linux_packages.sh`（缺省输出 `_scratch/build/linux_packages/<版本>/`，
  **不碰 `dist/artifacts/`**）；`dist/artifacts/` 里那两份 Python 时代的 0.56.55
  已随 prune 删除、备份在仓库外 `python-backup-0.56.61/`（`D52`）。
  真出包才暴露的两个缺陷已修：`.deb` 里 `/usr/bin/deployfix` 落成 0644
  （装完敲 `deployfix` = `Permission denied`）、AppImage runtime 钉在**上游可变标签**
  `continuous` 上导致哈希必漂（已改钉不可变 tag `20251108`）。
- **发布仍是手工**：没有 CI 矩阵与自动上传。
