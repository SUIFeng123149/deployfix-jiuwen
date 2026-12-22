package envfingerprint_test

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"
	"testing"

	"deployfix/src/internal/envfingerprint"
	"deployfix/src/internal/golden"
	"deployfix/src/internal/proc"
	"deployfix/src/internal/pyjson"
)

// 环境指纹（`env/fingerprint.py`）金标重放（P2 第十九块）。
//
// 这一层冻的是"本机环境指纹"的**全部可观察语义**：`_capture` 的三步顺序（先 `which`、
// 用解析出来的路径当 argv[0]、stdout+stderr 合并后 strip）、两条端口解析器（`ss -tlnH` 与
// `netstat -ano`）、内存/磁盘/环境形态/代理、四条版本探测（docker 正则、compose 两条写法、
// kubectl/helm 首行截断）、runtime_exec 两个探针，以及 `collect_env` 整条的求值顺序。
//
// **注入面**（与 regen 侧一一对应）：假 `Which` / 假 `Run`（argv + 整数秒超时逐字进 `calls`）/
// 假 `Platform`（一次调用记四笔，与参考实现的四个 `platform.*` 调用同形）/ 假 `Environ` /
// 假 `CPUCount` / 假 `ReadText`+`OpenText`+`Exists` / 假 `ResolveCompose` / 假 `NativeWindows` /
// 假 `WindowsListenPorts` / 假 `WindowsMemoryMB`。`Decode` 用**真的**
// `proc.DecodeOutput`（纯函数：UTF-8 → GBK 系回退，正是要冻的那条语义）。
//
// **一次真子进程都没有** —— 生产的 `Run` 原语自己挂 `DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS`
// （默认关着），那一条由 `assembly_test.go` 的哨兵单测单独钉。
func TestGoldenEnvFingerprint(t *testing.T) {
	cases, expected, err := golden.Load("envfp")
	if err != nil {
		t.Fatalf("装载金标失败：%v", err)
	}
	allowed, err := golden.LoadAllowed("envfp")
	if err != nil {
		t.Fatalf("装载允许差异清单失败：%v", err)
	}
	bucket := golden.Obj(golden.Value(expected, "cases"))
	if bucket == nil {
		t.Fatal("金标里没有 cases")
	}
	seen := 0
	for _, raw := range golden.Arr(cases, "cases") {
		c := golden.Obj(raw)
		id := golden.Str(c, "id")
		want := golden.Obj(golden.Value(bucket, id))
		if want == nil {
			t.Fatalf("用例 %s 在金标里没有期望值", id)
		}
		seen++
		fake := newEnvfake(c)
		got := pyjson.NewObjectFrom(
			pyjson.F("result", dispatchEnvfake(t, fake, c)),
			pyjson.F("calls", envCalls(fake.calls)),
		)
		if diff, overridden := allowed[id]; overridden {
			if diff.GoResult == "error" && !envIsError(got) {
				t.Errorf("%s 已批准差异（%s），但 Go 没有报错：%s", id, diff.Reason,
					pyjson.CanonicalString(got))
			}
			continue
		}
		gotCanon, wantCanon := pyjson.CanonicalString(got), pyjson.CanonicalString(want)
		// 参考侧把"这台机器"的敏感值掩成了词表里的占位符（home / 用户名 / 主机名 /
		// 临时目录）——**同一条掩码要在这里再走一遍**，否则那条"真 home 喂进去"的用例
		// 两边比的就是两个不同的字符串（真值 vs 占位符）。
		gotCanon = maskLive(gotCanon)
		if gotCanon != wantCanon {
			t.Errorf("%s 不一致\n  参考: %s\n  Go  : %s", id, envShorten(wantCanon, 700),
				envShorten(gotCanon, 700))
		}
	}
	if seen != 65 {
		t.Errorf("金标里共有 65 条用例，实际遍历到 %d 条", seen)
	}
}

