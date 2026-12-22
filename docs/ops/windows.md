# Windows 原生支持（v0.22.0 / P3 第一片）

> 状态：**内容核对到 v0.56.85**（首次落地 v0.22.0）｜文档地图：[README.md](../README.md)
> **一句话：Windows 原生（P3 各片）的按片编年真机账 —— 每片都是「现场 → 根因 → 修法 → 真机复验」，按 §号跳读。**
>
> **维护（改动时看这段）**：
> - 各片的真机输出与实测结论是**经验沉淀，一律不改写**；要补的是每片末尾的 `> **Go 落点**` 引注（Python 名字 → Go 包，如 `winhost.py` → `internal/winhost`）；
> - 平台账单见 [client-roadmap.md](../dev/client-roadmap.md) §5；产物见 [client-packaging.md](../release/client-packaging.md)；
> - ⚠ §5 之后的正文只做了"换落点 + 改正 §6 解码链"，**没有在真 Windows 上重跑任何一条实测**（§4 的 `test_real_windows_*` 只静态计数）；
> - §19 两条（用户级自启、WSL-interop 验收口径）是**当时登记**，不当现状读。

---

## 目录

**第一片（v0.22.0）：P3 要解决什么 / 自适应层 / 接线 / CI 验证 / 两个真 bug / GBK**

