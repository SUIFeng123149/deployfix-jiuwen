package envfingerprint

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/pytext"
)

const DockerVersionReSource = `docker version\s+[\d.]+`

// ComposeVersionReSource 是 `COMPOSE_VERSION_RE` 的源文本。
const ComposeVersionReSource = `v?\d+\.\d+(\.\d+)?$`

var (
	dockerVersionRe  = regexp.MustCompile("(?i)" + DockerVersionReSource)
	composeVersionRe = regexp.MustCompile(ComposeVersionReSource)
)

type Cmd struct {
	Name string
	Argv []string
}

var RuntimeCmds = []Cmd{
	{Name: "node", Argv: []string{"node", "--version"}},
	{Name: "python", Argv: []string{"python3", "--version"}},
	{Name: "go", Argv: []string{"go", "version"}},
	{Name: "java", Argv: []string{"java", "-version"}},
	{Name: "ruby", Argv: []string{"ruby", "--version"}},
	{Name: "php", Argv: []string{"php", "--version"}},
}

var ToolCmds = []Cmd{
	{Name: "npm", Argv: []string{"npm", "--version"}},
	{Name: "pnpm", Argv: []string{"pnpm", "--version"}},
	{Name: "yarn", Argv: []string{"yarn", "--version"}},
	{Name: "mvn", Argv: []string{"mvn", "-v"}},
	{Name: "gradle", Argv: []string{"gradle", "--version"}},
	{Name: "cargo", Argv: []string{"cargo", "--version"}},
	{Name: "dotnet", Argv: []string{"dotnet", "--version"}},
	{Name: "make", Argv: []string{"make", "--version"}},
	{Name: "gcc", Argv: []string{"gcc", "--version"}},
	{Name: "cmake", Argv: []string{"cmake", "--version"}},
}

// Environment markers strings.
const (
	// OSReleasePath 是 `_env_kind` 判 WSL 的那份内核串。
	OSReleasePath = "/proc/sys/kernel/osrelease"
	// MemInfoPath 是 `_free_mem_mb` 读可用内存的那份表。
	MemInfoPath = "/proc/meminfo"
)

var ContainerMarkers = []string{"/.dockerenv", "/run/.containerenv"}

// ── 注入面 ──────────────────────────────────────────────────────────────────

// PlatformFacts 对应 `platform.system()/machine()/platform()/release()` 四个调用。
type PlatformFacts struct {
	System   string
	Machine  string
	Platform string
	Release  string
}

type RunFunc func(argv []string, timeoutSeconds int) (stdout, stderr []byte, err error)

type Deps struct {
	Which func(name string) string
	Run   RunFunc
	// Platform 对应 `platform.system/machine/platform/release`。
	Platform func() PlatformFacts
	Environ  func(name string) string
	CPUCount func() (int, bool)
	ReadText func(path string) (string, error)
	// OpenText 对应内建 `open(p, encoding="utf-8")` 后整份读走（`_free_mem_mb` 那条路）。
	OpenText func(path string) (string, error)
	// Exists 对应 `Path(p).exists()`。
	Exists func(path string) bool
	// ResolveCompose 对应 `services.compose.resolve_compose()`。
	ResolveCompose func() []string
	// NativeWindows 对应 `winhost.native_windows()`。
	NativeWindows func() bool
	// WindowsListenPorts 对应 `winhost.listen_ports()`（真跑 `netstat -ano`）。
	WindowsListenPorts func() []int
	// WindowsMemoryMB 对应 `winhost.memory_mb()`（CIM 查询）。
	WindowsMemoryMB func() (total int, hasTotal bool, free int, hasFree bool)
	Decode          func(raw []byte) string
	GateEnv         func(string) string
}

func (d Deps) Require() {
	missing := []string{}
	check := func(name string, present bool) {
		if !present {
			missing = append(missing, name)
		}
	}
	check("Which", d.Which != nil)
	check("Run", d.Run != nil)
	check("Platform", d.Platform != nil)
	check("Environ", d.Environ != nil)
	check("CPUCount", d.CPUCount != nil)
	check("ReadText", d.ReadText != nil)
	check("OpenText", d.OpenText != nil)
	check("Exists", d.Exists != nil)
	check("ResolveCompose", d.ResolveCompose != nil)
	check("NativeWindows", d.NativeWindows != nil)
	check("WindowsListenPorts", d.WindowsListenPorts != nil)
	check("WindowsMemoryMB", d.WindowsMemoryMB != nil)
	check("Decode", d.Decode != nil)
	check("GateEnv", d.GateEnv != nil)
	if len(missing) > 0 {
		panic("envfingerprint: 缺少注入点 " + strings.Join(missing, "、") +
			"（缺一个就会给出「看着像成功」的假指纹，见 docs/go-architecture.md §10.4 第 33/43/69 条）")
	}
}

