package doctor

import (
	"strconv"
	"strings"

	"deployfix/src/internal/pyjson"
)

// `deployfix doctor` 的**命令体**（参考实现 `cli/main.py::doctor`，第 1380–1431 行）。
//
// 参考实现那一层做五件事（**顺序就是契约**）：
//
//	① `load_config()`（失败 → 红字 + 退出码 1）；
//	② `deployfix.doctor.run(app_cfg)` 逐 provider 体检 → 表格（表题 + 五列）；
//	③ `toolchain.list_installed(app_cfg)` → **非空才**打印工具链表格（表题带用户级目录）；
//	④ `embedding_status(app_cfg)` → 一行 `Embedding（模式）: ✓/⚠ 模型 — 说明`；
//	⑤ `any_ok(results)` 为假 → 黄字一句 + 退出码 1。
//
// **颜色不进契约**：参考实现用 `rich` 的 `[green]` / `[red]` / `[yellow]` 标记，
// 这里产出的是**去掉标记之后的纯文本**（真机验收与单测断言的也是它）。

// 三处标记（用户可见；与 `cli/main.py` 里 `[green]✓[/green]` / `[red]✗[/red]` /
// `[yellow]⚠[/yellow]` 三处一一对应）。
const (
	// MarkOK provider 通 / embedding 就绪。
	MarkOK = "✓"
	// MarkBad provider 不通。
	MarkBad = "✗"
	// MarkWarn embedding 未就绪（**不是**失败 —— 检索会退回纯 BM25）。
	MarkWarn = "⚠"
	// NoValue 是"这一格没有值"的占位（参考实现写的是 `" — "`）。
	NoValue = "—"
)

// 表格与文案（逐字抄自 `cli/main.py`）。
const (
	// ProviderTableTitle provider 表格的表题。
	ProviderTableTitle = "LLM provider 连通性"
	// AllFailedMessage 全不可达时那一句（黄字）。
	AllFailedMessage = "所有 provider 均不可达：检查网络（代理/直连）、api_key 或本地 Ollama。"
	// EmbeddingPrefix / EmbeddingSeparator 拼出 `Embedding（local）: ⚠ 模型 — 说明`。
	EmbeddingPrefix    = "Embedding（"
	EmbeddingSeparator = " — "
	// ToolTablePrefix / ToolTableSuffix 拼出 `工具链（用户级目录 <dir>）`。
	ToolTablePrefix = "工具链（用户级目录 "
	ToolTableSuffix = "）"
	// CellSeparator 是纯文本渲染里的列分隔（rich 的表格边框不进契约）。
	CellSeparator = " | "
)

// ProviderColumns / ToolColumns 是两张表的列名（**顺序即契约**）。
var (
	ProviderColumns = []string{"provider", "model", "状态", "延迟", "说明"}
	ToolColumns     = []string{"工具", "本机", "用户级安装", "shim", "容器兜底"}
)

// CommandOptions 是 `deployfix doctor` 的命令行入参。
type CommandOptions struct {
	// TimeoutSeconds 每个 provider 的请求超时（0 → `DefaultTimeout` = 20s）。
	TimeoutSeconds float64
}

// CommandResult 一次 `deployfix doctor` 的结论（**保序**进 `ToObject()`）。
type CommandResult struct {
	// Rows provider 体检结论（顺序 = provider 链顺序）。
	Rows []Row
	// ToolTitle 工具链表题（没有工具链时为空串 —— 参考实现**非空才打印**）。
	ToolTitle string
	// ToolRows 工具链表格的行（键 = 列名）。
	ToolRows []*pyjson.Object
	// Embedding embedding 就绪度（mode / ok / model / detail）。
	Embedding *pyjson.Object
	// AllFailed provider 全部不可达。
	AllFailed bool
	// ExitCode 进程退出码（参考实现：全不可达 = 1；否则 0）。
	ExitCode int
}

// RunCommand 复刻 `cli/main.py::doctor` 的命令体。
//
// `load_config()` 失败时**原样把 `*config.ConfigError` 交回调用方**（参考实现打印红字
// 后回退出码 1）—— 属性是"响亮"，不是"静默给一份空配置"。
func RunCommand(d Deps, opts CommandOptions) (CommandResult, error) {
	d.Require()
	result := CommandResult{}
	config, err := d.LoadConfig()
	if err != nil {
		return result, err
	}
	timeout := opts.TimeoutSeconds
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	rows, err := Run(d, config, timeout)
	if err != nil {
		return result, err
	}
	result.Rows = rows
	installed, err := d.ListInstalled(config)
	if err != nil {
		return result, err
	}
	if len(installed) > 0 {
		result.ToolTitle = ToolTablePrefix + d.ToolsDir(config) + ToolTableSuffix
		for _, raw := range installed {
			object, ok := raw.(*pyjson.Object)
			if !ok {
				continue
			}
			result.ToolRows = append(result.ToolRows, toolRow(d, object))
		}
	}
	result.Embedding = EmbeddingStatus(d, config)
	if !AnyOK(rows) {
		result.AllFailed = true
		result.ExitCode = 1
	}
	return result, nil
}

