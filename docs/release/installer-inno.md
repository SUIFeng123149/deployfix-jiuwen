# Windows 原生安装向导（Inno Setup 6）

> 状态：**内容核对到 v0.56.188**（首次落地 v0.56.179；2026-12-16 删掉自研向导）｜文档地图：[README.md](../README.md)
> **一句话：Inno Setup 的向导壳 + 一个无界面的内层安装器 —— 安装动作一行不改。**
>
> **2026-12-16 起的老向导已删**：自研的本地回环 Web 面（`internal/setupgui`）连同它的页面 / 鉴权 /
> SSE / 单实例 / 弹框全部删除（用户原话：「原来老的 windows 的 setup 引导不要再留着了，现在只用
> innosetup，老的直接删掉」）。今天的 `DeployFix-Setup.exe` 只剩 `/S`、`--uninstall`、`--selftest`、
> `--dry-run` 四条无界面通路，是 Inno 的内层载荷；宿主三档降级链搬到 `internal/clientshell`（客户端壳仍在用），
> 安装动作搬到 `internal/setupinstall`。
>
> **维护（改动时看这段）**：
> - 构建入口 **`src/scripts/build-inno.sh`**；脚本 **`src/packaging/inno/deployfix.iss`**；语言文件 **`src/packaging/inno/ChineseSimplified.isl`**（社区简体中文，UTF-8）—— 三份都在本仓库里，不依赖工作区的 `_scratch/`；
> - 判据层仍是 `src/internal/install` + `src/internal/install/win`（`ClientInstall` / `PerformInstall` / `ClientUninstall` / `RegisterARP`）—— Inno **不是第二套安装逻辑**；
> - **v0.56.185 起：Inno 那版就是正式交付物** —— `dist/artifacts/deployfix-setup-windows-x86_64-<版本>.exe`
>   装的就是它（`dist/gobuild/deployfix-inno-windows-x86_64-<版本>.exe` 按标准名搬过去）；旧的自研
>   `DeployFix-Setup.exe` 不再作为交付物发布（它仍是 Inno 的**内层载荷**）；
> - winget 清单的静默开关因此是 **`/VERYSILENT`**（Inno 只认它）—— 由 `deployfix-win-installer manifest
>   --silent-switch /VERYSILENT` 生成；缺省 `/S` 那条口径留给内层自研 exe；
> - 与内层 `DeployFix-Setup.exe`（[client-install.md](client-install.md)）、原生 MSI（[installer-msi.md](installer-msi.md)）**三者并存**，不是替换；
> - 原生 MSI 的来历与取舍见 [installer-msi.md](installer-msi.md)。

---

## 0. 结论先说：为什么是 Inno，为什么只做壳

### 0.1 起因

用户 2026-12-03 原话：

> 「安装向导要改成直接使用 Inno Setup 这个成熟的轻量化安装程序，**但是安装向导原有的功能项和配置项一个都不能少**」

内层 `DeployFix-Setup.exe` 能装、能卸，但它（当时）是「一个自带网页向导的自解压程序」，不是**安装程序**：

| 能力 | 旧自研 exe（已删） | Inno Setup 6 | 原生 MSI（v0.56.177） |
|---|---|---|---|
| 欢迎 / 安装位置 / 任务 / 进度 / 完成**五页** | 自绘一页（三段卡片） | ✅ 原生的向导 | ❌ 只有进度条 |
| 语言选择（简体中文 / English） | ❌ | ✅ `[Languages]` | ❌ |
| `/VERYSILENT` `/SUPPRESSMSGBOXES` `/LOADINF` `/LOG` | 只有自定的 `/S` | ✅ Inno 标准语义 | ✅ `msiexec /qn /l*v` |
| 「应用和功能」里的那一项 | 内层写 HKCU ARP 一条 | ✅ Inno 自己登记（`{AppId}_is1`） | ✅ 按 `ProductCode` |
| 组件引用计数 / 事务回滚 | 自己写的「失败删目录」 | ✅ 失败退回上一页、装完可卸载 | ✅ Windows Installer 事务 |
| 组策略 / SCCM / Intune 分发 | ❌ 认不出 | 认 exe（`/VERYSILENT`） | ✅ 一等公民 |

