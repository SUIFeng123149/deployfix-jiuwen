package toolchain_test

import (
	"strings"
	"testing"

	"deployfix/src/internal/toolchain"
)

var osLevelTools = map[string]bool{"npm": true}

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
