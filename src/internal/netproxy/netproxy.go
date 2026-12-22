// Package netproxy 是「代理自动探测与克隆回落」的行为等价迁移（`src/deployfix/netproxy.py`，v0.56.29）。
//
// **用户原话**：「我要从 github 克隆一个项目，不通过代理工具代理的方式是无法成功的，希望应用自己
// 识别、自动切到代理方式克隆」。为什么必须应用自己做：`git clone` 只认**环境变量**代理
// （`http_proxy`/`https_proxy`/`all_proxy`），而 Clash / v2rayN 这类工具默认只改
// **Windows 系统代理（注册表 WinINET）** —— git 不读它，于是"系统代理开着但 git 直连超时"。
//
// 做法（直连优先，失败才回落，**全程不改用户的全局 git 配置**）：
//
//  1. 先直连试一次（带 `GIT_TERMINAL_PROMPT=0`，绝不挂在等密码上）；
//  2. 失败且**看起来是网络问题**时，按顺序找候选代理：环境变量 → Windows 系统代理（注册表）→
//     常见本地代理端口（逐个 TCP 探测，只试"真有人在监听"的）；
//  3. 每个候选都用 `git -c http.proxy=<候选> -c https.proxy=<候选> clone …` 重试
//     （HTTP 候选失败会自动再试同端口的 `socks5h://`）；
//  4. 结果如实回报：用了哪个代理、试过哪些、失败原因是什么 —— **不谎报成功，也不静默改环境**。
//
// **可注入**：环境变量 / 平台判定 / 注册表读取 / TCP 探测 / `/etc/resolv.conf` /
// 默认路由（`/proc/net/route`）/ `which` / 子进程执行全在 `Deps` 里，所以"命令形态"与
// "回落顺序"在任何平台上都能被金标逐字对账。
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

// networkMarkers `_looks_network_error` 的正向词表（顺序与参考实现一致）。
var networkMarkers = []string{"could not resolve host", "couldn't resolve host",
	"connection timed out", "connection refused", "failed to connect", "connection reset",
	"network is unreachable", "operation timed out", "timed out", "ssl", "tls", "proxy",
	"early eof", "rpc failed"}

// proxyEnvKeys `env_proxies` 关心的环境变量（**顺序即优先级**）。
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
	// Environ 当前环境（`os.environ`；nil → 真环境）。
	Environ func() map[string]string
	// IsWindows / IsLinux 平台判定（Python 的 `os.name == "nt"` / `sys.platform.startswith("linux")`）。
	IsWindows func() bool
	IsLinux   func() bool
	// ResolvConf 读 `/etc/resolv.conf` 的文本（ok=false → 读不到；host_candidates 用）。
	ResolvConf func() (string, bool)
	// DefaultRoute 读 **Linux 默认路由的网关**（`/proc/net/route` 里 `Destination=00000000`
	// 那一行的 `Gateway`），ok=false → 读不到 / 没有默认路由（`host_candidates` 用）。
	//
	// **为什么要有这一条**（`DECISIONS` **D51** 登记的那个缺口）：本机 WSL 从 `mirrored`
	// 切到 **`nat`** 之后，`/etc/resolv.conf` 的 nameserver（`10.255.255.254`）是
	// **DNS 隧道端点**（`dnsTunneling` 默认开），它**只答 DNS**，不是宿主回环；
	// NAT 下**真正的宿主在 vEthernet 网关那一侧**（实测 `172.24.16.1`）
	// ⇒ 只认 nameserver 的候选表在这种组合下**少了唯一一个真地址**。
	//
	// **为什么是 `/proc/net/route` 而不是 `ip route show default`**：后者要**起子进程**，
	// 那会凭空多出一条子进程原语、并连带要求一道子进程闸门（§10.4 第 108 / 176 条：
	// 先数原语、再定闸门数）。`/proc/net/route` 是**只读文件**（`ip` 命令自己读的就是它），
	// 与已有的 `ResolvConf` 同类 ⇒ **本层只多一条只读原语、不新增任何闸门**。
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

// LooksNetworkError 这条 git 报错像不像"网络到不了"（而不是认证 / 仓库不存在）。
//
// 注意一条**参考实现的真实行为**（金标 `clone/direct_timeout_is_not_network_error` 钉住）：
// 直连**超时**时 Python 把细节写成中文 `超时（90s）`，它不含任何英文网络词 → 被判成
// "不是网络问题" → **不会去试代理**。这是参考实现的行为，Go 侧照抄（不许"顺手修好"）。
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

// SystemProxy Windows **系统代理**（注册表 WinINET）→ 候选代理 URL 列表。
//
// `ProxyServer` 有两种写法：`host:port`（全部协议共用）与 `http=h:p;https=h:p;socks=h:p`（分协议）。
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

