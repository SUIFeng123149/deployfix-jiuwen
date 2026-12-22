# 归档：`client-install.md` 的 Python 时代内容（截至 v0.56.44 前后）

> 归档时间：2026-09-29 ｜ 归档来源：`docs/client-install.md` ｜ 现行文档：[docs/client-install.md](../client-install.md)、[docs/client-packaging.md](../client-packaging.md)
> 归档原因：装机链已经 Go 化 —— 客户端载荷是 **Go 客户端 zip**（`DeployFix/DeployFix.exe` 一层，14 MB 级，`D55`）、安装器是 **Go 单文件** `deployfix-setup-windows-x86_64-<版本>.exe`（`_scratch/build_setup_release.sh`，`D54`）、"构建它"那条 `python -m deployfix.win_installer build`（PyInstaller）已退出发行链。**三种交付方式本身没变**（Setup.exe / winget / zip），变的是"谁造的、多大、怎么造的"。
> 说明：本文件只作历史留档，**不再随代码更新**；Python 版按 `DECISIONS` `D52` 仍作为保留备份（`src/deployfix/client_installer.py` / `win_installer.py` 一个字节都没动），只是不再进发行链。
> 整理口径：原 `docs/client-install.md` 的**正文全在这里**（标题已降一级、指向同级活文档的相对链接已改成 `../`）。**§4 五条纪律、§1 两种安装器的分工、§3 目录形状、§8 已知限制**在活文档里同样成立，归档的是"当时的构建命令、当时的真机数字与当时的 bug 复盘"。

---

## 0. 三种交付方式，按用户是谁来选

| 方式 | 用户拿到什么 | 装到哪 | 适合谁 |
|---|---|---|---|
| **`deployfix-setup-windows-x86_64-<版本>.exe`**（v0.37.0） | **一个 exe**（内嵌产物 zip + 引擎 zip） | 用户目录（免管理员）+ 登记进「应用和功能」 | **普通用户**：双击 → 装完 → 从开始菜单/桌面打开 |
| **winget**（v0.37.0） | `winget install DeployFix.DeployFix` | 同上 | 会用命令行、喜欢包管理器的人；企业批量 |
| `deployfix install-client <zip>` / `python -m deployfix.client_installer install` | 产物 zip（83 MB 级） | 同上（`--root` 可指定） | 运维/内网：自己控制分发与版本 |

三种方式**装出来的是同一份东西**（同一套 `client_installer` 逻辑：铺文件 + 写清单 +
装后自检 + 失败回滚），区别只在"用户要动几步"。Linux 那边对应的是 `.deb`（系统级）
与 AppImage（不安装），见 [client-packaging.md](../client-packaging.md) §10/§11。
交付物名字的规矩见同一份文档的 §2.1。

### Setup.exe：一个文件装完

```powershell
deployfix-setup-windows-x86_64-0.56.44.exe                 # 双击：装到 %LOCALAPPDATA%\DeployFix 并登记
deployfix-setup-windows-x86_64-0.56.44.exe /S              # 静默（winget 用的就是这个）
deployfix-setup-windows-x86_64-0.56.44.exe --root D:\Apps\DeployFix
deployfix-setup-windows-x86_64-0.56.44.exe --uninstall     # 卸载（保留数据目录；--purge 才删数据）
```

构建它（**只能在 Windows 上构建**）：

```bash
python -m deployfix.win_installer build \
    dist/artifacts/deployfix-client-windows-x86_64-0.56.44.zip
# → dist/artifacts/deployfix-setup-windows-x86_64-0.56.44.exe（自带产物 zip + 引擎 zip + 图标）
#   中间产物在 dist/build/setup-windows-x86_64/（PyInstaller 那层，可随时删）
```

它注册的是 **HKCU** 的 ARP 条目（`…\CurrentVersion\Uninstall\DeployFix`）——
所以**全程免管理员**（ADR-7），但「应用和功能」里只在当前用户下可见；
`winget uninstall` 找的也正是这条记录。

### winget

```bash
# 生成三件套清单（winget 清单 schema 1.10）
python -m deployfix.win_installer manifest \
    dist/artifacts/deployfix-setup-windows-x86_64-0.56.44.exe \
    --version 0.56.44 --url https://example.com/dl/deployfix-setup-windows-x86_64-0.56.44.exe
# → dist/artifacts/winget/（--out 可改）
# 用微软自己的校验器验一遍（我们说了不算）
winget validate --manifest dist/artifacts/winget
# 本机试装（dev 流程；正式渠道要 https 的 InstallerUrl）
winget install --manifest dist/artifacts/winget
```

