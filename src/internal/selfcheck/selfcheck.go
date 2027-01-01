package selfcheck

import (
	"sort"
	"strconv"
	"strings"

	"deployfix/src/internal/compose"
	"deployfix/src/internal/containercli"
	"deployfix/src/internal/containerenv"
	"deployfix/src/internal/gateenv"
	"deployfix/src/internal/proc"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/pytext"
	"deployfix/src/internal/toolchain"
)

const (
	// OK 通过（或已被自动修复）。
	OK = "ok"
	// WARN 能继续，但很可能影响体验。
	WARN = "warn"
	// BLOCK 必须人工处理才能继续。
	BLOCK = "block"
)

var Icon = map[string]string{OK: "✔", WARN: "⚠", BLOCK: "✖"}

var ContainerForms = []string{"compose", "dockerfile", "k8s", "helm", "deps"}

func Constants() *pyjson.Object {
	return pyjson.NewObjectFrom(
		pyjson.F("ok", OK), pyjson.F("warn", WARN), pyjson.F("block", BLOCK),
		pyjson.F("icon", pyjson.NewObjectFrom(
			pyjson.F(OK, Icon[OK]), pyjson.F(WARN, Icon[WARN]), pyjson.F(BLOCK, Icon[BLOCK]))),
		pyjson.F("container_forms", pyjson.AsList(ContainerForms)),
	)
}

// ── 结论与报告 ──────────────────────────────────────────────────────────────

type Check struct {
	Key    string
	Title  string
	Status string
	Detail string
	// Fix 修复命令/建议（供人工执行）。
	Fix string
	// Fixed 已自动修复。
	Fixed bool
	// Manual 必须人工介入（自动修复失败或超出边界）。
	Manual bool
}

func (c Check) ToObject() *pyjson.Object {
	return pyjson.NewObjectFrom(
		pyjson.F("key", c.Key), pyjson.F("title", c.Title), pyjson.F("status", c.Status),
		pyjson.F("detail", c.Detail), pyjson.F("fix", c.Fix),
		pyjson.F("fixed", c.Fixed), pyjson.F("manual", c.Manual),
	)
}

type Report struct {
	Checks []Check
}

// Add 追加一条结论（`Report.add`）。
func (r *Report) Add(check Check) { r.Checks = append(r.Checks, check) }

// Extend 追加一组结论（`report.checks.extend(...)`）。
func (r *Report) Extend(checks []Check) { r.Checks = append(r.Checks, checks...) }

// Blocked 有没有阻断项（`Report.blocked`）。
func (r *Report) Blocked() bool {
	for _, check := range r.Checks {
		if check.Status == BLOCK {
			return true
		}
	}
	return false
}

// FixedChecks 已自动修复的那些（`Report.fixed`）。
func (r *Report) FixedChecks() []Check { return r.filter(func(c Check) bool { return c.Fixed }) }

// ManualChecks 需要人工的那些（`Report.manual`）。
func (r *Report) ManualChecks() []Check { return r.filter(func(c Check) bool { return c.Manual }) }

func (r *Report) filter(keep func(Check) bool) []Check {
	out := []Check{}
	for _, check := range r.Checks {
		if keep(check) {
			out = append(out, check)
		}
	}
	return out
}

func (r *Report) Counts() *pyjson.Object {
	keys := []string{OK, WARN, BLOCK}
	tally := map[string]int{OK: 0, WARN: 0, BLOCK: 0}
	for _, check := range r.Checks {
		if _, present := tally[check.Status]; !present {
			keys = append(keys, check.Status)
		}
		tally[check.Status]++
	}
	fields := make([]pyjson.Field, 0, len(keys))
	for _, key := range keys {
		fields = append(fields, pyjson.F(key, tally[key]))
	}
	return pyjson.NewObjectFrom(fields...)
}

