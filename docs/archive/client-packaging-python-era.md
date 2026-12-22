# 归档：`client-packaging.md` 的 Python 时代内容（截至 v0.56.44 前后）

> 归档时间：2026-09-29 ｜ 归档来源：`docs/client-packaging.md` ｜ 现行文档：[docs/client-packaging.md](../client-packaging.md)、[docs/client-install.md](../client-install.md)
> 归档原因：打包链已经从 PyInstaller 换成 **Go 交叉编译** —— 引擎包是 Go 单文件 zip、客户端是 Go 客户端 zip（`DeployFix/DeployFix.exe`）、安装器是 Go 单文件 exe（`D54`/`D55`/`D56`）；PyInstaller 的 spec / `HIDDEN_IMPORTS` / `tree_assets()` / `sys.executable` 那一族坑随 `D45` 退出发行链。（**产物命名与目录标准、两档构建纪律仍然现行**，活文档里留着。）
> 说明：本文件只作历史留档，**不再随代码更新**；Python 版按 `DECISIONS` `D52` 仍作为保留备份（`src/deployfix/client_packaging.py` / `linux_package.py` 与 `dist/artifacts/**` 一个字节都没动），只是不再进发行链。
> 整理口径：原 `docs/client-packaging.md` 的**正文全在这里**（标题已降一级、指向同级活文档的相对链接已改成 `../`）。**§2 / §2.1 / §2.1.1（命名与目录标准、两档、只留当前版本）与 §12 的"macOS 至今没有产物"在活文档里同样成立**，归档的是"PyInstaller 怎么打、三平台各自的坑、当时量到什么"。

---

## 1. 两个产物，别搞混

| | 引擎分发包 `packaging.py` | **客户端产物 `client_packaging.py`（本文）** |
|---|---|---|
| 产物 | 目录 + zip（`engine` 启动器） | **自带解释器的可执行文件 + 依赖目录** |
| 目标机要有 Python 吗 | **要**（安装器/远程 agent 提供） | **不要** |
| 用途 | 免管理员安装器落盘、远程 agent 推包 | 用户"双击就能用"的客户端 |
| 体积 | ~20 MB | ~60–120 MB（含解释器与 GUI 依赖） |

两者都保留：远程目标机上不可能保证有 GUI 环境，也不该传 100MB 过去。

## 2. 平台纪律：**只能在目标平台本机构建**

PyInstaller **不交叉编译**。

- Windows 的 `妙手.exe` **只能在 Windows 上构建**（在 WSL/Linux 上构建出来的是 Linux 产物）；
- 清单里如实写上 `platform`（`windows-x86_64` / `linux-x86_64` / `macos-arm64`），
  别让产物冒充另一个平台的东西；
- 跨平台发布的办法是**在各自平台上各构建一次**（CI 矩阵，见 §8）。

### 2.1 产物命名与目录标准（v0.56.44）

规则只有一条，写在 `src/deployfix/artifacts.py` 里（**五个构建器都从它取名字与落点**）：

```
deployfix-<kind>-<platform>-<arch>-<version>[.<ext>]
```

| 片段 | 取值 | 例子 |
|---|---|---|
| `kind` | `client` / `setup` / `engine` | `client` |
| `platform` | `windows` / `linux` / `macos` | `linux` |
| `arch` | `x86_64` / `arm64` | `x86_64` |
| `version` | 与 `pyproject.toml` 一致，**必填**（没有"无版本"的产物） | `0.56.44` |

- **引擎分发包不带平台**：它是纯 Python 包、与平台无关 → `deployfix-engine-<版本>.zip`；
- 目录分两类：**交付物** `dist/artifacts/`（能直接给人下载的东西）、
  **中间产物** `dist/build/<kind>-<平台>/`（PyInstaller 的 `build/`、`dist/`、冒烟残留，随时可删
  —— 删掉它**不会**丢交付物）；
- **v0.56.53 起构建分两档**（用户 2026-09-18 定：中间版本不发行）：
  - **默认档（每轮收尾）**：`build` 不带 `--zip` → 只落 `dist/build/`（`engine/`、
    `client-<平台>/dist/DeployFix/`），**用这份产物做真机验收**；不打包交付物、不跑渠道；
  - **正式档（用户点名"正式构建/出包/发行"）**：带 `--zip` 等 → 打包到 `dist/artifacts/`，
    加渠道与装机，最后按 §2.1.1 覆盖式清理。