上架 winget 官方仓库（`microsoft/winget-pkgs`）需要：**https 的 InstallerUrl**、
发布后的 sha256、以及一份 PR —— 这三件都在本机之外（需要公开托管与签名，见 §8）。

**本机验收到哪一步（如实记录）**：

| 环节 | 结果 |
|---|---|
| 清单生成 + **`winget validate`** | ✅ 通过（微软自己的校验器；注意它的输出是**本地化**的，别按英文串判） |
| `DeployFix-Setup.exe /S` 静默安装 → ARP 条目 → 入口可用 | ✅ 真机通过（**当时的文件名**；v0.56.44 起交付物叫 `deployfix-setup-windows-x86_64-<版本>.exe`，见 [client-packaging.md](../client-packaging.md) §2.1） |
| `winget install --manifest <本地目录>` | ❌ **被 winget 自己拦住**：它要求管理员执行 `winget settings --enable LocalManifestFiles` 才允许本地清单安装（原文「此功能需要由管理员启用」）；正式渠道则必须 https 的 `InstallerUrl` |
| `winget uninstall` | 依赖上面那条，本机同因未跑；但**卸载链路本身已真机验过**（ARP 的 `UninstallString` → `uninstall.cmd` → 退出码 0 且目录真删掉） |

## 1. 和另一个安装器的区别

| | `installer.py`（v0.14.4） | **`client_installer.py`（本文）** |
|---|---|---|
| 装什么 | 引擎分发包（`app/` + `site-packages/` + 启动器） | 客户端**可执行产物**（`DeployFix` + `_internal/`，**自带解释器**） |
| 目标机要有 Python | **要** | **不要** |
| 谁用 | 远程 agent / 进阶用户 / 无 GUI 服务器 | **普通用户**（Windows 上就是那一份 `妙手.exe` 的落地） |
| 入口 | `deployfix`（要 PATH 或全路径） | `DeployFix.vbs` / `DeployFix.cmd`（双击即用） |

## 2. 一条命令装完

```bash
# 先构建产物（只能在目标平台本机，见 client-packaging.md）
uv run python -m deployfix.client_packaging build --windowed --zip

# 干跑：看清会装到哪（不动磁盘）
deployfix install-client dist/artifacts/deployfix-client-<平台>-<架构>-<版本>.zip --dry-run

# 真装（免管理员）
deployfix install-client dist/artifacts/deployfix-client-<平台>-<架构>-<版本>.zip
# 也可以：python -m deployfix.client_installer install <zip 或已解压目录>

# 想要开始菜单快捷方式（Windows）
deployfix install-client <zip> --shortcut
```

装到哪（`DEPLOYFIX_INSTALL_ROOT` 可覆盖）：

| 平台 | 默认位置 |
|---|---|
| Windows | `%LOCALAPPDATA%\DeployFix` |
| macOS | `~/Library/Application Support/DeployFix` |
| Linux | `~/.local/share/deployfix`（`XDG_DATA_HOME` 优先） |

> 安装源可以是：① `client-packaging` 的 `.zip`（推荐交付形态，83 MB 级）；② 已解压的产物目录
> （含 `DeployFix` + `_internal/`）；③ 外层目录（如 `dist/build/client-<平台>-<架构>/`）。
> 找不到产物会明确报错，**不会**装出半成品。

## 3. 装完长什么样

```
%LOCALAPPDATA%\DeployFix\
├── app\DeployFix\             产物整棵（DeployFix.exe + _internal/，含模板与界面文件）
├── DeployFix.vbs              双击入口（隐藏控制台窗口，Windows）
├── DeployFix.cmd              命令行入口
├── uninstall.cmd              卸载（默认保留数据）
├── README.txt                 人看的说明
├── install.log                安装步骤记录
└── install.json               清单：版本/平台/**每个文件的 sha256**/数据目录/快捷方式
```

数据（配置/会话/知识库）在 `%USERPROFILE%\.deployfix`，**不在安装目录里** —— 所以卸载/重装
都不会动用户的东西。

## 4. 五条纪律（都有测试钉住）

1. **不越界写**：只写 `--root`；拒绝 `/usr`、`/opt`、`/etc`、`C:\Program Files`、`C:\Windows`
   等系统位置（那需要管理员，与"免管理员一键装"目标冲突）；
