# Windows 原生安装器（MSI，WiX）

> 状态：**内容核对到 v0.56.177**（首次落地 v0.56.177）｜文档地图：[README.md](../README.md)
> **一句话：把「双击一个自研 exe」补成「Windows 认得的安装包」—— MSI 只做壳，真正的安装仍是 `internal/install`。**
>
> **维护（改动时看这段）**：
> - 构建入口 `_scratch/build_msi_release.sh`；wxs 生成器 `_scratch/wix/gen_wxs.py`（**改模板改生成器，别手改产出的 .wxs**）；
> - 判据层仍是 `src/internal/install`（`ClientInstall` / `ClientUninstall` / `ClientCheckRootAllowed`）—— MSI **不是第二套安装逻辑**；
> - 产物名 `deployfix-msi-windows-x86_64-<版本>.msi`，落 `dist/gobuild/`（开发档，`D52` ④）；
> - 与原 `deployfix-setup-windows-x86_64-<版本>.exe`（[client-install.md](client-install.md)）**并存**，不是替换；
> - 卸载语义改过两次：**`DEPLOYFIXROOT` 必须持久化进 HKCU**，否则自定义根卸载会删默认根（见 §5.2）。

---

## 0. 结论先说：为什么是 MSI，为什么只做壳

### 0.1 现状（改造前）

交付物只有一个 **Go 单文件 exe**：`deployfix-setup-windows-x86_64-<版本>.exe`
（`go:embed` 客户端 zip + 引擎 zip，`-H=windowsgui`，自带一个本地 HTTP 安装向导）。
它能装、能卸，但从 **Windows 安装语义**看它是个「自解压程序」，不是安装包：

| 能力 | 自研 exe | 原生 MSI |
|---|---|---|
| `msiexec /i x.msi /qn` 标准静默 | 只有自定的 `/S`，语义是**我们**定的 | ✅ Windows Installer 标准行为 |
| 「应用和功能」里的那一项 | 自己写一条 HKCU 注册表字符串 | ✅ 系统按 `ProductCode` 登记 |
| 修复（`/f`）、按产品码卸载（`/x {GUID}`） | ❌ 没有 | ✅ 内建 |
| 组件引用计数 / 事务回滚 | 自己写的「失败删目录」 | ✅ Windows Installer 事务 |
| 组策略 / SCCM / Intune 分发 | ❌ 认不出 | ✅ 一等公民 |
| winget 清单 | 只能「下 exe 再静默跑」 | ✅ 认 MSI 安装行为 |
| 升级 | 自己的更新器（改名换位 + `keep_root`） | ✅ MajorUpgrade（`RemoveExistingProducts`） |

⇒ 结论：**补一份真正的 MSI**，与原 exe **并存**。exe 继续服务「个人用户双击」
（向导、代装 Docker、中文文案自足），MSI 服务「系统管理 / 批量部署」。

### 0.2 为什么 MSI 只做壳（最重要的一条设计决定）

MSI **不重新实现**「铺文件 / 写清单 / 装后自检 / 卸载」，它调用载荷里的
`DeployFix.exe install-client <zip> --root <root>` —— 也就是
[installer.md](installer.md) 描述的那套 `src/internal/install`。

理由（三条，缺一条这个设计就不成立）：

1. **单一实现**：安装布局（`<root>/app/DeployFix/DeployFix.exe`、`install.json`、`uninstall.cmd`）
   是跨版本、跨交付方式（exe / winget / zip / MSI）的共同契约。抄第二份 = 两条判据必然分叉。
2. **装后自检只有它能做**：`ClientInstall` 会用**装好的产物**在干净环境跑
   `version` + `templates --json`，验不过回滚。MSI 的 `File` 表复制做不到这件事。
3. **卸载要删的不是 MSI 的文件**：`app/` 是 zip 摊开的、`install.json` 是运行时写的，
   MSI 从来没「拥有」过它们，不能靠 `RemoveFiles` 删。

