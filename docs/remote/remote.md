# 远程目标（SSH 传输 + agent bootstrap）

> 状态：**内容核对到 v0.56.85**（首次落地 未标注）｜文档地图：[README.md](../README.md)
> **一句话：远程这条路为什么能成立 —— 传输层与引擎分发形态的原理（用法见 remote-deploy / connections）。**
>
> **维护（改动时看这段）**：
> - ⚠ **Go 形态的分发包连远端 Python 都不需要**（分叉点在 `src/internal/remote/bootstrap.go`）—— 这是"为什么能这么干"的根；
> - 协议面只有一套 v1（见 [protocol.md](../dev/protocol.md)）；连接管理与凭据见 [connections.md](connections.md)；
>   编排线见 [remote-deploy.md](remote-deploy.md)；真机验收见 [remote-accept.md](remote-accept.md)；
> - 正文里 `internal/...` 一律读作 **`src/internal/...`**；行号会漂 ⇒ 按符号名搜；
> - 旧内容已归档：[archive/remote-legacy.md](../archive/remote-legacy.md)。

> **可交互配图（架构图工作台）**：[图：远程部署链数据流（数据流图）](../.archify/dataflow-remote-deploy-chain-20261014-150000/remote-deploy-chain.html)
> —— 本机登记 → 探测协商 → 引擎投放 → 远端执行 → 回传验收 五段数据流画成 standalone HTML，含凭据分支、跳板机通道与审批回环。

## 1. 为什么走 SSH（ADR-2）

公司里最普遍的现实是"**有 SSH、没有多余端口**"。复用现有 SSH 通道：

- 过安全审查成本最低（不新增监听端口、不装常驻服务）；
- 天然支持跳板机/堡垒机（`-J`）；
- 用完即走（agent 是 `ssh host '… agent --stdio'` 拉起的前台进程，断开就没了）。

代价（诚实说明）：默认需要**免密登录**（`ssh-copy-id`）——因为我们是程序，不能替用户在提示符里输密码，
所以 ssh 一律用 `BatchMode=yes` **快速失败**，并把失败翻译成"下一步做什么"。

### 1.1 密码目标（v0.27.0）：askpass 助手，而不是"替你敲密码"

密码登录**支持**，但不是"把密码打进提示符"，而是走 OpenSSH 的 askpass 机制。
这一节与 [connections.md](connections.md) §3.2 **曾整块重复**，现在那份是唯一出处
（三种形态的助手、三条纪律、`SSH_ASKPASS_REQUIRE=force` 的来龙去脉都在那里）：

> 旧内容（askpass 助手一节的逐字副本）已归档：[archive/remote-legacy.md](../archive/remote-legacy.md)

## 2. 三段职责

```text
① probe      一条 ssh 往返拿回远端事实：OS/架构/Python 版本/是否已有安装
                ↓
② bootstrap  推引擎分发包（zip）→ **Go 单文件包：推两个文件、不解压**（Python 形态才解压）→ 远端自检
                ↓
③ channel    ssh host '<root>/DeployFix agent --stdio' → 在管道上跑冻死的 v1 协议
```

> ③ 那一行的路径按**包内那份二进制的名字**走：
> **Go 形态 = `<root>/DeployFix`**（`src/internal/remote/bootstrap.go:274` 的
> `engine = target.Root + "/DeployFix"`），Python 形态才叫 `<root>/engine`。

### 2.1 probe

```bash
# 现行 CLI（Go）：子命令与参数名与 Python 参考实现同名
deployfix remote probe prod-web                 # 探一台已登记的目标
deployfix remote probe prod-web --json          # 机器读
```

返回 JSON 七格：`{reachable, os, arch, python, python_version, installed, installed_version}`
（外加出错时的 `error`）—— 键名与键序现场核过（`src/internal/remote/probe.go` L39–45 的
`ToDict()`、L27–29 的 `python` 形态）。

`reachable` 的判定是"**是否解析到事实**"（拿到 `OS=`/`ARCH=`/`PYTHON=`/`INSTALLED=`），
而不是"命令退出了" —— 探测脚本每条命令都容错，socket 通了但宿主什么都没有也可能 rc=0
（`probe.go:136`：`result.Reachable = OSName != "" || Arch != "" || …`）。