2. **不动用户环境**：不写 PATH、不改 `.bashrc`/`.profile`、**不碰注册表**；快捷方式默认不建
   （`--shortcut` 才建，且**卸载时一并删除**）；
3. **不删用户数据**：卸载只删安装目录，数据目录要 `--purge` 才动；
4. **装什么记什么**：`install.json` 记每个文件的 sha256 —— `deployfix` 的 `status` 会指出
   "哪些文件与安装时不一致"（用户改过？）；
5. **装完必须验**：用**装好的产物**在**干净环境**（不继承 `VIRTUAL_ENV`/`PYTHONPATH`）里跑
   `version` + `templates --json`（后者证明数据文件跟着进包了）；验不过**回滚**，不留半成品。

## 5. 自检与状态

```bash
deployfix install-client <zip>           # 装完自动自检（可 --no-verify 跳过）
python -m deployfix.client_installer status --root <目录> [--json]
python -m deployfix.client_installer verify --root <目录>
```

## 6. 卸载

```bash
deployfix uninstall-client                 # 删安装目录，**保留**数据目录与快捷方式清理
deployfix uninstall-client --purge         # 连数据目录一起删（危险）
```

### v0.37.0：卸载在**冻结产物**下曾经是假的（真机探针挖出来的）

`uninstall.sh` / `uninstall.cmd` 以前一律写成
`"<exe>" -m deployfix.client_installer uninstall` —— 而 **PyInstaller 的冻结产物完全忽略 `-m`**
（bootloader 只跑入口）。于是**用户点卸载：什么都不发生，退出码还是 0**（最糟的假成功）。
真机探针原样复现：

```
$ …/DeployFix/app/DeployFix/DeployFix -m deployfix.client_installer uninstall --root …
Usage: DeployFix [OPTIONS] COMMAND [ARGS]...
Error: No such option: -m
[exit=0]          ← 报错了，退出码却是 0；安装目录原封不动
```

修法：安装器**自己是冻结产物**时，脚本改调**装好的那个 exe 自己的命令** `uninstall-client`
（源码运行时维持 `-m` 那条路）。**还有第二个坑**：卸载命令**就是被装的那份 exe 在跑**，
于是 POSIX 上自删会让 bootloader 报 `appears to have been moved or deleted` 并以 **1** 退出
（卸载明明成功了），Windows 上正在用的 exe/`.pyd` 根本删不掉、目录会留残骸。
修法：**能删的先删，最后那点交给一个脱离本进程的延迟助手**（`sleep 2; rm -rf` / `ping` + `rd /s /q`），
命令自身返回 0 —— 两侧真机验收都验过（见 §7.5）。

```
$ deployfix install-client dist/artifacts/deployfix-client-linux-x86_64-<版本>.zip
  ✓ 自检通过：$ DeployFix templates --json → 0（16 个模板都在）
  ✓ 已安装到 …/DeployFix（476 个文件，223.5 MB）
  程序：…/app/DeployFix/DeployFix（0.16.0）
  入口：…/deployfix、…/uninstall.sh
  数据目录（不动）：/tmp/…/data   自检：通过

$ env -i HOME=$HOME PATH=/usr/bin:/bin …/deployfix version      # 干净环境跑装好的入口
妙手（DeployFix）v0.16.0
$ …/deployfix client --url-only                                  # 装好的程序自己起引擎
引擎已就绪：http://127.0.0.1:8989    GET / → 200
$ deployfix uninstall-client                                     # 数据目录仍在（用户文件保留）
$ deployfix uninstall-client --purge                             # 数据目录这才删掉
```

**这一步实测抓到两个真 bug**（都有回归测试）：

1. **版本号取不到**：`version` 的输出是 `妙手（DeployFix）v0.16.0` —— 版本号**粘在中文尾部**，
   按空格切词拿到的整块首字符不是数字 → 清单里版本是空的。改用正则取最后一个 `x.y.z`；
2. **`--purge` 不生效**：卸载函数里写的是 `if purge and not keep_data`，而 CLI 默认 `keep_data=True`
   → 加了 `--purge` 也删不掉数据目录。去掉这个自相矛盾的条件。

## 7.1 P1 全链路验收（v0.18.0 一条龙）

四步串起来跑通，这也是"北极星"里客户端那一半的证据：

