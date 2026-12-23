// Package envfingerprint 是 `env/fingerprint.py`（268 行）的 Go 实现：
// **环境指纹采集**（OS / 架构 / docker / 运行时版本 / 监听端口 / 内存与磁盘 / 代理 / 运行环境形态）。
//
// 它是 `capabilities` 生产装配里那个**已知缺口**的真实现（P2 第十一块起 `CollectEnv` 一直返回
// 空指纹，"指纹进 Agent 上下文与能力表"这件事因此少了一半）—— 也是 `/api/v1/capabilities`
// 的 `host` / `forms` 段与 Agent 首条消息共用的那份环境事实。
//
// # 两道安全纪律（用户明令，见 docs §10.4 第 55 条）
//
// 这一层**真的会碰外部世界**：`_capture` 会 `shutil.which` + `subprocess.run`
// （docker / kubectl / helm / node / mvn / df / ss / netstat.exe … 最多二十几条命令）。
// 这台机器的 WSL 网络模式见 `DECISIONS` D51（2026-09-19 那次事故当时是 mirrored；2026-09-22 用户已切 NAT），真起探测进程曾经把 DSH Desktop 宿主应用直接断网
// （2026-09-19 实测，代价是重启电脑）。所以生产原语 `systemRunner` **自己挂**
// `DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS`（默认关着，与 `internal/intake` / `internal/compose` /
// `internal/reuse` 共用同一个环境变量名 —— 同名常量在 `asmConstGuard` 里有一条相等守卫）。
//
// **闸门在"生产原语"上，不在业务分支上**（§10.4 第 108 条）：关着时 `Run` 交回
// `ErrSubprocessGateClosed`，`Capture` 把它折成 `nil`（= 参考实现在"这条命令不存在 /
// 起不来 / 超时"时给的同一个形状）—— 于是关着时**一个子进程都不起**，指纹里"命令探出来的"
// 那些字段如实为空，而不是返回"试过了都失败"那种看起来像失败过的假形状。
//
// 为什么这一层可以折（而 `internal/intake` 的克隆分支不能折，见 §10.4 第 118 条）：
// 指纹里每个字段的**语义**本来就是"探到就给、探不到就给 None"（参考实现的降级约定写在
// 模块 docstring 里：「命令不存在或超时 → 对应字段为 None，不抛异常」）。所以"未探测"与
// "没装"在这一层的**结果是同一个形状** —— 差别由落痕哨兵 `ExternalCalls()` 与
// `GateClosed()` 如实回答，绝不静默。
//
// # 有意差异（登记在册，见 docs §12.18）
//
//   - `\d` / `\s` 只认 ASCII（Python 是 Unicode 语义；同 `internal/intake` 的登记）；
//   - `str.strip()` 的 `\x1c-\x1f` 四个控制字符（Go 的 `strings.TrimSpace` 不认）；
//   - `platform.platform()` 的 `-with-glibc…` 尾巴（CPython 的 C 库探测）在 Go 侧没有对位，
//     生产实现给 `<System>-<Release>-<Machine>`；该字段**没有任何已迁消费者**
//     （能力表读的是 `system` / `machine` / `release` 三个）；
//   - `int()` 的 PEP 515 下划线（`int("1_0")` == 10）在 `_disk_free_gb` 那条路上不实现。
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

// ── 常量表（**逐字节照抄**参考实现；常量表也是契约，§10.4 第 103/117 条）─────────

// DockerVersionReSource 是 `DOCKER_VERSION_RE` 的正则**源文本**（`re.IGNORECASE` 是编译选项，
// 不进源文本 —— Go 侧编译时补 `(?i)`，源文本照样逐字节对账）。
const DockerVersionReSource = `docker version\s+[\d.]+`

// ComposeVersionReSource 是 `COMPOSE_VERSION_RE` 的源文本。
const ComposeVersionReSource = `v?\d+\.\d+(\.\d+)?$`

var (
	dockerVersionRe  = regexp.MustCompile("(?i)" + DockerVersionReSource)
	composeVersionRe = regexp.MustCompile(ComposeVersionReSource)
)

// Cmd 是 RUNTIME_CMDS / TOOL_CMDS 的一行（**声明序是契约**）。
type Cmd struct {
	Name string
	Argv []string
}

// RuntimeCmds 复刻 `RUNTIME_CMDS`（解释器版本；`java -version` 的输出走 stderr，`_capture` 已合并）。
var RuntimeCmds = []Cmd{
	{Name: "node", Argv: []string{"node", "--version"}},
	{Name: "python", Argv: []string{"python3", "--version"}},
	{Name: "go", Argv: []string{"go", "version"}},
	{Name: "java", Argv: []string{"java", "-version"}},
	{Name: "ruby", Argv: []string{"ruby", "--version"}},
	{Name: "php", Argv: []string{"php", "--version"}},
}