| § | 内容 | 跳到 |
|---|---|---|
| §1 | P3 要解决什么（POSIX 假设 → 假绿） | [`#1-p3-要解决什么`](#1-p3-要解决什么) |
| §2 | 自适应层：`internal/winhost` | [`#2-自适应层internalwinhost`](#2-自适应层internalwinhost) |
| §3 | 接线（调用点真的换过去了） | [`#3-接线调用点真的换过去了`](#3-接线调用点真的换过去了) |
| §4 | 怎么在没有 Windows 的 CI 上验证 | [`#4-怎么在没有-windows-的-ci-上验证也是本轮的做法`](#4-怎么在没有-windows-的-ci-上验证也是本轮的做法) |
| §5 | 本轮实测抓到的两个真 bug | [`#5-本轮实测抓到的两个真-bug都有回归测试`](#5-本轮实测抓到的两个真-bug都有回归测试) |
| §6 | 编码：中文 Windows 的 GBK | [`#6-编码中文-windows-的-gbk`](#6-编码中文-windows-的-gbk) |

**各片（v0.23.0 → v0.42.0）与已知限制**

| § | 本片要解决 / 现场 | 跳到 |
|---|---|---|
| §7 + 无编号小节 | 第二片（v0.23.0）：工具链 shim 与服务验证；从 WSL 驱动 Windows 的三条实测坑 | [`#7-第二片v0230工具链-shim-与服务验证`](#7-第二片v0230工具链-shim-与服务验证)、[`#从-wsl-驱动-windows-时的三条实测坑都在测试注释里记了`](#从-wsl-驱动-windows-时的三条实测坑都在测试注释里记了) |
| §9 | 第三片（v0.24.0）：GBK 控制台把 CLI 打崩 | [`#9-第三片v0240gbk-控制台把-cli-打崩--在真-windows-上才暴露的-bug`](#9-第三片v0240gbk-控制台把-cli-打崩--在真-windows-上才暴露的-bug) |
| §10 | 第四片（v0.25.0）：Windows 系统性扫描（平台检查、compose 命令、扫描结论） | [`#10-第四片v0250windows-系统性扫描--又抓到三个真问题`](#10-第四片v0250windows-系统性扫描--又抓到三个真问题) |
| §11 | 第五片（v0.26.0）：一键安装的真机验收（窗口隐形、装到一半被打断） | [`#11-第五片v0260一键安装的真机验收--双击之后屏幕上是空的`](#11-第五片v0260一键安装的真机验收--双击之后屏幕上是空的) |
| §12 | 第六片（v0.28.0）：Shell 语义分流六条实测 | [`#12-第六片v0280shell-语义分流--同一件事两个平台不是同一件事`](#12-第六片v0280shell-语义分流--同一件事两个平台不是同一件事) |
| §13 | 第七片（v0.29.0）：服务形态 —— 免提权优先，提权只给命令 | [`#13-第七片v0290服务形态--免提权优先提权只给命令`](#13-第七片v0290服务形态--免提权优先提权只给命令) |
| §14 | 第八片（v0.30.0）：原生 Windows 上 `exec_command` 一条命令都跑不起来 | [`#14-第八片v0300原生-windows-上-exec_command-一条命令都跑不起来`](#14-第八片v0300原生-windows-上-exec_command-一条命令都跑不起来) |
| §15 | 第九片（v0.31.1）：`engine stop` 直接崩（`signal.SIGKILL` 不存在） | [`#15-第九片v0311engine-stop-在-windows-上直接崩signalsigkill-不存在`](#15-第九片v0311engine-stop-在-windows-上直接崩signalsigkill-不存在) |
| §16 | 第十片（v0.34.0）：换不动"正在用"的安装目录 | [`#16-第十片v0340更新客户端时才发现--windows-上换不动正在用的安装目录`](#16-第十片v0340更新客户端时才发现--windows-上换不动正在用的安装目录) |
| §17 | 第十一片（v0.39.0 / v0.39.1）：双击产物"终端一直闪" | [`#17-第十一片v0390双击窗口版产物终端一直闪-探测子进程各自弹了个控制台`](#17-第十一片v0390双击窗口版产物终端一直闪-探测子进程各自弹了个控制台) |
| §18 | 第十二片（v0.42.0）：模板库被自检挡住（**判据本身错了**） | [`#18-第十二片v0420模板库在-windows-上被自检挡住--判据本身错了`](#18-第十二片v0420模板库在-windows-上被自检挡住--判据本身错了) |
| §18.5 | **Go 时代补记**（2026-10-08 新增）：PE 资源段 / PerMonitorV2 DPI 清单 | [`#185-go-时代补记2026-10-08-新增pe-资源段--permonitorv2-dpi-清单`](#185-go-时代补记2026-10-08-新增pe-资源段--permonitorv2-dpi-清单) |
| §19 | 已知限制（用户级自启、`sc create`、`wmic`、本机验收口径…） | [`#19-已知限制`](#19-已知限制) |

- **本文没有 §8**（第二片的"从 WSL 驱动 Windows 的三条实测坑"用的是无编号小节，原样保留）。
- 想按**机制**查（窗口可见性 / 隐藏控制台 / GBK / 提权边界 / 换不动目录）→ 直接搜关键词，别通读。
- **想在 Go 代码里找落点**：按 §2 那张符号表当索引 —— 本片所有能力都收在 `internal/winhost` 里。

---

## 1. P3 要解决什么

P1 的客户端壳与产物已经把"用户侧体验"做出来了，但**引擎本身仍假设 POSIX**：
`/proc/<pid>/cmdline`、`ss -tlnH`、`systemctl`、`SIGTERM`、`/proc/meminfo` 在原生 Windows 上
要么不存在、要么语义不同。后果不是"报错"，而是**更危险的假绿**：

| 场景 | 修复前的行为 | 后果 |
|---|---|---|
| pid 复用防护 | `/proc/<pid>/cmdline` 读不到 → `""` | gc 一律"跳过"（安全，但残留进程清不掉） |
| 端口冲突检查 | `ss` 不存在 → 空列表 | **等于没做**：端口被占也照样部署 |
| 可用内存检查 | `/proc/meminfo` 不存在 → `None` | **等于没做**：内存不足不报警 |
| 终止残留进程 | `os.kill(pid, SIGTERM)` | Windows 上无此语义（要么失败要么误伤） |

所以这一片的目标很具体：**把这些能力在 Windows 上真正做出来**，并且**保留原有的安全纪律**
（pid 复用防护、拿不到就降级、绝不猜、绝不编造）。

> **Go 落点（2026-10-08 核）**：上表四行今天的实现分别是
> `internal/gc/gc.go::CmdlineFirst`（`:240-258`，Windows 走 `winhost.ProcessCommand`）、
> `internal/winhost/winhost.go::ListenersWithPID`（`:554`）/ `ListenPorts`（`:568`）、
> `internal/winhost/winhost.go::MemoryMB`（`:597`）、`internal/winhost/winhost.go::KillPID`（`:526`）。
> `internal/envfingerprint/system.go:114-115` 把后两个接进指纹；`internal/gc/gc.go::System`（`:225-233`）
> 把前两个 + `PidAlive` 接进 GC。**"拿不到就降级"是逐函数写死的**（取不到回 `""` / `-1` / 空切片，
> 由调用方保守跳过），不是靠调用点自觉。

## 2. 自适应层：`internal/winhost`

原文这一层叫 `winhost.py`。**今天它是 `src/internal/winhost` 一个包**（`winhost.go` 790 行 +
`console.go` + 平台文件），导出面如下（符号名与行号都是本轮现场读出来的）：

```text
internal/winhost（包 = "Windows 宿主的平台原语"）
├── 平台判定：NativeWindows(d)（真 Windows，:123）/ InteropOnly(d)（WSL 能驱动 Windows，:160）
│             IsWindows(d)（按 Windows 行事 = 前两者之或，:168）/ HostOS(d)（:147）/ IsWSL(d)（:150）
├── 命令定位：WindowsExe(d,"tasklist")（原生裸名或 .exe、interop 只认 .exe，:179）
│             WhichTool(d,name)（:193）；名单常量 WinTools（:38）
├── 执行：RunWindows(d, argv, timeout) → (退出码, 容错解码输出)；拿不到 → (-1, "")，绝不 panic（:211）
├── 解析器（纯函数，对真样本；真样本来自本机 Windows 11 中文版实测）
│     ParseTasklistCSV（:251）/ ParseTasklistTable（:275）   ← tasklist /FO CSV /NH
│     ParseNetstatAno（:303）                              ← netstat -ano（只取 LISTENING）
│     ParseScQuery（:338）                                 ← sc query（SCM 状态）
│     ParseCimJSON（:362）/ ParseCimDatetime（:386）        ← PowerShell ConvertTo-Json
└── 能力 API：PidAlive（:448）/ ProcessCommand（:475）/ ProcessCreated（:505）/ KillPID（:526）/
              ListenersWithPID（:554）/ ListenPorts（:568）/ ServiceState（:582）/
              MemoryMB（:597）/ OSCaption（:625）/ Summarize（:658）
    + 控制台/GUI 一族在 console.go：ConsoleState（:55）/ EnsureHiddenConsole（:83）/
              ShowHiddenGUIWindow（:132）
    + 换行修正 EnableCRLFSafeScripts（:685）
```

映射关系（右列补上 Go 符号；POSIX 列不变）：

| 能力 | POSIX | Windows | Go 符号（两个平台同一入口） |
|---|---|---|---|
| 进程存活 | `os.kill(pid, 0)` | `tasklist /FI "PID eq N" /NH` | `winhost.PidAlive`（`:448`，POSIX 分支走 `posixAlive`） |
| 进程命令行 | `/proc/<pid>/cmdline` | `Get-CimInstance Win32_Process` 的 `CommandLine` | `winhost.ProcessCommand`（`:475`） |
| 进程创建时间（防 pid 复用） | `/proc/<pid>/stat` | `([DateTimeOffset]…).ToUnixTimeSeconds()` | `winhost.ProcessCreated`（`:505`）+ 常量 `CimCreatedPS`（`:444`） |
| 终止进程 | `SIGTERM` →（force）`SIGKILL` | `taskkill /PID n /T /F` | `winhost.KillPID`（`:526`） |
| 监听端口 | `ss -tlnH` | `netstat -ano`（LISTENING 行，含**归属 PID**） | `winhost.ListenersWithPID` / `ListenPorts`（`:554` / `:568`） |
| 服务状态 | `systemctl is-active` | `sc query`（SCM） | `winhost.ServiceState`（`:582`） |
| 内存 | `/proc/meminfo` | `Win32_OperatingSystem.TotalVisibleMemorySize/FreePhysicalMemory` | `winhost.MemoryMB`（`:597`） |
| 系统版本 | `/etc/os-release` | `Win32_OperatingSystem.Caption/Version/BuildNumber` | `winhost.OSCaption`（`:625`） |

> **"拿不到就降级"的具体形状**（写死在各函数里，别在调用点猜）：`PidAlive` 拿不到 → `false`；
> `ProcessCommand` / `ProcessCreated` 拿不到 → `""` / `(0,false)`（调用方**保守跳过，不误杀**）；
> `ListenersWithPID` 解析不出 → **再试一次 TCP-only**，仍不行回空切片（`:554-565`）；
> `ServiceState` 拿不到 → `exists=false`；`MemoryMB` → `(0,false)`。**一次都不猜**。

> **可交互配图（架构图工作台）**：[图：Windows 原生适配层（架构图）](../.archify/architecture-windows-native-adapters-20261014-153000/windows-native-adapters.html)
> —— 把上面这份导出面按"平台判定 → 命令执行 → 纯函数解析 → 能力 API → 上层接线"压成六层的 standalone HTML，含暗色主题与逐节点悬停说明。

## 3. 接线（调用点真的换过去了）

| 模块（原文的 Python 名） | Go 落点 | 改动 |
|---|---|---|
| `gc.py` | `internal/gc/gc.go`：`CmdlineFirst`（`:240`）、`KillPIDs`（`:265`）、`System`（`:225`） | Windows 走 CIM 取命令行 + `taskkill`；**pid 复用防护照旧**（没有 bg 日志对应就不杀） |
| `env/fingerprint.py` | `internal/envfingerprint/system.go:114-115`（`WindowsListenPorts` → `winhost.ListenPorts`、`WindowsMemoryMB` → `winhost.MemoryMB`） | `_ports_from_ss` 与 `_free_mem_mb` 的 Windows 分支 |
| `winhost.enable_crlf_safe_scripts` | `internal/winhost/winhost.go::EnableCRLFSafeScripts`（`:685`）；读侧接线在 `internal/toolchain/system.go:122` | `.cmd`/`.bat`/`.ps1` 一律 CRLF、`.sh` 一律 LF（cmd.exe 按 CRLF 断行，混用会逐行报错） |

> 另外两处**同族接线**（原文没提，但属于"调用点真的换过去了"）：`internal/procs/system.go:19-24`
> 把 `PidAlive`/`ProcessCommand`/`ProcessCreated`/`KillPID` 接进进程登记；`internal/eval/system.go:118-137`
> 把 `NativeWindows`/`KillPID`/`ListenersWithPID` 接进验收执行器（§7 的"进程清理"那条）。

## 4. 怎么在没有 Windows 的 CI 上验证（也是本轮的做法）

WSL 里可以直接执行 `tasklist.exe`/`netstat.exe`/`sc.exe`/`powershell.exe`（interop），
所以 **Windows 命令路径在这里就能对着真 Windows 验收**：

```text
tests/test_winhost.py::test_real_windows_os_caption        → Microsoft Windows 11 家庭中文版 / 10.0.22631 / 22631
tests/test_winhost.py::test_real_windows_memory            → 32448 MB 总 / 15065 MB 可用
tests/test_winhost.py::test_real_windows_pid_alive         → pid 4 存在、0/999999 不存在
tests/test_winhost.py::test_real_windows_listeners         → 46+ 监听端口（含归属 PID；135/445 在内）
tests/test_winhost.py::test_real_windows_service_state     → wuauserv → STOPPED；不存在的服务 → exists=False
tests/test_winhost.py::test_real_windows_process_command   → 拿到完整命令行（原文漏列了这条）
tests/test_winhost.py::test_real_windows_kill_pid_on_own_child → 起 PING.EXE → taskkill → 确认消失
```

这些用例标了 `integration`，**没有 interop 时自动跳过**（在 Linux CI 上不会假失败）。

> **（v0.56.85 复核）** 上表是**当时**的记录，文件名与 7 个用例名对着 `tests/test_winhost.py`
> 静态核过（原文漏了 `test_real_windows_process_command`，本轮补上）；**没有运行**。
> 那 7 个都是 **Python 参考套件**里的（`D52` 保留备份）。
> **Go 侧的同一批判据**：`src/internal/winhost/winhost_test.go`（假 `Which` 造
> "interop 下 `netstat` → `/mnt/c/.../NETSTAT.EXE`"、"原生下 `explorer` → 空"这类确定性场景）
> + 金标域 `src/testdata/golden/winhost`（纯函数解析器 + `WindowsExe`/`ConsoleState`/`EnableCRLFSafeScripts`
> 的逐字对账，`internal/winhost/golden_test.go`）。

## 5. 本轮实测抓到的两个真 bug（都有回归测试）

1. **interop 下裸名会命中 Linux 的同名程序**：`windows_exe("netstat")` 在 WSL 里
   `shutil.which("netstat")` 先找到 **`/usr/bin/netstat`**（Linux 版），其状态词是 `LISTEN`
   而不是 `LISTENING` → 解析出 **0 个监听端口**，看起来像"Windows 上没有任何端口在听"
   （正是本片要消灭的假绿！）。修法：**只有原生 Windows 才用裸名，interop 一律要 `.exe``；
   并把 `is_windows()`（按 Windows 行事）与 `native_windows()`（真在 Windows）**分开**。
2. **带引号的 Windows 路径被切断**：`process_command` 返回
   `"C:\Program Files\java\bin\java.exe" -jar app.jar`，原先按空格取首词 → `C:\Program`
   → 与 bg 日志名对不上 → **残留进程永远清不掉**（GC 静默失效）。修法：先处理引号形式，
   只在无引号时才按空格切。

> **Go 落点（2026-10-08 核）**：① `internal/winhost/winhost.go::WindowsExe`（`:179-190`）——
> 原生先试裸名、再试 `.exe`；**interop 只试 `.exe`**；且不在 `WinTools`（`:38`）名单里一律回 `""`。
> `NativeWindows`（`:123`）与 `IsWindows`（`:168`）是分开的两个函数，
> 包注释（`:10-16`）把这条教训写在最前面。
> ② 引号处理落在 `internal/gc/gc.go::CmdlineFirst`（`:246-255`）：首字符是 `"` 时取到下一个 `"` 为止，
> **只有无引号时才按空格切**；拿不到 → `""`（调用方保守跳过）。
> Go 侧这两条的单测分别在 `internal/winhost/winhost_test.go`（`WindowsExe`/`WhichTool`）
> 与 `internal/gc/golden_test.go`。

## 6. 编码：中文 Windows 的 GBK

`tasklist`/`netstat`/`sc` 在中文 Windows 上输出 **cp936**（本机实测：`信息: 没有运行的任务
匹配指定标准。`、`协议 本地地址 外部地址 状态 PID`）。所有输出一律经
`proc.decode_output`（**UTF-8 → GBK → CP936 → Big5 → locale → replace**，**永不抛**）
—— 这也是 v0.11.1 那次 `UnicodeDecodeError` 打崩 Web 请求的同一个坑。

> **（v0.56.85 复核：本轮改正）** 原文这条链少了 **CP936 / Big5** 两档（写成"UTF-8 → GBK →
> locale → replace"）。现行 Go 落点是 `internal/proc/proc.go::DecodeOutput`（`:74`）：
> 尝试顺序 `:78` UTF-8 → `:81` GBK → `:84` Big5 → `:88` 逐字节替换；编码表常量
> `proc.go:34 FallbackEncodings = []string{"utf-8","gbk","cp936","big5"}`（与 Python 侧逐字一致），
> 其中 cp936 与 GBK 同族、代码里不单独分支。判据是 `decodeStrict`（`:92-104`）：
> 「该编码能解出**没有 U+FFFD** 的结果」才算成功（x/text 的 GBK/Big5 解码器对非法字节吐 U+FFFD
> 而不是报错，所以不能只看 error）。细节见 [tool-evidence.md](tool-evidence.md) §1。

解析器还**不依赖表头文字**（中文系统里表头是中文）：netstat 按状态词 `LISTENING` 筛
（`winhost.go:307`）、sc 按 `STATE` 行取值（`:342`）、tasklist 用 CSV 输出
（`ParseTasklistCSV` `:251`，字段顺序与语言无关）；`ParseTasklistTable`（`:275`）因为中文列宽
会错位，**只认 PID 列**。

## 7. 第二片（v0.23.0）：工具链 shim 与服务验证

**工具链 shim（`mvn` 这个名字在 Windows 上怎么可用）**

| | POSIX | Windows |
|---|---|---|
| shim 文件名 | `mvn` | **`mvn.cmd`**（cmd.exe 只按 PATHEXT 找命令，无扩展名的脚本永远不会被调用） |
| 项目 wrapper | `mvnw` | `mvnw.cmd` |
| 容器命令 | `-u "$(id -u):$(id -g)" -v "$PWD":/workspace` | **去掉 `-u`**（Windows 没有这套 uid/gid，硬加会让容器内写操作 permission denied），挂载用 `%CD%` / `%USERPROFILE%` |
| 退出码 | 自动 | 必须 `exit /b %ERRORLEVEL%` 显式传出去 |
| 参数转发 | `"$@"` | `%*`（原样，含引号） |
| 换行 | LF | CRLF |

`tools list` / `tools remove` 会同时认两种形态（换平台后旧 shim 也能被发现/清掉）。

> **Go 落点（2026-10-08 核）**：整张表都在 `src/internal/toolchain/shim.go`，而且是**逐字节契约**
> （用户在磁盘上看到的字节）：
> shim 文件名 → `ShimPath`（`:118-124`，Windows 加 `.cmd`，注释写明"cmd.exe 只按 PATHEXT 找命令"）；
> 项目 wrapper → `WrapperFiles`（`resolve.go:18`，`mvnw`/`gradlew`）与
> `WrapperFilesWindows`（`shim.go:21`，`mvnw.cmd`/`gradlew.bat`）；
> 容器命令 → `ContainerCommand`（`:26-39`，带 `-u "$(id -u):$(id -g)"`）与
> `ContainerCommandWindows`（`:43-55`，**无 `-u`**、用 `%CD%` / `%USERPROFILE%`）；
> 退出码 → `ShimScriptWindows` 末尾的 `exit /b %ERRORLEVEL%`（`:99`）；
> 参数转发 → `%*`（`:97`、`:99`）；
> 换行 → `WriteShim` 写完 `.cmd` 后调 `deps.CRLF(...)`（`:136-143`）。
> `tools list` / `tools remove` 认两种形态的实现是 `internal/toolchain/listing.go`。

**服务验证（SCM）**：`verify_services` 按平台分派 —— POSIX 走 systemd（含"宿主没跑 systemd
就降级端口探测"），Windows 走 `sc query`：`RUNNING` ≈ `active`；
`NOT_INSTALLED`（sc 报 1060）会明确提示"服务未安装到本机，检查 `sc create` / `nssm install`"。

**进程清理**：`eval_runner` 的 `pkill -f` / `fuser -k` 在 Windows 上换成
`taskkill /IM`（按镜像名）与 `netstat -ano` 的**归属 PID** + `taskkill /PID`（比 `fuser` 更准）。

> **Go 落点（2026-10-08 核）**：
> 服务验证 = `src/internal/verify/services.go`（平台分派）+ `src/internal/verify/winservice.go`
> （**薄转发** `internal/winservice`，不在这里长第二份判据，结构守卫
> `verify/winservice_forward_test.go` 钉着）；SCM 状态取值仍是 `winhost.ServiceState`
> （`winservice/system.go:168-181` 只把它的子进程原语换成挂闸门的那一个，D29）。
> 进程清理 = `src/internal/eval/system.go`：`ListenersWithPID`（`:137`，`netstat -ano` 的归属 PID）
> 与 `KillPID`（`:120`，`force` 时 `taskkill /T /F`）；接缝声明在 `internal/eval/deps.go:77-126`。
> 这三条**用户可见文案没变**，变的是实现位置。

### 从 WSL 驱动 Windows 时的三条实测坑（都在测试注释里记了）

1. **`cmd.exe` 只认 Windows 路径**：喂 `/tmp/…` 会报"系统找不到指定的路径"（exit 1），
   看起来像 shim 坏了 —— 用 `wslpath -w` 转换；
2. **UNC 路径不能作为 PATH 条目**：`\\wsl.localhost\…`（也就是 `/tmp` 那类 WSL 内部路径）
   放进 PATH 后 `cmd.exe` 不会从那里执行程序，`mvn` 会静默落到宿主真 Maven 上；
   验证时要用 Windows 自己的 `%TEMP%`（`C:\Users\…\AppData\Local\Temp`）；
3. **只有不带引号的 `set VAR=value&` 在 interop 下真的生效**：
   `set "PATH=…" && mvn` 这种带引号写法**静默不生效**（实测：仍然命中宿主 Maven）。
   注：这只影响"从 WSL 驱动 Windows 命令"的场景；引擎在原生 Windows 上跑时，PATH 由进程
   环境直接给出（`toolchain_env()` 的 prepend），不受此限。

> **（v0.56.85 复核）** 这三条是**从 WSL 驱动 Windows 命令**时才有的坑，与语言无关 —— **原样保留**。
> 对应到 Go：第 3 条说的 `toolchain_env()` 现在是
> `src/internal/toolchain/env.go::ToolchainEnv`（`:26`），它**只写 DeployFix 自己派发的子进程环境**
> （不碰用户全局 PATH，`:10-13` 的承诺），逻辑没变。

## 9. 第三片（v0.24.0）：GBK 控制台把 CLI 打崩 —— 在真 Windows 上才暴露的 bug

### 现场（原样记录）

第一次在真 Windows 上构建客户端产物时，构建脚本自带的冒烟测试直接失败：

```text
$ DeployFix.exe client --url-only
✓ 引擎已就绪 …                       ← 这行没符号，正常
UnicodeEncodeError: 'gbk' codec can't encode character '\u2713' ('✓')
   at rich … legacy_windows_render → write_styled → write_text
[PYI-14028:ERROR] Failed to execute script '__main__'
```

**原因**：中文 Windows 的 stdout 编码是 **cp936(GBK)**，而 `✓`/`✗`/`⚠`/emoji 都不在 GBK 里 →
Rich（以及任何 `print`）写控制台时抛 `UnicodeEncodeError` → **整条命令失败**。
Linux/WSL 是 UTF-8，所以这条路径在开发环境里**永远走不到**。

修完 CLI 之后，**`client_packaging` 自己的 `print("✓ 产物：…")` 又崩了一次** ——
它是 `python -m` 入口，不走 Rich Console。同类的还有 `installer` / `packaging` / `release` /
`remote` / `client_installer`（共 18 处）。

### 修法：`ui/console_safe.py` 两层防线（Go 侧 = `internal/ui`）

1. **不崩**：启动时把 stdout/stderr 的 `errors` 设为 `replace`
   （不可编码字符降级成 `?`，而不是抛异常）—— 命令行工具"输出失败"不该等于"命令失败"；
2. **还能读**：按**目标编码能不能表示**决定用符号还是 ASCII 替代 ——
   `✓`→`OK`、`✗`→`x`、`⚠`→`!`、`🖧`→`[R]`…；**UTF-8 环境输出一字不变**。
   注意 GBK **有**箭头/破折号/省略号（`→·…—≈≤≥`），这些不降级（实测确认，少改一点是一点）。

落地：`console = make_console()`（CLI 全部 237 处 `console.print` 一次覆盖）+
6 个 `python -m` 入口改用 `safe_print`。

> **Go 落点（2026-10-08 核）**：这一层今天在 `src/internal/ui/`，两层防线都在，而且是**三档**：
> ① 能表示 → 原样返回；② 表示不了 → **只换已知符号表**里的字符；③ 换完还不行 → **逐字符**兜底成 `?`。
> 实现 `ui/encoding.go::SafeText`（`:50-79`），符号表 `ui/ui.go::SymbolFallback`（`:76`），
> 判定 `CanEncode`（`encoding.go:38`）/ 目标编码 `TargetEncoding`（`:28`）；
> "不崩"那一半是 `ui/console.go::(*SafeConsole).Print`（`:85-99`，捕 `ErrMarkup` → 纯文本重试），
> 构造入口 `ui.MakeConsole`（`console.go:66`，**缺宿主 Console 当场 panic 点名**，不静默退回）。
> 平台真代码页那一格在 `ui/encoding_*.go`（`systemCodePageCanEncode`）。
> **Python 时代的"6 个 `python -m` 入口"在 Go 侧不存在** —— 现在只有 3 个 `cmd/` 入口
> （`deployfix` / `deployfix-client` / `deployfix-setup`），都走同一个 `SafeConsole`。

### 回归怎么在 Linux 上跑

用 `PYTHONIOENCODING=gbk` **就能复现 Windows 现场**（同一条编码路径）：

```text
tests/test_console_safe.py::test_cli_survives_gbk_output[version|remote list|tools list|update]
tests/test_console_safe.py::test_module_entries_survive_gbk_output[6 个 python -m 入口]
tests/test_console_safe.py::test_client_url_only_survives_gbk_output   ← 当初崩的就是它
tests/test_console_safe.py::test_no_bare_print_with_unencodable_symbols ← 源码守卫，防复发
```

> **（v0.56.85 复核）** `tests/test_console_safe.py` 还在（**Python 参考套件**，`D52`）。
> **Go 侧的等价做法不是环境变量**（Go 没有 `PYTHONIOENCODING`），而是**把目标编码当参数**：
> `src/internal/ui/assembly_test.go:309-317` 直接断言
> `CanEncode("状态","cp936") == true` 与 **`CanEncode("✓","cp936") == false`**
> （后者注释原话："这就是 v0.24.0 那次事故的字符"）；三档降级链的逐字节判据在
> 金标域 `src/testdata/golden/ui`（`console_cases` 46 条）与 `src/testdata/golden/uireport`。

### 实测（真 Windows 11）

```text
OK 产物：dist\build\client-windows-x86_64\dist\DeployFix\DeployFix.exe
  版本 0.23.0｜578 文件｜155.0 MB｜数据文件 20 项
  OK 冒烟 version：妙手（DeployFix）v0.23.0
  OK 冒烟 templates --json：（16 个模板）
  OK 冒烟 client --url-only（含 HTTP 200 + 页面）：http://127.0.0.1:8989 → 200
OK 交付物 zip：dist\artifacts\deployfix-client-windows-x86_64-0.23.0.zip
```

> 路径与 zip 名按 v0.56.44 的命名标准书写（见 client-packaging.md §2.1）；当次构建时是
> `dist\client-win\` + 无版本的文件名。

双击产物后（Windows 侧实测）：窗口标题「妙手（DeployFix）」、**11 个 `msedgewebview2`
进程**（pywebview 走 WebView2，即 ADR-8a 第 1 档）、引擎以 **Windows 原生进程**监听
`127.0.0.1:8989`。

## 10. 第四片（v0.25.0）：Windows 系统性扫描 —— 又抓到三个真问题

把 P3 从"想到哪测哪"改成**系统性扫描**：在真 Windows 上跑一串只读命令，逐条看退出码与输出。
扫描本身也踩了一次 GBK（打印子进程输出时自己崩了）—— 于是扫描器改成**全量写 UTF-8 报告**。

### ① 平台检查无条件阻断 → local 项目在 Windows 上根本走不通

```text
✗ 执行环境 | 需人工 | Windows 原生 Python（win32）——Docker 镜像里是 Linux 容器
   → 在 WSL2 里执行：wsl -d Ubuntu-22.04 -e bash -lc '<你的命令>'
```

原先 `run_selfcheck` **只要 `sys.platform` 是 win 就一律 BLOCK**，不管项目是否真的需要
Linux 容器 → 「没有 WSL 的 Windows 上跑通 local 与脚本形态」（P3 达成标志）走不到。
修法：`_needs_linux_containers(deploy_method, ...)` 按**形态**判定 ——
`compose/dockerfile/k8s/helm/deps` 需要（仍然 BLOCK，这是真约束）；
`local/script/systemd` 不需要（放行）；没给形态时看证据（`compose_required`/compose 文件/镜像），
都没有则按 local 处理。**真机复验**：local 工程 → 执行环境 ✔ 通过；compose 工程 → 仍 ✖ 需人工。

> **Go 落点（2026-10-08 核）**：`internal/selfcheck/facts.go::NeedsLinuxContainers`（`:125`，
> 注释里直接写着"复刻 `_needs_linux_containers(...)`"），调用点在
> `internal/selfcheck/runselfcheck.go:116`；平台那一格的判定与"探不到只 WARN"那套逻辑在
> `runselfcheck.go:130-140` 一带（`docker info --format '{{.OSType}}'` 取值那段）。

### ② compose 命令硬编码 7 处 + 只探插件 → 真机既误报又会用错命令

这台 Windows 上：`docker compose version` 报 `unknown command: docker compose`（CLI 插件目录
没接上），而 PATH 上的 **standalone `docker-compose` 是好的（v5.4.0）**。原先：

- 能力表只探 `docker compose version --short` → **误报 compose 不可用**（UI 藏起容器化部署）；
- `checker` / `core/rollback` / `deps/manager` / `verify/engine` / `tools/builtin` / `eval_runner`
  **7 处硬编码 `["docker", "compose", ...]`** → 就算用户手动跑，**部署命令本身也是错的**；
- `container_backends.toml` 里的 `compose_cmd` **声明了却从没被消费**（死数据）。

修法：新增 `services/compose.py` 作为**唯一入口** —— `probe_compose()` 依次试
`docker compose`（插件）→ `docker-compose`（standalone）→ `podman compose` → `nerdctl compose`
→ 回落默认，返回 `ComposeProbe{cmd, label, version, detected}`（带 60s TTL 缓存）；
`resolve_compose()` / `with_file()` 供部署侧用；**能力表、自检、指纹、7 处调用点全部改走它**，
并加**源码守卫**禁止再出现硬编码。

> **Go 落点（2026-10-08 核）**：唯一入口 = `src/internal/compose/compose.go`（包注释 `:1-30`
> 把这段历史原样带过来了）。符号对位：
> `probe_compose()` → `(*Deps).ProbeCompose`（`:247`）；候选表 `Candidates()`（`:105`，
> 声明序 = 优先级）；结论类型 `compose.Probe{Cmd,Label,Version,Detected}`（`:69-78`，
> `ToDict()` `:85` 的键序 = cmd/label/version/detected）；`resolve_compose()` →
> `(*Deps).ResolveCompose`（`:312`）；`with_file()` → `WithFile`（`:322`）；
> TTL 缓存 = `CacheTTLSeconds = 60.0`（`:49`）。**探测本身真起子进程**，
> 所以挂了 `DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS` 闸门（`:56`），关着时表现得像"没装 compose"
> （与干净机器同结果，`:26-29`），而不是回一个"看起来探过了"的假结论。

**真机复验**：

```json
{"resolved_cmd": ["docker-compose"], "detected": true, "version": "5.4.0",
 "up_argv": ["docker-compose", "-f", "docker-compose.yml", "up", "-d"],
 "forms_compose": true, "container_compose_version": "5.4.0", "fingerprint_compose": "5.4.0"}
```

### ③ 扫描结论（哪些"非零退出"其实是对的）

`setup --yes` / `doctor` / `selfcheck --no-fix` / `engine status` 返回 1 都是**设计如此**
（有阻断项 / LLM 不可达 / 引擎没跑），不是 bug。真正的问题只有上面两个 ——
**这就是"系统性扫描 + 逐条判读"的价值：既不漏报，也不误报。**

## 11. 第五片（v0.26.0）：一键安装的真机验收 —— 双击之后屏幕上是空的

前面四片验的是**引擎**；这一片把 P1 的最后一公里（`client_installer`：装客户端产物）搬到
真 Windows 上跑完整条链路，于是抓到了**用户第一眼就会撞上**的 bug。

### 怎么做验收（可复现）

```powershell
# 干跑 → 真装（带开始菜单快捷方式）→ 状态 → 用装好的入口跑 → 卸载（保留数据）
python -m deployfix.client_installer install <产物 zip> --shortcut
python -m deployfix.client_installer status
python -m deployfix.client_installer uninstall
```

> **（v0.56.85 复核）上面这组命令已是历史口径**：`python -m deployfix.client_installer`
> 随 Python 实现一起归档了（`python-reference/`）。**现行的装机入口是 Go 的安装器**：
> `deployfix-setup.exe`（`cmd/deployfix-setup`，逻辑层 `internal/install/win`），
> 客户端安装的纯逻辑在 `internal/install`（`client.go` / `installer.go` / `api.go`）。
> 交付物名与两档构建纪律见 [client-install.md](../release/client-install.md) 与
> [client-packaging.md](../release/client-packaging.md) §2.1。

真机结论（v0.25.0 产物，578 文件 / 155.0 MB）：

| 步骤 | 结果 |
|---|---|
| 摊开产物 | 578 个文件 → `%LOCALAPPDATA%\DeployFix\app\DeployFix` |
| 装后自检 | ✔ 用**装好的产物**跑 `templates --json`（证明数据文件跟着进包了） |
| 开始菜单 | ✔ `…\Start Menu\Programs\DeployFix.lnk` |
| 清单 | `install.json`：583 文件 / 155.0 MB / 每文件 sha256 / `data_dir` 不动 |
| 装好的 `.cmd` 入口 | ✔ `妙手（DeployFix）v0.25.0` |
| 卸载 | ✔ 安装目录删除、数据目录保留（要删加 `--purge`） |

**注意**：验收脚本自己踩了一次编码 —— 子进程被 `PYTHONIOENCODING=utf-8` 逼成 UTF-8 输出，
而父进程按 locale（GBK）解，报告全是乱码。**父子两侧的编码要一起定**，别只改一边。

### ① 双击入口打开的窗口是"隐形"的（用户双击后什么都没有）

安装器给 Windows 生成两个入口：`.cmd`（命令行，有黑窗）和 `.vbs`（双击用，**隐藏控制台**，
README 里推荐的就是它）。真机 A/B（同一份已安装产物）：

| 启动方式 | 进程 | WebView2 | 主窗口 | 用户能看到吗 |
|---|---|---|---|---|
| 直接 `DeployFix.exe` | 在跑 | 起来了 | `title='妙手（DeployFix）'` `WS_VISIBLE=True` | ✅ 能看到 |
| `wscript DeployFix.vbs` | 在跑 | 起来了 | `title='妙手（DeployFix）'` **`WS_VISIBLE=False`** | ❌ **屏幕上什么都没有** |

注意第二行：**进程在跑、引擎在跑、WebView2 起来了、窗口也建出来了** —— 只是不可见。
这类故障光看"进程活着 + 端口在听"是查不出来的，必须问 `IsWindowVisible`
（`winhost._enum_windows()` 就是干这个的）。

**根因**（Win32 既定语义，不是 pywebview 的 bug）：

> 进程**第一次**调用 `ShowWindow` 时，传入的 `nCmdShow` 会被忽略，改用启动方在
> `STARTUPINFO.wShowWindow` 里给的值。

`WshShell.Run(cmd, 0, False)` 里的 `0` 正是 `SW_HIDE`（本意只是"别显示黑窗"）→
pywebview（WinForms）的 `Form.Show()` 那一次**恰好是第一次** → 被改写成"隐藏"。

**修法**（`winhost.show_hidden_gui_window` + `client._ensure_window_shown`）：保留"不闪黑窗"，
由**应用自己**在窗口建出来之后把它显出来 —— 那时已经过了"第一次 ShowWindow"，调用有效。
三条纪律：

1. **窗口本来就可见时什么都不做**（直接启动的正路）→ **不抢焦点**；
2. **只认自家进程 + `WindowsForms10` 类** → IME / 控制台 / WebView2 内部窗口一律不碰；
3. 后台线程（daemon），`timeout` 到了就放弃，**绝不阻塞、绝不抛**（降级去浏览器时窗口根本不存在）。

> **Go 落点（2026-10-08 核）**：`winhost.show_hidden_gui_window` →
> `internal/winhost/console.go::ShowHiddenGUIWindow`（`:132-195`）：`client._ensure_window_shown`
> → `internal/clientshell/clientshell.go::ensureWindowShown`（`:885`，调用点 `:830`），
> 生产原语接线 `clientshell/system.go:152-154`。
> 三条纪律逐条对上：① 本来就可见 → 返回 `"visible"`、**什么都不做**（`console.go:182-184`）；
> ② 只认 `row.PID != pid` 的自家进程 + 默认类名前缀 `"WindowsForms10"`（`:158`、`:173-178`）；
> ③ 等到 `timeout`（默认 20s）回 `"no-window"`、非原生 Windows 回 `"unsupported"`，
> **不抛异常**（`:190-192`、`:135-137`）。返回值是字符串（`"visible"`/`"shown"`/`"no-window"`/
> `"unsupported"`），给日志与诊断看 —— 与原实现的 `'shown'` 一致。

**真机复验**（用 `ctypes` 以 `STARTF_USESHOWWINDOW + SW_HIDE` 拉起产物，等价于 `.vbs`）：

```text
以 SW_HIDE 启动 → PID 22032
启动后（未干预）：visible=False title='妙手（DeployFix）'
show_hidden_gui_window → 'shown'（耗时 0.0s）
干预之后：visible=True title='妙手（DeployFix）'
独立复查：PID 22032 的可见顶层窗口 1 个
```

回归：`tests/test_winhost.py`（可见性/进程与窗口类过滤/超时/非 Windows 不支持）+
`tests/test_client.py`（线程在 `webview.start()` **之前**起、非原生 Windows 不起）+
`tests/test_client_installer.py`（`.vbs` 必须保持样式 0，可见性由应用侧兜底）。

> **（v0.56.85 复核）** 上面三份都是 **Python 参考套件**（`D52`）。
> Go 侧同一批判据：`src/testdata/golden/winhost` 的 `show_hidden_gui_window_*` 用例
> （喂 `WindowRow` 假件，断言 `visible` / `shown` / `no-window` 三档，`internal/winhost/golden_test.go`）
> + `src/internal/winhost/winhost_test.go` + `src/internal/clientshell/golden_test.go`
> （假件里 `EnsureHiddenConsole` / `ShowHiddenGUIWindow` 各记一笔，`golden_test.go:253-255`）。
> **pywebview 已被 Go 原生 WebView2 窗口取代**（`internal/nativewindow`，见
> [client-shell.md](../release/client-shell.md)）：所以"线程在 `webview.start()` 之前起"
> 这条 Python 侧的具体形状在 Go 侧不存在，但**语义等价物在**：窗口是应用自己建的，
> 建完再显（`ShowHiddenGUIWindow`）。

### ② 装到一半被打断 → 再装会被自己的安全护栏挡住

安装器有条正确的护栏：**目标目录非空且没有 `install.json` → 拒装**（避免误删用户目录）。
但"我们自己装到一半"（复制完、还没写清单时断电/Ctrl-C）留下的目录**恰好长这样**
（有 `DeployFix.cmd`/`.vbs`/`README.txt`/`install.log`、没有清单），于是再装会被挡，
提示还是"已存在且**不是本安装器的目录**" —— 既挡了正路，话也不准。

修法：**认自己的半成品**（清单缺失但启动器/README/日志在）→ 明确告知"检测到未完成的安装，
继续清理后重装"，不再要求用户猜到要加 `--force`；不认识的非空目录**仍然拒装**。
回归：`tests/test_client_installer.py`。

> **Go 落点（2026-10-08 核）**：判据 = `internal/install/client.go::ClientLooksLikeOurInstall`
> （`:123-133`，按 `ClientMarkers` 名单逐个 `Exists`），注释（`:117-122`）把 v0.26.0 这次
> 真机验收原话带过来了；"拒装"那条护栏与"半成品可继续"的分流在 `client.go` 同层，
> 另有 `ClientCheckRootAllowed`（`:138`，系统目录 / 过浅根目录两条拒绝）。
> Python 套件 `tests/test_client_installer.py` 仍在（`D52`）；Go 侧对位是
> `src/internal/install/golden_test.go` 与金标域 `src/testdata/golden/install`、
> `src/testdata/golden/wininstall`（后者是 Windows 安装器那一层 `internal/install/win` 的）。

## 12. 第六片（v0.28.0）：Shell 语义分流 —— 同一件事，两个平台不是同一件事

P3 还剩一条账：**"跑一条命令 / 跑一个脚本"在 Windows 与 POSIX 上根本不是同一件事**。
新增 `shellenv.py` 把这件事收成四个函数（`shell_kind` / `shell_argv` / `script_argv` / `describe`），
并把 `script` 形态的步骤按平台真正跑得起来。三个**真机实测**出来的坑：

> **Go 落点（2026-10-08 核）**：这一层今天是 `src/internal/shellenv` 一个包（`shellenv.go` 682 行
> + `command.go` + `shlex.go`）。四个函数的对位：
> `shell_kind` → `ShellKind`（`:210`）；`shell_argv` → `ShellArgv`（`:298`）；
> `script_argv` → `ScriptArgv`（`:509`，返回 `ScriptPlan`）；`describe` → `Describe`（`:653`）。
> 下面 ①–⑥ 六条逐条都有明确落点（见各条末注）。

### ① `powershell -Command` **不天然透传退出码** → 部署失败会报成功

```text
powershell -NoProfile -Command "cmd /c exit 7"        → 退出码 1（拿不到 7）
powershell … -Command "cmd /c exit 7; exit $LASTEXITCODE" → 退出码 7  ✓
```

所以 `shell_argv` 自动补尾巴：

```powershell
; if ($LASTEXITCODE -ne $null) { exit $LASTEXITCODE } elseif ($?) { exit 0 } else { exit 1 }
```

前半管**原生命令**的退出码，后半管**cmdlet 失败**（那时 `$LASTEXITCODE` 还是空）。

> **Go 落点**：这条尾巴是常量 `shellenv.PSExitTail`（`shellenv.go:62-63`），**逐字相同**；
> `ShellArgv`（`:298`）负责补上它。单测 `shellenv_test.go:13`（`TestPowershellArgvCarriesExitTailAndUtf8`）。

### ② `-File` 跑 `.ps1` 会**吞掉脚本里的失败**（最危险的假绿）

真机对照（Windows PowerShell 5.1，脚本 → 退出码）：

| 脚本内容 | `-File` | `& '<脚本>'` + 尾巴（现用） |
|---|---|---|
| `exit 5` | 5 | 5 |
| 最后一句 `cmd /c exit 5`（原生命令失败） | **0 ← 假绿** | **5** ✓ |
| `throw 'boom'` | 1 | 1 |
| 内部 `Get-Item C:\不存在`（非终止错误） | 0 | 0（PowerShell 语义，见下） |
| 全部成功 | 0 | 0 |

"最后一句原生命令失败"正是部署脚本最常见的失败形态（`mvn package` 失败但脚本没写 `exit`），
所以 `.ps1` 一律走 `-Command "& '<脚本>'"` 包装形式。

> **Go 落点**：`.ps1` 的包装是 `powershellRunScript`（`shellenv.go:388-396`），
> 由 `ScriptArgv`（`:509`）按 `WindowsScriptSuffixes = {".ps1",".cmd",".bat"}`（`:53`）分派；
> 单测 `shellenv_test.go:78`（`TestScriptPlanNeverFailsSilently`，即"绝不静默失败"那条）。

顺带：命令里显式 `[Console]::OutputEncoding=[Text.Encoding]::UTF8` —— 中文 Windows 上
PowerShell 默认按 OEM 代码页写 stdout，设了之后输出是 UTF-8，`proc.decode_output` 才能读对
（真机实测：`Write-Output '中文输出'` 修复前读回来是乱码）。

> **Go 落点**：常量 `shellenv.PSUtf8Prefix`（`shellenv.go:66`）；
> `proc.decode_output` → `internal/proc/proc.go::DecodeOutput`（`:74`）。

### ③ 两道"别把 interop 的 Windows 工具当 POSIX 工具"的防线

真机实测：WSL 里 `shutil.which("cmd")` **会命中 `/mnt/c/Windows/system32/cmd.exe`**
（interop 的 PATH 里就有），于是"在 Linux 上跑 `.cmd`"被判成可行 —— 然后拿着 Linux 路径
喂给 cmd.exe，报"系统找不到指定的路径"。与 §10 记的 netstat 事故同类。现在：

- `_is_windows_binary()`：`.exe/.cmd/.bat/.com` 或 `/mnt/c/` 一律算 Windows 二进制；
- POSIX 侧查找（`_posix_exe`）**排除**它们；Windows 侧查找（`_windows_exe`）在**宿主不是
  Windows 时只认 Windows 形态的路径**（避免把 `/usr/bin/sh` 当成"Windows 上的 sh"）。

> **Go 落点**：`_is_windows_binary` → `shellenv.IsWindowsBinary`（`shellenv.go:158-170`）；
> `_posix_exe` → `posixExe`（`:172`）；`_windows_exe` → `windowsExe`（`:185`）。
> 单测 `shellenv_test.go:122`（`TestInteropBinariesAreNotPosixTools`）。

### ④ `.ps1` 的编码：BOM-less UTF-8 含中文会乱码（**提示，不改用户文件**）

真机实测：Windows PowerShell **5.1** 把**没有 BOM** 的 `.ps1` 按 ANSI(GBK) 读 ——
UTF-8 无 BOM 且含中文的脚本，输出是 `中文` → `涓?枃` 这样的乱码。
PowerShell 7（`pwsh`）默认 UTF-8，没这个问题。所以 `script_encoding_hint()` 会在
`derive_script_steps` 里加一行提示；**不擅自改写用户脚本**。

> **Go 落点**：`script_encoding_hint()` → `shellenv.ScriptEncodingHint`（`shellenv.go:397`）；
> `find_script` → `shellenv.DefaultScriptNames`（`:639`，按平台排序）在
> `internal/intake/detect.go:273-282` 被消费（Windows 选 `.ps1`、POSIX 选 `.sh`）；
> `derive_script_steps` → `internal/intake/steps.go::DeriveScriptSteps`（`:24`）。

### ⑤ 假绿检测：退出码 0 不等于成功

PowerShell 的**非终止错误**不会改退出码（脚本里 `Get-Item C:\不存在` 失败后照样 `exit 0`）。
exec_command 因此加了一条：**退出码 0 但输出里有 PowerShell 报错字样**（`CategoryInfo` /
`FullyQualifiedErrorId` / `Cannot find path` / `is not recognized as the name of a cmdlet`）
→ 在结果里明确写"**不要**据此判定成功"，并给出 `suspect_success: true`（机器可读）。

> **Go 落点**：检测器 = `shellenv.LooksLikePSError`（`shellenv.go:115-123`），
> 模式表 `psErrorPatterns`（`:84-93`）—— **比原文列的多 4 条**：
> 除了上面那几条，还有 `CommandNotFoundException` / `UnauthorizedAccessException` /
> `ParameterBindingException` 与"行首 `+ ` 的错误位置标记"。原文那 4 条是**最常命中的**，
> 不是全部。调用点在 `internal/tools/exec.go:229`（`suspect := result.Code == 0 &&
> shellenv.LooksLikePSError(result.Output)`），落库字段 `suspect_success`（`:238`）。
> 注意 Go 侧为对齐 Python 的 `\b`（Unicode）与 `\s`（含 U+00A0 等）**显式重写了字符类**
> （`shellenv.go:68-93`），所以"正则文本"与 Python 不同、**行为相同**。

### ⑥ script 形态终于有步骤了（且按平台给对）

以前只有 `local` 形态推 `local_steps`，`script` 形态是空的（agent 只能自己猜怎么跑
`.ps1`/`.cmd`）。现在 `find_script` **按平台排序**（Windows 先 `.ps1`/`.cmd`，POSIX 先 `.sh`），
`derive_script_steps` 给出**项目内相对路径**的真命令：

```text
POSIX ：sh deploy.sh                 （附：等价 chmod +x deploy.sh && ./deploy.sh）
Windows：powershell -Command "& 'deploy.ps1'"     （不是 -File，理由见 ②）
        deploy.cmd → cmd /c deploy.cmd
跑不了：`# 无法执行 deploy.sh：Windows 上跑 .sh 需要 Git Bash 或 WSL（并显式用 bash）…`
```

**真机复验**（Windows 11，用仓库实现而非手写命令）：`native5.ps1`→5、`exit5.ps1`→5、
`ok.ps1`→0、`throw.ps1`→1、含 BOM 中文→`中文带BOM`、命令串 `cmd /c exit 7`→7 /
`Get-Item 不存在`→1 / 中文输出→`中文输出`、假绿检测对正常输出 False 对报错 True。

回归：`tests/test_shellenv.py` 36 项（含 POSIX 真执行的退出码透传）+ `tests/test_deploy_detect.py`
新增 4 项 + `tests/test_tools_audit.py` 新增 2 项。

> **（v0.56.85 复核）** 这三份都在（**Python 参考套件**，`D52`）。
> Go 侧同一批：`src/internal/shellenv/shellenv_test.go`（8 个 Test）+
> `src/internal/shellenv/internal_test.go`（5 个，含 `TestLooksLikePSErrorBoundaries`）+
> `src/internal/shellenv/shlex.go` 的切词语义与 `internal/intake/detect_golden_test.go`
> （`derive_script_steps` 那一档，`:363-364`）+ 金标域 `src/testdata/golden/shellenv`。
> 上面那串"真机复验"的**数值结论没有重跑**（本轮没上真 Windows）。

## 13. 第七片（v0.29.0）：服务形态 —— 免提权优先，提权只给命令

P3 最后一条功能账："把项目装成**开机就在跑**的东西"（`sc create` / `nssm` 那一类）。
真机一上手就把**我的设计前提**打掉了 —— 这一节按实测证据重写。

### ① 未提权到底能不能"登录自启"？实测四种形态

真 Windows 11 家庭中文版、**未提权**：

| 做法 | 结果 |
|---|---|
| `schtasks /create /tn x /sc onlogon /f` | ✗ **Access is denied** |
| `schtasks /create /tn DeployFix\x /sc onlogon /f`（子目录） | ✗ Access is denied |
| `schtasks /create … /sc onlogon /ru <当前用户> /f` | ✗ Access is denied |
| `schtasks /create … /sc once /st 23:59 /f` | ✓ **成功**（普通用户可以建"定时"任务） |
| 写 `%APPDATA%\…\Startup\xxx.cmd` | ✓ **成功**（登录时自动运行） |
| `sc create`（SCM 服务） | ✗ `OpenSCManager FAILED 5: Access is denied` |

结论：**任务计划的 `onlogon` 触发器需要管理员**（第一版把它当"免提权方案"是错的，被真机证伪），
Windows 上真正的免提权自启形态是**启动文件夹**；`sc create` 才是系统级服务的正路，必须要管理员。

> **Go 落点（2026-10-08 核）**：上面这段实测结论被**原样写成常量** ——
> `internal/winservice/winservice.go::StartupEvidence`（`:22-35`，注释里就是这张表），
> 并进金标 `Constants()`（`:305`）。所以它不是"文档里的一句结论"，而是**代码里的契约**。

### ② 于是机制这么选（`winservice.choose_mechanism`）

| 平台 | 权限 | 机制 | 效果 |
|---|---|---|---|
| Windows | **未提权** | `startup-folder`（写 `Startup\deployfix-<名字>.cmd`） | 登录时运行；**免管理员** |
| Windows | 已提权 | `scm`（`sc create … start= auto`） | 真服务，开机即跑、不需要有人登录 |
| Windows | 任意 | `scheduled-task` / `nssm`（显式指定） | **需要管理员** → 只列命令 |
| POSIX | 未 root | `xdg-autostart`（`~/.config/autostart/*.desktop`） | 桌面登录时启动 |
| POSIX | 未 root | `systemd-user`（显式指定） | `systemctl --user enable --now` |

> **Go 落点**：`winservice.choose_mechanism` → `internal/winservice/winservice.go::ChooseMechanism`
> （`:228-248`），规则与表逐行对上（`elevated == nil` **按未提权处置**，`:227`）；
> 机制名字面量 = `MechanismStartup`（`"startup-folder"`）等六个常量（`:13-20`）。
> 落盘路径/内容：`StartupDir`（`:101`）/ `StartupEntryPath`（`:113`，`deployfix-<名字>.cmd`）/
> `StartupEntryScript`（`:123`）/ `AutostartDir`（`:134`）/ `DesktopEntry`（`:157`）/
> `SystemdUserUnit`（`:171`）。

### ③ 提权边界（ADR-7 的落地）：**要管理员就只给命令，绝不代跑**

`plan_install()` 把计划摊成两类：`steps`（免提权，会真的执行）与 `elevated_steps`
（**永不执行**，只列出来）。真机复验：`apply_plan()` 对 SCM 计划 `ran == []`，
三条步骤全进 `blocked`；而真跑一次 `sc create` 系统确实拒（Access Denied）——
说明预检拦在**动手之前**是对的。卸载同理：启动文件夹那条自动删（真删成功），
`schtasks /delete` 与 `sc delete` 只给命令。

**纪律**：本程序**不弹 UAC、不提权、不装服务**；需要管理员时给的是**可整条复制**的命令 +
代价说明（"这会对所有用户生效 / 开机自启"）。

> **Go 落点**：`plan_install()` → `internal/winservice/install.go::PlanInstall`（`:29-101`），
> SCM 那三步骤就在 `:69-73`；`apply_plan()` → `internal/winservice/apply.go::ApplyPlan`（`:47-113`），
> **`ElevatedSteps` 在全树只有一处被引用**（`apply.go:54` 的 `append(result.Blocked, ...)`），
> **从不交给 runner** —— 这条由 `go/parser` 写的结构守卫 `winservice/guard_test.go` 钉住（`apply.go:44-46`）。
> 卸载 = `PlanUninstall`（`install.go:116-142`）：Windows 那支 `Removals` 只删启动项、
> `schtasks /delete` 与 `sc delete` 进 `ElevatedSteps`（`:126-130`）。
> `sc.exe` 那个"等号后必须有空格"的坑 = 常量 `ScOptionNote`（`winservice.go:37-40`），
> argv 里把 `binPath=` 与值拆成两个 token（`install.go:70`）。

### ④ 落盘的东西长什么样（真机产出）

```bat
@echo off
rem DeployFix 自启项：myapp（登录时运行；删掉本文件即取消）
cd /d "D:\proj"
cmd /c deploy.cmd
```

- **不隐藏窗口**：项目自己的服务日志正好留在这里（而且 `STARTUPINFO` 那套隐藏窗口的坑
  v0.26.0 已经踩过，不在新地方复用）；
- 文件里**自带卸载说明**（"删掉本文件即取消"）——用户不需要回来查文档；
- POSIX 侧对应 `~/.config/autostart/deployfix-<名字>.desktop`（`X-GNOME-Autostart-enabled=true`）。

> **Go 落点**：上面这段 `.cmd` 的正文由 `StartupEntryScript`（`winservice.go:123-131`）
> **逐字节**产出（含 `cd /d "<workdir>"` 与 CRLF 结尾）；`.desktop` 的
> `X-GNOME-Autostart-enabled=true` 在 `DesktopEntry`（`:165`）。金标域 `src/testdata/golden/winservice`
> 把这两段文本冻住（`internal/winservice/golden_test.go`）。

### ⑤ 验收入口

```bash
deployfix service status                      # 本机能装成什么 + 这个项在不在
deployfix service plan  myapp -c '<启动命令>'  # 只打印计划（不执行）
deployfix service install myapp -c '<启动命令>' [--dry-run]   # 免提权那部分真装
deployfix service uninstall myapp             # 用户级自动清，系统级给命令
```

`verify_services`（部署验证）在 Windows 上遇到"服务未安装"时，现在会**直接把可复制的
命令给出来**（免提权方案 + 系统级方案 + `deployfix service plan` 指引），而不是只说
"请检查是否完成 sc create / nssm install"。

> **（v0.56.85 复核）** 四条命令是**当时的 Python CLI** 形状；Go 侧 `service` 子命令与
> `winservice.Describe`（能力自述，`apply.go:171-203`）/`Status`（只读现状，`:120-164`）/
> `ApplyPlan` 都已迁完（`internal/verify/winservice.go` 是薄转发 + 结构守卫，见 §7 注）。
> 上面那组命令**本轮没有实跑**，只核了代码路径。

**真机复验**（Windows 11）：`describe()` → 默认机制 `startup-folder`、`is_elevated()` 与
`whoami /groups` 的完整性级别一致；`apply_plan` 真写出 `Startup\deployfix-*.cmd`（内容如上）、
`status` 看得到、卸载**真删掉**（`status` 随即为 false）；SCM 计划 `ran == []` 且真跑被拒；
`schtasks onlogon` 被拒 / `once` 成功（两条都实测）。
回归：`tests/test_winservice.py` 25 项。

> **Go 落点（2026-10-08 核）**：上面那一串对位到
> `winservice.Describe`（`apply.go:171-203`，`elevated` 是三态 `true`/`false`/`null`）/
> `winservice.IsElevated`（`winservice.go:59-64`，只问 token 的 `TokenElevation`，
> 不靠"用户名是不是 Administrator"）/ `winservice.ApplyPlan`（`apply.go:47`）/
> `winservice.Status`（`apply.go:120`）。**Python 的 25 项**对应 Go 的
> `internal/winservice/golden_test.go`（金标域 `src/testdata/golden/winservice`）+
> `winservice/assembly_test.go`（262 行）+ `winservice/guard_test.go`（结构守卫，
> 钉住"`ElevatedSteps` 从不交给 runner"）+ `verify/winservice_forward_test.go`（钉住薄转发）。
> ✅ **2026-10-08 二轮**：`tests/test_winservice.py` 静态计数 = **25 个 `def test_`**
> （与"Python 的 25 项"一致；**没有运行** —— 它测的是已归档的参考实现）。
> 同族的另外三个也数了：`test_winhost.py` **45**、`test_shellenv.py` **26**、`test_console_safe.py` **22**。

## 14. 第八片（v0.30.0）：**原生 Windows 上 `exec_command` 一条命令都跑不起来**

这一片是"真机 + 真 LLM"验收挖出来的：用户给了 API key 之后，我在装好的产物上跑
`DeployFix.exe up <工程> --yes`（P3 的达成标志那条），第一次结果是：

```text
x exec_command 命令无法启动: [WinError 10038] 在一个非套接字上尝试了一个操作。
（连续 6 轮，argv 与字符串两种形式、连 `python --version` 都一样）
状态 → ESCALATE
| 无法推进部署：命令执行通道完全不可用 ... 属于工具/宿主层故障，而非项目问题 |
```

agent 的判断完全正确：**宿主层故障**。根因在 `tools/builtin.py` 的 `_run_streaming` ——
它用 `select.select([proc.stdout], …)` 做超时轮询，而 **Windows 的 `select()` 只接受套接字**，
对管道会抛 `WSAENOTSOCK`（10038）。也就是说：**在原生 Windows 上，前台命令执行从来没成功过**
（POSIX 上一直好好的，所以本机 + CI 全绿也没暴露）。

修法：**改用读线程**（`threading.Thread` 逐行读，主线程 `proc.wait(timeout)` 管超时），
两个平台行为一致；并加**源码守卫**禁止执行通道再用 `select`/`selectors`（这类平台受限调用
在 Linux 上永远测不出来，只能靠守卫 + 真机验收）。

> **（v0.56.85 复核）Go 侧的对位**：这条流式通道今天是
> `src/internal/proc/stream.go` —— **`os.Pipe()` + 一个读 goroutine**（`:105-176`），
> 主线程 `cmd.Wait()`（`:178`）；**全树没有 `select`/`selectors`**。
> "源码守卫"对位 `src/internal/proc/exec_guard_test.go`（扫"别的包不许直接 `os/exec`"，
> 例外要写 `//proc-allow-exec: 理由`，规则写在 `proc.go:12-15`）。
> `tools/builtin.py` 里那个 `_run_streaming` 在 Go 侧对应 `internal/tools/exec.go` 的
> `deps.Runner(...)` 调用（`:185-192`）+ `internal/proc` 的生产原语。

### 真机证据（含"修之前 agent 是怎么绕过去的"）

| 阶段 | 结果 |
|---|---|
| 修之前（v0.29.0 产物，LLM 驱动 `up`） | 退出码 0 但**端口没起来**；agent 报"命令执行通道完全不可用"并 ESCALATE；6 轮空转 |
| 修之前（同一产物再跑一次） | **过了**：agent 用 `read_file` + **后台启动**（不走 select）+ `wait_service_ready` + `verify_probe` 绕过了坏掉的前台通道；但它自己在结论里备注"部分 exec_command 调用返回 WinError 10038" |
| 修之后（v0.30.0 产物，LLM 驱动 `up`） | **干净通过**：37s / 9 次工具调用 / 10 迭代 / 29.5k tokens —— `exec_command` 正常、后台启动 pid=37912、端口 OPEN、**agent 自己**用 `exec_command` 拿到 `200 deployfix-up-acceptance-ok`、`verify_probe` 进程存活 → VERIFY → SUCCESS → 沉淀案例 |

> **两条教训**（都值得记住）：
> ① "退出码 0 + 独立验证通过"也可能**掩盖**一个真实故障 —— agent 会绕过坏工具，所以
>   报告里的**每一句备注都要读**（那句"部分调用返回 10038"就是线索）；
> ② 平台受限的系统调用（`select` 对管道、`os.kill(pid,0)`、`STARTUPINFO` 隐藏窗口…）
>   在 Linux 上测不出来 —— 这一类的账只能靠**真机验收**加**源码守卫**一起还。

> **Go 落点（2026-10-08 核）**：Go 侧**结构上不可能再犯**这条 —— 子进程只有
> `internal/proc` 一个入口（包注释第 13-15 行），流式那条用 **`os.Pipe()` + 一个读 goroutine**
> （`proc/stream.go:105-176`，主线程 `cmd.Wait()`，`:178`），**没有任何 `select`/`selectors`**；
> 并且有源码守卫 `internal/proc/exec_guard_test.go` 扫描"别的包不许直接 `os/exec`"
> （例外要写 `//proc-allow-exec: 理由`）。上面那两条教训**与语言无关，原样保留**。

### 同一次验收里揪出的第二个真机 bug：安装器的 `say` lambda 绕过了 `safe_print`

重装 v0.30.0 时（**没有** `PYTHONIOENCODING=utf-8`）安装器崩了：

```text
UnicodeEncodeError: 'gbk' codec can't encode character '\u2713' in position 2
  at client_installer.main → say=lambda m: print("  " + m)
```

v0.24.0 修 GBK 那次把**行首**的 `print("✓ …")` 换成了 `safe_print`，但
`say=lambda m: print("  " + m)` 这种**嵌在调用里的 print** 被漏掉了 —— 而它打印的正是
调用方传进来的、带 `✓` 的消息。之前几次安装没暴露，只是因为我恰好带着
`PYTHONIOENCODING=utf-8` 跑（**用户双击/命令行默认没有这个变量**）。

修法（三件一起）：① 6 个 `python -m` 入口模块里的**裸 `print` 全部换成 `safe_print`**（34 处）；
② 每个 `main()` 开头补 `harden_streams()`（兜底：不可编码字符降级成 `?` 而不是抛）；
③ **守卫升级** —— 旧守卫的正则 `^\s*print\(` 看不见 lambda，现在改成"入口模块里不许出现
非 `safe_print` 的 `print(`"，并加了一条**真跑 GBK** 的端到端回归
（`PYTHONIOENCODING=gbk` 装假产物，必须退出码 0 且无 `UnicodeEncodeError`）。

> 顺带记一个**自己踩的坑**：机械替换 `print(`→`safe_print(` 时，把
> `subprocess.run([exe, "-c", "import PyInstaller; print(...)"])` 里**字符串内的 print**
> 也换了（那个子进程里没有 `safe_print`）→ 构建直接报"找不到 PyInstaller"。
> 教训：**批量替换必须排除字符串字面量**；守卫里也为此保留了明确的 `skip` 名单。

> **（v0.56.85 复核）** 这一条的**具体形状**（`safe_print` / `harden_streams` / 34 处 /
> `PYTHONIOENCODING`）全是 Python 时代的，随实现归档；但**教训完全成立、原样保留** ——
> Go 侧的等价物是"所有输出走 `ui.SafeConsole`"（§9 的 Go 落点）+ 缺宿主 Console 时
> **当场 panic 点名**（`ui.MakeConsole`，`console.go:66-69`），以及"批量替换要排除字符串字面量"
> 这条通用教训（与语言无关）。**本轮未在真机复验**。

## 15. 第九片（v0.31.1）：`engine stop` 在 Windows 上直接崩（`signal.SIGKILL` 不存在）

同一次真机操作里冒出来的：`DeployFix.exe engine stop` 抛

```text
AttributeError: module 'signal' has no attribute 'SIGKILL'
[PYI-37072:ERROR] Failed to execute script '__main__' due to unhandled exception!
```

`engine.stop()` 的"优雅停 → 强制停"写的是 `signal.SIGTERM` → `signal.SIGKILL`，
而 **`SIGKILL` 是 POSIX 专属，Windows 上根本没这个属性**（`SIGTERM` 有，但 `os.kill`
在 Windows 上只有 CTRL_C/BREAK 语义，真正的终止要走 `taskkill`）。

后果不只是报错：**引擎没停、`engine.json` 还留着** → 下一次 `engine start` 会以为引擎在跑
（幂等复用），用户看到的是"停了但还在"。修法：取信号值一律走
`_graceful_signal()` / `_force_signal()`（内部 `getattr(signal, "SIGKILL", 0)`），
由 `_signal_pid` 在 Windows 上转成 `taskkill /T /F`（这条路早就有了，只是 stop 没走到）。

**真机复验**：`engine start --port 18990`（隔离 HOME）→ `engine stop` → `✓ 引擎已停止`、
退出码 0、`engine.json` 已清理。

回归：`tests/test_engine.py` +4 —— **ast 源码守卫**（`engine.py` 不许直接引用
`signal.SIGKILL/SIGTERM`；注释里提到它们是对的，正则守卫会误报）、平台模拟
（`delattr` 掉两个属性后包装函数仍返回 int）、`stop()` 两次调用分别用优雅/强制取值。

> **Go 落点（2026-10-08 核）**：`_graceful_signal()` / `_force_signal()` →
> `internal/engine/platform_windows.go::gracefulSignal` / `forceSignal`（`:23` / `:25`，
> **两个都返回 0** 占位）；`_signal_pid` → `sendSignal`（`:27-30`），Windows 上统一走
> `winhost.KillPID(..., force, tree=true)` → `taskkill /T /F`。
> 同一个文件还记了**同族的第二个静默失效**（`:15-17`）：`os.kill(pid, 0)` 在 Windows 上不是
> 存活探测，所以 `pidAlive`（`:32`）走 `winhost.PidAlive`；`cmdlineOf`（`:36`）改走
> `winhost.ProcessCommand` —— **参考实现的 `_cmdline` 无条件读 `/proc/<pid>/cmdline`，
> 那把"防 pid 复用误杀"的锁在 Windows 上从来没生效过**，Go 侧把它真正扣上了。
> Python 套件 `tests/test_engine.py` 仍在（`D52`）；Go 侧对位是
> `src/internal/engine/assembly_test.go:420`（结构守卫点名 `winhost.KillPID(` / `winhost.PidAlive(`）
> 与 `internal/engine/golden_test.go`。

> 与 §14 同源（已归档）：archive/windows-duplicates.md

## 16. 第十片（v0.34.0）：更新客户端时才发现 —— **Windows 上换不动"正在用"的安装目录**

自动替换（`deployfix update --download --apply`）的设计前提是"旧目录**改名**挪走，
新版本装进空位"，这样运行中的实例不受影响。第一版在 Linux 上验得很漂亮（真产物、
真安装、真引擎进程跑着，替换成功且运行中的引擎没被打断）。
真 Windows 上一跑，**当场被系统拒绝**：

```text
x 未应用更新：挪不动旧安装（PermissionError: [WinError 5] 拒绝访问。:
  'D:\...\DeployFix\app' -> 'D:\...\DeployFix\app.old-0.1.0'）：通常是权限或被占用 —— 关掉客户端后重试
```

于是逐条探明白（`_scratch/win_rename_probe.py`）：

| 场景（引擎正跑着） | 结果 |
|---|---|
| `app/` → `app.old-x`（目录级） | ❌ `WinError 5` |
| `app/DeployFix/` → …（子目录级） | ❌ `WinError 5` |
| 运行中的 `DeployFix.exe` → 改名 | ✅ 能改（镜像句柄带 `FILE_SHARE_DELETE`） |
| 被映射的 `_internal/_asyncio.pyd` → 改名 | ✅ 能改 |
| 同名**覆盖写**在用的 `.pyd` | ❌ `Permission denied` |
| `_internal/base_library.zip` → 改名 | ❌ `WinError 32`（这个句柄不带删除共享） |
| 停掉引擎后再改目录 | ✅ 能改 |

**结论：只要有进程从安装目录里跑着，Windows 就不让改目录名**（Linux 上没这个限制）。
"运行中原地换"这条在 Windows 上**不成立**，硬来只会得到一个半成品安装。

所以 v0.34.0 在 Windows 上的行为是**两步做成**，而不是假装一步：客户端开着时
`--apply` **一个文件都不动**，改为准备好 `<root>\.update\apply.cmd` ——
它先等 `DeployFix.exe` 全部退出，再用 `.update\payload` 里那份**不在被替换目录里**的
新产物完成替换。真机复验：开着引擎跑 `--apply` → 退出码 1 + 明确原因 + 现有安装原样
（版本仍 0.1.0）→ 起 `apply.cmd` → **12 秒后它还在等**（引擎没退，它就不动手）→
停引擎 → 它自己完成，`install.json` 与入口都变成 0.34.0。

两个"脚本自身"的坑也一并记下：
- **`.cmd` 必须纯 ASCII**：批处理是 cmd.exe 按**当前代码页**逐字节读的，
  写 UTF-8 中文会乱码（与 §11 里 PowerShell 把无 BOM UTF-8 当 ANSI 读是同一类坑）；
- **脚本不能删自己所在的目录**：`apply.cmd` 正被 cmd.exe 读着，
  所以"顺手清 `.update`"这一步在延迟替换这条路上被显式跳过，留给下一次应用。

还有一处同批修掉的**假回滚**（Linux 上也会中）：`client_installer.install` 默认先
`rmtree(root)` 再铺 —— 会把更新器刚改名让位的 `app.old-*` **一起删掉**，
备份没了，`backup.rename(app_dir)` 只是静默失败。真机跑真实安装路径才发现
（注入式失败测不到它）。修法：`install(..., keep_root=True)`（更新器专用）+ 回滚时连
`install.json` 一起改回。

> **Go 落点（2026-10-08 核）**：延迟替换那套今天在 `src/internal/release/`：
> 常量 `PendingDir = ".update"`（`release.go:59`）；`.update/apply.cmd` 的**逐字节正文** =
> `apply.go::DeferredScriptText`（`:49-88`）；"把已自检过的新包搬进 `.update/payload`" =
> `PrepareDeferredApply`（`:90` 起）；"不许顺手清 `.update`（脚本正被 cmd.exe 读着）" =
> `apply.go:131-141` 的判据 + `CleanupPending`（`:142`）；决策分支在 `apply.go:275`
> （客户端开着 → 准备 `.update\apply.cmd`）。
> **假回滚那一处**：清单**跳过** `app.old-*` 与 `.update/`，见
> `internal/install/client.go:1187-1210`（`ClientInstallFiles`）与 `internal/install/api.go:74`。
> 两条"脚本自身的坑"（`.cmd` 纯 ASCII、脚本不能删自己所在目录）**与语言无关，原样保留**；
> 第二条在 Go 侧有对位代码与注释（`release/apply.go:131-141`）。

## 17. 第十一片（v0.39.0）：双击窗口版产物"终端一直闪"—— 探测子进程各自弹了个控制台

**用户报的现场**（就是这一片的价值）：双击 `DeployFix.exe`（PyInstaller `console=False` 的窗口版）
后**终端窗口一直闪**，客户端窗口出来之后**还在闪**，反反复复。

排查不是靠猜：写了个采样器（`_scratch/win_flash_who.ps1`）用 `EnumWindows` 每 100 ms 数一遍
**可见的控制台窗口**（`ConsoleWindowClass` / `CASCADIA_HOSTING_WINDOW_CLASS`），并把闪窗的宿主进程记下来。
结论很直接：

```text
flash_bursts=9
console-window owners:
  26680 -> WindowsTerminal | …\WindowsTerminal.exe
  2724  -> WindowsTerminal | …
  …（每次闪都是一个 Windows Terminal 窗口）
```

**机制**：窗口版产物**自己没有控制台**。它每跑一次 `tasklist` / `netstat` / `sc` / `powershell`
（探活、查端口、查服务 —— 而这些**都在轮询里**：引擎就绪等待、界面状态刷新），
Windows 就给那个子进程**新建一个控制台窗口**（本机默认宿主是 Windows Terminal）。
从命令行手动跑产物时子进程会**继承**已有控制台，所以开发态、之前的验收里**根本看不见**这个问题。

**修法（一处，而不是几十处）**：给父进程分配一个**隐藏控制台**（`AllocConsole()` + `ShowWindow(hwnd, SW_HIDE)`），
之后的控制台子进程全部**继承**它 → 谁都不弹窗。见 `winhost.ensure_hidden_console()`，
在**客户端壳启动**与**引擎拉起**两条路上各调一次（两条路各自会探测）。
为什么不在几十个 spawn 点上逐个加 `CREATE_NO_WINDOW`：**漏一个就是一个闪窗** ——
不过 `proc.run_text` 仍然带上了这个标志（双保险，且对"父进程没有控制台"的其它入口也有效）。

两条边界：**已经有控制台**（命令行里跑，或 `console=True` 的产物）→ 什么都不做（不抢用户的控制台）；
非 Windows / ctypes 出任何问题 → 返回 False，**绝不抛**（这只是体验修复，不该影响启动）。

> **Go 落点（2026-10-08 核）**：`winhost.ensure_hidden_console()` →
> `internal/winhost/console.go::EnsureHiddenConsole`（`:83-102`）：已有控制台 → 返回 `false`
> 什么都不做（`:92`）；非原生 Windows → `false`（`:88`）；`AllocConsole` 失败 → `false`（`:95`）；
> 成功 → `HideConsole` 并返回 `true`（`:98-101`）。诊断逃生开关
> `DEPLOYFIX_NO_HIDDEN_CONSOLE`（`1`/`true`/`yes`，`:84-87`）。
> **"两条路各调一次"在 Go 侧也真的是两条**：客户端壳 `clientshell/clientshell.go:575`
> （`deps.Winhost.EnsureHiddenConsole()`）+ 引擎 `engine/system.go:119`
> （`EnsureHiddenConsole: func() { winhost.EnsureHiddenConsole(winhost.System()) }`）。
> 双保险那个标志 = `proc.CreateNoWindow = 0x08000000`（`internal/proc/proc.go:31`）+
> `Options.ShowWindow`（`:66`）/ `applyHiddenWindow(cmd, !opts.ShowWindow)`（`:158`）。

**真机 A/B（同一台机器、同一个产物路径、同一段 20 秒）**：

| | 闪窗次数 | 控制台窗口宿主 | 客户端窗口 | 引擎 |
|---|---|---|---|---|
| 修复前 | **9–11 次/20 秒** | WindowsTerminal | — | — |
| 修复后 | **0** | 无 | `WindowsForms10… \| 妙手（DeployFix）`（**可见**） | HTTP **200** |

第二行那个"窗口可见"是特意验的：v0.26.0 踩过"把窗口藏起来"的坑（`.vbs` 用 `WshShell.Run(cmd, 0)`
的 STARTUPINFO 把第一次 `ShowWindow` 改写成 SW_HIDE，结果**双击后屏幕上什么都没有**），
所以这次必须同时证明"不闪窗"且"窗口照常显示"。

回归：`tests/test_winhost.py` +5（非 Windows 空操作 / 已有控制台不抢 / 分配并隐藏 / 绝不抛 /
**源码守卫：客户端壳与引擎两条路都必须装**）+ `tests/test_proc.py` +5（`hidden_kwargs` 的平台边界、
`run_text` 带标志、可显式关掉、源码守卫扫会起控制台工具的地方）。

> **（v0.56.85 复核）** 这两份是 **Python 参考套件**（`D52`）；但"**两条路都必须装**"这条守卫
> 在 Go 侧**同样存在**：`src/testdata/golden/winhost` 的 `ensure_hidden_console` 档
> （`internal/winhost/golden_test.go:155` 驱动 `winhost.EnsureHiddenConsole`）+
> 装配守卫扫生产接线（`clientshell/clientshell.go:575`、`engine/system.go:119` 两处，
> 本轮现场核到）。"不可编码/平台受限调用在 Linux 上测不出来 ⇒ 只能靠真机 + 源码守卫"
> 这条方法论与语言无关，**原样保留**。

### 追加（v0.39.1）：用户报"点环境自检也闪" —— 引擎那条路漏了 + 测量方法本身有坑

第一版修的是**客户端壳**那条路（`ClientShell.run()`）。用户随后报了第二现场：
在界面里点**环境自检**照样闪。自检跑在**引擎进程**里（`POST /api/selfcheck` →
`preflight/selfcheck.py` 的 `subprocess.run`），所以问题的实质是：**引擎有没有那个隐藏控制台**。

**排查过程中先踩了自己的坑**：用 PowerShell 的 `Start-Job` / `invoke-*` 去触发自检时，
**测量工具自己**（node → powershell → job → cmd 启动器那条链）也会冒出控制台窗口，
于是"闪"被算到客户端头上。改正三件事：

1. 触发者换成 **`pythonw.exe`**（无控制台的 Python，只发一个 HTTP 请求，见 `_scratch/selfcheck_post.py`）；
2. 加**对照组**：同样时长、**完全不触发自检** —— 结果那次"1 次闪窗"对照组里**一样存在**，
   归属链是 `WindowsTerminal ← svchost ← services ← wininit`（**系统服务起的窗口**，跟我们无关）；
3. 数窗口时**按进程血缘过滤**：只统计"最近若干级祖先是 `DeployFix.exe`"的控制台窗口。

修法：**让引擎自己也装一个隐藏控制台**（`engine.serve()` 开头调 `winhost.ensure_hidden_console()`，
幂等）—— 不能指望继承：引擎可能被旧版客户端拉起、被手工启动，或继承被 `start_new_session`
之类的差异打断。另外给诊断包加了 `console.json`（`winhost.console_state()`），
让**进程自己**回答"我有没有控制台、那个窗口可不可见"，而不是靠外部数窗口。

**真机结论（同一台机器，安装版 0.39.1）**：

```text
引擎自报（/api/v1/diagnostics → console.json）：
  {"engine_process": {"platform":"nt","frozen":true,"has_console":true,"window_visible":false}}

连跑 3 次环境自检（触发者 pythonw，按血缘归因）：
  console_windows_belonging_to_DeployFix=0
  console_windows_from_other_processes=143   ← 别的程序/系统服务的窗口（不计血缘就会误判）
```

还有一条**流程教训**记在这里：修完第一版我复用了同一个版本号 0.39.0 重建产物，
结果更新器按版本号判"已经是最新"→ **用户机器上那份根本没被换掉**（自检照样闪）。
于是有了 **v0.39.1**：改完必须升版本号，否则发不出去。

> **Go 落点（2026-10-08 核）**：`console.json` 的自述内容 =
> `internal/winhost/console.go::ConsoleState`（`:55-73`，字段与顺序
> `platform` / `frozen` / `has_console` / `window_visible`，**逐字节进诊断包**）；
> 进诊断包的接线在 `internal/diag/diag.go:288`。
> 引擎那份接线 = `engine/system.go:119`（`EnsureHiddenConsole` 注入点）+ `engine/deps.go:403`
> 的接缝声明；**幂等**由 `EnsureHiddenConsole` 自己保证（已有控制台 → 直接 `false`，`console.go:92`）。
> "按进程血缘数窗口"这套**测量方法**（含"测量工具自己也会冒窗口"那条自省）与语言无关，
> **原样保留** —— 它是这一节的真正价值。
> `frozen` 这一格在 Go 侧**默认 `false`**（`winhost.go:59-61`：打包形态还没定，**不猜**），
> 所以上面那行 `"frozen":true` 是**当时的 Python 产物**报的，Go 产物今天会报 `false`。

## 18. 第十二片（v0.42.0）：模板库在 Windows 上被自检挡住 —— **判据本身错了**

用户报的现象："windows 上的客户端使用模板库的模板时自检直接会出现执行环境的问题"。

**先复现，不猜**（临时目录生成 redis 模板工程 → 打用户正在运行的引擎 `/api/selfcheck`，`fix=false` 只报告）：

```text
blocked = True｜✔ 9 通过 / ⚠ 1 警告 / ✖ 1 阻断｜需人工 1 项
[BLOCK] 执行环境：Windows 原生 Python（win32）——Docker 镜像为 Linux 容器
        建议：在 WSL2 里执行：wsl -d Ubuntu-22.04 -e bash -lc '<你的命令>'
[OK   ] Docker CLI：docker 命令可用
[OK   ] Docker 守护进程：可达（29.7.2）
[OK   ] Compose 兼容层：docker-compose｜5.4.0｜docker-compose（standalone）
```

根因在 `preflight/selfcheck.py` 的平台检查：**只要宿主是 Windows、项目要 Linux 容器，就一路
BLOCK**，还让人去 WSL 里执行。可它**自己旁边几行就写着"守护进程可达、compose 可用"**——
判据是"宿主 OS"，而真正该问的是"**本机 Docker 能跑什么容器**"：

```text
$ docker info --format '{{.OSType}}'      → linux         ← Docker Desktop（WSL2 后端）本来就跑 Linux 容器
$ 用户机器上现成的容器：docker-nginx-1 / dify 栈
  com.docker.compose.project.working_dir = E:\Dify\dify-main\docker，compose v5.4.0
```

也就是说：**Windows 原生 + Docker Desktop 跑 Linux 容器这件事，这台机器早就做到了**。

**后果比"报错"更糟**：`manual=True` → `Report.blocked` → `[selfcheck].block_on_error=true`
→ 会话在进 Agent 循环**之前**就 BLOCKED，Agent 一次都没跑。而且会话行原本只在
`Agent.run()` 里创建 → **被阻断的尝试在"历史"里查不到**（真机 `sessions.db` 里 0 条 BLOCKED，
用户事后完全没法复盘是什么挡的）。

**修法**（v0.42.0）：

1. 判据改成"本机 Docker 能跑什么容器"：`OSType=linux` → **放行**（detail 写明用了哪个
   docker、什么类型）；`OSType=windows`（Windows 容器模式）→ 阻断，但给**真能救**的指令
   （Docker Desktop 托盘 → Switch to Linux containers，WSL 只作为次级备选）；
   探不到（守护进程不可达）→ 平台项只 **WARN**，准确原因交给紧邻的"Docker 守护进程"检查说
   （避免"Windows 不能跑 Linux 容器"这种误导性理由 + 双重阻断）；
2. 阻断也**落库**：`BLOCKED` 终态 + 阻断项摘要写进 `sessions.db`，历史里能回看；
   并把 `BLOCKED` 加进 `gc.RECYCLABLE_STATES`（否则这类会话永不回收）。

**真机验收（源码树，真 Docker、真 LLM，临时 HOME + 真实配置副本；关掉 auto_pull/auto_fix 不动机器）**：

```text
1) 单独自检：blocked=False｜✔ 10 通过 / ⚠ 1 警告 / ✖ 0 阻断
   [OK] 执行环境：Windows 原生（win32）——本机 Docker 跑的是 **Linux 容器**
        （OSType=linux，Docker 29.7.2）：compose 可直接执行，无需进 WSL
2) 起部署会话（mission=bringup）：
   事件序列 project_ready → selfcheck_report(blocked=false) → session_created →
   llm_start → llm_end → tool_call ×2 → approval_request      ← Agent 真的开始干活了
   会话终态：不是 BLOCKED
3) 会话落库：[('s241fb4b6a7', 'ESCALATE')]
```

**回归**：`tests/test_windows_deployable.py`（win + OSType=linux → 放行；win + 容器模式 →
阻断且 fix 带 "Switch to Linux containers"；local/script 不受影响）+
`tests/test_selfcheck.py`（未知类型只 WARN、真原因由守护进程检查给出）+
`tests/test_web.py`（阻断会话落库且摘要含阻断项）+ `tests/test_gc.py`（BLOCKED 可回收）。

**顺带记两条同机器上不是 bug 但要知道的事实**：① 这台机器的 `docker compose` **插件缺失**
（`docker --help` 里没有 compose），项目已正确回落到 standalone `docker-compose.exe` v5.4.0；
② 拉镜像很慢（`redis:7-alpine` 十分钟没拉完）——`images` 检查是 WARN + `auto_pull`，
配合 `pull_timeout_s=600` 在慢网下要留意。

> **Go 落点（2026-10-08 核）**：判据层 = `internal/selfcheck/facts.go::NeedsLinuxContainers`（`:125`）
> 与 `internal/selfcheck/runselfcheck.go:116`（调用点）/ `:130-140`（`docker info --format
> '{{.OSType}}'` 取值那一段）；`[selfcheck].block_on_error` 在
> `internal/config/default_config.toml:129`。这套"判据改成问本机能跑什么容器"的结论**已进 Go**。

## 18.5 Go 时代补记（2026-10-08 新增）：PE 资源段 / PerMonitorV2 DPI 清单

§1–§18 是 Python 时代的账。**换成 Go 之后冒出两个只在 Windows 上存在、而且"不报错、只是难看"的问题**
—— 它们不在上面任何一片里，补在这里。两件事都在 `src/internal/winres`（**不是** `internal/winhost`：
那里是"跑命令、问系统"，这里是"**往产物里塞资源**"）。

### ① 图标不显示：`go build` 默认不带任何资源段

PyInstaller 打包时 `client_packaging.py` 会带 `icon=assets/deployfix.ico`，所以产物有图标；
Go 交叉编译出来的 exe **一个资源段都没有**（实测：已装 `DeployFix.exe` 的 PE 数据目录第 3 项
`rva/size = 0/0`）⇒ 桌面/开始菜单那些 `.lnk` 里写的 `IconLocation = "<exe>,0"` 取到"什么都没有"
⇒ 资源管理器只能画个通用图标（快捷键图标、任务栏图标、文件属性里的图标**都取自这一个资源段**）。

**为什么不引 `rsrc` / `go-winres` / `windres`**：本机与 CI 都拉不到新依赖，也没有 mingw 的 `windres`。
而资源段格式是公开稳定的、Go 链接器**本来就支持** `.rsrc` 段 ⇒ 自己写生成器，把产物落成 `.syso`
**提交进仓库**（`cmd/deployfix-client/rsrc_windows_amd64.syso` 与 `cmd/deployfix-setup/...`），
`go build` 自动收集；另加 **drift 守卫**钉住"`.syso` 与 `assets/deployfix.ico` 一致"
（改了图标却没重生成 ⇒ 当场红）。重生成命令：`cd src && go run ./scripts/mkwinres`。

### ② 界面"特别糊"：**DPI 感知级别由清单决定，运行时改不了**

用户原话：「界面内容特别糊，分辨率感觉特别低」。根因：**进程是 DPI unaware** ⇒
在 125%/150% 缩放的屏幕上 Windows 把**整个窗口位图拉伸**（实测：屏幕物理 2560x1440、
进程只看到 2048x1152、窗口 1280x720 被拉成 1600x900）⇒ 字全是软的。
在源码环境里调 `SetProcessDpiAwarenessContext` 能救，**冻结产物救不了** ——
PyInstaller 的清单已经把进程钉成 `system-aware`，那些 API 只会照着既有级别报数。
（Edge 应用模式那一档没这问题，只因为 `msedge.exe` **自己声明了** DPI 感知。）

**治法**：往同一个 `.syso` 里加 **`RT_MANIFEST`（应用清单）**，进程**启动那一刻**就生效：

```xml
<dpiAware xmlns="http://schemas.microsoft.com/SMI/2005/WindowsSettings">true/pm</dpiAware>
<dpiAwareness xmlns="http://schemas.microsoft.com/SMI/2016/WindowsSettings">permonitorv2,permonitor</dpiAwareness>
<supportedOS Id="{8e0f7a12-bfb3-4fe8-b9a5-48fd50a15a9a}"/>   <!-- Win10/11 -->
```

`dpiAware` 给老系统（Win7/8.1）认，`dpiAwareness` 给 Win10 1703+ 认，
**`PerMonitorV2` 才是要的那一档**（窗口跨屏搬动时按目标屏 DPI 重画，而不是位图拉伸）；
`supportedOS` 那条 GUID 是告诉系统"这个程序认识新系统"（否则会走兼容性垫片）。
清单 id **必须 = 1**（`CREATEPROCESS_MANIFEST_RESOURCE_ID`）—— 写成别的值 Windows 就当没这段，
**DPI 声明会静默失效**。

> **Go 落点（2026-10-08 核）**：包 = `src/internal/winres`（`winres.go` 379 行）。
> 三条路径：`Generate(ico) → (blob, relocs) → COFF()`（`:70` / `:114` / `:219`）；
> 资源类型常量 `rtIcon=3` / `rtGroupIcon=14` / `rtManifest=24`（`:38-48`）；
> 清单正文 = `ManifestBytes()`（`:91-108`），**逐字就是上面那三段**；
> `GroupIconID = 1`（`:56`，**导出**：内嵌 WebView2 窗口那一侧
> `internal/nativewindow.Options.IconID` 必须与它同数，两边各写一个字面量会让窗口图标变白纸）。
> 两条布局约束写在包注释（`:22-28`）里，都是实测量出来的：目录项偏移是**相对**资源目录根、
> 只有 `IMAGE_RESOURCE_DATA_ENTRY.OffsetToData` 是**绝对 RVA**（走
> `IMAGE_REL_AMD64_ADDR32NB` 重定位）；资源数据按 8 字节对齐。
> `.syso` 是**二进制文件、进仓库**，drift 守卫保证它不脱节。
> **产品侧**：`internal/nativewindow`（WebView2 原生窗口）与
> [client-shell.md](../release/client-shell.md) 是这一面的使用方；
> 打包脚本里的那一步（`go run ./scripts/mkwinres`）见
> [client-packaging.md](../release/client-packaging.md) §「icon 资源段要重生成」。
>
> ⚠ **本轮只核了代码与既有文档，没有重编产物、也没有在真机上再看一次图标/DPI**
> （那要重跑交叉编译 + 装机）。

## 19. 已知限制

> **（v0.56.85 复核）** 这一节逐条对着 Go 代码核过（依据写在每条后面）；
> **其中最后一条已不是现状**，见该条下的注。

- **用户级自启需要有人登录**：启动文件夹 / XDG autostart 都是"登录后启动"——
  "开机即跑、无人登录"只有系统级服务（`sc create`，要管理员）或 Windows 服务账号能做到。
  这是机制本身的限制，不是实现取舍；需要那种形态时请用管理员终端跑我们给的命令；
  *（Go 侧：`winservice.ChooseMechanism` `:228-248` 的默认一律免提权，正是这条限制的表达。）*
- **`sc create` 的启动命令要自己写对**：`binPath=` 指向的是**可执行文件 + 参数**，
  跑 `.ps1`/`.cmd` 要走 `cmd /c` 或 `powershell -ExecutionPolicy Bypass -Command` 的完整形式
  （`deployfix service plan` 会把整条命令拼好给你核对）；
  *（Go 侧：`winservice.ScOptionNote` `:37-40` 把"等号后必须有空格"写成常量；
  命令拼装在 `install.go:69-76`。`service plan` 的对位是 `winservice.PlanInstall` + `Display()` `plan.go:66`。）*
- **`wmic` 已废弃**：命令白名单里仍列着它，但实现一律走 PowerShell CIM（`Get-CimInstance`）；
  *（Go 侧**仍然是这个形状**，两处都现场核过：`internal/sandbox/analyzer.go:136` 的白名单里还有
  `"wmic"`，`internal/winhost/winhost.go:38` 的 `WinTools` 里也有它；而所有实现走 CIM
  （`ProcessCommand` `:485`、`MemoryMB` `:604`、`OSCaption` `:630`）。）*
- **PowerShell 起进程约 0.3-1s**：`process_command` 只在需要 pid 复用防护时调用（不是热路径），
  但如果未来要批量查进程，应换一次 CIM 查询拿全部；
  *（Go 侧：`winhost.ProcessCommand` 的超时给的是 20s（`:485-487`）、`ProcessCreated` 同样 20s（`:515-517`）；
  调用点集中在 pid 复用防护那几处 —— `gc.CmdlineFirst`（`gc.go:240`）、
  `engine/platform_windows.go::cmdlineOf`（`:36-38`）、`internal/procs/system.go:22`；
  另有一处"看某 pid 在跑什么"的只读用途在 `internal/deployed/actions.go:496`。
  这条**耗时数字未在本轮实测复核**，作为经验值保留。）*
- **PowerShell 的"非终止错误"仍不会让退出码非 0**（§12 ⑤）：我们能**检测并警告**，
  但没法在不改变用户脚本语义的前提下把它变成失败 —— 脚本里想严格就让错误终止
  （`$ErrorActionPreference='Stop'`）或显式 `exit 1`；
  *（Go 侧：`shellenv.LooksLikePSError` `:115` + `internal/tools/exec.go:229-234` 的 `suspect_success`。）*
- **Windows 上没有"服务/单元"概念的项目**（dockerfile/compose 之外的形态）仍需容器后端；
  *（Go 侧：`winservice.ChooseMechanism` 只覆盖"自启"这件事；部署形态的容器依赖由
  `selfcheck.NeedsLinuxContainers` `facts.go:125` 判，§10 ① 那条。）*
- ~~**本轮的 Windows 验收是通过 WSL interop 做的**：真机（无 WSL 的 Windows）上跑一次
  `deployfix selfcheck` / `deployfix up` 仍待做 —— 这是 P3 的达成标志。~~
  **（v0.56.85 订正：这条是 P3 当时的登记，不再是现状。）** 此后已在**真 Windows**
  （无 WSL 介入）上跑过装机与客户端验收（例：v0.56.75 那次装机，见
  `_scratch/round_p3/install_v05675_stderr.log` 与工作区 `handoff/CURRENT.md`）。
  **本轮没有重跑真机验收**，所以这里只删掉"仍待做"这个断言，不新增任何实测结论 ——
  现状请以 `handoff/CURRENT.md` 为准。
