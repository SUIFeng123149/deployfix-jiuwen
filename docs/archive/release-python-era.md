# 归档：`release.md` 的 Python 时代内容（截至 v0.56.44 前后）

> 归档时间：2026-09-29 ｜ 归档来源：`docs/release.md` ｜ 现行文档：[docs/release.md](../release.md)、[docs/client-install.md](../client-install.md)
> 归档原因：这一层**机制**（`versions.json` 两代 schema、三形态更新动作、apt 仓库、安全纪律）已经整块迁进 Go（`internal/release`），但**照着 Python 工具链写的那些命令与实测**过时了 —— 构建/发布侧现在是 `_scratch/round_batch16/blockD/build_{engine,client}_release.sh` + `_scratch/build_setup_release.sh`，且 `deployfix release publish …` **在 Go 里还敲不到**（进程入口未接，见 §9）。活文档讲的是"现在是什么"。
> 说明：本文件只作历史留档，**不再随代码更新**；Python 版按 `DECISIONS` `D52` 仍作为保留备份（`src/deployfix/release.py` / `release_repo.py` 一个字节都没动），只是不再进发行链。
> 整理口径：原 `docs/release.md` 的**正文全在这里**（标题已降一级、指向同级活文档的相对链接已改成 `../`）。**纪律性的内容（§7）与清单格式（§3 schema 1 / §5 schema 2）在活文档里同样成立** —— 归档的是"当时怎么跑、当时量到什么"。

---

## 1. 它解决什么

装完不是终点：用户手里的 `妙手.exe` 会一直旧下去。这一层让**客户端自己知道**有新版本，
并在你同意时**真的把它换掉**。

```
发布侧（维护者机器）                          客户端（用户机器）
client_packaging build --zip ──┐
                               ├─→ release publish ──→ versions.json + 包  ──→ 放到静态地址
release publish                ┘                                              │
                                                                             ▼
                                          壳启动后台查一次（TTL 节流、失败静默）
                                          deployfix update [--download]          （知道 + 下载校验）
                                          deployfix update --download --apply     （真的换掉，v0.34.0）
                                          deployfix update --from <包>            （离线/内网换）
```

## 2. 发布侧：一条命令产出发行目录

```bash
# 1) 先构建产物（必须在目标平台本机，见 client-packaging.md）
uv run python -m deployfix.client_packaging build --windowed --zip
#   → dist/artifacts/deployfix-client-windows-x86_64-<版本>.zip

# 2) 发布成发行目录（zip + versions.json）
uv run python -m deployfix.release publish \
    dist/artifacts/deployfix-client-windows-x86_64-0.56.44.zip \
    --version 0.56.44 \
    --base-url https://example.com/deployfix/dl \
    --notes "客户端可执行产物 + 更新通道" \
    --file-count 472
# 不写 --out 就落 dist/artifacts/release/
```

产物：

```
dist/artifacts/release/
├── deployfix-client-windows-x86_64-0.56.44.zip   可直接下载的包（带版本）
└── versions.json                                 更新清单（客户端读它）
```

> 发布目录里那份包是**从产物目录拷过来的副本**（`publish` 会复制，原交付物留在
> `dist/artifacts/` 不动）。`versions.json` 里 `packages.<平台>` 的键用平台词表
> `windows-x86_64` / `linux-x86_64` / `macos-arm64`；**下载 URL 末段就是标准文件名**
> （带版本），所以旧的 `base_url` 目录可以同时放多个版本的包而不打架。

**多平台要分平台各自构建后再发布**（PyInstaller 不交叉编译）：第二次发布
**不会**冲掉第一个平台的条目（`publish` 会合并既有 `versions.json`）。

把整个发行目录放到 `[update].manifest_url` 指向的位置即可（HTTP 静态目录 / 内网共享 /
GitHub Release 附件 + 一个固定 URL 均可）。

## 3. 清单格式（`versions.json`）

```json
{
  "schema": 1,
  "version": "0.56.45",
  "channel": "stable",
  "released_at": "2026-09-16T12:55:31Z",
  "base_url": "https://example.com/deployfix/dl",
  "notes": "更新说明（客户端会显示）",
  "min_version": "0.56.0",
  "packages": {
    "windows-x86_64": {
      "url": "https://example.com/deployfix/dl/deployfix-client-windows-x86_64-0.56.45.zip",
      "sha256": "0b07e9…",
      "size_bytes": 77066281,
      "file_count": 1508,
      "name": "deployfix-client-windows-x86_64-0.56.45.zip"
    }
  }
}
```