失败信息直接可读、可执行（实测的几种翻译，落在 `src/internal/remote/probe.go` 的
`ExplainFailure` 一族 + `src/internal/connections/health.go`）：

| 远端现象 | 给出的话 |
|---|---|
| `WARNING: UNPROTECTED PRIVATE KEY FILE` / `bad permissions`（v0.56.46） | 私钥被 ssh 拒绝使用（文件权限"别人也能读"）：给出 `icacls` / `chmod 600` 的具体命令；妙手在每次「测试连接」前会自动收敛一次登记的私钥（**Go 对位 = `src/internal/secrets/secrets.go:323` 的 `EnsurePrivateKey`**），历史坏 ACL 自动修好 |
| `Permission denied (publickey)` | SSH 认证失败：请确认已配置免密登录（`ssh-copy-id …`），或用 `--identity` 指定私钥 |
| `Could not resolve hostname` | 主机名解析失败：检查拼写与 DNS/VPN |
| `Connection refused` | 连接被拒：确认目标机 sshd 在跑、端口是否正确 |
| `Connection timed out` / `timeout` | 连接超时：可能被防火墙拦或需要跳板机（`--proxy-jump`） |
| `No route to host` / `network is unreachable` | 不同网段，或加跳板机 |

### 2.2 bootstrap

```bash
# 现行 CLI（Go）：先登记，再推
deployfix remote add deploy@10.0.0.5 --name prod
deployfix remote deploy prod /srv/app --bootstrap --bundle dist/artifacts/deployfix-engine-<版本>.zip
```

> 引擎分发包与平台无关，交付物是 `dist/artifacts/deployfix-engine-<版本>.zip`
> （老路径 `dist/engine.zip` 仍然认 —— `src/internal/artifacts/artifacts.go:244` 的老位置回退，
> 见 [packaging.md](../release/packaging.md)）。

决策（`PlanBootstrap`，纯函数，`src/internal/remote/bootstrap.go:49`）：

| 远端状态 | 动作 |
|---|---|
| 不可达 | `blocked` + 原因（不尝试推送） |
| 已装且版本一致 | `reuse`（不重复推） |
| 已装但版本不同 | `push`（步骤里明确写"v1.0.0 ≠ v1.2.3 → 升级"） |
| **Go 单文件包**（`bundle.json.runtime == "go"`） | **`push`：两个文件、远端不用解压、连 Python 都不需要** |
| Python 形态包 + 远端没有 Python | `blocked`："远端没有可用的 Python（≥3.10）：请先装 Python，或改用容器形态的目标机" |

推送细节（**都不假设远端装了什么**）：

**Go 形态（现行，`bootstrap.go:69-87` + `pushGoBundleFiles`）**
- 推 `<root>/DeployFix`（按 `bundle.json.platforms` 里目标平台那一格选出来的条目）+ `<root>/bundle.json`；
- `chmod +x` 之后**远端自检** `<root>/DeployFix version`（输出里必须出现 `DeployFix`，`bootstrap.go:282`）；
- **不需要远端 Python、不解压**（`D56` ⑤）。包里没有目标平台的二进制时**响亮回错**并点名包里带了哪些平台。

**Python 形态（`D52` 保留备份，同文件 L88–97 那条老路）**
- 文件用 `ssh host 'cat > <path>'` 走 stdin 送过去（不依赖 `scp`/`rsync` 是否存在）；
- 解压用 **远端 Python 标准库**：`python3 -m zipfile -e bundle.zip <root>`（不假设有 `unzip`）；
- 解压后**远端自检**：`<root>/engine version` 必须打印 DeployFix 版本，否则报错（不留下"推了一半"的状态）。

两条路都只写远端 `--root`（默认 `~/.deployfix/agent`）这一个目录。

### 2.3 channel

Go 侧的对位在 `src/internal/remote/channel.go`（**不是** Python 的 `AgentChannel`）：

