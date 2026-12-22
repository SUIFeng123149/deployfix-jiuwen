# SSH 远程连接的加固与修复（审计 → 施工）

> 状态：**内容核对到 v0.56.182**（首次落地 v0.56.177；v0.56.180 修 D3/D10/D12/D16 前两条，v0.56.181 修 D9/D15/D16 第三条，**v0.56.182 修 D6/D7 —— 16 条全部修完**）｜文档地图：[README.md](../README.md)
> **一句话：一次逐行审计发现的 SSH 远程层缺陷清单 —— 哪些修了、怎么修的、判据在哪、哪些还没修。**
>
> **维护（改动时看这段）**：
> - 本层契约的**硬约束**：密码**永不进 argv**（只走 askpass + 0600 临时文件）、
>   `sshBaseOpts` 的顺序是金标冻着的（`src/testdata/golden/remote/`）、
>   金标 argv **不许手改**（要改先读 dev/golden-snapshots.md 的漂移登记流程）；
> - 每个缺陷都有编号（D1…D16），**编号就是审计编号**，改代码时在注释里引用它；
> - 只有 `src/internal/proc` 能起子进程（exec_guard 扫全树）—— 本层所有 ssh 调用都经它；
> - 用法与命令面见 [connections.md](connections.md) / [remote-deploy.md](remote-deploy.md)；
>   真机验收见 [remote-accept.md](remote-accept.md)。

---

## 0. 这一层在做什么（30 秒）

```text
probe      → 一条 ssh 往返拿远端事实（OS/架构/python/是否已装引擎）
bootstrap  → 推引擎包（Go 形态：推两个文件不解压）
channel    → ssh host '<root>/DeployFix agent --stdio'，在管道上跑冻结的 v1 协议
```

三段分别在 `src/internal/remote/probe.go`、`bootstrap.go`、`channel.go`；
每条 ssh 命令由 `remote.go` 的 `Target.SSHArgv()` 拼出来。**审计就是围绕这四个文件做的。**

## 1. 缺陷清单总表

| # | 缺陷 | 级别 | 状态 | 落点 |
|---|---|---|---|---|
| D1 | `ParseTarget` 接受 `-` 开头的 host ⇒ **ssh 选项注入**（本地命令执行原语） | P1 安全 | ✅ 已修 | `remote.go` |
| D2 | Windows 上**密码登录 100% 不可用**（askpass 生产装配缺失） | P1 功能 | ✅ 已修 | `secrets/keychain.go` + `cmd/deployfix-client/main.go` |
| D3 | `--idle-timeout` 打不断阻塞读（可永久挂起） | P1 可用性 | ✅ 已修（§2.1） | `connections/deploy.go` + `remote/channel.go` |
| D4 | 私钥权限收紧的**假成功**（拿不到证据也报 ok） | P1 诚实性 | ✅ 已修 | `secrets/secrets.go` |
| D5 | `ExplainSSHFailure` 缺**主机密钥变更**分支（退化成 Python 列表 repr） | P2 | ✅ 已修 | `remote/probe.go` |
| D6 | `channel_eof` 是死分支（在已 EOF 的通道上查 session.list） | P2 | ✅ 已修（§5.1） | `connections/deploy.go` + `remote/channel.go` |
| D7 | `Replayable` 由「note 是否为空」推断 | P2 | ✅ 已修（§5.2） | `connections/channel.go` |
| D8 | `--timeout` 被静默丢弃（形参从未使用） | P2 | ✅ 已修 | `connections/health.go` / `channel.go` |
| D9 | `ConnectTimeout=10` 硬编码，无 CLI 覆盖 | P3 | ✅ 已修（`Env.ConnectTimeout`，§2.5） | `remote.go` / `remote/env.go` |
| D10 | `remotes.json` 权限：目录 0777、写后 chmod（Windows 上 0600 是假承诺） | P2 | ✅ 已修（§2.2） | `connections/connections.go` + `secrets/secrets.go` |
| D11 | IPv6 解析错（[::1]:22 → host "["）、端口越界静默降级 | P2 | ✅ 已修 | `remote.go` |
| D12 | `NumberOfPasswordPrompts=1` 打不过多轮认证（2FA） | P3 | ✅ 已修（显式不支持，§2.3） | `remote/probe.go` |
| D13 | 本地包版本读不出 ⇒ 判 reuse（换包不升级却报"与本地包一致"） | P2 | ✅ 已修（收窄口径） | `remote/bootstrap.go` |
| D14 | `remote doctor` **永远退 0**、目标侧只看快照 | P2 | ✅ 已修 | `cli/run_remote_doctor.go` |
| D15 | 多目标 fan-out 无全局超时；`CheckAll` 串行且逐台重写注册表 | P3 | ✅ 已修（§2.6） | `cli/remote_multi.go` / `connections/health.go` |
| D16 | 杂项：askpass 写失败泄漏临时目录、`--json` 泄漏私钥路径、整包读进内存 | P3 | ✅ 三条全部已修（§2.4） | `secrets/askpass.go` / `connections/connections.go` / `remote/env.go` / `proc` |