⇒ 结论：**Inno 做「个人双击 + 小规模分发」这个档的向导**（轻、中文开箱即用、企业也认 `/VERYSILENT`），
MSI 继续服务「组策略 / Intune 那种要么认 MSI、要么别发」的场合；没有 Inno 环境时用 Inno 那个单文件 exe 本身（它自包含）。

### 0.2 为什么 Inno 只做壳（最重要的一条设计决定）

Inno **不重新实现**「铺文件 / 写清单 / 装后自检 / 失败回滚 / 停掉正在跑的妙手 / 登记 ARP / 铺引擎分发包 / 处理 Docker」，
它在 `PrepareToInstall` 里调载荷里的

```text
DeployFix-Setup.exe /S --root "<用户选的目录>" --no-shortcut [--with-docker|--no-docker]
```

也就是 [installer.md](installer.md) + [client-install.md](client-install.md) 描述的那套 `src/internal/install`。

三条理由（缺一条这个设计就不成立）：

1. **单一实现**：安装布局（`<root>/app/DeployFix/DeployFix.exe`、`install.json`、`uninstall.cmd`、`engine.zip`）
   是跨版本、跨交付方式（exe / MSI / Inno / winget / zip）的共同契约。抄第二份 = 两条判据必然分叉（`D29` / `D34`）。
2. **装后自检只有它能做**：`ClientInstall` 会用**装好的产物**在干净环境跑 `version` + `templates --json`，验不过回滚。
3. **卸载要删的不是 Inno 的文件**：`app/` 是 zip 摊开的、`install.json` 是运行时写的，Inno 从来没「拥有」过它们。

代价（诚实登记）：Inno 的进度条只有「准备安装 / 安装中」两段，**内层那 5–100% 的细分进度进不来**；
内层日志落 `%TEMP%\is-*.tmp\inner-install.log`，失败时安装器会把最后 12 行原样贴出来。

---

## 1. 产物与构建

### 1.1 产物

```text
dist/gobuild/deployfix-inno-windows-x86_64-<版本>.exe
```

> 落 `dist/gobuild/` 而不是 `dist/artifacts/`：`D52` ④ —— `dist/artifacts/` 里那份是 Python 版时代留下的交付备份，
> 用户明令保留；Go 侧开发产物一律走 `dist/gobuild/`。

### 1.2 构建（Windows 侧 Bash 里跑；需要 Inno Setup 6 已安装）

```bash
# 版本默认取 pyproject.toml；内层载荷默认取 dist/gobuild/DeployFix-Setup.exe
bash src/scripts/build-inno.sh

# 显式版本 / 显式内层载荷 / 显式引擎包
bash src/scripts/build-inno.sh 0.56.185
DEPLOYFIX_SETUP_EXE=dist/gobuild/DeployFix-Setup.exe bash src/scripts/build-inno.sh
DEPLOYFIX_ENGINE_ZIP=dist/gobuild/deployfix-engine-0.56.185.zip bash src/scripts/build-inno.sh

# Inno 不在默认路径时：
INNO_ISCC='/c/Program Files (x86)/Inno Setup 6/ISCC.exe' bash src/scripts/build-inno.sh
```

脚本的四步（**每一步都有判据，不许只看退出码**）：

| 步 | 做什么 | 判据 |
|---|---|---|
| ① | 摊载荷：`DeployFix-Setup.exe`、`deployfix.ico`、`deployfix-engine.zip` | 三个文件都在；缺引擎包只警告（装出来的安装根没有 `engine.zip`） |
| ② | 内层载荷自证 `DeployFix-Setup.exe --selftest --json` | 必须有 `payload.embedded` 且 `state=ok`（**肚子空了的 exe 装不动东西**）—— 脚本现在**卡这一条**，不是只看打印 |
| ③ | `ISCC` 编译 | 产物存在 + 体积合理（带引擎 ≈ 81 MB） |
| ④ | 静默装 / 静默卸（**真机验收**，见 §4） | 见 §4 那张表 |

### 1.2b 参赛版变体（`--variant jiuwen`，v0.56.187 起）

参赛版**不是另一个安装器**，是同一套脚本换一份 `.iss` + 三件启动器：

