package tools

import (
	"strings"
	"testing"

	"deployfix/src/internal/pyjson"
)

// 本文件钉 v0.56.108（P2-⑬）引入的**注册表级落盘**三件事：
//
//  1. 每个工具调用都能拿到 `log_index`（前端「详情」靠它取回全文）；
//  2. `exec_command` 一家**不被重复落盘**（它自己已经按既有口径写过）；
//  3. 没有落盘句柄时**一个字节都不写**（金标逐次 FS 调用进 `calls` 的前提）。
//
// 这里只打 FS 记账，判的就是"写了几次、写到哪、编号对不对"。

// stubToolRegistry 造一个只有单个工具的注册表（不经 `DefaultRegistry`，避免牵连 14 个工具）。
func stubToolRegistry(name string, handler HandlerFunc) *ToolRegistry {
	registry := NewToolRegistry()
	registry.Register(ToolSpec{
		Name:        name,
		Description: "测试用",
		Parameters:  pyjson.NewObjectFrom(pyjson.F("type", "object")),
		Handler:     handler,
	})
	return registry
}

// TestExecuteGivesEveryToolALogIndex：任何工具的成功结果都带上可取的 `log_index`。
func TestExecuteGivesEveryToolALogIndex(t *testing.T) {
	fs := newCountingFS()
	registry := stubToolRegistry("read_file", func(Deps, *pyjson.Object, *ToolContext) ToolResult {
		return ToolResult{OK: true, Output: "文件内容第一行\n第二行"}
	})
	ctx := &ToolContext{IO: NewRunIO("/sess/s1", 9)}

	result := registry.Execute(Deps{FS: fs}, "read_file", pyjson.NewObjectFrom(), ctx)
	if !result.OK {
		t.Fatalf("结果不该失败：%q", result.Output)
	}
	if result.Data == nil {
		t.Fatal("没有 Data ⇒ 前端拿不到 log_index")
	}
	index := argInt(result.Data, "log_index", 0)
	if index != 9 {
		t.Errorf("log_index 不是本次调用序号：%d（期望 9）", index)
	}
	if len(fs.writes) != 2 {
		t.Fatalf("应当写 .out 与 .err 两个文件：%v", fs.writes)
	}
	if !strings.HasSuffix(fs.writes[0], "009-read_file-run.out") {
		t.Errorf(".out 文件名不对：%v", fs.writes[0])
	}
	if !strings.HasSuffix(fs.writes[1], "009-read_file-run.err") {
		t.Errorf(".err 文件名不对：%v", fs.writes[1])
	}
	if got := fs.files[fs.writes[0]]; got != "" {
		t.Errorf(".out 必须保持空串（既有口径：全文进 .err）：%q", got)
	}
	if got := fs.files[fs.writes[1]]; !strings.Contains(got, "第二行") {
		t.Errorf(".err 没有拿到完整输出：%q", got)
	}
}

// TestExecuteKeepsExistingFields：补 `log_index` 时**保留**工具自己写的字段。
func TestExecuteKeepsExistingFields(t *testing.T) {
	fs := newCountingFS()
	registry := stubToolRegistry("http_probe", func(Deps, *pyjson.Object, *ToolContext) ToolResult {
		return ToolResult{OK: true, Output: "HTTP 200", Data: pyjson.NewObjectFrom(
			pyjson.F("status", 200), pyjson.F("url", "http://127.0.0.1:8085/"))}
	})
	ctx := &ToolContext{IO: NewRunIO("/sess/s1", 3)}

	result := registry.Execute(Deps{FS: fs}, "http_probe", pyjson.NewObjectFrom(), ctx)
	if got := argInt(result.Data, "status", 0); got != 200 {
		t.Errorf("原有的 status 被覆盖了：%d", got)
	}
	if got := argString(result.Data, "url"); got != "http://127.0.0.1:8085/" {
		t.Errorf("原有的 url 被覆盖了：%q", got)
	}
	if got := argInt(result.Data, "log_index", 0); got != 3 {
		t.Errorf("log_index 没写进去：%d", got)
	}
}

