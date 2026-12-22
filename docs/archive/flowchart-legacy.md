# 归档：`flowchart.md` 的第二张图（核对版本 v0.56.45）

> 归档时间：2026-09-29 ｜ 归档来源：`docs/flowchart.md` ｜ 现行文档：[`docs/flowchart.md`](../flowchart.md)
> 归档原因：这张图（客户端 / 远程 / 部署后管理，v0.13.0 → v0.56.45）里的**客户端壳与界面源已被代码推翻** ——
> ① 「客户端壳 `client.py`：起引擎 → pywebview，装不上就降级浏览器」：现行客户端壳是 Go 侧
> （`internal/clientshell` / `internal/nativewindow`）的三档降级链，**首选内嵌 WebView2 原生窗口**，
> 浏览器只是降级档（v0.56.56 起的界面源是 Go 侧的 `index.html`；`src/deployfix/web/static/index.html`
> 按 `D52` 冻结成保留备份）；② 「界面 index.html（单文件）」这句本身仍对（单文件 + `VIEWS`/`showView`），
> 但它指的是哪一份文件必须按上一条读；③ 图里其余节点（能力表 / 自然语言入口 / 会话 SSE / 我的项目 /
> 远程目标 / 设置 / 存储 / 更新）**各自的主题文档仍准**，活文档已换成一张与版本无关的现行概述表。
> 说明：本文件只作历史留档，**不再随代码更新**；判据以现行文档与代码为准。
> 整理口径：以下正文**逐字**取自整理前的 `docs/flowchart.md`（标题降一级，正文一字未改）。

---

## 第二张：客户端 / 远程 / 部署后管理（v0.13.0 → v0.56.45）

上面那张是"引擎怎么把一个项目部署起来"；这一张是"用户怎么用它、以及部署完还能干什么"。

```mermaid
flowchart TD
    Install(["用户拿到的东西：Setup.exe / .deb / AppImage / zip（命名标准见 client-packaging.md §2.1）"])
    Install --> Shell(["客户端壳 client.py：起引擎 → pywebview，装不上就降级浏览器，再不行打印地址"])
    Shell --> UI(["界面 index.html（单文件）：VIEWS + showView 是唯一可见性入口"])
    UI --> Cap{"能力表 /api/v1/capabilities（UI 分支的唯一依据，不按 OS 分支）"}
    Cap -->|"容器可用"| ModeC(["容器化部署"])
    Cap -->|"不可用且有本机形态"| ModeL(["自动降级 local，并写明原因（deploy-mode.md）"])
    Cap -->|"选模板之前"| EnvHint(["容器环境前置提示（container-env.md）"])

    UI --> Ask(["自然语言入口 /api/ask：先问清楚再动手（nl-entry.md）"])
    Ask --> Session(["会话 + SSE 事件流：/api/sessions/{id}/events（web-api.md）"])
    Session --> Approve(["审批 / 预算检查点：/pending 可见 + 心跳倒计时；只有命令审批阻塞"])
    Session --> Done(["mark_done → 回填登记（真实端口/URL/启动命令/日志位置）"])

    Done --> Managed(["「我的项目」/api/v1/deployed：logs / start / stop / down / restart / blockers / open（真去操作）"])
    Managed --> Purge(["删除：默认只摘登记；?purge=1 才停干净+删目录（破坏性必须显式点名）"])

    UI --> Remote(["远程目标：connections（登记+体检+凭据）→ remote deploy（编排线）→ 远端 agent"])
    Remote --> Bundle(["首次推送引擎：安装根 engine.zip / dist/artifacts/deployfix-engine-<版本>.zip"])
    UI --> Settings(["设置页三入口同 spec：/api/v1/settings · deployfix config · 界面"])
    UI --> Storage(["存储位置 /api/v1/storage：现算占用 + 数据目录可搬 + 清残留（只清 _MEI*/deployfix-*）"])
    UI --> Update(["更新通道：versions.json（zip/deb/AppImage 三形态）→ 先验后换 / 失败回滚（release.md）"])
```
