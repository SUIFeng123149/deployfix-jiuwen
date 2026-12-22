// Package ui 是**终端用户看到的那些字**：`src/deployfix/ui/` 三个模块
// （`console_safe.py` 167 行 / `render.py` 152 行 / `approve.py` 129 行 + `__init__.py` 7 行
// = **455 行**）→ 本包。
//
// 这一层**不是"界面"，是证据的最后一道防线**（参考实现文件头的两条真机事故）：
//
//   - **v0.24.0 中文 Windows**：`stdout` 编码是 cp936(GBK)，`✓` 不在 GBK 里 ⇒ Rich 写控制台抛
//     `UnicodeEncodeError`，**整个命令崩掉**（不是显示成问号，是失败）。治法 = 按**目标编码能不能
//     表示**决定用符号还是 ASCII 替代（`✓`→`OK`、`⚠`→`!`、`→`→`->`），并给全量兜底。
//   - **v0.46.0**：日志里 `Circular view path [/templates/default/pc/message]` 被 Rich 当成闭合
//     标签 ⇒ `MarkupError` ⇒ 读线程被干掉、整场会话判为"内部错误"。治法 = 一切来自工具输出/日志/
//     模型文本的内容**先 escape**，并且打印失败**降级为纯文本重试**，绝不吃掉证据。
//
// ── 判据面（三条，逐条有金标）────────────────────────────────────────────────
//
//	| 判据 | 参考实现 | 冻住的是 |
//	|---|---|---|
//	| 符号降级链 | `target_encoding` / `can_encode` / `safe_text` | 三档：**能编码 → 原样**、**区域编码（cp936/cp1252）→ 只换不可表示的符号**、**编解码器不可用 / 真不可解码 → 逐字符 `?`**；`getattr(stream,"encoding","") or "utf-8"` 的**空档**（重定向 / 非 TTY） |
//	| 渲染文本 | `render.make_renderers` / `render_report` / `verdict_title` / `_usage_text` / `replay_transcript` | 逐条交给 Console 的**markup 原文**（不是 Rich 画出来的框）、`escape` 的**位置与次序**、**按码点**的截断（`[-220:]` / `[-500:]` / `[:100]`）、空数据档、`None` 档（Python 的 `str(None)`） |
//	| 审批问答 | `approve.interactive_approver` / `yes_approver` / `_budget_line` / `interactive_budget` / `yes_budget` | 每一问的**提示语 / choices / 默认值**、三条降级路（EOF → 拒绝 / 危险命令的非法输入 → 重问 / `d` → 重展示）、`--yes` 不自动放行 T3 |
//
// ── 有意差异（逐条写理由，Go 侧按这些口径实现）─────────────────────────────────
//
//  1. **`harden_streams` 不迁**（不是欠账、也不许造空壳）：它把 CPython 文本流的**编码错误策略**
//     设成 `errors="replace"`。Go 的 `os.Stdout` 直接写字节，**没有"可重配的错误策略"这个对象**
//     ⇒ 等价实现只能是一条空步骤（"看起来做过了"的假账）。见 `NotNeededSteps()`。
//     **它的判据没丢**：符号降级那一半落在 `SafeText` / `CanEncode` / `TargetEncoding`。
//  2. **`SafeConsole.__getattr__` 属性透传没有对位**：Python 把未知属性转给底层 `rich.Console`
//     （保持 Rich 其它能力可用）。Go 没有动态属性转派 ⇒ 显式列出被代理的四个方法
//     （`Print` / `PrintNoMarkup` / `PrintPanel` / `PrintJSON` / `Input`），其余能力由调用方
//     直接持有 `Printer`。**`status()` 一个调用点都没有** ⇒ 不代理（造一个没有调用点的代理
//     方法 = 假判据）。
//  3. **`console.input` 的 EOF 只有一处被处理**：`interactive_approver` 捕 `EOFError` → 按拒绝；
//     `interactive_budget` **没捕**（参考实现会抛出来）。Go 侧逐字对齐：前者回 `false`，
//     后者把 error 交回调用方（金标里两侧都是"响亮"，掩码成 `<EXC>`）。
//  4. **平台分支用 build tag 分文件**（同 `internal/winhost`）：`target_encoding` 在 Python 里是
//     `stream.encoding` 一个属性，Go 里没有任何对象可读 ⇒ 由平台事实算出来
//     （Windows = 控制台代码页 / ANSI 代码页；POSIX = locale charset）。**它的真伪由真机验收
//     `acceptance/54` 在 Windows 原生上自报**（Linux 侧自报 SKIP）—— 金标冻的是**注入面**
//     （假 `TargetEncoding` / 假 `CanEncode` 喂 cp936 / utf-8 / 不存在的编解码器三档）。
//  5. **`str()` 的"值 → 文本"档位**（`pyStr`）：本包自带一份（`internal/pyvalue.go`），
//     与 `internal/store/pystr.go` 同一口径 —— 全仓库有十几处同名实现（`DECISIONS` D36 的
//     待收敛清单），本层不 import `internal/cli`（依赖方向是 cli → ui，反向就是包环）。
//
// ── 闸门账：本层**一道闸门都不新增**（见 `_scratch/round_p4_8/docs_section.md`）─────────
//
// 先数原语（第 176 / 193 条）：**起子进程 0 / 写盘 0 / 出网 0 / 改注册表 0 / 提权 0**。
// 本层全部的"副作用"只有两样：① 往**调用方给的** `io.Writer` 写字（没有路径、不建文件、
// 不动机器状态）；② 一次回放节奏的 `Sleep`。两者都不是"危险原语"⇒ **造闸门就是记假账**。
// 机械证据（`assembly_test.go` + `acceptance/54` ②）：全包源码里 `DEPLOYFIX_` 字面量 **0 处**。
package ui

