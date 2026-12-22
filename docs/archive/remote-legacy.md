# 归档：`remote.md` 的 askpass 重复段 + v0.14.5 的实测与边界（核对版本 v0.56.46）

> 归档时间：2026-09-29 ｜ 归档来源：`docs/remote.md` ｜ 现行文档：[`docs/remote.md`](../remote.md)
> 归档原因：**两处** ——
> ① §1.1「密码目标（v0.27.0）：askpass 助手，而不是"替你敲密码"」与 [`docs/connections.md`](../connections.md)
> **§3.2 `密码怎么交给 ssh：askpass 助手（SSH_ASKPASS_REQUIRE=force）` 整块重复**（同一件事的三形态助手
> 与三条/四条纪律），现在只保留 connections.md 那一处，本文改成一句指引；
> ② §4「边界与下一步」写的是 v0.14.5 时期的口径（"本片是逻辑层 + 开发者 CLI""凭据沿用系统 ssh"
> "OS keychain 集成在 P2 后续""P2 后续做连接池"），这些切片**早已完成并写进 `connections.md`**
> （多目标清单 / 编辑 / OS 凭据库 / 体检 / 能力矩阵 / 断线续看 / 跨阶段审批桥 / UI「远程目标」），
> 留着会让读者以为远程这一层还没做。
> 另外 §3「实测（本机 WSL）」是 v0.14.4 前后的快照（输出里的版本号是 `0.14.4`、包数/文件数/字节数
> 都是当时的），活文档保留了它但已标注"未逐条复核（⚠）"。
> 说明：本文件只作历史留档，**不再随代码更新**；判据以现行文档与代码为准。
> 整理口径：以下正文**逐字**取自整理前的 `docs/remote.md` §1.1 / §3 / §4
> （标题字号降一级、编号改成归档文件里的顺序，正文一字未改）。

---

## 1. §1.1 密码目标（v0.27.0）：askpass 助手，而不是"替你敲密码"

密码登录**支持**，但不是"把密码打进提示符"，而是走 OpenSSH 的 askpass 机制：

```text
密码存在 OS 凭据库（keychain:deployfix/<名字>）
   ↓ 每次 ssh 调用时临时落成 0600 文件 + 生成助手（with 退出即删）
ssh -o NumberOfPasswordPrompts=1 -o PreferredAuthentications=… （**去掉 BatchMode**）
     SSH_ASKPASS=<助手> SSH_ASKPASS_REQUIRE=force DEPLOYFIX_ASKPASS_FILE=<路径>
   ↓ 助手按**提示内容**作答：问密码/口令 → 给密码；主机密钥确认 → 答 no
```

四条硬约束（都有测试）：

1. **密码不进 argv**（`ps` 看不到）：Linux 走 stdin、macOS 走 `security -i`、Windows 走 `CredWriteW`；
2. **不进日志/注册表/`repr`/Web JSON**（`RemoteTarget.askpass_secret` 是 `repr=False`）；
3. **秘密的存活期 = 一次 ssh 调用**，不是整个会话；
4. **助手认题**：ssh 会把**所有**提示交给同一个助手，"主机密钥变了，继续吗？"**绝不能**拿到密码
   （把密码当 "yes" 送出去是危险的失败模式）→ 非密码提示一律答 `no`。

做不到的时候**明说**：ssh < 8.4（没有 `SSH_ASKPASS_REQUIRE`），或 Windows 上跑源码
（没有 `.exe` 能当助手）→ 提示改用密钥/ssh-agent 或用打包版客户端。`deployfix remote doctor`
会把这些前提逐条查出来。

## 2. §3 实测（本机 WSL）

没有可用的 SSH 服务端（本机无 sshd），所以 SSH 层用**注入的 runner** 验证（`ssh_argv` 逐字断言，
探测/bootstra p 的每条下发命令都有断言），而**协议通道与分发包**是拿真实进程/真实文件验的。
下面这次"只换传输"的端到端，把 SSH 换成直启：

```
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

## 3. §4 边界与下一步

- **本片是"逻辑层 + 开发者 CLI"**：用户面向的连接管理（多目标列表、凭据、健康检查、
  断线重连 + `session.replay` 补齐、UI 里的"连接"维度）在 P2 后续切片；
- **凭据**：目前沿用系统 ssh（`~/.ssh/config`、agent、`--identity`）；OS keychain 集成在 P2 后续；
- **并行会话**：`AgentChannel` 是每连接一个进程，多目标 = 多个 channel（P2 后续做统一的"连接池"）；
- **不支持的形态**：目标机没有 Python 且不允许装 → `blocked`（诚实中止，并提示改用容器形态目标机）。
