package tools

import (
	"bytes"
	"errors"
	"io"
	"math/rand"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"deployfix/src/internal/compose"
	"deployfix/src/internal/hostpath"
	"deployfix/src/internal/k8senv"
	"deployfix/src/internal/kb"
	"deployfix/src/internal/models"
	"deployfix/src/internal/proc"
	"deployfix/src/internal/sandbox"
	"deployfix/src/internal/toolchain"
	"deployfix/src/internal/verify"
)

// 生产装配 —— 把 `Deps` 的注入点接上**真实现**（照 `internal/intake` / `internal/sandbox` /
// `internal/compose` 的模式：装配集中在一处 + `Require()` 逐项点名 + 两个守卫单测）。
//
// **闸门挂在生产原语上**（docs §10.4 第 108 条），不是挂在业务分支上：
//
//	Runner / BgLauncher  → DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS（关着时**一个进程都不起**）
//	HTTP                 → DEPLOYFIX_TOOLS_ALLOW_NETWORK   （关着时**一个字节都不出网**）
//
// 关着时处理器如实回"命令未执行（闸门未开）" / "HTTP 探测未发起（闸门未开）" ——
// **不返回**参考实现里"执行了但失败"那个形状（§10.4 第 55 条：那会让用户以为机器上真的试过了）。
//
// 落痕哨兵 `ExternalCalls()` / `NetworkCalls()` 只在**真起进程 / 真出网**时 +1，
// 是"闸门被绕开"在单测与真机验收里的唯一观测点。

// 落痕哨兵（各层自证，互不掩盖）。
var (
	externalCalls atomic.Int64
	networkCalls  atomic.Int64
)

// ExternalCalls 生产子进程原语真的起了几次进程。
func ExternalCalls() int64 { return externalCalls.Load() }

// NetworkCalls 生产出网原语真的发了几次请求。
func NetworkCalls() int64 { return networkCalls.Load() }

// ResetSentinels 把两个落痕哨兵清零（单测 / 验收分段测量用；生产代码不调）。
func ResetSentinels() {
	externalCalls.Store(0)
	networkCalls.Store(0)
}

// SystemOptions 生产装配里"由调用方决定"的部分。
type SystemOptions struct {
	// GateEnv 读闸门环境（nil → `os.Getenv`）。单测/验收传"全空"以**只跑闸门关着的那条路**。
	GateEnv func(string) string
	// Events 事件总线（nil → 不推 `log_line`）。
	Events EventSink
	// Pids 后台进程登记（nil → 不登记，与参考实现"登记失败不影响部署"同结果）。
	Pids BgRecorder
	// Config 是**会话配置**（v0.56.161）：目前只用来读 `agent.command_idle_timeout_s`
	// （前台命令连续多少秒零输出就砍整棵树）。nil → 用默认 180s；显式 0 = 关掉看门狗。
	//
	// 为什么放在装配参数上：`RunFunc` 没有 config 位，而给 `Deps` 加一个字段等于改注入点
	// 个数（18 → 19），会牵动手拼 `Deps` 的每一处与装配守卫 —— 为读一个整数不值当。
	Config map[string]any
	// Cancel 是**会话取消信号**（Web 停止按钮，v0.56.163）：通道关闭 ⇒ 正在跑的前台命令连
	// 同它的子进程树一起被砍掉。nil = 没挂（老语义不变）。
	//
	// 与 `Config` 同理放在装配参数上而不是 `Deps` 字段：不加注入点。会话级取消本来就是
	// 「这一份 `Deps` 服务哪个会话」的事，而 web 那层正是一会话一份 `Deps`。
	Cancel <-chan struct{}
}