// ToolCmds 复刻 `TOOL_CMDS`（构建/部署工具链版本）。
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

// ContainerMarkers 是 `_env_kind` 的容器标记文件（**声明序是契约**：命中第一个就回 container）。
var ContainerMarkers = []string{"/.dockerenv", "/run/.containerenv"}

// ── 注入面 ──────────────────────────────────────────────────────────────────

// PlatformFacts 对应 `platform.system()/machine()/platform()/release()` 四个调用。
type PlatformFacts struct {
	System   string
	Machine  string
	Platform string
	Release  string
}

// RunFunc 是 `subprocess.run([exe, *args], capture_output=True, timeout=…, check=False)` 的注入点。
//
// 返回值就是那次调用的可观察结果：`stdout` / `stderr` 是**原始字节**（解码交给 `Decode`，
// 与参考实现先拿到 bytes 再 `decode_output` 一致）；`err` 非 nil 表示那次调用**没成**
// （超时 / 起不来）—— 参考实现把这两种都折成 `None`。
type RunFunc func(argv []string, timeoutSeconds int) (stdout, stderr []byte, err error)

// Deps 这一层的注入点（**逐个显式**，`Require()` 点名缺哪个）。
type Deps struct {
	// Which 对应 `shutil.which`（**不是子进程**，只是查 PATH）。
	Which func(name string) string
	// Run 对应 `subprocess.run`（**生产实现自己挂闸门**）。
	Run RunFunc
	// Platform 对应 `platform.system/machine/platform/release`。
	Platform func() PlatformFacts
	// Environ 对应 `os.environ.get(name)`（缺 → ""）。
	Environ func(name string) string
	// CPUCount 对应 `os.cpu_count()`（可能没有这个事实 → (0,false) = None）。
	CPUCount func() (int, bool)
	// ReadText 对应 `Path(p).read_text(encoding="utf-8", errors="ignore")`（读不了 → error）。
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
	// Decode 对应 `proc.decode_output`（UTF-8 → GBK 系回退，永不抛）。
	Decode func(raw []byte) string
	// GateEnv 读闸门环境（生产装配用；金标重放给恒空 —— 注入的假原语不看它）。
	GateEnv func(string) string
}

// Require 逐个点名缺的注入点（**缺就 panic**，绝不静默兜底）。
//
// 为什么必须有它（§10.4 第 33/43/69 条）：少了 `Which` → 每条命令都"没装"；少了 `Run` →
// 指纹全是"没探到"；少了 `Decode` → 输出是乱码；少了 `NativeWindows` → Windows 上永远走
// POSIX 分支。这些都是**看着像成功**的假结论，只有"装配时炸"才拦得住。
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

// Capture 复刻 `_capture(args, timeout=5)`：执行命令捕获输出；缺失/超时/失败 → nil。
//
// 三条顺序都是契约：① 先 `shutil.which(args[0])`（落空**不跑命令**）；
// ② 真跑的是 `[exe, *args[1:]]`（**用 which 解析出来的路径**当 argv[0]）；
// ③ `decode_output(stdout) + decode_output(stderr)` 之后再 `.strip()`，空串 → nil。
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

// CaptureFirstLine 复刻 `_capture_first_line`：`output.splitlines()[0] if output else None`。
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

// pyIsDigit 是 `str.isdigit()` 的 ASCII 子集（**登记在案的有意差异**：Python 还认 Unicode
// 十进制数字与上标 —— 上标那类在参考实现里会 `int()` 抛 ValueError，真机上不会出现）。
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

// ParseSSOutput 复刻 `_parse_ss_output(text)`：`ss -tlnH` 输出 → 监听端口（升序去重）。
//
// 逐字照抄的两处：① 每行**只取第一个**带 `:` 且尾段是数字的字段（`break`）；
// ② 尾段依次 `rstrip(".")` → `rstrip("]")` → `rstrip("*")`（**顺序不能换**，
// 换了 `9090]*` 那种串的结果就不一样）。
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

// ParseWindowsNetstat 复刻 `_parse_windows_netstat(text)`：`netstat -ano` 的 LISTENING 行。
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

// sortedKeys 把集合折成**升序**切片（Python 的 `sorted(set)`）。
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

// PortsFromSS 复刻 `_ports_from_ss()`：Windows 走 `winhost`（`netstat -ano`），POSIX 走 `ss -tlnH`。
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

// WindowsListenerPorts 复刻 `_windows_listener_ports()`：补 interop 盲区（WSL 的 ss 看不到
// Windows 侧监听）。
//
// **`which` 会被问两次**（先查存在、再进 `_capture`）—— 这一条顺序也是契约。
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

// FreeMemMB 复刻 `_free_mem_mb()`：Windows 走 `winhost.memory_mb()`（CIM），POSIX 走
// `/proc/meminfo` 的 `MemAvailable`（**整除 1024**）。
//
// 返回值第二项 = "有没有这个事实"（Python 的 `None`）。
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
			// 参考实现这里 `line.split()[1]` 会抛 IndexError（不被 except OSError 接住）
			// → 整条 collect_env 炸。真机上不会出现；Go 侧如实回"没有这个事实"。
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

