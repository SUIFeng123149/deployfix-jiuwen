# 客户端安装（v0.18.0 起；v0.37.0 加了"一个文件装完"的 Setup.exe + winget）

> 状态：**内容核对到 v0.56.85**（首次落地 v0.18.0；2026-12-04 补 §2 的「覆盖安装会删掉什么」，未全页重核）｜文档地图：[README.md](../README.md)
> ⚠ **2026-10-13 补记**：§5 的「Linux `.deb` / AppImage」一段已按 v0.56.90 / v0.56.91 / v0.56.93 订正
> （两件已进 `dist/artifacts/`，`D71` ② 关闭）—— **未做全页逐条重核**，页眉版本号照实保留。
> **一句话：装客户端这件事的三条路（Go 单文件 Setup.exe / winget / zip）与"装完是什么样、坏了怎么查"。**
>
> **维护（改动时看这段）**：
> - 三种交付方式装出来是**同一份东西**，判据层 `src/internal/install/`；
> - ⚠ **开关键到 `parseArgs`**（`src/cmd/deployfix-setup/main.go`）：未接的开关**响亮回"未迁移" + 退出码 3**，
>   别照抄旧表；`/S`、`--uninstall [--purge] [--yes]` 现已接上（`runUnattended`）；
> - ⚠ Go 侧**没有** `client_installer status|verify` 这类 CLI 子命令（只有 `install.ClientStatus` 判据层，走验收程序）；
> - 构建脚本锚点 `_scratch/build_setup_release.sh`；产物怎么构建见 [client-packaging.md](client-packaging.md)；
> - Python 时代的构建命令与真机记录已归档：[archive/client-install-python-era.md](../archive/client-install-python-era.md)。

---

## 目录

0. 三种交付方式（按用户是谁来选）：Setup.exe 怎么产出 / Setup.exe 完整开关 / winget
1. 一条命令装完（zip 形态） ｜ 2. 装完长什么样
3. 五条纪律（都有测试钉住） ｜ 4. 自检与状态 / 卸载 ｜ 5. 已知限制

## 0. 三种交付方式，按用户是谁来选

| 方式 | 用户拿到什么 | 装到哪 | 适合谁 |
|---|---|---|---|
| **`deployfix-setup-windows-x86_64-<版本>.exe`** | **一个 exe**（`go:embed` 真载荷：Go 客户端 zip + Go 引擎 zip） | 用户目录（免管理员）+ 登记进「应用和功能」 | **普通用户**：双击 → 装完 → 从开始菜单/桌面打开 |
| **winget** | `winget install DeployFix.DeployFix` | 同上 | 会用命令行、喜欢包管理器的人；企业批量 |
| `deployfix install-client <zip>` | 客户端产物 zip | 同上（`--root` 可指定） | 运维/内网：自己控制分发与版本 |

三种方式**装出来的是同一份东西**（同一套 `internal/install` 逻辑：铺文件 + 写清单 +
装后自检 + 失败回滚），区别只在"用户要动几步"。交付物名字的规矩见
[client-packaging.md](client-packaging.md) §2。

### 0.1 Setup.exe 现在由 Go 单文件产出

```bash
# 在 WSL 里跑；把**真的**客户端 zip + 引擎 zip 嵌进 exe，编完把 zip 从源码树拿掉
bash /mnt/d/.new_project/_scratch/build_setup_release.sh
#   → dist/gobuild/DeployFix-Setup.exe（+ Linux 孪生 dist/gobuild/deployfix-setup-linux）
#   正式档按标准名落 dist/artifacts/deployfix-setup-windows-x86_64-<版本>.exe
```

> ⚠ **v0.56.185 起：正式交付的 Windows 安装器是 Inno Setup 那一版**（见 [installer-inno.md](installer-inno.md)）——
> 它按同一个标准名 `deployfix-setup-windows-x86_64-<版本>.exe` 落在 `dist/artifacts/`，winget 清单里的
> 静默开关是 `/VERYSILENT`。本节描述的 `DeployFix-Setup.exe` 仍然存在（它是 Inno 的**内层载荷**，也是
> `--dry-run` / `--selftest` 那条自检通道），只是不再单独作为交付物发给用户。