// toolRow 把 `list_installed` 的一行折成表格行（键 = `ToolColumns`，逐字）。
//
// 参考实现的五格取值：`item["title"]` / `item["host"] or "—"` / `item["installed"] or "—"` /
// `item["shim"] or "—"` / `spec.container_image if spec else "—"`。
func toolRow(d Deps, item *pyjson.Object) *pyjson.Object {
	spec := d.SpecByKey(fieldStr(item, "key"))
	container := NoValue
	if spec != nil && spec.ContainerImage != "" {
		container = spec.ContainerImage
	}
	return pyjson.NewObjectFrom(
		pyjson.F(ToolColumns[0], fieldStr(item, "title")),
		pyjson.F(ToolColumns[1], orDash(fieldStr(item, "host"))),
		pyjson.F(ToolColumns[2], orDash(fieldStr(item, "installed"))),
		pyjson.F(ToolColumns[3], orDash(fieldStr(item, "shim"))),
		pyjson.F(ToolColumns[4], container),
	)
}

func orDash(value string) string {
	if value == "" {
		return NoValue
	}
	return value
}

func fieldStr(object *pyjson.Object, key string) string {
	if object == nil {
		return ""
	}
	value, ok := object.Get(key)
	if !ok || value == nil {
		return ""
	}
	text, _ := value.(string)
	return text
}

// Cells 是**人读渲染**用的一格（rich 的表格边框不进契约，逐格内容才是契约）。
type Cells []string

// ProviderCells 是 provider 表格的逐行格子（表题行 + 列名行 + 数据行）。
func (r CommandResult) ProviderCells() []Cells {
	lines := []Cells{{ProviderTableTitle}, append(Cells{}, ProviderColumns...)}
	for _, row := range r.Rows {
		mark := MarkBad
		if row.OK {
			mark = MarkOK
		}
		latency := NoValue
		if row.MS != 0 {
			latency = strconv.Itoa(row.MS) + "ms"
		}
		model := row.Model
		if model == "" {
			model = NoValue
		}
		lines = append(lines, Cells{row.Name, model, mark, latency, row.Detail})
	}
	return lines
}

// ToolCells 是工具链表格的逐行格子（没工具链时返回空）。
func (r CommandResult) ToolCells() []Cells {
	if len(r.ToolRows) == 0 {
		return nil
	}
	lines := []Cells{{r.ToolTitle}, append(Cells{}, ToolColumns...)}
	for _, row := range r.ToolRows {
		cells := Cells{}
		for _, column := range ToolColumns {
			cells = append(cells, fieldStr(row, column))
		}
		lines = append(lines, cells)
	}
	return lines
}

// EmbeddingLine 是那一行 `Embedding（模式）: ✓/⚠ 模型 — 说明`。
func (r CommandResult) EmbeddingLine() string {
	if r.Embedding == nil {
		return ""
	}
	mark := MarkWarn
	if ok, _ := r.Embedding.Get("ok"); ok == true {
		mark = MarkOK
	}
	return EmbeddingPrefix + fieldStr(r.Embedding, "mode") + "）: " + mark + " " +
		fieldStr(r.Embedding, "model") + EmbeddingSeparator + fieldStr(r.Embedding, "detail")
}

// Render 是给人看的纯文本（**顺序**：provider 表 → 工具链表 → embedding 行 → 全不可达那句）。
func (r CommandResult) Render() []string {
	lines := []string{}
	for _, cells := range r.ProviderCells() {
		lines = append(lines, strings.Join(cells, CellSeparator))
	}
	for _, cells := range r.ToolCells() {
		lines = append(lines, strings.Join(cells, CellSeparator))
	}
	if line := r.EmbeddingLine(); line != "" {
		lines = append(lines, line)
	}
	if r.AllFailed {
		lines = append(lines, AllFailedMessage)
	}
	return lines
}

// ToObject 折成**保序**对象（HTTP 响应体 / 客户端壳 / LLM 消息都会读它）。
//
// 键序是契约，单测 `TestCommandResultKeyOrder` 现算钉住。
func (r CommandResult) ToObject() *pyjson.Object {
	tools := make([]any, 0, len(r.ToolRows))
	for _, row := range r.ToolRows {
		tools = append(tools, row)
	}
	var embedding any
	if r.Embedding != nil {
		embedding = r.Embedding
	}
	return pyjson.NewObjectFrom(
		pyjson.F("providers", RowsToAny(r.Rows)),
		pyjson.F("provider_columns", pyjson.AsList(ProviderColumns)),
		pyjson.F("tool_title", r.ToolTitle),
		pyjson.F("tool_columns", pyjson.AsList(ToolColumns)),
		pyjson.F("tools", tools),
		pyjson.F("embedding", embedding),
		pyjson.F("all_failed", r.AllFailed),
		pyjson.F("exit_code", r.ExitCode),
	)
}