// TestEnvFingerprintConstants 常量表也是契约：两个命令表（**保序**）+ 两条正则的**源文本**。
func TestEnvFingerprintConstants(t *testing.T) {
	_, expected, err := golden.Load("envfp")
	if err != nil {
		t.Fatalf("装载金标失败：%v", err)
	}
	want := golden.Obj(golden.Value(golden.Obj(golden.Value(expected, "cases")), "constants"))
	if want == nil {
		t.Fatal("金标里没有 constants 用例")
	}
	got := envfingerprint.Constants()
	for _, field := range golden.Obj(golden.Value(want, "result")).Fields() {
		value, _ := got.Get(field.Key)
		if pyjson.CanonicalString(value) != pyjson.CanonicalString(field.Value) {
			t.Errorf("常量 %s 与参考实现不一致\n  参考: %s\n  Go  : %s", field.Key,
				pyjson.CanonicalString(field.Value), pyjson.CanonicalString(value))
		}
	}
}

// TestEnvFingerprintKeepsFieldOrder 键序是契约（进 Agent 首条消息与诊断包）。
//
// 为什么必须单独一条（§10.4 第 107 条）：值级金标走 `CanonicalString`，它**按 key 排序** ——
// 把 `host` 段的 `kernel` 与 `machine` 换位，上面 64 条用例**一条都不会红**。
func TestEnvFingerprintKeepsFieldOrder(t *testing.T) {
	deps := envfingerprint.Deps{
		Which: func(string) string { return "" },
		Run: func([]string, int) ([]byte, []byte, error) {
			t.Fatal("闸门关着的那条路不该起进程")
			return nil, nil, nil
		},
		Platform: func() envfingerprint.PlatformFacts {
			return envfingerprint.PlatformFacts{System: "Linux", Machine: "x86_64",
				Platform: "Linux-6.1.0-x86_64", Release: "6.1.0"}
		},
		Environ:            func(string) string { return "" },
		CPUCount:           func() (int, bool) { return 8, true },
		ReadText:           func(string) (string, error) { return "", fmt.Errorf("没有") },
		OpenText:           func(string) (string, error) { return "", fmt.Errorf("没有") },
		Exists:             func(string) bool { return false },
		ResolveCompose:     func() []string { return []string{"docker", "compose"} },
		NativeWindows:      func() bool { return false },
		WindowsListenPorts: func() []int { return nil },
		WindowsMemoryMB:    func() (int, bool, int, bool) { return 0, false, 0, false },
		Decode:             proc.DecodeOutput,
		GateEnv:            func(string) string { return "" },
	}
	dict := envfingerprint.CollectEnv(deps).ToDict()
	want := []string{"system", "machine", "platform", "kernel", "docker_version",
		"compose_version", "kubectl_version", "helm_version", "runtimes", "runtime_exec",
		"tools", "env_kind", "disk_free_gb", "proxy_env", "ports_in_use", "free_mem_mb",
		"cpu_count"}
	got := []string{}
	for _, field := range dict.Fields() {
		got = append(got, field.Key)
	}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("EnvFingerprint 的键序被改了\n  参考: %v\n  Go  : %v", want, got)
	}
}

// ── 逐条用例分发（与 regen 的 `dispatch` 一一对应）──────────────────────────

func dispatchEnvfake(t *testing.T, fake *envfake, c *pyjson.Object) any {
	t.Helper()
	deps := fake.deps()
	switch fn := golden.Str(c, "fn"); fn {
	case "parse_ss_output":
		return intsToAny(envfingerprint.ParseSSOutput(golden.Str(c, "text")))
	case "parse_windows_netstat":
		return intsToAny(envfingerprint.ParseWindowsNetstat(golden.Str(c, "text")))
	case "capture":
		return envStr(deps.Capture(golden.StrList(c, "argv"), envTimeout(c, 5)))
	case "capture_first_line":
		return envStr(deps.CaptureFirstLine(golden.StrList(c, "argv"), envTimeout(c, 5)))
	case "ports_from_ss":
		return intsToAny(deps.PortsFromSS())
	case "windows_listener_ports":
		return intsToAny(deps.WindowsListenerPorts())
	case "free_mem_mb":
		value, ok := deps.FreeMemMB()
		if !ok {
			return nil
		}
		return value
	case "disk_free_gb":
		value, ok := deps.DiskFreeGB()
		if !ok {
			return nil
		}
		return value
	case "env_kind":
		return deps.EnvKind()
	case "proxy_env":
		return deps.ProxyEnv()
	case "docker_version":
		return envStr(deps.DockerVersion())
	case "compose_version":
		return envStr(deps.ComposeVersion())
	case "kubectl_version":
		return envStr(deps.KubectlVersion())
	case "helm_version":
		return envStr(deps.HelmVersion())
	case "runtime_exec":
		return deps.RuntimeExec()
	case "constants":
		return envfingerprint.Constants()
	case "collect_env":
		return envfingerprint.CollectEnv(deps).ToDict()
	}
	t.Fatalf("未知 fn：%s", golden.Str(c, "fn"))
	return nil
}

