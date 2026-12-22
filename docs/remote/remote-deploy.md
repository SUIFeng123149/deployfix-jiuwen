# 远程一键部署（v0.20.0）：`deployfix remote deploy`

> 状态：**内容核对到 v0.56.85**（首次落地 v0.20.0）｜文档地图：[README.md](../README.md)
> **一句话：一条 `deployfix remote deploy` 把项目部到别人的服务器上，以及它卡住/断了怎么查。**
>
> **维护（改动时看这段）**：
> - 命令与五个选项的定义在 `src/internal/cli/tree.go` 的 `remote` → `deploy` 节点 + `run_remote_deploy.go`；
> - 编排线与三条纪律在 `src/internal/connections/deploy.go`（文件头的纪律注释是**契约**）；
> - ⚠ 审批帧与 EOF 分支在 `src/internal/remote/channel.go`（`ReadEvent` 必须**原样返回**审批帧）；空闲超时那条修法是 `pump` **先比较后重置**；
> - ⚠ **正文里的行号是当时的，一律按函数名/小节名搜**（例：`channel.go` 的 `ReadEvent`/`RespondApproval`）；
> - 本文所有 `internal/...` 都指 **`src/internal/...`**；命令本身早就是 Go CLI，没变；
> - 目标登记与体检见 [connections.md](connections.md)；协议与 SSH 底层见 [remote.md](remote.md)。

## 1. 一条命令

```bash
deployfix remote add deploy@prod-web.example.com --name prod-web     # 先登记（一次）
deployfix remote probe prod-web                                      # 建议：先体检

# 部署（事件直播 + 本地审批 + 断线自动补发）
deployfix remote deploy prod-web /srv/apps/my-project
```

| 选项 | 作用 |
|---|---|
| `--mission bringup`（默认） | 部署托底：先跑远端自检，再进 Agent 循环；`--mission ""` = 只诊断 |
| `--yes` | 自动放行**只读**审批（T0）；危险操作**仍会拒绝**（T3 永不自动放行） |
| `--bootstrap` `--bundle <zip>` | 远端没装引擎时，先推引擎分发包（标准名 `deployfix-engine-<版本>.zip`）。**（v0.56.75 复核：Go 单文件引擎包优先 —— 只推"二进制 + `bundle.json`"两个文件、远端不用解压、连 Python 都不需要，`internal/remote/bootstrap.go:69-87`；Python 形态的包仍走"远端解压"那条老路）** |
| `--idle-timeout <秒>` | 无事件多久算超时（0 = 不限；远端 LLM 调用可能长时间静默） |
| `--json` | 机器可读结果（含事件数、审批记录、重连次数） |

## 2. 它做了什么

```
deploy(entry, location)
  ├─ 打开通道（ssh → 远端 `<root>/engine agent --stdio`；真协议，不是私有的）
  ├─ 可选 bootstrap：probe → plan_bootstrap（reuse/push/blocked）→ 需要时推包
  ├─ session.start{location, mission, auto_deploy}
  ├─ 逐帧读事件 → 回调渲染 + 记 seq（补发锚点）
  │    └─ approval.request → **本地策略裁决** → approval.resolve 回传
  ├─ 通道掉了 → 重连 + session.replay(since_seq) 补发（按 seq 去重保序）
  └─ 收尾：读会话终态 → RemoteDeployResult（状态/摘要/事件/审批/重连数/结束原因）
```

## 3. 三个纪律

1. **审批永远走本地策略**：`on_approval` 由客户端给（CLI 交互 / Web 弹窗 / `--yes` 的 T0 自动策略）。
   本模块只负责"把远端请求接到本地策略上"，**不自己放行任何东西**。
2. **补发不许造假**：远端 `session.replay` 说"本进程没有缓冲"（agent 重启过）时，
   `replayable=False` 如实上报，历史要走 `GET /api/sessions/{id}/transcript`。
3. **结束原因分清楚**：正常跑完（`channel_eof` + 会话有终态）/ 掉线重连没接上
   （`reconnect_failed`）/ 通道都打不开（`error`）/ 引导被阻断（`bootstrap_blocked`）——
   对用户的含义完全不同。

## 4. 实测（本仓库）

**真协议 + 真子进程**（不是打桩）：拉一个真实 stdio agent，喂脚本化事件，跑完整条编排线 ——
`session.start` → 3 条事件（`seq` 递增、不重复）→ 审批请求进本地策略 → `approval.resolve` 回传 →
会话终态 → 关闭。

**真 worker**（真 `SessionWorker` + 真 agent 子进程）：

```
[parent] handshake ok
[parent] started s3b74c07c83
[parent] event#1 seq=1 type=project_ready
[parent] event#2 seq=2 type=session_created
[parent] event#3 seq=3 type=llm_start
[parent] event#4 seq=4 type=state_warning
…（seq 连续递增；本机没有 LLM key，所以每次调用都重试后警告）
```

**连不上时**（真 ssh 到不存在的域名）：

```
$ deployfix remote deploy prod-web /srv/app
打开通道失败：RemoteError: 远端通道已关闭（等待 hello 的响应时）；
    请先 `deployfix remote probe deploy@prod-web.invalid:2222` 看连接是否可达，
    或加 --bootstrap 让远端先装上引擎
✗ 打不开远端通道（ssh 连不上？先 `deployfix remote probe`）      exit=1
```

