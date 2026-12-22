# 发布与更新通道（v0.17.0 起；v0.34.0 补上"自动替换"）

> 状态：**内容核对到 v0.56.85**（首次落地 v0.17.0）｜文档地图：[README.md](../README.md)
> ⚠ **这页有 v0.56.87 / v0.56.90 / v0.56.91 / v0.56.93 四轮的补记**（`dist/artifacts/` 的实况与 `D71` 的关闭），
> 见 §3/§6 里的「2026-10-13 订正」段 —— **未做全页逐条重核**，页眉版本号照实保留。
> **一句话：发一个版本要动哪些地方的清单（版本号、产物、渠道、主安装），以及"用户装的是产物不是 git 仓库"。**
>
> **维护（改动时看这段）**：
> - ⚠ **版本号三处同步**（`pyproject.toml`、界面 `UI_VERSION`、`roadmap.md` 顶部阶段行；`uv.lock` 只在动 Python 依赖时跟）—— 2026-10-23 订正，原写「五处」是把已归档的 `src/deployfix/__init__.py` 也算进去了；收尾仪式以 `handoff/PLAYBOOK.md` 为准；
> - ⚠ 发行链现在是 **Go**：Setup.exe 由 `_scratch/build_setup_release.sh` 编出（`src/cmd/deployfix-setup`），
>   判据五条（PE `subsystem==2` / `--selftest` 的 `payload.embedded==ok` / 双击真起向导 / winget sha256 一致 / 装机验收 PASS）；
> - ⚠ **主安装版本要写进 `handoff/CURRENT.md`**；产物的**真机验收**不能省；
> - Python 时代的发布内容已归档：[archive/release-python-era.md](../archive/release-python-era.md)。

> **可交互配图（架构图工作台）**：[图：发行数据链——从源码到用户机器（数据流图）](../.archify/dataflow-release-artifact-chain-20261014-150000/release-artifact-chain.html)
> —— 源码 → 两档构建 → 六件交付物 → 清单与渠道 → 用户机器校验安装（失败回滚）画成 standalone HTML，含 sha256 校验与更新检查两条支线。

---

## 目录

1. 它解决什么 ｜ 2. 发布侧 ｜ 3. 清单格式（`versions.json`）
4. 客户端侧：配置（`[update]` 四个键） / 三种触达方式
5. 应用（`--apply`）：三种安装形态，三种更新动作 ｜ 6. apt 仓库（`.deb` 的分平台更新通道）
7. 安全与纪律 ｜ 8. 已知限制 ｜ 9. 相关文件（Go 侧）

## 1. 它解决什么

装完不是终点：用户手里的客户端会一直旧下去。这一层让**客户端自己知道**有新版本，
并在你同意时**真的把它换掉**。

```text
发布侧（维护者机器）                          客户端（用户机器）
构建产物（三平台各自构建）──┐
                           ├─→ publish ──→ versions.json + 包 ──→ 放到静态地址
                           ┘                                            │
                                                                       ▼
                                    壳启动后台查一次（超时 5s、TTL 节流、失败静默）
                                    deployfix update [--download]        （知道 + 下载校验）
                                    deployfix update --download --apply  （真的换掉，v0.34.0）
                                    deployfix update --from <包>         （离线/内网换）
```

## 2. 发布侧

**Go 侧已实现**（包内命令体，`src/internal/release/`）：
`release.Publish`（`publish.go:52`，把一个构建好的产物发布成"包文件 + `versions.json`"）、
`release.BuildRepo`（`apt.go:491`，apt 索引）、`release.CheckUpdate`（`update.go:62`，查更新）、
`release.ApplyUpdate`（`apply.go:276`，三形态应用），
以及 `release.RunMain` / `release.RunMainRepo`（`main.go:47` / `:254`，参数解析 + 文案 + 退出码）。

**进程入口已于 2026-10-08 补齐**（第十七批 · T1 轨）：`src/cmd/deployfix-release`（对标
`python -m deployfix.release`）与 `src/cmd/deployfix-release-repo`（对标 `python -m deployfix.release_repo`），
构建脚本 `_scratch/round_p4/build_dev_tools.sh`（产物落 `dist/gobuild/`）。于是现在两条路都能走：