> **载荷从哪来**（脚本的两条路，别搞混）：不给环境变量 ⇒ 取
> `dist/artifacts/deployfix-client-windows-x86_64-<版本>.zip`（**正式档**）；
> 给 `DEPLOYFIX_CLIENT_ZIP` / `DEPLOYFIX_ENGINE_ZIP` ⇒ 显式指定（**开发档**，
> 指向 `dist/gobuild/` 里那一份，与 `D52` ④"不碰 `dist/artifacts`"一致）。

| 项 | 值 | 依据 |
|---|---|---|
| 链接器开关 | `-H=windowsgui`（GUI 子系统 = 双击不弹黑框） | `_scratch/build_setup_release.sh:83` |
| 版本注入 | `-X main.version=<pyproject.toml 的 version>` | 同上一行 |
| 载荷 | `go:embed payload` 打进 exe（`src/cmd/deployfix-setup/payload/`，`*.zip` 不进版本库） | `src/cmd/deployfix-setup/payload.go:49` |
| 载荷形态守卫 | 客户端 zip 的条目**必须恰好**是 `DeployFix/DeployFix.exe` | `build_setup_release.sh:63-74` |
| 图标 | `go run ./scripts/mkwinres` 先重生成 `rsrc_windows_amd64.syso` | `build_setup_release.sh:87` |

**判据五条**（`DECISIONS` `D54` ④，缺一不算换完）：PE 头 `subsystem == 2`（GUI）/
`--selftest` 的 `payload.embedded` 是 **`ok` 而不是 `warn`**（`warn` = 肚子里没有安装包，
双击会"响亮回 2 却看不见"）/ 双击真起向导 / winget 的 `InstallerSha256` 与交付物逐字节一致 /
装机验收 PASS。前两条由构建脚本自证（`pe_rsrc_check.py` + PE 子系统打印），
`acceptance/66` ⑥ 会在真机上再核一遍。
（`InstallerSha256` 那一条**只对正式档成立** —— 开发档没有渠道步骤。）

### 0.2 Setup.exe 的用法（Go 版**当前真实**的开关面）

⚠ **这一节 2026-10-08 又改了一次**（上一版把一批"还没接"的开关写成了可用，那是**对的**；
这一版把它们**真的接上了**，所以表又变了）。
**真相只有一处**：`src/cmd/deployfix-setup/main.go` 的 `parseArgs`
（行号会漂 —— 按函数名搜）。它把开关分成三堆 —— **已接（真跑）**、
**未迁移（响亮回 3）**、**认不出（回 2 + 用法）**：

```powershell
# ── 已接（真跑） ──────────────────────────────────────────────
deployfix-setup-windows-x86_64-<版本>.exe                      # 双击：起向导，装到用户目录并登记
deployfix-setup-windows-x86_64-<版本>.exe --root D:\Apps\DeployFix   # --dir / --root=<值> 同义
deployfix-setup-windows-x86_64-<版本>.exe --console            # 不起 GUI，走控制台（--cli / --no-gui 同义）
deployfix-setup-windows-x86_64-<版本>.exe --dry-run            # 只读预演（--what-if / -n 同义；不起界面、不落盘）
deployfix-setup-windows-x86_64-<版本>.exe --selftest           # 自检：载荷嵌没嵌、PE 子系统、落痕哨兵
deployfix-setup-windows-x86_64-<版本>.exe --selftest --json     # 机器可读（也认 --json=<文件>）
deployfix-setup-windows-x86_64-<版本>.exe --elevate-command    # 只打印提权重跑的命令（--print-elevate 同义）
deployfix-setup-windows-x86_64-<版本>.exe --elevate            # 标记"本进程就是提权那一次"
deployfix-setup-windows-x86_64-<版本>.exe --gui                # 强制走界面（--window 同义）
deployfix-setup-windows-x86_64-<版本>.exe -h | --help | /?      # 用法

# ── 静默（无人应答）—— 2026-10-08 起**已接**（winget / 企业分发走这条）────────
#   /S  --silent  -s  /silent  /quiet  /qn        静默装（不起界面、不自动打开应用）
#       可选：--root <目录> / --no-shortcut / --no-docker / --with-docker
#   结果落 stdout：末行 SETUP_UNATTENDED=OK | FAIL | NOT_INSTALLED；退出码 0 / 1 / 2
#   （**不再回 3** —— GUI 子系统 + 无父控制台时调用方只读得到退出码，
#     所以它必须能从 stdout 判读，见下）
#
#   --uninstall                                    卸载（默认**保留**数据目录）
#   --uninstall --purge --yes                      连数据目录一起删
#       ⚠ `--purge` **必须**与 `--yes` 同给 —— 删数据目录不可逆，
#         无人应答时不许默认同意（只给 --purge 回 2 + 一句点名要 --yes）
#   --yes  -y  /y  --shortcut  --no-shortcut  --with-docker  --docker  --no-docker
```

