# openJiuwen DEMO 文档

> 状态：**内容核对到 v0.56.176**（首次落地 2026-11-29；2026-12-22 按公开 DEMO 快照复核）
>
> 代码在 [`integrations/jiuwen/`](../../integrations/jiuwen/README.md)。
> 源码公开不等于 N5 已通过；结果以 [criteria.md](criteria.md) 的实测状态为准。

| 文档 | 用途 |
|---|---|---|
| [spec.md](spec.md) | 架构边界、N1-N6 设计、风险与停手条件 |
| [plan.md](plan.md) | 施工任务、提交点与验收顺序 |
| [criteria.md](criteria.md) | 可以重跑的判据、期望输出与实测状态 |
| [openjiuwen-usage.md](openjiuwen-usage.md) | openJiuwen 各能力在源码中的调用点 |
| [技术报告.md](技术报告.md) | N1-N6 结果、实测数字与已知限制 |
| [compare.md](compare.md) | 单 Agent 与多 Agent 的真实评测对照 |
| [evidence/README.md](evidence/README.md) | 面板截图、真实事件流和证据解释 |
| [report-template.md](report-template.md) | 技术报告存档模板 |
| [video-script.md](video-script.md) | 视频分镜草稿 |
| [答辩PPT大纲.md](答辩PPT大纲.md) | 答辩材料提纲 |

## 当前落地状态

| 接入点 | 状态 | 证据 |
|---|---|---|
| N1 多 Agent | 单轮数值达标，稳定性不足 | 两档均 15/18；token -25.0%；四 Agent 另一次 14/18 |
| N2 MCP | **通过** | 14 个业务工具；两条调用路径结果一致 |
| N3 沙箱 | **通过** | AIO 真往返；不可用时拒绝；T3 执行数为 0 |
| N4 长期记忆 | 少量真实后端样本通过 | 写入 3/3，召回 2/3；SQLite 离线降级通过 |
| N5 Skill | **BLOCKED** | 50 份运行记录 0 PASS，尚无第三方成功复现 |
| N6 可视化与对照 | 面板和事件链通过 | 8 条真实事件中 7 条失败；截图检查通过 |

> **没跑就写没跑**：N1 / N4-a / N6-b 已于 2026-11-30 用真模型跑完，数字见 [criteria.md](criteria.md)。
> **N1 只有单轮样本**（四 Agent 档连跑两次 14/18 与 15/18），不当成稳定结论；
> N3-a（真 AgentOS 沙箱）已于 **2026-12-15 通过**，见 [criteria.md](criteria.md) 该行。
>
> **2026-12-15 更正**：早前「真沙箱启动器未随包提供」的说法**不准确**。
> `_launchers` 空是因为 `SandboxGateway()` 尚未实例化（`SandboxGatewayClient.__init__` 才触发注册）；
> 上游确实**不提供**沙箱服务本体（`launchers/` 只有 `PreDeploymentLauncher`，`launch()` 只连已在跑的服务），
> 但按上游文档用 AIO 镜像起服务后，本机已跑通，`sandbox_probe=PASS`。

## 判据原则

1. **没跑写没跑**：`SKIP`、`BLOCKED`、`FAIL` 都不改写成 `PASS`。
2. **数字现算**：不要从设计稿或 PPT 抄统计数，以实测日志和判据脚本为准。
3. **证据可定位**：命令、输入、输出与限制分别留在本目录的文档和 `evidence/` 中。
4. **区分接入与闭环**：工具可调用、事件可显示，不等于一次第三方部署成功。

## 快照说明

本公开快照保留运行所需的 Go 源码、`integrations/jiuwen/` 和 DEMO 文档，不包含
历史 `tests/` 测试、Python 参考实现、`src/acceptance/` 验收程序或
`src/testdata/golden/` 跨语言金标数据。赛道融合基线 `v0.56.146`（`6d97445`）
是当年的集成起点；公开快照不提供该历史标签。

一键判据入口：

```bash
cd integrations/jiuwen
bash run.sh criteria
```

判据中的 `SKIP` 表示缺少外部前置，不能视为通过。
