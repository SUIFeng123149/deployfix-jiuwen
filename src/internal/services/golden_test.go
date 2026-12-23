package services_test

import (
	"strconv"
	"strings"
	"testing"

	"deployfix/src/internal/golden"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/services"
)

// 服务定义金标对账（阶段二）：把"同一批组件"逐字段钉在参考实现上。
//
// 比对方式（docs/dev/go-architecture.md §10.2）：构造方向按**规范化文本**比 —— 键序无关、
// 数字按值比（`retries` 在 Python 是 int、在 Go 是 int，键序也可能不同）。
// 三个资源表另按 **sha256 逐字节**比（它们会被 embed 进二进制，差一个字节就是差一个镜像）。
func TestGoldenServices(t *testing.T) {
	cases, expected, err := golden.Load("services")
	if err != nil {
		t.Fatalf("装载金标失败：%v", err)
	}

	t.Run("resources_sha256", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "resources_sha256"))
		if want == nil {
			t.Fatal("expected.json 里没有 resources_sha256")
		}
		for _, name := range []string{"versions.toml", "toolchains.toml", "container_backends.toml"} {
			raw, ok := services.Resources[name]
			if !ok {
				t.Errorf("Go 侧没有 embed %s", name)
				continue
			}
			if got, wantSha := golden.Sha256Hex([]byte(raw)), golden.Str(want, name); got != wantSha {
				t.Errorf("%s 与参考实现不一致（embed 的不是同一份资源）\n  参考: %s\n  Go  : %s",
					name, wantSha, got)
			}
		}
	})

	t.Run("images", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "images"))
		got := services.Images()
		if len(got) != want.Len() {
			t.Errorf("镜像表条目数不一致：参考 %d，Go %d", want.Len(), len(got))
		}
		for _, field := range want.Fields() {
			value, ok := got[field.Key]
			if !ok {
				t.Errorf("Go 侧缺少镜像 %q", field.Key)
			} else if wantValue, _ := field.Value.(string); value != wantValue {
				t.Errorf("镜像 %s 不一致：参考 %q，Go %q", field.Key, wantValue, value)
			}
		}
	})

	t.Run("declaration_order", func(t *testing.T) {
		want := golden.StrList(expected, "services_canon_keys")
		if strings.Join(services.ServiceOrder, ",") != strings.Join(want, ",") {
			t.Errorf("声明顺序不一致（DEP_KEYS 与界面展示都依赖它）\n  参考: %v\n  Go  : %v",
				want, services.ServiceOrder)
		}
		if len(services.Services) != len(want) {
			t.Errorf("组件数不一致：参考 %d，Go %d", len(want), len(services.Services))
		}
	})

	t.Run("specs", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "services"))
		for _, key := range golden.StrList(expected, "services_canon_keys") {
			spec, ok := services.Services[key]
			if !ok {
				t.Errorf("Go 侧没有组件 %q", key)
				continue
			}
			compareJSON(t, "spec "+key, services.SpecDump(spec), golden.Value(want, key))
		}
	})

	t.Run("dep_keys", func(t *testing.T) {
		want := golden.StrList(expected, "dep_keys")
		if strings.Join(services.DepKeys, ",") != strings.Join(want, ",") {
			t.Errorf("依赖编排组件清单不一致（有镜像 且 dep=True）\n  参考: %v\n  Go  : %v",
				want, services.DepKeys)
		}
	})

	t.Run("accessor", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "accessor"))
		for _, raw := range golden.Arr(cases, "accessor_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			t.Run(id, func(t *testing.T) {
				compareJSON(t, id, accessorResult(golden.Str(c, "fn"), golden.Str(c, "key")),
					golden.Value(want, id))
			})
		}
	})

	t.Run("placeholder", func(t *testing.T) {
		want := golden.Obj(golden.Value(expected, "placeholder"))
		for _, raw := range golden.Arr(cases, "placeholder_cases") {
			c := golden.Obj(raw)
			id := golden.Str(c, "id")
			t.Run(id, func(t *testing.T) {
				got := services.RenderPlaceholders(golden.Str(c, "text"),
					valuesOf(golden.Obj(golden.Value(c, "values"))))
				wantText := golden.Str(golden.Obj(golden.Value(want, id)), "text")
				if got != wantText {
					t.Errorf("渲染结果不一致\n  参考: %q\n  Go  : %q", wantText, got)
				}
			})
		}
	})
}

// accessorResult 复刻 regen.py 的 run_accessor：结果折成同一套形状再比。
func accessorResult(fn, key string) *pyjson.Object {
	switch fn {
	case "service_spec":
		spec := services.ServiceSpecFor(key)
		if spec == nil {
			return pyjson.NewObjectFrom(pyjson.F("result", "none"))
		}
		return pyjson.NewObjectFrom(pyjson.F("result", "spec"),
			pyjson.F("spec", services.SpecDump(*spec)))
	case "primary_port":
		port := services.PrimaryPort(key)
		if port == nil {
			return pyjson.NewObjectFrom(pyjson.F("result", "none"))
		}
		return pyjson.NewObjectFrom(pyjson.F("result", "scalar"), pyjson.F("value", strconv.Itoa(*port)))
	case "spec_image":
		return pyjson.NewObjectFrom(pyjson.F("result", "scalar"),
			pyjson.F("value", services.SpecImage(key)))
	case "image_for":
		return pyjson.NewObjectFrom(pyjson.F("result", "scalar"),
			pyjson.F("value", services.ImageFor(key)))
	case "default_version":
		return pyjson.NewObjectFrom(pyjson.F("result", "scalar"),
			pyjson.F("value", services.DefaultVersion(key)))
	case "version_choices":
		choices := services.VersionChoices(key)
		values := make([]any, len(choices))
		for i, item := range choices {
			values[i] = item
		}
		return pyjson.NewObjectFrom(pyjson.F("result", "tuple"), pyjson.F("value", values))
	default:
		panic("金标里出现未知函数：" + fn)
	}
}

// compareJSON 按规范化文本比（键序无关、数字按值）。
func compareJSON(t *testing.T, label string, got any, want any) {
	t.Helper()
	gotText := pyjson.CanonicalString(got)
	wantText := pyjson.CanonicalString(want)
	if gotText != wantText {
		t.Errorf("%s 与参考实现不一致\n  参考: %s\n  Go  : %s", label, wantText, gotText)
	}
}

// valuesOf 把 cases.json 里的 `values`（保序对象）折成占位符替换用的 map。
func valuesOf(obj *pyjson.Object) map[string]any {
	out := map[string]any{}
	if obj == nil {
		return out
	}
	for _, field := range obj.Fields() {
		out[field.Key] = field.Value
	}
	return out
}
