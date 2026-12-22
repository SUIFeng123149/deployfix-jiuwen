// Package compose 是 `services/compose.py`（140 行）的 Go 实现：**compose 命令解析**
// （单一事实来源，v0.25.0）。
//
// 一句话：本机到底该用 `docker compose`（v2 插件）还是 standalone `docker-compose`（真 Windows
// 实测：Docker Desktop 的 `docker-compose.exe` 在 PATH 上，而 `docker compose` 报
// `unknown command`）—— 探错就会让能力表谎报"compose 不可用"、让部署命令直接失败。
//
// 参考实现给出唯一入口 `resolve_compose()`，探测顺序（**顺序是契约**）：
//
//  1. docker compose version --short   → ["docker", "compose"]      （常规，v2 插件）
//  2. docker compose version           → ["docker", "compose"]      （某些 CLI 不认 --short）
//  3. docker-compose version --short   → ["docker-compose"]         （standalone v2，Windows 实测命中）
//  4. podman compose / nerdctl compose（按 backends 表顺序；nerdctl 只问 `--help`）
//  5. 都没探到 → 回落 ["docker", "compose"]（保持旧行为，由执行阶段自然报错）
//
// 结果带 TTL 缓存（探测含 subprocess，UI 会频繁问能力表）。
//
// # 安全闸门（用户明令，违反 = 这一轮白干）
//
// 探测就是**真起子进程**（`docker compose version`）。这台机器的 WSL 网络模式见 `DECISIONS` D51（2026-09-19 那次事故当时是 mirrored；2026-09-22 用户已切 NAT），
// 起子进程这一档必须挂显式闸门，默认关着：
//
//	DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS=1   真跑探测子进程
//
// 闸门挂在**生产原语**上（`System` 装配出来的 `Run`），不是挂在业务分支上（docs §10.4 第 108 条）。
// 关着时 `Run` 回 `ErrSubprocessGateClosed`，而调用方（`runProbe`）**照参考实现**把"原语起不来"
// 折成 `(-1, "")` = 参考实现里"这条命令不可用"那条**既有**分支 → 最终回落到 `docker compose`。
// 也就是说：**闸门关着时本机表现得像"没装 compose"**（与参考实现在干净机器上同结果），
// 而不是回一个"看起来探过了"的假结论；闸门状态另有 `GateClosedProbe()` 如实回答。
package compose

import (
	"errors"
	"regexp"
	"strings"
	"sync"
	"time"

	"deployfix/src/internal/gateenv"
	"deployfix/src/internal/pyjson"
)

// DefaultCompose 都没探到时回落到的命令（参考实现里的 `DEFAULT_COMPOSE`）。
var DefaultCompose = []string{"docker", "compose"}

// DefaultTimeout 参考实现 `probe_compose(timeout=20)` 的默认超时（秒）。
const DefaultTimeout = 20 * time.Second

// CacheTTLSeconds 是探测结论的缓存时长（参考实现的 `_CACHE_TTL_S = 60.0`）。
const CacheTTLSeconds = 60.0

// EnvAllowSubprocess 是**真起探测子进程**的闸门。
//
// 与 `internal/intake` 的 `EnvAllowSubprocess` 是**同一个环境变量**（同一道闸门）；
// 两处各自有一份常量是为了让"哪一层会起进程"在两侧都 grep 得到
// （`TestSubprocessGateEnvNameIsShared` 盯着这两个字符串不许漂）。
const EnvAllowSubprocess = "DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS"

// ErrSubprocessGateClosed 闸门关着时生产 `Run` 原语交回的 error。
//
// 它**不是**"命令不可用"：那是"探过了、没有"；这里**一次都没探**。两者在用户那里必须分得开
// （docs §10.4 第 55/72 条）—— 所以 `GateClosedProbe()` 如实回答闸门状态。
var ErrSubprocessGateClosed = errors.New(
	"compose 探测未进行（闸门未开：" + EnvAllowSubprocess + "=1 —— 真起子进程见 " +
		"docs/go-architecture.md §10.4 第 55 条）")

// ── 结论 ────────────────────────────────────────────────────────────────────

// Probe 是一次 compose 探测的结论（对应参考实现的 `ComposeProbe` 数据类）。
type Probe struct {
	// Cmd 该用哪个命令前缀。
	Cmd []string
	// Label 人类可读说明（哪个来源）。
	Label string
	// Version 版本串（可能为空，不影响"可用"）。
	Version string
	// Detected True = 真的探到了；False = 回落到默认。
	Detected bool
}