// ── `_capture` / `_capture_first_line` ──────────────────────────────────────

func (d Deps) Capture(args []string, timeoutSeconds int) *string {
	if len(args) == 0 {
		return nil
	}
	exe := d.Which(args[0])
	if exe == "" {
		return nil
	}
	argv := append([]string{exe}, args[1:]...)
	stdout, stderr, err := d.Run(argv, timeoutSeconds)
	if err != nil {
		return nil
	}
	output := d.Decode(stdout) + d.Decode(stderr)
	text := strings.TrimSpace(output)
	if text == "" {
		return nil
	}
	return &text
}

func (d Deps) CaptureFirstLine(args []string, timeoutSeconds int) *string {
	output := d.Capture(args, timeoutSeconds)
	if output == nil {
		return nil
	}
	lines := pytext.SplitLines(*output)
	if len(lines) == 0 {
		return nil
	}
	first := lines[0]
	return &first
}

// ── 端口解析（纯函数）───────────────────────────────────────────────────────

func pyIsDigit(text string) bool {
	if text == "" {
		return false
	}
	for _, char := range text {
		if char < '0' || char > '9' {
			return false
		}
	}
	return true
}

func ParseSSOutput(text string) []int {
	ports := map[int]bool{}
	for _, line := range pytext.SplitLines(text) {
		for _, field := range strings.Fields(line) {
			if !strings.Contains(field, ":") {
				continue
			}
			index := strings.LastIndex(field, ":")
			tail := field[index+1:]
			tail = strings.TrimRight(tail, ".")
			tail = strings.TrimRight(tail, "]")
			tail = strings.TrimRight(tail, "*")
			if pyIsDigit(tail) {
				value, err := strconv.Atoi(tail)
				if err == nil {
					ports[value] = true
				}
				break // 每行只有 local 地址列
			}
		}
	}
	return sortedKeys(ports)
}

func ParseWindowsNetstat(text string) []int {
	ports := map[int]bool{}
	for _, line := range pytext.SplitLines(text) {
		if !strings.Contains(line, "LISTENING") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		local := fields[1]
		if !strings.Contains(local, ":") {
			continue
		}
		index := strings.LastIndex(local, ":")
		tail := strings.TrimRight(local[index+1:], "]")
		if pyIsDigit(tail) {
			value, err := strconv.Atoi(tail)
			if err == nil {
				ports[value] = true
			}
		}
	}
	return sortedKeys(ports)
}

func sortedKeys(items map[int]bool) []int {
	out := make([]int, 0, len(items))
	for key := range items {
		out = append(out, key)
	}
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && out[j-1] > out[j]; j-- {
			out[j-1], out[j] = out[j], out[j-1]
		}
	}
	return out
}

// ── 端口 / 内存 / 磁盘 / 环境形态 ───────────────────────────────────────────

func (d Deps) PortsFromSS() []int {
	if d.NativeWindows() {
		return d.WindowsListenPorts()
	}
	output := d.Capture([]string{"ss", "-tlnH"}, 5)
	if output == nil {
		return []int{}
	}
	return ParseSSOutput(*output)
}

func (d Deps) WindowsListenerPorts() []int {
	exe := d.Which("netstat.exe")
	if exe == "" {
		return []int{}
	}
	output := d.Capture([]string{exe, "-ano"}, 8)
	if output == nil {
		return []int{}
	}
	return ParseWindowsNetstat(*output)
}

func (d Deps) FreeMemMB() (int, bool) {
	if d.NativeWindows() {
		_, _, free, hasFree := d.WindowsMemoryMB()
		if !hasFree {
			return 0, false
		}
		return free, true
	}
	text, err := d.OpenText(MemInfoPath)
	if err != nil {
		return 0, false
	}
	for _, line := range splitFileLines(text) {
		if !strings.HasPrefix(line, "MemAvailable:") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			return 0, false
		}
		value, convErr := strconv.Atoi(strings.ReplaceAll(fields[1], "_", ""))
		if convErr != nil {
			return 0, false
		}
		return value / 1024, true
	}
	return 0, false
}

func splitFileLines(text string) []string {
	return strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
}