import (
	"io"
	"strconv"
	"strings"

	"deployfix/src/internal/pyjson"
)

// DangerConfirmText 是 T3 危险操作的**二道闸魔法词**（`approve.DANGER_CONFIRM_TEXT`）：
// `--yes` 不许静默绕过它（`yes_approver` 对危险操作一律拒绝）。
const DangerConfirmText = "danger"

// SymbolPair 是一对"符号 → ASCII 替代"。
type SymbolPair struct {
	Symbol   string
	Fallback string
}

// SymbolFallback 是"常见符号 → ASCII 替代"表（**顺序是契约**：Python 的 dict 保序，
// 逐个符号问 `can_encode` 之后替换 —— 顺序错了或漏一项都是漂移）。
//
// 只在目标编码**无法表示该符号**时启用：UTF-8 环境下输出完全不变，GBK 环境下依然是人能读的字
// （`?` 看不出是"成功"还是"失败"，所以不做全量音译）。
var SymbolFallback = []SymbolPair{
	{"✓", "OK"},
	{"✔", "OK"},
	{"✗", "x"},
	{"✘", "x"},
	{"⚠", "!"},
	{"→", "->"},
	{"←", "<-"},
	{"·", "-"},
	{"…", "..."},
	{"—", "-"},
	{"≈", "~"},
	{"≤", "<="},
	{"≥", ">="},
	{"🩺", "[*]"},
	{"📦", "[T]"},
	{"🖧", "[R]"},
	{"✦", "*"},
	{"•", "*"},
}

// VerdictRule 是"判定标签 → 面板标题"的一档。
type VerdictRule struct {
	Tag   string
	Title string
}

// VerdictTitles 是四选一判定标签 → 面板标题（顺序是契约：先命中先赢）。
var VerdictTitles = []VerdictRule{
	{"健康无异常", "✅ 仓库健康 — 无需修复"},
	{"无法复现", "⚠ 无法复现 — 需要补充环境/信息"},
	{"有故障未修复", "✗ 有故障未修复 — 需人工排查"},
	{"有进展未完成", "⚠ 有进展未完成 — 可 resume 续诊"},
}

// UnreproKeywords 是模型 `mark_stuck` 自述（无标签段）里的"无法复现"同义表达。
var UnreproKeywords = []string{
	"无法复现", "无法部署", "无法验证", "无法创建",
	"无集群", "缺少集群", "缺少 k8s",
}

// TierBadge 是 T0–T3 的级别徽章（`approve.interactive_approver` 的字典）。
//
// 不在表里的 tier（例如 7）走 `f"T{req.tier}"` —— **默认值那一档也是契约**（第 223 条）。
var TierBadge = []struct {
	Tier  int
	Badge string
}{
	{0, "T0 只读"},
	{1, "T1 项目内"},
	{2, "T2 系统级"},
	{3, "T3 危险"},
}

// Deps 是这一层的**注入面**：每一项都是"读机器 / 写机器 / 等时间"的一道缝，
// 生产装配在 `System()`，逐项点名在 `Require()`。
//
// **为什么只有 5 项**：参考实现这一层碰机器的地方只有这些 —— `sys.stdout.encoding`
// （`target_encoding`）、编解码器可得性（`can_encode`）、`Path.read_text`（`replay_transcript`）、
// `time.sleep`（回放节奏）、`print` 的落点（`safe_print`）。**多一项都要有调用点**：
// 第 176 / 193 条 —— 没有原语挂着的"注入点/闸门"都是假账。
type Deps struct {
	// TargetEncoding 是"这条输出流的编码"（参考实现的 `target_encoding`）。
	// 生产实现按平台给：Windows = 控制台输出代码页 / ANSI 代码页；POSIX = locale charset。
	// 拿不到 → 回 `""`（语义 = Python 的 `getattr(stream,"encoding","")`，调用方兜 `utf-8`）。
	TargetEncoding func(stream string) string
	// CanEncode 是"目标编码能不能表示这段文本"（参考实现的 `can_encode`）：
	// **名字不认识**（编解码器不可用 / LookupError）⇒ `false`，连纯 ASCII 也是 `false`。
	CanEncode func(text string, encoding string) bool
	// ReadFile 读会话目录里的 `transcript.jsonl`（参考实现的 `Path.read_text(encoding="utf-8",
	// errors="replace")`）；文件不存在 ⇒ 回 `fs.ErrNotExist`（调用方折"没有回放轨迹"）。
	ReadFile func(path string) ([]byte, error)
	// Sleep 是回放节奏（参考实现的 `time.sleep(0.15)`；`fast=true` 时一次都不调）。
	Sleep func(seconds float64)
	// Stdout 是进程的标准输出（`safe_print` / `make_console()` 的缺省落点）。
	Stdout func() io.Writer
}

