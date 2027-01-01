package netproxy

import (
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"deployfix/src/internal/proc"
	"deployfix/src/internal/pytext"
)

// 常见本地代理端口（顺序 = 先试最可能的）：Clash / Clash Verge / v2rayN / 通用。
var DefaultPorts = []int{7890, 7897, 10809, 1080, 2080, 10808, 7891, 8889, 8080, 3128}

const (
	// DirectTimeoutS 直连尝试的超时（太长用户干等，太短会误判"慢但能通"）。
	DirectTimeoutS = 90
	// ProxyTimeoutS 走代理时的超时。
	ProxyTimeoutS = 900
)

// NoRetryMarkers 这些错误说明"不是网络问题"，别浪费时间去试代理。
var NoRetryMarkers = []string{"authentication failed", "could not read username",
	"repository not found", "not found", "permission denied (publickey)",
	"invalid username or password"}

var networkMarkers = []string{"could not resolve host", "couldn't resolve host",
	"connection timed out", "connection refused", "failed to connect", "connection reset",
	"network is unreachable", "operation timed out", "timed out", "ssl", "tls", "proxy",
	"early eof", "rpc failed"}

var proxyEnvKeys = []string{"https_proxy", "HTTPS_PROXY", "http_proxy", "HTTP_PROXY",
	"all_proxy", "ALL_PROXY"}

// ErrTimeout 表示这一次 git 调用超时（Python 侧对应 `subprocess.TimeoutExpired`）。
var ErrTimeout = errors.New("超时")

// RunResult 是一次 git 调用的结果（Python 的 `CompletedProcess` 子集）。
type RunResult struct {
	Code   int
	Stdout string
	Stderr string
}

// Deps 这一层"读这台机器 / 起子进程"的注入点（生产用 `System()`）。
type Deps struct {
	Environ func() map[string]string
	// IsWindows / IsLinux 平台判定（Python 的 `os.name == "nt"` / `sys.platform.startswith("linux")`）。
	IsWindows    func() bool
	IsLinux      func() bool
	ResolvConf   func() (string, bool)
	DefaultRoute func() (string, bool)
	// ProbeTCP 端口上有没有人在监听（`socket.create_connection`）。
	ProbeTCP func(host string, port int, timeout time.Duration) bool
	// Which 找可执行文件（`shutil.which`）。
	Which func(name string) bool
	// SystemProxyValues 读 Windows 系统代理（注册表 WinINET）：`(启用?, ProxyServer, 读到了吗)`。
	// 非 Windows 恒 `ok=false`（平台原语在 `sysproxy_*.go`）。
	SystemProxyValues func() (bool, string, bool)
	// Runner 跑一次 git（生产走 `internal/proc`；超时返回 `ErrTimeout`）。
	Runner func(argv []string, timeout time.Duration, env map[string]string) (RunResult, error)
}

// System 生产用注入点。
func System() Deps {
	return Deps{
		Environ:           environMap,
		IsWindows:         func() bool { return runtime.GOOS == "windows" },
		IsLinux:           func() bool { return runtime.GOOS == "linux" },
		ResolvConf:        readResolvConf,
		DefaultRoute:      readDefaultRoute,
		ProbeTCP:          probeTCP,
		Which:             func(name string) bool { _, err := exec.LookPath(name); return err == nil },
		SystemProxyValues: systemProxyValues,
		Runner:            runGit,
	}
}

func LooksNetworkError(text string) bool {
	low := strings.ToLower(text)
	for _, marker := range NoRetryMarkers {
		if strings.Contains(low, marker) {
			return false
		}
	}
	for _, marker := range networkMarkers {
		if strings.Contains(low, marker) {
			return true
		}
	}
	return strings.TrimSpace(low) == ""
}

// EnvProxies 环境变量里的代理（git 自己也会读，但我们要知道它们、并显式传给子进程）。
func (d Deps) EnvProxies(environ map[string]string) []string {
	if environ == nil {
		environ = d.environ()
	}
	out := []string{}
	for _, key := range proxyEnvKeys {
		value := strings.TrimSpace(environ[key])
		if value != "" && !slices.Contains(out, value) {
			out = append(out, value)
		}
	}
	return out
}

