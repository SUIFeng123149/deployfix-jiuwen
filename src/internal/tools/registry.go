package tools

import (
	"strconv"
	"strings"

	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/pytext"
)

// ToolResult 是一次工具调用的结局（`tools/registry.py::ToolResult`）。
type ToolResult struct {
	OK           bool
	Output       string // 回传给 LLM 的文本（截断后）
	Data         *pyjson.Object
	ApprovalUsed bool
}

// HandlerFunc 是工具实现（`Callable[[dict, ToolContext], ToolResult]`）。
type HandlerFunc func(deps Deps, args *pyjson.Object, ctx *ToolContext) ToolResult

// ToolSpec 是一个工具的**完整契约**：名字 / 描述 / 参数 schema / 实现。
//
// 名字给 LLM（`prompt.md` §3.5），**逐字不许改**。
type ToolSpec struct {
	Name        string
	Description string
	Parameters  *pyjson.Object // JSON Schema（object）
	Handler     HandlerFunc
}

// Schema 是喂给 LLM 供应商的那一段（`{"type":"function","function":{...}}`），**键序是契约**。
func (s ToolSpec) Schema() *pyjson.Object {
	return pyjson.NewObjectFrom(
		pyjson.F("type", "function"),
		pyjson.F("function", pyjson.NewObjectFrom(
			pyjson.F("name", s.Name),
			pyjson.F("description", s.Description),
			pyjson.F("parameters", s.Parameters),
		)),
	)
}

// ToolRegistry 是工具注册中心：schema（给 LLM 的 JSON Schema）+ 执行分发。
//
// 工具命名空间：内置 + 控制类（`submit_plan`/`mark_done`/`mark_stuck`/`ask_user`
// 由 Agent 层拦截，**不在此执行**，所以注册表里也没有它们）。
type ToolRegistry struct {
	order []string
	specs map[string]ToolSpec
}

// NewToolRegistry 建一个空注册表。
func NewToolRegistry() *ToolRegistry {
	return &ToolRegistry{specs: map[string]ToolSpec{}}
}

// Register 注册一个工具；名字非法时返回错误（Python 抛 `ValueError`）。
//
// 名字规则：`^[a-z][a-z0-9_]*$`（LLM 供应商要求函数名不能带点）。
func (r *ToolRegistry) Register(spec ToolSpec) error {
	if !toolNameRE.MatchString(spec.Name) {
		return PyError{Name: "ValueError",
			Msg: "工具名非法（须小写蛇形，无点号）: " + pytextRepr(spec.Name)}
	}
	if _, exists := r.specs[spec.Name]; !exists {
		r.order = append(r.order, spec.Name)
	}
	r.specs[spec.Name] = spec
	return nil
}

// MustRegister 是给"代码里写死的默认工具集"用的（名字写错 = 编译期就该发现的事）。
func (r *ToolRegistry) MustRegister(spec ToolSpec) *ToolRegistry {
	if err := r.Register(spec); err != nil {
		panic("tools: 注册默认工具失败：" + err.Error())
	}
	return r
}

// Get 取一个工具（找不到 → `(ToolSpec{}, false)`）。
func (r *ToolRegistry) Get(name string) (ToolSpec, bool) {
	spec, ok := r.specs[name]
	return spec, ok
}

// Names 是**注册顺序**的工具名清单（它是契约：喂给 LLM 的函数列表顺序）。
func (r *ToolRegistry) Names() []string {
	out := make([]string, 0, len(r.order))
	out = append(out, r.order...)
	return out
}

// Schemas 按注册顺序给全部 schema。
func (r *ToolRegistry) Schemas() []any {
	out := make([]any, 0, len(r.order))
	for _, name := range r.order {
		out = append(out, r.specs[name].Schema())
	}
	return out
}

// PyError 是"参考实现里那种异常"的最小对位（类名 + 正文）。
//
// 为什么需要：`ToolRegistry.Execute` 会把工具实现抛出的异常折成
// `工具 X 执行异常: <类名>: <正文>`（**不打断 Agent 循环**），而 Go 没有异常类名 ——
// 用这个类型把 Python 的类名显式带出来。
type PyError struct {
	Name string
	Msg  string
}

func (e PyError) Error() string { return e.Msg }

// PyExcString 把 recover 到的值折成 Python 的 `<类名>: <正文>`。
func PyExcString(recovered any) string {
	switch value := recovered.(type) {
	case PyError:
		return value.Name + ": " + value.Msg
	case error:
		return "Exception: " + value.Error()
	default:
		return "Exception: " + sprintAny(value)
	}
}

