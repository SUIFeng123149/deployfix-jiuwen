package toolchain_test

import (
	"strings"
	"testing"

	"deployfix/src/internal/toolchain"
)

// 这两条是 v0.56.145（CURRENT.md 产品能力审查 P5「工具链扩表」）的回归面。
//
// 修之前的样子：`resolve.go` 的 NEED_MAP 点名了 cargo / dotnet / php，可表里没有对应的
// `[<key>]` 段 ⇒ `Resolve` 返回 (nil, nil) ⇒ `ResolveForProject` 直接跳过 ⇒ rust / dotnet /
// php 的 local 项目**一条工具链行都没有**。既不告诉用户"没装"，也不给容器兜底 ——
// 静默地少一层保护，比报错更糟。

// osLevelTools 是"不该由工具链表安装"的那几个：npm 随 node 一起来，make 归系统包管理器。
//
// v0.56.186（E3）：make 现在**有 spec 了**（容器兜底要它），所以它不再走这条豁免；
// 这条表只剩 npm。保留机制本身（下一次有什么"有 NEED_MAP 但不该进表"的，照样登记在这）。
var osLevelTools = map[string]bool{"npm": true}

// NEED_MAP 点名的每个工具，表里都要有对应的一条（或明确登记在 osLevelTools 里）。
func TestEveryToolNamedByTheNeedMapHasASpec(t *testing.T) {
	deps := productionDeps()
	specs, err := toolchain.LoadSpecs()
	if err != nil {
		t.Fatalf("真读工具链表失败：%v", err)
	}
	for kind, need := range toolchain.NeedMap {
		for _, key := range need.Tools {
			if osLevelTools[key] {
				continue
			}
			if _, ok := specs.Get(key); !ok {
				t.Fatalf("local 子类 %q 需要工具 %q，但 services/toolchains.toml 里没有这条 —— "+
					"Resolve 会返回 nil，这个子类在界面上会一行都没有", kind, key)
			}
		}
	}
	_ = deps
}

// 没有可下载归档的工具链，**不许**把结论说成"将自动安装"。
//
// v0.56.168 起 dotnet / php 有了版本级下载地址（`DECISIONS` D120），这条判据只剩 cargo
// （它拿不到一份能把 cargo 与 rustc 装齐的归档）；dotnet / php 的平台口径由下面两条钉住。
// 旧逻辑：`AutoInstallEnabled && 运行时齐` 就直接给 `install` ——「将自动安装 …」说出口之后，
// 用户点下去才在 `Install` 里撞见「没有可下载的 URL」。
func TestNoArchiveMeansNoInstallPromise(t *testing.T) {
	deps := productionDeps()
	dockerYes := true
	for _, key := range []string{"cargo"} {
		plan, err := toolchain.Resolve(deps, key, nil, map[string]any{},
			toolchain.ResolveOptions{DockerAvailable: &dockerYes})
		if err != nil || plan == nil {
			t.Fatalf("%s 应当解析出一条计划（表里有这条），实际 plan=%v err=%v", key, plan, err)
		}
		if plan.Kind != "container" {
			t.Fatalf("%s 没有可下载归档，应当落到容器兜底（container），实际 %q", key, plan.Kind)
		}
		if plan.Installable {
			t.Fatalf("%s 没有可下载归档，不该标成可自动安装", key)
		}
		joined := strings.Join(plan.Notes, " ")
		if !strings.Contains(joined, "没有登记可下载的归档") {
			t.Fatalf("%s 的 notes 应当说明「没有可下载归档」，实际 %q", key, joined)
		}
	}
}