```go
// 生产入口：remote.OpenChannel(target, env) —— 真起 ssh 子进程
channel, err := remote.OpenChannel(target, env)
defer channel.Close()
caps := channel.CapabilitiesMap()                       // 远端能力表（与本地同构）
_, err = channel.Call("session.start", params)          // 参数是 *pyjson.Object
event, ok, err := channel.ReadEvent()                   // 逐帧读事件
channel.SetOnApproval(func(params map[string]any) bool { // 审批由本地策略裁决
    return false                                        // 缺省 = 拒绝
})
err = channel.RespondApproval(params, true)             // 裁决之后回传
```

关键点：**远端与本地跑同一套 v1 协议**（复用 `src/internal/protocol` 的帧读写），
所以客户端 UI 不需要为"远程"写第二套分支——只多一个"连接"维度，能力表同构（`forms`/`container`/…）。
默认审批策略是**拒绝**（远程执行更保守），客户端壳会把它覆盖成"弹给用户"。

## 3. 实测（本机 WSL）

没有可用的 SSH 服务端（本机无 sshd），所以 SSH 层用**注入的 runner** 验证（`ssh_argv` 逐字断言，
探测/bootstrap 的每条下发命令都有断言），而**协议通道与分发包**是拿真实进程/真实文件验的。
（这一节是 v0.14.4 前后的快照 —— 输出里的版本号与字节数都按当时写，未逐条复核（⚠）。）
下面这次"只换传输"的端到端，把 SSH 换成直启：

```text
=== 1) 构建引擎分发包 ===        0.14.4｜26 个包｜1244 文件｜20.1 MB｜自检通过
=== 2) 用 bootstrap 实际下发的远端命令解压 ===   python3 -m zipfile -e bundle.zip <root>
=== 3) 用 bootstrap 实际下发的远端自检命令 ===   妙手（DeployFix）v0.14.4
=== 4) AgentChannel（协议通道）===
  远端能力表：protocol=1｜os=linux｜is_wsl=True｜container=docker｜forms.compose=True
  ping → {'pong': True, …}
  远端 session.start → s1014f1b88c
  事件流：6 帧，seq=[1, 2, 3, 4, 5, 6]
  通道关闭，远端 agent 退出码: 0
```

另外 `tests/test_remote.py` 里有 **3 条测试直接对着真实的 stdio agent 子进程**跑协议
（握手/能力表/`session.list`/事件流 seq 递增/错误上抛/干净退出），SSH 只是那根线。
**⚠ Go 侧的对应判据换了**：那些 pytest 打的是**归档的 Python 参考实现**
（`tests/` 全树测的是 `python-reference/`，不是 `src/`）；Go 侧对得上的真机判据在
`src/acceptance/35` ⑤（真起自己的二进制、用真 stdin/stdout 管道跑 `agent --stdio`）
与金标域 `src/testdata/golden/{remote,remotedeploy,connections}`。

## 4. 边界与下一步

上面那一版（v0.14.5 时期）写的是"连接管理还没做、凭据还在沿用系统 ssh、UI 里还没有'连接'维度"，
**那些后续切片早已完成**：多目标清单 / 编辑 / 凭据引用与 OS 凭据库 / 体检 / 能力矩阵 /
断线续看（`session.replay` 补齐）/ 跨连接审批桥 / UI「远程目标」入口都在产品里，
逐项见 [connections.md](connections.md)（§2 用法、§3 凭据、§4 体检、§5 能力矩阵、§6 断线续看、§7 UI 入口）。

真正仍然成立的边界**有一条半**：

1. **目标机没有 Python 且用的是 Python 形态的引擎包 → `blocked`**（诚实中止，并提示改用
   容器形态的目标机）——**Go 形态的引擎包已经不受这条限制**（它连远端 Python 都不需要，
   `src/internal/remote/bootstrap.go:69-87`）。所以这条边界**只对 `D52` 那批保留备份的 Python 包成立**；
2. **本仓库没有真 sshd**：SSH 那一层始终靠注入 runner / 协议级假通道验，要真机验请走
   [remote-accept.md](remote-accept.md)。

> 旧内容（v0.14.5 的四条边界）已归档：[archive/remote-legacy.md](../archive/remote-legacy.md)
