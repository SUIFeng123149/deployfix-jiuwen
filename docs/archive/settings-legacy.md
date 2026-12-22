# 归档：`settings.md` 的 v0.43.0 现场记录与旧事实（核对版本 v0.56.46）

> 归档时间：2026-09-29 ｜ 归档来源：`docs/settings.md` ｜ 现行文档：[`docs/settings.md`](../settings.md)
> 归档原因：**三处** ——
> ① §4「真机验收」整段是 v0.43.0 那一次运行的现场记录，而且它自己就**自相矛盾**：
> 现场打印「**28 项 / 5 组**」，而 §2 标题写的是「29 项，五组」；两个数都过期了 ——
> 参考实现的 spec 现在是 **34 个可改项、5 组**（`src/deployfix/settings.py` 的 `GROUPS`），
> 跑起来的那套还有 1 个 Go-only 组（`internal/settings/overlay.go`：`client.close_action`，v0.56.65）
> ⇒ 产品里是 35 项、6 组；
> ② §2.1 末尾那段"v0.56.43 用**裸 `fetch`** 写三处 → 必然 401 → 按钮全部无效"的经过（活文档只留守卫与结论）；
> ③ 文首「**v0.43.0 之前的事实**」（"设置页还不存在"的起点描述）。
> 说明：本文件只作历史留档，**不再随代码更新**；判据以现行文档与代码为准。
> 整理口径：以下正文**逐字**取自整理前的 `docs/settings.md`（标题字号降一级、编号改成归档文件里的顺序，
> 正文一字未改）。

---

## 1. v0.43.0 之前的事实

**v0.43.0 之前的事实**：客户端左侧只有 5 个入口（自然语言 / 环境自检 / 组件模板 / 远程目标 /
模型配置），其中"模型配置"**只能填 key**（写进第一个非 ollama 的 provider）；provider 名称、
base_url、模型名、优先级都不能改，也不能增删 provider；`deployfix config` **只能看不能改**；
`config.py` 里 13 个段的配置全部只能手改 TOML。

## 2. §2.1 末尾那段（存储位置卡片上的三个开关曾经是裸 fetch）

- **卡片上的三个开关是带 token 调的**（v0.56.46 修的真 bug）：界面里「打开目录」走
  `v1("/open-folder")`、「搬到别的盘…」/「只改位置（不搬）」走 `v1("/pick-folder")` ——
  `/api/v1/*` 除 health 外都要 `X-DeployFix-Token`，v0.56.43 用**裸 `fetch`** 写这三处
  → 必然 401 → 用户看到的就是「存储位置下面的按钮全部无效」。现在有一条**整文件扫描**的
  守卫（`tests/test_ui_views.py::test_no_bare_fetch_on_v1_api_anywhere`）挡住新写的裸 fetch。

## 3. §4 真机验收（Windows + 真 LLM 配置，写的是临时 HOME 里的副本，不动用户真实配置）

```
1) GET /api/v1/settings：HTTP 200｜28 项 / 5 组｜未回显完整 key
2) PATCH 三项（timeout=333 / auto_pull=false / 模型名 deepseek-reasoner）：
   changed = ['llm.timeout_s', 'selfcheck.auto_pull', 'llm.providers']
   配置文件已更新 ✓｜注释仍保留 ✓｜备份已生成 ✓｜密钥没被空值覆盖 ✓
3) 改动真的生效（引擎行为随之变化）：回读 timeout=333、auto_pull=false；
   再对模板工程跑自检 → images 检查变 [warn]「未拉取：['redis:7-alpine']」
   （auto_pull 关掉后**不再尝试拉镜像**）
4) 坏输入：未知路径 / 超范围 / 空供应商 → 400 + 人话
5) 真实浏览器渲染：深链 ?token=…#settings → Edge 无头截图，逐像素确认设置页主题 token
   （--panel / --inset / --accent-fill / --accent-text 都在，不是白板）
```

回归：`tests/test_settings.py`（18：写配置内核 / spec / 校验 / 供应商与密钥）+
`tests/test_web_settings_api.py`（13：鉴权 / GET / PATCH / 密钥不回显 / 失败不落盘 / meta 入口 /
前端接线 / CLI list·get·set）。
