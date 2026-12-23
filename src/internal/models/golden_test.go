package models_test

import (
	"encoding/json"
	"strings"
	"testing"

	"deployfix/src/internal/golden"
	"deployfix/src/internal/models"
	"deployfix/src/internal/pyjson"
)

// 数据模型金标对账（阶段二）：字段名即 payload JSON 的键，所以三组都要对：
//  1. **constants**：三个词表逐字一致（顺序也是契约）；
//  2. **fields**：字段名与顺序（Go 的 struct 声明序 == Python 的字段声明序）+ 非工厂默认值；
//  3. **validate**：输入 JSON → dump（规范化文本 + **键序**）或"该报错就报错"。
func TestGoldenModels(t *testing.T) {
	cases, expected, err := golden.Load("models")
	if err != nil {
		t.Fatalf("装载金标失败：%v", err)
	}

	t.Run("constants", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "constants"))
		check := func(key string, got []string) {
			t.Helper()
			expectedList := golden.StrList(want, key)
			if strings.Join(got, ",") != strings.Join(expectedList, ",") {
				t.Errorf("%s 不一致\n  参考: %v\n  Go  : %v", key, expectedList, got)
			}
		}
		check("DEPLOY_METHODS", models.DeployMethods)
		check("STACK_PRIORITY", models.StackPriority)
		check("LOCAL_KINDS", models.LocalKinds)
	})

	t.Run("fields", func(t *testing.T) {
		wantFields := golden.Obj(golden.Value(expected, "fields"))
		for _, model := range []string{"HealthTarget", "ProjectProfile", "EnvFingerprint"} {
			list := golden.Arr(wantFields, model)
			if len(list) == 0 {
				t.Fatalf("金标里没有 %s 的字段清单", model)
			}
			gotKeys := structKeys(t, model)
			wantKeys := make([]string, len(list))
			for i, item := range list {
				wantKeys[i] = golden.Str(golden.Obj(item), "name")
			}
			if strings.Join(gotKeys, ",") != strings.Join(wantKeys, ",") {
				t.Errorf("[%s] 字段名/顺序不一致\n  参考: %v\n  Go  : %v", model, wantKeys, gotKeys)
			}
			// 非工厂默认值逐个对（工厂默认（PydanticUndefined）由构造函数的空容器体现，
			// 已在 validate 组的 dump 里覆盖）
			profile := models.NewProjectProfile("/tmp/probe")
			target := models.NewHealthTarget()
			fingerprint := models.NewEnvFingerprint()
			for _, item := range list {
				field := golden.Obj(item)
				name := golden.Str(field, "name")
				want := golden.Str(field, "default_canon")
				if want == "<factory>" || want == "<undefined>" || want == "<required>" {
					continue
				}
				var got any
				switch model {
				case "HealthTarget":
					got = fieldValue(target, name)
				case "ProjectProfile":
					got = fieldValue(profile, name)
				case "EnvFingerprint":
					got = fieldValue(fingerprint, name)
				}
				gotCanon := pyjson.CanonicalString(got)
				if gotCanon != want {
					t.Errorf("[%s.%s] 默认值 %s，参考 %s", model, name, gotCanon, want)
				}
			}
		}
	})

	t.Run("validate", func(t *testing.T) {
		for _, item := range golden.Arr(cases, "validate_cases") {
			c := golden.Obj(item)
			id := golden.Str(c, "id")
			want := mustRecord(t, expected, "validate", id)
			modelName := golden.Str(c, "model")
			input, err := pyjson.Serialize(golden.Value(c, "input"))
			if err != nil {
				t.Fatal(err)
			}

			dump, parseErr := parseAndDump(modelName, []byte(input))
			if golden.Str(want, "result") == "error" {
				if parseErr == nil {
					t.Errorf("[%s] 期望报错，Go 却成功：%s", id, dump)
				}
				continue
			}
			if parseErr != nil {
				t.Fatalf("[%s] Go 报错 %v，参考成功", id, parseErr)
			}
			if got := pyjson.CanonicalString(dump); got != golden.Str(want, "dump_canon") {
				t.Errorf("[%s] dump 不一致\n  参考: %s\n  Go  : %s", id, golden.Str(want, "dump_canon"), got)
			}
			// 键序也要一致（Python 的 dump 保持字段声明序）
			wantKeys := golden.StrList(want, "keys")
			gotKeys := orderedKeys(t, dump)
			if strings.Join(gotKeys, ",") != strings.Join(wantKeys, ",") {
				t.Errorf("[%s] dump 键序不一致\n  参考: %v\n  Go  : %v", id, wantKeys, gotKeys)
			}
		}
	})
}

