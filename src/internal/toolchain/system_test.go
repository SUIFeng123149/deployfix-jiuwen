package toolchain_test

import (
	"strings"
	"testing"

	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/toolchain"
)

// 生产装配与其他"金标看不见"的那几处（P2 第十二块）。
//
// 金标与前面那些单测里，注入点**永远是注入的** —— 于是"生产装配漏一处"在它们眼里完全看不见
// （§10.4 第 33/43 条：兜底桩会给出"看着像成功"的假结论，一路到真机才发现）。这里补上那一层。
//
// **闸门全部关着**（`GateEnv` 传"全空"）：一次子进程都不起（这台机器经不起真起探测进程）。

// productionDeps 造一份生产装配（闸门关着，工具链表是真表）。
func productionDeps() toolchain.Deps {
	return toolchain.System(toolchain.SystemOptions{
		GateEnv: func(string) string { return "" },
		Specs:   toolchain.NewSpecsState(toolchain.LoadSpecs),
	})
}

// 装配守卫：**19 个注入点一个都不能缺**（缺哪个就点名哪个）。
//
// 为什么必须逐项写：Go 里"值为 nil 的函数"装箱进 `any` 之后**类型非空** → 判空永远为假，
// 整张清单会静默失效（§10.4 第 69 条，能力表那批踩过）。下面那条装箱演示把坑也钉住。
//
// 19 = 探侧面 7 个（Which/FS/ExpandUser/Platform×2/Runner/Specs）+ 安装面 12 个
// （WriteFS/ReadBytes/ReadText/Chmod/StatMode/Downloader/FetchText/Extractor/HostOS/CRLF/
// Environ/PathSep）。安装面那几个尤其危险：兜底桩会让"装好了"变成一句空话
// （缺 WriteFS → shim 不写、缺 Chmod → shim 不可执行、缺 Extractor → 解包静默无事发生）。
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
	// 装箱判空看不见缺口 —— 这正是上面必须逐项写的原因。
	var absent toolchain.Runner
	var boxed any = absent
	if boxed == nil {
		t.Fatal("值为 nil 的函数装箱进 any 之后应当**不等于** nil（§10.4 第 69 条）")
	}
}

// `Require()` 缺哪个点名哪个（逐项 drop 一遍）。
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

// 工具链表的**文件顺序**必须保住（`CanonicalString` 会按键排序，看不见顺序）。
//
// 为什么它重要：`Keys` 的顺序决定 `list_installed` / `toolchain_env` 的遍历顺序（用户可见），
// 而 Go 的 map 迭代是随机的 —— 只能从 TOML 元数据里取（同 `capabilities.LoadBackends`）。
func TestLoadSpecsKeepsFileOrder(t *testing.T) {
	specs, err := toolchain.LoadSpecs()
	if err != nil {
		t.Fatalf("真读工具链表失败：%v", err)
	}
	// v0.56.145：补上 cargo / dotnet / php（NEED_MAP 早就点名，表里一直没有）。
	// v0.56.186（M2 的 A7 / E3）：再补 ruby 与 make —— 两条都只有 T1 + T3（`urls = []`），
	// 理由写在 toml 那两段的注释里（ruby 官方只发源码 tar.xz；make 归发行版包管理器）。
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

// `Spec.Dump()` / `Plan.Dump()` 的**键序** = dataclass 声明序（金标比对走 `CanonicalString`，
// 它会按键排序 —— 顺序类契约只能由单测钉住，§10.4 第 49 条）。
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

// 配置段**两种容器都要认**（§10.4 第 76 条）：从 TOML 来是 `map[string]any`，
// 从 HTTP 请求体/能力表来是 `*pyjson.Object`（`capabilities.mapOf` 只转顶层，嵌套原样带过来）。
// 只认一种会让段**静默变空** —— 于是"自动安装开着"被读成"没开"，用户看到的结论全跑偏。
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

// 生产装配出来的 deps 在真表上**跑得通**，而且闸门关着时给的是"没探到版本"那条既有分支
// （`HostVersion` 为 nil，`Detail` 里写明"版本未知"）——绝不是任何"版本不够"的假结论。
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