func (r *Report) Summary() string {
	counts := r.Counts()
	number := func(key string) int {
		value, _ := counts.Get(key)
		if n, ok := value.(int); ok {
			return n
		}
		return 0
	}
	text := Icon[OK] + " " + strconv.Itoa(number(OK)) + " 通过 / " +
		Icon[WARN] + " " + strconv.Itoa(number(WARN)) + " 警告 / " +
		Icon[BLOCK] + " " + strconv.Itoa(number(BLOCK)) + " 阻断"
	if fixed := r.FixedChecks(); len(fixed) > 0 {
		text += "｜已自动修复 " + strconv.Itoa(len(fixed)) + " 项"
	}
	if manual := r.ManualChecks(); len(manual) > 0 {
		text += "｜需人工 " + strconv.Itoa(len(manual)) + " 项"
	}
	return text
}

func (r *Report) ToObject() *pyjson.Object {
	checks := make([]any, 0, len(r.Checks))
	for _, check := range r.Checks {
		checks = append(checks, check.ToObject())
	}
	fixed := make([]any, 0)
	for _, check := range r.FixedChecks() {
		fixed = append(fixed, check.Title)
	}
	manual := make([]any, 0)
	for _, check := range r.ManualChecks() {
		manual = append(manual, check.Title)
	}
	return pyjson.NewObjectFrom(
		pyjson.F("checks", checks),
		pyjson.F("blocked", r.Blocked()),
		pyjson.F("counts", r.Counts()),
		pyjson.F("summary", r.Summary()),
		pyjson.F("fixed", fixed),
		pyjson.F("manual", manual),
	)
}

// ── 闸门（默认全关）────────────────────────────────────────────────────────

const (
	EnvAllowSubprocess = "DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS"
	EnvAllowNetwork    = "DEPLOYFIX_SELFCHECK_ALLOW_NETWORK"
	EnvAllowWrite      = "DEPLOYFIX_SELFCHECK_ALLOW_WRITE"
)

// GateClosedSubprocess 如实回答"子进程闸门是不是关着"。
func GateClosedSubprocess(getenv func(string) string) bool {
	return !gateenv.On(getenv, EnvAllowSubprocess)
}

// GateClosedNetwork 如实回答"出网闸门是不是关着"。
func GateClosedNetwork(getenv func(string) string) bool {
	return !gateenv.On(getenv, EnvAllowNetwork)
}

// GateClosedWrite 如实回答"写盘闸门是不是关着"。
func GateClosedWrite(getenv func(string) string) bool {
	return !gateenv.On(getenv, EnvAllowWrite)
}

func GateNote(env string) string {
	return "（自动修复未执行：闸门未开：" + env + "=1）"
}

// GateClosedError 生产原语在闸门关着时交回的 error。
type GateClosedError struct {
	Env  string
	What string
}

func (e GateClosedError) Error() string {
	return e.What + "未执行（闸门未开：" + e.Env + "=1）"
}

// ErrSubprocessGateClosed / ErrNetworkGateClosed / ErrWriteGateClosed 是三个单例。
var (
	ErrSubprocessGateClosed = GateClosedError{Env: EnvAllowSubprocess, What: "命令"}
	ErrNetworkGateClosed    = GateClosedError{Env: EnvAllowNetwork, What: "HTTP 探测"}
	ErrWriteGateClosed      = GateClosedError{Env: EnvAllowWrite, What: "写盘"}
)

// ── 子进程原语（`subprocess.run` 的最小对位）───────────────────────────────

// ProcResult 是一次子进程的结局（对应 `subprocess.CompletedProcess` 的 stdout/stderr 字节）。
type ProcResult struct {
	Code   int
	Stdout []byte
	Stderr []byte
}

// ProcError 是"原语自己抛了"（对应 `FileNotFoundError` / `TimeoutExpired` / `OSError`）。
//
// `Kind` 只有三档（`notfound` / `timeout` / 其它 = OSError），因为 `_run` 只按这三档分流。
type ProcError struct {
	Kind string
	Text string
}

