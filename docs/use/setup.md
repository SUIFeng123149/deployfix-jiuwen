# 开箱向导（`deployfix setup`）

> 状态：**内容核对到 v0.56.85**（首次落地 未标注）｜文档地图：[README.md](../README.md)
> **一句话：开箱向导 `deployfix setup` —— 把"首次必须搞定的两件事（LLM / 容器后端）+ 部署前体检"合成 3 步；CLI 与客户端壳共用同一份逻辑与 JSON。**
>
> **维护（改动时看这段）**：
> - 三步与四个开关的定义在 `src/internal/cli/tree.go` 的 `setup` 节点，命令体 `commandSetup`；逻辑在 `src/internal/setupwizard`（`RunSetup` / `LLMStep` / `ContainerStep` / `SelfcheckStep`）；
> - ⚠ `--json` 的 `next` **截断到 6 条** = `src/internal/setupwizard/setupwizard.go` 的 `NextActionLimit`；
> - ⚠ **写 key 唯一走 `src/internal/config/edit.go::SetLLMAPIKey`**（行级替换 + `config.toml.bak`，幂等短路在备份**之前**）；
> - ⚠ 界面侧硬事实：左侧「模型配置」入口 **v0.48.0 已删**（`#llmcfg` / `#llmBody` 都不存在）⇒ 那一屏的「测试连接」够不到；设置页自己的编辑器走 `GET /api/v1/llm/presets` + `POST /api/v1/llm/models`（见 [settings.md](settings.md)）；
> - 三条 v1 接口由 `src/internal/httpapi/wiring_test.go` 钉住（加/删接口会红）；§1/§4 的实测输出与 docker 版本号是**当时快照**（v0.13.1）。

## 1. 三步

```bash
deployfix setup              # 交互式（TTY）：缺 key 可粘贴写入，缺后端给出可复制命令
deployfix setup --yes        # 只读：只探测与结论，不写配置、不装任何东西（CI / 脚本）
deployfix setup --json       # 机器可读（客户端壳首启那一屏）
deployfix setup --no-selfcheck   # 跳过第 3 步（快速看前两步）
deployfix setup --backend podman # 指定要安装的容器后端（缺省用能力表推荐项）
```

| 步骤 | 判断依据 | 结论与动作 |
|---|---|---|
| **1. LLM** | `capabilities.llm`（在线 provider 是否配了 key / 本地 Ollama 是否可达） | 有在线 provider → ✔；只有 Ollama → ⚠ + 建议填 key；都没有 → ✖ + `config:llm.api_key` / `use:local-ollama` / 申请链接 |
| **2. 容器后端** | `capabilities.container`（daemon 可用性 + compose 兼容层） | 可用 → ✔（含版本与 compose）；**已装但守护进程不可达** → ⚠ + `start:<backend>`（Linux 的启动命令要提权，只附"需你手动执行"；Windows/macOS 的启动命令**只作为动作交出去** —— v0.56.85 复核：CLI 与客户端壳的装配都没传 `StepRunner`（`src/internal/setupwizard/setupwizard.go:531-533`），`deployfix setup` 自己不代起）；**完全没装** → ⚠ + 推荐后端 + **可复制**的安装命令 |
| **3. 部署前自检** | `run_selfcheck`（docker/端口/资源/镜像/工具链/文件卫生） | 汇总 `通过/警告/阻断`，列出"已自动修复"与"需人工"，✖ 时 CLI 退出码 1 |

> **可交互配图（架构图工作台）**：[图：首启向导三步与自检分支（工作流图）](../.archify/workflow-setup-wizard-20261014-150000/setup-wizard.html)
> —— 把"安装器 → 三步向导 → 自检分支 → 部署示例项目"这条北极星路径画成 standalone HTML，含跳过开关与阻断分支。

真实输出（本机 WSL，docker 已就绪、无 API key；**快照 = v0.13.1 当时**，版本号与 docker
版本不是现状）：

```
$ deployfix setup --yes --no-selfcheck
╭─ 妙手（DeployFix）开箱向导 ─ v0.13.1｜/home/suifeng/.deployfix/config.toml ─╮
⚠ 1. LLM — 只有本地 Ollama 兜底（效果弱于在线 API）；建议填一个 API key
      → config:llm.api_key
      → help:https://platform.deepseek.com/api_keys
✔ 2. 容器后端 — docker 29.7.2（compose 5.4.0）
✓ 可以开始用了：deployfix ask "把 /path/to/project 部署起来"
```

## 2. 三条产品纪律（不是"顺手写写"的注释，是有测试钉住的行为）