func envTimeout(c *pyjson.Object, fallback int) int {
	if golden.Has(c, "timeout") {
		return int(golden.Int(c, "timeout"))
	}
	return fallback
}

func envStr(value *string) any {
	if value == nil {
		return nil
	}
	return *value
}

func intsToAny(items []int) []any {
	out := make([]any, 0, len(items))
	for _, item := range items {
		out = append(out, item)
	}
	return out
}

func envCalls(items []*pyjson.Object) []any {
	out := make([]any, 0, len(items))
	for _, item := range items {
		out = append(out, item)
	}
	return out
}

func envIsError(value any) bool {
	object := golden.Obj(value)
	if object == nil {
		return false
	}
	inner := golden.Obj(golden.Value(object, "result"))
	if inner == nil {
		return false
	}
	_, ok := inner.Get("error")
	return ok
}

func envShorten(text string, limit int) string {
	if len([]rune(text)) <= limit {
		return text
	}
	return string([]rune(text)[:limit]) + "…"
}

// ── 假件（与 regen 的假 which / 假 subprocess.run / 假 platform.* … 一一对应）──

type envRunSpec struct {
	code   int
	stdout []byte
	stderr []byte
}

type envfake struct {
	which       map[string]string
	runs        map[string]envRunSpec
	raises      map[string]string
	fallback    *envRunSpec
	platform    envfingerprint.PlatformFacts
	environ     map[string]string
	cpuCount    *int
	meminfo     *string
	osrelease   *string
	markers     map[string]bool
	composeBase []string
	winNative   bool
	winPorts    []int
	winTotal    *int
	winFree     *int
	calls       []*pyjson.Object
}

// liveMaskPairs 复刻 regen 的 `_mask` 词表：**这台机器**的 home / 用户名 / 主机名 /
// 临时目录（按长度降序，先长后短 —— 与参考侧同一套顺序）。
func liveMaskPairs() [][2]string {
	pairs := [][2]string{}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		pairs = append(pairs, [2]string{home, "<HOME>"})
	}
	if user := os.Getenv("USER"); user != "" {
		pairs = append(pairs, [2]string{user, "<USER>"})
	}
	if host, err := os.Hostname(); err == nil && host != "" {
		pairs = append(pairs, [2]string{host, "<HOST>"})
	}
	for _, item := range []string{os.TempDir(), "/tmp", "/var/tmp"} {
		if item != "" {
			pairs = append(pairs, [2]string{item, "<TMP>"})
		}
	}
	sort.SliceStable(pairs, func(i, j int) bool { return len(pairs[i][0]) > len(pairs[j][0]) })
	return pairs
}

// maskLive 对规范化文本施加同一套掩码（参考侧就是这么把真值换成占位符的）。
func maskLive(text string) string {
	for _, pair := range liveMaskPairs() {
		text = strings.ReplaceAll(text, pair[0], pair[1])
	}
	return text
}

// liveExpand 复刻 regen 的 `live_expand`：把用例里的 `<LIVE_HOME>` 换成**这台机器**的 home。
//
// 为什么 Go 侧也要换：那条用例的**全部意义**就是"真 home 喂进去、金标里只剩 `<HOME>`"——
// 不换的话两边比的是两个不同的字符串（真 home vs 占位符），红得毫无信息量。
func liveExpand(text string) string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return text
	}
	return strings.ReplaceAll(text, "<LIVE_HOME>", home)
}