func (e *ProcError) Error() string { return e.Text }

type ProcFunc func(argv []string, timeoutSeconds int, env map[string]string,
	stream bool) (*ProcResult, error)

type RunFunc func(argv []string, timeoutSeconds int, env map[string]string,
	stream bool) (int, string)

type SimpleRunFunc func(argv []string, timeoutSeconds int) (int, string)

func Run(d Deps, argv []string, timeoutSeconds int, env map[string]string,
	stream bool) (int, string) {
	result, err := d.Proc(argv, timeoutSeconds, env, stream)
	if err != nil {
		if typed, ok := err.(*ProcError); ok {
			switch typed.Kind {
			case "notfound":
				return 127, "command not found"
			case "timeout":
				return 124, "timeout > " + strconv.Itoa(timeoutSeconds) + "s"
			}
		}
		return 1, err.Error()
	}
	if stream {
		if reason := lastOutputLine(string(result.Stderr)); reason != "" {
			return result.Code, reason
		}
		return result.Code, "见上方输出"
	}
	raw := result.Stdout
	if len(raw) == 0 {
		raw = result.Stderr
	}
	lines := pytext.SplitLines(pyStrip(decodeOutput(raw)))
	if len(lines) > 0 {
		return result.Code, lines[0]
	}
	return result.Code, ""
}

// lastOutputLine 取最后一行有内容的东西：docker 失败的真因在 stderr 末尾
// （`Error response from daemon: ...`），而进度行混在 stdout 里。太长就截断，
// 免得把一整段 daemon 报错糊进自检表。
func lastOutputLine(text string) string {
	lines := pytext.SplitLines(pyStrip(text))
	for index := len(lines) - 1; index >= 0; index-- {
		line := pyStrip(lines[index])
		if line == "" {
			continue
		}
		runes := []rune(line)
		if len(runes) > 240 {
			return string(runes[:240]) + "…"
		}
		return line
	}
	return ""
}

// SimpleRun 是"只给 argv 与超时"的那一半（`container_env` / `compose` / `launch_desktop`
// 三处接缝都是这个形状）。
func SimpleRun(d Deps, argv []string, timeoutSeconds int) (int, string) {
	return Run(d, argv, timeoutSeconds, nil, false)
}

type FS interface {
	// IsFile `Path(p).is_file()`。
	IsFile(path string) bool
	Exists(path string) bool
	// ReadText `Path(p).read_text(encoding="utf-8", errors="ignore")`。
	ReadText(path string) (string, error)
	// ReadBytes `Path(p).read_bytes()`。
	ReadBytes(path string) ([]byte, error)
	// WriteText `Path(p).write_text(text, encoding="utf-8", newline="\n")`。
	WriteText(path string, text string) error
	// WriteBytes `Path(p).write_bytes(data)`。
	WriteBytes(path string, data []byte) error
	GlobSH(root string) []string
}

// ── 调用方传进来的环境事实（复用 `internal/envfingerprint` 的结论）────────────

type EnvFacts struct {
	EnvKind    string
	PortsInUse []int
	FreeMemMB  *int
	DiskFreeGB *float64
	ProxyEnv   string
}

// ── 注入面 ──────────────────────────────────────────────────────────────────