> 这份是 **schema 1** 的老形状（老客户端只读顶层这几个字段）；新形状见 §5 的 schema 2（带 `formats`）。
> 注意**文件名里带版本**（v0.56.44 起的命名标准）：同一个 `base_url` 目录里可以并存多个版本，不会互相覆盖。

- `version`：清单版本（客户端**按数字比较**，不是字符串比较 —— `0.10.0 > 0.9.0`）；
- `min_version`（可选）：低于它的客户端提示**必须升级**；
- `packages.<platform>`：平台标识与产物清单里的一致（`windows-x86_64` / `linux-x86_64` /
  `macos-arm64`；**旧的 `darwin-arm64`、`linux-aarch64` 仍然能被解析** —— 归一化后再走别名回退，
  所以改了词表也不会让老客户端"更新不了"）；同 OS 但架构不同名时，客户端会退到"同 OS 的第一个包"；
- 平台没有自己的包时**仍然提醒有新版本**（只是没有下载地址），不装作无事发生。

## 4. 客户端侧

### 配置

```toml
[update]
manifest_url = "https://example.com/deployfix/dl/versions.json"   # 留空 = 完全不联网检查（默认）
enabled = true
ttl_s = 86400        # 多久内不重复检查
channel = "stable"
```

### 三种触达方式

| 方式 | 行为 |
|---|---|
| 双击启动（`python -m deployfix` / 打包产物） | **后台线程**查一次，结论打印一行；查不到/超时就当没有 |
| `deployfix client --check-update` | 同上（可选） |
| `deployfix update [--force] [--download] [--json]` | 手动：查 + 可选下载校验 |
| `deployfix update --download --apply [--root <安装目录>]` | 一条命令走完：查 → 下载 → sha256 校验 → **应用**（按安装形态自动分派，见 §5） |
| `deployfix update --from <包 zip/deb/AppImage/目录> [--root <安装目录>]` | **离线/内网**：不联网，直接应用本地这个包 |
| `deployfix update ... --form zip\|deb\|appimage` | 强制取某种形态的包（缺省 `auto` = 按本机安装形态认） |

结论也会落到 `$DEPLOYFIX_HOME/update.json`（`deployfix update --json` / 界面/脚本可读），
下次启动不必再发请求。

### 实测（本仓库，真 HTTP + 真包 + 真 hash，非模拟）

```
1) check     → {"available":"99.0.0","platform":"linux-x86_64","size_bytes":87361770,"required":false}
2) download  → ✓ 已下载并校验（83.3 MB，真 zip 真 sha256）
3) 状态文件   → update.json 记下 checked_at / latest / update.available
4) 篡改 sha256 → ✗ 下载失败：sha256 不匹配（期望 ffff… 实际 0b07…），**残留文件为空**
5) 清单缺 sha256 → ✗ 下载失败：清单里没有 sha256：拒绝安装未校验的包
6) 坏地址/离线 → ✓ 静默"已是最新"，退出码 0（不影响使用）
```

跑法见 `docs/release.md` 与 `python -m deployfix.release publish ...`；
第 2 步之后的状态文件、第 4/5 步的拒绝行为都是**对真产物 zip** 得出的结论。

## 5. 应用（`--apply`）：三种安装形态，三种更新动作（v0.34.0 → v0.36.0）

先认清一件事：**"更新客户端"在三种安装形态下根本不是同一件事**。命令按
`installation_form()` 自动分派（`--form` 可强制）：

| 本机形态 | 怎么认出来的（判据都是事实） | 更新动作 | 全自动？ |
|---|---|---|---|
| `appimage` | `$APPIMAGE` 存在（type2 runtime 一定会设） | **换掉那个文件**（先验后换 + 原子替换 + 失败回滚） | ✅ 是 |
| `deb` | `dpkg -s deployfix` 说装好了，或 `/opt/deployfix/DeployFix` 在 | 下载 + 校验，然后**把 `sudo dpkg -i` 交给你** | ❌ 提权步骤（ADR-7 永不代跑） |
| `zip` | 安装目录里有 `install.json`（`client_installer` 写的） | **改名换位**原地替换（见下） | ✅ 是（Windows 上客户端开着时先准备 `apply.cmd`） |
| 认不出（源码运行） | —— | 取清单**默认形态**（一般是 zip） | —— |