```bash
bash src/scripts/build-inno.sh                    # 普通版 → deployfix-inno-windows-x86_64-<版本>.exe
bash src/scripts/build-inno.sh --variant jiuwen   # 参赛版 → deployfix-inno-jiuwen-windows-x86_64-<版本>.exe
```

| 位置 | 作用 |
|---|---|
| `src/packaging/inno/deployfix-jiuwen.iss` | 变体脚本：换 `AppId`（`{3A7E1C94-2D58-4B61-8F03-5C9E2B7A4D18}`）、`AppName`（…参赛版）、`DefaultDirName`（`{localappdata}\DeployFix-Jiuwen`）、`UninstallFilesDir`（`{localappdata}\DeployFixInnoJiuwen`）、`OutputBaseFilename` |
| `src/packaging/inno/variant/DeployFix-Jiuwen.vbs` | 启动器：`Set env = shell.Environment("PROCESS")` + `env("DEPLOYFIX_HOME") = %LOCALAPPDATA%\DeployFix-Jiuwen-data` 后 `shell.Run` |
| `src/packaging/inno/variant/DeployFix-Jiuwen.cmd` | 同一个 `DEPLOYFIX_HOME` 的 CLI 入口 |
| `src/packaging/inno/variant/DeployFix-Jiuwen-Setup.cmd` | 给**内层** `DeployFix-Setup.exe` 设同一个 env 再调（`InnerExe()` 返回它） |

**为什么是「铺新文件」而不是「改写内层 `DeployFix.vbs`」**：内层 `install.json` 逐文件记 sha256，
`ClientStatus` 会比对（`src/internal/install/client.go:1194`）；一改写就成了「有 N 个文件与安装时不一致（用户改过？）」。

**为什么数据根放 `%LOCALAPPDATA%` 而不是安装根**：覆盖安装会 `RemoveAll` 整个安装根
（`src/internal/install/client.go:511`）；上一版把数据放 `{app}\data`，每次升级都丢。

> 变体只切 `.iss` 与产物名，**安装动作一处不另写** —— `InnerParams()` 与普通版逐字相同，
> 仍走 `/S --root "{app}" --no-shortcut [--with-docker|--no-docker]`。

### 1.3 工具链前提

- **Inno Setup 6**（本机实测 6.7.4）：`C:\Program Files (x86)\Inno Setup 6\ISCC.exe`；
- **简体中文语言文件**：Inno 6 自带 `Languages/` 里**没有**中文，用社区维护的
  `ChineseSimplified.isl`（`src/packaging/inno/ChineseSimplified.isl`，21 KB，UTF-8，`LanguageID=$0804`）。
- **内层载荷一键编**：`bash src/scripts/build-setup.sh`（v0.56.187 新增，等价于下面的手写链条，产出
  `dist/gobuild/DeployFix-Setup.exe` + `deployfix-setup-linux`，成功打 `BUILD_SETUP_OK`）。
  它是为了替掉 `_scratch/build_setup_release.sh` —— 那份把 `REPO` 写死成另一个仓库（`/mnt/d/.new_project/deployfix`），
  在 `D:\deployfix-jiuwen` 里直接跑会用错源码树。
- **载荷链条**（本仓库里没有 `_scratch/build_setup_release.sh`，按这条顺序自己编）：
  `go build ./cmd/deployfix-client`（windows）→ 打成 `DeployFix/DeployFix.exe` 一层 zip →
  编 `cmd/deployfix-setup`（把客户端 zip + 引擎 zip 拷进 `payload/` 再编，编完清掉）→ 再跑 `build-inno.sh`。
  没有引擎 zip 也能编，只是安装根里不会有 `engine.zip`。

---

## 2. 脚本结构与「一个都不能少」的功能项

### 2.1 时序（踩过两次才定下来）

```text
欢迎页 → 许可/信息 → 安装位置 → 开始菜单 → 附加任务 → 准备安装
                                                     ↓
                                     PrepareToInstall：ExtractTemporaryFile + 跑内层 /S
                                                     ↓ 失败 ⇒ 退回错误页（可回上一步改目录）
                                        装文件（Inno 自己的 [Files] 只有 dontcopy 的载荷）
                                                     ↓
                                  [Icons] 建开始菜单 / 桌面 → [Run] 自动打开 → 完成页
```

**为什么是 `PrepareToInstall`**（两次实测换来的）：