func sprintAny(value any) string {
	switch typed := value.(type) {
	case string:
		return typed
	case int:
		return strconv.Itoa(typed)
	case bool:
		if typed {
			return "True"
		}
		return "False"
	default:
		return pyjson.CanonicalString(value)
	}
}

// pytextRepr 就是 `pytext.Repr`（Python 的 `repr(str)`）—— 留个短名字给注册错误用。
func pytextRepr(text string) string { return pytext.Repr(text) }

// Execute 执行一个工具（`ToolRegistry.execute`）。
//
// 两条**不许改**的边界：
//   - 未知工具 → `ok=false` + 可用工具清单（**不抛**）；
//   - 工具实现异常 → `ok=false`（**不打断循环**）。
func (r *ToolRegistry) Execute(deps Deps, name string, args *pyjson.Object,
	ctx *ToolContext) (result ToolResult) {
	spec, ok := r.specs[name]
	if !ok {
		return ToolResult{OK: false,
			Output: "未知工具: " + name + "（可用: " + strings.Join(r.order, ", ") + "）"}
	}
	if args == nil {
		args = pyjson.NewObjectFrom()
	}
	defer func() {
		if recovered := recover(); recovered != nil {
			result = ToolResult{OK: false,
				Output: "工具 " + name + " 执行异常: " + PyExcString(recovered)}
		}
		// 落盘放在 recover 之后：异常也要能被"详情"看到（它正是最该被看到的那一类输出）。
		// `exec_command` 一家跳过 —— 它已经在命令返回后按既有口径落过盘。
		if name != "exec_command" {
			result = withToolRunLog(deps, ctx, name, result)
		}
	}()
	return spec.Handler(deps, args, ctx)
}

// withToolRunLog 给**每一次工具调用**补上 `log_index`（v0.56.108，P2-⑬）。
//
// # 为什么必须在注册表这一层做
//
// 前端「详情」走 `GET /api/sessions/{id}/tool-output/{index}`，它读的是
// `logs/<NNN>-*-run.out|.err`。改前只有 `exec_command` 一家（`writeRunLog`）与
// 后台启动那一支会落盘 ⇒ 其余工具的结果里没有 `log_index`，
// `agent/actions.go` 的 `dataInt(result.Data,"log_index",0)` 恒 0 ⇒ 用户点"详情"
// 对 `read_file` / `logs_fetch` / `http_probe` / `verify_probe` 一律取不到全文，
// 而它们的输出恰恰是排障要看的证据。
//
// 放在注册表而不是 14 个 handler 里：**一个落点覆盖全部工具**（含以后新加的），
// 且 handler 自己不需要知道"前端详情"这件事。
//
// # 三条边界
//
//  1. `exec_command` 由调用方跳过：它已经在命令返回后按既有口径落过盘（编号同源），
//     这里再写一次会多出一个同号文件。
//  2. 没有落盘句柄（`ctx.IO == nil`：单测、金标、无会话的临时调用）**一个字节都不写**
//     —— 这也是 `tools` 金标（逐次 FS 调用都进 `calls`）继续逐字绿的前提。
//  3. 落盘失败/假件 panic **绝不影响工具结果本身** —— 与 `writeRunLog` 同一条纪律。
func withToolRunLog(deps Deps, ctx *ToolContext, name string, result ToolResult) (out ToolResult) {
	out = result
	defer func() {
		// 这一层是"锦上添花"：它自己炸了不许把已经跑成功的工具变成失败。
		if recover() != nil {
			out = result
		}
	}()
	if ctx == nil || ctx.IO == nil {
		return out
	}
	if result.Data != nil {
		if value, present := result.Data.Get("log_index"); present && asInt(value, 0) > 0 {
			return out
		}
	}
	index := writeToolRunLog(deps, ctx, name, result.Output)
	if index <= 0 {
		return out
	}
	if out.Data == nil {
		out.Data = pyjson.NewObjectFrom()
	}
	out.Data.Set("log_index", index)
	return out
}

// writeToolRunLog 把一次工具调用的**完整输出**落盘，返回编号（0 = 没落盘或失败）。
//
// 文件名形状与 `exec_command` 完全一致（`<NNN>-<argv[0]>-run.out|.err`，这里
// `argv[0]` 就是工具名），于是 `sessionToolOutput` 那一套"按序号取回"不用改一行。
// 内容仍按既有口径写进 `.err`（`.out` 空串）—— 该接口读的是 `.out + "\n" + .err`。
func writeToolRunLog(deps Deps, ctx *ToolContext, name string, text string) int {
	out, _, err := ctx.IO.Write(deps, "run", []string{name}, 0, "", text)
	if err != nil {
		return 0
	}
	return IndexOf(out)
}
