# 免管理员安装器（逻辑层）

> 状态：**内容核对到 v0.56.85**（首次落地 未标注）｜文档地图：[README.md](../README.md)
> ⚠ **2026-10-13 补记**：`D71` ② 那条（Linux `.deb`/AppImage）已在 v0.56.90 关闭（v0.56.91 / v0.56.93 每轮正式档都带它们），
> 见下方「2026-10-13 订正」段 —— **未做全页逐条重核**，页眉版本号照实保留。
> **一句话：安装器的逻辑层 —— 装到哪、装什么、怎么验、怎么卸干净（跨平台一致）；不是面向普通用户的那条路。**
>
> **维护（改动时看这段）**：
> - 逻辑层唯一实现 = `src/internal/install`（约束参数 / 铺文件 / 写清单 / 装后自检 / 回滚 / 卸载）；入口 `run_install_client.go` + `tree.go` 的 `install-client` / `uninstall-client`；
> - ⚠ **面向普通用户的入口是 Go 单文件 `deployfix-setup-windows-x86_64-<版本>.exe`**（见 [client-install.md](client-install.md)），不是这里的命令；
> - ⚠ 默认安装根以 `src/internal/install/client.go` 的 `ClientDefaultRoot` 为准（可被 `DEPLOYFIX_INSTALL_ROOT` 覆盖）；目录形状看 `AppDir` / `LogName` / `ManifestName` 常量表；
> - ⚠ 五条纪律的真落点在 `ClientCheckRootAllowed` / `gates.go` / `shortcut.go` / `ClientUninstall` —— **别在别处再开一道闸门或绕过它**；
> - ⚠ Go 侧**没有** `client_installer status|verify` 这类 CLI 子命令（只有判据层与验收程序）；
> - 三种交付方式见 [client-install.md](client-install.md)；产物命名见 [client-packaging.md](client-packaging.md) §2。

## 1. 入口

```bash
# 装客户端产物 zip（免管理员，落当前平台的用户目录）
deployfix install-client <产物 zip 或已解压目录> [--root <目录>] [--force] [--dry-run] [--no-verify] [--shortcut]

# 卸
deployfix uninstall-client [--root <目录>] [--purge]
```

> ⚠ **`install-client` 的完整参数集就是上面这些**（`src/internal/cli/tree.go` 那个节点：
> `{source}` 位置参数 + `--root` / `--force` / `--shortcut` / `--dry-run` / `--no-verify` / `--help`）。
> **本轮删掉了原来这里的两条 `python -m deployfix.client_installer status|verify`** ——
> Python 参考实现归档出 `src/` 之后那条命令跑不到；而 Go 侧**没有**对位的 CLI 子命令，
> "哪些文件与安装时不一致"这个判据落在 `install.ClientStatus` 判据层
> （`src/internal/install/client.go`；真机走 `acceptance/43` ③.10、`acceptance/45`）。
> **在册缺口，不假装有**。

命令体在 `src/internal/cli/run_install_client.go`，逻辑在 `src/internal/install`
（`ClientPlanInstall` / `ClientInstall` / `ClientUninstall`）。安装根目录（`DEPLOYFIX_INSTALL_ROOT`
可覆盖，`src/internal/install/client.go:71` 的 `ClientDefaultRoot`）：

| 平台 | 默认位置 |
|---|---|
| Windows | `%LOCALAPPDATA%\DeployFix`（`LOCALAPPDATA` 空则退回 `<HOME>\AppData\Local\DeployFix`） |
| macOS | `~/Library/Application Support/DeployFix` |
| Linux | `~/.local/share/deployfix`（`XDG_DATA_HOME` 优先） |

装完的目录（Windows 形态）：

```
<root>/
├── app\DeployFix\             产物整棵（DeployFix.exe，装完的路径与 Python 版逐字节相同）
├── DeployFix.vbs / .cmd       双击入口 / 命令行入口
├── uninstall.cmd              卸载（默认保留数据目录）
├── README.txt                 人看的说明
├── install.log                安装步骤记录
└── install.json               清单：版本/平台/每个文件的 sha256/数据目录/快捷方式
```

## 2. 五条纪律（都有测试钉住）

| # | 纪律 | 现在的落点 |
|---|---|---|
| 1 | **不越界写**：拒绝 `/usr`、`/opt`、`/etc`、`C:\Program Files`、`C:\Windows` 与过浅的根 | `internal/install.ClientCheckRootAllowed` |
| 2 | **不动用户环境**：不写 PATH、不改 shell 启动文件、**不碰注册表**；快捷方式默认不建（`--shortcut` 才建，卸载一并删） | `internal/install/shortcut.go` + `internal/install/gates.go` 的闸门（`DEPLOYFIX_INSTALL_ALLOW_SHORTCUT`） |
| 3 | **不删用户数据**：卸载只删安装目录，`~/.deployfix` 要 `--purge` 才动 | `ClientUninstall`（`Purge` 选项） |
| 4 | **装什么记什么**：`install.json` 记每个文件的 sha256；`status` 指出"哪些文件与安装时不一致" | `internal/install/client.go` |
| 5 | **装完必须验**：用**装好的产物**在**干净环境**里跑 `version` + `templates --json`；验不过**回滚**（删掉本次写入） | `ClientInstall` 的装后自检 |

