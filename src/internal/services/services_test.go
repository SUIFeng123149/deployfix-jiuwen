package services_test

import (
	"strings"
	"testing"

	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/services"
)

// 不变量测试（金标之外的那一半）：金标钉的是"和参考实现一样"，这里钉的是"自己别自相矛盾"。
// 这些断言在改镜像/加组件时最容易红，红了通常说明漏改了一处（铁律 4：单一事实来源）。

func TestServiceOrderCoversEverySpec(t *testing.T) {
	seen := map[string]bool{}
	for _, key := range services.ServiceOrder {
		if seen[key] {
			t.Errorf("声明顺序里 %q 出现了两次", key)
		}
		seen[key] = true
		spec, ok := services.Services[key]
		if !ok {
			t.Errorf("声明顺序里的 %q 没有对应的 ServiceSpec", key)
			continue
		}
		if spec.Key != key {
			t.Errorf("%q 的 spec.key 是 %q（两处要一致）", key, spec.Key)
		}
		if len(spec.Ports) == 0 {
			t.Errorf("%q 没有端口（primary_port 会变成 None）", key)
		}
		if spec.Title == "" || spec.Category == "" {
			t.Errorf("%q 缺 title/category", key)
		}
	}
	for key := range services.Services {
		if !seen[key] {
			t.Errorf("Services 里的 %q 不在声明顺序里（界面顺序会不稳定）", key)
		}
	}
}

func TestImagesComeFromVersionsTable(t *testing.T) {
	images := services.Images()
	if len(images) == 0 {
		t.Fatal("镜像表是空的（versions.toml 没解析出来）")
	}
	for _, key := range services.ServiceOrder {
		spec := services.Services[key]
		want := images[key]
		if spec.Image != want {
			t.Errorf("%q 的 spec.image=%q，但 versions.toml 里是 %q（单一事实来源被绕过）",
				key, spec.Image, want)
		}
		if strings.HasSuffix(spec.Image, ":latest") {
			t.Errorf("%q 用了 :latest（铁律 4 禁止）", key)
		}
	}
	if _, ok := images["flink"]; ok {
		t.Error("flink 不该出现在 [images] 里（它的镜像 tag 由脚手架按版本渲染）")
	}
}

func TestDepKeysAreDebuggable(t *testing.T) {
	if len(services.DepKeys) != 16 {
		t.Errorf("依赖编排组件应为 16 类，实际 %d：%v", len(services.DepKeys), services.DepKeys)
	}
	for _, key := range services.DepKeys {
		spec := services.Services[key]
		if spec.Image == "" || !spec.Dep {
			t.Errorf("%q 不该出现在 DEP_KEYS（image=%q dep=%v）", key, spec.Image, spec.Dep)
		}
	}
	for _, key := range services.ServiceOrder {
		spec := services.Services[key]
		want := spec.Image != "" && spec.Dep
		got := contains(services.DepKeys, key)
		if got != want {
			t.Errorf("%q 的 DEP_KEYS 归属不对：want %v got %v", key, want, got)
		}
	}
	if contains(services.DepKeys, "flink") {
		t.Error("flink 是脚手架专用（dep=False），不该进依赖编排")
	}
}

func TestAccessorsNormalizeKey(t *testing.T) {
	for _, key := range []string{"MySQL", " mysql ", "\tMySql\n", "  mysql"} {
		spec := services.ServiceSpecFor(key)
		if spec == nil || spec.Key != "mysql" {
			t.Errorf("ServiceSpecFor(%q) 没做 strip+lower：%+v", key, spec)
		}
		if port := services.PrimaryPort(key); port == nil || *port != 3306 {
			t.Errorf("PrimaryPort(%q) 不对：%v", key, port)
		}
		if got := services.ImageFor(key); got != "mysql:8.0" {
			t.Errorf("ImageFor(%q)=%q", key, got)
		}
	}
	if spec := services.ServiceSpecFor("nope"); spec != nil {
		t.Errorf("未知 key 应返回 nil，得到 %+v", spec)
	}
	if port := services.PrimaryPort("nope"); port != nil {
		t.Errorf("未知 key 的主端口应为 nil，得到 %v", *port)
	}
	if got := services.SpecImage("nope"); got != "" {
		t.Errorf("未知 key 的 spec_image 应为空，得到 %q", got)
	}
	if got := services.ImageFor("nope"); got != "" {
		t.Errorf("未知 key 的 image_for 应为空，得到 %q", got)
	}
}