| 放哪 | 结果 |
|---|---|
| `ssPostInstall` + `RaiseException` | `Runtime error (at 5:802)` —— 用户看到的是脚本错误，不是「安装失败」，也没有退回上一步的入口 |
| `ssInstall` | `{tmp}` 里的 `[Files]` 还没摊开（`dontcopy` 的文件要在 `PrepareToInstall` 之后才在） |
| **`PrepareToInstall` + 返回一句人话** | ✅ 停在 Inno 自己的错误页，可退回上一步换目录 |

### 2.2 功能项 / 配置项清单（对照自研向导逐条）

| # | 自研向导（历史；2026-12-16 已删） | Inno 版落点 | 备注 |
|---|---|---|---|
| 1 | 安装位置（可改，含「浏览…」） | `[Setup] DefaultDirName` + 目录页 | Inno 自带浏览按钮 |
| 2 | 默认位置 = `%LOCALAPPDATA%\DeployFix`（`install.ClientDefaultRoot`） | `DefaultDirName={localappdata}\DeployFix` | 同一个落点 |
| 3 | 桌面快捷方式（默认勾） | `[Tasks] desktopicon` + `[Icons] {autodesktop}` | 指向 `DeployFix.vbs`（不闪黑框） |
| 4 | 安装完成后自动打开（默认勾） | `[Tasks] openafter` + `[Run] ... Check: InstalledOK` | **装失败不会弹应用** |
| 5 | 启动 Docker 并等它就绪（Docker 未起时默认勾） | `[Tasks] dockeryes` → 内层 `--with-docker` | 不勾 ⇒ `--no-docker`（显式，日志可读） |
| 6 | 装 Docker Desktop（需要管理员） | **不做**：内层 `--with-docker` 走的是「已装 ⇒ 启动并等就绪」，装 Desktop 仍走「管理员身份重跑」那条指引 | 与自研向导同一条边界（提权永不代跑，`D4`） |
| 7 | 「以管理员身份重跑」+ 可复制命令 | **已随向导一起删**（2026-12-16）；要装 Docker Desktop 就手动右键以管理员运行 | 见 §5 已知边界 |
| 8 | 进度条 + 实时日志 | Inno 进度页（两段）；内层日志进 `inner-install.log`，失败时贴最后 12 行 | 见 §0.2 的代价 |
| 9 | 完成卡 + Docker 子结果（「Docker 没起来：…」） | 内层返回码 + 内层日志；Docker 结果在 `inner-install.log` 里 | 见 §5 |
| 10 | 登记「应用和功能」 | Inno 自己登记 `{AppId}_is1`；内层那条 HKCU ARP 被**装完清掉** | 见 §5「两条 ARP」 |
| 11 | 引擎分发包铺到安装根（`<root>\engine.zip`） | 构建时把 `deployfix-engine-<版本>.zip` 一起打包，`ExtractTemporaryFile` 摊到内层 exe 旁边 ⇒ 内层 `BundledEngineZip` 找得到 | **不这么做的话安装根里没有 `engine.zip`**（实测） |
| 12 | 卸载（保留数据目录） | `[UninstallRun] DeployFix.exe uninstall-client --root {app}` + `[UninstallDelete]` | 数据目录 `~/.deployfix` 保留 |
| 13 | 覆盖安装（先停掉正在跑的妙手） | 内层 `StopRunning`（`win.StopRunningClient`） | `[Setup] CloseApplications=no`，避免两处打架 |
| 14 | 免管理员 | `PrivilegesRequired=lowest` | 与 exe / MSI 同一条 |
| 15 | 中文文案 | `[Languages] chinesesimplified` | Inno 6 自带语言表里没有中文 |
| 16 | 静默安装（winget / 企业） | `/VERYSILENT /SUPPRESSMSGBOXES /NORESTART` | Inno 标准 |

**刻意没搬过来的两项**（都不是「漏做」，是边界）：

- **「以管理员身份重跑」按钮**：它属于自研向导的 Docker 引导页，Inno 的任务页没有「装 Docker Desktop」这一档 ⇒ 按钮没有意义；
  需要装 Docker Desktop 时手动右键以管理员运行（旧向导的 `--elevate-command` 已于 2026-12-16 删除）。