代价（诚实登记）：MSI 的「安装」实际上是 **一条 deferred 自定义动作**，所以
`msiexec /f`（修复）修不到 `app/` 里的文件 —— 修复语义等价于「重装」。
`ARPNOREPAIR=1` / `ARPNOMODIFY=1` 也直接反映这一点（「应用和功能」里只留「卸载」）。

## 1. 产物与构建

### 1.1 产物

```text
dist/gobuild/deployfix-msi-windows-x86_64-<版本>.msi
```

> **为什么落 `dist/gobuild/` 而不是 `dist/artifacts/`**：`D52` ④ —— `dist/artifacts/` 里那份是
> Python 版时代留下的交付备份，用户明令保留；Go 侧开发产物一律走 `dist/gobuild/`。
> 真到「正式档」（用户明确要出包）才按标准名进 `dist/artifacts/`。

### 1.2 构建（WSL 里跑）

```bash
# 版本默认取 pyproject.toml
bash _scratch/build_msi_release.sh

# 显式版本（测升级路径时用）
bash _scratch/build_msi_release.sh 0.56.178

# 开发档：载荷不从 dist/artifacts 取
DEPLOYFIX_CLIENT_ZIP=dist/gobuild/deployfix-client-windows-x86_64-<版本>.zip \
DEPLOYFIX_ENGINE_ZIP=dist/gobuild/deployfix-engine-<版本>.zip \
  bash _scratch/build_msi_release.sh
```

脚本的四步（**每一步都有判据，不许只看退出码**）：

| 步 | 做什么 | 判据 |
|---|---|---|
| ① | 建载荷目录：客户端 zip、从 zip 里取出的 `DeployFix.exe`、`deployfix.ico`、引擎 zip | 客户端 zip 条目**必须恰好** `DeployFix/DeployFix.exe` |
| ② | `gen_wxs.py` 生成 `out/deployfix.wxs` | 打印 `OK 生成 wxs`，MSI Version 是**四段**（`X.Y.Z.0`） |
| ③ | `wix build -arch x64` | 产物存在 + 体积合理 |
| ④ | 扫 MSI 字节 | 必须含 `deployfix-client.zip` / `install-client` / `uninstall-client` / `DeployFixMSI` |

第 ④ 步是防「编出来一个空壳」的：MSI 是二进制数据库，**载荷没进去时构建照样 rc=0**，
只有搜字节能证伪。

### 1.3 工具链前提（构建机）

- **WiX 7.0.1**（dotnet tool）。真实入口在 store 里，**不在 PATH**：
  `C:\Users\<用户>\.dotnet\tools\.store\wix\7.0.1\wix\7.0.1\tools\net8.0\any\wix.exe`；
  重装：`dotnet tool install --global wix --version 7.0.1`。
- 首次使用要接 **OSMF EULA**：`<wix.exe> eula accept wix7`（写 `~/.wix/wix7-osmf-eula.txt`）。
  不接会 `WIX7015`。CI 也可以每次传 `--acceptEula wix7`（不落盘）。
- **纯 MSI 不需要任何 wix 扩展**（本方案没用到 `WixToolset.UI` / `Util`）⇒ 断网可构建。
  这一点是**刻意选的**：扩展缓存在 `~/.wix/extensions` 或 `<cwd>/.wix/extensions`，
  一旦依赖它，「没网的 CI 上构建」就变成一个持续要维护的问题。

### 1.4 `.wxs` 是生成的，别手改

```text
_scratch/wix/gen_wxs.py        ← 模板在这（改这里）
        ↓ python3 gen_wxs.py <work> <ver> <client_zip> <engine_file>
_scratch/wix/out/deployfix.wxs ← 生成物（别手改，下次构建就覆盖）
```

模板里三处**不能随手改**：

- `UpgradeCode="6F3E9A0E-4C2B-4E4C-9C1A-2F6D5B7E8A11"` —— 跨版本恒定，`MajorUpgrade` 靠它认「同一个产品的旧版本」。
  **改了就没法升级，只能并存两份**。`ProductCode` 则由 WiX 每次自动生成（这正是 MSI 的规矩：
  ProductCode 标识「这一次构建」，UpgradeCode 标识「这个产品」）。