> **v0.56.182 起 D1–D16 全部修完**（D6 / D7 在 §5）。
> **为什么敢把"未修"一条条列出来**：写在册上比假装修完有用 —— 这一轮就是把 v0.56.177 里
> 剩下的一半一条条做掉，而不是换个说法把它们挪到别处。
> 修它们各自要动契约（金标 argv / 协议字段）或重做装配，不在本轮范围（§5 有各自的前置条件）。
## 2. 已修：逐条设计与施工

### D1 ssh 选项注入（P1 安全）

**现象**：`deployfix remote add -- '-oProxyCommand=calc.exe' --name x` 之后任何一条 ssh 都会把
`-oProxyCommand=calc.exe` 当成**选项**执行 —— 本地任意命令执行。

**根因**：`ParseTarget` 只判 host 非空，`SSHArgv` 把 `Dest()` 直接追加进 argv。

**修法**（`remote.go`）：新增 `checkTargetWord(kind, value, spec)`，host 与 user 都过一遍：

```go
// 拒 '-' 开头：会被 ssh 当成选项
if strings.HasPrefix(word, "-") { … }
// 拒空白与控制字符（0x20 以下、0x7f）
if r <= 0x20 || r == 0x7f { … }
```

拒绝面**刻意收窄**（只拦「能变成选项」与「能拆参数」的字符）：`_` / `%` / IDN 中文域名照旧可用。

**为什么不在 `SSHArgv` 里加 `--`**：那会改**冻结的 argv 金标**（`src/testdata/golden/remote/expected.json`
逐字比对整条 ssh argv）。在入口把非法值挡掉，argv 一个字节不变。

**判据**：`TestParseTargetRejectsOptionInjection`（`remote/compare_test.go`）——
5 种注入形态全部报「目标格式不对」，且 `my-prod.example.com`（连字符不在开头）**不许**被误伤。

### D2 Windows 密码登录不可用（P1 功能）

**现象**：Windows 上（含打包版）填了密码的目标永远认证失败；错误文案还在指引用户「用打包版客户端」，
而用户跑的就是打包版。

**根因**（三层叠在一起）：

1. `secrets.SystemKeychain()` 只填了 `Windows` 一个字段，`Which` 是 nil ⇒ 凭据后端探测永远「不可用」；
2. `Frozen` / `Program`（「产物自身即 askpass 助手」）在**整棵生产树里从没被赋值**，
   只有测试里手工设过 —— 而 Windows 的 ssh 只接受真 `.exe` 当 `SSH_ASKPASS`（脚本助手不执行）；
3. `AskpassMain`（被 ssh 拉起时走的那个入口）在 `src/cmd/**` 里**零调用者**。

**修法**（三处，缺一不可）：

```go
// ① secrets/keychain.go：新增 RuntimeKeychain（SystemKeychain 保持冻结形状）
func RuntimeKeychain() KeychainEnv {
    env := KeychainEnv{Windows: isNativeWindows(), Which: shellenv.LookPath, Getenv: os.Getenv}
    if env.Windows {
        if program, err := os.Executable(); err == nil && program != "" {
            env.Frozen, env.Program = true, program
        }
    }
    return env
}

// ② remote/env.go：askpass 走 RuntimeKeychain
prepared, err := secrets.RuntimeKeychain().Askpass(secret, "", "")

// ③ cmd/deployfix-client/main.go：入口第一件事判 askpass 模式
if keychain := secrets.RuntimeKeychain(); keychain.AskpassMode() {
    os.Exit(keychain.AskpassMain(os.Args[1:]))
}
```