// HostCandidateSource 是"这个宿主候选地址是从哪来的"（**来源可观测**）。
//
// 为什么要把来源做成数据而不是注释：候选表在 `nat` + DNS 隧道下**少过**一个真地址
// （`DECISIONS` D51），而只打印一串 IP 时没人看得出哪个是"宿主回环"、哪个是
// "只答 DNS 的隧道端点"。来源进结构体之后，`say` 与真机验收都能**逐条点名**它。
type HostCandidateSource struct {
	// Host 是候选地址。
	Host string
	// Source 是它的来源（中文短句，直接给用户看）。
	Source string
}

// 候选来源的三个名字（**只在这里定义一次**：金标 / 验收 / 报告都引用它）。
const (
	// HostSourceLoopback 本机回环（代理工具装在本机时它就在这儿）。
	HostSourceLoopback = "本机回环（127.0.0.1）"
	// HostSourceResolvConf `/etc/resolv.conf` 的 nameserver。
	//
	// ⚠ `mirrored` 模式下它就是宿主回环（`10.255.255.254`）；**`nat` + DNS 隧道下
	// 它只答 DNS**（D51）—— 文案把这个前提写出来，免得下一个人以为它是"宿主地址"。
	HostSourceResolvConf = "/etc/resolv.conf 的 nameserver（nat + DNS 隧道下只答 DNS）"
	// HostSourceDefaultRoute 默认路由的网关（NAT 下宿主就在这一侧）。
	HostSourceDefaultRoute = "默认路由的网关（/proc/net/route，NAT 下宿主在这一侧）"
)

// HostCandidateSources 本地代理监听地址的候选，**且逐条带来源**。
//
// 顺序（= 先试谁）：
//
//	① `127.0.0.1`（本机回环：代理工具装在本机 / mirrored 模式下都靠它）；
//	② **默认路由的网关**（NAT 下这才是真宿主；D51 补回来的那一条）；
//	③ `/etc/resolv.conf` 的每个 nameserver（历史启发式：mirrored 下它就是宿主）。
//
// 为什么把网关排在 nameserver **前面**：`mirrored` 下两者指向同一台机器（`127.0.0.1`
// 也通，所以顺序无所谓）；而 **`nat` + DNS 隧道**下 nameserver 是死路一条、网关才是真宿主
// ⇒ 只有把网关排前面，"先试最可能的那一个"这句话才仍然成立。
//
// **登记在案的有意差异**（`testdata/golden/netproxy/allowed_differences.json`）：
// 参考实现 `netproxy.host_candidates` 只做 ① ③（Python 侧冻结，D52），
// ②是本轨按 D51 补的 —— 金标把这条差异**显式登记**，Python 侧解冻后必须同改。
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
	// ② 默认路由的网关（D51）。
	if gateway, ok := d.defaultRoute(); ok {
		add(gateway, HostSourceDefaultRoute)
	}
	// ③ resolv.conf 的 nameserver。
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
			continue // 有意差异：参考实现会在这里 IndexError
		}
		add(fields[1], HostSourceResolvConf)
	}
	return out
}

// HostCandidates 本地代理监听地址的候选（只要地址；签名与语义**保持参考实现那一份**）。
//
// WSL 里跑时代理通常开在 **Windows 宿主**上 —— 那要用宿主机 IP，不能只试 127.0.0.1。
// 来源与顺序见 `HostCandidateSources`（本函数就是它的投影）。
//
// **记录在案的有意差异**：参考实现遇到畸形行（`nameserver` 后面没有 IP）会 `IndexError`
// **崩掉**（它只 catch 了 `OSError`）；Go 侧保守跳过该行（这种输入不该出现，崩掉没有价值）。
func (d Deps) HostCandidates() []string {
	return HostCandidatesFromSources(d.HostCandidateSources())
}

// HostCandidatesFromSources 抽出候选表里的地址（**保序**；去重已在构造时做过）。
//
// 导出的理由：金标要能断言"这两个公开面不许分叉"（地址序列与来源表必须一一对应）。
func HostCandidatesFromSources(items []HostCandidateSource) []string {
	out := make([]string, 0, len(items))
	for _, item := range items {
		out = append(out, item.Host)
	}
	return out
}

// HostCandidateNotes 把候选表折成"逐条点名来源"的一行行文本（给 `say` / WARN 用）。
//
// 形状是 `地址 ← 来源`：`%s` 的读者是用户 —— 出问题时他要能回答
// "到底试过哪几个地址、为什么试它"（那正是 D51 里缺的那一问）。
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

// CandidateProxies 按"最可能"的顺序给出候选代理（去重）。
//
// 顺序：环境变量 → 系统代理（注册表）→ 本机常见端口（先 127.0.0.1 再宿主 IP）。
// 只有**探测到在监听**的本地端口才进候选，避免拿一堆死端口去耗时间。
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