- 平台词表统一 `windows|linux|macos` + `x86_64|arm64`：`darwin` 归一成 `macos`、`aarch64`
  归一成 `arm64`。**老键仍然认**（`PLATFORM_ALIASES` + `release.package_for()` 的别名回退）——
  已经装出去的客户端 `install.json` 里写的是 `darwin-arm64` 这类旧词，改名不能把它们变成"更新不了"；
- 唯一例外是 `.deb`：**文件名**走我们的词表（…`-linux-x86_64-0.56.44.deb`），
  **包内部的 `Architecture:`** 仍然是 Debian 的 `amd64`（那是 dpkg 的规范，不是我们的）；
- **装完之后的名字是另一套合同**：一键安装器把肚里的引擎包铺到安装根时仍然叫
  `<安装根>\engine.zip`（界面「首次推送引擎」与 `/api/v1/remote/bundle` 就认这个名字），
  引擎分发包自己的交付物名（`deployfix-engine-<版本>.zip`）只在"分发/下载"这一侧成立。

#### 2.1.1 目录里**只留当前版本**（v0.56.46 起；v0.56.53 起只在**正式档**做）

产物名带版本号 → 每次**正式构建**都会**新增**文件（一个版本 ≈ 700 MB，`release/` 里还有一份副本）。
所以正式档收尾的最后一步必须**覆盖式清理**：`dist/artifacts/` 全树（含 `release/` 副本、
`apt/pool/` 里的旧 deb、`winget/`）只保留**当前版本**的交付物，非当前版本一律删除。
（默认档只构建到 `dist/build/`，不产出交付物，也就没有可清理的东西。）

现成脚本（判据 = 文件名里的 `X.Y.Z` 与当前版本不一致；无版本号的清单文件不动，
删完还会核对 `release/versions.json` / `winget/*.yaml` / apt 索引是否都指向当前版本）：

```bash
python D:\.new_project\_scratch\prune_artifacts.py <版本>            # 真删
python D:\.new_project\_scratch\prune_artifacts.py <版本> --dry-run  # 只报告
```

> 为什么是"只留最新"而不是"都留着"：用户 2026-09-16 明确要求
> 「每次都覆盖构建，文件夹中只保留最新版本的构建产物」。旧版本要留作回滚点时必须**显式说明**，
> 默认不留。（`dist/build/` 是中间产物，另按 §2.1 的第一条随时可删。）

v0.56.44 真机构建出的交付物（名字即合同，`dist/artifacts/`）：

| 文件 | 平台 | 谁消费 |
|---|---|---|
| `deployfix-client-windows-x86_64-0.56.44.zip` | Windows | 安装器 / 更新器 / `install-client` |
| `deployfix-setup-windows-x86_64-0.56.44.exe` | Windows | 用户双击（内嵌客户端 zip + 引擎 zip） |
| `deployfix-client-linux-x86_64-0.56.44.zip` | Linux | 同上（Linux 侧） |
| `deployfix-client-linux-x86_64-0.56.44.deb` | Linux | `dpkg -i` / apt 仓库 |
| `deployfix-client-linux-x86_64-0.56.44.AppImage` | Linux | 单文件、免安装 |
| `deployfix-engine-0.56.44.zip` | 平台无关 | 远程推送引擎 / 安装器内嵌 |

## 3. 构建

```bash
uv sync --all-extras --group dev          # 需要 dev 组的 pyinstaller

# 基础构建 + 冒烟（version / templates --json）
# 不写 --out 就走标准落点：中间产物 dist/build/client-<平台>/
uv run python -m deployfix.client_packaging build

# 加强冒烟：用临时 DEPLOYFIX_HOME 真起一次引擎，验证 HTTP 200 与页面
uv run python -m deployfix.client_packaging build --live --zip

# 正式分发形态（不带控制台窗口、带图标）
uv run python -m deployfix.client_packaging build \
    --windowed --icon assets/deployfix.ico --zip
```

产物结构（onedir，**不是** onefile）：

```
dist/build/client-linux-x86_64/           中间产物目录（--out 可改）
├── client.spec              生成的 spec（可手工 `pyinstaller client.spec` 排障）
├── client-bundle.json       清单：平台/版本/文件数/体积/数据文件数/冒烟结果
└── dist/DeployFix/
    ├── DeployFix            可执行文件（Windows: DeployFix.exe）
    ├── _internal/           解释器 + 依赖 + **deployfix/web/static、intake/templates、services**
    └── …

dist/artifacts/deployfix-client-linux-x86_64-0.56.44.zip    ← `--zip` 的交付物（名字带平台与版本）
```