// System 是**生产用**的 `Deps`（16 个注入点全部接上真实现）。
func System(opts SystemOptions) Deps {
	getenv := opts.GateEnv
	if getenv == nil {
		getenv = os.Getenv
	}
	composeDeps := compose.System(compose.SystemOptions{GateEnv: getenv})
	toolchainDeps := toolchain.System(toolchain.SystemOptions{GateEnv: getenv})
	verifyDeps := verify.System(verify.SystemOptions{GateEnv: getenv})
	k8senvDeps := k8senv.System(k8senv.SystemOptions{GateEnv: getenv})
	kbDeps := kb.System(kb.SystemOptions{GateEnv: getenv})
	deps := Deps{
		FS:         systemFS{},
		ExpandUser: expandUser,
		Platform:   func() string { return sandbox.AnalyzerSystem().Platform() },
		Runner:     gatedRunner(getenv, opts.Config, opts.Cancel),
		RunText:    gatedRunText(getenv),
		BgLauncher: gatedLauncher(getenv),
		HTTP:       gatedHTTP(getenv),
		Env:        systemEnv,
		Compose:    func(config map[string]any) []string { return composeDeps.ResolveCompose(config) },
		Toolchain: func(config map[string]any) map[string]string {
			table, err := toolchain.ToolchainEnv(toolchainDeps, config)
			if err != nil || table == nil {
				return map[string]string{}
			}
			out := map[string]string{}
			for _, field := range table.Fields() {
				if text, ok := field.Value.(string); ok {
					out[field.Key] = text
				}
			}
			return out
		},
		Now:     func() int64 { return time.Now().Unix() },
		UUID:    randomHex,
		Events:  opts.Events,
		Pids:    opts.Pids,
		GateEnv: getenv,
		Verify:  verifyAdapter{deps: verifyDeps},
		ClusterPlan: func(config map[string]any) (k8senv.Plan, error) {
			return k8senv.ClusterPlan(k8senvDeps, config)
		},
		ResolveTool: func(key string, root *string, config map[string]any) (*toolchain.Plan, error) {
			return toolchain.Resolve(toolchainDeps, key, root, config, toolchain.ResolveOptions{})
		},
		// 知识库检索（P2 第二十四块）：**本地面全部在 `internal/kb`**（签名 fast-path +
		// BM25/trigram + RRF + 只读 SQLite），这一层只做"取入口 + 关连接 + 拼文本"。
		// 出网那半（GitHub Search API）的闸门在 `internal/kb` 的生产 HTTP 原语上
		// （`DEPLOYFIX_KB_ALLOW_NETWORK`，默认关）—— 这一层**不重复挂**。
		GetKB: func(config map[string]any) (KBSearcher, error) {
			return kb.NewKnowledgeBase(kbDeps, config)
		},
		ProjectIssues: func(repo string, rawError string, topK int) ([]*kb.Issue, error) {
			return kb.SearchProjectIssues(kbDeps, repo, rawError, topK, nil)
		},
	}
	return deps.Require()
}

// verifyAdapter 是 `VerifyEngine` 的生产实现：薄薄一层转发到 `internal/verify`。
//
// 默认参数照参考实现的调用点：`wait_port_ready(port, timeout_s=…)` 的 host 是 `127.0.0.1`、
// poll 3s（`WaitPortReady` 内部固定）；`wait_k8s_pods` 的 poll 5s（同上）。
//
// **闸门在 `internal/verify` 的生产原语上**（子进程 / 出网各一道），这一层不重复挂 ——
// 关着时错误如实上抛，处理器把它翻成"验证未执行：…"（不是"验证失败"）。
type verifyAdapter struct {
	deps verify.Deps
}

func (a verifyAdapter) Compose(root string, targets []models.HealthTarget, cfg map[string]any,
	composeFile *string, ensure bool) (bool, []string, error) {
	return verify.VerifyCompose(a.deps, root, targets, cfg, composeFile, ensure)
}

func (a verifyAdapter) Dockerfile(root string, dockerfile *string,
	ensure bool) (bool, []string, error) {
	return verify.VerifyDockerfile(a.deps, root, dockerfile, ensure)
}

