package doctor

import (
	"strconv"
	"strings"

	"deployfix/src/internal/pyjson"
)

const (
	// MarkOK provider 通 / embedding 就绪。
	MarkOK = "✓"
	// MarkBad provider 不通。
	MarkBad  = "✗"
	MarkWarn = "⚠"
	NoValue  = "—"
)

// 表格与文案（逐字抄自 `cli/main.py`）。
const (
	// ProviderTableTitle provider 表格的表题。
	ProviderTableTitle = "LLM provider 连通性"
	// AllFailedMessage 全不可达时那一句（黄字）。
	AllFailedMessage   = "所有 provider 均不可达：检查网络（代理/直连）、api_key 或本地 Ollama。"
	EmbeddingPrefix    = "Embedding（"
	EmbeddingSeparator = " — "
	// ToolTablePrefix / ToolTableSuffix 拼出 `工具链（用户级目录 <dir>）`。
	ToolTablePrefix = "工具链（用户级目录 "
	ToolTableSuffix = "）"
	// CellSeparator 是纯文本渲染里的列分隔（rich 的表格边框不进契约）。
	CellSeparator = " | "
)

var (
	ProviderColumns = []string{"provider", "model", "状态", "延迟", "说明"}
	ToolColumns     = []string{"工具", "本机", "用户级安装", "shim", "容器兜底"}
)

// CommandOptions 是 `deployfix doctor` 的命令行入参。
type CommandOptions struct {
	TimeoutSeconds float64
}

type CommandResult struct {
	// Rows provider 体检结论（顺序 = provider 链顺序）。
	Rows      []Row
	ToolTitle string
	// ToolRows 工具链表格的行（键 = 列名）。
	ToolRows []*pyjson.Object
	// Embedding embedding 就绪度（mode / ok / model / detail）。
	Embedding *pyjson.Object
	// AllFailed provider 全部不可达。
	AllFailed bool
	ExitCode  int
}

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