清单（`versions.json`）的 **schema 2** 支持"同一平台多种形态"：

```json
"packages": {
  "linux-x86_64": {
    "url": "…/deployfix-client-linux-x86_64-0.56.44.zip",   // ← 默认包（老客户端只读这几个字段）
    "sha256": "…", "size_bytes": 87531571, "format": "zip", "name": "…zip",
    "formats": {
      "zip":      { "url": "…", "sha256": "…", "name": "…zip" },
      "deb":      { "url": "…", "sha256": "…", "name": "deployfix-client-linux-x86_64-0.56.44.deb" },
      "appimage": { "url": "…", "sha256": "…", "name": "deployfix-client-linux-x86_64-0.56.44.AppImage" }
    }
  }
}
```

**这是加法**：老客户端（只认顶层 `url`/`sha256`）读 schema 2 照样拿到 zip 那一种；
新客户端按自己的形态挑，挑不到就退回默认包（**不会因为"清单里没有我这种形态"就装作没更新**）。
发布侧也是加法：三种形态**分三步**构建、分三次 `publish`（`--format` 认形态），谁也不冲掉谁。

### 5a. zip 形态（一键安装）：改名换位

"知道有新版本"到"机器上真的换了"之间的那一步。核心约束只有一条：
**用户可能正开着客户端**——`app/` 里的 exe 与 `_internal/` 里的文件正被用着，
"先删再装"会失败，删一半更会把正在跑的实例弄瘸。

所以用**改名换位**（rename-swap）：

```
① 摊开新包 → 先跑一遍它自己的 `version`   ← 坏包/跑不起来/版本对不上：直接放弃，**没碰过现有安装**
② root/app/  →  root/app.old-<旧版本>      ← 改名，不是删除
③ 把新包装进 root（client_installer.install(..., keep_root=True)：铺文件 + 写清单 + 装后自检）
④ 版本对不上 → 删掉新装的、把 app.old-* 与 install.json 都改回来（**回滚**），如实回报
⑤ 成功 → 尽量删掉旧目录（还占着就留着，**下次应用时自动清理**）
⑥ 挪不动旧目录 → **不许硬来**：现有安装原样不动，改为准备 `.update\apply.cmd`（见下）
```

**三条纪律**：

- **先验后换**：更新最容易出的事故是"一个坏包把用户的客户端换废"，
  所以新包必须先自己跑起来、版本与清单一致，才允许动现有安装；
- **回滚要真能回**：装的过程抛异常、或装完版本不对 → 旧目录改回原名、`install.json` 改回旧版本。
  *这里踩过一个"看起来对、其实空转"的坑*：`client_installer.install` 默认会先 `rmtree(root)`
  再铺 —— 那会把更新器刚改名让位的 `app.old-*` **一起删掉**，备份没了，`backup.rename(app_dir)`
  只是静默失败。真机的真实安装路径才发现（注入式失败测不到它）。修法：给 install 加
  `keep_root=True`（更新器专用：不清根目录，并要求旧 `app/` 已被挪走），
  回滚时连 `install.json` 一起改回；两条新测试专门盯这个；
- **至多留一份旧目录**：`app.old-*` 在下次应用时清掉，不会越积越多。

**`--root` 决定"当前版本"按谁算**（真机验收挖出来的）：给了 `--root` 就拿**那份安装的
`install.json` 版本**去比清单，而不是跑命令的这个二进制的版本 —— 否则「拿新客户端升级一个旧安装」
（旧版本自己还没有 `--apply`，这正是升级路上的常态）会被判成"我已是最新"，
**一条命令什么都不做还退出 0**。

**`--from <包>` 支持 zip / deb / AppImage / 目录**（按类型分派到上面三条路），目录源会被摊成
与 zip 相同的布局（顶层一个产物目录）—— `--from <产物目录本身>` 以前会被平铺进 staging，
`install` 于是把 exe 记成 `app/<临时目录名>/DeployFix`，一路走到**装后自检**才报
"找不到已安装的程序"（报错指不到病因）。

