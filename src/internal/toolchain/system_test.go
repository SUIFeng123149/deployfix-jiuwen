package toolchain_test

import (
	"strings"
	"testing"

	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/toolchain"
)

// productionDeps 造一份生产装配（闸门关着，工具链表是真表）。
func productionDeps() toolchain.Deps {
	return toolchain.System(toolchain.SystemOptions{
		GateEnv: func(string) string { return "" },
		Specs:   toolchain.NewSpecsState(toolchain.LoadSpecs),
	})
}

func TestProductionDepsHasEveryInjectionPoint(t *testing.T) {
	deps := productionDeps()
	points := []struct {
		name    string
		missing bool
	}{
		{"Which", deps.Which == nil},
		{"FS", deps.FS == nil},
		{"WriteFS", deps.WriteFS == nil},
		{"ReadBytes", deps.ReadBytes == nil},
		{"ReadText", deps.ReadText == nil},
		{"Chmod", deps.Chmod == nil},
		{"StatMode", deps.StatMode == nil},
		{"Downloader", deps.Downloader == nil},
		{"FetchText", deps.FetchText == nil},
		{"Extractor", deps.Extractor == nil},
		{"ExpandUser", deps.ExpandUser == nil},
		{"Platform.System", deps.Platform.System == nil},
		{"Platform.Machine", deps.Platform.Machine == nil},
		{"Runner", deps.Runner == nil},
		{"Specs", deps.Specs == nil},
		{"HostOS", deps.HostOS == nil},
		{"CRLF", deps.CRLF == nil},
		{"Environ", deps.Environ == nil},
		{"PathSep", deps.PathSep == ""},
	}
	missing := []string{}
	for _, point := range points {
		if point.missing {
			missing = append(missing, point.name)
		}
	}
	if len(missing) > 0 {
		t.Fatalf("生产装配缺 %d/%d 个注入点：%s（§10.4 第 43 条：兜底桩 = 假结论）",
			len(missing), len(points), strings.Join(missing, "、"))
	}
	if len(points) != 19 {
		t.Fatalf("装配点清单应当是 19 项（与 Deps.Require() 同步），实际 %d", len(points))
	}
	var absent toolchain.Runner
	var boxed any = absent
	if boxed == nil {
		t.Fatal("值为 nil 的函数装箱进 any 之后应当**不等于** nil（§10.4 第 69 条）")
	}
}

func TestSystemRequiresEveryInjectionPoint(t *testing.T) {
	complete := productionDeps()
	cases := []struct {
		name string
		drop func(*toolchain.Deps)
	}{
		{"Which", func(d *toolchain.Deps) { d.Which = nil }},
		{"FS", func(d *toolchain.Deps) { d.FS = nil }},
		{"WriteFS", func(d *toolchain.Deps) { d.WriteFS = nil }},
		{"ReadBytes", func(d *toolchain.Deps) { d.ReadBytes = nil }},
		{"ReadText", func(d *toolchain.Deps) { d.ReadText = nil }},
		{"Chmod", func(d *toolchain.Deps) { d.Chmod = nil }},
		{"StatMode", func(d *toolchain.Deps) { d.StatMode = nil }},
		{"Downloader", func(d *toolchain.Deps) { d.Downloader = nil }},
		{"FetchText", func(d *toolchain.Deps) { d.FetchText = nil }},
		{"Extractor", func(d *toolchain.Deps) { d.Extractor = nil }},
		{"ExpandUser", func(d *toolchain.Deps) { d.ExpandUser = nil }},
		{"Platform.System", func(d *toolchain.Deps) { d.Platform.System = nil }},
		{"Platform.Machine", func(d *toolchain.Deps) { d.Platform.Machine = nil }},
		{"Runner", func(d *toolchain.Deps) { d.Runner = nil }},
		{"Specs", func(d *toolchain.Deps) { d.Specs = nil }},
		{"HostOS", func(d *toolchain.Deps) { d.HostOS = nil }},
		{"CRLF", func(d *toolchain.Deps) { d.CRLF = nil }},
		{"Environ", func(d *toolchain.Deps) { d.Environ = nil }},
		{"PathSep", func(d *toolchain.Deps) { d.PathSep = "" }},
	}
	for _, item := range cases {
		item := item
		t.Run(item.name, func(t *testing.T) {
			broken := complete
			item.drop(&broken)
			defer func() {
				recovered := recover()
				if recovered == nil {
					t.Fatalf("缺 %s 时 Require() 应当 panic", item.name)
				}
				message, _ := recovered.(string)
				if !strings.Contains(message, item.name) {
					t.Fatalf("panic 文案应当点名 %s：%v", item.name, recovered)
				}
			}()
			_ = broken.Require()
		})
	}
}