1. **能只读就只读**：`--yes`、`--json`、以及**非 TTY 环境**（管道/CI/客户端壳）自动进入只读模式——
   不写配置、不装东西、不起进程，只返回结论与可行动作。
2. **不做静默安装**：真的执行安装必须是「用户显式确认」**且**「该动作不需要提权」。
   含 `sudo` 的命令（如 Linux 的 `apt install docker.io`）一律**不代跑**，只打印命令——
   与本项目"sudo 被策略禁止"的边界一致；Windows 的 `winget`（可能弹 UAC）也会先确认再执行。
3. **结论来自能力表**：向导不自己 `which`/`docker info`，只读 `capabilities`（P0 冻结的契约）——
   因此 **CLI 与客户端壳的结论必然一致**，不会出现"CLI 说能用、GUI 说不能用"。
   （v0.56.85 复核：有**一处**例外 —— `src/internal/setupwizard/setupwizard.go` 的
   `ProvisioningPlan` 会用 `LookPath` 查安装配方**首 token**
   在不在 PATH 上，`StartPlan` 会查启动命令的首 token；那是"这条命令现在能不能跑"的判断，
   不是能力结论，仍不影响上面那句话。）

## 3. LLM 步骤会写配置吗？

会，但只在**交互式**且**用户真的粘贴了 key** 时：

- 写入目标：`~/.deployfix/config.toml` 里**第一个非 ollama 的 `[[llm.providers]]`** 块；
- **行级替换，保留注释与格式**（不做 TOML 全量重写，避免把用户手写的注释冲掉）；
- 原文件先备份为 `config.toml.bak`（**已存在就不覆盖**；写进去的值与原来完全相同则直接返回，
  既不写也不备份 —— v0.56.85 复核：`src/internal/config/edit.go` 的幂等短路在备份**之前**）；
- 直接回车 = 跳过，**不写任何文件**；
- 也可以完全不用它：`deployfix init` 后手动编辑，或用环境变量 `DEPLOYFIX_API_KEY`。

## 3.1 界面上也能填（v0.31.0）

首启向导的第 1 步过去只有 CLI（`deployfix setup`）—— 用户在图形界面里被卡住问过
"key 在哪填"。现在**界面里也能填**：两条路都会落在同一族**行级写入器**上（CLI 与
`POST /api/v1/llm/key` 走 `config.SetLLMAPIKey`，设置页走 `config.WriteConfigValues`），
都会先备份 `config.toml.bak`、都保留注释与格式。（v0.56.85 复核：原文写的是"都走
`config.set_llm_api_key`" —— 设置页那条走的是同一族的另一个入口，见 `src/internal/web/web.go`
的 `settings.Deps.WriteValues`。）

| 位置 | 怎么用 |
|---|---|
| 设置页「**模型供应商**」 | 看当前 provider / 模型 / 密钥来源（**只显示掩码**：首 6 + `…` + 末 4，如 `sk-abc…klmn`），粘贴新 key 保存（留空 = 不改动） |
| 首屏提示 | 没配 key 时首屏会出现一条可点的提示："还没有配置 LLM key：Agent 需要它才能干活。点这里填写 →"（点它跳设置页的「模型供应商」） |
| 右上「测试连接」 | ⚠ **v0.56.85 复核：这一档现在界面上够不到** —— 它原来是「模型配置」那一屏的按钮，**v0.48.0** 删掉那一屏（`#llmcfg` / `#llmBody` 在界面源里都已不存在）后按钮不再生成；`POST /api/v1/llm/verify` 与 `src/internal/web/llmapi.go::LLMVerify` 都还在，只是没有界面入口（等价动作 = `deployfix doctor` 的那一步）。设置页「模型供应商」的编辑器里能用的两个按钮是「供应商预设」下拉与「⟳ 拉取模型」 |

背后是这几个 v1 接口（都在**有 token 鉴权**的 `/api/v1/*` 面上 —— 写 key 是改机器状态的动作；
前三条是 v0.31.0 落地的那三个）：

| 接口 | 作用 | 纪律 |
|---|---|---|
| `GET /api/v1/llm` | 现状：provider 链 / 模型 / 密钥来源（`config`/`env`） | **只回掩码**，永不回完整 key |
| `POST /api/v1/llm/key` | 写 key（`{api_key, provider?}`） | 空/太短/带空格换行 → 400 + 人话；写入前自动备份 |
| `POST /api/v1/llm/verify` | 真发一次请求验证 | 结果里的 detail **按真值脱敏**（万一 provider 回显了 key） |
| `GET /api/v1/llm/presets` | 供应商预设表（**不联网**，表在 `src/internal/llm/presets.go`） | v0.56.85 复核：界面「模型供应商」用它渲染下拉 |
| `POST /api/v1/llm/models` | 联网取该供应商当前提供的模型（闸门后面） | v0.56.85 复核：界面那条「⟳ 拉取模型」打的 |

