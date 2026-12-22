package kb

import (
	"errors"
	"strconv"

	"deployfix/src/internal/pyjson"
)

// 知识库数据模型（参考实现 `kb/models.py`，34 行）：
// `KBDoc`（语料块）与 `FixCase`（自建修复案例）。
//
// 两者都是 **pydantic BaseModel** —— 字段**声明序**就是 `model_dump()` 的键序，
// 也会原样进用户可见的返回体（`kb_search` 的"自建案例"那一段），
// 所以 Go 侧给的是**保序** `*pyjson.Object`（docs §10.4 第 49/77 条）。

// KBDoc 是知识库文档块（`KBDoc`）—— 语料抓取/分块的产物。
//
// **本层不产生它**（抓取与写库都未迁移）；列在这里是为了"字段名与默认值有一份权威定义"：
// `rag/bm25.py::doc_id_for(source, url, chunk_index)` 的键就从这里来。
type KBDoc struct {
	DocID      string
	Source     string // github | docs | self
	URL        string
	Title      string
	Stack      string
	Text       string
	ChunkIndex int
	CreatedAt  string
}

// NewKBDoc 复刻 pydantic 的默认值（`source="github"`，其余为空）。
func NewKBDoc(docID string) KBDoc {
	return KBDoc{DocID: docID, Source: "github"}
}

// Object 把 `KBDoc` 转成**保序**对象（键序 = pydantic 的字段声明序 = `model_dump()` 的键序）。
//
// G2（摄取）要它：`ingest_github` 交回来的块会被序列化进金标/事件，
// 而 `pyjson.CanonicalString` 会按键排序 —— 键序只能靠**保序对象**承载
// （docs §10.4 第 2 条 / 第 188 条）。
func (d *KBDoc) Object() *pyjson.Object {
	return pyjson.NewObjectFrom(
		pyjson.F("doc_id", d.DocID),
		pyjson.F("source", d.Source),
		pyjson.F("url", d.URL),
		pyjson.F("title", d.Title),
		pyjson.F("stack", d.Stack),
		pyjson.F("text", d.Text),
		pyjson.F("chunk_index", d.ChunkIndex),
		pyjson.F("created_at", d.CreatedAt),
	)
}

// FixCase 是自建修复案例（`FixCase`，字段名与默认值 = 参考实现的数据模型）。
type FixCase struct {
	ID           string
	SigHash      string
	Kind         string // structured | text
	Stack        string
	DeployMethod string
	Symptom      string
	RootCause    string
	Steps        []string
	Verification string
	SessionID    string
	EnvSnapshot  *pyjson.Object // dict；空 = nil（输出成 `{}` 还是 `null` 由调用方决定）
	Status       string         // candidate | confirmed | rejected
	Votes        int
	CreatedAt    string
}

// CaseColumns 是 `cases` 表的列序（`kb/db.py::_row_to_case` 的 keys 元组 + DDL 的列序）。
//
// **它是契约**：`SELECT *` 的结果就是按这个顺序解包的（金标 `constants.case_columns` 冻住它）。
var CaseColumns = []string{
	"id", "sig_hash", "kind", "stack", "deploy_method", "symptom", "root_cause",
	"steps", "verification", "session_id", "env_snapshot", "status", "votes", "created_at",
}

// Object 把 `FixCase` 转成**保序**对象（键序 = pydantic 的字段声明序 = `model_dump()` 的键序）。
//
// `steps` / `env_snapshot` 按 Python 的形状：空列表就是 `[]`、空 dict 就是 `{}`
// （`model_dump()` 不会把默认值变成 `null`）。
func (c *FixCase) Object() *pyjson.Object {
	steps := make([]any, 0, len(c.Steps))
	for _, item := range c.Steps {
		steps = append(steps, item)
	}
	var snapshot any = pyjson.NewObject()
	if c.EnvSnapshot != nil {
		snapshot = c.EnvSnapshot
	}
	return pyjson.NewObjectFrom(
		pyjson.F("id", c.ID),
		pyjson.F("sig_hash", c.SigHash),
		pyjson.F("kind", c.Kind),
		pyjson.F("stack", c.Stack),
		pyjson.F("deploy_method", c.DeployMethod),
		pyjson.F("symptom", c.Symptom),
		pyjson.F("root_cause", c.RootCause),
		pyjson.F("steps", steps),
		pyjson.F("verification", c.Verification),
		pyjson.F("session_id", c.SessionID),
		pyjson.F("env_snapshot", snapshot),
		pyjson.F("status", c.Status),
		pyjson.F("votes", c.Votes),
		pyjson.F("created_at", c.CreatedAt),
	)
}

// ErrRowShape 是"行与 schema 对不上"（对应 `_row_to_case` 里那句
// `data["steps"]` 对短行抛的 **KeyError**，以及 `FixCase(**data)` 的 ValidationError）。
//
// 金标只冻到 `<EXC>` 那一层（见 regen 文件头）；这里给出 Go 的形状，
// "响亮报错而不是静默给一个空壳 case"由 `TestRowToCaseRejectsShortRow` 钉。
var ErrRowShape = errors.New("kb: cases 行与 schema 对不上")