### 5b. appimage 形态：换文件

AppImage 是**自包含的单文件**，所以更新就一件事：**把那个文件换掉**（这也正是 AppImage 的
惯例）。同样是"先验后换"，但每一步都为"它是个文件"量身定做：

```
① 下载的新文件拷到**同目录**的 <名字>.new（同一文件系统，os.replace 才是原子的）
② 结构检查：ELF 开头（AppImage 的 runtime 头）—— 误把 zip 当 AppImage 会在这里被拒
③ 真跑一次 `<new> version`：能跑起来 + 版本与清单一致才继续（跑不起来/r不出版本 → 删掉 .new，
   **现在用的那份一动不动**）
④ 原子换位：current → <名字>.old，<new> → current（第二步失败就把旧的换回来）
⑤ 成功后删掉上一份 .old（**至多留一份** —— 不然每升级一次多占 66 MB）
```

**为什么不"先删再写"**：写到一半断电/被 kill，用户就没有客户端了；`.new` + `os.replace`
让"旧的在、新的也在，换位是一瞬间"。

### 5c. deb 形态：下载校验，命令交给你

系统级安装要 root，而 ADR-7 定死了**提权步骤永不代跑**。所以我们把能做的都做掉
（下载 + sha256 校验 + `ar` 头检查 + 读出包内版本 + 校验版本与清单一致），
然后把这一步**明明白白地**交出来：

```
$ deployfix update --download --apply --form deb
⇢ 已下载并校验，需要你执行：sudo dpkg -i /home/u/.deployfix/updates/deployfix_0.36.0_amd64.deb
  · 已下载并校验：…（62.0 MB）
  · 包内版本：0.36.0
  · 系统级安装需要管理员权限 —— 按 ADR-7 我们不代跑提权命令
```

退出码是 **1**（这一步确实还没应用，不装作成功），但要跑什么是明确的、可复制的。

> **更好的路：配一次 apt 源，之后归发行版管** —— 上面那条是"单机一次性"。
> 系统级形态真正该用的是包管理器：`release_repo` 能把 `.deb` 发布成静态 **apt 仓库**，
> 管理员配一次源，之后 `sudo apt update && sudo apt upgrade` 就能升级（详见 §6）。

### 实测：Linux/WSL2（真产物 + 真安装 + 真进程，非模拟）

`_scratch/linux_update_accept.py`：

```
1) 装「旧版本」：v0.33.0 产物 zip → 真安装器装到 /tmp/.../DeployFix（清单 0.33.0，入口自报 0.33.0）
2) 旧客户端自查：查到 9.9.9、下载并校验通过；试 --apply → No such option（现役版本本来就没有）
3) 让旧安装**跑起来**：真起引擎进程（占着旧 app/ 里的文件）
4) 新版本一条命令：目标安装 …（当前 0.33.0）→ 有新版本 0.33.0 → 9.9.9（224MB）
   → 已下载并校验 → 已更新 0.33.0 → 9.9.9（· 旧版本挪到 app.old-0.33.0 · 已更新到 9.9.9）
5) 独立复核：install.json = 9.9.9、装好的入口自报 9.9.9、**运行中的旧引擎 pid 仍活**、旧目录已清理
6) 再来一次：✓ 已是最新（9.9.9），无需替换
7) 反面：坏包（写着 "definitely not a zip" 的文件）→ 退出码 1、
   原因「更新包打不开：BadZipFile」、安装还是 9.9.9、入口照常可用
```

第 4 步的关键证据是**替换发生在别人正跑着的时候**，运行中的实例没被打断（第 5 步复核 pid 仍活）。
（9.9.9 是从打过版本补丁的源码**真构建**出来的第二个产物，不是假文件。）

### 实测：Windows（这里有一条硬边界，必须说清楚）

`_scratch/win_rename_probe.py` 把"Windows 上到底能不能原地换"逐条探明白了：