type Deps struct {
	Proc ProcFunc
	// Which `shutil.which`。
	Which func(name string) string
	// Sleep `time.sleep`（假时钟要能把它变成"推进虚拟时间"）。
	Sleep func(seconds float64)
	// Now `time.time`（`_start_docker` 的等待窗口判据）。
	Now      func() float64
	ProbeLLM func(url string, timeoutSeconds float64) (int, string)
	// Prober 是 `_check_llm(prober=...)` 的那个接缝（生产 = `ProbeOllama`；固定 2 秒超时）。
	Prober func(baseURL string) (int, string)
	FS     FS
	// Environ `os.environ`（`DEPLOYFIX_API_KEY` 与 NO_PROXY 重试的基底）。
	Environ func() map[string]string
	// Platform `sys.platform`。
	Platform func() string
	// ProbeContainers `container_env.probe(runner=..., use_cache=False)`（复用 `internal/containerenv`）。
	ProbeContainers func(run SimpleRunFunc) *ContainerEnv
	// LaunchDesktop `container_env.launch_desktop(env=..., run=...)`（复用 `internal/containerenv`）。
	LaunchDesktop func(env *ContainerEnv, run SimpleRunFunc) (bool, string)
	// ProbeCompose `services.compose.probe_compose(runner=...)`（复用 `internal/compose`）。
	ProbeCompose func(run SimpleRunFunc) (ComposeProbe, error)
	// ComposeReason `services.compose.compose_reason()`（复用 `internal/compose` 的缓存结论）。
	ComposeReason func() string
	// LoadYAML `yaml.safe_load`（复用 `internal/pyyaml`）。
	LoadYAML func(text string) (any, error)
	// DetectLocalKind `intake.deploy_detect.detect_local_kind(root)`（复用 `internal/intake`）。
	DetectLocalKind func(root string) string
	GetSpec         func(key string) (*ToolSpec, error)
	// SupportedVersions `toolchain.supported_versions(spec)`（`[<key>.versions]` 的声明序）。
	SupportedVersions func(spec *ToolSpec) []string
	// JavaPlan `toolchain.java_plan(root, config)`。
	JavaPlan func(root string, config map[string]any) (*pyjson.Object, error)
	// ResolveTool `toolchain.resolve(key, root, config)`（`nil` = 未纳入工具链表）。
	ResolveTool          func(key string, root string, config map[string]any) (*ToolPlan, error)
	PrepareContainerShim func(spec *ToolSpec, config map[string]any) error
	// InstallTool `_default_tool_installer(spec, config, say)` / `install(..., version=...)`。
	InstallTool func(spec *ToolSpec, config map[string]any, version string,
		progress func(string)) (string, error)
	GateEnv func(string) string

	RegistryCreds *RegistryCreds

	Container *containercli.Backend

	OfflineImageDir string
}

func (d Deps) Require() Deps {
	missing := []string{}
	add := func(absent bool, name string) {
		if absent {
			missing = append(missing, name)
		}
	}
	add(d.Proc == nil, "Proc")
	add(d.Which == nil, "Which")
	add(d.Sleep == nil, "Sleep")
	add(d.Now == nil, "Now")
	add(d.ProbeLLM == nil, "ProbeLLM")
	add(d.Prober == nil, "Prober")
	add(d.FS == nil, "FS")
	add(d.Environ == nil, "Environ")
	add(d.Platform == nil, "Platform")
	add(d.ProbeContainers == nil, "ProbeContainers")
	add(d.LaunchDesktop == nil, "LaunchDesktop")
	add(d.ProbeCompose == nil, "ProbeCompose")
	add(d.ComposeReason == nil, "ComposeReason")
	add(d.LoadYAML == nil, "LoadYAML")
	add(d.DetectLocalKind == nil, "DetectLocalKind")
	add(d.GetSpec == nil, "GetSpec")
	add(d.SupportedVersions == nil, "SupportedVersions")
	add(d.JavaPlan == nil, "JavaPlan")
	add(d.ResolveTool == nil, "ResolveTool")
	add(d.PrepareContainerShim == nil, "PrepareContainerShim")
	add(d.InstallTool == nil, "InstallTool")
	add(d.GateEnv == nil, "GateEnv")
	if len(missing) > 0 {
		panic("selfcheck: Deps 装配不全，缺：" + strings.Join(missing, "、") +
			"（缺 Proc 一个探针都跑不出去、缺 GateEnv 闸门判定失效、缺 FS 的写面等于" +
			"自动修复静默失效、缺 ProbeContainers / ProbeCompose / JavaPlan 会把结论判成" +
			"「本机什么都没有」—— 全是假结论）")
	}
	return d
}