```bash
# Go 入口（现在的正路）
deployfix-release publish <产物> --version <版本> --base-url <前缀> --notes <说明>
#   → dist/artifacts/release/（包副本 + versions.json）
deployfix-release-repo build <某个 .deb>    # → dist/artifacts/apt/

# Python 参考实现（已归档，仅作对照；跑之前先解包）
bash python-reference/extract.sh
python -m deployfix.release publish <产物> --version <版本> --base-url <前缀> --notes <说明>
```

> ⚠ **渠道脚本自 2026-10-12 起调 Go 工具**（在册候选 ②）：`_scratch/channels_wsl_<版本>.sh` /
> `channels_win_<版本>.py` 原先调 `python -m deployfix.release|release_repo|win_installer` ——
> `src/deployfix` 归档后（`D72`）那是**死链**。新脚本调 `dist/gobuild/` 里的
> `deployfix-release` / `deployfix-release-repo` / `deployfix-win-installer`；
> 那几个入口**不补闸门缺省**，所以脚本自己 export 三道闸门
> （`DEPLOYFIX_RELEASE_ALLOW_WRITE` / `_ALLOW_NETWORK` / `DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS`，
> 第三条是 apt 那一步要真起 `dpkg-deb`）。配方与真机判据见 `handoff/PLAYBOOK.md` §7.2。
>
> 接线的**唯一锚点文本**登记在 `src/internal/release/notmigrated.go` 的 `NotMigratedModules` 里
> （要接什么、为什么现在接不了、`harden_streams` / `safe_print` 缺在哪）。
> **`deployfix update …` 不是这一条** —— 它早在第十二批（S2 轨）就接进 CLI 了（见 §4/§5）。

产物目录与渠道的纪律来自 `DECISIONS` `D52`（Python 版那份产物是**保留备份**）：Go 侧的构建产物
**默认**落 `dist/gobuild/`，正式档才由用户明确点名搬进 `dist/artifacts/`（`D54`/`D71`）。
⚠ **2026-10-13 v0.56.93 起**：`dist/artifacts/` 里已是**清一色的 Go 路 0.56.93 六件**（v0.56.90 是 Linux 两件第一次进正式档；v0.56.91 是界面主题重设计那版；v0.56.93 是删掉第三个接入口那版）；
Python 时代那批（0.56.55 的 `.deb`/AppImage、0.56.61 的四件）在正式档动手前
**已按 `D52` 备份到仓库外** `python-backup-0.56.61/`（**不许删**），随后被 prune 覆盖式清理。

## 3. 清单格式（`versions.json`）

**两代并存，而且这是加法** —— 老客户端只读顶层那几个字段，新客户端按自己的形态挑。
**当前写出来的就是 schema 2**（`src/internal/release/release.go:47` 的 `ManifestSchema = 2`）。
下面这份是**现场从 `dist/artifacts/release/versions.json` 抄下来的实况**（**0.56.93 那一版**，
2026-10-13 第三轮正式档（删掉「＋ 接入另一个仓库」第三个入口那版），包名与哈希按原文，长哈希截断）：

```json
{
  "schema": 2,
  "version": "0.56.93",
  "channel": "stable",
  "released_at": "2026-10-13T15:19:15Z",
  "base_url": "https://example.com/deployfix/dl",
  "packages": {
    "linux-x86_64": {
      "url": "https://example.com/deployfix/dl/deployfix-client-linux-x86_64-0.56.93.zip",
      "sha256": "9b4b3db3605821b6…",
      "size_bytes": 14178534,
      "file_count": 0,
      "format": "zip",
      "name": "deployfix-client-linux-x86_64-0.56.93.zip",
      "notes": "Linux 客户端产物（zip 形态）",
      "formats": {
        "appimage": { "…": "deployfix-client-linux-x86_64-0.56.93.AppImage / 14555640 / e8576a95…" },
        "deb":      { "…": "deployfix-client-linux-x86_64-0.56.93.deb / 12393352 / 697f9b8b…" },
        "zip":      { "…": "同上顶层那份" }
      }
    },
    "windows-x86_64": {
      "url": "https://example.com/deployfix/dl/deployfix-client-windows-x86_64-0.56.93.zip",
      "sha256": "eff2808db1095126…",
      "size_bytes": 14828331,
      "file_count": 0,
      "format": "zip",
      "name": "deployfix-client-windows-x86_64-0.56.93.zip",
      "notes": "Windows 客户端产物（zip 形态）",
      "formats": { "zip": { "…": "同上顶层那份" } }
    }
  },
  "notes": "Windows 客户端产物（zip 形态）"
}
```