func (d Deps) SystemProxy(environ map[string]string) []string {
	if !d.isWindows() {
		return []string{}
	}
	if environ == nil {
		environ = d.environ()
	}
	if environ["DEPLOYFIX_NO_SYSTEM_PROXY"] != "" {
		return []string{}
	}
	enabled, server, ok := d.systemProxyValues()
	if !ok || !enabled {
		return []string{}
	}
	server = strings.TrimSpace(server)
	if server == "" {
		return []string{}
	}
	out := []string{}
	if strings.Contains(server, "=") { // 分协议写法
		parts := map[string]string{}
		for _, piece := range strings.Split(server, ";") {
			if key, value, found := strings.Cut(piece, "="); found {
				parts[key] = value
			}
		}
		for _, scheme := range []string{"https", "http", "socks", "socks5"} {
			value := strings.TrimSpace(parts[scheme])
			if value == "" {
				continue
			}
			if strings.HasPrefix(scheme, "socks") {
				out = append(out, "socks5h://"+value)
			} else {
				out = append(out, "http://"+value)
			}
		}
		return out
	}
	// 单一写法：同一个地址既能当 http 代理用，也常被 Clash 同时开 socks。
	return []string{"http://" + server, "socks5h://" + server}
}

type HostCandidateSource struct {
	// Host 是候选地址。
	Host string
	// Source 是它的来源（中文短句，直接给用户看）。
	Source string
}

const (
	// HostSourceLoopback 本机回环（代理工具装在本机时它就在这儿）。
	HostSourceLoopback   = "本机回环（127.0.0.1）"
	HostSourceResolvConf = "/etc/resolv.conf 的 nameserver（nat + DNS 隧道下只答 DNS）"
	// HostSourceDefaultRoute 默认路由的网关（NAT 下宿主就在这一侧）。
	HostSourceDefaultRoute = "默认路由的网关（/proc/net/route，NAT 下宿主在这一侧）"
)

func (d Deps) HostCandidateSources() []HostCandidateSource {
	out := []HostCandidateSource{{Host: "127.0.0.1", Source: HostSourceLoopback}}
	add := func(host string, source string) {
		host = strings.TrimSpace(host)
		if host == "" || slices.Contains(HostCandidatesFromSources(out), host) {
			return
		}
		out = append(out, HostCandidateSource{Host: host, Source: source})
	}
	if !d.isLinux() {
		return out
	}
	if gateway, ok := d.defaultRoute(); ok {
		add(gateway, HostSourceDefaultRoute)
	}
	text, ok := d.resolvConf()
	if !ok {
		return out
	}
	for _, line := range pytext.SplitLines(text) {
		if !strings.HasPrefix(strings.TrimSpace(line), "nameserver") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		add(fields[1], HostSourceResolvConf)
	}
	return out
}

func (d Deps) HostCandidates() []string {
	return HostCandidatesFromSources(d.HostCandidateSources())
}

func HostCandidatesFromSources(items []HostCandidateSource) []string {
	out := make([]string, 0, len(items))
	for _, item := range items {
		out = append(out, item.Host)
	}
	return out
}

func HostCandidateNotes(items []HostCandidateSource) []string {
	out := make([]string, 0, len(items))
	for _, item := range items {
		out = append(out, item.Host+" ← "+item.Source)
	}
	return out
}

// CandidateOptions `CandidateProxies` 的可选参数（nil 切片 = 用默认）。
type CandidateOptions struct {
	Environ map[string]string
	Ports   []int
	Hosts   []string
}

