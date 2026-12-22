# 归档：`engine.md` 的旧引擎运维陈述（核对版本 v0.13.0）

> 归档时间：2026-09-29 ｜ 归档来源：`docs/engine.md` ｜ 现行文档：[`docs/engine.md`](../engine.md)（+ [`docs/protocol.md`](../protocol.md)、[`docs/web-api.md`](../web-api.md)）
> 归档原因：三处已被代码事实推翻 —— ①「`/api/*` 旧面……随后废弃」：到 v0.56.75 这套面**仍是活的契约**（`internal/httpapi/wiring_test.go` 逐条钉住 `/api/meta`、`/api/templates`、`/api/ask`、`/api/sessions*` 等 40+ 条路由），不存在"逐步迁移后废弃"；② 传输矩阵把 stdio 标成「P2 主路径」、把「直连 TCP + TLS」标成「⏳ P2」——但全树没有 TLS 服务端实现（`internal/**` 里 `tls` 只出现在 TTL 变量名、错误串匹配表与"禁止 import `crypto/tls`"的装配守卫里），而 `deployfix agent --stdio` 早已落地（`internal/cli/tree.go` 的 `--stdio`）且是远程主路径，读者据此判断"哪些能用"会判错；③ `engine.json` 示例里写死 `"version":"0.13.0"`，该字段实际取自构建版本（`internal/engine/system.go`：`Version` 写进 `engine.json`）。
> 说明：本文件只作历史留档，**不再随代码更新**；判据以现行文档与代码为准。
> 整理口径：以下正文**逐字**取自整理前的 `docs/engine.md`（只去了原编号与"要点"外壳，段落文字一字未改）。

---

## 1. §3 文件布局里的 engine.json 示例（版本号是 v0.13.0 时写死的）

```
$DEPLOYFIX_HOME/engine/
├── engine.json      # {"host":"127.0.0.1","port":8988,"pid":123,"started_at":"...","version":"0.13.0","home":"..."}
├── token            # 0600，32 hex；请求头 X-DeployFix-Token
├── engine.log       # 引擎 stdout/stderr（append）
└── engine.pid       # 冗余 pid（engine.json 为准）
```

## 2. §4 安全模型里的两条 P0/P2 表述

> **开发态例外**：若 `engine/token` 文件不存在（没跑过 `engine start`，例如手工 `deployfix web` 调 UI），
> v1 面**不启用**鉴权，避免自锁。客户端壳应始终走 `engine start`（它会生成 token）。
> 非本地绑定（P2）不受此例外影响：必须带 token + TLS。

> 安全边界说明：P0 的 token 防的是"本机其他进程/浏览器页面误触"，不是网络攻击面（因为只绑本机）。
> 远程场景（P2）走 SSH 通道或 TLS + token，届时会有独立的安全章节。

原 §4 表格里被一并归档的那一行：

| 面 | 鉴权 | 说明 |
|---|---|---|
| `/api/*`（旧面） | 无（保持现状） | 本机 UI 在用；P1 客户端壳注入 token 后逐步迁移，随后废弃 |

（同表保留在现行文档里的三行：`/api/v1/health` 无鉴权、`/api/v1/*` 其余必须 `X-DeployFix-Token`、绑定地址默认 `127.0.0.1`。）

## 3. §6 传输矩阵

| 传输 | 状态 | 用途 |
|---|---|---|
| HTTP + SSE（`/api/*` 现状） | ✅ 已有 | 本机 UI |
| HTTP + `/api/v1`（JSON） | ✅ v0.13.0 | 客户端壳、自动化 |
| stdio（NDJSON JSON-RPC） | ✅ v0.13.0 | `ssh host 'deployfix agent --stdio'`（P2 主路径） |
| 直连 TCP + TLS（常驻 agent） | ⏳ P2 | 企业内网、无 SSH 场景 |