> ⚠ **Linux 侧是 v0.56.90 起才三形态齐的**：`D71` ④ 当时规定"渠道只发 zip 形态"，
> 因为 `.deb` / AppImage 那两件**只能由冻结的 Python 树编出 0.56.55**
> （半真话的清单不能发）。2026-10-13 两件 Go 路产物进 `dist/artifacts/` 之后，
> `linux-x86_64` 的 `formats` 里**同时有 `appimage` / `deb` / `zip`** —— 上面这份实况即是。
> 上面那段 0.56.61 的旧实况已随 prune 删除（`D52` 的备份在仓库外 `python-backup-0.56.61/`）。

> 与上面这份实况的**三处对不上**（原来那段示例里的写法，已按实况改）：
> ① `schema` 是 **2** 不是 1；② **顶层没有 `min_version`** —— 它是**可选**字段，
> 只有发布时显式给了才写（`release.go:377` 那句 `payload.Set("min_version", …)` 在非空时才生效，
> 解析侧在 `release.go:292`）；③ `packages.<平台>` 里除了顶层那份默认包，
> 还多一份 **`formats`** 子对象（`release.go:349`/`:363`）。
> ⚠ **2026-10-13 顺手修掉一处渲染缺陷**：这段后面原有一截**孤立的 `  }` / `}` / 收尾围栏**
> （早先某次改示例时留下的尾巴，没有开头的 json 围栏）—— 它把此后所有正文都吞进了代码块。
> 已删除；本文档的三反引号围栏数现在是偶数。

- `version`：清单版本（客户端**按数字比较**，不是字符串比较 —— `0.10.0 > 0.9.0`）；
- `min_version`（**可选**）：低于它的客户端提示**必须升级**（不写就是没有这条约束）；
- `packages.<platform>`：平台键用 `internal/artifacts` 那一套词表（`windows-x86_64` /
  `linux-x86_64` / `macos-arm64`；**旧的 `darwin-arm64`、`linux-aarch64` 仍然能被解析** ——
  归一化后再走别名回退，所以改了词表也不会让老客户端"更新不了"）；
- 平台没有自己的包时**仍然提醒有新版本**（只是没有下载地址），不装作无事发生；
- **schema 2 的 `formats`**（`zip` / `deb` / `appimage` 三形态，`release.go:73` 的 `Formats`）
  已由 `release.Publish` 写出：默认包**只由 zip 设定**（老客户端拿到最容易用的那一种），
  非 zip 形态只进 `formats`（见 `src/internal/release/publish.go:52` 的 `Publish`
  与它在 L134 调的 `variantsTable`）。

## 4. 客户端侧

### 配置（`src/internal/config/default_config.toml` 的 `[update]` 段，四个键）

```toml
[update]
manifest_url = ""                 # 例：https://example.com/deployfix/versions.json；留空 = 完全不联网检查（默认）
enabled = true                    # 显式关掉（离线环境/合规要求）
ttl_s = 86400                     # 多久内不重复检查（秒）；0 = 每次启动都查
channel = "stable"                # 渠道标记（仅供清单过滤，客户端不强制）
```

> ⚠ 那个文件里 `manifest_url` 上面的一行注释**还写着 Python 时代的
> `python -m deployfix.release publish`** —— 配置文件的注释不属本文可改范围，
> **以本文 §2 为准**（现在那条命令的 Go 对位物是 `deployfix-release publish`）。

### 三种触达方式

| 方式 | 行为 |
|---|---|
| 双击启动（客户端壳） | **后台**查一次，结论打印一行；查不到/超时就当没有（**等它的上限是 5s**：`clientshell.UpdateNoticeTimeoutS = 5.0`；**单次 HTTP 的**超时是 `release.DefaultCheckOptions()` 的 3.0s） |
| `deployfix client --check-update` | 同上（可选） |
| `deployfix update [--check] [--force] [--download] [--json]` | 手动：查 + 可选下载校验 |
| `deployfix update --download --apply [--root <安装目录>]` | 一条命令走完：查 → 下载 → sha256 校验 → **应用**（按安装形态自动分派，见 §5） |
| `deployfix update --from <包 zip/deb/AppImage/目录> [--root <安装目录>]` | **离线/内网**：不联网，直接应用本地这个包 |
| `deployfix update ... --form zip\|deb\|appimage` | 强制取某种形态的包（缺省按本机安装形态认） |

结论也会落到 `$DEPLOYFIX_HOME/update.json`（`release.go:51` 的 `StateName`；
`deployfix update --json` / 界面/脚本可读），下次启动不必再发请求。
`manifest_url` 没配时那句提示会**点名** `[update].manifest_url`。