// RowToCase 复刻 `kb/db.py::_row_to_case`：
//
//	keys = CaseColumns（固定 14 个）
//	data = dict(zip(keys, row))        ← **strict=False**：短行只映射前几列
//	data["steps"] = json.loads(data["steps"] or "[]")       ← 短行在这里 KeyError
//	data["env_snapshot"] = json.loads(data["env_snapshot"] or "{}")
//	return FixCase(**data)
func RowToCase(row Row) (*FixCase, error) {
	data := map[string]any{}
	for index, key := range CaseColumns {
		if index >= len(row) {
			break
		}
		data[key] = row[index]
	}
	out := &FixCase{}
	for _, key := range CaseColumns {
		if _, present := data[key]; !present {
			continue
		}
		if err := assignCaseField(out, key, data[key]); err != nil {
			return nil, err
		}
	}
	// 短行：`data["steps"]` / `data["env_snapshot"]` 在参考实现里会 KeyError（**响亮**）。
	if _, present := data["steps"]; !present {
		return nil, ErrRowShape
	}
	if _, present := data["env_snapshot"]; !present {
		return nil, ErrRowShape
	}
	// pydantic 的默认值（没给的字段不是"空"，是默认值）。
	if out.Kind == "" {
		out.Kind = "text"
	}
	if out.Status == "" {
		out.Status = "candidate"
	}
	return out, nil
}

// assignCaseField 把一列塞进 `FixCase`（`steps` / `env_snapshot` 走 JSON 解析，其余按 pydantic 的宽松转换）。
func assignCaseField(out *FixCase, key string, value any) error {
	switch key {
	case "id":
		return assignString(&out.ID, value)
	case "sig_hash":
		return assignString(&out.SigHash, value)
	case "kind":
		return assignString(&out.Kind, value)
	case "stack":
		return assignString(&out.Stack, value)
	case "deploy_method":
		return assignString(&out.DeployMethod, value)
	case "symptom":
		return assignString(&out.Symptom, value)
	case "root_cause":
		return assignString(&out.RootCause, value)
	case "steps":
		steps, err := decodeSteps(value)
		if err != nil {
			return err
		}
		out.Steps = steps
	case "verification":
		return assignString(&out.Verification, value)
	case "session_id":
		return assignString(&out.SessionID, value)
	case "env_snapshot":
		snapshot, err := decodeSnapshot(value)
		if err != nil {
			return err
		}
		out.EnvSnapshot = snapshot
	case "status":
		return assignString(&out.Status, value)
	case "votes":
		votes, err := asInt(value)
		if err != nil {
			return err
		}
		out.Votes = votes
	case "created_at":
		return assignString(&out.CreatedAt, value)
	}
	return nil
}

// asOptionalString 复刻 pydantic 对 `str` 字段的处理：
// **键缺省** → 字段默认值（空串）；**值是 `None`** → ValidationError（`str` 不接受 None）。
//
// 这一档照抄而不是放宽：`cases` 表的列允许 NULL，真库上"某一列是 NULL"在参考实现里
// 会让 `_row_to_case` **响亮报错**（用户看到"知识库未就绪"），Go 侧悄悄折成空串
// 就是"给了个看起来正常的案例"——那是假结论（docs §10.4 第 82 条同族）。
func asOptionalString(value any) (string, error) {
	if value == nil {
		return "", ErrRowShape
	}
	return pyStr(value), nil
}

// assignString 是 `asOptionalString` 的赋值包装（少写几行重复）。
func assignString(target *string, value any) error {
	text, err := asOptionalString(value)
	if err != nil {
		return err
	}
	*target = text
	return nil
}

// decodeSteps 复刻 `json.loads(data["steps"] or "[]")`。
//
// `or` 的假值语义照抄：`None` / `""` / `"[]"` 都走"空列表"那一支（§10.4 第 127 条同族）。
func decodeSteps(value any) ([]string, error) {
	if !truthy(value) {
		return []string{}, nil
	}
	text, ok := value.(string)
	if !ok {
		return nil, ErrRowShape
	}
	parsed, err := pyjson.Decode([]byte(text))
	if err != nil {
		return nil, err
	}
	items, ok := parsed.([]any)
	if !ok {
		return nil, ErrRowShape
	}
	out := make([]string, 0, len(items))
	for _, item := range items {
		if item == nil {
			return nil, ErrRowShape // pydantic：list[str] 里不允许 None
		}
		out = append(out, pyStr(item))
	}
	return out, nil
}

// decodeSnapshot 复刻 `json.loads(data["env_snapshot"] or "{}")`（必须是映射）。
func decodeSnapshot(value any) (*pyjson.Object, error) {
	if !truthy(value) {
		return pyjson.NewObject(), nil
	}
	text, ok := value.(string)
	if !ok {
		return nil, ErrRowShape
	}
	parsed, err := pyjson.Decode([]byte(text))
	if err != nil {
		return nil, err
	}
	object, ok := parsed.(*pyjson.Object)
	if !ok {
		return nil, ErrRowShape
	}
	return object, nil
}

// asInt 复刻 pydantic 对 `int` 字段的宽松转换（`"7"` → 7；`None` → 报错，因为默认值只在字段缺省时生效）。
func asInt(value any) (int, error) {
	switch typed := value.(type) {
	case nil:
		return 0, ErrRowShape
	case int:
		return typed, nil
	case int64:
		return int(typed), nil
	case float64:
		return int(typed), nil
	case string:
		parsed, err := strconv.Atoi(typed)
		if err != nil {
			return 0, ErrRowShape
		}
		return parsed, nil
	default:
		if number, ok := value.(interface{ String() string }); ok {
			parsed, err := strconv.Atoi(number.String())
			if err != nil {
				return 0, ErrRowShape
			}
			return parsed, nil
		}
	}
	return 0, ErrRowShape
}
