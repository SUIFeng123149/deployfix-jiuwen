# 归档：`container-env.md` 的"相关文件"清单（核对版本 v0.45.0）

> 归档时间：2026-09-29 ｜ 归档来源：`docs/container-env.md` ｜ 现行文档：[`docs/container-env.md`](../container-env.md)（+ [`docs/settings.md`](../settings.md)、[`docs/web-api.md`](../web-api.md)）
> 归档原因：这张清单把每一行都钉在 `src/deployfix/*.py` 上，而那份 Python 树按 `D52` 已是**保留备份**：产品侧这几件事现在分别落在 Go 侧（`internal/containerenv`、`internal/capabilities`、`internal/httpapi`、`internal/webstatic`、`internal/selfcheck`），Python 那份**还在、但不再是改动落点** —— 照这张表去改 `.py` 会改到不被发行的那棵树。
> 说明：本文件只作历史留档，**不再随代码更新**；判据以现行文档与代码为准。
> 整理口径：以下正文**逐字**取自整理前的 `docs/container-env.md` §5 —— 原文那一段**没有引言句**（标题下直接是清单），所以这里也没有引言，只有标题被降级后留下的"相关文件"四个字作为分节名。

---

相关文件

- `src/deployfix/container_env.py`：探测 + 状态 + 分层步骤（**新增**）
- `src/deployfix/preflight/selfcheck.py`：执行环境 / Docker CLI 文案按真因分层；`_start_docker` 先探测再启
- `src/deployfix/capabilities.py`：`container_env` 字段 + `capabilities_missing` 里过时文案替换
- `src/deployfix/web/app.py`：`/api/meta.container_env`、`/api/ask.container_env_warning`
- `src/deployfix/web/static/index.html`：模板卡片警示 / 确认卡警示块 / 首屏横幅