func newEnvfake(c *pyjson.Object) *envfake {
	fake := &envfake{
		which: map[string]string{}, runs: map[string]envRunSpec{}, raises: map[string]string{},
		environ: map[string]string{}, markers: map[string]bool{},
	}
	if table := golden.Obj(golden.Value(c, "which")); table != nil {
		for _, field := range table.Fields() {
			text, _ := field.Value.(string)
			fake.which[liveExpand(field.Key)] = liveExpand(text)
		}
	}
	if table := golden.Obj(golden.Value(c, "run")); table != nil {
		for _, field := range table.Fields() {
			spec := golden.Obj(field.Value)
			fake.runs[liveExpand(field.Key)] = envRunSpec{code: int(golden.Int(spec, "rc")),
				stdout: envPayload(spec, "stdout"), stderr: envPayload(spec, "stderr")}
		}
	}
	if table := golden.Obj(golden.Value(c, "run_raise")); table != nil {
		for _, field := range table.Fields() {
			text, _ := field.Value.(string)
			fake.raises[field.Key] = text
		}
	}
	if spec := golden.Obj(golden.Value(c, "run_default")); spec != nil {
		fake.fallback = &envRunSpec{code: int(golden.Int(spec, "rc")),
			stdout: envPayload(spec, "stdout"), stderr: envPayload(spec, "stderr")}
	}
	if table := golden.Obj(golden.Value(c, "platform")); table != nil {
		fake.platform = envfingerprint.PlatformFacts{
			System: golden.Str(table, "system"), Machine: golden.Str(table, "machine"),
			Platform: golden.Str(table, "platform"), Release: golden.Str(table, "release"),
		}
	}
	if table := golden.Obj(golden.Value(c, "environ")); table != nil {
		for _, field := range table.Fields() {
			text, _ := field.Value.(string)
			fake.environ[field.Key] = text
		}
	}
	if value := golden.Value(c, "cpu_count"); value != nil {
		count := int(golden.Int(c, "cpu_count"))
		fake.cpuCount = &count
	}
	if golden.Has(c, "meminfo") {
		text := golden.Str(c, "meminfo")
		fake.meminfo = &text
	}
	if golden.Has(c, "osrelease") {
		text := golden.Str(c, "osrelease")
		fake.osrelease = &text
	}
	if table := golden.Obj(golden.Value(c, "markers")); table != nil {
		for _, field := range table.Fields() {
			flag, _ := field.Value.(bool)
			fake.markers[field.Key] = flag
		}
	}
	for _, item := range golden.Arr(c, "compose_base") {
		if text, ok := item.(string); ok {
			fake.composeBase = append(fake.composeBase, text)
		}
	}
	fake.winNative = golden.Bool(c, "win_native")
	for _, item := range golden.Arr(c, "win_ports") {
		fake.winPorts = append(fake.winPorts, intFrom(item))
	}
	if golden.Has(c, "win_total") {
		total := int(golden.Int(c, "win_total"))
		fake.winTotal = &total
	}
	if golden.Has(c, "win_free") {
		free := int(golden.Int(c, "win_free"))
		fake.winFree = &free
	}
	return fake
}

// envPayload 复刻 regen 的 `_payload`：`stdout`（UTF-8）或 `stdout_hex`（逐字节）。
func envPayload(spec *pyjson.Object, key string) []byte {
	if golden.Has(spec, key+"_hex") {
		raw, err := hex.DecodeString(golden.Str(spec, key+"_hex"))
		if err != nil {
			panic("用例里的 " + key + "_hex 不是合法十六进制：" + err.Error())
		}
		return raw
	}
	return []byte(liveExpand(golden.Str(spec, key)))
}

func (f *envfake) record(fields ...pyjson.Field) {
	f.calls = append(f.calls, pyjson.NewObjectFrom(fields...))
}