```
P1 没有任何进程从安装里跑   → app/ → app.old-p1            ✅ 能改
P2 引擎在跑（命令从别处发起）→ app/ → app.old-p2            ❌ PermissionError WinError 5
P3 引擎在跑                 → app/DeployFix/ → …old        ❌ WinError 5
P4 引擎在跑                 → 运行中的 exe 改名              ✅ 能改（镜像带 FILE_SHARE_DELETE）
P5 引擎在跑                 → 被映射的 _internal/*.pyd 改名  ✅ 能改
P6 引擎在跑                 → 同名覆盖写在用的 .pyd          ❌ Permission denied
P7 停掉引擎后               → app/ → app.old-p7            ✅ 能改
```

结论：**Windows 上只要还有进程从安装里跑着，目录级改名就被系统拒绝**
（这就是"运行中也能换"在 Windows 上**不成立**的那部分；Linux 上成立）。
所以 v0.34.0 在 Windows 上不硬来，而是准备"退出后自动替换"：

```
客户端开着时：deployfix update --from <包> --root <root>
  ✗ 未应用更新：客户端正在运行，Windows 上换不动正在用的安装目录 —— 已准备好
     <root>\.update\apply.cmd：关掉妙手后双击它……现有安装**原样未动**。
  · 已准备好「退出后自动替换」脚本：<root>\.update\apply.cmd
停下客户端（或双击 apply.cmd 后关掉它）→
  apply.cmd 先等 DeployFix.exe 全部退出 → 用 .update\payload 里那份新产物
  （**不在被替换的目录里**）执行 update --from <payload> --root <root> → ✓ 已更新 0.34.0
```

`apply.cmd` 的两条设计细节：**纯 ASCII**（cmd.exe 按代码页逐字节读批处理，
UTF-8 中文会乱码 —— 本项目在 PowerShell 上踩过同一个坑）；**不删自己所在的 `.update`**
（脚本正被 cmd.exe 读着，删它轻则报错重则半途而废），由下一次应用顺手清掉。

## 6. apt 仓库（v0.38.0）：`.deb` 的分平台更新通道

```bash
# 建仓库（不需要 root；产物是纯静态目录，扔到任何 HTTP 服务器上都能用）
python -m deployfix.release_repo build \
    dist/artifacts/deployfix-client-linux-x86_64-0.56.44.deb
#   → dist/artifacts/apt/（--out 可改）
python -m deployfix.release_repo inspect dist/artifacts/apt   # 检查索引与 Release 的哈希

# 客户端侧（Debian/Ubuntu）
echo "deb [trusted=yes] https://example.com/deployfix/apt stable main" \
  | sudo tee /etc/apt/sources.list.d/deployfix.list
sudo apt update && sudo apt install deployfix
# 之后升级就是发行版的老规矩：sudo apt update && sudo apt upgrade
```

产物布局就是 apt 的既定规矩（**pool 里那份 .deb 会按 apt 的惯例改回
`deployfix_<版本>_amd64.deb`** —— 那是 dpkg/apt 认的名字，跟我们的交付物命名是两回事）：

```
pool/main/d/deployfix_0.56.44_amd64.deb         ← 包（按包名首字母分桶）
dists/stable/main/binary-amd64/Packages(.gz)    ← 索引（dpkg-scanpackages 生成）
dists/stable/Release                            ← 索引的哈希（apt 会核）
README.txt                                      ← 加源命令 + 未签名的说明
```

**签名（如实说）**：APT 的信任链靠 GPG 签 `Release`。本项目**没有签名密钥**（ADR-8b，用户决定），
所以仓库是**未签名**的，客户端必须写 `[trusted=yes]` —— 意思是"跳过签名校验"。
**索引哈希照样校验**（`trusted=yes` 不豁免哈希）：真机验收里把 `Packages.gz` 改坏，
`apt update` 立刻失败并列出它从 `Release` 里读到的期望哈希。
没有签名 = 传输完整性有保障、**来源真实性没有保障**，上线前必须补。

### 两个真机挖出来的坑

1. **`dpkg-scanpackages` 把 warning 写到 stdout**：混进索引后 apt 直接拒绝整个源
   （`E: Encountered a section with no Package: header`）—— 只保留含 `Package:` 的段落。