**为什么 `SystemKeychain()` 不动**：它被金标与既有测试按「只判平台」的形状冻着；
改它等于同时改十几处断言。新增 `RuntimeKeychain()` 是**加法**，老的零风险。
生产装配（`connections/support.go`）换到新的那一份。

**③ 为什么必须排在所有输出之前**：askpass 模式下 stdout 就是**密码通道**（ssh 原样读走），
混进一句人话 = 交出一个错误密码。

**判据**：askpass 三条纪律（只答密码题、秘密只落 0600、用完即删）在
`src/acceptance/wincreds` 与 `acceptance/remote` ③.x 已钉着；
本条实证是**真机 Windows 密码目标**能连上（§4 验收清单）。

### D4 私钥权限收紧的假成功（P1 诚实性）

**现象**：`icacls` 不可用时，`EnsurePrivateKey` 回 `ok:true, changed:true` ——
报告「已收紧」，但**从没验证过**。

**根因**：收紧后复查那一行把 `known` 丢掉了：

```go
still, _ := PrivateKeyIsLoose(target, env)   // ← known 被丢弃
```

**修法**（`secrets/secrets.go`）：保住 `known`，`!known` 时回 `ok:false` +
「无法核验」+ 手工 `icacls` 配方。依据是同一文件里已写明的纪律：**「不知道 ≠ 合规」**。

配套修 `connections/health.go`：只有**真的收紧过**才追加「（已修，请再测一次）」——
原来只要 `keyNote` 非空就追加，包括「收不紧」与「核验不了」两种结局。

**判据**：`TestEnsurePrivateKeyWithoutEvidenceIsNotSuccess`（`secrets/ensure_unknown_test.go`）——
注入 `Env.Run` 恒错造出 `known=false`，断言 `ok==false` 且文案含「无法核验」。

### D5 缺主机密钥变更分支（P2）

**现象**：目标重装过、主机密钥变了，用户看到的是：

```text
SSH 失败（退出码 255）：['@@@@@@@@@@@@@@@@@@@']
```

**根因**：`remote.ExplainSSHFailure` 没有这一档，落进兜底的 Python 列表 repr。
（`connections` 那一层**有**这一档，所以不是「误报成认证失败」，而是「没有可用指引」。）

**修法**（`remote/probe.go`）：在 `permission denied` **之前**插入分支
（密钥变更的输出里也含认证失败的味道，顺序不能反）：

```go
if strings.Contains(text, "remote host identification has changed") ||
   strings.Contains(text, "host key verification failed") {
    return "主机密钥变了：确认这台机器可信后执行 ssh-keygen -R " + target.Host + " 再试"
}
```

**判据**：`TestExplainSSHFailureHostKeyChanged` —— 断言结果含 `ssh-keygen -R example.com`，
且**不含** `['` / `["`（即不再落进 repr 兜底）。
### D8 `--timeout` 被静默丢弃（P2）

**现象**：`deployfix remote probe x --timeout 5` 实际还是等 30 秒。

**根因**：`CheckHealth(entry, timeoutSeconds)` 与 `RemoteCapabilities(entry, timeoutSeconds)`
两个形参**在函数体里从未被读过**；探测用的是零值 `remote.Env{}` ⇒ 恒 30 秒。

**修法**：两个入口都在 `>0` 时把它折成 `RemoteEnv.ProbeTimeout` 再探。
**注入 `Deps.Probe` 假件时保持原样** —— 那是金标与单测走的路，折进去会改金标调用序列。

**判据**：`TestCheckHealthFoldsTimeoutIntoProbeTimeout`（`connections/health_timeout_test.go`）——
假 `RemoteEnv.Run` 记录收到的超时，断言是 5s 而不是 30s；另断言注入 `Probe` 时不被改写。