func (d Deps) DiskFreeGB() (float64, bool) {
	output := d.Capture([]string{"df", "-Pk", "/"}, 5)
	if output == nil {
		return 0, false
	}
	lines := pytext.SplitLines(*output)
	if len(lines) == 0 {
		return 0, false
	}
	fields := strings.Fields(lines[len(lines)-1])
	if len(fields) < 4 {
		return 0, false
	}
	kb, err := strconv.ParseInt(strings.ReplaceAll(fields[3], "_", ""), 10, 64)
	if err != nil {
		return 0, false
	}
	return roundOneDecimalKB(kb), true
}

func roundOneDecimalKB(kb int64) float64 {
	scaled := kb * 10
	quotient := scaled >> 20
	remainder := scaled & ((1 << 20) - 1)
	half := int64(1) << 19
	if remainder > half || (remainder == half && quotient%2 != 0) {
		quotient++
	}
	return float64(quotient) / 10
}

func (d Deps) EnvKind() string {
	release := ""
	if text, err := d.ReadText(OSReleasePath); err == nil {
		release = text
	}
	lowered := strings.ToLower(release)
	if strings.Contains(lowered, "microsoft") || strings.Contains(lowered, "wsl") {
		return "wsl"
	}
	for _, marker := range ContainerMarkers {
		if d.Exists(marker) {
			return "container"
		}
	}
	return "bare"
}

func (d Deps) ProxyEnv() string {
	if value := d.Environ("http_proxy"); value != "" {
		return value
	}
	return d.Environ("https_proxy")
}

// ── 版本探测 ────────────────────────────────────────────────────────────────

func (d Deps) DockerVersion() *string {
	output := d.Capture([]string{"docker", "--version"}, 5)
	if output == nil {
		return nil
	}
	match := dockerVersionRe.FindString(*output)
	if match == "" {
		return nil
	}
	return &match
}

func (d Deps) ComposeVersion() *string {
	base := d.ResolveCompose()
	for _, args := range [][]string{
		append(append([]string{}, base...), "version", "--short"),
		append(append([]string{}, base...), "version"),
	} {
		output := d.Capture(args, 5)
		if output == nil {
			continue
		}
		stripped := strings.TrimSpace(*output)
		if match := composeVersionRe.FindString(stripped); match != "" {
			return &match
		}
		lines := pytext.SplitLines(stripped)
		if len(lines) == 0 {
			continue
		}
		first := strings.TrimSpace(lines[0])
		if first != "" {
			trimmed := pytext.TruncateRunes(first, 80)
			return &trimmed
		}
	}
	return nil
}

func (d Deps) KubectlVersion() *string {
	output := d.Capture([]string{"kubectl", "version", "--client"}, 8)
	if output == nil {
		return nil
	}
	lines := pytext.SplitLines(*output)
	if len(lines) == 0 {
		return nil
	}
	trimmed := pytext.TruncateRunes(strings.TrimSpace(lines[0]), 80)
	return &trimmed
}

func (d Deps) HelmVersion() *string {
	output := d.Capture([]string{"helm", "version", "--short"}, 8)
	if output == nil {
		return nil
	}
	lines := pytext.SplitLines(*output)
	if len(lines) == 0 {
		return nil
	}
	trimmed := pytext.TruncateRunes(strings.TrimSpace(lines[0]), 80)
	return &trimmed
}

func (d Deps) RuntimeExec() *pyjson.Object {
	probes := []Cmd{
		{Name: "node", Argv: []string{"node", "-p", "process.execPath"}},
		{Name: "python", Argv: []string{"python3", "-c", "import sys;print(sys.executable)"}},
	}
	fields := []pyjson.Field{}
	for _, probe := range probes {
		if path := d.CaptureFirstLine(probe.Argv, 8); path != nil {
			fields = append(fields, pyjson.F(probe.Name, *path))
		}
	}
	return pyjson.NewObjectFrom(fields...)
}

// ── 指纹 ────────────────────────────────────────────────────────────────────

type Fingerprint struct {
	System         *string
	Machine        *string
	Platform       *string
	Kernel         *string
	DockerVersion  *string
	ComposeVersion *string
	KubectlVersion *string
	HelmVersion    *string
	Runtimes       *pyjson.Object
	RuntimeExec    *pyjson.Object
	Tools          *pyjson.Object
	EnvKind        string
	DiskFreeGB     *float64
	ProxyEnv       string
	PortsInUse     []int
	FreeMemMB      *int
	CPUCount       *int
}