为什么 onedir 而不是 onefile：启动快（不必每次解压到临时目录）、增量更新简单、
杀软误报更少。交付时整体压 zip（`--zip`）。

## 4. 数据文件：不靠人肉清单

PyInstaller 只跟代码走，**不会**自动带上 `intake/templates/*.toml`、`services/*.toml`、
`web/static/index.html`。这些由 `tree_assets()` **遍历源码树**得出（`*.py` 之外全是资产），
并有契约测试：

- `test_tree_assets_covers_all_non_python_files`：源码树里每个非 `.py` 文件都必须在打包清单里；
- 后果很具体：少一个模板 = 用户模板库少一项；漏 `index.html` = 打开白屏。

## 5. 冒烟：构建完必须跑真产物

不冒烟的打包等于"看着像成功"。默认两条只读检查：

| 检查 | 证明什么 |
|---|---|
| `DeployFix version` | 产物能启动、依赖收全了 |
| `DeployFix templates --json` | **资产真的进包了**（≥2 个模板；开发机上永远看不出来） |

`--live` 再加一条最重的：用**临时 `DEPLOYFIX_HOME`**（不碰用户引擎）跑
`DeployFix client --url-only` → 解析出界面地址 → `GET /` 必须 200 且含 `DeployFix` → 停引擎、清临时目录。
这条同时验证了**打包后的引擎子进程拉起路径**（见 §6 的坑）。

## 6. 打包才会暴露的三个坑（都已修并有回归）

1. **`sys.executable` 不是 Python 了**（最致命）：`engine.start()` 原本用
   `[sys.executable, "-c", "…serve(…)"…]` 起引擎前台进程；打包后 `sys.executable` 是产物自己，
   `-c` 会命中 `__main__` 的"无参数=起客户端壳"分支 → 子进程又开一个壳、又抢同一个端口，
   引擎永远起不来。修法：`engine.self_command()` 在 `sys.frozen` 时改走**子命令**
   `[<产物>, engine, serve, host, port]`（回归：`tests/test_engine.py::test_self_command_frozen_mode_uses_subcommand`）。
2. **spec 里的相对路径按"仓库根"解析**：用包目录的父级（`…/src`）做基准会解析成
   `src/intake/…`，报 `Unable to find '…/src/intake/templates/elasticsearch.toml'`。
   修法：spec 里 `ROOT` = 仓库根，`pathex=[ROOT/'src']`，datas 与入口都相对 `ROOT`。
3. **动态 import 要显式声明**：`deployfix.client`（无参数入口才导）、`deployfix.setup_wizard`、
   `uvicorn.lifespan.on` 等 PyInstaller 静态分析看不到，进 `HIDDEN_IMPORTS`；
   `pywebview`/`pystray`/`PIL` 用 `collect_all` 收子模块与数据（缺了就在无 GUI 构建机上静默跳过，壳自动降级）。

## 7. Linux 上的额外注意（v0.32.0 起：P4 第一片）

Linux 产物**不是"顺便能构建"**，而是同一套代码在 Linux 上真能装能跑（本轮实测，见 §9）：

- **不需要 root**：产物自带解释器，装到 `~/.local/share/deployfix`（XDG），启动器是 `deployfix` sh 脚本；
- **原生窗口要系统 GUI 绑定**：`pywebview` 在 Linux 需要 GTK/QT 的 Python 绑定（如 `python3-gi` +
  WebKit2GTK）。**没有也不影响使用**：壳按降级链退到系统浏览器 / 打印地址（本机无显示环境，
  实测走的就是这一档，`窗口后端：none`）；
- **`--url-only` 的输出是脚本契约**：地址**独占一行、无后缀**（v0.32.0 修：以前是
  `✓ 界面地址 http://…（窗口后端：none）`，脚本切词会把中文括号带上，直接拿去 urlopen 会炸）；
- **体积比 Windows 大**（472 文件 / 223.6 MB vs 578 文件 / 155 MB）：Linux 侧带进来的
  系统库/依赖闭包不同（Windows 侧 WebView2 等由系统提供）。

## 8. Windows 上的额外注意

- `pywebview` 在 Windows 用**系统自带 WebView2**（Win10/11 预装）；若目标机没有，
  壳自动退浏览器（降级链见 [client-shell.md](../client-shell.md) §2）；