- **Docker 子结果的完成卡**：Inno 的完成页文案是标准件，改它要重写 `[Messages]` 一整段；
  内层日志里那条 `Docker：…` 仍然在（见 §4 的验收输出）。

---

## 3. 与内层 exe / MSI 的关系

```text
DeployFix-Setup.exe          ← 单文件、**无界面**、`/S` 静默；就是 Inno 的**内层载荷**
deployfix-inno-…exe          ← Inno 向导壳（本文）：五页向导 + 语言 + /VERYSILENT，动作调上面那个
deployfix-msi-…msi           ← WiX 7 的 MSI（installer-msi.md）：组策略 / Intune 用
```

三者**安装结果一致**（都落在 `ClientInstall` 的那套布局上，都有 `install.json` 与 `uninstall.cmd`）——
因为它们最终都调用同一份 `src/internal/install`。

---

## 4. 真机验收（v0.56.179 实测记录）

| 判据 | 命令 | 结果 |
|---|---|---|
| 构建 | `bash src/scripts/build-inno.sh 0.56.185` | ✅ 88 MB，`payload.embedded = ok`（客户端 15.7 MB + 引擎 30.8 MB）—— **v0.56.185 在本仓库重新编的那一轮** |
| 静默装 | `…inno….exe /VERYSILENT /SUPPRESSMSGBOXES /NORESTART /DIR="D:\tmp_inno_b\DeployFix" /LOG=…` | ✅ rc 0；`DeployFix.vbs` / `DeployFix.cmd` / `README.txt` / `app\DeployFix\DeployFix.exe` / `install.json` / `install.log` / `uninstall.cmd` / **`engine.zip`（28.6 MB）** |
| 装出来的产物能跑 | `<root>\app\DeployFix\DeployFix.exe version` | ✅ `妙手（DeployFix）v0.56.179` |
| 装后自检 | 内层自己跑 `templates --json` | ✅ 通过（不过就回滚，见 `ClientInstall`） |
| 开始菜单 / 桌面 | `%APPDATA%\…\Programs\妙手（DeployFix）\` + 桌面 | ✅ 两条 `.lnk`，指向 `wscript.exe "<root>\DeployFix.vbs"` |
| ARP | `HKCU\…\Uninstall\{8F2C6D41-…}_is1` | ✅ Inno 那条在，内层那条 `…\Uninstall\DeployFix` 被清掉（不会看到两个妙手） |
| 静默卸 | `%LOCALAPPDATA%\DeployFixInno\unins000.exe /VERYSILENT` | ✅ rc 0；安装根清空、开始菜单目录删除、ARP 两条都没了 |
| 连装连卸两轮 | 同一份包反复装 / 卸 | ✅ 两轮都 rc 0，第二轮装出来的版本号与卸载后残留都是干净的 |
| 边界 | 自定义安装根太浅（如 `D:\DeployFix`） | ⚠ 内层回「安装根目录过浅」⇒ Inno 停在错误页并把这句贴出来（这正是 `PrepareToInstall` 的价值） |

> 上面那轮验收**用的是临时安装根**（`D:\tmp_inno_*`），装完即卸 —— 没碰用户的真安装目录（`D52`）。

**v0.56.185 在本仓库重新编 / 重验的那一轮（2026-12-07）**：

| 判据 | 命令 | 结果 |
|---|---|---|
| 构建 | `bash src/scripts/build-inno.sh 0.56.185` | ✅ 92,581,377 字节（88 MB）；`payload.embedded = ok` |
| 静默装 | `…inno…0.56.185.exe /VERYSILENT /SUPPRESSMSGBOXES /NORESTART /DIR="D:\tmp_inno_verify\DeployFix" /LOG=…` | ✅ rc 0；`DeployFix.vbs` / `DeployFix.cmd` / `README.txt` / `app\DeployFix\DeployFix.exe` / `install.json` / `install.log` / `uninstall.cmd` / `engine.zip`（32,314,458 字节）都在 |
| 装出来的产物能跑 | `<root>\app\DeployFix\DeployFix.exe version` | ✅ `妙手（DeployFix）v0.56.185` |
| 静默卸 | `%LOCALAPPDATA%\DeployFixInno\unins000.exe /VERYSILENT` | ✅ rc 0；安装根与 `DeployFixInno` 目录都没了，ARP 里没有任何 `DeployFix` 项 |

---

## 5. 已知边界（如实登记，不是待办）

1. **ARP 会短暂出现两条**：Inno 自己一条（`{AppId}_is1`）、内层 `install-client` 一条（`…\Uninstall\DeployFix`）；
   装完与卸载后各清一次旧的那一条（`RemoveLegacyArp`）。**但应用内更新**（`update --from`）会把内层那条重新写回来 ⇒
   更新之后又看到两条。这与 MSI 那份（[installer-msi.md](installer-msi.md) §7）是同一个已知边界。
2. **没有「以管理员身份重跑」按钮**：需要装 Docker Desktop 时手动右键以管理员运行（旧向导的 `--elevate-command` 已删）。
3. **进度只有两段**：内层 5–100% 的细粒度进度进不了 Inno 的进度页。
4. **`PrepareToInstall` 里跑内层 = 安装阶段没有 Inno 的取消按钮**：Inno 的「取消」在拷文件阶段才生效；
   内层那 10 秒左右请等它跑完（异常时它会自己回滚）。
5. **不做 `/f` 修复语义**：与 MSI 那份一样 ——「修」等于「重装」。

6. **同一个 `AppId` 的多次安装共用一个卸载器，卸载器只记得最后一次写进去的路径**（2026-12-16 用真机踩出来的）：
   `UninstallFilesDir` 下的 `unins000.dat` 是**追加**语义。把新包装到 `D:\tmp\...` 验证时，
   Inno 会打印 `Will append to existing uninstall log: …\DeployFixInno\unins000.dat` 并继续用**上次那条 ARP 的安装根**；
   此时跑卸载，删掉的是**上一次的真实安装**，不是这次的临时根。
   验证安装要么换 `AppId`（这正是参赛版 `--variant` 存在的另一个理由），要么先确认没有同 `AppId` 的既有安装。
6. **卸载残留过一次 `app\DeployFix\DeployFix.exe`**（文件锁 / 杀软扫描时的竞争）：内层 `uninstall-client` 在
   *自己正从安装根里跑* 时会跳过自己那一份，指望 Inno 的 `[UninstallDelete]` 补刀。现在 `CurUninstallStepChanged`
   的 `usPostUninstall` 里再 `DelTree({app})` 兜一次（幂等）；两轮连装连卸实测干净。真要彻底避免，得让卸载器
   从安装根之外跑（`UninstallFilesDir` 已经把 `unins000.exe` 挪到 `%LOCALAPPDATA%\DeployFixInno`，残留只在
   内层那一段竞争里出现）。

---

## 6. 故障排查

| 现象 | 原因 / 做法 |
|---|---|
| `Error on line N: Unknown preprocessor directive` | `.iss` 里 `[Code]` 段的一行**以 `#` 开头**会被当成预处理指令 —— 换行位置或改用 `Chr(13)+Chr(10)` |
| `Column N: Syntax error`（指向注释块） | Pascal 注释 `{ … }` 里的 `{app}` / `{tmp}` 会被当成常量展开 ⇒ 改用 `//` 行注释 |
| 装完 `Runtime error (at 5:802)` | 内层安装在 `ssPostInstall` 抛异常了 —— 挪到 `PrepareToInstall` 并**返回字符串**（见 §2.1） |
| 安装根里没有 `engine.zip` | 构建时没给引擎包（`src/scripts/build-inno.sh` 会警告），或内层 exe 旁边没有 `deployfix-engine.zip` |
| 「应用和功能」里两个妙手 | 见 §5 第 1 条（更新会写回内层那条） |
| 中文显示成方块/问号 | `ChineseSimplified.isl` 不是 UTF-8，或 ISCC 用了 `/` 以外的编码参数 |
| `Error on line N … 'BEGIN' expected` | `[Code]` 段里以 `;` 开头的行会被当成代码（Pascal 注释只有 `//` 和花括号那一对） |
| 装了临时根、卸的却是旧安装 | 见 §5 第 6 条（同一 `AppId` 共用一个 `unins000.dat`） |
| 变体包编出来仍是普通版 | `build-inno.sh` 要看 `--variant jiuwen`；脚本会在缺 `variant/` 三件时直接断言失败 |