```
1) 构建产物   → 472 文件 / 223.5 MB，三条冒烟全过（version｜16 模板进包｜产物自起引擎 8989 → 200）
2) 发布清单   → dist/artifacts/release（83.3 MB zip + versions.json，sha256 ac0bd1f7…）
3) 一键安装   → 装到用户目录（476 文件 / 223.5 MB），装后自检通过，程序版本 0.18.0
4) 装完能用   → env -i 干净环境跑装好的入口 → 自起引擎 8989 → GET / 200（页面标题正确）
5) 卸载       → 安装目录删除、数据目录保留
```

## 7.3 Linux 端到端验收（v0.32.0，P4 第一片）

P4 的目标是"多平台客户端"。第一片先把 **Linux** 这条走完（同一套代码、同一个安装器）：

```bash
python -m deployfix.client_packaging build --live --zip
python -m deployfix.client_installer install \
       dist/artifacts/deployfix-client-linux-x86_64-<版本>.zip \
       --root ~/.local/share/deployfix
~/.local/share/deployfix/deployfix version        # 装好的入口
~/.local/share/deployfix/uninstall.sh             # 卸载（数据目录保留）
```

| 步骤 | 实测结果 |
|---|---|
| 构建 | linux-x86_64｜472 文件 / 223.6 MB｜三条冒烟全过（含产物自起引擎 HTTP 200） |
| 安装 | 476 文件 / 223.6 MB｜自检通过｜入口 `deployfix` + `uninstall.sh`｜清单 `platform=linux-x86_64` |
| 装好的入口 | `version` → `妙手（DeployFix）v0.31.1`；`templates --json` → 20 个模板（数据文件进包了） |
| 界面路径 | `client --url-only` → `http://127.0.0.1:8988`（**独占一行**）→ 页面 HTTP 200；本机无显示环境 → `窗口后端：none`（降级链第二/三档） |
| 卸载 | 安装目录删除、**数据目录保留** |

**免 root、不改 PATH、不写 shell 配置** —— 与 Windows 侧同一套纪律（同一份测试覆盖两条分支）。

## 7.4 系统级安装（`.deb`，需要 root）（v0.33.0）

上面 7.3 是**免 root 的 per-user 安装**；要给"全机所有用户"装，用发行版包：

```bash
python -m deployfix.linux_package build dist/build/client-linux-x86_64/dist/DeployFix
#   → dist/artifacts/deployfix-client-linux-x86_64-<版本>.deb
sudo dpkg -i dist/artifacts/deployfix-client-linux-x86_64-<版本>.deb   # 这一步需要 root（发行版规矩）
deployfix                                            # 装好了：命令行入口
sudo apt remove deployfix                            # 卸载程序与桌面入口
```

| | per-user（`client_installer`） | 系统级（`.deb`） |
|---|---|---|
| 落点 | `~/.local/share/deployfix` | `/opt/deployfix` + `/usr/bin/deployfix` |
| 要 root | **不要** | 要（`sudo dpkg -i`） |
| 谁用 | 单用户、无管理员权限 | 系统管理员、多用户机器 |
| 数据 | `~/.deployfix`（每用户一份） | 同样 `~/.deployfix`（**卸载不动**） |
| 桌面入口 | 无 | `/usr/share/applications/deployfix.desktop` |

**两条纪律在包里也成立**：`Depends` 留空（自带运行时）、**容器后端不写进依赖**（ADR-3）；
GUI 的 GTK 栈只放 `Suggests`。实测（真产物）：`.deb` 61.9 MB，`dpkg-deb -x` 解出来直接跑
→ `v0.33.0`。详见 [client-packaging.md](../client-packaging.md) §10。

## 7.2 真 Windows 端到端验收（v0.26.0）

上面 7.1 是 Linux；这一节是**真 Windows 11**（免管理员）跑同一件事 —— P1 的最后一公里
此前只在 Linux 上验过，于是**一上真机就抓到两个"用户第一眼就撞上"的 bug**。

```
装（带开始菜单快捷方式）→ 状态 → 用装好的入口跑 → 双击启动 → 卸载（保留数据）
```

| 步骤 | 真机结果 |
|---|---|
| 摊开产物 | 578 个文件 → `%LOCALAPPDATA%\DeployFix\app\DeployFix` |
| 装后自检 | ✔ 用**装好的产物**跑 `templates --json`（数据文件确实跟着进包了） |
| 开始菜单 | ✔ `…\Start Menu\Programs\DeployFix.lnk`（`--shortcut` 才建） |
| 清单 | `install.json`：583 文件 / 155.0 MB / 每文件 sha256 / `data_dir` 指向 `~/.deployfix` |
| 装好的 `.cmd` 入口 | ✔ `妙手（DeployFix）v0.26.0` |
| 双击 `.vbs` 入口 | ✔ 原生窗口可见（修复前**隐形**，见下） |
| 卸载 | ✔ 安装目录删除、数据目录**保留**（要一起删加 `--purge`） |