## 5. 应用（`--apply`）：三种安装形态，三种更新动作

**"更新客户端"在三种安装形态下根本不是同一件事**。Go 侧按安装形态自动分派
（`src/internal/release/apply.go`；`--form` 可强制）。**认形态的顺序是判据的一部分**
（`update.go:292` 的 `InstallationForm`，从上往下第一条命中即返回）：

| 次序 | 认出来的是什么 | 判据（都是事实） |
|---|---|---|
| 1 | `appimage` | `$APPIMAGE` 环境变量非空（type2 runtime 一定会设它） |
| 2 | `zip` | 安装根里有 `install.json`（先看"自己是从哪装出来的"，再看平台默认安装位置） |
| 3 | `deb` | `/opt/deployfix/DeployFix` 这个文件在（`DebPayloadDir` + `ArtifactDirName`），**或** `dpkg -s deployfix` 回 `Status: install ok installed` |
| — | 认不出（源码运行） | 回空串 ⇒ 取清单**默认形态**（一般是 zip） |

| 本机形态 | 更新动作 | 全自动？ |
|---|---|---|
| `appimage` | **换掉那个文件**（先验后换 + 原子替换 + 失败回滚） | ✅ 是 |
| `deb` | 下载 + 校验，然后**把 `sudo dpkg -i` 交给你** | ❌ 提权步骤（ADR-7 永不代跑） |
| `zip` | **改名换位**原地替换（`keep_root` 那条路） | ✅ 是（Windows 上客户端开着时先准备 `apply.cmd`） |
| 认不出（源码运行） | —— | 取清单**默认形态**（一般是 zip） | —— |

三条纪律（都还在，逐条有回归）：**先验后换**（坏包不许换废客户端）、
**回滚要真能回**（旧目录改回原名、`install.json` 一起改回）、**至多留一份旧目录**。

**Windows 上有一条硬边界**：只要还有进程从安装里跑着，**目录级改名就被系统拒绝**
（`WinError 5`，真机探针 P1–P7 逐条量过）。这时它**一个文件都不动**，改为准备
`<root>\.update\apply.cmd`（**纯 ASCII**、不删自己所在的 `.update`）：关掉客户端后双击它，
它会等 `DeployFix.exe` 全部退出再用 `.update\payload` 里那份新产物完成替换。
**不是"没做成"，是两步做成**；Linux 上一步到位。

## 6. apt 仓库：`.deb` 的分平台更新通道

Go 侧实现是 `src/internal/release/apt.go`（`BuildRepo` 在 L491 / `InspectRepo` 在 L767；
`RepoEntryKind = "apt-repo"`，`DefaultSuite = "stable"`，`DebPackageName = "deployfix"`，
`DebPayloadDir = "/opt/deployfix"`），布局与 Python 版逐项一致。
**下面是 `dist/artifacts/apt/` 的现场实况**（**2026-10-13 v0.56.93 正式档之后** `ls`）：

```text
pool/main/d/deployfix_0.56.93_amd64.deb         ← 包（按包名首字母分桶；pool 里那份按 apt 惯例改名）
dists/stable/main/binary-amd64/Packages         ← 索引（582 B）
dists/stable/main/binary-amd64/Packages.gz      ← 索引（gzip，513 B）
dists/stable/Release                            ← 索引的哈希（apt 会核，1198 B）
README.txt                                      ← 加源命令 + 未签名的说明
```

> 索引内实测：`Package: deployfix` / `Version: 0.56.93` / `Architecture: amd64` /
> `Filename: pool/main/d/deployfix_0.56.93_amd64.deb` / `Size: 12393352` /
> `SHA256: 697f9b8bd4181a57…`（与交付物一致）。
> > **2026-10-08 那次的实况**（历史）：`pool/main/d/deployfix_0.56.55_amd64.deb`
> > —— Python 时代那一份。已随 prune 删除，备份在仓库外 `python-backup-0.56.61/`。

**签名（如实说）**：本项目**没有签名密钥**（ADR-8b，用户决定），所以仓库是**未签名**的，
客户端必须写 `[trusted=yes]` —— "跳过签名校验"。**索引哈希照样校验**（`trusted=yes` 不豁免哈希）：
把 `Packages.gz` 改坏，`apt update` 会失败并列出它从 `Release` 里读到的期望哈希。
没有签名 = 传输完整性有保障、**来源真实性没有保障**，上线前必须补。

