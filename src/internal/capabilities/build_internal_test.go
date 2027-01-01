package capabilities

import (
	"encoding/json"
	"errors"
	"testing"

	"deployfix/src/internal/pyjson"
)

func TestCacheKeySortsNestedOrderedObjects(t *testing.T) {
	cfg := pyjson.NewObjectFrom(
		pyjson.F("llm", pyjson.NewObjectFrom(pyjson.F("z", 1), pyjson.F("a", 2))),
		pyjson.F("kb", pyjson.NewObjectFrom(
			pyjson.F("b", []any{jsonNumber("2"), jsonNumber("1")}),
			pyjson.F("a", "x"))),
	)
	want := `{"kb": {"a": "x", "b": [2, 1]}, "llm": {"a": 2, "z": 1}}`
	if got := CacheKey(cfg); got != want {
		t.Fatalf("缓存键文本不对：\n  got  %s\n  want %s", got, want)
	}
}

func TestCacheKeyOnlyRelevantKeys(t *testing.T) {
	cfg := pyjson.NewObjectFrom(
		pyjson.F("services", pyjson.NewObjectFrom(pyjson.F("x", 1))),
		pyjson.F("mirror", pyjson.NewObjectFrom(pyjson.F("url", "https://m"))),
	)
	want := `{"mirror": {"url": "https://m"}}`
	if got := CacheKey(cfg); got != want {
		t.Fatalf("只有 sandbox/mirror/kb/toolchain/llm 进缓存键：got %s want %s", got, want)
	}
	if got := CacheKey(map[string]any{}); got != "{}" {
		t.Fatalf("空配置的键应当是 {}，得到 %s", got)
	}
}

func TestSortDeepHandlesGoContainersAndUnknownScalars(t *testing.T) {
	value := sortDeep([]map[string]any{{"b": 1, "a": 2}})
	text, err := pyjson.Serialize(value)
	if err != nil {
		t.Fatalf("TOML 形状的容器应当能序列化：%v", err)
	}
	if text != `[{"a": 2, "b": 1}]` {
		t.Fatalf("嵌套 map 的键要排序：%s", text)
	}
	if got := sortDeep(struct{ X int }{X: 1}); got != "" {
		t.Fatalf("未知标量按 str() 折成文本（这里是最简子集 → 空串）：%v", got)
	}
}

// 兜底分支 `repr(relevant)`：键序 = `_cache_key` 里字段的顺序，字符串走 Python 的 repr
// （单引号），容器递归。
func TestCacheKeyReprMatchesPythonRepr(t *testing.T) {
	cfg := pyjson.NewObjectFrom(
		pyjson.F("kb", pyjson.NewObjectFrom(pyjson.F("path", "/srv/kb"))),
		pyjson.F("llm", pyjson.NewObjectFrom(pyjson.F("providers", []any{}))),
		pyjson.F("services", pyjson.NewObjectFrom(pyjson.F("x", 1))),
	)
	want := `{'kb': {'path': '/srv/kb'}, 'llm': {'providers': []}}`
	if got := cacheKeyRepr(asTable(cfg)); got != want {
		t.Fatalf("repr 兜底不对：\n  got  %s\n  want %s", got, want)
	}
}

// `config if isinstance(config, dict) else {}`：`*pyjson.Object` / `map` 算 dict，其余（含
// nil / 字符串 / 数字）一律空配置。
func TestConfigAsDictAndMapOf(t *testing.T) {
	obj := pyjson.NewObjectFrom(pyjson.F("kb", pyjson.NewObjectFrom(pyjson.F("path", "/srv/kb"))))
	if got := mapOf(configAsDict(obj)); got["kb"] == nil {
		t.Fatalf("保序对象应当被认成 dict：%v", got)
	}
	plain := map[string]any{"llm": map[string]any{"providers": []any{}}}
	if got := mapOf(configAsDict(plain)); got["llm"] == nil {
		t.Fatalf("普通 map 原样返回：%v", got)
	}
	for _, bad := range []any{nil, "oops", jsonNumber("3"), []any{1}} {
		if got := mapOf(configAsDict(bad)); len(got) != 0 {
			t.Fatalf("%T 不是 dict，应当归一成空配置：%v", bad, got)
		}
	}
}

func TestCloneObjectIsAShallowCopy(t *testing.T) {
	nested := pyjson.NewObjectFrom(pyjson.F("ready", true))
	original := pyjson.NewObjectFrom(pyjson.F("a", 1), pyjson.F("container_env", nested))
	clone := cloneObject(original)
	clone.Set("from_cache", true)
	clone.Set("a", 2)
	if _, present := original.Get("from_cache"); present {
		t.Fatal("改副本不该影响原件（from_cache 只该出现在副本上）")
	}
	if value, _ := original.Get("a"); value != 1 {
		t.Fatalf("改副本的已有键不该动原件：%v", value)
	}
	if value, _ := clone.Get("container_env"); value != any(nested) {
		t.Fatal("浅拷贝：嵌套值应当还是同一个对象（与 dict(...) 一致）")
	}
}

func TestSafeConfigSwallowsEveryError(t *testing.T) {
	if got := safeConfig(func() (any, error) { return nil, errors.New("配置坏了") }); got == nil {
		t.Fatal("读配置失败应当降级成空配置（不是 nil）")
	} else if table, ok := got.(map[string]any); !ok || len(table) != 0 {
		t.Fatalf("降级结果应当是空 map：%#v", got)
	}
	want := map[string]any{"kb": map[string]any{"path": "/srv/kb"}}
	if got := safeConfig(func() (any, error) { return want, nil }); got == nil {
		t.Fatal("成功路径应当原样返回")
	}
}

func jsonNumber(literal string) json.Number { return json.Number(literal) }