- 首次运行 Windows 防火墙可能弹窗（本机回环不需要放行；只有绑 `0.0.0.0` 才需要）；
- **未签名**：`妙手.exe` 会被 SmartScreen 拦一次（"更多信息 → 仍要运行"），
  也可能被杀软误报 —— 用户已知并**暂缓签名**（ADR-8b），正式分发前必须补；
- 打包机必须是 `uv sync` 后的干净状态（与引擎分发包同一条纪律）。

## 9. 实测记录（本仓库环境，非模拟）

构建机：WSL2 Ubuntu-22.04 / Python 3.10.12 / PyInstaller 6.22.2。

```
$ uv run python -m deployfix.client_packaging build --live --zip
构建平台：linux-x86_64（PyInstaller 不交叉编译，产物只属于此平台）
中间产物：dist/build/client-linux-x86_64
✓ 产物：dist/build/client-linux-x86_64/dist/DeployFix/DeployFix
  版本 0.16.0｜472 文件｜223.5 MB｜数据文件 20 项
  ✓ 冒烟 version：妙手（DeployFix）v0.16.0
  ✓ 冒烟 templates --json：（16 个模板全在包里）
  ✓ 冒烟 client --url-only（含 HTTP 200 + 页面）：http://127.0.0.1:8989 → 200
✓ 交付物 zip：dist/artifacts/deployfix-client-linux-x86_64-0.16.0.zip
```

> 路径与文件名按 **v0.56.44 的命名标准**书写（§2.1）；当次构建时落点是旧的
> `dist/client/`、zip 名里没有版本 —— 内容不变，只是名字统一了。

**那条 `--live` 冒烟的价值**：它用临时 `DEPLOYFIX_HOME`（不碰用户的引擎），
但**产物里的引擎子进程、HTTP 面、`index.html` 全是真的** —— 正是它证明了
"打包后 `sys.executable` 起引擎"这条路已经修好（`http://127.0.0.1:8989 → 200` 是产物自己起的引擎）。

### 9.1 v0.32.0 复跑（Linux 产物 + 一键安装一条龙）

```
$ python -m deployfix.client_packaging build --live --zip
构建平台：linux-x86_64　　版本 0.31.1｜472 文件｜223.6 MB｜数据文件 20 项
  ✓ 冒烟 version：妙手（DeployFix）v0.31.1
  ✓ 冒烟 templates --json（数据文件跟着进包）
  ✓ 冒烟 client --url-only：http://127.0.0.1:8988 → 200
✓ 交付物 zip：dist/artifacts/deployfix-client-linux-x86_64-0.31.1.zip
（中间产物：dist/build/client-linux-x86_64/dist/DeployFix/）

$ python -m deployfix.client_installer install <zip> --root <用户目录>
✓ 已安装到 …（476 个文件，223.6 MB）｜自检：通过
  入口：…/deployfix、…/uninstall.sh　　清单：platform=linux-x86_64
$ …/deployfix version           → 妙手（DeployFix）v0.31.1
$ …/deployfix templates --json  → 20 个模板（数据文件确实进包了）
$ …/deployfix client --url-only → http://127.0.0.1:8988（独占一行）→ 页面 HTTP 200
$ …/uninstall.sh                → 安装目录删除、数据目录保留
```

即：**装完就能用**这条在 Linux 上同样成立（免 root、不改 PATH、不写注册表）。

体积对比（同一台机器）：

| 构建方式 | 文件数 | 体积 |
|---|---|---|
| 默认（含 pywebview/pystray/PIL） | 472 | 223.5 MB |
| `--no-client-extra` | 264 | 220.4 MB |

即 GUI 依赖只占 ~3 MB（大头是 FastAPI/uvicorn/pydantic/httpx 等运行时），
所以**没有理由**为了体积把它们拿掉。Linux 上 pywebview 需要系统 GTK/QT 绑定才能开窗
（本机没有 → 壳自动降级到浏览器/打印地址，冒烟照样通过），这正是降级链的设计意图。

## 10. 系统级安装包：`.deb`（v0.33.0，P4 第二片）

产物（onedir）能直接跑，但"给系统管理员装"要的是发行版包。`linux_package.py` 把产物打成 `.deb`：