func TestVersionTableAccessors(t *testing.T) {
	choices := services.VersionChoices("flink")
	if len(choices) < 2 {
		t.Fatalf("flink 是多版本组件，choices=%v", choices)
	}
	if got := services.DefaultVersion("flink"); got != choices[0] {
		t.Errorf("默认版本 %q 不在候选里（%v）", got, choices)
	}
	if got := services.VersionChoices("mysql"); len(got) != 0 {
		t.Errorf("单版本组件不该有 versions 段：%v", got)
	}
	if got := services.DefaultVersion("mysql"); got != "" {
		t.Errorf("单版本组件不该有 default：%q", got)
	}
	// key 同样要 strip+lower（上层传进来的可能是用户输入）。
	if got := services.DefaultVersion("  Flink "); got != choices[0] {
		t.Errorf("DefaultVersion 没做 strip+lower：%q", got)
	}
}

func TestRenderPlaceholdersKeepsForeignBraces(t *testing.T) {
	cases := []struct {
		text   string
		values map[string]any
		want   string
	}{
		{"db.runCommand({ping:1}).ok", nil, "db.runCommand({ping:1}).ok"},
		{"image: ${TAG}", nil, "image: ${TAG}"},
		{"-P {MSSQL_SA_PASSWORD} -Q", map[string]any{"MSSQL_SA_PASSWORD": "p@ss"}, "-P p@ss -Q"},
		{"port={PORT}", map[string]any{"PORT": 8080}, "port=8080"},
		{"{A}-{A}", map[string]any{"A": 1}, "1-1"},
		{"keep {THIS}", map[string]any{"OTHER": 1}, "keep {THIS}"},
		{"{a-b} {1a} {}", nil, "{a-b} {1a} {}"},
		{"{FLAG} {NONE}", map[string]any{"FLAG": true, "NONE": nil}, "True None"},
	}
	for _, c := range cases {
		if got := services.RenderPlaceholders(c.text, c.values); got != c.want {
			t.Errorf("RenderPlaceholders(%q)=%q，want %q", c.text, got, c.want)
		}
	}
}

func TestSpecDumpUsesEmptyContainers(t *testing.T) {
	// Python 的 aliases 默认是 `()` → `list(...)` 是 `[]`；Go 里 nil 切片会序列化成 null。
	dump := pyjson.CanonicalString(services.SpecDump(services.Services["mysql"]))
	if strings.Contains(dump, "null") {
		t.Errorf("spec dump 里出现了 null（空容器要序列化成 []）: %s", dump)
	}
	if !strings.Contains(dump, `"aliases":[]`) {
		t.Errorf("aliases 应为空数组: %s", dump)
	}
	if !strings.Contains(dump, `"health":{`) {
		t.Errorf("mysql 有健康探测: %s", dump)
	}
	if !strings.Contains(pyjson.CanonicalString(services.SpecDump(services.Services["redis"])), `"health":null`) {
		t.Error("redis 没有健康探测，应为 null")
	}
}

func TestResourcesAreParseable(t *testing.T) {
	for _, name := range []string{"versions.toml", "toolchains.toml", "container_backends.toml"} {
		parsed, err := services.ParsedResource(name)
		if err != nil {
			t.Errorf("解析 %s 失败：%v", name, err)
			continue
		}
		if len(parsed) == 0 {
			t.Errorf("%s 解析出来是空的", name)
		}
	}
	if _, err := services.ParsedResource("nope.toml"); err == nil {
		t.Error("未知资源表应当报错")
	}
}

func contains(items []string, want string) bool {
	for _, item := range items {
		if item == want {
			return true
		}
	}
	return false
}
