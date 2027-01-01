package kb

import (
	"errors"
	"strconv"

	"deployfix/src/internal/pyjson"
)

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

func NewKBDoc(docID string) KBDoc {
	return KBDoc{DocID: docID, Source: "github"}
}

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

var CaseColumns = []string{
	"id", "sig_hash", "kind", "stack", "deploy_method", "symptom", "root_cause",
	"steps", "verification", "session_id", "env_snapshot", "status", "votes", "created_at",
}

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

var ErrRowShape = errors.New("kb: cases 行与 schema 对不上")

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