**（v0.56.75 复核）上面这一整节是 Python 版时代的快照** —— `[parent]` 那几行出自当时的
`tests/test_remote_deploy.py`，报错样例当时是逐字抄的。事实仍然成立，但 **Go 侧的验证手段换了**：
编排线（`connections.Deploy` + `remote.Channel` + 桥/SSE/审批）一律用**协议级假通道**验 ——
金标域 `testdata/golden/remotedeploy`、`remote`、`connections`，加 `acceptance/51` 的
"桥 → 编排线 → SSE → 审批回传 → 收尾帧"整条链；"**真协议 + 真子进程**"如今只剩 `acceptance/35` ⑤
那一档（真起自己的二进制、用真 stdin/stdout 管道跑 `agent --stdio`），而它打的是**引擎侧**、
不是 `remote.Channel`。**真 ssh 那一段在仓库内没有真机证据**（`internal/connections/deploy_golden_test.go:16`
明写"一条真 ssh、一次真出网都没有"）；要真机验请走 [remote-accept.md](remote-accept.md) 那份手册。

## 5. 实测抓到的一个真 bug（协议层，影响所有远程审批）

**`AgentChannel.read_event()` 曾在通道内部自动应答审批**（`respond_approval(on_approval(params))` 后
`continue`），后果有两个：

1. **本地策略形同虚设**：流式循环（`remote_deploy._pump`）永远看不到审批帧 —— CLI 交互、Web 弹窗
   全都没机会介入，只剩通道默认的"拒绝"；
2. **会话结束后挂死**：决策完继续读下一帧，而 `read_event` 的循环**没有处理"读到的这一帧就是 EOF"**
   （`read_frame()` 返回 None 时会无限重读那个已关闭的流）→ 编排线永久阻塞。实测复现后才定位到。

修法：`read_event` 把审批帧**原样返回**（`{"approval": True, ...}`），由调用方裁决后
`respond_approval`；`read_frame() is None` 直接返回 None（补上 EOF 分支）。
回归：`tests/test_remote_deploy.py` 的审批用例 + 真子进程端到端（Python 版那棵树按 `D52` 保留）。
**（v0.56.75 复核）** Go 侧的对位判据：金标域 `testdata/golden/remote`（`internal/remote/golden_test.go`
的 `ReadEvent` 帧序）与 `testdata/golden/connections` 的 `approval` 子档
（`internal/connections/golden_test.go:377`），加 `acceptance/36`／`51`。

## 6. 实测抓到的第二个真 bug：空闲超时形同虚设（自己写的护栏）

`_pump` 里的空闲计时器原本写成"**先重置、再比较**"：

```python
idle_since = time.monotonic()                       # ← 重置
if read_timeout_s and (time.monotonic() - idle_since) > read_timeout_s:   # ← 差值恒为 0
    return "timeout"
```

差值永远是 0 → `--idle-timeout` **永不触发**。后果很实在：远端一旦不再吐事件，
跟随循环就无限空转（实测把一次全量测试刷爆、卡了 25 分钟才被发现）。
修法：**先比较、再重置**（收到帧才算"有活动"）。

连带教训（也写进了测试注释）：**心跳帧也算事件**（远端确实活着），所以想测"空闲超时"
必须喂真空白，而且替换时钟要替换 `remote_deploy` 模块里的 `time` 引用
（`import time` 后用的 `time.monotonic` 打不中）。
**（v0.56.75 复核）** 这两条在 Go 侧落到 `internal/connections/deploy.go` 的 `pump`：注释在 375-377 行
（"心跳帧同样算事件…每次收到帧都重置计时器"），实现是 399-403 行的**先比较、再重置**；时钟不再靠
"替换模块里的 `time` 引用"，而是由 `DeployWiring.Now` 注入（金标与离线验收都喂假时钟）。
上面那段 Python 代码本身**逐字保留**，作"当时踩过的坑"。

## 7. 已知限制

- **本环境没有活的 SSH 目标**：**（v0.56.75 复核）** Go 侧的编排线用**协议级假通道**验证
  （`DeployWiring` 注入 + `acceptance/51`；"真协议 + 真子进程"那一档现在只剩 `acceptance/35` ⑤
  打引擎侧），"对着真服务器跑一次"仍需一台可达的 Linux 目标 —— 手册见
  [remote-accept.md](remote-accept.md)；
- **没有断点续跑**：断线只补发**事件**（`session.replay`），不恢复远端会话的中间状态
  （会话本身仍在远端跑）；
- **不并行**：一次命令一个目标（`remote deploy` 只有 `{name} {location}` 两个位置参数、没有 `--all`；
  Web 侧同样一条桥对一个目标）；多目标并行仍未做；
- **审批的 T3 仍要人工二次确认**（原第 4 条"Web 端内联审批还没接上"**已在 v0.56.75 复核时作废**）：
  CLI 是交互问答（T3/danger 要手打 `danger`），Web 端现在是**本机弹窗** —— 桥的 `decide` 阻塞等 UI 回传
  （`src/internal/web/remotebridge.go`，超时 `RemoteBridgeApprovalTTL = 300.0`），
  界面打 `POST /api/v1/remote/sessions/{id}/approve`
  （`src/internal/webstatic/static/index.html`，搜 `remote/sessions/${_rsState.bridge}/approve` 那一行 ——
  2026-10-08 实测是 **L4017**，行号会漂），详见 [connections.md](connections.md) §7.1；
- **bootstrap 需要你提供分发包**：`--bundle` 指向引擎分发包 `deployfix-engine-<版本>.zip`
  （还没做"自动构建再推"）。**（v0.56.75 复核，2026-10-08 重核仍然成立）**：
  包现在是 **Go 单文件引擎包**，推过去连远端 Python
  都不需要（`src/internal/remote/bootstrap.go:69-87`）；界面侧能**自动找到**它
  （`GET /api/v1/remote/bundle` → `src/internal/packaging` 的 `FindEngineBundle`，
  路由注册在 `src/internal/httpapi/httpapi.go:393`）并预填「首次推送引擎」，
  CLI 仍要你自己给 `--bundle`。