// GitArgv `git clone` 的命令形态（**代理只用 `-c` 临时参数**：不碰用户的全局 git 配置）。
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
	Candidates    []string
	DirectTimeout time.Duration
	ProxyTimeout  time.Duration
	Say           func(string)
	// ExplainAuthFailures 打开「认得出就补一段下一步」（v0.56.144）。
	//
	// **零值 = 老行为**：金标 `clone` 域冻着 `error` 原文（`auth_error_no_retry` 那条就是
	// 认证失败），默认补话会当场改变它 ⇒ 金标假件不设，生产 `intake.systemClone` 恒置 true。
	ExplainAuthFailures bool
	// Credential 按 host 取凭据（v0.56.147，P4 第二步）。
	//
	// **零值 = 老行为**：金标 `clone` 域不设它 ⇒ 子进程 env 与老版本逐字节一致。
	// 注入只走 `GIT_CONFIG_*`（见 `credential.go`），令牌不进 argv、不进日志。
	Credential CloneCredentialFor
}

// Clone 克隆：**直连优先，失败自动找代理重试**。
//
// 全过程不修改用户的 git 全局配置、不改环境变量；代理只通过 `-c` 与子进程 env 传进去。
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
		// v0.56.144：**先在产生处脱敏**再截断 —— 用户把令牌写进地址时，这句 stderr 会原样
		// 进日志 / 界面 / 模型上下文（D41/D47）。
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
		// 认证失败 / 仓库不存在这类问题，换代理也解决不了 —— 直接把原因还回去。
		log("· 直连失败且不像是网络问题（换代理也没用）：" + firstLineOr(detail, "无输出", 160))
		return CloneResult{OK: false, Attempts: attempts, Err: explain(detail, opts.ExplainAuthFailures)}
	}

	log("· 直连失败（像网络不通），开始找本机代理…")
	// **候选来源可观测**（D51）：把"试过哪几个地址、每个是从哪来的"如实说清 ——
	// 这一层最容易出的错不是"没探测"，而是"探测了错的那一个地址却不吭声"。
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

// credUser 日志里显示的用户名（空 → 默认名），**永远不含令牌**。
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

// cloneEnv 子进程环境：`{**os.environ, GIT_TERMINAL_PROMPT: "0", GIT_ASKPASS: …, NO_PROXY: …}`。
// `GIT_TERMINAL_PROMPT=0` 的意义：绝不挂在"等输入用户名/密码"上。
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
	// 参考实现用 `read_text(encoding="utf-8")`（非法字节会抛）；这里用容错解码 ——
	// 反正只取 `nameserver` 那一行的 IP，用不着因为一个坏字节把探测带崩。
	return proc.DecodeOutput(raw), true
}

// readDefaultRoute 读 Linux 默认路由的网关（**只读一个文件，不起子进程**）。
//
// 数据来源 `/proc/net/route`（`ip route show default` 读的就是它）：
//
//	Iface  Destination  Gateway   Flags RefCnt Use Metric Mask MTU Window IRTT
//	eth0   00000000     011018AC  0003  0      0   0      00000000 0 0      0
//
// 这里只认 `Destination == 00000000`（默认路由）那一行，网关按 **小端 8 位十六进制**解
// （`011018AC` → `172.24.16.1`）。读不到 / 没有默认路由 / 网关是 `0.0.0.0` ⇒ `ok=false`
// （"没读到"与"读到 0.0.0.0"都不能当成一个可用的宿主地址）。
//
// **非 Linux 平台**：`/proc` 不存在 ⇒ 自然 `ok=false`（与 `ResolvConf` 同形，不必再加平台分支）。
func readDefaultRoute() (string, bool) {
	raw, err := os.ReadFile("/proc/net/route")
	if err != nil {
		return "", false
	}
	return parseDefaultRoute(proc.DecodeOutput(raw))
}

// parseDefaultRoute 从 `/proc/net/route` 的文本里取默认路由的网关（**纯函数**，单测直接钉）。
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

// hexLERouteToIPv4 把 `/proc/net/route` 的网关字段（**小端** 8 位十六进制）折成点分十进制。
//
// 小端 = 每两个十六进制字符是一个字节、**字节顺序倒过来**：`011018AC` → `AC.18.10.01`。
// 非法输入（长度不是 8 / 非十六进制）→ 空串（**保守跳过**，不猜一个地址出来）。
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

// probeTCP 端口上有没有人在监听（**决定要不要把它当候选**，省掉无谓的 git 重试）。
func probeTCP(host string, port int, timeout time.Duration) bool {
	conn, err := net.DialTimeout("tcp", fmt.Sprintf("%s:%d", host, port), timeout)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

// errorKind 给"起子进程失败"配一个类型名（金标把这一段掩成 `<ERR>`，§10.2）。
//
// 为什么默认是 `Error` 而不是 `%T`：Python 这里只 catch `OSError`（其它异常直接冒泡），
// 所以"能走到这一行的"错误本质上都是 OSError 家族（找不到可执行文件 / 权限 / 资源不足）。
// 更关键的是：**类型名会参与 `_looks_network_error` 的判断** —— 第一版打印 Go 的真实类型
// `*netproxy_test.plainError`，里面那个 "proxy" 命中了网络词表，于是"起不来"被当成"网络不通"
// 去试代理想当然地跑偏了（金标 `clone/runner_oserror` 当场抓到）。固定成不含网络词的短名。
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