它注册的是 **HKCU** 的 ARP 条目（`…\CurrentVersion\Uninstall\DeployFix`，
实现在 `src/internal/install/win/arp.go` 的 `RegisterARP`）——
所以**全程免管理员**（ADR-7），但「应用和功能」里只在当前用户下可见。

> **静默那两组怎么实现的（2026-10-08）**：**没有另写一套安装逻辑** ——
> 卸载走 `internal/install.ClientUninstall`（`deployfix uninstall-client` 调的就是它），
> 静默装走 `internal/setupinstall.Actions.Install`（Inno 内层调的就是它），
> 闸门缺省走同一个 `install.FillGateDefaults`。**同一种判据只有一份**（§10.4）。
>
> **无人应答时的缺省**（刻意选"不做"的那一侧）：建快捷方式（与参考实现默认一致）、
> **不碰 Docker**、**不自动打开应用**（后两项一个会往你机器上装东西、一个会弹窗）。

### 0.3 winget

```bash
# Go 工具（2026-10-12 起）：产物在 dist/gobuild/，渠道脚本调的就是它
dist/gobuild/deployfix-win-installer manifest \
    dist/artifacts/deployfix-setup-windows-x86_64-<版本>.exe \
    --version <版本> --url https://example.com/dl/deployfix-setup-windows-x86_64-<版本>.exe \
    --out dist/artifacts/winget
# → dist/artifacts/winget/（三份 YAML：version / installer / locale）
winget validate --manifest dist/artifacts/winget     # 微软自己的校验器，我们说了不算
winget install --manifest dist/artifacts/winget      # 本机试装（正式渠道要 https 的 InstallerUrl）

# Python 参考实现（已归档，仅作对照；跑之前先解包）
bash python-reference/extract.sh
python -m deployfix.win_installer manifest …
```

> ⚠ **本命令要自己把闸门说清楚**（Go 侧入口**不补闸门缺省**，与 `deployfix-client` 同一条决定）：
> 写三份 YAML 要给 `DEPLOYFIX_INSTALL_ALLOW_WRITE=1`，带 `--validate` 起 `winget` 还要给
> `DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS=1`。渠道脚本已经 export 了这两条。
>
> ✅ **2026-10-08 二轮**：claim 成立，且更精确：`deployfix manifest` 这条 **CLI 命令体**
> 在 Go 侧**确实还没接** —— `src/internal/cli/tree.go` 的命令树里**没有任何 `manifest` 节点**
> （`grep manifest internal/cli/tree.go` = 0 命中）。
> 但要分清**两件事**，别读成"winget 整块没做"：`src/internal/install/win/notmigrated.go` 那条
> 登记的是 `win_installer.main` 的**命令体装配**，而**判据层已经迁完**（`winget_manifests` /
> `validate_manifest`，见那条注释自己写的"只差命令体装配"）。
> `build` 子命令（起 PyInstaller）**不需要** Go 版 —— 它单独登记在 `NotNeededModules`。
>
> ✅ **2026-10-12 订正**：**命令体装配已经补上**（在册候选 ②）—— 落在
> `src/internal/install/win/main.go::RunMain`，进程入口 `src/cmd/deployfix-win-installer`
> （**不是**命令树子命令；冻结树一个字没动）。于是 `win_installer.main` 那条**已从
> `NotMigratedModules` 销账**（表 4 条 → 3 条）；`build` 子命令仍在册、走它自己的
> `win_installer.build_setup` 那条**响亮回未迁移**（不是静默成功）。
> Python 那一版现在只是对照——渠道脚本已改调 Go 工具（`D72` 之后 `python -m deployfix.*`
> 本身就是死链），winget 清单本身是纯文本，与载荷是 Go 还是 Python 无关。