func (a verifyAdapter) Script(targets []models.HealthTarget) (bool, []string, error) {
	return verify.VerifyScript(a.deps, targets)
}

func (a verifyAdapter) ExecutedScript(targets []models.HealthTarget,
	scriptPath string, stdout string) (bool, []string, error) {
	return verify.VerifyExecutedScript(a.deps, targets, scriptPath, stdout)
}

func (a verifyAdapter) Local(targets []models.HealthTarget, hint string,
	bgPids []int) (bool, []string, error) {
	return verify.VerifyLocal(a.deps, targets, hint, bgPids)
}

func (a verifyAdapter) Services(targets []models.HealthTarget) (bool, []string, error) {
	return verify.VerifyServices(a.deps, targets)
}

func (a verifyAdapter) K8s(targets []models.HealthTarget) (bool, []string, error) {
	return verify.VerifyK8s(a.deps, targets)
}

func (a verifyAdapter) Helm(targets []models.HealthTarget) (bool, []string, error) {
	return verify.VerifyHelm(a.deps, targets)
}

func (a verifyAdapter) WaitK8sPods(app string, namespace string,
	timeoutS float64) (bool, []string, error) {
	return verify.WaitK8sPods(a.deps, app, &namespace, timeoutS, 5.0)
}

func (a verifyAdapter) WaitPortReady(port int, timeoutS float64) (bool, []string, error) {
	return verify.WaitPortReady(a.deps, port, "127.0.0.1", timeoutS, 3.0)
}

// PortOpen 是 `verify.PortReachable` 的即时探测（不 sleep、双栈 127.0.0.1 → ::1）。
//
// 超时 2.0s 与 `WaitPortReady` 内部那一处 `PortReachable(..., 2.0)` 同一个数字：
// 本机端口要么立刻回 RST，要么 2 秒足够判定"没人听"。闸门（出网）在
// `gatedConnect` 上，关着时错误如实上抛 —— 工具面把它翻成"未执行（闸门未开：…）"，
// 不伪装成"端口没开"。
func (a verifyAdapter) PortOpen(port int) (bool, error) {
	return verify.PortReachable(a.deps, port, "127.0.0.1", 2.0)
}

func (a verifyAdapter) K8sEvents(namespace string) (bool, []string, error) {
	return verify.K8sEvents(a.deps, namespace)
}