此外，真正的安装动作挂**闸门**（`DEPLOYFIX_INSTALL_ALLOW_WRITE` / `DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS` /
`DEPLOYFIX_INSTALL_ALLOW_SHORTCUT` 三道，`src/internal/install/gates.go:36/44/50`）：
闸门关着时那一步**如实回"未执行"**（并**点名环境变量**），绝不静默当成成功。

## 3. 引擎分发包的安装（同一条 `install` 逻辑，两种形态）

引擎分发包 `deployfix-engine-<版本>.zip` 现在有两种形态，**判据只有一条**：
`bundle.json` 的 `runtime`（`src/internal/install/gobundle.go:86` 的 `BundleForm.IsGo()`）：

| 形态 | 包里是什么 | 装完的 `install.json` | 目标机要有 Python 吗 |
|---|---|---|---|
| **Go 形态（现行）** | `bundle.json` + `DeployFix`（0755）+ `DeployFix.exe`（控制台子系统） | 多一格 `runtime_kind: "go"`（`RuntimeKindGo`），`runtime` = **包内那个可执行文件** | **不要** |
| Python 形态（`D52` 保留备份） | `app/` + `site-packages/` + `engine` 启动器 | `runtime` = 解释器路径 | 要 |

Go 形态还换掉了**启动器模板**：参考实现写死了 `engine/engine` 与 `engine\engine.cmd`，
Go 形态用专属的 `EngineLauncherSHGo` / `EngineLauncherCMDGo`
（正文 `src/internal/install/texts.go:134/141`，取值 `.../installer.go:651/661`）。

Go 形态的两条硬口径：① 包里两份二进制**必须叫 `DeployFix` / `DeployFix.exe`**
（`engine stop` 的 pid 复用防护按 cmdline 里的 `deployfix` 认人，叫 `engine` 会"装上停不掉"）；
② 目前只带 `linux-x86_64` + `windows-x86_64`，别的 OS/架构**响亮回错**并点名包里带了哪些平台。

## 4. 卸载 / 更新为什么复用同一条路

- **卸载**：`uninstall-client` 是产品自己的一条命令（不是 `-m` 模块调用）——冻结产物忽略 `-m`
  这个坑（v0.37.0 真机探针）在 Go 侧不存在，但语义一致：能删的先删，最后那点交给一个脱离本进程的
  延迟助手，命令自身回 0。**判据是现场两条路**（`src/internal/install/client.go:1083`）：
  本进程不是从安装目录里跑的 ⇒ `RemoveAll(root)` 一次删干净；
  是（"删不掉自己"）⇒ 只清掉除自己那份 `app/` 以外的条目，打印
  「剩下那点由 `uninstall.cmd` 在本进程退出后删掉」，并把 `finish_with` 写进返回值。
- **更新**：`deployfix update --download --apply` 的 zip 那条路就是
  "摊开新包 → 先验 → 旧目录改名挪走 → 调这条 install 铺进来（`keep_root`）→ 验版本 → 失败回滚"，
  见 [release.md](release.md) §5。

## 5. 已知边界

- **不含签名**：SmartScreen / Gatekeeper 的拦截要靠代码签名解决（ADR-8b，未做）；
- **不改 PATH**：全局可用要用户手动加（README 给命令）——有意的取舍；
- **Linux 的 `.deb` / AppImage 不在本文管辖**：那两件是**系统级**安装形态（`dpkg -i` 要 root、
  AppImage 根本不安装）。打包器 2026-10-08 起已 Go 化
  （`deployfix-linux-package build|appimage|inspect`，命令体 `src/internal/install/linux/main.go::RunMain`，
  判据 `src/internal/install/linux/{deb,appimage}.go`）；2026-10-11 v0.56.87 真出过包
  （`.deb` 12392172 B / AppImage 14551544 B，都在 WSL 里构建并逐条核过）；
  ✅ **2026-10-13 v0.56.90 / v0.56.91 / v0.56.93 三轮正式档已把它们搬进 `dist/artifacts/`** —— 现在那里是
  `…-0.56.93.deb`（12.4 MB）与 `…-0.56.93.AppImage`（14.6 MB），`D71` ② 关闭。
  可复用生产者 `bash _scratch/build_linux_packages.sh`（缺省输出 `_scratch/build/linux_packages/<版本>/`，
  **不碰 `dist/artifacts/`**）；Python 时代那两份已随 prune 删除、备份在仓库外 `python-backup-0.56.61/`。
  同一轮修掉真出包才暴露的两个缺陷：启动器权限位、runtime 可变标签。装法见 [client-install.md](client-install.md)；
- **`src/internal/install/notmigrated.go` 里只剩一条"未迁移"**：`win_setup.unregister_arp` 的
  **装配注入**（真实现早在 `src/internal/install/win/arp.go`，父层拿不到它是因为包环）。
  原 `installer.main` / `client_installer.main` 的**进程入口**那一条 **2026-10-08 已销账**
  （第十七批 · T1/T2 轨：`src/cmd/deployfix-installer` / `deployfix-client-installer`）。
  逐条在 `src/internal/install/notmigrated.go`，**响亮回错、绝不静默返回成功值**。