// TestExecuteDoesNotDoubleLogExecCommand：`exec_command` 自己已落过盘，注册表不再写第二份。
func TestExecuteDoesNotDoubleLogExecCommand(t *testing.T) {
	fs := newCountingFS()
	registry := stubToolRegistry("exec_command", func(Deps, *pyjson.Object, *ToolContext) ToolResult {
		return ToolResult{OK: true, Output: "[exit=0]\nhi",
			Data: pyjson.NewObjectFrom(pyjson.F("tier", 0), pyjson.F("log_index", 12))}
	})
	ctx := &ToolContext{IO: NewRunIO("/sess/s1", 12)}

	result := registry.Execute(Deps{FS: fs}, "exec_command", pyjson.NewObjectFrom(), ctx)
	if got := argInt(result.Data, "log_index", 0); got != 12 {
		t.Errorf("exec_command 的 log_index 被改了：%d", got)
	}
	if len(fs.writes) != 0 {
		t.Errorf("exec_command 不该再被写一次：%v", fs.writes)
	}
}

// TestExecuteWithoutIOWritesNothing：没有落盘句柄（金标 / 单测 / 无会话）时零副作用。
func TestExecuteWithoutIOWritesNothing(t *testing.T) {
	fs := newCountingFS()
	registry := stubToolRegistry("search", func(Deps, *pyjson.Object, *ToolContext) ToolResult {
		return ToolResult{OK: true, Output: "a.py:1: x"}
	})

	for _, ctx := range []*ToolContext{nil, {}} {
		result := registry.Execute(Deps{FS: fs}, "search", pyjson.NewObjectFrom(), ctx)
		if !result.OK {
			t.Fatalf("结果不该失败：%q", result.Output)
		}
		if result.Data != nil {
			t.Errorf("没有 IO 却凭空给了 Data：%v", result.Data)
		}
	}
	if len(fs.writes) != 0 || len(fs.mkdirs) != 0 {
		t.Errorf("没有 IO 时不该碰文件系统：writes=%v mkdirs=%v", fs.writes, fs.mkdirs)
	}
}

// TestExecuteLogsThePanicOutput：工具炸了（被 recover 折成 ok=false）也要能被"详情"看到。
func TestExecuteLogsThePanicOutput(t *testing.T) {
	fs := newCountingFS()
	registry := stubToolRegistry("verify_probe", func(Deps, *pyjson.Object, *ToolContext) ToolResult {
		panic("验证原语炸了")
	})
	ctx := &ToolContext{IO: NewRunIO("/sess/s1", 5)}

	result := registry.Execute(Deps{FS: fs}, "verify_probe", pyjson.NewObjectFrom(), ctx)
	if result.OK {
		t.Fatal("panicked handler 不该回 ok=true")
	}
	if !strings.Contains(result.Output, "执行异常") {
		t.Errorf("异常文案丢了：%q", result.Output)
	}
	if len(fs.writes) != 2 {
		t.Fatalf("异常输出也应当落盘：%v", fs.writes)
	}
	if got := fs.files[fs.writes[1]]; !strings.Contains(got, "验证原语炸了") {
		t.Errorf(".err 没留下异常正文：%q", got)
	}
}

// TestExecuteUnknownToolWritesNothing：未知工具**不落盘**（它不是一次真正的调用）。
func TestExecuteUnknownToolWritesNothing(t *testing.T) {
	fs := newCountingFS()
	registry := stubToolRegistry("read_file", func(Deps, *pyjson.Object, *ToolContext) ToolResult {
		return ToolResult{OK: true}
	})
	ctx := &ToolContext{IO: NewRunIO("/sess/s1", 1)}

	result := registry.Execute(Deps{FS: fs}, "nope", pyjson.NewObjectFrom(), ctx)
	if result.OK || !strings.Contains(result.Output, "未知工具") {
		t.Fatalf("未知工具的分支变了：%+v", result)
	}
	if len(fs.writes) != 0 {
		t.Errorf("未知工具不该落盘：%v", fs.writes)
	}
}