```bash
# 构建（免 root；staging 走系统临时目录，成品落到 dist/artifacts/）
python -m deployfix.linux_package build dist/build/client-linux-x86_64/dist/DeployFix
#   → dist/artifacts/deployfix-client-linux-x86_64-0.56.44.deb
# 看包内容（不装）
python -m deployfix.linux_package inspect dist/artifacts/deployfix-client-linux-x86_64-0.56.44.deb
dpkg-deb -c dist/artifacts/deployfix-client-linux-x86_64-0.56.44.deb | head
# 安装（这一步才需要 root —— 发行版的既定规矩）
sudo dpkg -i dist/artifacts/deployfix-client-linux-x86_64-0.56.44.deb
```

`--out` 显式给了就照给的来（此时文件名是 Debian 老样子 `deployfix_<版本>_<arch>.deb`，
给"按发行版惯例命名"的外部渠道用）；不给就走上面那套标准名。

包内布局与元数据：

| 落点 | 内容 |
|---|---|
| `/opt/deployfix/` | 整份产物（自带 CPython 与全部 Python 依赖） |
| `/usr/bin/deployfix` | 启动器：`exec "/opt/deployfix/DeployFix" "$@"` |
| `/usr/share/applications/deployfix.desktop` | 桌面入口（应用菜单搜「妙手」） |
| `/usr/share/doc/deployfix/README.txt` | 用法 / 可选件 / 卸载说明 |
| `Depends` | **空** —— 产物自带运行时；**容器后端绝不进依赖**（ADR-3） |
| `Suggests` | `gir1.2-webkit2-4.0, python3-gi`（GUI 原生窗口，**只建议不自动拉**） |

**实测（真产物，223.6 MB 载荷）**：`.deb` 61.9 MB（压到 28%）｜`Installed-Size: 228990`｜
包内 596 条目｜`dpkg-deb -x` 解出来直接跑 → `妙手（DeployFix）v0.33.0` + 模板数据齐全。

### 两个真机才暴露的坑（都已修 + 有回归测试）

1. **`dpkg-deb: control directory has bad permissions 777`** —— 本仓库在 Windows 挂载盘
   （`/mnt/d`，9p/DrvFs）上，那里 **chmod 是空操作、目录恒为 0777**，而 `dpkg-deb` 要求
   `DEBIAN` 在 0755..0775。修法：**staging 默认放系统临时目录**（POSIX 权限），成品再拷回
   `out_dir`；并加护栏，`work_dir` 指到权限不可控的地方时给人话错误（不是 dpkg 的原始报错）。
2. **版本号算成了 `0.0.0`** —— onedir 产物根目录**只有** `DeployFix` 与 `_internal/`，
   **没有** `client-bundle.json`，只读清单就退化成 0.0.0。修法：`artifact_version()`
   **直接问产物**（跑 `<exe> version`，正则取版本 —— 输出是 `妙手（DeployFix）v0.31.1`，
   版本号粘在中文尾部，按空格切词拿不到，client_installer 在 v0.18.0 踩过同一个坑），
   清单只在存在时作为快捷路径。

## 11. 单文件 AppImage（v0.35.0，P4 第三片）

`.deb` 是"管理员给全机装"，AppImage 是"用户下载一个文件就能跑"——**不安装、不要 root**：

```bash
# 构建（需要 mksquashfs；runtime 从 GitHub 取，sha256 钉死在代码里）
python -m deployfix.linux_package appimage dist/build/client-linux-x86_64/dist/DeployFix
#   → dist/artifacts/deployfix-client-linux-x86_64-0.56.44.AppImage
# 直接跑（可执行位已有；FUSE 不可用时加 --appimage-extract-and-run）
dist/artifacts/deployfix-client-linux-x86_64-0.56.44.AppImage --help
```

它就是一个文件：前面 944 KB 是 **type2 runtime**（负责 FUSE 挂载 + 拉起 `AppRun`），
后面是 `mksquashfs -comp zstd` 压出来的载荷。里面长这样：

| AppDir 内 | 内容 |
|---|---|
| `AppRun` | 启动脚本（见下：**先解包到缓存再 exec**） |
| `deployfix.desktop` | 桌面入口（集成工具按它建菜单项） |
| `deployfix.png` / `.DirIcon` | 图标（`assets/deployfix.png`，`scripts/make_icon.py` 可重生成） |
| `opt/deployfix/` | 整份产物（与 `.deb` 的落点同名同构，少一个心智模型） |

**为什么不用 `appimagetool`**：它自己也是个 AppImage（还得解包/FUSE），而我们要的就是
"`mksquashfs` + runtime 拼起来"这一件事 —— 少一个网络依赖，且 runtime 的哈希能**钉死在代码里**。