上架 winget 官方仓库（`microsoft/winget-pkgs`）需要：**https 的 InstallerUrl**、发布后的 sha256、
以及一份 PR —— 这三件都在本机之外（需要公开托管与签名，见 §5）。

## 1. 一条命令装完（zip 形态）

```bash
# 干跑：看清会装到哪（不动磁盘）
deployfix install-client dist/gobuild/deployfix-client-windows-x86_64-<版本>.zip --dry-run

# 真装（免管理员）
deployfix install-client dist/gobuild/deployfix-client-windows-x86_64-<版本>.zip

# 想要开始菜单快捷方式（Windows）
deployfix install-client <zip> --shortcut
```

装到哪（`DEPLOYFIX_INSTALL_ROOT` 可覆盖）：

| 平台 | 默认位置 |
|---|---|
| Windows | `%LOCALAPPDATA%\DeployFix` |
| macOS | `~/Library/Application Support/DeployFix` |
| Linux | `~/.local/share/deployfix`（`XDG_DATA_HOME` 优先） |

> 安装源可以是：① 客户端产物 `.zip`（推荐交付形态）；② 已解压的产物目录；③ 外层目录。
> 找不到产物会明确报错，**不会**装出半成品。

## 2. 装完长什么样

```text
%LOCALAPPDATA%\DeployFix\
├── app\DeployFix\             产物（**装完之后**的路径与 Python 版逐字节相同）
├── DeployFix.vbs              双击入口（Windows；见下「窗口为什么必须可见」）
├── DeployFix.cmd              命令行入口
├── uninstall.cmd              卸载（默认保留数据）
├── README.txt                 人看的说明
├── install.log                安装步骤记录
└── install.json               清单：版本/平台/**每个文件的 sha256**/数据目录/快捷方式
```

> **zip 里那一层**与**装完那一层**是两件事，别混：zip 里的条目是 `DeployFix/DeployFix.exe`
> （**更新器**认的那一层，`D55` ②），装完之后是 `<root>/app/DeployFix/DeployFix.exe`
> （ARP 卸载串 / 延迟替换脚本 / 启动器按它算）。

### 窗口为什么必须**一开始就可见**（v0.56.178）

`DeployFix.vbs` 里 `shell.Run q & target & q, 1, False` 的第二个参数是窗口样式，**必须是 `1`
（`SW_SHOWNORMAL`），不能是 `0`（`SW_HIDE`）**。原因不是审美：

- `0` 会把「隐藏本进程第一个窗口」写进 `STARTUPINFO.wShowWindow`，本进程之后的第一次
  `ShowWindow` 被它改写；
- 内嵌 WebView2 的 **controller 恰好在「窗口还不可见」那一刻创建** ⇒ Chromium 判定页面
  `document.visibilityState == "hidden"` 并**永不合成画面**；
- 于是用户看到「开始菜单双击没反应」或「托盘叫回来一片纯白」—— 引擎和页面都是好的，只是
  没有像素被画出来。进程内补救无效（`SW_SHOW` / `SW_RESTORE` / 先垫一个窗口都试过）。

`-H=windowsgui` 的 exe **没有控制台可闪**，所以 `1` 不会带回老注释里担心的黑窗。
已装过的机器要**重装**一次（新 `install-client` 或 MSI）才会写到新启动器 —— 老的 `.vbs` 不会
被自动改写。判据：`TestClientLauncherVBSUsesShowNormal`（`src/internal/install/assembly_test.go`）。

数据（配置/会话/知识库）在 `%USERPROFILE%\.deployfix`，**不在安装目录里** —— 所以卸载/重装
都不会动用户的东西。

### 覆盖安装会删掉什么：预演就说清楚（v0.56.183）

`install-client` 检测到**既有安装**（根里有 `install.json`，或认得出是我们的残留）时会
**先清空整个安装根**再铺产物 —— 那是对的（不先清空，旧版 `engine.zip` / 旧启动器会和新版混在一起），
但用户放在根里的东西（自己备份的 `DeployFix.exe.bak178`、随手放的笔记）也会一起没了。

v0.56.183 之前，`--dry-run` 的计划只描述"从零装"，**完全不提**这一档；安装真正发生时也只说一句
「检测到既有安装，先清理」—— 「清理」听起来像只删我们自己的东西。

现在预演和安装说**同一句话**（`internal/install.WipeNotice`）：