### D11 IPv6 与端口范围（P2）

**现象**：`[::1]:22` 被切成 host=`[`；`example.com:70000` 直接塞给 `-p`。

**修法**（`remote.go`）：

- `splitHostPort` 支持 `[v6]` 与 `[v6]:port`（缺 `]` 报「IPv6 地址请写成 [地址]:端口」）；
- `Dest()` 在 host 含 `:` 且不带方括号时补 `[ ]`；
- 端口 `>65535` 报「端口超出范围：…（应为 1-65535）」。

**两条必须保住的既有行为**（金标冻着，改了就是红）：

- 裸 `::1` 仍然被拒（报通用「目标格式不对」而不是 IPv6 提示）——
  这是参考实现的形状，`ipv6_bare_is_rejected` 钉着；
- `example.com:0` 与 `example.com:abc` 仍按「没给端口」处理（`port_zero_text` / `port_not_numeric`）。

**判据**：`TestParseTargetIPv6AndPortRange` —— 5 条断言覆盖上面每一条。

### D13 版本读不出却判复用（P2，**口径收窄**）

**现象**：换了引擎包、`bundle.json` 里版本读不出时，`remote deploy` 报
「远端已安装 v0.9.9（与本地包一致）」并**跳过推送** —— 永远升不了级。
### D3 空闲超时打不断阻塞读（P1 可用性，v0.56.180）

**现象**：远端**连上了却不说话**时，`remote deploy --idle-timeout 30` 可以永久挂起 —— 用户看到的是
「部署完了，命令却停在那儿」（与 D103 那条「等一个永远不会来的 EOF」是同一族的另一面）。

**根因**：`pump` 只在 `ReadEvent()` **返回之后**比较时间，而读下面是一条阻塞的 `read(2)`
（`bufio.Reader` 没有任何读超时，`Channel.Timeout` 这个字段设了但没人读）。

**修法**（两处，都是加法）：

```go
// connections/deploy.go：墙钟兜底（真通道才参与）
watch := startIdleWatch(channel, options.ReadTimeoutS)   // time.AfterFunc 到期 → InterruptReader
defer watch.stop()
event, ok, err := channel.ReadEvent()
if err != nil || !ok {
    if watch.tripped() { return "timeout" }              // 是我们打断的，不是对端关的
    return outcomeEOF
}

// remote/channel.go：只做两件**不阻塞**的事（关写端 + 硬杀）
func (c *Channel) InterruptReader() error { … }
```

**为什么不给 `Stream` 接口加读截止时间**（那是 §5.1 里登记过的前置条件）：那要动所有 `Stream` 假件与
`acceptance/remote`；而 `Kill` 本来就在接口里、注释就写着「关不掉时的兜底」—— 用它不用改任何契约。
**判据**：`TestPumpIdleTimeoutInterruptsBlockingRead`（造一个「永远阻塞」的通道，断言 5 秒内返回
`timeout` 且真的调了 `InterruptReader`）+ 反向的 `TestPumpWithoutIdleTimeoutKeepsWaiting`
（`--idle-timeout 0` 必须一直等）。金标 `remotedeploy` 域零变化（假通道同步返回，超时仍走循环里那条比较）。

### D10 注册表权限（P2，v0.56.180）

**现象三条**：目录 `0777`（同机别的用户能列出有哪些目标机）、文件先 `0644` 再 `Chmod(0600)`
（中间有可读窗口）、**Windows 上 `Chmod` 只切只读位，"0600" 从来没成立过**。

**修法**：目录 `0700`；文件直接以 `0600` 创建（不经过 0644）；再用 `secrets.HardenFile` 走
**平台原生**那一套（POSIX chmod / Windows icacls，复用 D4 已经修好的 `windowsACLLoose`）并**读回核验**。

**核验不过时**：**不回滚写入**（用户的登记不能因为权限收不收得紧而丢），但**说出来** ——
`RegistryWarn` 注入面（生产写 stderr），文案带可执行的手工命令。放进返回值会让 `remote add`
报错、用户重试时又撞「目标名已存在」，比不说更糟。