// gatedRunner 生产 runner：**闸门挂在原语上**（关着时一个进程都不起）。
//
// **v0.56.58 起是流式的**（`proc.RunStreaming`）：命令**边跑边**逐行回调 `onLine`
// （行尾同时认 `\n` 与 `\r`；stdout/stderr 在 OS 级合并 —— 即参考实现的 `stderr=STDOUT`）。
//
// 为什么换：2026-09-24 之前这里走 `proc.RunText`（**跑完才拿到合并输出**，`onLine` 事后补发）
// —— 用户报的「执行长下载或者拉取任务时，因为一直显示 exec_command 且完全没显示输出，
// 只有运行中，所以用户碰到长达 1 个小时的任务会存在误认为程序卡住的问题」就是它。
// 真机取样（会话 `s69fe71c9e7`）：`logs/039-cmd-run.err` 与 `logs/040-cmd-run.err` 之间
// **28 分 19 秒零字节**。
//
// `RunText` 仍然留着：`logs_fetch` / 自检那几条"只要最终结果"的路走 `gatedRunText`，
// 那条口径是 **stdout 与 stderr 分开**（与参考实现逐字一致），**别**把它们并到一起。
func gatedRunner(getenv func(string) string, config map[string]any, cancel <-chan struct{}) RunFunc {
	return func(argv []string, cwd string, env map[string]string, timeoutSeconds int,
		onLine func(string)) (*RunResult, error) {
		if GateClosedSubprocess(getenv) {
			return nil, ErrSubprocessGateClosed
		}
		externalCalls.Add(1)
		options := proc.Options{Dir: cwd, Env: envPairs(env)}
		if timeoutSeconds > 0 {
			options.Timeout = time.Duration(timeoutSeconds) * time.Second
		}
		idle := commandIdleTimeout(config)
		result, err := proc.RunStreaming(argv, proc.StreamOptions{
			Options: options, OnLine: onLine, IdleTimeout: idle, Cancel: cancel})
		if err != nil {
			if isProcTimeout(err) {
				return nil, ErrRunTimeout
			}
			if errors.Is(err, proc.ErrIdle) {
				// 部分输出一起带上去（`proc` 被砍时照样返回它）—— 见 `IdleCutError` 的注释。
				partial := ""
				if result != nil {
					partial = result.Stdout
				}
				return nil, IdleCutError{Seconds: int(idle / time.Second), Output: partial}
			}
			if errors.Is(err, proc.ErrCancelled) {
				// 被停止按钮砍掉：部分输出照样带上去，并让上层能认出来是「人叫停的」。
				partial := ""
				if result != nil {
					partial = result.Stdout
				}
				return nil, CancelCutError{Output: partial}
			}
			if os.IsNotExist(err) || errors.Is(err, exec.ErrNotFound) {
				return nil, ExecutableNotFoundError{Path: firstOf(argv)}
			}
			return nil, err
		}
		// 两条流已在 OS 级合并（`stderr=STDOUT`）⇒ `Stdout` 就是合并后的全量文本、
		// `Stderr` 恒为空 —— 与参考实现那条路一致（它也是合并的；`RunText` 的"先 stdout
		// 再 stderr"才是那处有意差异，`§12.19` 登记过）。
		return &RunResult{Code: result.ReturnCode, Output: result.Stdout, Stderr: result.Stderr, DrainCut: result.DrainCut}, nil
	}
}

// defaultCommandIdleSeconds 是前台命令"连续零输出"的默认阈值（秒）：3 分钟。
//
// 定 180 不是拍脑袋：`mvn -q package` 这类安静的长活 1~2 分钟一声不吭是常态（阈给 60s 会误杀），
// 而自旋/死锁的命令一秒输出都没有 —— 3 分钟足够把两者分开，真机那次是 16 分 55 秒。
const defaultCommandIdleSeconds = 180

// commandIdleTimeout 读 `agent.command_idle_timeout_s`（秒；`0` = 关掉看门狗）。
//
// 调用时现读、不在装配期缓存：配置是**会话**的，而同一份 `Deps` 会被复用到别的会话/评测轮次，
// 缓存在装配层等于让上一个会话的配置替下一个会话做主（D58 同一口径）。
func commandIdleTimeout(config map[string]any) time.Duration {
	seconds := configInt(config, "agent", "command_idle_timeout_s", defaultCommandIdleSeconds)
	if seconds <= 0 {
		return 0
	}
	if seconds > 7200 { // 与 `command_timeout_s` 同一个上限口径
		seconds = 7200
	}
	return time.Duration(seconds) * time.Second
}

// gatedRunText 生产的一次性捕获原语（`logs_fetch` 的两条分支；**同一道子进程闸门**）。
//
// **有意差异（登记在 §12.19）**：参考实现的 `logs_fetch` 把 `stdout` 与 `stderr` **分开**
// 拿（`(proc.stdout or "") + (proc.stderr or "")`），Go 侧 `proc.RunText` 也是分开的 →
// 这一层逐字一致；而 `exec_command` 那边参考实现是 OS 级**合并**（`stderr=STDOUT`），
// Go 侧只能"先 stdout 再 stderr"（交错顺序不保证，已在 §12.19 登记）。
func gatedRunText(getenv func(string) string) RunTextFunc {
	return func(argv []string, cwd string, timeoutSeconds int) (*RunResult, error) {
		if GateClosedSubprocess(getenv) {
			return nil, ErrSubprocessGateClosed
		}
		externalCalls.Add(1)
		options := proc.Options{Dir: cwd}
		if timeoutSeconds > 0 {
			options.Timeout = time.Duration(timeoutSeconds) * time.Second
		}
		result, err := proc.RunText(argv, options)
		if err != nil {
			if isProcTimeout(err) {
				return nil, ErrRunTimeout
			}
			if os.IsNotExist(err) || errors.Is(err, exec.ErrNotFound) {
				return nil, ExecutableNotFoundError{Path: firstOf(argv)}
			}
			return nil, err
		}
		return &RunResult{Code: result.ReturnCode, Output: result.Stdout + result.Stderr,
			Stderr: result.Stderr}, nil
	}
}

