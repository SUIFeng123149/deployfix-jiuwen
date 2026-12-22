# 远程部署·真机验收手册（P2 的"真 SSH 目标"那一步）

> 状态：**内容核对到 v0.56.150**（首次落地 未标注）｜文档地图：[README.md](../README.md)
> **一句话：拿一台真服务器验"远程部署"这条链（P2），只讲怎么验、不讲设计。**
>
> **维护（改动时看这段）**：
> - 脚本在 **`src/scripts/accept-remote.sh`**（不是仓库根的 `scripts/`）；`--check` = 就绪自检，
>   全链路 = `--identity` + 六步，报告落 `dist/remote-accept-<时间>.txt`（每步原始输出都进报告）；
> - ⚠ 该脚本内部打的仍是**参考实现**入口（`"$PY" -m deployfix`）⇒ 照抄时换成 Go 侧同名 CLI
>   `deployfix remote …`；它引用的 `dist/engine/*.zip` 构建入口也已没了（现行见 [packaging.md](../release/packaging.md) §2）；
> - ⚠ **没有全局 `--verbose`**（现行 Go 命令树里不存在），排查按 §5 归档前的写法读；
> - §3 的表是**判据**（"退出码 0"不算过）；§4/§5 的历史内容已归档：[archive/remote-accept-legacy.md](../archive/remote-accept-legacy.md)。

## 0. 为什么单独有一份手册

远程这条路的每一环都有前提（本机有 ssh、凭据拿得到、引擎分发包做得出来 ——
**Go 形态的包连远端 Python 都不需要**了，见 [remote.md](remote.md) §2.2），
散着手敲很容易跑到一半才发现少东西，然后**分不清是产品坏了还是环境没备好**。
所以验收拆成两步：**先查本机就绪度**（一条命令，不需要目标机），**再跑全链路**（一条命令，给目标机）。

## 1. 一条命令查就绪度（不需要服务器）

```bash
# 脚本在 Go 模块根下的 scripts/（不是仓库根）：路径 = <仓库>/src/scripts/accept-remote.sh
src/scripts/accept-remote.sh --check
# 或直接（这才是**现行**的那条命令）：
deployfix remote doctor          # 人读
deployfix remote doctor --json   # 机器读（CI/脚本）
```

`remote doctor` 逐条回答"缺什么、下一步敲什么"：

| 检查项 | 说明 | 缺了怎么办 |
|---|---|---|
| `ssh` 客户端 | 有没有 | Windows：设置 → 应用 → 可选功能 → OpenSSH 客户端 |
| **ssh 密码交付能力** | 扫二进制里有没有 `SSH_ASKPASS_REQUIRE`（OpenSSH ≥ 8.4） | 升级 ssh，或改用密钥/ssh-agent |
| 凭据库（OS keychain） | Windows 凭据管理器 / macOS `security` / Linux `secret-tool` | Linux 服务器无 keyring 时**用密钥/agent**（推荐） |
| askpass 助手 | 密码交付能不能落地（POSIX 生成助手；Windows 需打包版 exe） | 用密钥/agent，或用打包版客户端 |
| 引擎分发包 | `dist/artifacts/deployfix-engine-<版本>.zip`（bootstrap 要推它）。**Go 单文件包**，目标机不需要 Python | ⚠ `python -m deployfix.packaging build --zip` **已不适用**（Python 参考实现归档了）；Go 侧的构建入口见 [packaging.md](../release/packaging.md) §2（**那份脚本本体还没跟上 `src/` 布局**，页眉已点名） |
| 目标清单 | 每台的凭据方式、密码在不在库里（**不显示秘密**）、上次体检 | `remote add` / `remote secret set` |

> `remote doctor` **不显示任何密码**，也不会替你去连服务器 —— 它是"本机侧前置条件"的自检。

## 2. 全链路验收（给一台真服务器）

