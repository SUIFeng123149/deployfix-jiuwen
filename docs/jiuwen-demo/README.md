# openJiuwen DEMO 施工文档（docs/jiuwen-demo/）

> 状态：**内容核对到 v0.56.176**（首次落地 2026-11-29，v0.56.176 分叉；2026-11-29 复核过一轮）
>
> **一句话**：这是独立仓库 `deployfix-jiuwen` 的 DEMO 施工档案 —— 设计、计划、判据、四件套模板。
> 代码在 [`integrations/jiuwen/`](../../integrations/jiuwen/README.md)；本目录只有文档。

| 文档 | 讲什么 | 什么时候读 |
|---|---|---|
| [spec.md](spec.md) | 设计：架构三条硬边界、N1–N6 接口与降级、目录结构、风险与停手条件 | **动手前先读** |
| [plan.md](plan.md) | 施工计划：9 个任务、每步一条判据命令、提交点 | 执行时逐条勾 |
| [criteria.md](criteria.md) | 判据表：N1–N6 每条「怎么跑、看到什么算过」，含**当前实测状态** | 验收 / 答辩取证 |
| [技术报告.md](技术报告.md) | **技术报告成稿**（FAQ Q32 第 4 件）：N1–N6 逐项 + 实测数字 + 局限 | 评审 / 答辩 |
| [compare.md](compare.md) | 单 / 多 Agent 对照表（`verify/report.py` 生成，未跑写「未跑」） | 对照取证 |
| [report-template.md](report-template.md) | 技术报告骨架（存档：成稿已另存为 `技术报告.md`） | 参考 |
| [video-script.md](video-script.md) | 3 分钟视频分镜（FAQ Q32 第 2 件） | 录制前 |

## 当前落地状态

| 接入点 | 状态 | 证据 |
|---|---|---|
| N1 多 Agent 拆分 | **单轮数值达标，稳定性不足**（两档均为 15/18；token −25.0%；耗时 77.0s → 208.6s） | 两档 18 场景对照；四 Agent 另一次为 14/18，尚缺多轮重复样本，见 [compare.md](compare.md) |
| N2 MCP 工具互通 | **已通过** | 真机 stdio 发现 14 个工具；两条路径逐字节一致 |
| N3 沙箱下沉 | **已通过（真沙箱跑通）**：AIO 容器 `Up (healthy)` + 探针 `PASS` | `t3_executed=0`；T3 一律拒绝；沙箱不可用不退回进程内；拒绝路径 14 条用例；`sandbox_probe=PASS`（`--exec hostname` → `cca16e0ddc8a` = 容器 id，不是宿主主机名） |
| N4 长期记忆 | **真实后端的少量样本已跑**：写入 3/3、召回 2/3；无 LLM 配置时如实返回 `False` | `memory_offline=PASS`；离线夹具命中 1/3 → 2/3；后端 11 条用例，样本量仍小 |
| N5 Skill 沉淀 | **`BLOCKED`**：50 份记录为 27 deploy FAIL、22 preflight FAIL、1 无结果、0 PASS | 用户审批 + 一次性凭据已接入；第三方独立复现、成功五阶段闭环均未完成 |
| N6 可视化 + 对照 | **面板、SSE 与真实事件链通过**；不能把失败留痕表述为成功部署 | 8 条真实编排事件中 7 条 `ok=false`，桌面/390px 检查通过；真模型对照沿用 N1 的单轮样本 |

> **没跑就写没跑**：N1 / N4-a / N6-b 已于 2026-11-30 用真模型跑完，数字见 [criteria.md](criteria.md)。
> **N1 只有单轮样本**（四 Agent 档连跑两次 14/18 与 15/18），不当成稳定结论；
> N3-a（真 AgentOS 沙箱）已于 **2026-12-15 通过**，见 [criteria.md](criteria.md) 该行。
>
> **2026-12-15 更正**：早前「真沙箱启动器未随包提供」的说法**不准确**。
> `_launchers` 空是因为 `SandboxGateway()` 尚未实例化（`SandboxGatewayClient.__init__` 才触发注册）；
> 上游确实**不提供**沙箱服务本体（`launchers/` 只有 `PreDeploymentLauncher`，`launch()` 只连已在跑的服务），
> 但按上游文档用 AIO 镜像起服务后，本机已跑通，`sandbox_probe=PASS`。

## 三条规矩

1. **判据不达标就如实写**：降级档开着、数字为负，都写进 `criteria.md` 的「实测状态」列，不许改成通过。
2. **数字现算**：任何计数用 `integrations/jiuwen/verify/collect-metrics.sh`，不手抄（本项目历史上因为抄数字出过差错）。
3. **本目录的文档受 `tests/test_docs_map.py` / `test_docs_links.py` 守卫**：新增文档要带 `> 状态：` 页眉并登记进 [`docs/README.md`](../README.md)。

## 与参赛材料的关系

- 上层材料（创意 PPT / 方案说明 / 事实台账）在参赛档案目录里，**不在本仓库**，本仓库不改它。
- 赛道基线 `v0.56.146`（`6d97445`）；既有 / 新增的分界用 `git log --oneline v0.56.146..HEAD` 复核。
