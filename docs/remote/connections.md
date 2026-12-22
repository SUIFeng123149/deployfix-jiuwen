# 连接管理（v0.19.0）：多目标、体检、断线续看、能力矩阵

> 状态：**内容核对到 v0.56.85**（首次落地 v0.19.0）｜文档地图：[README.md](../README.md)
> **一句话：把项目部署到多台服务器 —— 目标登记、凭据、体检、断线续看、跨连接审批桥。**
>
> **维护（改动时看这段）**：
> - CLI 子命令集合与参数只认 `src/internal/cli/tree.go` 的 `remote` 节点（`add/list/probe/capabilities/doctor/remove/secret`）；
> - 注册表键集与凭据结构在 `src/internal/connections/connections.go`（`Entry` / `Credential` / `PasswordRefFor`）；
> - ⚠ 审批**永远走本地策略**：落点在 `src/internal/connections/deploy.go` 文件头的三条纪律 ——
>   本层**不新增闸门**（闸门挂在 `src/internal/remote` 的原语上）。
> - ⚠ **唯一一处"代开闸门"是部署那条通道**（v0.56.152 / v0.56.153，`DECISIONS` D104 / D105）：远端 agent 是
>   `agent --stdio` 起的、不经过产品入口，所以那几道（`DEPLOYFIX_AGENT_ALLOW_WRITE` /
>   `DEPLOYFIX_LLM_ALLOW_NETWORK` / `DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS` / `DEPLOYFIX_VERIFY_ALLOW_NETWORK` /
>   `DEPLOYFIX_TOOLS_ALLOW_NETWORK`，共五道、**每一道都是真机回环撞出来的**）由 `remote.ChannelOptions{OpenAgentGates: true}` 在命令行最前面带上，
>   **只有 `openDeployChannel` 传它**（`probe` / `capabilities` 走零值，闸门仍关）。这不是新造闸门，
>   是把用户敲 `remote deploy` 那一下的同意传到远端 —— 不写 `remotes.json`，不跨命令复用；
> - ⚠ T3 永不放行；`askpass_available` 是**布尔**（`src/internal/secrets/keychain.go` 那句注释就是 §8 那条坑的修法）；
> - 私钥 ACL 坑见 `src/internal/secrets/secrets.go::EnsurePrivateKey`；§5/§7.1 底下的实测输出是**历史证据**、不改写。

## 1. 这一层解决什么

v0.14.5 已经能把协议通道架到远端（`ssh host '<root>/engine agent --stdio'`），但"**有哪些目标、
谁还活着、掉线了怎么接着看**"一直缺：每次都要重新手打 `user@host`，也没地方承载"本机 + N 台服务器"
的并行视图。这一层补上三件事：

```text
remotes.json  目标清单（0600）+ 上次体检快照 —— 凭据只存引用，不存明文
    ↓
体检/重连     一次探测说清"能不能连、什么系统、装没装 agent"；掉线 → 重连 + session.replay 补发
    ↓
能力矩阵      本机 + 各远端"能不能干这件事"，按维度对齐（yes/no/unknown）
```

## 2. 用法

```bash
# 登记（凭据只存引用：私钥路径 / ssh-agent / keychain 引用）
deployfix remote add deploy@prod-web.example.com:2222 --name prod-web --tag 生产
deployfix remote add deploy@inner -i ~/.ssh/id_ed25519 -J bastion@jump.example.com --name inner
deployfix remote add deploy@win-box --name win-box --password     # 只记 keychain 引用

deployfix remote list          # 含上次体检快照（✓/×/未体检）
deployfix remote probe         # 全部体检（也可只探一个：deployfix remote probe prod-web）
deployfix remote capabilities  # **能力矩阵**：本机 + 各远端 × 维度
deployfix remote doctor        # **就绪自检**：真机验收前缺什么（ssh/凭据/分发包）
deployfix remote remove prod-web

# 密码目标：把**真值**存进 OS 凭据库（`add --password` 只是登记引用，这一步才是存密码）
deployfix remote secret set prod-web          # 交互输入（不回显）
echo "$PW" | deployfix remote secret set prod-web --stdin      # 脚本/CI
deployfix remote secret status prod-web       # 在不在库里、取不到的原因（不显示密码）
deployfix remote secret clear prod-web        # 从凭据库删除（注册表里的引用保留）
```