> ⚠ **2026-10-13 订正（本节开头那句"仍是 0.56.55"已作废）**：`dist/artifacts/` 里现在
> （v0.56.93 正式档之后）是 **Go 路产物 0.56.93**（`.deb` 12.4 MB / AppImage 14.6 MB），
> Python 时代那两份已随 prune 删除、备份在仓库外。打包器自 2026-10-08 起就是 Go 的
> —— `deployfix-linux-package build|appimage|inspect`
> （命令体 `src/internal/install/linux/main.go::RunMain`，金标域 `linux_package`）⇒
> `DECISIONS` `D71` ② **已关闭**：不仅能重出，而且已经出了、已经进了正式目录。

> ⚠ **2026-10-11 v0.56.87 订正（把上面那句"只剩还没做过"补上实况）**：
> **已经做过了** —— `.deb`（`deployfix_0.56.85_amd64.deb`，12392172 B）与 AppImage
> （`deployfix-0.56.85-x86_64.AppImage`，14551544 B）都在 WSL 里用 Go 打包器真构建成功，
> 并逐条核过产物（`dpkg-deb -c` 权限位 / `unsquashfs -o <偏移> -ll` 清单 / AppImage 免 FUSE 直跑）。
> **"没进 `dist/artifacts/`"≠"没做出来"**：前者是正式档纪律，且那个目录里躺着 `D52`
> 要原样保留的 Python 版备份。本轮同时修掉两个"只有真出包才暴露"的缺陷：
> ① `.deb` 启动器落成 0644（装完敲 `deployfix` 得 `Permission denied`）；
> ② AppImage runtime 钉在上游**可变标签** `continuous` 上（2026-09-28 被原地重发布）⇒
> 哈希必然漂、真出包 100% 报"拒绝使用未校验的 runtime"；现已改钉不可变 tag `20251108`。
> 逐条真机证据见 roadmap v0.56.87 行与 [client-install.md](client-install.md) §5。

> ⚠ **2026-10-13 订正（"零消费者"这条缺口已补上）**：v0.56.87 那两件是**手工**跑
> `deployfix-linux-package` 出的，仓里**没有任何脚本**会调它 —— 唯一的现成生产者
> `_scratch/build_wsl_v05653.sh:38-39` 走的是 **Python 老路**
> （`python -m deployfix.linux_package build|appimage`），指向 `D72` 后已不存在的
> `src/deployfix` ⇒ **死链**。现已新增 **`_scratch/build_linux_packages.sh`**
> （Go 路、取代那条死链）并实测出包：
>
> ```bash
> bash _scratch/build_linux_packages.sh            # → _scratch/build/linux_packages/<版本>/
> ```
>
> 实测（v0.56.89）：`.deb` 12392256 B、AppImage 14543352 B（v0.56.91 正式档那次：`.deb` **12392684 B**、AppImage **14559736 B**；v0.56.93 正式档：`.deb` **12393352 B**、AppImage **14555640 B**，载荷偏移同样 **944632**）。真机判据四条全过 ——
> ① 包内 `/usr/bin/deployfix` = **0755**（`dpkg-deb -c`）；② 解到 ext4 直跑 `version`
> 得 **rc=127**（≠126：可执行、目标 `/opt/deployfix/DeployFix` 不在，权限位正确）；
> ③ AppImage 免 FUSE 直跑打 `妙手（DeployFix）v0.56.89` rc=0；
> ④ 载荷偏移 **944632**（与 `Deps.AppImageOffset` 公式一致，前 944632 字节是 runtime）。
> 脚本自带"跑前/跑后 `dist/artifacts` 指纹逐字节相同"的断言（v0.56.89 那次是 `c9355f5d…` 未变；
> v0.56.90 正式档之后这棵树的基线先变成 `b593ee8c…`；**v0.56.91 正式档再 prune 一次**（删 10 个 0.56.90 条目 / 192.1 MB）后是 **`2efb5a66…`**；**v0.56.93 正式档又 prune 一次**（删 10 个 0.56.91 条目 / 192.1 MB）后是 **`897339bf…`**，同样都是**有意**做的 prune）。
> **注意**：脚本缺省只写到 `_scratch/build/`，**要发行仍需走正式档**（见 `PLAYBOOK` §7.2）。

## 7. 安全与纪律