// 登记了归档、但**本平台没有那一份**时，也不许许愿「将自动安装」。
//
// php 官方只发 Windows 包：Linux 上必须落到容器，并在 notes 里说清是「没有适用于本平台的那一份」，
// 而不是让用户点下去在下载/解包阶段撞墙（v0.56.168 之前就是这样）。
func TestWindowsOnlyArchiveDoesNotPromiseAnInstallOnLinux(t *testing.T) {
	deps := productionDeps()
	deps.Platform = toolchain.PlatformDeps{
		System:  func() string { return "Linux" },
		Machine: func() string { return "x86_64" },
	}
	dockerYes := true
	plan, err := toolchain.Resolve(deps, "php", nil, map[string]any{},
		toolchain.ResolveOptions{DockerAvailable: &dockerYes})
	if err != nil || plan == nil {
		t.Fatalf("php 应当解析出一条计划，实际 plan=%v err=%v", plan, err)
	}
	if plan.Kind != "container" || plan.Installable {
		t.Fatalf("Linux 上没有 php 的包，应当走容器且不可自动安装，实际 kind=%q installable=%v", plan.Kind, plan.Installable)
	}
	joined := strings.Join(plan.Notes, " ")
	if !strings.Contains(joined, "没有适用于本平台") {
		t.Fatalf("notes 应当说清「本平台没有那一份」，实际 %q", joined)
	}
}

// 反过来：dotnet 两个平台都登记了，Linux 上就应当**真的**许愿安装（别因为收紧过滤器而过度拒绝）。
func TestCrossPlatformArchiveStillPromisesAnInstallOnLinux(t *testing.T) {
	deps := productionDeps()
	deps.Platform = toolchain.PlatformDeps{
		System:  func() string { return "Linux" },
		Machine: func() string { return "x86_64" },
	}
	dockerYes := true
	plan, err := toolchain.Resolve(deps, "dotnet", nil, map[string]any{},
		toolchain.ResolveOptions{DockerAvailable: &dockerYes})
	if err != nil || plan == nil {
		t.Fatalf("dotnet 应当解析出一条计划，实际 plan=%v err=%v", plan, err)
	}
	if plan.Kind != "install" || !plan.Installable {
		t.Fatalf("Linux 上有 dotnet 的 tar.gz，应当可自动安装，实际 kind=%q installable=%v", plan.Kind, plan.Installable)
	}
	if !strings.Contains(plan.Detail, "将自动安装") {
		t.Fatalf("install 计划的 detail 应当说「将自动安装」，实际 %q", plan.Detail)
	}
}

// 容器也没有时给的是"中止"而不是"静默"：kind=none 且 detail 点名可执行文件。
func TestNoArchiveAndNoDockerEndsInAnExplicitStop(t *testing.T) {
	deps := productionDeps()
	dockerNo := false
	plan, err := toolchain.Resolve(deps, "cargo", nil, map[string]any{},
		toolchain.ResolveOptions{DockerAvailable: &dockerNo})
	if err != nil || plan == nil {
		t.Fatalf("应当给出中止计划，实际 plan=%v err=%v", plan, err)
	}
	if plan.Kind != "none" || !strings.Contains(plan.Detail, "cargo") {
		t.Fatalf("应当明确中止并点名 cargo，实际 kind=%q detail=%q", plan.Kind, plan.Detail)
	}
}

// ── E3（M2）：工具链表补齐的判据 ────────────────────────────────────────────
//
// 这一批的四条处置各自对应一条**可反证**的断言（挖空修复立刻红）：
//
//	cargo  —— 不发 T2 许愿（rustup-init 只装 rustup 本体，拿不到 cargo+rustc）⇒ 永远 container；
//	dotnet —— 有跨平台归档 ⇒ 两平台都该许愿 install；
//	php    —— 只有 Windows 包 ⇒ Linux 上不许许愿（上面的 TestWindowsOnlyArchiveDoesNotPromiseAnInstallOnLinux）；
//	make / ruby —— 故意没有归档 ⇒ 永远 container，且 notes 里必须**说清是没有归档**。