func TestLoadSpecsKeepsFileOrder(t *testing.T) {
	specs, err := toolchain.LoadSpecs()
	if err != nil {
		t.Fatalf("真读工具链表失败：%v", err)
	}
	want := []string{"maven", "gradle", "java", "node", "go", "python", "cargo", "dotnet",
		"php", "ruby", "make"}
	if strings.Join(specs.Keys, ",") != strings.Join(want, ",") {
		t.Fatalf("表顺序应当是文件里的声明序 %v，实际 %v（按键排序会得到另一份顺序）",
			want, specs.Keys)
	}
	if specs.Len() != len(want) {
		t.Fatalf("表里应当有 %d 条，实际 %d", len(want), specs.Len())
	}
	// 多版本表也要按声明序（java 声明了 8/11/17/21）。
	java, _ := specs.Get("java")
	if got := strings.Join(toolchain.SupportedVersions(java), ","); got != "8,11,17,21" {
		t.Fatalf("java 的可装版本应当是声明序 8,11,17,21，实际 %s", got)
	}
}

func TestDumpKeepsDeclarationOrder(t *testing.T) {
	specs, err := toolchain.LoadSpecs()
	if err != nil {
		t.Fatalf("真读工具链表失败：%v", err)
	}
	maven, _ := specs.Get("maven")
	compareFieldOrder(t, "Spec", fieldKeys(maven.Dump()), []string{
		"key", "title", "version", "min_version", "requires", "archive", "strip_components",
		"bin", "executable", "version_re", "probe", "sha512", "urls", "container_image",
		"container_tool", "container_home", "version_urls",
	})
	plan := &toolchain.Plan{Key: "maven", Title: "Apache Maven", Kind: "install", Detail: "d"}
	compareFieldOrder(t, "Plan", fieldKeys(plan.Dump()), []string{
		"key", "title", "kind", "detail", "bin_dir", "host_version", "user_version",
		"container_image", "installable", "wrapper", "notes",
	})
}

func TestConfigSectionAcceptsBothContainers(t *testing.T) {
	deps := productionDeps()
	asMap := map[string]any{"toolchain": map[string]any{"dir": "~/from-both"}}
	asObject := map[string]any{"toolchain": pyjson.NewObjectFrom(
		pyjson.F("dir", "~/from-both"))}
	fromMap := toolchain.ToolsDir(deps, asMap)
	fromObject := toolchain.ToolsDir(deps, asObject)
	if fromMap != fromObject {
		t.Fatalf("两种容器的结果应当一致：map=%q object=%q", fromMap, fromObject)
	}
	if !strings.HasSuffix(fromMap, "/from-both") {
		t.Fatalf("自定义目录没被读出来（%q）—— 段被静默读空了", fromMap)
	}
	if !toolchain.AutoInstallEnabled(asMap) {
		t.Error("缺 auto_install 键时应当默认开着")
	}
	if toolchain.AutoInstallEnabled(map[string]any{"toolchain": pyjson.NewObjectFrom(
		pyjson.F("auto_install", false))}) {
		t.Error("`*pyjson.Object` 形态的 `auto_install = false` 必须被认出来")
	}
}

func TestProductionResolveOnRealTable(t *testing.T) {
	plan, err := toolchain.Resolve(productionDeps(), "maven", nil, map[string]any{},
		toolchain.ResolveOptions{})
	if err != nil {
		t.Fatalf("真表上 Resolve 报错：%v", err)
	}
	if plan == nil {
		t.Fatal("真表里应当有 maven")
	}
	valid := map[string]bool{"wrapper": true, "host": true, "user": true, "install": true,
		"container": true, "none": true}
	if !valid[plan.Kind] {
		t.Fatalf("kind 应当是六级策略里的一个，实际 %q", plan.Kind)
	}
	if plan.HostVersion != nil {
		t.Fatalf("闸门关着时不该探到版本，实际 %q", *plan.HostVersion)
	}
	if plan.Kind == "host" && !strings.Contains(plan.Detail, "（版本未知）") {
		t.Fatalf("走 T1 时 detail 应当如实写「（版本未知）」，实际 %q", plan.Detail)
	}
	for _, note := range plan.Notes {
		if strings.Contains(note, "< 要求") {
			t.Fatalf("闸门关着时不该出现「版本不够」的结论：%q", note)
		}
	}
}

// ── 小工具 ───────────────────────────────────────────────────────────────────

func fieldKeys(obj *pyjson.Object) []string {
	out := []string{}
	for _, field := range obj.Fields() {
		out = append(out, field.Key)
	}
	return out
}

func compareFieldOrder(t *testing.T, label string, got []string, want []string) {
	t.Helper()
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("%s 的键序不对：\n  期望 %v\n  实际 %v", label, want, got)
	}
}