2. **`Release` 里哈希段前面不能有空行**（最隐蔽的一个）：空行会终止 apt 的 tag 段，
   于是它读不到任何哈希、只丢一句 `W: No Hash entry in Release file`，
   **然后完全不校验索引** —— 本机实测：把 `Packages.gz` 改坏，`apt update` 照样成功。
   第一版就是这么写的（结构看着挺对；`apt-ftparchive release` 的产物才是对的）。
   修法：哈希段紧贴字段、四个算法都给（MD5Sum/SHA1/SHA256/SHA512），
   并按"apt 会不会当场报哈希不匹配"来验收（真机结论：会）。

### 实测（真 apt 2.4.14，临时目录里跑，**不需要 root**）

```
① 建仓库：pool 正确落位、gz 解出来等于原索引、Release 列出两个索引的 SHA256
② 真 apt：update 退出码 0 → apt-cache policy 显示 0.38.0 来自我们的源
   → apt-get --download-only install 真把包拉下来，sha256 与产物逐字节一致
③ 反面：篡改 Packages.gz 不更新 Release → apt update 失败（列出期望哈希、拒绝写入列表）
④ 我们自己的 inspect 也能指出"索引 SHA256 与 Release 不符"
```

## 7. 安全与纪律

- **必须有 sha256**：下载后逐字节校验，**清单没写 sha256 就拒绝安装**
  （"没有校验"不等于"通过校验"）；校验不过的文件**当场删掉**，不留坏包。
- **签名暂缓（ADR-8b，用户决定）**：当前只做完整性校验（防传输损坏/半截文件/被换包但清单未同步）。
  真正的**来源真实性**需要清单与包签名（`minisign`/`cosign`/Windows EV 证书），
  上线前必须补 —— 这是本层最重要的未完成项。
- **默认关闭**：`manifest_url` 留空就不发任何请求（离线/合规环境友好）。
- **检查不阻塞、不报错**：超时 3s、任何异常一律当"没有更新"；启动路径上永不为它多等。
- **替换前先验、失败必回滚**：见 §5（坏包不许换废客户端；回滚连清单一起还原）。
- **换不动就明说，绝不半换**：挪不动旧目录时**一个文件都不动**，并给出可执行的下一步。
- **不提权**：不写系统目录、不装服务（ADR-7），需要管理员权限时只打印可复制的命令。

## 8. 已知限制

- **Windows 上"客户端开着"时不能原地换**（`WinError 5`）：会准备 `.update\apply.cmd`
  等它退出后完成 —— 不是"没做成"，是**两步做成**；Linux 上一步到位（真机验过）；
- **无签名**：只校验完整性，不校验来源（见 §6）；
- **无增量更新**：每次整包下载（~80MB 级）；要省流量得先有分块/差分机制；
- **无灰度/渠道分发**：`channel` 字段已进清单，但客户端不按渠道过滤（只有一个源）；
- **不自动"静默"更新**：替换只在你显式跑 `--apply` 时发生（用户知情；后台只做"提醒"）；
- **`--apply` 需要装后自检通过**：包里的产物必须能跑 `version` / `templates`，
  否则宁可拒绝也不替换（老式/精简包可能不满足）；
- **`.update\\` 要人工清一次**：延迟替换跑完后那个目录还在（脚本正在里面跑，不能自删），
  下次应用会顺手清 —— 也可以直接删；
- **发布仍是手工**：没有 CI 矩阵与自动上传（见 client-packaging.md §8）。

## 9. 相关文件（Python 时代的落点 —— 原文标题就是「相关文件」）

| 文件 | 作用 |
|---|---|
| `src/deployfix/release.py` | 清单读写 / 版本比较 / 检查节流 / 下载校验 / `publish` / `apply_update` / 延迟替换 / CLI |
| `src/deployfix/client_installer.py` | `install(keep_root=…)`（被 `apply_update` 复用）/ `extract_zip` / 装后自检 / 卸载 |
| `src/deployfix/client.py` | 壳启动时的后台检查（`update_notice`） |
| `src/deployfix/cli/main.py` | `deployfix update [--download] [--apply] [--from] [--root]`、`client --check-update` |
| `tests/test_release.py` | 版本比较 / 清单 / 节流 / 校验 / 发布合并 / CLI |
| `tests/test_update_apply.py` | 自动替换 / 回滚 / 延迟替换 / `--root` 基线（真安装器 + 假产物，18 项） |
| `tests/test_client.py` | 更新通知的壳侧行为（后台不阻塞、异常吞掉） |
