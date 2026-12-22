# `up demo`：不装 Docker、不用准备项目，先看它能不能干活

> 状态：**内容核对到 v0.56.158**（首次落地 v0.56.156）。命令面只认 `src/internal/cli/tree.go` 的 `up` 节点；
> 样例由 `src/internal/demo` 嵌入（`//go:embed samples/mini-api`）。

这条命令解决一个很难开口的问题：**这东西到底能不能自己把一件事干完？**

给一个真实项目之前，先让它修一个我们故意写坏的小项目 —— 你只需要敲一行。

## 1. 一行命令

```bash
DeployFix.exe up demo
```

- `demo` 是个**魔法位置参数**：路径真的存在就按路径处理；不是路径、且正好等于 `demo`，才用内置样例。
  所以 `up ./demo`（你自己那块目录）永远不会被它抢走。
- 样例落盘位置：`<数据目录>/demo/mini-api`（默认 `~/.deployfix/demo/mini-api`）。
  **幂等、绝不覆盖**：你已经修过的那份，第二次 `up demo` 不会被冲掉。
- 样例**故意写坏**：`app.py` 里 `class Handler(SimpleHTTPRequestHandler)` 只 import 了 `BaseHTTPRequestHandler`
  ⇒ 一启动就 `NameError`。修法不唯一（补 import 或换基类都行），所以它不是"猜谜"。

## 2. 它应该自己走完这几步（不看你的脸色）

| 阶段 | 你会看到什么 |
|---|---|
| 接入 | `内置样例已就绪：<路径>` + 项目画像（部署方式 `script`、启动 `sh start.sh`） |
| 自检 | `✔ 6 通过 / ⚠ 0 警告 / ✖ 0 阻断`（**不需要 Docker**，这条样例是脚本形态） |
| 排障 | 它自己跑 `sh start.sh`、拿到 `NameError` 的 traceback、定位到第 11 行 |
| 修复 | `fs_patch` 把基类改对（一次审批；T1 写盘要你放行） |
| 执行 | 后台启动 → `wait_service_ready` 等到 `端口 127.0.0.1:18099 OPEN ✓` |
| 验收 | `http_probe` → `200` + body `mini-api ok` ⇒ `VERIFIED` → `SUCCESS` → 沉淀案例 |

实测（2026-10-27，v0.56.156，WSL Ubuntu-22.04）：**44 秒**跑完全程，16 次工具调用、17 次迭代、109.4k tokens。

## 3. 三个前提（否则它会停在自检那一步，而且会告诉你为什么）

1. **LLM 配好**：`~/.deployfix/config.toml` 里 `[llm] api_key`（或 `DEPLOYFIX_API_KEY`）。
   没配 → 自检 `✖ LLM 就绪`，它会如实说缺什么，不会假装在干活。
2. **`python3` 在 PATH 里**（样例只依赖标准库）。
3. **终端是交互式的**（pty / 真终端）。管道、CI、验收脚本里闸门保持关闭，
   这是有意的：见 `DECISIONS` **D108** —— 人敲的那一次才算同意。

## 4. 什么时候**不要**用它

- 想验证 Docker / compose / k8s 那条线 —— 这条样例是**脚本形态**，它连 Docker 都不问。
  容器形态的样例仍在 `examples/failing-compose`，但那需要本机 Docker 可用（本机 WSL 目前没开集成）。
- 想跑评测集 —— 那是 `deployfix eval`（18 个场景，真 Docker + 占端口，闸门默认关）。

## 5. 跑完之后

- 收尾会多一段**收尾体检**（v0.56.158）：它把这个项目的体检清单写成 `deployfix-check.yml`，然后照清单再验一遍 ——
  看到 `✓ 检查通过` 和 `以后随时自查：deployfix check <路径>`，就说明**部署完那一刻它还是好的**。
  过几天想确认没坏，敲那一行就行；体检没过时它会以非 0 退出（不会把「部署完就跑挂」报成成功）。
- 样例目录留着随便改；想重来就删掉 `~/.deployfix/demo/mini-api` 再 `up demo`。
- 它会把这次修复**沉淀成案例**（`📦 已沉淀案例 <id>`），下次同类问题走知识库而不是重新想。
- 想看完整事件流：`~/.deployfix/sessions/<id>/`（日志与轨迹），或 `deployfix web` 里点这条会话。