- 两个 `Component` 的 `Guid`（`C1D2E3F4-…` / `D2E3F4A5-…`）—— 必须**手写固定值**，
  不能让 WiX 自动派生（自动 GUID 由路径派生：改目录名就全变，升级时会被当成「另一批组件」）。
- `Scope="perUser"` —— 见 §2。

## 2. 安装范围：perUser，不做 perMachine

```xml
<Package ... Scope="perUser">
  <StandardDirectory Id="LocalAppDataFolder">
    <Directory Id="DeployFixRoot" Name="DeployFix" />
```

默认落点 `%LOCALAPPDATA%\DeployFix` —— **与 exe 安装器、winget、zip 三条路完全同一个根**，
这是「四种交付方式装出来是同一份东西」的前提。

实测依据（原型验证，不是推测）：

- per-user `/qn` 安装：rc 0，日志 `MSI_LUA: Package is marked as LUA installation capable with no elevation required`；
- per-machine 无提权：**1603** + `Error 1925. You do not have sufficient privileges…`；
- `ALLUSERS=2` + `MSIINSTALLPERUSER=1` 是**错的**：写进 wxs 直接 `WIX0091 Duplicate Property`，
  从命令行传会被忽略（日志 `MSIINSTALLPERUSER property is not valid for UAC compliant package`）。
  **唯一正解就是 `Scope="perUser"`**；
- `InstallScope` 属性在 WiX v7 **已被移除**（`WIX0004 unexpected attribute`）——网上老模板会踩这个。

## 3. 目录布局：为什么 MSI 的文件不进安装根

```text
%LOCALAPPDATA%\DeployFix\            ← 安装根（install-client 管）
├── app\DeployFix\DeployFix.exe      ← zip 摊开的产物
├── DeployFix.cmd / .vbs            ← 启动器
├── uninstall.cmd                   ← 自卸载入口
├── install.json / install.log      ← 清单与日志
└── engine.zip                      ← 引擎分发包（CopyEngineBundle 拷进来的）

%LOCALAPPDATA%\DeployFixMSI\payload\ ← **MSI 自己的**文件（Windows Installer 拥有）
├── DeployFix.exe                   ← 自定义动作的宿主（FileRef）
├── deployfix-client.zip            ← 真载荷
├── deployfix-engine.zip
└── deployfix.ico
```

**为什么不放一起**：`ClientInstall` 在「目标非空且不像本安装器」时回滚是 `RemoveAll(root)`；
覆盖安装（`--force`）那条路也会先清目录。**MSI 的组件文件一旦落进 root，就会被安装逻辑删掉**，
然后 Windows Installer 的引用计数指向一堆不存在的文件 —— 原型阶段真机踩到过。

## 4. 自定义动作与执行序列

| 动作 | 类型 | 命令 | 返回 |
|---|---|---|---|
| `InstallClient` | deferred / impersonate | `install-client "[PayloadDir]deployfix-client.zip" --root "[DeployFixRoot]."` | `check` |
| `CopyEngineBundle` | deferred / impersonate | `cmd.exe /c copy /y "[PayloadDir]deployfix-engine.zip" "[DeployFixRoot]engine.zip"` | `ignore` |
| `UninstallClient` | deferred / impersonate | `uninstall-client --root "[DeployFixRoot]."` | `ignore` |

```xml
<InstallExecuteSequence>
  <Custom Action="InstallClient" After="InstallFiles" Condition="NOT Installed" />
  <Custom Action="CopyEngineBundle" After="InstallClient" Condition="NOT Installed" />
  <Custom Action="UninstallClient" Before="RemoveFiles"
          Condition="REMOVE=&quot;ALL&quot; AND NOT UPGRADINGPRODUCTCODE" />
</InstallExecuteSequence>
```

### 4.1 三个踩过的坑（都是实测，不是理论）

**① 安装根参数必须写「属性 + 点」**：

```text
--root "[DeployFixRoot]."     ✅  MSI 目录属性恒以反斜杠结尾 → 展开成 C:\...\DeployFix\.
--root "[DeployFixRoot]"      ❌  展开成 C:\...\DeployFix\"  → Windows 命令行把「反斜杠+引号」
                                  解析成**转义引号**，参数被吞
```