```text
· 会先**清空整个安装根** <root>（2 项）再铺产物；
  其中 1 项不是本次安装铺设的：DeployFix.exe.bak178 —— 要留着请先挪走，或换 --root
```

判断"哪些不是我们铺的"用的是**收窄的名单**（`app/` `install.json` `install.log` `engine.zip`
`DeployFix.cmd` `DeployFix.vbs` `uninstall.cmd` `README.txt` …）：宁可多报一项让用户确认，
不能少报一项 —— 少报就是那个文件被无声删掉，正是这条缺陷本身。

**缝为空时一个盘都不读**（金标那份装配）：那是参考实现的口径，多读一眼就会改 `calls`。

## 3. 五条纪律（都有测试钉住）

1. **不越界写**：只写 `--root`；拒绝 `/usr`、`/opt`、`/etc`、`C:\Program Files`、`C:\Windows`
   等系统位置（那需要管理员，与"免管理员一键装"目标冲突）；
2. **不动用户环境**：不写 PATH、不改 `.bashrc`/`.profile`、**不碰注册表**；快捷方式默认不建
   （`--shortcut` 才建，且**卸载时一并删除**）；
3. **不删用户数据**：卸载只删安装目录，数据目录要 `--purge` 才动；
4. **装什么记什么**：`install.json` 记每个文件的 sha256 —— `status` 会指出
   "哪些文件与安装时不一致"（用户改过？）；
5. **装完必须验**：用**装好的产物**在**干净环境**里跑 `version` + `templates --json`
   （后者证明数据文件跟着进包了）；验不过**回滚**，不留半成品。

真正的安装动作挂**闸门**（`DEPLOYFIX_INSTALL_ALLOW_WRITE` / `…_ALLOW_SHORTCUT`，
`internal/install/gates.go`）：闸门关着时那一步**如实回"未执行"**，绝不静默当成成功。

## 4. 自检与状态 / 卸载

```bash
deployfix install-client <zip>                        # 装完自动自检（可 --no-verify 跳过）
deployfix install-client <zip> --dry-run              # 只打安装计划，一个字都不写
deployfix install-client <zip> --root <目录> --force --shortcut
deployfix uninstall-client [--root <目录>]            # 删安装目录，**保留**数据目录
deployfix uninstall-client --purge                    # 连数据目录一起删（危险）
```

> ⚠ **`install-client` 的全部参数就是上面这几个**
> （`src/internal/cli/tree.go` 的节点：`{source}` 位置参数 + `--root` / `--force` /
> `--shortcut` / `--dry-run` / `--no-verify` / `--help`）。
> **原来这一节写的 `python -m deployfix.client_installer status|verify` 已删** ——
> Python 参考实现归档出 `src/` 之后那条命令跑不到了，而 Go 侧**没有**对位的 CLI 子命令：
> "哪些文件与安装时不一致"这个判据落在 **`install.ClientStatus` 判据层**
> （`src/internal/install/client.go`；真机走 `acceptance/43` ③.10、`acceptance/45`），
> 命令行上暂时没有 `status` / `verify` 这两个子命令（**在册缺口，不假装有**）。

## 5. 已知限制

- **签名未做（ADR-8b）**：未签名的产物被 SmartScreen 拦一次（"更多信息 → 仍要运行"）；
  从 U 盘/网络下载的 Mark-of-the-Web 场景**仍未实测**。正式分发前必须补。
