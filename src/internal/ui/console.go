package ui

import (
	"errors"
	"fmt"
	"io"
	"strings"
)

// ── 底层 Console 的最小面 ────────────────────────────────────────────────────
//
// 参考实现包的是 `rich.Console`。Go 侧**不重造 Rich**（`internal/cli/rich.go` 已经有
// markup/panel/table 的等价物，而且依赖方向是 cli → ui，反向 import 就是包环）——
// 本层只负责**"文本 → 目标编码"**这一层（参考实现文件头写明：问题不在渲染方式，
// 而在目标编码 cp936 表示不了那些符号）。

// ErrMarkup 是"底层 Console 把文本里的 `[/xxx]` 当成闭合标签"那一类错误
// （参考实现里的 `rich.errors.MarkupError`）：**必须能被识别出来**，才能降级重试。
var ErrMarkup = errors.New("ui: 文本里出现了宿主 Console 的标记语法")

// ErrEOF 是"输入流已关闭"（对应 Python 的 `EOFError`）：交互式审批的**降级路**靠它。
//
// 三处必须各自表态（参考实现就是三种口径，不许统一）：
//   - 操作审批（`interactive_approver` 非 plan 档）→ 捕它，打印"输入流已关闭，按拒绝处理"、回 false；
//   - **plan 审批那一支没有捕**（参考实现里它就抛出来）⇒ Go 侧原样交回调用方；
//   - 预算点选（`interactive_budget`）也没有捕 ⇒ 同样交回调用方。
var ErrEOF = errors.New("EOF")

// Printer 是宿主 Console 的最小面（生产 = CLI / 客户端壳的实现；测试 = 记账假件）。
//
// **只有四个方法**（参考实现 `SafeConsole` 代理的 `print` / `print_json` / `input`
// 各就各位；`status()` 在本层**一个调用点都没有** ⇒ 不代理 —— 造一个没有调用点的
// 代理方法就是假判据）。
type Printer interface {
	// Print 按宿主的 markup 规则写一行（失败时若属于 markup 语法问题，必须包 `ErrMarkup`）。
	Print(markup string) error
	// PrintNoMarkup 纯文本写一行（`SafeConsole` 的降级重试走这里）。
	PrintNoMarkup(text string) error
	// PrintPanel 画一个面板（框怎么画是宿主的事；本层只给三个字段）。
	PrintPanel(panel Panel) error
	// PrintJSON 写一段 JSON 文本（`print_json`）。
	PrintJSON(data string) error
	// Input 打印提示并读一行（`console.input`）；输入流关闭 ⇒ 回 `ErrEOF`。
	Input(prompt string) (string, error)
}

// Panel 是 `Panel(renderable, title=…, border_style=…)` 的三个字段（逐字对应，
// **不含**框线/内边距这类渲染细节 —— 那些是宿主的）。
type Panel struct {
	Body        string
	Title       string
	BorderStyle string
}

// SafeConsole 是宿主 Console 的薄包装：**写出去之前先过 `safe_text`**。
type SafeConsole struct {
	deps  Deps
	inner Printer
}

// MakeConsole 构造安全 Console（对应 `console_safe.make_console`）。
//
// **`inner` 是必填**（有意差异第 2 条）：参考实现的 `Console()` 缺省会造一个真 Rich console，
// 而 Go 侧没有"本包自己造一个终端渲染器"的正当性（`internal/cli` 已有 rich 助手）。
// 缺了当场 panic 点名 —— 静默退回"什么都不打印"就是"看起来做过了"。
func MakeConsole(deps Deps, inner Printer) *SafeConsole {
	if inner == nil {
		panic("internal/ui：MakeConsole 缺 inner（宿主 Console）—— 本层不自己造终端渲染器，" +
			"由 CLI / 客户端壳注入（见 docs_section.md 的接线点表）")
	}
	return &SafeConsole{deps: deps, inner: inner}
}

// Inner 把宿主 Console 交回调用方（本层只代理四个方法，其余能力直接用它）。
func (c *SafeConsole) Inner() Printer { return c.inner }