注册表：`$DEPLOYFIX_HOME/remotes.json`（默认 `~/.deployfix/remotes.json`，**0600**）。

```text
deployfix remote add … → {name, host, user, port, root, python, proxy_jump,
                          credential{identity,use_agent,password_ref,kind},
                          tags, enabled, created_at, last_seen_at, last_probe}
```

### 2.1 编辑已有连接（v0.56.43）

**为什么补**（用户报的）：「登记过后的连接没有后期的编辑功能，无法随时修改只能新建一个连接」——
后端原来只有 `add_remote`（同名**直接拒**：`目标名已存在`）与 `remove_remote`，于是「改」只能靠
「删了重建」，而重建会丢 keychain 引用与上次探测记录。

```bash
# 界面：远程目标卡片 →「编辑」→ 表单回填 →「保存修改 / 取消编辑」
# API（只改你传了的字段；缺省 = 不动，空串 = 显式清空）
curl -X PATCH http://127.0.0.1:8988/api/v1/connections/prod-web \
     -H "X-DeployFix-Token: $TOK" -H 'Content-Type: application/json' \
     -d '{"port":"2200","root":"/opt/apps","auth":"key","identity":"~/.ssh/id_ed25519"}'
```

| 改什么 | 语义 |
|---|---|
| `host` / `user` / `port` / `root` / `python` / `proxy_jump` / `tags` / `enabled` | 直接覆盖（只改传了的） |
| `name`（改名） | 注册表 key + **keychain 引用一起搬**（旧引用尽力删除）；重名 → 400 |
| `auth` | `key`（`key_pem` 导入 / `identity` 路径 / `keep_identity` 保留原私钥）、`password`（新密码或 `keep_password`）、`agent` |
| 地址变化（`host` / `user` / `port` / `proxy_jump` 任一改动） | **清空 `last_probe` 与 `last_seen_at`**，响应 `notes` 提示「请重新测试连接」（旧结论对新地址无效，留着就是骗人） |

响应带 `notes`（「已改名为 X」「凭据引用已迁移」「地址变了」…）与 `secrets_stored`
（密码是否真的写进凭据库）；明文密码**只进** OS 凭据库，配置文件里永远只有引用。

## 3. 凭据：注册表里只存引用，真值进 OS 凭据库

| `credential.kind` | 什么时候 | 落盘内容 |
|---|---|---|
| `agent` | 默认（不填 `-i`/`--password`） | 什么都不落 —— 交给 ssh-agent |
| `key` | 传了 `-i/--identity` | **私钥路径**（不是私钥内容） |
| `password-ref` | 传了 `--password` | `keychain:deployfix/<name>` —— 真值在 OS 凭据库 |

**明文密码永不落盘**：注册表、日志、诊断包、Web 接口里都只有引用。
`--password` 只登记引用；**真值用 `remote secret set` 显式存一次**（v0.27.0 接线，见下）。

### 3.1 真值接线（v0.27.0）：三个平台的真后端，零新依赖

| 平台 | 后端 | 怎么保证"不进进程表" |
|---|---|---|
| Windows | 凭据管理器（`advapi32` 的 `CredWriteW/CredReadW/CredDeleteW`，ctypes 直调） | 密码作为结构体字段传给 API，**不进 argv** |
| macOS | `security` | 走 `security -i`（命令从 **stdin** 读），而不是 `-w <password>`（后者会出现在 `ps` 里） |
| Linux | `secret-tool`（libsecret） | 密码从 **stdin** 喂进去 |

后端不可用时**明说做不到并给下一步**，绝不假装存了：

```console
$ deployfix remote secret set prod
✗ 本机没有可用的凭据库：没有 `secret-tool`（装 `libsecret-tools` + 一个 keyring 守护进程；
  服务器/无桌面环境通常没有 keyring）→ 改用密钥或 ssh-agent
```

**真机实测（Windows 11）**：`CredWriteW → CredReadW` 往返一致（含中文与特殊字符，UTF-16LE），
覆盖写生效，`CredDeleteW` 后读回 `None`，凭据管理器里出现
`LegacyGeneric:target=deployfix/<名字>`，测试凭据删除后列表恢复原样。

### 3.2 密码怎么交给 ssh：askpass 助手（`SSH_ASKPASS_REQUIRE=force`）