**判据**：`TestSaveRegistryDirectoryIsNotWorldReadable`（目录 `&0o077 == 0`）+
`TestSaveRegistryReportsUnverifiedPermissions`（`HardenEnv` 换成"永远给不出证据"，断言条目**照样落盘**、
返回 error 为 nil、`RegistryWarn` 收到含 `icacls` 的那句话）。

### D12 2FA 打不过（P3，v0.56.180）

**结论**：**显式不支持**，并且失败时直接说清楚 —— 不去动 `NumberOfPasswordPrompts=1`
（调大只会让 askpass 对着验证码题再答一次 `no`，更慢更迷惑）。

**修法**（`remote/probe.go::ExplainSSHFailure`）：新增一条分支，**排在 `permission denied` 之前**
（2FA 的失败文本里同样含 `Permission denied`）：

```go
if strings.Contains(text, "keyboard-interactive") && (…permission denied… ) {
    return "目标要二次验证（2FA / 验证码）：本程序只答得了密码那一问，过不了第二问 —— " +
        "请给这台机器配密钥（--identity）或 ssh-agent 再连"
}
```

金标 `remote` 域的 `permission_denied` 用例原文**不含** `keyboard-interactive` ⇒ 既有断言零变化。

### D16 杂项（P3，v0.56.180 修前两条、v0.56.181 补第三条）

**① askpass 写失败泄漏临时目录**：`os.WriteFile(secretFile, …)` 失败那条路**直接返回**，
目录（以及可能已写进去的东西）留在盘上。现在这一档也走 `cleanupOnFail`；并且**只删自己建的目录**
（`ownDirectory`）—— 调用方给的目录是它的工作目录，删掉会连别人的文件一起带走。
顺带把 `MkdirAll(directory, 0o777)` 改成 `0o700`。

**② `--json` 泄漏私钥路径**：`Entry.SecretStatus` 回的 `identity` 原是**整条绝对路径**
（`C:\Users\<名>\.ssh\id_ed25519`），与 `ListRemotes` 的「不暴露用户主目录布局」（v0.21.0）自相矛盾。
现在只回末段 `…/id_ed25519` —— 键还在（键序是契约），值收窄；空串仍是空串（"没登记"要说得出）。

**判据**：`TestSecretStatusHidesPrivateKeyDirectory`（断言 `…/id_ed25519`、且不含主目录分量）。

**③ 整包读进内存（v0.56.181 补）**：`pushFile` 以前 `os.ReadFile` 把 15–25MB 的分发包读成字符串
再喂 stdin（多一份副本，峰值与包大小同阶）。修法是给 `internal/proc` 加 `Options.InputReader`
（`io.Reader`，非 nil 时优先），推送时把**文件句柄**直接接给子进程 —— 内核在两边之间搬字节。
`RunInput`（字符串那档）**原样保留**：它是金标与既有假件的形状契约，签名一改那一整套语义就变了；
推送改走新增的 `Env.RunInputStream`。

**判据**：`TestInputReaderStreamsBinaryDespiteTheStringOption`（64KB 含 0x00 与非法 UTF-8 字节
真送进子进程）+ `TestInputReaderWinsOverInput`（两档同时给时 Reader 赢）+
`TestPushFileStreamsThroughTheReaderSeam`（注入 `RunInputStream` 并把 `RunInput` 设成"一调就失败"，
断言推送确实走流式那条缝）。

### D9 建连超时可调（P3，v0.56.181）

**现象**：`ConnectTimeout=10` 写死在 `sshBaseOpts` 里 —— 跨洋 / 高延迟链路上 10 秒不够，用户没有任何拨盘。

**为什么没做成 `--connect-timeout` 选项**：那要动 `cli/tree.go` + 冻结的 `command_tree.json`
（命令树是契约，加一个选项就是一次契约变更）。真正该被调的是**调用方手里的 `Env`**：

```go
// remote/env.go
ConnectTimeout int   // 0 = 用契约里的 10
// remote/remote.go
func (t Target) SSHArgvWithConnectTimeout(command string, seconds int) []string
```

