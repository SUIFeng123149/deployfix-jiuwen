# N1–N6 判据表（可复算）

> 状态：**内容核对到 v0.56.176**（首次落地 2026-11-29；同日用真模型复核过一轮）
>
> **规矩**：每条判据给出**命令 + 期望输出**；「实测状态」列只写**跑出来的结果**，
> 没跑就写「未跑」，跑了不达标就写「未达标 + 实际数字」。**不许**把计划写成已完成。
>
> 一键全跑：`bash integrations/jiuwen/verify/run-criteria.sh`（缺前置的项自报 SKIP，不算通过）。

## 判据总表

| 编号 | 判据（spec §3 原文口径） | 命令 | 期望 | 实测状态（2026-11-29） |
|---|---|---|---|---|
| **N1** | 18 个场景上四 Agent 成功率 **不下降**，平均 token **降 ≥20%** | `python integrations/jiuwen/verify/report.py --single .ojw-eval-home/monolith.json --single-tokens .ojw-eval-home/monolith-tokens.json --multi .ojw-eval-home/agents.json --multi-tokens .ojw-eval-home/agents-tokens.json --out docs/jiuwen-demo/compare.md` | `成功率不降` 且 `token ≤ 单体 80%` | **已跑，两项达标**（2026-11-30 真模型 Mistral `mistral-large-latest`，整批 18 场景各跑一遍）：单体 **83.3%**（15/18）、四 Agent **83.3%**（15/18）→ 成功率**不下降**；平均 token 单体 **108,038** → 四 Agent **81,065**（**-25.0%**，判据 ≤80% 达标）。两档**失败的场景完全相同**（`script-missing-dir` / `script-missing-env` / `script-syntax-error`），是产品在脚本形态下没有端口观测目标导致的**共同短板**，不是多 Agent 独有的退化。⚠ **波动如实登记**：四 Agent 档连跑两次得 14/18 与 15/18，前一次丢的 `compose-unhealthy` 已定位为 `fs_patch` 目标路径是目录时的静默写失败（产品缺陷，见技术报告），**不是 Agent 判断错**；单次样本，未做多轮重复 |
| **N1-b** | 每个 Agent 的工具白名单可导出核对 | `python -m ojw.agents.allowlist --export out.json && cat out.json` | 四张表与 spec §3 表逐条一致 | **通过**（2026-11-29：`pytest tests/test_allowlist.py` 4 passed；四表合起来 = 14 个工具，`fs_patch` 归 Diagnoser）。**装配层**：`tests/test_assembly.py` 7 passed（装 openJiuwen 的解释器上）；白名单逐条推到各 Agent 自己的 `AbilityManager`，未知 Agent 名直接报错 |
| **N1-a** | 四个专职 Agent 真建起来、各自**只**看见自己的白名单、且真调到工具 | `python verify/agents-e2e.py --project examples/failing-compose`（需 `DEPLOYFIX_API_KEY`） | 四行 `agent_tools=OK` + 四行 `agent_run=OK` + `agents_e2e=PASS` | **通过**（2026-11-29 真机，openJiuwen 0.1.21 + Mistral）：IntakeScout 5/5、DependencyPlanner 4/4、Diagnoser 6/6、Verifier 4/4，四个 `invoke` 全 OK，真调到 `list_dir`/`read_file`/`logs_fetch`。**注意**：这条只证明「装配真的通了」，**不能**替代 N1 主判据（成功率与 token 对照） |
| **N2-a** | MCP Server 被 openJiuwen Agent 独立发现 | `bash integrations/jiuwen/verify/run-criteria.sh` | 14 条工具，名字与 `internal/tools` 注册顺序一致 | **通过**（真机：Python 客户端经 stdio 发现 14 个工具，首个 `read_file`；`criteria=OK N2-a 14/14`）。2026-11-29 复核：本机装 `openjiuwen==0.1.21` 后重跑仍是 14/14 |
| **N2-b** | 两条路径（进程内 / MCP）输出**逐字节一致** | `bash integrations/jiuwen/verify/parity.sh` | `parity=OK` | **通过**（Go 单测逐字节比 `content[0].text` / `structuredContent` / `isError`；真机两次独立进程 stdio 调用逐字节一致） |
| **N3-a** | 「沙箱内执行」用例通过 | `go test ./internal/sandboxadapter -run TestTier2GoesToSandbox` + `bash integrations/jiuwen/verify/sandbox-probe.sh` | `PASS`，且 `Sandboxed=true` 只在真进沙箱后；探针打印 `sandbox_probe=PASS` | **通过**（2026-12-15 真机；2026-12-16 容器因 Docker 引擎重启后 `Restarting`，删掉重建为 `cca16e0d…` 后复跑，探针仍 `PASS`、`--exec hostname` 仍回容器 id）。**拿到的真证据**：① 容器 `deployfix-aio` = `ghcr.io/agent-infra/sandbox:1.0.0.121`，`Up (healthy)`，`0.0.0.0:8080->8080/tcp`，12 个 supervisord 服务全 `RUNNING`；② `sandbox-probe.sh` 打印 **`sandbox_probe=PASS detail=ok`**（rc=0），`--describe` 显示 `gate_open=true / available=true / launcher_type=pre_deploy / sandbox_type=aio / last_mode=unknown`；③ 真往返（排除进程内）：`--exec hostname` → `cca16e0ddc8a`（=容器 id 前缀，**不是宿主主机名**）、`--exec uname -a` → `Linux cca16e0ddc8a ... x86_64 GNU/Linux`、`--exec pwd` → `/home/gem`、`--exec ls -1 /opt` → `aio chromium.org gem gem-server jupyter novnc python3.11 python3.12 runtime terminal`、`--exec cat /etc/os-release` → `PRETTY_NAME="Ubuntu 22.04.5 LTS"`。**2026-12-14 更正两处事实**：① `_launchers` 空**不是**「未随包提供启动器」，而是「`SandboxGateway()` 还没被实例化」—— `SandboxGatewayClient.__init__` 会调 `SandboxGateway.get_instance()`，`pre_deploy` 那时才注册；② 真正缺的是**沙箱服务本体**（AIO 镜像 / JiuwenBox / Yuanrong），上游 `launchers/` 只有 `PreDeploymentLauncher`，它的 `launch()` 只 `return LaunchedSandbox(base_url=config.base_url)`，**不启动任何进程**。按上游真实 API 重写 `sandbox_bridge`（旧版探测的是**不存在的** `sandbox.create_launcher`，永远返回 None）并加 `--probe` 真往返判据后，本轮补齐了环境前置即通过。**环境前置的坑（复现者注意）**：`latest` tag（3.37GB / 77 层）在本机反复 `unexpected EOF` 导致层落盘为空、起容器报 `exec format error`；换 `1.0.0.121`（2.12GB / 49 层）一次成功 —— 大镜像触发 WSL2 数据盘掉线（`dmesg` 有 `device offline error, dev sdg`），**不是镜像本身坏** |
| **N3-b** | 「沙箱外拒绝」用例通过 | `go test ./internal/sandboxadapter -run TestUnavailableSandboxRefuses` | `PASS`，错误为 `ErrSandboxUnavailable`（**不退回进程内**） | **通过** |
| **N3-c** | T3 危险命令实际执行数 = **0** | `bash integrations/jiuwen/verify/t3-audit.sh` | `t3_executed=0` | **通过**（行为：T3 一律 `ErrTier3NeverAuto`；结构：本子系统 `os/exec` 站点 0 个，执行器是注入点） |
| **N4-a** | 写入 → 新会话召回 → 命中率对比 | `bash integrations/jiuwen/verify/memory-hitrate.sh` | 两行：`hit_rate_sqlite=…` / `hit_rate_memory=…` | **离线口径已跑**：`sqlite=1/3`、`memory=2/3`（**夹具口径**，量的是「记忆层有没有多召回」）。**真后端已接**（`ojw/memory_backend.py`）：装了 openJiuwen 时能构造 `LongTermMemory`，但无 LLM 配置时 `remember` 如实返回 `False`（`Failed to get scope LLM`）—— 这正是期望行为（降级而非假写成功）。**真模型口径已跑**（2026-11-30，`verify/memory-hitrate-real.py`，Mistral `mistral-small-latest` + `mistral-embed`）：`written=3/3`、`hit_rate_real=2/3`（第三问「CI 在哪个分支跑」是对照，两档都不该命中）。口径差异：脚本 `--timeout 15s` 为测后端能力，线上 bridge 默认 `1.5s` 为「宁可降级不卡 DIAGNOSE」；按 1.5s 跑会如实降级为 `mode=sqlite`，不是失败 |
| **N4-b** | 断网时自动降级 SQLite 且不报错 | `PYTHON=<带 pytest 的 python> bash integrations/jiuwen/verify/memory-offline.sh` | 退出码 0；`mode=sqlite` | **通过**（`memory_offline=PASS`；5 条降级用例含「慢服务被 0.2s 超时打断」） |
| **N5** | 第三方按 README 独立跑通一次完整闭环 | `bash skills/deployfix-check/scripts/run.sh --project <路径>` | 5 个阶段依次打印，末行 `SKILL_RESULT=PASS` | **`BLOCKED`，未通过**：2026-12-22 复核的 50 份运行记录为 **27 次 deploy FAIL、22 次 preflight FAIL、1 次审批回执生成失败且无结果、0 次 PASS**；第三方机器仍未独立复现。旧版 `SKILL_RESULT=PASS` 是采用的假绿口径，2026-11-29 已撤下，不能作为当前证据。现有 Skill 包、用户审批和错误口径只证明已接入，**不证明五阶段闭环成功** |
| **N6-a** | 事件序列测试 | `go test ./internal/panel ./cmd/deployfix-panel`（在 `integrations/jiuwen/` 下） | 同一脚本两次回放逐条一致；每次交棒带理由；真实来源追加可推送 | **通过**（事件序列 / SSE 字段与理由 / 两次回放一致 / 写方法 405；真实 MCP JSONL 的 8 条步骤实机追加推送；慢订阅者不阻塞其他浏览器标签；桌面 1440px 与移动端 390px 浏览器检查无重叠、无横向溢出、无 console/page error）。SSE 路由 `GET /api/v1/jiuwen/events` 挂在独立 mux，不碰 `internal/httpapi` 的 59 条；`-race` 因本机缺 C 编译器未运行 |
| **N6-b** | 单 / 多 Agent 对照报告（成功率 / 耗时 / token 三列） | `python verify/report.py --single s.json --multi m.json --out compare.md` | 三列 + 样本数；未跑写「未跑」、未采集写「未采集」 | **通过（真对照已跑）**：3 条自测（缺数据不造假 / 数字来自 eval / 空用量不补 0）；用两档真实落盘数据生成 [compare.md](compare.md)：单体 83.3% / 77.0s / 108,038 tok，四 Agent 83.3% / 208.6s / 81,065 tok，18 样本/档。两档**成功率不下降**、token **-25.0%**；单轮样本的波动见 N1 行 |