// cargo 的"没有可用归档"是一条**产品决策**（D97），不是漏填：rustup-init 装完之后 cargo / rustc
// 还要 rustup 在运行时从 static.rust-lang.org 再拉整套组件，本表的 T2（一份归档 → 一个可执行
// 文件 → 原子改名）表达不了这件事。这条测试盯住两件事：① 结论是 container；② 一旦有人
// 给 cargo 填了 urls，它会立刻红 —— 那种改动必须先改这条判据（也就是必须先想清楚怎么装齐）。
func TestCargoStaysContainerOnlyByDesign(t *testing.T) {
	deps := productionDeps()
	dockerYes := true
	spec, ok := specsOf(t)["cargo"]
	if !ok {
		t.Fatal("真表里没有 cargo")
	}
	if toolchain.HasDownloadableArchive(spec) {
		t.Fatalf("cargo 不该登记下载归档（rustup-init 拿不到 cargo+rustc）：现在 urls=%v version_urls=%d",
			spec.URLs, len(spec.VersionURLs))
	}
	plan, err := toolchain.Resolve(deps, "cargo", nil, map[string]any{},
		toolchain.ResolveOptions{DockerAvailable: &dockerYes})
	if err != nil || plan == nil {
		t.Fatalf("cargo 应当解析出一条计划，实际 plan=%v err=%v", plan, err)
	}
	if plan.Kind != "container" || plan.Installable {
		t.Fatalf("cargo 只能走容器兜底，实际 kind=%q installable=%v", plan.Kind, plan.Installable)
	}
}

// make / ruby 走同一档（T1 本机 + T3 容器）：没有归档就**不许**出现 install 许愿，
// 且 notes 必须写明「没有登记可下载的归档」—— 用户看到的是这句话，不是空白。
func TestToolsWithoutArchivesNeverPromiseAnInstall(t *testing.T) {
	deps := productionDeps()
	dockerYes := true
	for _, key := range []string{"make", "ruby"} {
		key := key
		t.Run(key, func(t *testing.T) {
			spec, ok := specsOf(t)[key]
			if !ok {
				t.Fatalf("真表里没有 %s", key)
			}
			if toolchain.HasDownloadableArchive(spec) {
				t.Fatalf("%s 按设计不登记归档，实际 urls=%v", key, spec.URLs)
			}
			// **显式给一个空 HostProbe**：不这么做的话，本机真装了 make（WSL 默认就有）
			// 就会走 T1 host —— 那是对的，但这条判据要看的是「有归档/没归档」这一维，
			// 不能被跑测试那台机器上装了什么带偏（同一份用例两个平台两个结论 = 假红）。
			plan, err := toolchain.Resolve(deps, key, nil, map[string]any{},
				toolchain.ResolveOptions{Host: &toolchain.HostProbe{}, DockerAvailable: &dockerYes})
			if err != nil || plan == nil {
				t.Fatalf("%s 应当解析出一条计划，实际 plan=%v err=%v", key, plan, err)
			}
			if plan.Kind != "container" || plan.Installable {
				t.Fatalf("%s 只能走容器兜底，实际 kind=%q installable=%v", key, plan.Kind, plan.Installable)
			}
			if joined := strings.Join(plan.Notes, " "); !strings.Contains(joined, "没有登记可下载的归档") {
				t.Fatalf("%s 的 notes 应当说明「没有可下载归档」，实际 %q", key, joined)
			}
		})
	}
}

// E3 的 NEED_MAP 新条目：ruby 项目要查 ruby 这条工具链（否则 local 的 ruby 项目
// 会像当年的 rust / dotnet / php 一样「一条工具链行都没有」）。
func TestNeedMapCoversRuby(t *testing.T) {
	need, ok := toolchain.NeedMap["ruby"]
	if !ok {
		t.Fatal("NEED_MAP 里没有 ruby ⇒ ruby 项目在自检/能力表里不会有工具链行")
	}
	if strings.Join(need.Requires, ",") != "ruby" || strings.Join(need.Tools, ",") != "ruby" {
		t.Fatalf("ruby 的 NEED_MAP 应当是 requires=[ruby] tools=[ruby]，实际 %+v", need)
	}
}

// specsOf 真读一次表并折成 map（表坏了直接 Fatal）。
func specsOf(t *testing.T) map[string]*toolchain.Spec {
	t.Helper()
	specs, err := toolchain.LoadSpecs()
	if err != nil {
		t.Fatalf("真读工具链表失败：%v", err)
	}
	out := map[string]*toolchain.Spec{}
	for _, key := range specs.Keys {
		item, _ := specs.Get(key)
		out[key] = item
	}
	return out
}