- **Linux 的 `.deb` / AppImage：2026-10-13 v0.56.90 起已是 Go 路产物（v0.56.91 / v0.56.93 又各走一轮正式档），且已正式进 `dist/artifacts/`**
  （`D71` ② **已关闭**）。历史：`D71` ② 当时把这两件留在 Python 时代，因为那两份由冻结的 Python 树编出、
  `D52` 不许改 `src/**` ⇒ 只能产出 0.56.55 名/内容。Go 打包器（`deployfix-linux-package`）2026-10-08 落地、
  2026-10-11 v0.56.87 真出过包，2026-10-13 v0.56.90 **带它们走了正式档**、v0.56.91 与 v0.56.93 再各走一轮：
  现在 `dist/artifacts/` 里是 `deployfix-client-linux-x86_64-0.56.93.deb`（12.4 MB）与
  `…0.56.93.AppImage`（14.6 MB），与另四件同版本；Python 时代那两份已随 prune 删除，
  **备份在仓库外** `python-backup-0.56.61/`（`D52`，不许删）。
  装法：`sudo dpkg -i <deb>`（要 root）；AppImage 直接 `chmod +x` 后跑、**不安装**。

  **可复用生产者**：`bash _scratch/build_linux_packages.sh [版本] [输出目录]`
  （缺省版本读 `pyproject.toml`、缺省输出 `_scratch/build/linux_packages/<版本>/`，
  ⇒ **永不碰 `dist/artifacts/`**；自带"跑前/跑后 `dist/artifacts` 指纹逐字节相同"断言）。
  要进正式交付目录才按标准名 `cp` 过去 —— ⚠ 显式 `--out` 时打包器用**自己那套名**
  （`.deb` = `deployfix_<版本>_<架构>.deb`、AppImage = `deployfix-<版本>-<arch>.AppImage`），
  **两套词表，参考实现如此**。

  ⚠ **2026-10-11 v0.56.87 的真机判据**（两件都在 WSL 里构建成功并逐条核过）：
  + `.deb`：`dpkg-deb -c` 里 `./usr/bin/deployfix` = `-rwxr-xr-x`，解到 ext4 后直跑 rc=127
    （`exec /opt/deployfix/DeployFix: not found` —— 内核已放行，只是没装到 `/opt`；**不是 126**）；
  + AppImage：`--appimage-extract-and-run --help` 真印出客户端用法（`run_rc=0`）；
  + 两个坑都在那一轮修掉：启动器权限位（`LauncherMode`）与 runtime 的**可变标签**（改钉 `20251108`）。

  真机出包的两条命令（闸门要显式开；`.deb` 那条不需要网络档）：

  ```bash
  export DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS=1 DEPLOYFIX_LINUX_PACKAGE_ALLOW_WRITE=1
  deployfix-linux-package build <装着 DeployFix 的那一层> --out <out>      # .deb
  DEPLOYFIX_LINUX_PACKAGE_ALLOW_NETWORK=1 \
    deployfix-linux-package appimage <装着 DeployFix 的那一层> --out <out>  # AppImage（首次要下 runtime）
  ```

  > ⚠ 位置参数是**装着 `DeployFix` 可执行文件的那一层**（判据 `deb.go:208`
  > `IsFile(join(artifact, ExeName))`），不是解包根。
- **自动替换**：`deployfix update --download --apply`（或离线的 `--from <包>`）按形态分派；
  **Windows 上客户端开着时换不动**（`WinError 5`）—— 它一个文件都不动，改为准备
  `<root>\.update\apply.cmd`。细节与真机证据见 [release.md](release.md) §5。
- **不做增量**：每次安装/更新都是整包铺开。
- **`src/internal/install/notmigrated.go` 里只剩一条"未迁移"**（`win_setup.unregister_arp` 的
  装配注入 —— 真实现早在 `src/internal/install/win/arp.go`，父层拿不到它是因为包环）。
  原 `installer.main` / `client_installer.main` 的**进程入口**那一条 **2026-10-08 已销账**
  （第十七批 · T1/T2 轨：`src/cmd/deployfix-installer` / `deployfix-client-installer`）。
  `src/internal/install/win/notmigrated.go` 另登记着 **4 条**
  （图形安装向导、提权重跑自己、`win_installer.build_setup`、`win_installer.main` 的命令体；
  原"`--shortcut` 那一族"一条是**陈旧矛盾**，2026-10-08 删 —— 它早在第十二批 V 轨就落地了）。
  **另一张表是 `NotNeededModules`**（**7 条** PyInstaller
  专属步骤，**不是欠账** —— 含 `harden_streams`、`sys._MEIPASS`、`exe_mb` 这些
  "Go 版没有那个对象可做"的条目；见 §0.3 的 ⚠）。
- ~~**Setup.exe 没有静默安装**~~ ⇒ **2026-10-08 已修**：`/S` 与 `--uninstall [--purge] [--yes]`
  现在**真跑**（见 §0.2），结果落 stdout 的 `SETUP_UNATTENDED=`，退出码 0/1/2。
  winget 的 `InstallerSwitches` 因此**装得动了**。
  ⚠ 仍未做：`--purge` 之外的企业级开关（如"装到机器范围"）不在册；
  Docker 那一档**默认不动**（要 `--with-docker` 显式给）。