// gatedLauncher 生产后台启动原语（同一道子进程闸门）。
func gatedLauncher(getenv func(string) string) BgLauncherFunc {
	return func(argv []string, cwd string, env map[string]string, logPath string) (int, error) {
		if GateClosedSubprocess(getenv) {
			return 0, ErrSubprocessGateClosed
		}
		handle, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
		if err != nil {
			return 0, err
		}
		defer func() { _ = handle.Close() }()
		externalCalls.Add(1)
		child, startErr := proc.Start(argv, proc.Options{Dir: cwd, Env: envPairs(env)}, handle)
		if startErr != nil {
			return 0, startErr
		}
		return child.PID(), nil
	}
}

// gatedHTTP 生产出网原语（**闸门挂在它身上**）。
//
// 两处照参考实现：**忽略宿主代理**（`ProxyHandler({})`）与**默认不跟随重定向**
// （`_NoRedirect`）。为什么忽略代理：探的是本机服务，「手动 curl 撞未运行的 Clash 代理」
// 是这条链上真机实测过的坑。
func gatedHTTP(getenv func(string) string) HTTPFunc {
	return func(req HTTPRequest) (*HTTPResponse, error) {
		if GateClosedNetwork(getenv) {
			return nil, ErrNetworkGateClosed
		}
		networkCalls.Add(1)
		client := &http.Client{
			Timeout:   time.Duration(req.TimeoutSeconds * float64(time.Second)),
			Transport: &http.Transport{Proxy: nil},
		}
		if !req.FollowRedirect {
			client.CheckRedirect = func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			}
		}
		// v0.56.108（P1-⑦）：方法可指定。空 Method 仍走 GET（老调用点零改动）；
		// GET/HEAD **不带 body**（net/http 会自作主张，也没必要）。
		method := req.Method
		if method == "" {
			method = http.MethodGet
		}
		method = strings.ToUpper(method)
		var requestBody io.Reader
		if method != http.MethodGet && method != http.MethodHead && len(req.Body) > 0 {
			requestBody = bytes.NewReader(req.Body)
		}
		request, err := http.NewRequest(method, req.URL, requestBody)
		if err != nil {
			return nil, err
		}
		for _, header := range req.Headers {
			request.Header.Set(header[0], header[1])
		}
		response, err := client.Do(request)
		if err != nil {
			return nil, err
		}
		defer func() { _ = response.Body.Close() }()
		headers := [][2]string{}
		for key, values := range response.Header {
			for _, value := range values {
				headers = append(headers, [2]string{key, value})
			}
		}
		body := []byte{}
		if req.ReadLimit > 0 {
			body, err = io.ReadAll(io.LimitReader(response.Body, int64(req.ReadLimit)+1))
			if err != nil {
				return nil, err
			}
		}
		return &HTTPResponse{Status: response.StatusCode, Headers: headers, Body: body}, nil
	}
}

// systemFS 是"读写这台机器"的真实现。
type systemFS struct{}

func (systemFS) Exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func (systemFS) IsFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

func (systemFS) IsDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

// ReadBytes 对应 `Path(p).read_bytes()`（读不到就是 error）。
func (systemFS) ReadBytes(path string) ([]byte, error) { return os.ReadFile(path) }