- **必须有 sha256**：下载后逐字节校验，**清单没写 sha256 就拒绝安装**
  （"没有校验"不等于"通过校验"）；校验不过的文件**当场删掉**，不留坏包。
- **签名暂缓（ADR-8b，用户决定）**：当前只做完整性校验。真正的**来源真实性**需要清单与包签名
  （`minisign`/`cosign`/Windows EV 证书），上线前必须补 —— 这是本层最重要的未完成项。
- **默认关闭**：`manifest_url` 留空就不发任何请求（离线/合规环境友好）。
- **检查不阻塞、不报错**：超时 3s、任何异常一律当"没有更新"；启动路径上永不为它多等。
- **替换前先验、失败必回滚**；**换不动就明说，绝不半换**；**不提权**（不写系统目录、不装服务）。

## 8. 已知限制

- **发布侧的 CLI 入口 2026-10-08 已补齐**（`deployfix-release publish …` / `deployfix-release-repo build …`；
  它们**不是** `deployfix` 命令树的子命令 —— 参考实现里 `release` 也从来不是，冻结树一个字没动）；
- **Windows 上"客户端开着"时不能原地换**（`WinError 5`）：两步做成（见 §5）；
- **无签名**：只校验完整性，不校验来源（见 §6）；
- **无增量更新**：每次整包下载；要省流量得先有分块/差分机制；
- **无灰度/渠道分发**：`channel` 字段已进清单，但客户端不按渠道过滤（只有一个源）；
- **不自动"静默"更新**：替换只在显式跑 `--apply` 时发生（用户知情；后台只做"提醒"）；
- **`--apply` 需要装后自检通过**：包里的产物必须能跑 `version` / `templates`，否则宁可拒绝也不替换；
- **`.update\` 要人工清一次**：延迟替换跑完后那个目录还在（脚本正在里面跑，不能自删），
  下次应用会顺手清 —— 也可以直接删。

## 9. 相关文件（**Go 侧**，路径都在 `src/` 之下）

| 文件 | 作用 |
|---|---|
| `src/internal/release/publish.go` | `Publish`（L52）：产物 → 发行目录（`versions.json` 合并、schema 2 的 `formats`） |
| `src/internal/release/release.go` | 清单读写 / 版本比较 / `[update]` 段读取 / 常量表（`ManifestSchema = 2`、`Formats`、`StateName`） |
| `src/internal/release/update.go` | 检查节流（`CheckUpdate` L62）/ 下载校验（`DownloadPackage` L217）/ `InstallationForm`（L292）/ `FindArtifactExe`（L492） |
| `src/internal/release/apply.go` | 三形态应用（`ApplyUpdate` L276 / `ApplyAppImageUpdate` L459 / `ApplyDebUpdate` L579）/ 延迟替换（`PrepareDeferredApply` L97 / `DeferredScriptText` L55） |
| `src/internal/release/apt.go` | `BuildRepo`（L491）/ `InspectRepo`（L767）（apt 索引与 `Release` 哈希） |
| `src/internal/release/main.go` | 包内命令体（`RunMain` L47 / `RunMainRepo` L254）—— 进程入口见 `src/cmd/deployfix-release` / `deployfix-release-repo`（2026-10-08 补齐） |
| `src/internal/release/notmigrated.go` | 那张登记表**已归零**（`NotMigratedIsEmpty()` 回真）—— 原"入口没接"一条随两个 cmd 入口销账，判据在 `src/acceptance/41` ⑤.1b |
| `src/internal/clientshell/clientshell.go` | 壳启动时的后台检查（`UpdateNotice`，上限 `UpdateNoticeTimeoutS = 5.0`） |
| `src/internal/cli/run_update.go` | `deployfix update [--download] [--apply] [--from] [--root] [--form]` |
| `src/testdata/golden/release/`、`src/testdata/golden/releaseapply/` | 金标域（发布 / 应用的逐字对账） |
| `src/acceptance/66` | 交付物与装机链的真机验收（产物名 / 布局 / PE / 真装 / 入口 / 安装器肚子） |
| `src/acceptance/41` | 钉住 `release` 的未迁移登记（⑤.1a 逐项点名 / ⑤.1b **归零**已被翻过；⑤.2-⑤.3 钉 `NotMigratedError` 类型仍认得出） |

> ⚠ 上面这些路径**相对仓库根都带 `src/` 前缀**（2026-10-07 布局变更）；
> 表里行号是 2026-10-08 的现场实测值，代码一动就会漂 —— 按**函数名**搜更稳。
