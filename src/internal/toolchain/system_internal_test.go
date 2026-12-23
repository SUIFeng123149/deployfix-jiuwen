package toolchain

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"deployfix/src/internal/gateenv"
)

// 闸门与"生产探测原语"的单测（**内部包**：要替换 `probeCommand` 这个 module 级接缝）。
//
// 铁律（用户明令，违反 = 这一轮白干）：**绝不许让这台机器断网**。历史事故是"真起子进程做探测"
// 这类动作把 DSH Desktop 宿主应用打断网、只能重启电脑（§10.4 第 55 条）。所以：
//
//   - **闸门关着**那条路用**真** `probeCommand` + 落痕哨兵（`/bin/sh -c 'touch <文件>'`）——
//     真起了进程文件必然出现，于是"没起"与"起了但失败"被彻底分开；
//   - **闸门开着**那条路把接缝换成假件（一次子进程都不起），只为证明"闸门不是写死的关着"；
//   - 两条路都不出网、不起容器、不装任何东西。

// closedGates 闸门全关（生产默认）。
func closedGates(string) string { return "" }

// openGates 闸门全开（只用于证明"闸门不是写死的"；接缝换成假件，绝不真跑）。
func openGates(string) string { return "1" }

// gateDeps 生产装配（闸门按参数；工具链表是**真表**）。
func gateDeps(gates func(string) string) Deps {
	return System(SystemOptions{GateEnv: gates, Specs: NewSpecsState(LoadSpecs)})
}

// depsWithSpecs 生产装配 + 一张**合成表**（用来把某条分支钉死，不依赖真表里有没有那个工具）。
func depsWithSpecs(gates func(string) string, specs *Specs) Deps {
	state := NewSpecsState(LoadSpecs)
	state.Seed(*specs)
	return System(SystemOptions{GateEnv: gates, Specs: state})
}

// sentinelSpec 造一条"探版本命令就是落痕哨兵"的 spec。
func sentinelSpec(sentinel string) *Spec {
	return &Spec{
		Key:        "sentinel",
		Executable: "/bin/sh",
		Probe:      []string{"/bin/sh", "-c", "touch " + sentinel},
		VersionRe:  `(\S+)`,
		MinVersion: "99",
	}
}

func sentinelSpecs(spec *Spec) *Specs {
	return &Specs{Keys: []string{spec.Key}, Items: map[string]*Spec{spec.Key: spec}}
}

// 闸门关着时探版本 runner **一次子进程都不起**。
func TestGatedRunnerNeverSpawnsWhenGateClosed(t *testing.T) {
	sentinel := filepath.Join(t.TempDir(), "spawned")
	_, _, err := gateDeps(closedGates).Runner(
		[]string{"/bin/sh", "-c", "touch " + sentinel}, ProbeTimeoutS)
	if !errors.Is(err, ErrProbeGateClosed) {
		t.Fatalf("闸门关着时 runner 应当回 ErrProbeGateClosed（= 如实「未探测」），实际 %v", err)
	}
	if _, statErr := os.Stat(sentinel); statErr == nil {
		t.Fatal("闸门关着却真的起了子进程（这台机器经不起真起探测进程）")
	}
}

// 闸门开着时 runner 走真实探测原语（接缝被调用即证明闸门不是写死的关着）。
func TestGatedRunnerUsesProbeWhenGateOpen(t *testing.T) {
	calls := 0
	original := probeCommand
	probeCommand = func(argv []string, timeout int) ([]byte, []byte, error) {
		calls++
		return []byte("Apache Maven 3.9.9"), []byte("warn"), nil
	}
	defer func() { probeCommand = original }()

	stdout, stderr, err := gateDeps(openGates).Runner([]string{"mvn", "-v"}, ProbeTimeoutS)
	if err != nil || calls != 1 {
		t.Fatalf("闸门开着时应当走探测原语：calls=%d err=%v", calls, err)
	}
	if string(stdout) != "Apache Maven 3.9.9" || string(stderr) != "warn" {
		t.Fatalf("闸门开着时应当原样交回探测输出，实际 (%q, %q)", stdout, stderr)
	}
	if ProbeTimeoutS != 20 {
		t.Fatalf("探版本超时应当是参考实现里写死的 20，实际 %d", ProbeTimeoutS)
	}
}