**页面永远不出现完整 key**：输入框 type=password、保存后立刻清空、状态只给掩码、
`/verify` 的返回再脱敏。保存后的提示是"**新会话**生效"（正在跑的会话仍用旧配置）。

> **真机复验（Windows 11，冻结产物；v0.31.0 当时的证据）**：错 token → 401；未配置 → 给下一步；
> 存**错** key → 保存成功但"测试连接"报 `HTTP 401 Authentication Fails`（证明测试真在发请求）；
> 存**真** key → `ok=True｜api｜3530ms｜回复: 'OK'`；所有响应里都没有完整 key。
> （v0.56.85 复核：当时按的是 Python 冻结产物上的「测试连接」按钮 —— 见 §3.1，那个按钮现在够不到；
> 路由 `POST /api/v1/llm/verify` 与 `src/internal/web/llmapi.go::LLMVerify` 仍在。）

## 4. 客户端壳怎么用（P1 起）

```text
① 首启探测：deployfix setup --json      → 只读，拿 steps/actions 渲染"待办清单"
② 用户点"一键安装推荐后端" → 壳调用同一个 CLI（交互式、带确认）或直接执行 actions 里的命令
③ 完成后重跑 --json 复核 → 步骤全 ✔ 即可进入主界面
```

`--json` 的形状（稳定契约，客户端只依赖这些字段；下面是一份**形状样例**，其中的版本号 /
端口 / 计数是当时的实测值）：

```json
{
  "steps": [
    {"key": "llm", "status": "warn", "title": "LLM", "detail": "…",
     "actions": ["config:llm.api_key", "help:https://…"], "applied": false, "changed": false},
    {"key": "container", "status": "ok", "title": "容器后端", "detail": "docker 29.7.2（compose 5.4.0）",
     "actions": [], "applied": false, "changed": false},
    {"key": "selfcheck", "status": "block", "title": "部署前自检", "detail": "5 通过 / 0 警告 / 1 阻断",
     "actions": ["manual:llm"], "applied": false, "changed": false,
     "extra": {"counts": {"ok": 5, "warn": 0, "block": 1}, "fixed": [], "manual": ["llm"]}}
  ],
  "config_path": "/home/u/.deployfix/config.toml",
  "blocked": true,
  "next": ["config:llm.api_key", "help:https://platform.deepseek.com/api_keys"]
}
```

`status` 取值：`ok` / `warn` / `block` / `skipped`；`applied=true` 表示本次真的改了环境
（装了东西或写了配置），客户端应据此提示"已为你完成 X"。

## 5. 为什么容器后端不在安装器里装（ADR-3）

见 [client-roadmap.md](../dev/client-roadmap.md) §8：安装器阶段静默装 Docker Desktop 会带来
**提权 + 重启**（毁掉"免管理员一键"）与**许可风险**（企业规模需订阅，代接受协议是法务问题）。
所以：安装器只装自己的东西（免管理员），容器后端在**首启向导**里"检测 → 给一条最短路径 → 用户确认"，
且优先推荐无许可限制的 Podman（`src/internal/services/container_backends.toml` 的 `licensing` 字段驱动）。

## 6. 故障排查

| 现象 | 原因 | 处理 |
|---|---|---|
| `⚠ 容器后端：xxx 已安装但守护进程不可达` | Docker Desktop 没启动 / Linux 的 docker 服务没起 | 按给出的 `start:<backend>` 动作手动起（Windows/macOS 可手动开 Docker Desktop；**v0.56.85 复核：`deployfix setup` 自己不代起**）；Linux：`sudo systemctl start docker`（需你执行） |
| `⚠ 未检测到容器后端 …` | 该平台没装任何容器运行时 | 按提示执行安装命令；Linux 上的 `sudo …` 需要你自己跑 |
| `✖ LLM — 未配置任何可用的 LLM` | 没填 key 且本机 Ollama 不可达 | 交互式重跑 `deployfix setup` 粘贴 key；或 `deployfix init` 后手改配置 |
| 向导一直显示只读模式 | stdin 不是 TTY（管道/CI/客户端壳） | 这是**有意设计**；要交互就在真终端里跑，或让客户端壳按 actions 引导 |
| 想撤销向导写的 key | 备份在 `config.toml.bak` | `cp ~/.deployfix/config.toml.bak ~/.deployfix/config.toml` |
