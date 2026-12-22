# 归档：`nl-entry.md` 的「相关文件」路径清单（核对版本 v0.56.46）

> 归档时间：2026-09-29 ｜ 归档来源：`docs/nl-entry.md` ｜ 现行文档：[`docs/nl-entry.md`](../nl-entry.md)
> 归档原因：这一节列的全是**参考实现**（`src/deployfix/**`）的路径，而 `src/**` 按 `D52` 已冻结成保留备份 ——
> 跑起来的那套是 Go 侧（`internal/intake/intent.go`、`internal/web/ask.go`、`internal/httpapi`、
> `internal/cli`、`internal/llm/prompts/system_up.txt`、`internal/webstatic/static/index.html`）。
> 留着这份清单会让读者去改一份"改了也不生效"的树；活文档已换成"现行代码 / 参考实现"的对照表。
> 说明：本文件只作历史留档，**不再随代码更新**；判据以现行文档与代码为准。
> 整理口径：以下正文**逐字**取自整理前的 `docs/nl-entry.md` §5（标题降一级，正文一字未改）。

---

## §5 相关文件

- `src/deployfix/intake/intent.py`：意图判定（四意图 + `degrade_reason`）
- `src/deployfix/intake/deploy_options.py`：路径/端口的建议、校验、渲染（**新增**）
- `src/deployfix/web/app.py`：`/api/ask` 的"问—确认—执行"三段式
- `src/deployfix/cli/main.py`：`_deploy_options_flow` + `up/ask --deploy-dir/--port`
- `src/deployfix/llm/prompts.py`：`build_context_message` 的「用户指定的部署要求」段 + 铁律 11
- `src/deployfix/web/static/index.html`：确认卡（`.confirm`）+ 降级横幅
- 测试：`tests/test_intent.py`、`tests/test_deploy_options.py`（新增）、`tests/test_web.py`、`tests/test_agent_loop.py`