func (d Deps) CandidateProxies(opts CandidateOptions) []string {
	out := []string{}
	add := func(item string) {
		item = strings.TrimSpace(item)
		if item != "" && !slices.Contains(out, item) {
			out = append(out, item)
		}
	}
	for _, item := range d.EnvProxies(opts.Environ) {
		add(item)
	}
	for _, item := range d.SystemProxy(opts.Environ) {
		add(item)
	}
	hosts := opts.Hosts
	if hosts == nil {
		hosts = d.HostCandidates()
	}
	ports := opts.Ports
	if ports == nil {
		ports = DefaultPorts
	}
	for _, host := range hosts {
		for _, port := range ports {
			if d.probeTCP(host, port, 250*time.Millisecond) {
				add(fmt.Sprintf("http://%s:%d", host, port))
				add(fmt.Sprintf("socks5h://%s:%d", host, port))
			}
		}
	}
	return out
}

func GitArgv(url, dest, proxy string) []string {
	argv := []string{"git"}
	if proxy != "" {
		argv = append(argv, "-c", "http.proxy="+proxy, "-c", "https.proxy="+proxy)
	}
	return append(argv, "clone", "--depth", "1", url, dest)
}

// Attempt 一次尝试的如实记录。
type Attempt struct {
	Proxy  string
	OK     bool
	Detail string
}

// CloneResult `Clone` 的结果：`{ok, proxy, attempts, error}`。
type CloneResult struct {
	OK       bool
	Proxy    string
	Attempts []Attempt
	Err      string
}

// CloneOptions `Clone` 的可选参数（零值即默认；`Candidates == nil` = "没给，去探测"）。
type CloneOptions struct {
	Candidates          []string
	DirectTimeout       time.Duration
	ProxyTimeout        time.Duration
	Say                 func(string)
	ExplainAuthFailures bool
	Credential          CloneCredentialFor
}

func (d Deps) Clone(url, dest string, opts CloneOptions) CloneResult {
	log := opts.Say
	if log == nil {
		log = func(string) {}
	}
	direct := opts.DirectTimeout
	if direct <= 0 {
		direct = DirectTimeoutS * time.Second
	}
	proxyTimeout := opts.ProxyTimeout
	if proxyTimeout <= 0 {
		proxyTimeout = ProxyTimeoutS * time.Second
	}
	env := cloneEnv(d.environ())
	// 凭据只在这个子进程的 env 里出现一次（`credential.go` 有完整理由）。
	if opts.Credential != nil {
		if host := HostOfURL(url); host != "" {
			if cred, found := opts.Credential(host); found {
				if injected, ok := withCredentialEnv(env, SchemeOfURL(url), host, cred); ok {
					env = injected
					log("· 已用配置里的凭据（" + credUser(cred) + "@" + host +
						"，令牌只走子进程环境，不进 argv / 日志）")
				}
			}
		}
	}
	attempts := []Attempt{}

	attempt := func(proxy string, timeout time.Duration) (bool, string) {
		result, err := d.runner()(GitArgv(url, dest, proxy), timeout, env)
		if err != nil {
			if errors.Is(err, ErrTimeout) {
				return false, fmt.Sprintf("超时（%ds）", int(timeout.Seconds()))
			}
			return false, errorKind(err) + ": " + err.Error()
		}
		out := RedactCloneText(strings.TrimSpace(result.Stderr + result.Stdout))
		return result.Code == 0, pytext.TruncateRunes(out, 600)
	}
	record := func(proxy string, ok bool, detail string) {
		attempts = append(attempts, Attempt{Proxy: proxy, OK: ok,
			Detail: pytext.TruncateRunes(detail, 200)})
	}

	ok, detail := attempt("", direct)
	record("", ok, detail)
	if ok {
		log("· 直连克隆成功（没用代理）")
		return CloneResult{OK: true, Proxy: "", Attempts: attempts}
	}
	if !LooksNetworkError(detail) {
		log("· 直连失败且不像是网络问题（换代理也没用）：" + firstLineOr(detail, "无输出", 160))
		return CloneResult{OK: false, Attempts: attempts, Err: explain(detail, opts.ExplainAuthFailures)}
	}

	log("· 直连失败（像网络不通），开始找本机代理…")
	for _, note := range HostCandidateNotes(d.HostCandidateSources()) {
		log("  · 候选地址：" + note)
	}
	cands := opts.Candidates
	if cands == nil {
		cands = d.CandidateProxies(CandidateOptions{})
	}
	if len(cands) == 0 {
		log("· 没找到可用代理（环境变量/系统代理/常见端口都没有）：" +
			"请打开代理工具，或设置 HTTPS_PROXY / git config --global http.proxy")
		return CloneResult{OK: false, Attempts: attempts,
			Err: detail + "\n（提示：本机没探测到代理；若代理在别处，" +
				"可设 HTTPS_PROXY 环境变量或 git config --global http.proxy）"}
	}
	for _, cand := range cands {
		log("· 用代理重试：" + cand)
		ok, detail = attempt(cand, proxyTimeout)
		record(cand, ok, detail)
		if ok {
			log("✓ 通过代理克隆成功：" + cand)
			return CloneResult{OK: true, Proxy: cand, Attempts: attempts}
		}
		// 同一端口常同时开 http 与 socks：http 失败就再试 socks（反之亦然）。
		alt := altScheme(cand)
		if alt != "" && !slices.Contains(cands, alt) {
			log("· 换协议重试：" + alt)
			ok, detail = attempt(alt, proxyTimeout)
			record(alt, ok, detail)
			if ok {
				log("✓ 通过代理克隆成功：" + alt)
				return CloneResult{OK: true, Proxy: alt, Attempts: attempts}
			}
		}
	}
	log("✗ 所有代理候选都失败了")
	if detail == "" {
		detail = "所有代理候选都失败"
	}
	return CloneResult{OK: false, Attempts: attempts, Err: explain(detail, opts.ExplainAuthFailures)}
}