// ReadText 对应 `Path(p).read_text(encoding="utf-8", errors="ignore")` 的读面：
// 非法字节**整段丢掉**（与 `intake` 那层的登记同口径）。
func (systemFS) ReadText(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return strings.ToValidUTF8(string(data), ""), nil
}

// WriteText 对应 `Path(p).write_text(text, encoding="utf-8")`。
func (systemFS) WriteText(path string, text string) error {
	return os.WriteFile(path, []byte(text), 0o644)
}

// MkdirAll 对应 `Path(p).mkdir(parents=True, exist_ok=True)`。
func (systemFS) MkdirAll(path string) error { return os.MkdirAll(path, 0o777) }

// Unlink 对应 `Path(p).unlink()`。
func (systemFS) Unlink(path string) error { return os.Remove(path) }

// Rename 对应 `Path(a).rename(b)`。
func (systemFS) Rename(oldPath string, newPath string) error { return os.Rename(oldPath, newPath) }

// AllFiles 对应 `Path(root).rglob(pattern)`（`filepath.WalkDir` 的遍历序；
// **枚举顺序不是契约** —— 参考实现也没排序）。
func (systemFS) AllFiles(root string, pattern string) []string {
	out := []string{}
	_ = filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if entry.IsDir() {
			return nil
		}
		matched, matchErr := filepath.Match(pattern, entry.Name())
		if matchErr == nil && matched {
			out = append(out, path)
		}
		return nil
	})
	return out
}

// ReadDir 对应 `Path(p).iterdir()`：只列**一层**直接子项（`os.ReadDir` 已排好序，
// 但**顺序不是契约** —— 需要可复现输出的工具自己排）。
func (systemFS) ReadDir(path string) ([]DirEntry, error) {
	entries, err := os.ReadDir(path)
	if err != nil {
		return nil, err
	}
	out := make([]DirEntry, 0, len(entries))
	for _, entry := range entries {
		out = append(out, DirEntry{Name: entry.Name(), IsDir: entry.IsDir()})
	}
	return out, nil
}

// systemEnv 是 `os.environ`（拷成 map —— 调用方会往里加键）。
func systemEnv() map[string]string {
	out := map[string]string{}
	for _, item := range os.Environ() {
		if index := strings.Index(item, "="); index > 0 {
			out[item[:index]] = item[index+1:]
		}
	}
	return out
}

// expandUser 对应 `Path(p).expanduser()`（拿不到 home 就让 `~` 原样留着，与 Python 同）。
func expandUser(path string) string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return hostpath.Str(path)
	}
	return hostpath.ExpandUser(path, home)
}

// envPairs 把有序环境折成 `KEY=VALUE`（`proc.Options.Env` 的形状）。
func envPairs(env map[string]string) []string {
	out := make([]string, 0, len(env))
	for key, value := range env {
		out = append(out, key+"="+value)
	}
	return out
}

// randomHex 给后台日志的临时名（对应 `uuid4().hex[:6]`）。
func randomHex() string {
	const alphabet = "0123456789abcdef"
	builder := strings.Builder{}
	for index := 0; index < 6; index++ {
		builder.WriteByte(alphabet[rand.Intn(len(alphabet))])
	}
	return builder.String()
}

// isProcTimeout 认出 `internal/proc` 的超时错误。
//
// 判据必须是哨兵（`errors.Is`），不是字面量：`proc` 的超时错误是
// `fmt.Errorf("%w（%s）", ErrTimeout, timeout)` ⇒ 消息是「子进程超时（10m0s）」，
// 既没有 "deadline exceeded" 也没有 "timed out"。2026-10-24 六仓库实测里 `docker compose build`
// 超时后被这条判据漏掉，落到 exec_command 的通用分支，对用户说成「命令无法启动」——
// 而它明明跑了十分钟（`go-lessons` #319）。字符串匹配只留作极老版本的兜底。
func isProcTimeout(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, proc.ErrTimeout) {
		return true
	}
	text := err.Error()
	return strings.Contains(text, "deadline exceeded") || strings.Contains(text, "timed out")
}