// InjectionPointCount 是注入点个数（装配守卫与它逐项对账；`reflect` 那条锚在 `assembly_test.go`）。
const InjectionPointCount = 5

// Require 逐项点名缺的注入点（**缺一个 = 那一步悄悄不做，而调用方以为做了**）。
func (d Deps) Require() {
	missing := make([]string, 0, InjectionPointCount)
	if d.TargetEncoding == nil {
		missing = append(missing, "TargetEncoding")
	}
	if d.CanEncode == nil {
		missing = append(missing, "CanEncode")
	}
	if d.ReadFile == nil {
		missing = append(missing, "ReadFile")
	}
	if d.Sleep == nil {
		missing = append(missing, "Sleep")
	}
	if d.Stdout == nil {
		missing = append(missing, "Stdout")
	}
	if len(missing) > 0 {
		panic("internal/ui：生产装配缺注入点 " + strings.Join(missing, "、") +
			"（缺一项 = 那一步悄悄不做，而调用方以为做了）")
	}
}

// NotNeeded 是一条"参考实现里有、Go 版根本不存在"的步骤（**不是欠账，也不许造空壳**）。
type NotNeeded struct {
	// Function 是参考实现里的函数名（**逐字**，便于在 Python 侧搜到）。
	Function string
	// Why 是"为什么 Go 版不需要它"，以及"它的判据落在哪"。
	Why string
}

// NotNeededSteps 是"Go 版不需要"那张表（与 `internal/install/win` 的 `NotNeededModules`
// 同一条口径：`harden_streams` 的 Go 版不是"还没做"，而是"没有那个对象可做"）。
//
// **这张表非空本身是判据**：有人把 `harden_streams` 造成空壳步骤，或把这条理由删掉，
// `assembly_test.go` 与 `acceptance/54` ② 都会红。
func NotNeededSteps() []NotNeeded {
	return []NotNeeded{{
		Function: "ui.console_safe.harden_streams（`win_setup.main` / `release.main` / " +
			"`installer.main` 的第一行）",
		Why: "它把 CPython 文本流的**编码错误策略**设成 `errors=\"replace\"`（不可编码字符降级成 " +
			"`?` 而不抛）。Go 的 `os.Stdout` **直接写字节**，没有\"可重配的错误策略\"这个对象 " +
			"⇒ 造一条等价的空步骤就是\"看起来做过了\"的假账（`internal/install/win/notmigrated.go` " +
			"的 `NotNeededModules` 已按同一条口径登记）。**它的判据一个字没丢**：符号降级那一半" +
			"（不可表示 → 符号表替代 → 逐字符 `?`）就是本包的 `TargetEncoding` / `CanEncode` / " +
			"`SafeText`，三档由金标域 `ui` 的 `console_cases` 与真机验收 `acceptance/54` ③/④ " +
			"逐档喂真值（utf-8 / cp936 / 不存在的编解码器）。",
	}}
}

// NotNeededIsEmpty 让"这张表没被清空"可断言（清空 = 有人删了"为什么不需要"的理由）。
func NotNeededIsEmpty() bool { return len(NotNeededSteps()) == 0 }

// ── 常量表（金标 `constants` 用例逐项对账）─────────────────────────────────────

// Constants 把这一层**会被用户看见的口径常量**折成保序对象（缺一项就是一处漂移入口）。
//
// 数字类阈值（`[-220:]` / `[-500:]` / `[:100]` / `0.15s`）**不在这里**：它们由行为用例
// 逐档喂边界输入来冻（冻"算出来的那一刀"比冻数字更结实）。
func Constants() *pyjson.Object {
	symbols := make([]any, 0, len(SymbolFallback))
	for _, pair := range SymbolFallback {
		symbols = append(symbols, []any{pair.Symbol, pair.Fallback})
	}
	verdicts := make([]any, 0, len(VerdictTitles))
	for _, item := range VerdictTitles {
		verdicts = append(verdicts, []any{item.Tag, item.Title})
	}
	keywords := make([]any, 0, len(UnreproKeywords))
	for _, word := range UnreproKeywords {
		keywords = append(keywords, word)
	}
	badges := pyjson.NewObject()
	for _, item := range TierBadge {
		badges.Set(strconv.Itoa(item.Tier), item.Badge)
	}
	return pyjson.NewObjectFrom(
		pyjson.F("danger_confirm_text", DangerConfirmText),
		pyjson.F("symbol_fallback", symbols),
		pyjson.F("verdict_titles", verdicts),
		pyjson.F("unrepro_keywords", keywords),
		pyjson.F("tier_badges", badges),
	)
}