func credUser(cred GitCredential) string {
	if strings.TrimSpace(cred.Username) == "" {
		return DefaultGitUsername
	}
	return strings.TrimSpace(cred.Username)
}

// explain 按开关决定要不要补「下一步」（关着 = 逐字节老行为）。
func explain(detail string, on bool) string {
	if !on {
		return detail
	}
	return withCloneGuidance(detail)
}

// GitAvailable 本机有没有 git（`shutil.which("git")`）。
func (d Deps) GitAvailable() bool { return d.which("git") }

// ── 生产装配 ─────────────────────────────────────────────────────────────────

func environMap() map[string]string {
	out := map[string]string{}
	for _, item := range os.Environ() {
		if name, value, found := strings.Cut(item, "="); found {
			out[name] = value
		}
	}
	return out
}

func cloneEnv(environ map[string]string) map[string]string {
	out := map[string]string{}
	for key, value := range environ {
		out[key] = value
	}
	out["GIT_TERMINAL_PROMPT"] = "0"
	out["GIT_ASKPASS"] = environ["GIT_ASKPASS"]
	out["NO_PROXY"] = "localhost,127.0.0.1,::1"
	out["no_proxy"] = "localhost,127.0.0.1,::1"
	return out
}

// runGit 生产用执行器：走 `internal/proc`（子进程唯一入口），超时映射成 `ErrTimeout`。
func runGit(argv []string, timeout time.Duration, env map[string]string) (RunResult, error) {
	result, err := proc.RunText(argv, proc.Options{Timeout: timeout,
		Env: proc.EnvironWith(env)})
	if err != nil {
		if errors.Is(err, proc.ErrTimeout) {
			return RunResult{}, ErrTimeout
		}
		return RunResult{}, err
	}
	if result == nil {
		return RunResult{Code: -1}, nil
	}
	return RunResult{Code: result.ReturnCode, Stdout: result.Stdout,
		Stderr: result.Stderr}, nil
}

// readResolvConf 读 `/etc/resolv.conf`（WSL 的宿主 IP 就在里面）。
func readResolvConf() (string, bool) {
	raw, err := os.ReadFile("/etc/resolv.conf")
	if err != nil {
		return "", false
	}
	return proc.DecodeOutput(raw), true
}

func readDefaultRoute() (string, bool) {
	raw, err := os.ReadFile("/proc/net/route")
	if err != nil {
		return "", false
	}
	return parseDefaultRoute(proc.DecodeOutput(raw))
}

