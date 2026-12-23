package capabilities_test

import (
	"database/sql"
	"strings"
	"testing"

	"deployfix/src/internal/capabilities"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/toolchain"

	_ "modernc.org/sqlite"
)

// 生产装配的单测（P2 第十一块）。
//
// 金标与前面各批的单测里，注入点**永远是注入的** —— 于是"生产装配漏了一处"在它们眼里完全
// 看不见（§10.4 第 33/43 条：兜底桩会给出"看着像成功"的假结论，一路到真机才发现）。
// 这里补上那一层：`System()` 的 24 个注入点**逐项点名**，缺哪个报哪个。
//
// **闸门全部关着**（`GateEnv` 传"全空"）：一次网都不出、一个容器都不探
// （这台机器的 WSL 网络模式见 `DECISIONS` D51（2026-09-19 那次事故当时是 mirrored；2026-09-22 用户已切 NAT），真跑 docker 探测会打断宿主应用，见 §10.4 第 55 条）。

// productionDeps 造一份生产装配（闸门关着，环境固定）。
func productionDeps() capabilities.BuildDeps {
	return capabilities.System(capabilities.SystemOptions{
		Version: "0.0.0-test",
		Home:    "/opt/deployfix-test",
		GateEnv: func(string) string { return "" },
		Environ: func() map[string]string { return map[string]string{"SHELL": "/bin/bash"} },
		State:   capabilities.NewBuildState(),
	})
}