// splitFileLines 复刻"文本模式下逐行迭代一个文件"：Python 的 universal newlines 把 `\r\n`
// 翻译成 `\n`，且**只在 `\n` 上断行**（与 `str.splitlines()` 不是一回事）。
func splitFileLines(text string) []string {
	return strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
}

// DiskFreeGB 复刻 `_disk_free_gb()`：`df -Pk /` 最后一行的第 4 列（KB）→ GB，**保留 1 位**。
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

// roundOneDecimalKB 复刻 `round(kb / 1024 / 1024, 1)`。
//
// 为什么不写 `math.Round(x*10)/10`：`kb / 1024 / 1024` 是精确的二进制小数（分母 2^20），
// 而 CPython 的 `round(x, 1)` 做的是**对双精度值正确舍入到一位小数**（半值取偶）。
// 先乘 10 会再引入一次舍入 —— 这一层用整数算：`n = round_half_even(kb*10 / 2^20)`，
// 结果 `n/10` 取最近的双精度（对 `n < 2^53` 就是精确的那一位）。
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

// EnvKind 复刻 `_env_kind()`：`wsl` / `container` / `bare`。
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

// ProxyEnv 复刻 `_proxy_env()`：`http_proxy` 优先，其次 `https_proxy`，都没有 → 空串。
//
// **短路也是契约**：`http_proxy` 有值时**不会**去问 `https_proxy`（`calls` 里看得出来）。
func (d Deps) ProxyEnv() string {
	if value := d.Environ("http_proxy"); value != "" {
		return value
	}
	return d.Environ("https_proxy")
}

// ── 版本探测 ────────────────────────────────────────────────────────────────

// DockerVersion 复刻 `_docker_version()`：只在输出里**搜** `docker version <数字>`。
//
// WSL 集成没开时 `docker --version` 会打印一段提示文字 —— 匹配不上就回 nil（照抄）。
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

// ComposeVersion 复刻 `_compose_version()`：**走统一解析器**（插件 → standalone），
// 两条探测写法（`version --short` → `version`）。
//
// 注意 `_capture` 内部会**再问一次** `which`（`base[0]` 被解析成真路径）。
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
			// `first[:80]`（**按字符**截断）
			trimmed := pytext.TruncateRunes(first, 80)
			return &trimmed
		}
	}
	return nil
}

// KubectlVersion 复刻 `_kubectl_version()`：`kubectl version --client` 首行，**按字符截 80**。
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

// HelmVersion 复刻 `_helm_version()`：`helm version --short` 首行，**按字符截 80**。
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

// RuntimeExec 复刻 `_runtime_exec()`：解释器**真实路径**（跨环境判定依据）。
//
// 两个探针的**声明序是契约**（`node` 先、`python` 后）。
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

// Fingerprint 对应 `models.EnvFingerprint`（**字段声明序 = 序列化序**，进 Agent 上下文与
// 能力表的那份文本）。指针字段为 nil 表示"没这个事实"（Python 的 `None`）。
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

// ToDict 把指纹折成**保序对象**（键序 = `EnvFingerprint` 的字段声明序）。
//
// 为什么要保序：这份 dict 会进 Agent 首条消息与诊断包（用户可见文本），
// 而 `encoding/json` 只认 Go 的 map（按键排序）—— §10.4 第 49/77 条。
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

// CollectEnv 复刻 `collect_env()`：本机环境指纹。
//
// 各段的**求值顺序是契约**（金标按发生顺序记"读了哪些机器"）：platform 四项 → docker →
// compose → kubectl → helm → runtimes → tools → runtime_exec → ports_in_use → free_mem →
// disk_free → env_kind → proxy_env → cpu_count。所以这里是**顺序赋值**，
// 不是"把全部计算塞进一个结构体字面量"（字面量的求值顺序在 Go 里是书写顺序，
// 但把 `env_kind` 写进字面量就会让它在 ports/free_mem/disk_free **之前**发生 —— 金标当场红）。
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
	// ── 后面几段必须**按参考实现的书写顺序**逐条求值 ─────────────────────────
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

// captureTable 复刻那两个 dict 推导（`{name: _capture_first_line(cmd) …}`）。
//
// 值可能是 `nil`（Python 的 `None`）—— 保序对象**保留**这个 nil 值。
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

// unionSorted 复刻 `sorted(set(a) | set(b))`。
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

// Constants 把常量表交给金标对账（`constants` 那一条用例）。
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

// ErrSubprocessGateClosed 生产 runner 在闸门关着时交回的 error
// （`Capture` 把它折成 nil = 参考实现"这条命令没成"的既有形状，见文件头）。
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