func parseDefaultRoute(text string) (string, bool) {
	for _, line := range pytext.SplitLines(text) {
		fields := strings.Fields(line)
		if len(fields) < 3 {
			continue
		}
		if !strings.EqualFold(fields[1], "00000000") { // Destination = 默认路由
			continue
		}
		gateway := hexLERouteToIPv4(fields[2])
		if gateway == "" || gateway == "0.0.0.0" {
			continue
		}
		return gateway, true
	}
	return "", false
}

func hexLERouteToIPv4(value string) string {
	value = strings.TrimSpace(value)
	if len(value) != 8 {
		return ""
	}
	bytes := make([]int, 0, 4)
	for index := 3; index >= 0; index-- {
		part := value[index*2 : index*2+2]
		number, err := strconv.ParseUint(part, 16, 8)
		if err != nil {
			return ""
		}
		bytes = append(bytes, int(number))
	}
	return fmt.Sprintf("%d.%d.%d.%d", bytes[0], bytes[1], bytes[2], bytes[3])
}

func probeTCP(host string, port int, timeout time.Duration) bool {
	conn, err := net.DialTimeout("tcp", fmt.Sprintf("%s:%d", host, port), timeout)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

func errorKind(err error) string {
	if err == nil {
		return "Error"
	}
	var pathErr *os.PathError
	var execErr *exec.Error
	var sysErr *os.SyscallError
	if errors.As(err, &pathErr) || errors.As(err, &execErr) || errors.As(err, &sysErr) {
		return "OSError"
	}
	return "Error"
}

// firstLineOr 取首行（最多 limit 个字符）；空文本用 fallback。
func firstLineOr(text, fallback string, limit int) string {
	if text == "" {
		return fallback
	}
	lines := pytext.SplitLines(text)
	if len(lines) == 0 {
		return fallback
	}
	return pytext.TruncateRunes(lines[0], limit)
}

// altScheme 同一个端口的另一种协议（http ↔ socks5h）。
func altScheme(candidate string) string {
	if strings.HasPrefix(candidate, "http://") {
		return strings.ReplaceAll(candidate, "http://", "socks5h://")
	}
	return strings.ReplaceAll(candidate, "socks5h://", "http://")
}

// ── 小工具方法（注入点缺省值） ────────────────────────────────────────────────

func (d Deps) environ() map[string]string {
	if d.Environ == nil {
		return environMap()
	}
	return d.Environ()
}

func (d Deps) isWindows() bool {
	if d.IsWindows == nil {
		return runtime.GOOS == "windows"
	}
	return d.IsWindows()
}

func (d Deps) isLinux() bool {
	if d.IsLinux == nil {
		return runtime.GOOS == "linux"
	}
	return d.IsLinux()
}

func (d Deps) resolvConf() (string, bool) {
	if d.ResolvConf == nil {
		return readResolvConf()
	}
	return d.ResolvConf()
}

// defaultRoute 默认路由的网关（缺省实现 = 读 `/proc/net/route`）。
func (d Deps) defaultRoute() (string, bool) {
	if d.DefaultRoute == nil {
		return readDefaultRoute()
	}
	return d.DefaultRoute()
}

func (d Deps) probeTCP(host string, port int, timeout time.Duration) bool {
	if d.ProbeTCP == nil {
		return probeTCP(host, port, timeout)
	}
	return d.ProbeTCP(host, port, timeout)
}

func (d Deps) which(name string) bool {
	if d.Which == nil {
		_, err := exec.LookPath(name)
		return err == nil
	}
	return d.Which(name)
}

func (d Deps) systemProxyValues() (bool, string, bool) {
	if d.SystemProxyValues == nil {
		return systemProxyValues()
	}
	return d.SystemProxyValues()
}

func (d Deps) runner() func([]string, time.Duration, map[string]string) (RunResult, error) {
	if d.Runner == nil {
		return runGit
	}
	return d.Runner
}