func (f *Fingerprint) ToDict() *pyjson.Object {
	ports := make([]any, 0, len(f.PortsInUse))
	for _, port := range f.PortsInUse {
		ports = append(ports, port)
	}
	return pyjson.NewObjectFrom(
		pyjson.F("system", deref(f.System)),
		pyjson.F("machine", deref(f.Machine)),
		pyjson.F("platform", deref(f.Platform)),
		pyjson.F("kernel", deref(f.Kernel)),
		pyjson.F("docker_version", deref(f.DockerVersion)),
		pyjson.F("compose_version", deref(f.ComposeVersion)),
		pyjson.F("kubectl_version", deref(f.KubectlVersion)),
		pyjson.F("helm_version", deref(f.HelmVersion)),
		pyjson.F("runtimes", f.Runtimes),
		pyjson.F("runtime_exec", f.RuntimeExec),
		pyjson.F("tools", f.Tools),
		pyjson.F("env_kind", f.EnvKind),
		pyjson.F("disk_free_gb", derefFloat(f.DiskFreeGB)),
		pyjson.F("proxy_env", f.ProxyEnv),
		pyjson.F("ports_in_use", ports),
		pyjson.F("free_mem_mb", derefInt(f.FreeMemMB)),
		pyjson.F("cpu_count", derefInt(f.CPUCount)),
	)
}

func CollectEnv(d Deps) *Fingerprint {
	// ── 结构体字面量的求值顺序 = 书写顺序（前八段）────────────────────────────
	facts := d.Platform()
	fingerprint := &Fingerprint{
		System:         strPtr(facts.System),
		Machine:        strPtr(facts.Machine),
		Platform:       strPtr(facts.Platform),
		Kernel:         strPtr(facts.Release),
		DockerVersion:  d.DockerVersion(),
		ComposeVersion: d.ComposeVersion(),
		KubectlVersion: d.KubectlVersion(),
		HelmVersion:    d.HelmVersion(),
		Runtimes:       captureTable(d, RuntimeCmds),
		Tools:          captureTable(d, ToolCmds),
		RuntimeExec:    d.RuntimeExec(),
	}
	fingerprint.PortsInUse = unionSorted(d.PortsFromSS(), d.WindowsListenerPorts())
	if free, ok := d.FreeMemMB(); ok {
		fingerprint.FreeMemMB = &free
	}
	if disk, ok := d.DiskFreeGB(); ok {
		fingerprint.DiskFreeGB = &disk
	}
	fingerprint.EnvKind = d.EnvKind()
	fingerprint.ProxyEnv = d.ProxyEnv()
	if count, ok := d.CPUCount(); ok {
		fingerprint.CPUCount = &count
	}
	return fingerprint
}

func captureTable(d Deps, cmds []Cmd) *pyjson.Object {
	fields := []pyjson.Field{}
	for _, cmd := range cmds {
		value := d.CaptureFirstLine(cmd.Argv, 5)
		if value == nil {
			fields = append(fields, pyjson.F(cmd.Name, nil))
			continue
		}
		fields = append(fields, pyjson.F(cmd.Name, *value))
	}
	return pyjson.NewObjectFrom(fields...)
}

func unionSorted(left, right []int) []int {
	seen := map[int]bool{}
	for _, item := range append(append([]int{}, left...), right...) {
		seen[item] = true
	}
	return sortedKeys(seen)
}

// ── 小工具 ──────────────────────────────────────────────────────────────────

func deref(value *string) any {
	if value == nil {
		return nil
	}
	return *value
}

func derefFloat(value *float64) any {
	if value == nil {
		return nil
	}
	return *value
}

func derefInt(value *int) any {
	if value == nil {
		return nil
	}
	return *value
}

func strPtr(text string) *string { return &text }

func Constants() *pyjson.Object {
	cmds := func(items []Cmd) any {
		fields := []pyjson.Field{}
		for _, item := range items {
			argv := make([]any, 0, len(item.Argv))
			for _, arg := range item.Argv {
				argv = append(argv, arg)
			}
			fields = append(fields, pyjson.F(item.Name, argv))
		}
		return pyjson.NewObjectFrom(fields...)
	}
	return pyjson.NewObjectFrom(
		pyjson.F("runtime_cmds", cmds(RuntimeCmds)),
		pyjson.F("tool_cmds", cmds(ToolCmds)),
		pyjson.F("docker_re", DockerVersionReSource),
		pyjson.F("compose_re", ComposeVersionReSource),
	)
}

var ErrSubprocessGateClosed = errors.New(
	"子进程未启动（闸门未开：" + EnvAllowSubprocess + "=1 —— 环境指纹要跑 docker/node/mvn 等二十几条命令，" +
		"见 docs/go-architecture.md §10.4 第 55 条）")

// FormatRunError 把 runner 的错误折成一句可审计的说明（诊断用，不进契约）。
func FormatRunError(err error) string {
	if err == nil {
		return ""
	}
	return fmt.Sprintf("%v", err)
}