// OK 复刻参考实现的 `ComposeProbe.ok` 属性（= `detected`）。
func (p Probe) OK() bool { return p.Detected }

// ToDict 复刻参考实现的 `ComposeProbe.to_dict()`（**键序 = dict 字面量顺序**：
// cmd / label / version / detected —— 响应体与诊断包都读它）。
func (p Probe) ToDict() *pyjson.Object {
	cmd := make([]any, 0, len(p.Cmd))
	for _, item := range p.Cmd {
		cmd = append(cmd, item)
	}
	return pyjson.NewObjectFrom(
		pyjson.F("cmd", cmd),
		pyjson.F("label", p.Label),
		pyjson.F("version", p.Version),
		pyjson.F("detected", p.Detected),
	)
}

// Candidate 是一条候选（说明 + 命令前缀，顺序即优先级）。
type Candidate struct {
	Label string
	Cmd   []string
}

// Candidates 复刻参考实现的 `_candidates()`（**声明序就是优先级**）。
func Candidates() []Candidate {
	return []Candidate{
		{"docker compose（v2 插件，--short）", []string{"docker", "compose"}},
		{"docker-compose（standalone）", []string{"docker-compose"}},
		{"podman compose", []string{"podman", "compose"}},
		{"nerdctl compose", []string{"nerdctl", "compose"}},
	}
}

// versionRe 复刻 `re.search(r"v?(\d+\.\d+[\w.+-]*)", output)`。
//
// **登记在案**：Go 的 `\w` 只认 ASCII（Python 的 `\w` 含 Unicode 词字符）——
// 与 detect / toolchain 那两批同一族差异；版本串本来就只会出现 ASCII。
var versionRe = regexp.MustCompile(`v?(\d+\.\d+[\w.+-]*)`)

// ParseVersion 从 `Docker Compose version v5.4.0` / `5.4.0` 里取版本串。
func ParseVersion(output string) string {
	match := versionRe.FindStringSubmatch(output)
	if match == nil {
		return ""
	}
	return match[1]
}

// ── 注入面 ──────────────────────────────────────────────────────────────────

// RunFunc 是 `run_text(argv, timeout)` 的注入点（真实现起子进程）。
//
// 返回 `(rc, stdout+stderr, err)`：`err` 只表示"原语自己起不来"（OSError / 超时），
// 调用方按参考实现折成 `(-1, "")`。
type RunFunc func(argv []string, timeout time.Duration) (int, string, error)

// Deps 是这一层的注入面（对应参考实现里那些"读机器"的模块级名字）。
type Deps struct {
	// Which `shutil.which`（探测前先问"这条命令在不在"）。
	Which func(name string) string
	// Run `proc.run_text`（**真起子进程**；生产的这一份挂闸门）。
	Run RunFunc
	// Now `time.monotonic`（TTL 缓存判据；注入才能把"过期重探"冻进契约）。
	Now func() float64
	// GateEnv 读闸门环境（生产 = `os.Getenv`；单测/验收传"全空"以只跑关着的那条路）。
	GateEnv func(string) string
}

// Require 断言每一个注入点都接上了 —— 缺哪个就点哪个的名。
//
// **必须逐项写 `== nil`**，不能装进 `any` 再判空（docs §10.4 第 69/80 条）。
func (d Deps) Require() Deps {
	missing := []string{}
	add := func(absent bool, name string) {
		if absent {
			missing = append(missing, name)
		}
	}
	add(d.Which == nil, "Which")
	add(d.Run == nil, "Run")
	add(d.Now == nil, "Now")
	add(d.GateEnv == nil, "GateEnv")
	if len(missing) > 0 {
		panic("compose: Deps 装配不全，缺：" + strings.Join(missing, "、") +
			"（缺 Which 会把「本机有 compose」判成没有、缺 Run 探测一个字节都跑不出去、" +
			"缺 Now 的 TTL 缓存永远不命中/永远命中、缺 GateEnv 闸门判定失效；全是假结论）")
	}
	return d
}

// GateClosedProbe 如实回答"compose 探测闸门是不是关着"（验收/诊断说明结论来源用）。
// `getenv` 传 nil 时读进程环境（与生产装配同口径）。
func GateClosedProbe(getenv func(string) string) bool {
	return !gateenv.On(envOrOS(getenv), EnvAllowSubprocess)
}

