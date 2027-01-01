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

var DefaultCompose = []string{"docker", "compose"}

const DefaultTimeout = 20 * time.Second

const CacheTTLSeconds = 60.0

const EnvAllowSubprocess = "DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS"

var ErrSubprocessGateClosed = errors.New(
	"compose 探测未进行（闸门未开：" + EnvAllowSubprocess + "=1 —— 真起子进程见 " +
		"docs/go-architecture.md §10.4 第 55 条）")

// ── 结论 ────────────────────────────────────────────────────────────────────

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

func (p Probe) OK() bool { return p.Detected }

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

func Candidates() []Candidate {
	return []Candidate{
		{"docker compose（v2 插件，--short）", []string{"docker", "compose"}},
		{"docker-compose（standalone）", []string{"docker-compose"}},
		{"podman compose", []string{"podman", "compose"}},
		{"nerdctl compose", []string{"nerdctl", "compose"}},
	}
}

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

type RunFunc func(argv []string, timeout time.Duration) (int, string, error)

type Deps struct {
	// Which `shutil.which`（探测前先问"这条命令在不在"）。
	Which func(name string) string
	Run   RunFunc
	// Now `time.monotonic`（TTL 缓存判据；注入才能把"过期重探"冻进契约）。
	Now     func() float64
	GateEnv func(string) string
}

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

func GateClosedProbe(getenv func(string) string) bool {
	return !gateenv.On(envOrOS(getenv), EnvAllowSubprocess)
}

var (
	cacheMu    sync.Mutex
	cacheAt    float64
	cacheProbe *Probe
)

func InvalidateCache() {
	cacheMu.Lock()
	defer cacheMu.Unlock()
	cacheAt = 0
	cacheProbe = nil
}

func CachedReason() string {
	cacheMu.Lock()
	defer cacheMu.Unlock()
	if cacheProbe == nil {
		return ""
	}
	return cacheProbe.Label
}

// ── 探测 ────────────────────────────────────────────────────────────────────

type ProbeOptions struct {
	Timeout time.Duration
	Runner  RunFunc
	// UseCache 允许命中 TTL 缓存（`resolve_compose` 传 true）。
	UseCache bool
}

func (d Deps) runProbe(argv []string, timeout time.Duration) (int, string) {
	if d.Which(argv[0]) == "" {
		return -1, ""
	}
	code, output, err := d.Run(argv, timeout)
	if err != nil {
		return -1, ""
	}
	return code, output
}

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

func (d Deps) ResolveCompose(config map[string]any) []string {
	_ = config
	probe, err := d.ProbeCompose(ProbeOptions{Timeout: DefaultTimeout, UseCache: true})
	if err != nil {
		return append([]string{}, DefaultCompose...)
	}
	return append([]string{}, probe.Cmd...)
}

func WithFile(base []string, composeFile string) []string {
	out := append([]string{}, base...)
	if composeFile != "" {
		out = append(out, "-f", composeFile)
	}
	return out
}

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

func FormatTimeout(timeout time.Duration) int {
	return int(timeout / time.Second)
}