// parseAndDump 解析输入并把实例 dump 成 `*pyjson.Object`（等价 model_dump(mode="json")）。
func parseAndDump(modelName string, input []byte) (*pyjson.Object, error) {
	var raw []byte
	switch modelName {
	case "HealthTarget":
		value, err := models.ParseHealthTarget(input)
		if err != nil {
			return nil, err
		}
		raw, err = json.Marshal(value)
		if err != nil {
			return nil, err
		}
	case "ProjectProfile", "ProfileInput":
		value, err := models.ParseProjectProfile(input)
		if err != nil {
			return nil, err
		}
		raw, err = json.Marshal(value)
		if err != nil {
			return nil, err
		}
	case "EnvFingerprint":
		value, err := models.ParseEnvFingerprint(input)
		if err != nil {
			return nil, err
		}
		raw, err = json.Marshal(value)
		if err != nil {
			return nil, err
		}
	default:
		return nil, &modelsError{"未知模型：" + modelName}
	}
	parsed, err := pyjson.Decode(raw)
	if err != nil {
		return nil, err
	}
	obj, ok := parsed.(*pyjson.Object)
	if !ok {
		return nil, &modelsError{"dump 不是对象"}
	}
	return obj, nil
}

type modelsError struct{ msg string }

func (e *modelsError) Error() string { return e.msg }

// structKeys 用"零值 dump 的键序"代表 struct 的字段声明序。
func structKeys(t *testing.T, model string) []string {
	t.Helper()
	var raw []byte
	switch model {
	case "HealthTarget":
		raw, _ = json.Marshal(models.NewHealthTarget())
	case "ProjectProfile":
		raw, _ = json.Marshal(models.NewProjectProfile("x"))
	case "EnvFingerprint":
		raw, _ = json.Marshal(models.NewEnvFingerprint())
	default:
		t.Fatalf("未知模型 %s", model)
	}
	dump, err := pyjson.Decode(raw)
	if err != nil {
		t.Fatal(err)
	}
	obj, _ := dump.(*pyjson.Object)
	keys := make([]string, 0, obj.Len())
	for _, f := range obj.Fields() {
		keys = append(keys, f.Key)
	}
	return keys
}

// fieldValue 取构造函数实例里某个字段的原值（用 JSON 往返取，避免反射写一堆 switch）。
func fieldValue(instance any, name string) any {
	raw, err := json.Marshal(instance)
	if err != nil {
		return nil
	}
	dump, err := pyjson.Decode(raw)
	if err != nil {
		return nil
	}
	obj, _ := dump.(*pyjson.Object)
	if obj == nil {
		return nil
	}
	value, _ := obj.Get(name)
	return value
}

// orderedKeys 取对象的键序（dump 的键序 == Python 的字段声明序）。
func orderedKeys(t *testing.T, obj *pyjson.Object) []string {
	t.Helper()
	keys := make([]string, 0, obj.Len())
	for _, f := range obj.Fields() {
		keys = append(keys, f.Key)
	}
	return keys
}

func mustRecord(t *testing.T, expected *pyjson.Object, group, id string) *pyjson.Object {
	t.Helper()
	groupObj := golden.Obj(golden.Value(expected, group))
	if groupObj == nil {
		t.Fatalf("expected.json 里没有分组 %q", group)
	}
	record := golden.Obj(golden.Value(groupObj, id))
	if record == nil {
		t.Fatalf("expected.json 的 %s 里没有用例 %q", group, id)
	}
	return record
}