// ── TTL 缓存（参考实现是模块级 `_cache`；Go 侧同样进程级 + 互斥锁）──────────────

var (
	cacheMu    sync.Mutex
	cacheAt    float64
	cacheProbe *Probe
)

// InvalidateCache 清缓存（参考实现的 `invalidate_cache()`：测试用，也供"用户刚装完 compose"重探）。
func InvalidateCache() {
	cacheMu.Lock()
	defer cacheMu.Unlock()
	cacheAt = 0
	cacheProbe = nil
}

// CachedReason 复刻 `compose_reason()`：上一次探测的说明（给能力表/诊断显示"为什么用这个命令"）。
func CachedReason() string {
	cacheMu.Lock()
	defer cacheMu.Unlock()
	if cacheProbe == nil {
		return ""
	}
	return cacheProbe.Label
}

// ── 探测 ────────────────────────────────────────────────────────────────────

// ProbeOptions 一次探测的入参（对应参考实现的 `probe_compose(*, timeout, runner, use_cache)`）。
type ProbeOptions struct {
	// Timeout 每条探测命令的超时（参考实现默认 20 秒）。
	Timeout time.Duration
	// Runner **显式注入的替身**：非 nil 时"不缓存"（照抄参考实现那句
	// `if runner is None: _cache.update(...)` —— 注入的替身不该污染生产缓存）。
	Runner RunFunc
	// UseCache 允许命中 TTL 缓存（`resolve_compose` 传 true）。
	UseCache bool
}

// runProbe 复刻参考实现的 `_run(argv, timeout)`：
// 命令不在 → `(-1, "")`；原语报错/超时 → `(-1, "")`；否则 `(rc, stdout+stderr)`。
//
// **注意 `which` 只在这条路上问**：参考实现写的是 `run = runner or _run`，所以**显式注入的
// 替身会把 `_run`（连同那句 `shutil.which`）整条绕过**——金标里 `compose_runner_param_is_not_cached`
// 那条用例的 `calls` 里一个 `which` 都没有，就是这个分工的证据。
func (d Deps) runProbe(argv []string, timeout time.Duration) (int, string) {
	if d.Which(argv[0]) == "" {
		return -1, ""
	}
	code, output, err := d.Run(argv, timeout)
	if err != nil {
		return -1, "" // "原语起不来"折成"这条命令不可用"（参考实现的既有分支）
	}
	return code, output
}

// ProbeCompose 复刻 `probe_compose`：按候选顺序探测 → `Probe`；都没探到则回落默认命令。
//
// 返回 error 只为一件事：**显式注入的 `Runner` 自己抛了**——参考实现在那条路上没有 try/except
// （`rc, out = run(probe, timeout)` 直接冒泡），所以这里也原样交回，不折成"没探到"。
func (d Deps) ProbeCompose(opts ProbeOptions) (Probe, error) {
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	if opts.UseCache && opts.Runner == nil {
		cacheMu.Lock()
		hit := cacheProbe
		fresh := d.Now()-cacheAt < CacheTTLSeconds
		cacheMu.Unlock()
		if hit != nil && fresh {
			return *hit, nil
		}
	}
	// probe 一次：注入替身走它自己（绕过 which、异常冒泡）；否则走 `_run` 那条既有分支。
	probe := func(argv []string) (int, string, error) {
		if opts.Runner != nil {
			return opts.Runner(argv, timeout)
		}
		code, output := d.runProbe(argv, timeout)
		return code, output, nil
	}
	var result *Probe
	for _, candidate := range Candidates() {
		probes := [][]string{
			append(append([]string{}, candidate.Cmd...), "version", "--short"),
			append(append([]string{}, candidate.Cmd...), "version"),
		}
		if len(candidate.Cmd) == 2 && candidate.Cmd[0] == "nerdctl" && candidate.Cmd[1] == "compose" {
			// nerdctl 没有 compose version 子命令（参考实现只问 `--help`）
			probes = [][]string{append(append([]string{}, candidate.Cmd...), "--help")}
		}
		for _, probeArgv := range probes {
			code, output, err := probe(probeArgv)
			if err != nil {
				return Probe{}, err
			}
			if code == 0 {
				result = &Probe{Cmd: append([]string{}, candidate.Cmd...), Label: candidate.Label,
					Version: ParseVersion(output), Detected: true}
				break
			}
		}
		if result != nil {
			break
		}
	}
	if result == nil {
		result = &Probe{Cmd: append([]string{}, DefaultCompose...),
			Label: "未探测到 compose（回落到默认命令）", Detected: false}
	}
	if opts.Runner == nil { // 只缓存真实探测（注入的替身不缓存）
		cacheMu.Lock()
		cacheAt = d.Now()
		cacheProbe = result
		cacheMu.Unlock()
	}
	return *result, nil
}