### 三个真机才暴露的坑（都已修 + 有回归测试）

1. **引擎在 AppImage 退出后会"活着但不干活"**（最重的一个）：AppImage 是 FUSE **只读挂载**，
   主进程一退 runtime 就卸载它；而我们的引擎是**脱离父进程**的常驻子进程，它跑的是挂载点里的
   可执行文件 —— 实测结果是 `client --url-only` 之后**引擎 pid 还在、界面 HTTP 0 响应**
   （最糟的失败形态：看起来在跑，其实不通）。
   修法：`AppRun` **先把载荷复制到 `~/.cache/deployfix/appimage-run/<指纹>/` 再 exec**，
   从稳定路径运行。缓存键是载荷主程序的 md5（只是缓存键，**不是安全校验**），
   同一版本只解一次、**旧版本目录会被清掉（只留一份）**，AppImage 文件本身也能随便挪。
   （顺带救了另一种场景：`--appimage-extract-and-run` 解到 `/tmp`，被清理时就地阵亡。）

2. **权限归一化不能看"源文件有没有执行位"**：本仓库在 Windows 挂载盘上（`/mnt/d`），
   那里**所有文件都是 0777**，于是第一版把**图标也打成了可执行**（`unsquashfs -ll` 一看便知）。
   改成**按角色判**：只有 `AppRun` 与主程序 0755，其余一律 0644，目录 0755（共享库靠 dlopen 加载，
   不需要执行位 —— 产物跑得起来就是证据）。

3. **`unsquashfs` 少了 `-o` 直接报错**：镜像前面是 runtime，从 0 开始找会得到
   `Can't find a valid SQUASHFS superblock`。载荷偏移 = **runtime ELF 的末尾**
   （`e_shoff + e_shentsize*e_shnum`）；`inspect_appimage()` 按 ELF 头算，
   本机验收又用 runtime 自己的 `--appimage-offset` 独立复算一遍，**两条路必须相等**。

### 网络与离线

runtime 从 `github.com/AppImage/type2-runtime` 取（**下载即执行**的东西，所以
`APPIMAGE_RUNTIME_SHA256` 钉死在代码里，不匹配就拒绝使用）。到 GitHub 的网络可能被掐
（本机实测过 `SSL_read: unexpected eof` 与读超时），所以失败信息里直接给出两条离线出路：
`--runtime <本机文件>`（哈希对得上才用；`--allow-unpinned-runtime` 才放行别的）或
预先把校验过的文件放进 `~/.cache/deployfix/appimage/runtime-<arch>`。

## 12. 后续（未做）

- **macOS 产物**：**至今没有构建过**（PyInstaller 不交叉编译，而本仓库没有 mac 机器）——
  代码侧准备好了（平台词表 `macos-x86_64` / `macos-arm64`，测试钉住三平台矩阵与
  "打包/安装器标识一致"），**但没有任何 macOS 交付物存在**，别在发布说明里当成"已支持"。
  在 mac 上构建的命令与 Linux 一模一样（名字会自动变成 `deployfix-client-macos-arm64-<版本>.zip`）：

  ```bash
  # 在 macOS 上（Apple Silicon 得 arm64 的 Python；Intel 机器自然得到 macos-x86_64）
  uv sync --all-extras --group dev
  uv run python -m deployfix.client_packaging build --windowed --live --zip
  #   → dist/artifacts/deployfix-client-macos-arm64-<版本>.zip（onedir 产物在 dist/build/ 下）
  uv run python -m deployfix.client_installer install <zip> --root ~/Applications/DeployFix
  ```

  两处 macOS 专有注意：产物用 `--icon assets/deployfix.icns`（`--icon` 也吃 `.png`，
  PyInstaller 会转）；壳走 pywebview 的 Cocoa 后端，开窗失败时仍会自动降级到浏览器（§6）。
- **CI 平台矩阵**（windows/macos/ubuntu 各构建一次）；本仓库目前**只在开发机上手工构建**；
- **Flatpak**：需要 manifest + runtime 仓库，未做；
- 安装包包装（.exe 安装器 / .pkg）；
- **图标**：已补 `assets/deployfix.png|ico`（AppImage 用；Windows 产物可传 `--icon`）；
- **换壳（Tauri）**：P4 原计划里的"同一份 UI 换壳"仍未做 —— 目前三平台都走 Python 壳（ADR-8）。