```bash
# 私钥登录（推荐）—— 脚本在 src/scripts/ 下
src/scripts/accept-remote.sh deploy@10.0.0.5 /srv/myproject --name prod --identity ~/.ssh/id_ed25519

# ssh-agent / 已有 ~/.ssh/config（不传 --identity）
src/scripts/accept-remote.sh deploy@10.0.0.5 /srv/myproject --name prod

# 密码登录（先存一次密码到 OS 凭据库）
deployfix remote add deploy@10.0.0.5 --name prod --password
deployfix remote secret set prod          # 交互输入，不回显
src/scripts/accept-remote.sh deploy@10.0.0.5 /srv/myproject --name prod
```

> ⚠ 上面三条脚本调用**要能真跑，得先按页眉第 ② 条把脚本里的 `"${DF[@]}"` 换成 `deployfix`**
> （它内部还在打 `"$PY" -m deployfix …`）。不想动脚本就走**手敲版**：把六步里的
> `remote doctor` / `remote add` / `remote probe` / `remote capabilities --json` /
> `remote deploy … --bootstrap --bundle …` / `deployfix diag --out …` 逐条自己敲一遍，
> 输出照样留证据。

脚本按顺序做六件事，**每一步的原始输出都写进 `dist/remote-accept-<时间>.txt`**：

1. `remote doctor`（本机就绪度）；
2. 引擎分发包（没有就现做 —— ⚠ 这一步的脚本实现是 Python 时代的，见页眉第 ② 条）；
3. `remote add`（没登记过才加）+ `remote probe`（可达性/系统/Python/是否已装 agent）；
4. `remote capabilities --json`（本机 + 远端按维度对齐的能力矩阵）；
5. `remote deploy <名字> <远端路径> --bootstrap --bundle …`（**真链路**：开会话 → 事件流 →
   审批走本地策略 → 断线补发）；
6. `deployfix diag`（脱敏诊断包）。

**验收结论以报告文件为准**（脚本只汇总"通过 N 步 / 失败 M 步"）：

```bash
tail -40 dist/remote-accept-*.txt
```

## 3. 该看什么（不是"退出码 0 就算过"）

| 现象 | 说明它对了 | 说明它坏了 |
|---|---|---|
| probe | 报出**远端真实系统/架构/Python 版本** | 只说"不可达"（看 error 与 advice） |
| 能力矩阵 | 远端列**要么 yes 要么 unknown**（连不上就是 unknown + 告警） | 连不上的目标被画成 `no`（把"没探到"当"没有"） |
| bootstrap | **Go 包：远端出现 `<root>/DeployFix` + `<root>/bundle.json`**，自检打印版本（**不需要远端 Python**）；Python 包才是 `<root>/engine` | 推包后自检失败（磁盘满；Python 包还会因远端 Python 太老而失败） |
| 会话 | 事件 `seq` **递增且不重复** | `seq` 跳号/重复（补发去重坏了） |
| 审批 | T0 只读自动放行；**T3/danger 一定弹问** | 危险操作被自动放行（安全违规，必须中止验收） |
| 断线 | 拔网线 → 重连后 `replay` 补齐且去重 | 静默丢事件（`replayable=False` 时要**如实告知**） |
| 收尾 | 终态 DONE/FAILED + 摘要 + 审批记录 + 重连次数 | 挂死（无事件又无超时） |

## 4. 已知限制

原来的四条（远端 Windows 目标 / 多级跳板机 / 密码登录的两个前提 / "本仓库没有 sshd 所以这条链路
**尚未在真目标上跑过**"）写的是 v0.56.44 那时的口径。前三条的前提本身仍然成立（`remote doctor`
会把它们标出来），第四条**已不成立**（远程链路已有真机轨迹）。
逐条原文见 [archive/remote-accept-legacy.md](../archive/remote-accept-legacy.md)。

## 5. 出问题时的排查顺序

同一条顺序（本机侧 → 连接层 → 会话层 → 取证据）仍在用，但与
[connections.md](connections.md) §4/§8 重复，且原第 3 步写的全局 `--verbose` 在现行 Go 命令树里
**已不存在**（⚠ 现场核过：`src/internal/cli/tree.go` 没有全局 `--verbose`，也没有 `--debug`），
所以整段搬进归档： [archive/remote-accept-legacy.md](../archive/remote-accept-legacy.md)。
真正常用的三条原因**没变**（第三条按 Go 形态读）：**本机没有到目标机的密钥/agent** → `probe` 直接说
`Permission denied` 并给 `ssh-copy-id` 建议；**用 Python 形态的引擎包且远端没有 Python ≥ 3.10** →
probe 的 `PYTHON=` 为空，bootstrap 会在开会话前停住（**Go 形态的包不受这条限制** ——
`src/internal/remote/bootstrap.go:69-87` 在 `probe.Python == ""` 那道 `blocked` **之前**就分叉了）；
**密码路少一步** → 只做了 `remote add --password`（登记引用）而没做 `remote secret set`（存真值）。