踩到时表现为 `Error 1722`（自定义动作返回非 0）+ rc 1603，日志里 `Target=...--root "C:\...\DeployFix\",)` 结尾是双反斜杠。

**② `Return="ignore"` 只该给「失败也不该卡死安装」的那两步**：
`CopyEngineBundle` 与 `UninstallClient` 用 `ignore`，`InstallClient` 必须 `check`。
（原型阶段 `CopyEngineBundle` 曾因载荷里根本没带 engine zip 而静默失败，
日志只有一句 `returned actual error code 1 but will be translated to success`。）

**③ `ARPINSTALLLOCATION` 不能直接写属性引用**：
`<Property Id="ARPINSTALLLOCATION" Value="[DeployFixRoot]"/>` 会把**字面量**
`[DeployFixRoot]` 存进注册表（`WIX1077` 警告），必须用
`<SetProperty ... After="CostFinalize" Sequence="execute" />` 求值。

## 5. 卸载：两个必须做对的点

### 5.1 先把手交给 `uninstall-client`，再让 MSI 删自己的文件

`RemoveFiles` 之前跑 `UninstallClient`：它按 `internal/install` 的规矩删 `app/`、启动器、
`install.json`、旧 HKCU ARP 项；随后 MSI 删自己的 `DeployFixMSI\payload\` 与开始菜单项。
`Return="ignore"` 的理由：清理失败不能把卸载卡死 —— MSI 那部分必须能完成。

### 5.2 安装根必须持久化（**v0.56.177 真机事故**）

卸载是**另一条进程**，拿不到安装时给的那个 `DEPLOYFIXROOT=` 命令行参数。
第一版没记住根，于是：

```text
msiexec /i x.msi /qn DEPLOYFIXROOT=C:\tmp\test     ← 装到 test
msiexec /x x.msi /qn                                ← 卸载回落默认根
→ uninstall-client --root "%LOCALAPPDATA%\DeployFix\."   ← **删的是用户真实安装**
```

修法（现在是契约）：

```xml
<!-- 装的时候写进 HKCU -->
<RegistryValue Root="HKCU" Key="Software\DeployFix\MSI" Name="InstallRoot"
               Type="string" Value="[DeployFixRoot]" />
<!-- 卸的时候搜回来 -->
<Property Id="STOREDROOT"><RegistrySearch Id="StoredRootSearch" Root="HKCU"
  Key="Software\DeployFix\MSI" Name="InstallRoot" Type="raw" /></Property>
<SetProperty Id="DEPLOYFIXROOT" Value="[STOREDROOT]" After="AppSearch" Sequence="both"
            Condition="NOT DEPLOYFIXROOT AND STOREDROOT" />