`BatchMode=yes`（"绝不交互提问"）会把密码认证一刀切掉，所以**密码目标**换成
`-o NumberOfPasswordPrompts=1 -o PreferredAuthentications=publickey,keyboard-interactive,password`
+ 一个 askpass 助手：

| 形态 | 助手 |
|---|---|
| POSIX（源码运行） | 生成 0600 的 `sh` 助手（0700），秘密放 0600 文件，**env 里只有路径** |
| 打包版客户端 | **产物自己**当助手（Windows 上 `SSH_ASKPASS` 必须是真 `.exe`：`.cmd` 不会被 `CreateProcess` 执行） |
| Windows 源码运行 | **做不到** → 明确让你改用密钥/agent 或用打包版 |

三条纪律（都有测试）：

1. **秘密的存活期 = 一次 ssh 调用**（`with` 退出即删；不是整个会话）；
2. **不进 argv、不进日志、不进 `repr`**（`RemoteTarget.askpass_secret` 是 `repr=False`）；
3. **助手要认题**：ssh 会把**所有**提示都交给同一个助手，包括"主机密钥变了，继续连接吗？"
   —— 只有问密码/口令才给密码，其它一律答 `no`（把密码当 "yes" 送出去是危险的失败模式）。

## 4. 体检：把 ssh 的报错翻成"下一步怎么办"

| 现象 | 给出的建议 |
|---|---|
| `Host key verification failed` | 确认机器可信后 `ssh-keygen -R <host>` |
| **`WARNING: UNPROTECTED PRIVATE KEY FILE` / `bad permissions`**（v0.56.46） | **ssh 拒用这把私钥**（不是对方的问题）：Windows 上 `icacls "<私钥>" /inheritance:r /grant:r "%USERNAME%:F" /grant:r "SYSTEM:F" /grant:r "Administrators:F"`，Linux/macOS 上 `chmod 600`。妙手会在**每次「测试连接」前**自动收敛一次登记的私钥（**Go 对位 = `src/internal/secrets` 的 `EnsurePrivateKey`**，`secrets.go:323`；调用点在 `src/internal/connections/connections.go`），历史坏 ACL 会被自动修好 |
| `Permission denied (publickey)` | 没配 key：`ssh-copy-id user@host`；配了 key：检查 `--identity` 与权限 |
| `Could not resolve hostname` | 检查主机名拼写与 DNS/VPN |
| `Connection refused` | 目标机 sshd 是否在跑、端口是否放通 |
| `timed out` | 网络/防火墙，或需要 `--proxy-jump` 走堡垒机 |
| `No route to host` | 不同网段，或加跳板机 |

> **私钥文件权限为什么是"自己的坑"**（v0.56.46 真机定位）：v0.56.43 新增的「导入私钥」
> 用 `os.environ["USERNAME"]` 拼 `icacls` 主体，而**它可能是空的**（GUI / 服务 / 沙箱）——
> 命令退化成 `icacls <文件> /grant:r ":F"`，icacls **静默成功**却把完全控制授给了没有 RID 的
> 伪主体 `BUILTIN\BUILTIN`（S-1-5-32）。于是"收紧权限"实际"放宽权限"，OpenSSH 从此拒用该私钥
> （报错像认证失败，极易误诊）。现在主体只走 **SID**（拿不到就什么都不做），并按 OpenSSH 的
> 口径复查 ACL（只许 本人 / SYSTEM / Administrators）。

`remote probe` 的退出码：全部可达 `0`，有不可达 `1`（脚本可据此判断）。
体检结果会写回注册表（`last_seen_at`/`last_probe`），`list` 不必再连。

## 5. 能力矩阵（多目标视图）

```console
$ deployfix remote capabilities
        能力矩阵（yes/no/unknown）
┏━━━━━━━━━━━┳━━━━━━━┳━━━━━━━━━┓
┃ 维度      ┃ local ┃ prod-web┃
┡━━━━━━━━━━━╇━━━━━━━╇━━━━━━━━━┩
│ os        │ linux │ linux   │
│ container │ yes   │ yes     │
│ compose   │ yes   │ yes     │
│ systemd   │ no    │ yes     │
│ k8s       │ no    │ unknown │
│ toolchain │ /usr/bin/mvn │ unknown │
└───────────┴───────┴─────────┘
```