func (f *envfake) deps() envfingerprint.Deps {
	return envfingerprint.Deps{
		Which:              f.whichFn,
		Run:                f.runFn,
		Platform:           f.platformFn,
		Environ:            f.environFn,
		CPUCount:           f.cpuFn,
		ReadText:           f.readFn,
		OpenText:           f.openFn,
		Exists:             f.existsFn,
		ResolveCompose:     f.composeFn,
		NativeWindows:      f.nativeFn,
		WindowsListenPorts: f.portsFn,
		WindowsMemoryMB:    f.memFn,
		Decode:             proc.DecodeOutput,
		GateEnv:            func(string) string { return "" },
	}
}

func (f *envfake) whichFn(name string) string {
	f.record(pyjson.F("which", name))
	return f.which[name]
}

func (f *envfake) runFn(argv []string, timeoutSeconds int) ([]byte, []byte, error) {
	key := strings.Join(argv, " ")
	f.record(pyjson.F("run", anyStrings(argv)), pyjson.F("timeout", timeoutSeconds))
	switch f.raises[key] {
	case "timeout":
		return nil, nil, fmt.Errorf("context deadline exceeded（假件：%s）", key)
	case "oserror":
		return nil, nil, fmt.Errorf("runner 起不来（假件：%s）", key)
	}
	if spec, ok := f.runs[key]; ok {
		return spec.stdout, spec.stderr, nil
	}
	if f.fallback != nil {
		return f.fallback.stdout, f.fallback.stderr, nil
	}
	return []byte{}, []byte{}, nil
}

// platformFn 一次调用记**四笔**（与参考实现的四个 `platform.*` 调用同形）。
func (f *envfake) platformFn() envfingerprint.PlatformFacts {
	for _, name := range []string{"system", "machine", "platform", "release"} {
		f.record(pyjson.F("platform", name))
	}
	return f.platform
}

func (f *envfake) environFn(name string) string {
	f.record(pyjson.F("environ", name))
	return f.environ[name]
}

func (f *envfake) cpuFn() (int, bool) {
	f.record(pyjson.F("cpu_count", true))
	if f.cpuCount == nil {
		return 0, false
	}
	return *f.cpuCount, true
}

func (f *envfake) readFn(path string) (string, error) {
	f.record(pyjson.F("read", path))
	if f.osrelease == nil {
		return "", fmt.Errorf("No such file or directory: %s", path)
	}
	return *f.osrelease, nil
}

func (f *envfake) openFn(path string) (string, error) {
	f.record(pyjson.F("open", path))
	if f.meminfo == nil {
		return "", fmt.Errorf("No such file or directory: %s", path)
	}
	return *f.meminfo, nil
}

func (f *envfake) existsFn(path string) bool {
	f.record(pyjson.F("exists", path))
	return f.markers[path]
}

func (f *envfake) composeFn() []string {
	f.record(pyjson.F("resolve_compose", true))
	return append([]string{}, f.composeBase...)
}

func (f *envfake) nativeFn() bool {
	f.record(pyjson.F("winhost", "native_windows"))
	return f.winNative
}

func (f *envfake) portsFn() []int {
	f.record(pyjson.F("winhost", "listen_ports"))
	return append([]int{}, f.winPorts...)
}

func (f *envfake) memFn() (int, bool, int, bool) {
	f.record(pyjson.F("winhost", "memory_mb"))
	total, hasTotal := 0, f.winTotal != nil
	if hasTotal {
		total = *f.winTotal
	}
	free, hasFree := 0, f.winFree != nil
	if hasFree {
		free = *f.winFree
	}
	return total, hasTotal, free, hasFree
}

func anyStrings(items []string) []any {
	out := make([]any, 0, len(items))
	for _, item := range items {
		out = append(out, item)
	}
	return out
}

// intFrom 把金标里的数字（`json.Number`）折成 int（数组元素用；字段用 `golden.Int`）。
func intFrom(value any) int {
	switch item := value.(type) {
	case json.Number:
		if number, err := item.Int64(); err == nil {
			return int(number)
		}
	case float64:
		return int(item)
	case int:
		return item
	}
	return 0
}
