# deployfix-check（妙手 × openJiuwen Skill）

> 状态：v1.1.0，用户审批、精确部署和真实探针已接入。

把「预检 → 部署 → 验证 → 排障 → 回归」沉淀成一个**可发布、可复用**的单元（N5）。
社区用户只要改一个项目路径就能用；它**不复制**妙手的业务逻辑，所有能力都通过 MCP 调用。

## 前提

| 条件 | 说明 |
|---|---|
| `deployfix-mcp` 可执行 | 在仓库里 `cd integrations/jiuwen && go build -o bin/deployfix-mcp ./cmd/deployfix-mcp` |
| Python 3.11 及 `ojw` 客户端 | 在 `python` 目录可执行 `python -c "import ojw.mcp_client"` |
| Docker Compose 项目 | 有 compose 文件；`verify_probe` 必须取得真实健康证据 |
| Docker Engine | Linux engine 可达。不可达时报告 `FAIL(deploy)`，不能报 PASS |
| 终端审批 | 入口先显示项目绑定的精确 Compose 文件与命令，用户输入 `yes` 后才签发 |

## 用户审批

在干净检出中先从 `integrations/jiuwen` 构建二进制；Python 客户端目录可以用
`python -m pip install --no-deps --target <隔离目录> ./python` 生成。然后设置
`OJW_SRC` 和 `SKILL_SRC` 两个绝对路径变量。Windows 上请在 Git Bash 中运行审批入口；
传入 `C:\...` 项目路径时，入口会转换为 Git Bash 可识别的 `/c/...` 路径。

```bash
OJW_SRC=/absolute/path/to/integrations/jiuwen
SKILL_SRC="$OJW_SRC/skills/deployfix-check"
bash "$SKILL_SRC/scripts/run.sh" --project /path/to/project
```

入口显示动作、项目、方法和精确 argv，并暂停等待用户输入 `yes`。确认后才生成隔离的
随机 TestOnly-Token 和一次性凭据；Skill 与 MCP 子进程都拿不到长效签名密钥。
核对信息打印到 stderr，stdout 只留编排结果。

凭据绑定项目绝对路径、compose 方法和固定 argv，有效期不超过五分钟且只能消费一次。
显式 `-f` 覆盖主 Compose 文件及受支持的 override；文件集在签发和消费时各核对一次。
命令仍需通过正常审批和沙箱，不能通过凭据绕过 T3 拒绝或沙箱故障关闭。部署、只读探针和
后续排障使用不同的 MCP 子进程，探针所处的进程不持有部署凭据。

## 期望输出

```text
[preflight] 工具面 14/14（MCP 发现）
[deploy] 已执行 docker compose up -d --build
[verify] 探针 通过（…）
[diagnose] 无需排障
[regress] 回归清单 3 条（…）
project_verdict=healthy
SKILL_RESULT=PASS
```

部署被拒绝、失败，或探针没跑/不健康时，最后一行是 `SKILL_RESULT=FAIL(<阶段>)`。

探针的 compose/dockerfile 路径本来会尝试 `up` 或构建。Skill 会打开只读探针需要的子进程
与网络闸门；任何其他写/执行动作仍需单独的引擎审批。**验证探针不消费部署凭据**，部署
凭据只能被一次精确匹配的 `exec_command` 消费。健康探针只接受明确的健康证据，后端降级
输出（例如“已交付、未验证”）同样记为失败。

## 结果口径

| 末行 | 含义 |
|---|---|
| `SKILL_RESULT=FAIL(preflight)` | 审批凭据、Python 客户端或工具面不可用 |
| `SKILL_RESULT=FAIL(deploy)` | 部署未执行、被拒绝或执行失败 |
| `SKILL_RESULT=FAIL(verify)` | 探针证明项目不健康，或探针没有执行 |
| `SKILL_RESULT=PASS` | 部署命令执行成功且探针取得健康证据 |

单测只能证明调用形状；只有带真实用户批准、可达 Docker Engine 和健康探针的一条运行日志
才算闭环实测。当前仍缺第三方机器按 README 的独立复现。

## 版本与变更

见 [`skill.yaml`](skill.yaml) 的 `version` 与 `changelog`；本 Skill 的改动走 `git log -- skills/deployfix-check`。
