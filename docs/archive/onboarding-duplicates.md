# 归档：`onboarding.md` 的重复内容

> 归档时间：2026-09-29 ｜ 来源：docs/onboarding.md ｜ 原因：与第 §9 条重复
> 状态：**内容核对到 v0.56.48**（首次落地 未标注）｜文档地图：[../README.md](../README.md)

本文件**只存** `onboarding.md` 里被搬走的重复段落，**逐字照搬、一个字没改**（只有下面的小标题是排版时加的）。
活文档里原位置留了一行指引。归档**不是**废弃：要引用这段话时以 `onboarding.md` §9 那份为准（更全）。

---

## 1. `typer.prompt` 在非交互 stdin 下的异常口径（原 §5.11，2026-09-29 搬走）

**活文档位置**：`onboarding.md` §5.11 自然语言入口（v0.9.0）
**重复的那一份**：`onboarding.md` §9「已知坑」表里 `typer.prompt` 的 EOF 不是 `EOFError` 那一行（保留）
**为什么搬**：同一件事在 §5.11 与 §9 各写一遍，§9 那份更全（多写了 rich 的 `Confirm.ask` 仍抛 `EOFError`、
两者别混），所以留 §9、把这句搬来这里。

**原文（逐字）**：

项目定位优先级：`--project` > 自然语言提取 > 交互询问。**非交互 stdin 下 `typer.prompt` 抛的是
vendored click 的 `typer.Abort`（不是 `EOFError`）**，两者都要接，否则只打印 "Aborted." 而看不到提示。