// Print 对应 `SafeConsole.print(*objects, **kwargs)`：
//
//  1. **只有 str 参数**过 `safe_text`（非 str 由宿主 `str()` 之后再写，**不**做编码降级 ——
//     参考实现就是这么写的，金标用 `calls` 把它冻住：非 str 的那一个**不进** can_encode）；
//  2. 参数按 `sep=" "` 合并成一次写（`rich.print` 的默认分隔符）；
//  3. 底层报 `ErrMarkup`（Rich 的 `MarkupError`）⇒ **降级为纯文本重试一次** —— 真机教训
//     v0.46.0：一条日志 `Circular view path [/templates/...]` 曾把整场排障打断；
//  4. 其余错误**原样交回调用方**（参考实现是重新抛出，**绝不吞**）。
func (c *SafeConsole) Print(objects ...any) error {
	args := make([]any, 0, len(objects))
	for _, obj := range objects {
		if text, ok := obj.(string); ok {
			args = append(args, SafeText(c.deps, text, ""))
			continue
		}
		args = append(args, obj)
	}
	err := c.dispatch(args, true)
	if err == nil || !errors.Is(err, ErrMarkup) {
		return err
	}
	return c.dispatch(args, false) // markup=False 重试（纯文本）
}

// PrintJSON 对应 `SafeConsole.print_json(json_data)`：JSON 文本同样先过 `safe_text`。
func (c *SafeConsole) PrintJSON(jsonData string) error {
	return c.inner.PrintJSON(SafeText(c.deps, jsonData, ""))
}

// Input 对应 `SafeConsole.input(...)`：**纯透传**（参考实现没有在这里做符号降级）。
func (c *SafeConsole) Input(prompt string) (string, error) { return c.inner.Input(prompt) }

// dispatch 把参数折成宿主的调用形状。
//
// 参考实现里 `rich.print` 会 `str()` 每一个参数再按 `sep=" "` 合并 ⇒ 这里也合并成**一次**
// 调用（否则"打印了几次"会与参考实现不同，那是可见契约）。**Panel 与文本混在同一次 print
// 里不在本层契约**（参考实现一处都没有）⇒ 响亮报错，不猜。
func (c *SafeConsole) dispatch(args []any, markup bool) error {
	if len(args) == 1 {
		switch panel := args[0].(type) {
		case Panel:
			return c.inner.PrintPanel(panel)
		case *Panel:
			if panel != nil {
				return c.inner.PrintPanel(*panel)
			}
		}
	}
	parts := make([]string, 0, len(args))
	for _, obj := range args {
		switch obj.(type) {
		case Panel, *Panel:
			return fmt.Errorf("ui: 同一次 Print 里混了 Panel 与文本（参考实现没有这一档）")
		}
		parts = append(parts, pyStr(obj))
	}
	text := strings.Join(parts, " ")
	if markup {
		return c.inner.Print(text)
	}
	return c.inner.PrintNoMarkup(text)
}

// SafePrint 对应 `console_safe.safe_print(*objects, **kwargs)`（给不用 Rich 的入口用）。
//
// 与 `print` 的差别**只有一处**：`harden_streams()` 那一行不存在（见 `NotNeededSteps`），
// 其余逐字对齐 —— `str` 参数过 `safe_text`、其余原样 `str()`、`sep=" "`、`end="\n"`，
// 而且**逐次 write**（CPython 的 `print` 就是"逐个参数写、中间写 sep、最后写 end"
// 四次调用；写成一次 `WriteString` 会让"写了几次"这条契约当场分叉）。
// `writer` 为 nil ⇒ 走 `deps.Stdout()`。
func SafePrint(deps Deps, writer io.Writer, objects ...any) error {
	if writer == nil {
		writer = deps.Stdout()
	}
	parts := make([]string, 0, len(objects))
	for _, obj := range objects {
		if text, ok := obj.(string); ok {
			parts = append(parts, SafeText(deps, text, ""))
			continue
		}
		parts = append(parts, pyStr(obj))
	}
	for index, part := range parts {
		if index > 0 {
			if _, err := io.WriteString(writer, " "); err != nil {
				return err
			}
		}
		if _, err := io.WriteString(writer, part); err != nil {
			return err
		}
	}
	_, err := io.WriteString(writer, "\n")
	return err
}