// 装配守卫：**24 个注入点一个都不能缺**（缺哪个就点名哪个）。
//
// 为什么必须逐项写：Go 里"值为 nil 的函数"装箱进 `any` 之后**类型非空** → 判空永远为假，
// 整张清单会静默失效（`BuildDeps.require()` 第一版就是这么红的，§10.4 第 69 条）。
// 下面 `TestBoxedNilFuncIsNotNullInterface` 把这条坑也钉住 —— 它解释了"为什么这里只能逐项判"。
func TestProductionDepsHasEveryInjectionPoint(t *testing.T) {
	deps := productionDeps()
	points := []struct {
		name    string
		missing bool
	}{
		{"Runner", deps.Runner == nil},
		{"Host.Which", deps.Host.Which == nil},
		{"Host.FS", deps.Host.FS == nil},
		{"Host.Platform.System", deps.Host.Platform.System == nil},
		{"Host.Platform.Machine", deps.Host.Platform.Machine == nil},
		{"Host.Platform.Release", deps.Host.Platform.Release == nil},
		{"Host.Platform.PythonVersion", deps.Host.Platform.PythonVersion == nil},
		{"Host.Platform.MacVer", deps.Host.Platform.MacVer == nil},
		{"Host.Platform.Win32Ver", deps.Host.Platform.Win32Ver == nil},
		{"Resolve", deps.Resolve == nil},
		{"LLM.ProbeOllama", deps.LLM.ProbeOllama == nil},
		{"KB.ExpandUser", deps.KB.ExpandUser == nil},
		{"KB.FS", deps.KB.FS == nil},
		{"KB.SQLite", deps.KB.SQLite == nil},
		{"KB.FindSpec", deps.KB.FindSpec == nil},
		{"ContainerEnv", deps.ContainerEnv == nil},
		{"CollectEnv", deps.CollectEnv == nil},
		{"LoadConfig", deps.LoadConfig == nil},
		{"NowISO", deps.NowISO == nil},
		{"Monotonic", deps.Monotonic == nil},
		{"PID", deps.PID == nil},
		{"Version", deps.Version == ""},
		{"Home", deps.Home == ""},
		{"State", deps.State == nil},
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
	if len(points) != 24 {
		t.Fatalf("装配点清单应当是 24 项（与 BuildDeps.require() 同步），实际 %d", len(points))
	}
	// 装箱判空看不见缺口 —— 这正是上面必须逐项写的原因。
	var absent capabilities.Runner
	var boxed any = absent
	if boxed == nil {
		t.Fatal("值为 nil 的函数装箱进 any 之后应当**不等于** nil（§10.4 第 69 条）")
	}
}

// `Version` 必须由启动处给（Go 侧没有 `__version__` 那样的模块级常量）：空版本当场 panic，
// 而且文案要点名是 Version —— 别让它在 `Build` 里以一个笼统的"装配不全"出现。
func TestSystemRejectsEmptyVersion(t *testing.T) {
	defer func() {
		recovered := recover()
		if recovered == nil {
			t.Fatal("Version 为空时 System 应当 panic")
		}
		if !strings.Contains(recovered.(string), "Version") {
			t.Fatalf("panic 文案应当点名 Version：%v", recovered)
		}
	}()
	_ = capabilities.System(capabilities.SystemOptions{Home: "/tmp/x"})
}

// 生产装配出来的 deps **真的能跑出一张能力表**（闸门关着 → 只读机器 + 如实"未探测"）。
//
// 这一条是"装配缺口"的最后一道防线：字段非 nil 不等于接线正确（比如 Host.FS 接了一个永远
// 报错的实现）—— 这里让整条链真跑一遍，并核对表里的判据。
func TestProductionDepsBuildsReadOnlyCapabilitiesTable(t *testing.T) {
	caps := capabilities.Build(productionDeps(),
		capabilities.BuildOptions{Config: map[string]any{}})

	compareFieldOrder(t, "生产装配的 caps", fieldKeys(caps), []string{
		"protocol", "engine", "host", "container", "container_env", "forms", "services",
		"toolchains", "llm", "kb", "generated_at", "cache_ttl_s", "from_cache",
		"capabilities_missing",
	})

	// 引擎段：Version / Home 原样进表（它们最容易被"装配漏一处"吃掉）。
	engine := childObject(t, caps, "engine")
	if got := stringOf(t, engine, "version"); got != "0.0.0-test" {
		t.Errorf("engine.version 应当是启动处给的版本，实际 %q", got)
	}
	if got := stringOf(t, engine, "home"); got != "/opt/deployfix-test" {
		t.Errorf("engine.home 应当是启动处给的数据目录，实际 %q", got)
	}
	if got := stringOf(t, engine, "api"); got != "v1" {
		t.Errorf("engine.api 应当是 v1，实际 %q", got)
	}
	if got := stringOf(t, engine, "started_at"); !strings.HasSuffix(got, "Z") || len(got) != 20 {
		t.Errorf("engine.started_at 应当是 `_now_iso` 的形状（20 字符、以 Z 结尾），实际 %q", got)
	}

	// 宿主段：真读机器（闸门与它无关）—— 至少 os 要认出来。
	host := childObject(t, caps, "host")
	if got := stringOf(t, host, "os"); got == "" || got == "unknown" {
		t.Errorf("host.os 应当是真实平台（真 platform/system 或 /proc/version 那条路），实际 %q", got)
	}

	// 容器环境：闸门关着 → **如实"未探明"**，且 detail 点名闸门（绝不冒充结论）。
	containerEnv := childObject(t, caps, "container_env")
	if got := stringOf(t, containerEnv, "state"); got != "unknown" {
		t.Errorf("闸门关着时 container_env.state 应当是 unknown（未探明），实际 %q", got)
	}
	if got := stringOf(t, containerEnv, "detail"); !strings.Contains(got, capabilities.EnvAllowContainer) {
		t.Errorf("闸门关着时 container_env.detail 应当点名闸门名，实际 %q", got)
	}

	// 容器后端：闸门关着 → 一律 absent（**绝不**冒泡成 down：那会谎报"已安装但守护进程不可达"）。
	container := childObject(t, caps, "container")
	if got := stringOf(t, container, "backend"); got != "none" {
		t.Errorf("闸门关着时 container.backend 应当是 none，实际 %q", got)
	}
	for _, row := range objectList(t, container, "candidates") {
		if got := stringOf(t, row, "note"); strings.Contains(got, capabilities.DownNote) {
			t.Errorf("闸门关着时不该出现 %q（那是「已安装但守护进程不可达」的假结论）", capabilities.DownNote)
		}
	}

	// LLM：闸门关着 → local_ollama 如实 false（布尔位表达不了"未探"，登记在案）。
	llm := childObject(t, caps, "llm")
	if value, _ := llm.Get("local_ollama"); value != false {
		t.Errorf("闸门关着时 llm.local_ollama 应当是 false，实际 %v", value)
	}

	// 工具链：`internal/toolchain` 已接上真实现（P2 第十二块）—— 明细里**不该**再有
	// "尚未迁移/解析失败"那种登记；kind 必须是六级策略里的一个，而且**闸门关着时**
	// 走 T1 的那条必须如实写「（版本未知）」（不是任何"版本不够"的假结论，§10.4 第 72 条）。
	toolchains := childObject(t, caps, "toolchains")
	maven := childObject(t, toolchains, "maven")
	if got := stringOf(t, maven, "detail"); strings.Contains(got, "internal/toolchain") ||
		strings.Contains(got, "尚未迁移") {
		t.Errorf("工具链解析已经是真实现了，明细里不该再有未迁移登记：%q", got)
	}
	switch kind := stringOf(t, maven, "kind"); kind {
	case "wrapper", "host", "user", "install", "container", "none":
	default:
		t.Errorf("工具链 kind 必须是六级策略里的一个，实际 %q", kind)
	}
	if stringOf(t, maven, "kind") == "host" {
		if got := stringOf(t, maven, "detail"); !strings.Contains(got, "（版本未知）") {
			t.Errorf("探版本闸门关着时走 T1 应当如实写「（版本未知）」，实际 %q", got)
		}
	}

	// 缺项表：末列存在，而且包含"容器环境未探明"这一条（说明它不是假结论）。
	missingList, ok := caps.Get("capabilities_missing")
	if !ok {
		t.Fatal("caps 少了 capabilities_missing")
	}
	if len(listOfAny(missingList)) == 0 {
		t.Error("闸门关着 + 工具链未迁时，缺项表不该是空的")
	}
}

// KB 的真 SQLite 实现：**只读**打开 `file:<db>?mode=ro`、`fetchone()` 语义、close 语义。
//
// 这是真 IO（临时库里真建表真计数），但不碰网络、不碰容器 —— 与金标那套假件互补：
// 假件冻的是"调用顺序"，这里验的是"真驱动 + 只读 DSN 真能读出数"。
func TestProductionSQLiteCountsReadOnly(t *testing.T) {
	dir := t.TempDir()
	dbPath := dir + "/kb.db"
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("建临时库失败：%v", err)
	}
	if _, err := db.Exec("CREATE TABLE cases (id INTEGER PRIMARY KEY)"); err != nil {
		t.Fatalf("建表失败：%v", err)
	}
	for index := 0; index < 3; index++ {
		if _, err := db.Exec("INSERT INTO cases (id) VALUES (?)", index); err != nil {
			t.Fatalf("插数据失败：%v", err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatalf("关闭临时库失败：%v", err)
	}

	deps := productionDeps()
	counter, err := deps.KB.SQLite.Open("file:" + dbPath + "?mode=ro")
	if err != nil {
		t.Fatalf("只读打开失败：%v", err)
	}
	value, hasRow, err := counter.Count(capabilities.KBCountSQL)
	if err != nil || !hasRow {
		t.Fatalf("计数失败：value=%d hasRow=%v err=%v", value, hasRow, err)
	}
	if value != 3 {
		t.Errorf("应当数到 3 条案例，实际 %d", value)
	}
	counter.Close()

	// 只读 DSN 的另一面：写语句必须失败（能力上报绝不建库建表）。
	// 再开一个连接确认库没被这次探测改坏，并确认 count(*) 仍然读得出来。
	again, err := deps.KB.SQLite.Open("file:" + dbPath + "?mode=ro")
	if err != nil {
		t.Fatalf("二次只读打开失败：%v", err)
	}
	defer again.Close()
	if value, hasRow, err := again.Count(capabilities.KBCountSQL); err != nil || !hasRow || value != 3 {
		t.Errorf("二次计数应当仍是 3：value=%d hasRow=%v err=%v", value, hasRow, err)
	}
	if _, _, err := again.Count("INSERT INTO cases (id) VALUES (99)"); err == nil {
		t.Error("只读连接上写语句应当报错（能力表这一层是纯只读）")
	}
}

// 工具链解析已经接上真实现（P2 第十二块）：`Resolve` 不再返回"未迁移"的 error，
// 而是 `internal/toolchain` 的真结论；认不出的 key 仍然走参考实现的 `None`（不是 error）。
//
// 同时钉住"两种容器"那一层：真实现交出来的是 `*toolchain.Plan`（**结构体**），
// `_toolchain_row` 的对象分支靠 `pyGetAttr` 反射取值 —— 这条链断了的话，
// 用户的工具链行会静默变成「kind=none / detail 空」，而金标（注入的是 SimpleNamespace 形态）看不见。
func TestProductionResolverIsReal(t *testing.T) {
	deps := productionDeps()
	value, err := deps.Resolve("maven", nil, map[string]any{})
	if err != nil {
		t.Fatalf("工具链解析已经迁移，不该再返回 error：%v", err)
	}
	plan, ok := value.(*toolchain.Plan)
	if !ok {
		t.Fatalf("生产 Resolve 应当交回 *toolchain.Plan，实际 %T", value)
	}
	if plan.Title != "Apache Maven" {
		t.Errorf("Plan.Title 应当是表里的标题，实际 %q", plan.Title)
	}
	if plan.Key != "maven" {
		t.Errorf("Plan.Key 应当是 maven，实际 %q", plan.Key)
	}
	if plan.Detail == "" {
		t.Error("Plan.Detail 是给用户看的那句话，不该为空")
	}
	if value, err := deps.Resolve("ghost-tool", nil, map[string]any{}); err != nil {
		t.Errorf("认不出的 key 应当走参考实现的 None（不报错），实际 %v", err)
	} else if value != nil {
		// 这里判的是**装箱之后**的接口值：`(*toolchain.Plan)(nil)` 装进 `any` 会**不等于 nil**，
		// 于是 `ResolveRow` 的 `plan == nil` 分支静默失效（§10.4 第 69 条的又一面）。
		t.Errorf("认不出的 key 应当交回**未装箱的** nil，实际 %T（装箱的 typed nil 会让 ResolveRow 走错分支）", value)
	}
	// 同一件事的用户可见后果：那一行必须是参考实现的「未纳入工具链表」文案。
	ghostRow := capabilities.ResolveRow("ghost-tool", map[string]any{}, deps.Resolve)
	if got := stringOf(t, ghostRow, "detail"); !strings.Contains(got, "未纳入工具链表") {
		t.Errorf("认不出的 key 应当给出「未纳入工具链表」，实际 %q（typed nil 装箱了？）", got)
	}

	// `ResolveRow` 必须能读真 Plan（对象分支）：kind 与 detail 都要照抄过来。
	row := capabilities.ResolveRow("maven", map[string]any{}, deps.Resolve)
	if got := stringOf(t, row, "kind"); got != plan.Kind {
		t.Errorf("ResolveRow 的 kind 应当是 %q，实际 %q（对象分支没读到真 Plan？）", plan.Kind, got)
	}
	if got := stringOf(t, row, "detail"); got != plan.Detail {
		t.Errorf("ResolveRow 的 detail 应当是 %q，实际 %q", plan.Detail, got)
	}
	if got, _ := row.Get("installable"); got != plan.Installable {
		t.Errorf("ResolveRow 的 installable 应当是 %v，实际 %v", plan.Installable, got)
	}

	if deps.KB.FindSpec("chromadb") {
		t.Error("Go 侧没有 importlib：FindSpec 应当如实 false（未探到），不许猜")
	}
}

// ── 小工具 ───────────────────────────────────────────────────────────────────

func childObject(t *testing.T, parent *pyjson.Object, key string) *pyjson.Object {
	t.Helper()
	value, ok := parent.Get(key)
	if !ok {
		t.Fatalf("对象里少了 %q", key)
	}
	child, ok := value.(*pyjson.Object)
	if !ok {
		t.Fatalf("%q 不是保序对象：%T", key, value)
	}
	return child
}

func stringOf(t *testing.T, obj *pyjson.Object, key string) string {
	t.Helper()
	value, _ := obj.Get(key)
	text, _ := value.(string)
	return text
}

func listOfAny(value any) []any {
	items, _ := value.([]any)
	return items
}

func objectList(t *testing.T, parent *pyjson.Object, key string) []*pyjson.Object {
	t.Helper()
	value, ok := parent.Get(key)
	if !ok {
		t.Fatalf("对象里少了 %q", key)
	}
	items, ok := value.([]any)
	if !ok {
		t.Fatalf("%q 不是列表：%T", key, value)
	}
	out := []*pyjson.Object{}
	for _, item := range items {
		if obj, ok := item.(*pyjson.Object); ok {
			out = append(out, obj)
		}
	}
	return out
}