- **按维度对齐**，不是把 dict 硬拼：每个格子是 `yes`/`no`/`unknown`；
- **连不上的目标也占一列**（值全 `unknown`）并在下方显式告警 —— 否则 UI 会把"连不上"画成"没有这台"；
- `unknown` 表示**没探到**，不等于 `no`（"没探测到 systemd"与"确认没有 systemd"是两回事）；
- 工具链维度给的是**结论**：`maven:ready`（本机就有/项目自带）/ `maven:install`（缺但能免 root 自动装）。

实测（本仓库机器，真探测）：

```text
                    能力矩阵（yes/no/unknown）
┏━━━━━━━━━━━┳━━━━━━━━━┳━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━┳━━━━━━━━━━┓
┃ 维度      ┃ box5    ┃ local                         ┃ prod-web ┃
┡━━━━━━━━━━━╇━━━━━━━━━╇━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━╇━━━━━━━━━━┩
│ container │ unknown │ yes                           │ unknown  │
│ compose   │ unknown │ yes                           │ unknown  │
│ systemd   │ unknown │ yes                           │ unknown  │
│ toolchain │ unknown │ maven:install、gradle:install │ unknown  │
│ kb        │ unknown │ bm25                          │ unknown  │
└───────────┴─────────┴───────────────────────────────┴──────────┘
⚠ box5：未取到能力表（连接失败或未探测）
⚠ prod-web：未取到能力表（连接失败或未探测）
```

> **实测踩到的坑**：工具链维度一开始按 `toolchains.maven.path` 取值，而真实能力表里
> `toolchains.<tool>` 是 `{kind, detail, installable}`（**没有 path/available**）→ 矩阵里
> 工具链恒为 `unknown`。改成读 `kind` 并加了对着**真实能力表形状**的回归测试。

## 6. 断线续看：重连 + 事件补发

```python
from deployfix.connections import reconnect
channel, result = reconnect(entry, "session-123", since_seq=17,
                            on_approval=make_approval_policy(decide))
result.replayable   # False → 远端 agent 重启过，缓冲没了，退回 transcript 回放
result.events       # 按 seq 去重、保序的新事件
```

纪律：

- **补发不许造假**：`session.replay` 说"本进程没有该会话的缓冲"时，`replayable=False` —— 调用方
  必须退回 `GET /api/sessions/{id}/transcript`（HTTP 侧历史），而不是假装补齐了；
- **按 `seq` 去重保序**：跨两次重连的事件会重叠，重复事件会让 UI 把同一动作画两遍；
- **重连有上限与退避**：默认 3 次、退避 0.5s×n，失败抛可读错误（含最后一次原因）。

## 7. 跨连接审批桥

远端 `approval.request` 由**本地策略**裁决（`channel.on_approval`；现行实现 `internal/connections/approval.go`
与 `internal/web/remotebridge.go`）：

- 传 `decide(params)`（CLI 交互 / Web 弹窗）→ 完全听它的；
- 不传且 `auto_allow_tier0=True` → **只自动放行 T0 只读**（且非 danger、不含 `sudo`）；
- **T3/danger 永不自动放行** —— 与本地审批同一纪律（ADR / 护栏 #1）。

## 7.1 接进 UI（v0.21.0）

Web 侧新增入口「**远程目标**」（`/api/meta` 的 entries 里 key = `remotes`），背后是这几个 v1 接口：

| 接口 | 作用 |
|---|---|
| `GET /api/v1/connections` | 已登记目标（**不含任何凭据值，连私钥路径都不出**，只出 `credential_kind`） |
| `GET /api/v1/connections/capabilities?local=&timeout=&name=` | **多目标能力矩阵**（本机 + 各远端） |
| `POST /api/v1/remote/sessions` | 在远端开会话：`{connection, location, mission, auto_deploy, bootstrap, bundle, auto_allow_tier0}` |
| `GET /api/v1/remote/sessions/{id}/events?after=` | 事件 SSE（带 `seq` 游标，可断线续传；10s 心跳） |
| `POST /api/v1/remote/sessions/{id}/approve` | **跨连接审批桥**：`{request_id, allow}`；过期请求 → `{"resolved": false}`（不报错） |
| `POST /api/v1/remote/sessions/{id}/stop` | 停止跟随（挂起的审批一律判**拒绝**，不会因为停止而变成放行） |

