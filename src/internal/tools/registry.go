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

type ToolSpec struct {
	Name        string
	Description string
	Parameters  *pyjson.Object // JSON Schema（object）
	Handler     HandlerFunc
}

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

func (r *ToolRegistry) Get(name string) (ToolSpec, bool) {
	spec, ok := r.specs[name]
	return spec, ok
}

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

func pytextRepr(text string) string { return pytext.Repr(text) }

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
		if name != "exec_command" {
			result = withToolRunLog(deps, ctx, name, result)
		}
	}()
	return spec.Handler(deps, args, ctx)
}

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

func writeToolRunLog(deps Deps, ctx *ToolContext, name string, text string) int {
	out, _, err := ctx.IO.Write(deps, "run", []string{name}, 0, "", text)
	if err != nil {
		return 0
	}
	return IndexOf(out)
}