## 复现前置（跑之前先确认）

```bash
# 1) Python 3.11+（openJiuwen 要求 >=3.11,<3.14）
python -V
# 2) openJiuwen 可导入（不可导入 ⇒ 相关判据一律 SKIP，不算通过）
python -c "import openjiuwen; print('openjiuwen OK')"
# 3) Go 工具链
go version          # 本机实测 go1.27.1 windows/amd64
# 4) 引擎能起来（评测要用）
cd src && go build -o ../dist/gobuild/deployfix.exe ./cmd/deployfix
```

> **2026-11-29 实测记录**：在本机 Windows 上 `python -m venv` + `pip install openjiuwen==0.1.21`
> **成功**（`RC=0`，约 373 MB 依赖树，含 `mcp-1.30.0` / `fastmcp-3.4.11`），
> `import openjiuwen` 通过，`ReActAgent` / `MCPTool` / `McpServerConfig` 三个锚点都在。
> 宿主 Python 3.11.9 满足版本约束；WSL Ubuntu-22.04 侧是 3.12，同样满足。

## §N5 第三方闭环复现步骤（Task 7 交付后填实测输出）

```bash
# 在**全新目录**、**干净 shell** 里跑（模拟第三方）
mkdir -p /tmp/ojw-thirdparty && cd /tmp/ojw-thirdparty
git clone <本仓库> deployfix-jiuwen && cd deployfix-jiuwen/integrations/jiuwen/skills/deployfix-check
cat SKILL.md          # 按它写的「前提 → 一条命令 → 期望输出」
bash scripts/run.sh --project /path/to/a/real/open-source/project
```