`RemoteBridge`（引擎内；现行 Go 对位 `src/internal/web/remotebridge.go`）把"阻塞跟随"的编排线包成
"先返回 id、再流式看事件、随时点审批"：

```text
POST /remote/sessions ──→ 后台跑 connections.Deploy(...)
                          ├─ on_event → 环形缓冲（上限 2000）→ SSE
                          └─ decide   → **阻塞等本机 UI 的 /approve 结果**
                                        （超时 300s：`RemoteBridgeApprovalTTL = 300.0` /
                                         停止跟随 → 拒绝，与本地审批同语义）
```

UI 侧（`src/internal/webstatic/static/index.html`）：能力矩阵表 + 目标卡片（填路径 → 部署到这台）
+ 事件直播 + **审批弹窗**（T3/danger 必须输入 `danger` 才可点允许）。
前端调的是 `/remote/sessions`（L3916 起）、`…/events`（SSE，L3942）、`…/stop`（L3982）、
`…/approve`（L4017）——行号会漂，按**端点名**搜更稳。

实测（真引擎 + 真 HTTP）：登记 2 台 → 列表无凭据泄漏；矩阵本机真探测（`container=yes`、
`toolchain=maven:install`）+ 连不上的目标占 `unknown` 列并告警；未登记目标 POST → **404 人话**；
页面含 `#remotes` 面板与入口。

## 8. 就绪自检：`remote doctor`（v0.27.0）

```bash
deployfix remote doctor            # 人读
deployfix remote doctor --json     # 机器读
```

查**本机侧**（"真机验收前缺什么"，之前没有一条命令能回答）：ssh 客户端、**ssh 支不支持
`SSH_ASKPASS_REQUIRE`**、凭据后端、askpass 助手、引擎分发包、每台目标的凭据与上次体检。
缺的每条都给**下一步命令**。

> **为什么扫二进制而不是问版本**：真机实测（Windows 11，OpenSSH 9.5.4.1）——
> **Windows 的 `ssh -V` 不往管道写**（重定向到文件长度 0 字节，退出码 255），
> 版本号这条路在 Windows 上根本走不通。而 `SSH_ASKPASS_REQUIRE` 这个字符串只在
> 实现它的二进制里出现 → 直接扫它，跨平台一致、不怕本地化。

> **实测踩到的坑（真机 agent 报出来的）**：doctor 原来用 `"可用" in 文案` 判断 askpass 助手，
> 而 `"不可用（Windows 源码运行…）"` **也含 "可用"** → 把**不可用**的助手显示成 ✓。
> 修法：**给一个布尔字段** `askpass_available`，调用方一律用布尔，不再做字符串包含判断
> （Go 侧就是 `src/internal/secrets/keychain.go` 的 `KeychainEnv.Summarize()`，L332 那段注释
> 原样留着这条教训；有回归测试钉住）。

## 9. 已知限制

- **本环境没有真 sshd / 私钥**：注册表、CLI、凭据库、askpass 交付、协议层都是**真跑**的
  （真写 0600、真连 OS 凭据库、真起 stdio agent 子进程、真失败、真退出码），但
  "连上一台活的服务器"这条在开发机上无法验证 —— 需要一台可达的 SSH 目标。
  **真机验收已经做成一条命令**：`scripts/accept-remote.sh user@host /路径`（见
  [remote-accept.md](remote-accept.md)），本机侧前提用 `deployfix remote doctor` 一次查清；
- **密码登录的两个前提**：ssh ≥ 8.4（`SSH_ASKPASS_REQUIRE`）+ Windows 上需要**打包版**产物当
  askpass 助手（源码运行没有 `.exe` 可用）；不满足时 `doctor` 直接标出来，并建议改用密钥/agent；
- **并行会话尚未并发**：本层提供"多个目标的通道与能力"，真正的多会话并行 UI 在 P2 后续；
- **能力矩阵每次都要开通道**：远端能力是**握手时取**的，N 台就要 N 次 ssh 往返（尚未缓存到本机）；
- **注册表无加密**：只有引用与主机信息（0600 权限）；共享机器上请自行评估；
- **无主机密钥指纹固定（TOFU）**：沿用 `StrictHostKeyChecking=accept-new`（首次信任），
  比"完全跳过校验"安全、比"手工核对指纹"省事，但**不是**最严格的做法。