**默认档逐字节不变**：`seconds <= 0` 或正好等于 10 时走原来那条路（金标 `remote` 域零变化）；
显式给值才**原地替换**那一对 `-o`（argv 里永远只有一个 `ConnectTimeout`，读日志的人不会
对着两个同名选项猜哪个生效）。

**判据**：`TestSSHArgvKeepsContractWhenConnectTimeoutIsZero`（默认档与 `SSHArgv` 逐字节相同）+
`TestSSHArgvConnectTimeoutReplacesInPlace`（只出现一次、45 替换掉 10、其它选项顺序不乱）。

### D15 多目标有上界 / 体检只写一次盘（P3，v0.56.181）

**① fan-out 没有整条命令的上界**：`wg.Wait()` 前一台卡死，整条 `remote deploy a,b,c` 永不返回 ——
另外几台**已经跑完的结果也拿不回来**（用户只能 Ctrl-C）。

修法：`wg.Wait()` 放进 goroutine，外面最多等 `remoteDeployFanoutBudget`（2 小时）。
到点把还没回来的目标记成 `UNKNOWN` + 一句"用 `remote probe <名字>` 看它现在什么状态"，
**已经跑完的结果照常返回**。为什么不硬杀：那些 goroutine 里是真 ssh / 真容器，
从外面杀会把半成品留在目标机上，比"慢"更糟。

**② `CheckAll` 逐台重写注册表**：N 台就 N 次「读 → 排序 → 序列化 → 落盘」。
体检本身仍是串行探测（金标按调用序对账），但**写盘攒成一次**：内容与"逐台写"逐字节相同
（同一份 `entries`、同一个 `stamp()`、同样键序），只是次数从 N 变成 1。

**判据**：`TestFanoutReturnsWhenOneTargetHangs`（卡一台，整条仍返回、跑完那台结果不丢、
卡住那台记 `UNKNOWN`）+ `TestFanoutBudgetIsGenerousEnough`（兜底不许短于 30 分钟 ——
挡的是"把兜底写成 30 秒"那类改动，正常部署会被误判成超时）；
检体侧由既有 `check_all` 金标继续钉着写回的字节形状。

## 4. 验收（真机）

```bash
# 本机自检（不需要目标机）
deployfix remote doctor
echo $?          # 以前恒 0；现在有缺项 ⇒ 1

# 密码目标（Windows 上重点验这条：D2 修的就是它）
deployfix remote add deploy@10.0.0.9 --name prod --password
deployfix remote secret set prod          # 写进 OS 凭据库
deployfix remote probe prod

# 主机密钥变更（D5）
ssh-keygen -R 10.0.0.9
ssh deploy@10.0.0.9 'true' 2>&1 | head -3
deployfix remote probe prod                # 应出现「主机密钥变了…ssh-keygen -R」
```

判据：① `doctor` 退出码与结论一致；② Windows 上密码目标能连上；③ 密钥变更给的是人话不是 repr；
④ `--timeout 5` 对一台黑洞地址真的 5 秒左右返回。

## 5. 收尾：D6 / D7（v0.56.182 —— 16 条全部修完）

> **至此 D1–D16 全部落地。** D3 / D9 / D10 / D12 / D15 / D16 在 §2.1–§2.6，本节记最后两条。

### 5.1 D6 `channel_eof` 死分支

**现象**：`pump` 返回 EOF 之后，编排线还会在**已经死掉的通道**上发一次 `session.list` ——
那一发必然失败（写端没了），等于每次正常断线都白烧一次往返 + 一次重连。

**为什么拖到最后**：直接删掉会改 `EndReason` 的分布（金标 `remotedeploy` 域 18 条 `channel_eof` 断言
都是"EOF 之后问到了终态"这一档）。

**修法**（**加法，不动任何既有分支**）：

```go
// remote/channel.go：读到 EOF 就记一笔（纯观察）
func (c *Channel) AtEOF() bool { return c.eof }

// connections/deploy.go：死通道上不再问
state, summary := "", ""
if atEOF, ok := channel.(interface{ AtEOF() bool }); !ok || !atEOF.AtEOF() {
    state, summary = sessionState(channel, result.SessionID)
}
```