### ① 双击入口的窗口是"隐形"的（修复前：双击之后屏幕上什么都没有）

`.vbs` 存在的理由是"双击不闪黑窗"（`WshShell.Run(cmd, 0, False)`，样式 0 = 隐藏）。
但 Win32 规定：**进程第一次调用 `ShowWindow` 时，传入的 nCmdShow 会被忽略，改用启动方在
`STARTUPINFO.wShowWindow` 里给的值** —— pywebview（WinForms）的 `Form.Show()` 恰好就是第一次，
于是窗口被改写成"隐藏"：**进程在跑、引擎在跑、WebView2 起来了、窗口也建出来了，就是不可见**。

同一份已安装产物 A/B 实测：

| 启动方式 | 主窗口 | 用户能看到吗 |
|---|---|---|
| 直接 `DeployFix.exe` | `WS_VISIBLE=True` | ✅ |
| `wscript DeployFix.vbs`（修复前） | `WS_VISIBLE=False` | ❌ 什么都没有 |
| `wscript DeployFix.vbs`（修复后） | `WS_VISIBLE=True` | ✅ |

修法保留"不闪黑窗"：由**应用自己**在窗口建出来之后把它显示出来（此时已过"第一次 ShowWindow"）。
三条纪律：窗口本来就可见时**什么都不做**（不抢焦点）；只认**自家进程 + `WindowsForms10` 类**
（IME/控制台/WebView2 内部窗口不碰）；后台 daemon 线程 + 超时放弃 + **绝不抛**。

> 这类故障**光看"进程活着 + 端口在听"是查不出来的** —— 端口在听、窗口不可见，一切"看起来正常"。
> 必须问 `IsWindowVisible`（`winhost._enum_windows()`）。

### ② 装到一半被打断 → 再装不该被自己的护栏挡住

护栏本身是对的：目标目录非空且没有 `install.json` → **拒装**（防止误删用户目录）。
但"我们自己装到一半"（复制完、清单还没写时断电/Ctrl-C）留下的目录恰好长这样，
于是再装被挡，提示还是"已存在且**不是本安装器的目录**"。修法：认自家产物
（启动器/README/安装日志/`app/`）→ 明确告知"检测到未完成的安装"后清理重装；
**不认识的目录仍然拒装**。

## 8. 已知限制

- **SmartScreen 未验**：`.vbs`/`.lnk`/开始菜单、双击启动、卸载已在真 Windows 上过了一遍
  （v0.26.0）；但**未签名**的产物被 SmartScreen 拦截的体验（"更多信息 → 仍要运行"）
  以及从 U 盘/网络下载的 Mark-of-the-Web 场景仍未实测（签名按用户决定暂缓，ADR-8b）；
- **自动替换已补上（v0.34.0；v0.36.0 起按形态分派）**：`deployfix update --download --apply`
  （或离线的 `--from <包>`）会自己走完"摊开新包 → 先验 → 旧目录改名挪走 → 新版本装进来 → 验版本 →
  失败回滚"。**Linux 上一个文件都不用你管**（客户端开着也能换，真机验过）；
  **Windows 上客户端开着时换不动**（系统不让改正在用的安装目录名）—— 这时它**一个文件都不动**，
  改为准备 `<root>\.update\apply.cmd`：关掉妙手后双击它（它会等进程退出再换），
  或关掉后重跑那条命令。**另外两种 Linux 形态的更新动作不一样**：AppImage（单文件）
  是**换掉那个文件**、`.deb`（系统级）是**下载校验后把 `sudo dpkg -i` 给你**（提权永不代跑）。
  仍可继续用"重跑 install-client 覆盖安装"的老办法（幂等）。
  细节与真机证据见 [release.md](../release.md) §5、[windows.md](../windows.md) §16；
- **不注册卸载入口**：Windows「应用和功能」里看不到（不写注册表是刻意的取舍），卸载靠
  `uninstall.cmd`；
- **不做增量**：每次安装/更新都是整包铺开（~83 MB 压缩 / ~155 MB 落盘）。