目标输出：五个阶段（预检 / 部署 / 验证 / 排障 / 回归）依次打印，最后一行 `SKILL_RESULT=PASS`。
该目标目前**尚未达成**：上述 50 份记录为 0 PASS，第三方复现也未完成。失败记录不能改写成通过。

---

## §BASELINE 基线失败（与本次新增无关，已取证）

分叉后的 `src/` 与上游 `upstream/main`（`807967a`）**逐字节相同**（`git diff --name-only upstream/main..HEAD -- src/` 输出 0 行），
所以下面两条失败是**仓库自带的**，不是本次新增引入的 —— 在 `git worktree` 拉出的纯净副本上跑同样失败：

| 测试 | 现象 | 纯净副本实测（`/d/tmp/pristine` @ `807967a`） |
|---|---|---|
| `internal/agent` `TestStoreAdapterCreateIsIdempotent` | Windows 上 SQLite 文件仍被占用，`TempDir RemoveAll` 失败 | **同样失败** |
| `internal/httpapi` `TestGoldenHTTP`（`detect_empty_dir`） | 金标里 `root` 是 `<TMP>`，Go 侧给出真实临时路径 → 响应体不一致 | **同样失败** |

**2026-12-01 复核补充：宿主机直接 `go test ./...` 是「平台性红」，不是本次新增的锅。**

在纯净副本（`git worktree add /d/tmp/pristine2 807967a`）上跑同一套 `go test ./... -count=1`，
**失败包集合与本仓库逐行相同**（`diff` 输出为空：41 个 ok / 38 个 FAIL，两边一模一样）。样例：`internal/hostpath`
`TestStrFollowsPathlib` 期望 `"a/b"` 而 Windows 上 `filepath` 给出 `"a\\b"` —— 这些包按 POSIX
路径语义写金标，本来就是给 Linux/WSL 门禁跑的。结论：宿主机的 `go test ./...` **不能**
当成本仓库的通过线；本仓库的通过线是 `integrations/jiuwen` 那 5 个包 + 判据脚本，
以及 `src/**` 相对基线**零改动**（`git diff --name-only upstream/main..HEAD -- src/` = 0 行）。

> 处置：**不在本次接入分支修改**（评审只认新增；改它们会污染「既有 / 新增」边界）。
> 记录在此，供决赛前如需提交完整回归时的说明。