## 6. 没有第二台机器时：回环 sshd（2026-10-27，v0.56.150 实测过）

上面六步要一台**真的别的机器**。没有的时候可以先用**回环**把客户端那条链走通 —— 它证明不了跨机的 systemd/权限/目录布局，但能把「客户端自己写错了」这一类问题当场照出来（v0.56.150 就是这么抓到三个 bug 的）。

做法：用 Go 写一个只用标准库 + `golang.org/x/crypto/ssh` 的最小 sshd 夹具，公钥认证、`exec` 直接 `sh -c`，绑 `127.0.0.1` 高端口（不要 root，也不动任何系统配置）。然后把它当普通目标用：

```bash
export DEPLOYFIX_HOME=/tmp/df-remote/home          # 别写用户真 ~/.deployfix
deployfix remote add <本机用户>@127.0.0.1:2222 --name fixture1 --identity <夹具授权的私钥>
deployfix remote probe fixture1                    # 期望：linux/x86_64 | python … | 未装引擎
deployfix remote deploy fixture1 <远端项目目录> --bootstrap --bundle <引擎 zip> --mission ""
```

**判据**（照 §3 的口径，不看退出码）：`✓ 远端就绪` 之后必须出现 `远端会话已开始：<id>` 与后续事件；只有前一句、然后长时间不动，就是**通道没开成**，别当成「远端在忙」。

**这条路上抓到过的坑**（都已修，留作排查线索）：`~` 被单引号包住不展开（文件落进字面 `~` 目录）；开通道写死 `<根>/engine` 而 Go 包装的是 `<根>/DeployFix`；`agent --stdio` 用 `Peek` 等整块导致长连接上永远不回帧；会话跑完不收尾（等一个永远不来的通道 EOF）；远端引擎的安全闸门默认关着（v0.56.153 起按证据补到五道：写盘 / 模型出网 / 子进程 / 验收探测两道）；`HARVEST` 是 Go 引擎的成功终态，客户端一度只认 `DONE` ⇒ 真成功也退 1（`DECISIONS` D105）。

**v0.56.153 的完整回环结果**（可当基准）：`remote deploy fixture1 /tmp/df-proj2`（项目就一句 `python3 -m http.server 18080`）→ `#1 project_ready` → `#3 session_created` → `#6 llm_start` → `#22 tool_call`（`sh start.sh`）→ `#75 verify_result`（端口 18080 OPEN、`GET /` → 200）→ **`rc=0`**，模型自报访问地址。
**v0.56.151 起**再补两条（同样是这条路照出来的）：① 会话跑完会**自己返回** —— 终态事件（`session_done`）一到就收手，不再等一个远端常驻 agent 永远不会给的通道 EOF（`DECISIONS` D103）；② 如果输出是 `→ ERROR（…）：Agent 会话未执行（闸门未开：…）`，那不是连接问题，是**远端那份引擎的安全闸门还关着**（产品入口才会替用户打开），下一步按 ① 候选处理，别去改 ssh 参数。
**v0.56.152 起**：会话能真正跑起来了 —— 部署这条通道会在命令行最前面带上远端 agent 的两道闸门（`DEPLOYFIX_AGENT_ALLOW_WRITE=1`、`DEPLOYFIX_LLM_ALLOW_NETWORK=1`，`DECISIONS` D104），所以 `remote deploy` 之后应当看到 `#1 project_ready` → `#2 session_created` → 后面的事件。**「闸门未开」这句话再出现，就说明走的是没带闸门的那条路**（`probe` / `capabilities`，或自己手敲的 ssh），不是部署链路坏了。