// 闸门关着时 `ProbeVersion` 给出的是**如实的"没探到"**（nil），而不是任何"版本"结论。
//
// 这一条同时钉住两件事：① `which` 命中**也不**起子进程（落痕哨兵证明）；② 结果走的是
// 参考实现里"探测失败/解析不出"那条**既有**分支（`version_ok` 对空版本按满足处理）。
func TestProbeVersionIsHonestWhenGateClosed(t *testing.T) {
	sentinel := filepath.Join(t.TempDir(), "spawned")
	spec := sentinelSpec(sentinel)
	deps := depsWithSpecs(closedGates, sentinelSpecs(spec))
	version := ProbeVersion(deps, spec, nil)
	if version != nil {
		t.Fatalf("闸门关着时不该探到任何版本，实际 %q", *version)
	}
	if _, statErr := os.Stat(sentinel); statErr == nil {
		t.Fatal("闸门关着却真的起了探版本子进程")
	}

	// 闸门关着时的 T1 判定：`VersionOK(nil, min)` 参考实现本来就是"按满足处理"，
	// 于是给的是「本机 <exe> （版本未知）」——**不是**"版本不够"那种没探过的假结论。
	plan, err := Resolve(deps, spec.Key, nil, nil, ResolveOptions{})
	if err != nil {
		t.Fatalf("Resolve 报错：%v", err)
	}
	if plan == nil {
		t.Fatal("合成表里应当有 sentinel 这条（否则测的不是这条分支）")
	}
	if plan.HostVersion != nil {
		t.Fatalf("闸门关着时 host_version 应当是 nil，实际 %q", *plan.HostVersion)
	}
	if !strings.Contains(plan.Detail, "（版本未知）") {
		t.Fatalf("闸门关着时 detail 应当如实写「（版本未知）」，实际 %q", plan.Detail)
	}
	for _, note := range plan.Notes {
		if strings.Contains(note, "< 要求") {
			t.Fatalf("闸门关着时不该出现「版本不够」的结论（那是没探过的假结论）：%q", note)
		}
	}
}

// 闸门判定表：只有 1/true/yes/on（大小写不敏感、去空白）算开，其余一律**关着**（默认）。
func TestGateOnTruthTable(t *testing.T) {
	cases := map[string]bool{
		"1": true, "true": true, "TRUE": true, "Yes": true, "on": true, " on ": true,
		"": false, "0": false, "false": false, "no": false, "off": false, "2": false, "y": false,
	}
	for raw, want := range cases {
		getenv := func(string) string { return raw }
		if got := gateenv.On(getenv, EnvAllowProbe); got != want {
			t.Errorf("gateenv.On(%q) = %v，期望 %v", raw, got, want)
		}
	}
	if !GateClosedProbe(closedGates) || GateClosedProbe(openGates) {
		t.Error("GateClosedProbe 与 gateOn 的口径应当一致（真机验收会读它说明结论来源）")
	}
}

// `decodeUTF8Replace` 的粒度：**每个非法字节一个 U+FFFD**（Python `decode(errors="replace")`），
// 不是 `strings.ToValidUTF8` 那种"一段一个"。
func TestDecodeUTF8ReplaceGranularity(t *testing.T) {
	if got := decodeUTF8Replace([]byte{0xff, 0xfe}); got != "\ufffd\ufffd" {
		t.Fatalf("两个非法字节应当给两个 U+FFFD，实际 %q", got)
	}
	if got := decodeUTF8Replace([]byte("ok")); got != "ok" {
		t.Fatalf("合法 UTF-8 应当原样，实际 %q", got)
	}
}
