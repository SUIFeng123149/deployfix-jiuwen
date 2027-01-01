package pyjson

import "testing"

func TestAsListAcceptsTheRealDecoderShapes(t *testing.T) {
	rows := []map[string]any{{"name": "api", "api_key": "k"}, {"name": "ollama"}}
	cases := []struct {
		name  string
		value any
		want  int
	}{
		{"TOML 的数组表（真配置走这一条）", rows, 2},
		{"JSON / pyjson 的 []any", []any{rows[0], rows[1]}, 2},
		{"字符串数组", []string{"a", "b"}, 2},
		{"[]*Object", []*Object{NewObjectFrom(F("a", 1))}, 1},
		{"不是列表 ⇒ nil（调用方按空表处理）", map[string]any{"a": 1}, -1},
		{"标量 ⇒ nil", "abc", -1},
		{"nil ⇒ nil", nil, -1},
	}
	for _, item := range cases {
		got := AsList(item.value)
		if item.want < 0 {
			if got != nil {
				t.Errorf("%s：期望 nil，得到 %#v", item.name, got)
			}
			continue
		}
		if len(got) != item.want {
			t.Errorf("%s：条数 %d（want %d）", item.name, len(got), item.want)
		}
	}
	got := AsList(rows)
	if table, ok := got[0].(map[string]any); !ok || table["api_key"] != "k" {
		t.Errorf("数组表被折坏了：%#v", got[0])
	}
}