// InjectionPointCount 是 `Deps` 的注入点个数（装配守卫用它钉"别悄悄少一个"）。
func InjectionPointCount() int { return 22 }

// ── 复用的外部类型别名（避免本层再抄一份）──────────────────────────────────

type ContainerEnv = containerenv.Env

// ComposeProbe 是 `internal/compose.Probe` 的别名（compose 命令 + 版本 + 说明）。
type ComposeProbe = compose.Probe

// ToolSpecs 是 `internal/toolchain.Specs` 的别名（那一张工具链表）。
type ToolSpecs = toolchain.Specs

// ToolSpec 是 `internal/toolchain.Spec` 的别名（本层只读它的
// `key` / `title` / `version` / `executable` / `container_image`）。
type ToolSpec = toolchain.Spec

// ToolPlan 是 `internal/toolchain.Plan` 的别名（本层只读 `title` / `kind` / `detail`）。
type ToolPlan = toolchain.Plan

func decodeOutput(raw []byte) string { return proc.DecodeOutput(raw) }

func pyStrip(text string) string {
	cut := func(r rune) bool {
		if r >= 0x1c && r <= 0x1f {
			return true
		}
		switch r {
		case ' ', '\t', '\n', '\v', '\f', '\r', 0x85, 0xa0:
			return true
		}
		return r == 0x200b || r == 0x2028 || r == 0x2029 || r == 0x202f || r == 0x205f || r == 0x3000
	}
	return strings.TrimFunc(text, cut)
}

func pyStr(value any) string {
	switch typed := value.(type) {
	case nil:
		return "None"
	case string:
		return typed
	case bool:
		if typed {
			return "True"
		}
		return "False"
	default:
		return pyRepr(value)
	}
}

func pyRepr(value any) string {
	switch typed := value.(type) {
	case nil:
		return "None"
	case bool:
		if typed {
			return "True"
		}
		return "False"
	case string:
		return pytext.Repr(typed)
	case []any:
		items := make([]string, 0, len(typed))
		for _, item := range typed {
			items = append(items, pyRepr(item))
		}
		return "[" + strings.Join(items, ", ") + "]"
	case []string:
		items := make([]string, 0, len(typed))
		for _, item := range typed {
			items = append(items, pytext.Repr(item))
		}
		return "[" + strings.Join(items, ", ") + "]"
	case *pyjson.Object:
		items := make([]string, 0, typed.Len())
		for _, field := range typed.Fields() {
			items = append(items, pytext.Repr(field.Key)+": "+pyRepr(field.Value))
		}
		return "{" + strings.Join(items, ", ") + "}"
	case map[string]any:
		keys := make([]string, 0, len(typed))
		for key := range typed {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		items := make([]string, 0, len(keys))
		for _, key := range keys {
			items = append(items, pytext.Repr(key)+": "+pyRepr(typed[key]))
		}
		return "{" + strings.Join(items, ", ") + "}"
	default:
		return canonicalScalar(value)
	}
}

func pyOr(value any, fallback any) any {
	if isFalsy(value) {
		return fallback
	}
	return value
}

func isFalsy(value any) bool {
	switch typed := value.(type) {
	case nil:
		return true
	case bool:
		return !typed
	case string:
		return typed == ""
	case int:
		return typed == 0
	case int64:
		return typed == 0
	case float64:
		return typed == 0
	case []any:
		return len(typed) == 0
	case []string:
		return len(typed) == 0
	case map[string]any:
		return len(typed) == 0
	case *pyjson.Object:
		return typed == nil || typed.Len() == 0
	default:
		return false
	}
}

func canonicalScalar(value any) string {
	text, err := pyjson.Serialize(value)
	if err != nil {
		return ""
	}
	return text
}
