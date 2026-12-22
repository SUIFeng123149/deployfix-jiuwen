# 归档：`remote-accept.md` 的「已知限制」与「排查顺序」（核对版本 v0.56.44）

> 归档时间：2026-09-29 ｜ 归档来源：`docs/remote-accept.md` ｜ 现行文档：[`docs/remote-accept.md`](../remote-accept.md)
> 归档原因：**两处** ——
> ① §4「已知限制」的第 4 条（"本仓库环境没有 sshd/密钥，所以这条全链路**尚未在真目标上跑过**"）
> **已被推翻**：远程链路（`remote add/list/remove/probe/capabilities/doctor/deploy/secret`）都已落地
> 并有真机轨迹（`internal/cli/run_remote_track_s_test.go` 等），"缺的只是真服务器这一环"不再是事实；
> ② §5「出问题时的排查顺序」与本目录的 [`docs/connections.md`](../connections.md) §4/§8 重复，
> 且原第 3 步写的 `deployfix --verbose remote deploy …` 里的**全局 `--verbose` 在现行 Go 命令树里
> 已不存在**。§4 前三条的**前提**（远端 Windows 目标、多级跳板未验、密码登录的两个前提）
> 本身仍然成立，已由现行文档用一句话保留，逐条前提见 [`docs/connections.md`](../connections.md) §8 与
> [`docs/remote.md`](../remote.md) §1.1 / §2。
> 说明：本文件只作历史留档，**不再随代码更新**；判据以现行文档与代码为准。
> 整理口径：以下正文**逐字**取自整理前的 `docs/remote-accept.md` §4 / §5
> （标题字号降一级、编号改成归档文件里的顺序，正文一字未改）。

---

## 1. §4 已知限制（验收前先知道，别当成 bug）

- **远端 Windows 目标**：协议层是 POSIX（`sh`/`chmod`），Windows Server 目标属于 P4 的矩阵扩张；
- **跳板机**：支持 `--proxy-jump`，但多级跳板未验；
- **密码登录的两个前提**：① ssh ≥ 8.4（`SSH_ASKPASS_REQUIRE`）；② Windows 上需要**打包版**
  产物当 askpass 助手（源码运行没有 `.exe` 可用）——`remote doctor` 会把这两条直接标出来；
- **本仓库环境**没有 sshd/密钥，所以这条全链路**尚未在真目标上跑过**：
  `doctor`、凭据库、askpass 交付、协议层（真子进程 stdio agent）都已验，**缺的只是"真服务器"这一环**。

## 2. §5 出问题时的排查顺序

```bash
deployfix remote doctor                 # 1. 本机侧先排除（ssh/凭据/分发包）
deployfix remote probe <名字>            # 2. 连接层（认证/解析/端口/主机密钥）
deployfix --verbose remote deploy …      # 3. 会话层（事件流逐帧）
deployfix diag --out dist/diag.zip       # 4. 证据（脱敏）→ 贴给维护者
```

三条最常见的原因，按概率排序：

1. **本机没有到目标机的密钥/agent**（`probe` 会直接说 `Permission denied` 并给 `ssh-copy-id` 建议）；
2. **远端没有 Python ≥ 3.10**（probe 的 `PYTHON=` 为空 → bootstrap 会在开会话前就停住）；
3. **密码路少一步**：只做了 `remote add --password`（那只是**登记引用**），没做
   `remote secret set`（那才是**存真值**）→ `doctor` 会把这条明确标出来。