```

判据（真机跑过）：自定义根安装 → 卸载 → **自定义根被清空、默认根一个字节不动**。

> **纪律**：凡是「安装时参数决定、卸载时要用」的东西，MSI 都必须在安装时把它落到
> 注册表/清单里，不能指望卸载命令行。这条对将来加的任何 `*ROOT` / `*DIR` 属性同样成立。

## 6. 升级与降级

```xml
<MajorUpgrade DowngradeErrorMessage="已安装更新版本的妙手（DeployFix）：请先在「应用和功能」里卸载它。" />
```

实测：

- **升级**（0.56.177 → 0.56.178）：`msiexec /i new.msi /qn` rc 0，`RemoveExistingProducts` 自动清旧版本，
  安装根与 ARP 项收敛到新版本；
- **降级**（0.56.178 已装，再装 0.56.177）：**rc 1603** + `A newer version of … is already installed.`，
  旧状态**保持不变**。

> ⚠ 降级的退出码是 **1603（致命错误）而不是「干净拒绝」**。这是 Windows Installer 对
> `MajorUpgrade` 拒绝降级时的固有表现，不是我们的错；但脚本里判读时要知道：
> **1603 ≠ 装坏了**，先看日志里有没有 `A newer version`。

## 7. 与既有四条交付方式的关系

| 方式 | 装到哪 | MSI 之后是否变化 |
|---|---|---|
| `deployfix-setup-windows-x86_64-<版本>.exe` | `%LOCALAPPDATA%\DeployFix` | **不变**（并存；向导、代装 Docker 仍走它） |
| **`deployfix-msi-windows-x86_64-<版本>.msi`** | 同上 | **新增** |
| `winget install DeployFix.DeployFix` | 同上 | 不变（清单仍指 exe；改指 MSI 需要换清单里的 `InstallerType`） |
| `deployfix install-client <zip>` | 同上（`--root` 可改） | 不变 |

**共存注意**：exe 安装器会写**自己的** HKCU ARP 项（`HKCU\…\Uninstall\DeployFix`，
`UninstallString = cmd /c "…\uninstall.cmd"`）；MSI 的产品项由 Windows Installer 登记。
先跑 exe 再跑 MSI（或反过来）时「应用和功能」里会看到**两条**。
目前**没有**自动清理对方条目 —— 这是登记在册的缺口（§9），
迁移期的正确操作是：先 `deployfix uninstall-client` 然后再装 MSI。

## 8. 验收清单（真机，照抄可跑）

```powershell
$msi = 'D:\.new_project\deployfix\dist\gobuild\deployfix-msi-windows-x86_64-0.56.177.msi'
$root = 'C:\Users\<你>\AppData\Local\DeployFixMSIVerify'

# ① 静默装到自定义根
Start-Process msiexec.exe -ArgumentList @('/i',$msi,'/qn',('DEPLOYFIXROOT='+$root),'/l*v','install.log') -Wait
Test-Path (Join-Path $root 'app\DeployFix\DeployFix.exe')          # True
Test-Path (Join-Path $root 'engine.zip')                            # True
(Get-ItemProperty 'HKCU:\Software\DeployFix\MSI').InstallRoot       # = $root

# ② 静默卸
Start-Process msiexec.exe -ArgumentList @('/x',$msi,'/qn','/l*v','uninstall.log') -Wait
Test-Path $root                                                     # False
Test-Path 'C:\Users\<你>\AppData\Local\DeployFix'                   # 默认根必须还在
```

判据（**五条全绿才算过**）：

1. 装：rc 0，`app\DeployFix\DeployFix.exe` 与 `engine.zip` 都在；
2. 开始菜单有 `妙手（DeployFix）`，目标指向 `<root>\DeployFix.vbs`（**不是** MSI 载荷里的 exe）；
3. 卸载：rc 0，**自定义根**被清空、默认根原封不动；
4. `msiexec /x {ProductCode} /qn` 也能卸（Windows Installer 标准路径）；
5. 升级：装新版 rc 0，ARP 版本号跟着变。

## 9. 已知边界（诚实登记，别当成已完成）

- **无代码签名**：SmartScreen 会拦（与 exe 同一个问题，ADR-8b 未做）；
- **ARP 双条目**：与 exe 安装器共存时两条（§7），未做自动清理；
- **`/f` 修复修不到 `app/`**：MSI 没「拥有」那些文件（§0.2），修复 = 重装；
- **`--purge`（删数据目录）没有 MSI 对等物**：MSI 卸载只走 `uninstall-client` 的默认语义
  （保留 `~/.deployfix`）。要删数据得用户自己删或跑 `deployfix uninstall-client --purge`；
- **Docker 代装、前置检查、装完自动打开**只在 exe 向导里有，MSI 不提供；
- **产物字节不可复现**：同输入两次构建差几十字节（File 表时间戳 + SummaryInformation）,
  所以 winget 的 `InstallerSha256` **每次都必须重算**；
- **`msi validate` 过不了 ICE 全绿**：per-user + `LocalAppDataFolder` 必然报 `ICE38`/`ICE64`
  （per-user MSI 的已知形态），只有 `ICE91` 级别可接受警告。

## 10. 变更记录

| 版本 | 做了什么 |
|---|---|
| v0.56.177 | 落地：构建脚本 + wxs 生成器 + 真机验收（装/卸/升级/降级/自定义根）；修「卸载回落默认根」删错目录 |