用**鸭子类型**而不是往 `DeployChannel` 接口里加方法：金标假件与 `acceptance/51` 的假通道
不实现 `AtEOF` ⇒ 走 `!ok` 那一支，行为与今天**逐字节相同**。

**判据**：`TestDeploySkipsSessionListOnDeadChannel`（通道报 EOF ⇒ `askedList == 0`）+
`TestDeployStillAsksSessionListOnLiveChannel`（不实现 `AtEOF` 的假件 ⇒ 照老路问一次 ——
挡的是"把整段删掉"那种改法）。

### 5.2 D7 `Replayable` 由 note 推断

**现象**：`Replayable = (note == "")` —— 任何提示性 note（哪怕它说的是"补发了 3 条"）
都会把可重放判成不可重放，调用方于是白白退回 transcript 回放。

**修法**（按**证据强弱**分三档，不猜）：

```go
func replayable(result map[string]any) bool {
    if _, ok := result["buffered"]; ok {   // 远端明确报了"本进程缓冲了几条"
        return true
    }
    return asString(result["note"]) == ""  // 老对端：保持老口径
}
```

`buffered` 是 `session.replay` 响应里**本来就有**的字段（`agentstdio.methodSessionReplay`），
以前没人读。关键：引擎"没有缓冲"时**只回 note、不回 buffered**（两条 return 都是如此）
⇒ 真不可重放的那一档照样判 `false`，金标 `reconnect_replay_not_available` 零变化。

**判据**：`TestReplayablePrefersBufferedEvidence` 五档（有 buffered + 提示性 note / 有 buffered 空 note /
只有 note 说没缓冲 / 只有提示性 note / 两者都没有）。

> **没有改协议版本**：`buffered` 是老字段，D6 用的是鸭子类型 —— 两侧互读的契约一个字节没动。

## 6. 测试面：现在挡住了什么、还漏什么

**在闸门里**（`verify_remote.sh` 会跑）：`internal/remote` / `internal/connections` /
`internal/secrets` / `internal/cli` 的单测 + 金标 `remote` 域 + `acceptance/61`（hermetic 档）。

**不在闸门里**：`src/acceptance/remote` 是 **host 档**（要真 ssh / 真网络），
所以下面这些**没有自动化**，只能按 §4 手验：
`-J` 端到端、真密码认证、主机密钥变更文案、真 bootstrap 推送、通道握手与事件流、
重连+重放、多目标 fan-out、Windows ACL。

**v0.56.180 之后新增的三条判据都在闸门里**（`internal/connections` 单测）：空闲超时打断阻塞读、
注册表目录 `0700` + 核验不过要说话、私钥路径只回末段。它们**不需要真 ssh** ——
三条都是"造出那一档再断言"，所以能在任何干净机器上跑（D74 的 hermetic 口径）。

**下一个该补的**：一台临时 sshd（容器即可）上的「密码认证 + 密钥变更 + 断线重连」三合一 fixture ——
它能把 D2/D5/D6 三条同时钉住。

## 7. 变更记录

| 版本 | 做了什么 |
|---|---|
| v0.56.177 | 审计 D1–D16；修 D1/D2/D4/D5/D8/D11/D13/D14；8 条未修在册（§5）；新增本文 |
| v0.56.180 | 修 D3（空闲超时用墙钟兜底打断阻塞读）+ D10（注册表 0700/0600 + 平台原生收紧与核验）+ D12（2FA 显式不支持，失败文案直说）+ D16 前两条（askpass 失败不泄漏临时目录；`--json` 不再回私钥绝对路径） |
| v0.56.181 | 修 D9（`Env.ConnectTimeout` 拨盘，默认 argv 逐字节不变）+ D15（fan-out 加整条命令上界、`CheckAll` 写盘从 N 次降到 1 次）+ D16 第三条（`proc.Options.InputReader` 流式 stdin，推送不再整包进内存） |
| v0.56.182 | 修 D6（`Channel.AtEOF()` 纯观察 + 编排线用鸭子类型跳过死通道上的 `session.list`）+ D7（`Replayable` 改看 `buffered` 证据，三档不猜）。**D1–D16 全部修完**；协议版本与两侧互读契约一个字节没动 |