// ResolveCompose 复刻 `resolve_compose`：部署/验证要用哪个 compose 命令
// （**所有 compose 调用都应当走这里**；带 TTL 缓存）。
//
// 它走的是**默认原语**那条路（`runner=None`），所以 `_run` 的既有分支保证它**不报错**。
// `config` 保留为参数与参考实现同签名 —— 参考实现那边也是 `_ = config`（预留配置覆盖）。
func (d Deps) ResolveCompose(config map[string]any) []string {
	_ = config
	probe, err := d.ProbeCompose(ProbeOptions{Timeout: DefaultTimeout, UseCache: true})
	if err != nil { // 默认原语永远不会走到这里（见上）；真走到了就按参考实现的兜底给默认命令
		return append([]string{}, DefaultCompose...)
	}
	return append([]string{}, probe.Cmd...)
}

// WithFile 复刻 `with_file(base, compose_file)`：`<compose 命令> [-f 文件]`。
func WithFile(base []string, composeFile string) []string {
	out := append([]string{}, base...)
	if composeFile != "" {
		out = append(out, "-f", composeFile)
	}
	return out
}

// WithProfiles 在 base 之后追加 **用户显式选择的** compose profile（每个 profile 一组
// `--profile <名字>`）。
//
// # 为什么是**新函数**而不是给 WithFile 加参数
//
// `WithFile` 是参考实现 `with_file(base, compose_file)` 的逐字节对位，金标 `compose` 域的
// `calls` 逐条冻着它 —— 给它加参数等于把一条**已冻结的契约**变成"看调用方心情"。
// 这里另起一个纯函数：**空 profiles ⇒ 返回与 base 逐字节相同的副本**（不追加任何东西），
// 于是"没选 profile"这条老路径连一个 token 都不多。
//
// # 顺序（`-f` 之后）
//
// `docker compose [-f 文件] --profile p1 --profile p2 <子命令>`：profile 是**全局选项**，
// 必须排在子命令之前；与 `-f` 的先后没有语义差别，这里固定"文件在前、profile 在后"，
// 让 argv 形状唯一、可逐字节断言。
//
// # 为什么 profiles 里要过滤空串 / 去重
//
// 这个函数的入参最终来自用户的显式选择（以及 `intake` 读出来的声明表）—— 空串会拼出
// 一条 `--profile ""`（compose 会当成一个叫空串的 profile，行为不可预期），重复项则是
// "同一个 profile 说两遍"的噪音。**只做机械的清洗，不猜任何一个没被显式选择的名字。**
func WithProfiles(base []string, profiles []string) []string {
	out := append([]string{}, base...)
	seen := map[string]bool{}
	for _, profile := range profiles {
		name := strings.TrimSpace(profile)
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		out = append(out, "--profile", name)
	}
	return out
}

// VerbatimCandidates 给金标/诊断的候选表（`[[label, [cmd…]], …]`，**保序**）。
func VerbatimCandidates() []any {
	out := []any{}
	for _, candidate := range Candidates() {
		cmd := make([]any, 0, len(candidate.Cmd))
		for _, item := range candidate.Cmd {
			cmd = append(cmd, item)
		}
		out = append(out, []any{candidate.Label, cmd})
	}
	return out
}

// Constants 返回本层照抄参考实现的常量表（`testdata/golden/compose` 的 `constants` 段对账用）。
func Constants() *pyjson.Object {
	defaults := make([]any, 0, len(DefaultCompose))
	for _, item := range DefaultCompose {
		defaults = append(defaults, item)
	}
	return pyjson.NewObjectFrom(
		pyjson.F("DEFAULT_COMPOSE", defaults),
		pyjson.F("CACHE_TTL_S", CacheTTLSeconds),
		pyjson.F("CANDIDATES", VerbatimCandidates()),
	)
}

// FormatTimeout 把超时折成参考实现 `calls` 里那个整数秒（金标对账用）。
func FormatTimeout(timeout time.Duration) int {
	return int(timeout / time.Second)
}
