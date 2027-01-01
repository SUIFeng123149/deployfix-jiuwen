package ui

import (
	"errors"
	"fmt"
	"io"
	"strings"
)

var ErrMarkup = errors.New("ui: 文本里出现了宿主 Console 的标记语法")

var ErrEOF = errors.New("EOF")

type Printer interface {
	// Print 按宿主的 markup 规则写一行（失败时若属于 markup 语法问题，必须包 `ErrMarkup`）。
	Print(markup string) error
	// PrintNoMarkup 纯文本写一行（`SafeConsole` 的降级重试走这里）。
	PrintNoMarkup(text string) error
	// PrintPanel 画一个面板（框怎么画是宿主的事；本层只给三个字段）。
	PrintPanel(panel Panel) error
	// PrintJSON 写一段 JSON 文本（`print_json`）。
	PrintJSON(data string) error
	Input(prompt string) (string, error)
}

type Panel struct {
	Body        string
	Title       string
	BorderStyle string
}

type SafeConsole struct {
	deps  Deps
	inner Printer
}

func MakeConsole(deps Deps, inner Printer) *SafeConsole {
	if inner == nil {
		panic("internal/ui：MakeConsole 缺 inner（宿主 Console）—— 本层不自己造终端渲染器，" +
			"由 CLI / 客户端壳注入（见 docs_section.md 的接线点表）")
	}
	return &SafeConsole{deps: deps, inner: inner}
}

// Inner 把宿主 Console 交回调用方（本层只代理四个方法，其余能力直接用它）。
func (c *SafeConsole) Inner() Printer { return c.inner }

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

func (c *SafeConsole) Input(prompt string) (string, error) { return c.inner.Input(prompt) }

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
