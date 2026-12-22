# 界面主题（v0.41.0）：浅色 / 深色两套，默认跟随系统

> 状态：**内容核对到 v0.56.85**（首次落地 v0.40.0）｜文档地图：[README.md](../README.md)
> **一句话：界面配色只有浅色 / 深色两套、默认跟随系统 —— 要改配色先看这里的 token 清单与四条契约。**
>
> **维护（改动时看这段）**：
> - 界面源只有一处：`src/internal/webstatic/static/index.html`；**守卫 = `tests/test_web_theme.py`**（改了配色不改守卫会红）；
> - ⚠ 数是判据：**35 个必需配色 token / 实际声明 37 个自定义属性**；对比度**白字压 `--accent` = 3.47:1**（守卫里也写这个数）——
>   主按钮必须用 `--accent-fill`，别退回 `--accent`；
> - ⚠ §4 那套一次性渲染脚本**从未入库**（配方已失效，现改成指向真守卫）；
> - 组件与壳的行为见 [client-shell.md](../release/client-shell.md)；界面调的服务端能力见 [web-api.md](../dev/web-api.md)。

## 1. 方案

界面是**单文件**（`src/internal/webstatic/static/index.html`，HTML+CSS+JS 内联；v0.56.56 起产品界面源
以 Go 那份为准 —— `D66`，参考实现那棵 `python-reference/src/deployfix/web/static/index.html`
只作保留备份），
主题靠一套 **CSS 变量** 切换：两套主题块**各 35 个必需配色 token**（`tests/test_web_theme.py::REQUIRED_TOKENS`
逐个数出来的；加上 `--mono`/`--radius` 这两个非配色变量，两个主题块**各声明 37 个**自定义属性 ——
`src/internal/webstatic/static/index.html` 的 `:root {`（第 24–63 行）与
`:root[data-theme="light"] {`（第 66–105 行）逐行数出来的）。

配色本身没变（深色暖中性 + 靛紫、浅色同源暖白），要点仍是**主色拆两个 token**：
`--accent` 只用于文字/图标/描边（≥3:1），按钮底色单独用 `--accent-fill`（配白字 ≥4.5:1）——
不拆的话白字压在亮主色 `--accent`（深色 `#7c7cf5`）上只有 **3.47:1**（不达 AA；
`tests/test_web_theme.py:197/223` 记的就是这个数）。

> 旧内容（"共 34 个 token"那份方案表、v0.41.0 补账、Edge 逐像素实测、改造量评估）
> 已归档：[archive/ui-theme-legacy.md](../archive/ui-theme-legacy.md)。

## 2. 怎么切

| 方式 | 行为 |
|---|---|
| 默认 | **跟随系统**（`prefers-color-scheme`，WebView2 支持） |
| 顶栏 `☾ 深色` / `☀ 浅色` 按钮 | 点一下即**固定**你的选择并记住（`localStorage`） |
| 想重新跟随系统 | 清除站点数据里的 `deployfix-theme`（或换新配置目录） |

首屏引导脚本放在 `<head>` 里、**先于渲染**执行 —— 否则会先闪一下深色再跳浅色。
`color-scheme: dark|light` 一并给上，滚动条与原生控件跟着走。

## 3. 契约（改界面时别踩）

1. **组件里不许写颜色**：所有配色决策都落在两套主题块的 token 上。
   测试会扫 CSS，发现主题块之外的颜色字面量就失败（`transparent` 除外）；
2. **两套主题的 token 集合必须一致**：少一个，那个组件在另一模式里就裸奔；
3. **对比度逐对达标**（正文/按钮文字 ≥4.5:1，图标/大字/状态色 ≥3:1），
   测试直接按 WCAG 公式算，不靠眼睛；
4. 切换机制必须"接着"：首屏引导 + 按钮 + `applyTheme/toggleTheme` + 跟随系统监听。

以上四条都在 `tests/test_web_theme.py` 里，改界面时它会当场拦住 —— v0.56.56 起那份守卫读的是
`src/internal/webstatic/static/index.html`（`D66`，守卫里就是那行 `UI = … / "src" / "internal" /
"webstatic" / "static" / "index.html"`）。

（v0.56.85 复核：① 的扫法在 `tests/test_web_theme.py:87-98`（`COLOR_RE` 定义在 `:23`、
`ALLOWED_WORDS` 在 `:21`，`transparent` / `currentcolor` / `inherit` 放行）；
② 在 `:103-109`（`set(dark) == set(light)` + `REQUIRED_TOKENS` 齐全）；③ 在 `:145-159`（声明配对）
与 `:193-216`（**扫 CSS 实际用到的组合**，`:215` 断言 `checked >= 15`）；④ 在 `:112-121`（首屏引导
在 `<title>` 之前、`themeBtn`/`toggleTheme()`、`localStorage.setItem('deployfix-theme'`、
`prefers-color-scheme: light` 四个锚点）与 `:219-226`（主按钮 / 发送按钮必须用 fill token）。）

## 4. 历史留档

> v0.41.0 的 Edge 逐像素实测与"改造量"评估已归档：[archive/ui-theme-legacy.md](../archive/ui-theme-legacy.md)。

> ⚠ 那一节里写的**重跑配方已失效**（2026-09-29 复核轮订正）：原文说照
> `_scratch/render_prep.py` → `_scratch/render_shots.ps1` → `_scratch/render_theme_analyze.py`
> 重跑一遍（渲染目标换成 Go 那份界面源）—— 但**那套一次性渲染脚本从来没入库**：
> 这**四个**文件名（含 `_scratch/theme_schemes.py`）在整个仓库的历史里**一次都没出现过**
> （`git log --all -- <这四个路径>` 命中 0 条），工作区里也找不到
> （`_scratch/` 根与 `_scratch/archive/**` 都扫过）⇒ 没有可执行落点，
> **谁也没法照着它复核主题**。

**要复核主题（现在的正确做法）**：

```bash
pytest tests/test_web_theme.py      # 本机在 WSL 里跑；走沙盒就是 bash _scratch/ext4.sh pytest …
```

这份守卫就是主题的判据面，三件事都替你看：**token 必需集**（`REQUIRED_TOKENS` 35 个 +
两套集合必须一致）、**对比度阈值**（声明配对 + 从 CSS 里扫出真用到的组合，逐对按 WCAG 算）、
**四条契约**（不许写死颜色 / 集合一致 / 对比度 / 切换机制"接着"；
逐条行号见 §3 末尾的括注）。
要**人肉**复核配色本身，就打开界面源 `src/internal/webstatic/static/index.html`，
在 `:root {`（第 24–63 行）与 `:root[data-theme="light"] {`（第 66–105 行）两个块里
**量自定义属性**（各 37 个），再拿它们的实际十六进制值代进 WCAG 公式。

