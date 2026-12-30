package engine

import (
	"fmt"
	"strconv"
	"strings"
)

// ── 子进程 ──────────────────────────────────────────────────────────────────

// selfCommand 如何"再用自己"起一个引擎前台进程。
//
// **开发态**：`[python, -c, "…serve(...)"]`。
// **冻结态（PyInstaller）**：`sys.executable` 是产物自己（不是 Python），直接执行会命中
// `__main__` 的"无参数=起客户端壳"分支 → 又开一个壳、又抢端口。所以冻结态改用**子命令**：
// `[<产物>, engine, serve, host, port]`。
func (d Deps) selfCommand(host string, port int) []string {
	if d.Frozen() {
		return []string{d.Executable(), "engine", "serve", host, strconv.Itoa(port)}
	}
	return []string{d.Executable(), "-c",
		"import sys; from deployfix.engine import serve; serve(sys.argv[1], int(sys.argv[2]))",
		host, strconv.Itoa(port)}
}

// SelfCommand 导出（单测 / 验收要断言 argv 形状）。
func (d Deps) SelfCommand(host string, port int) []string { return d.selfCommand(host, port) }

// spawnServer 拉起引擎子进程（detach + 日志追加 + **立刻关闭父进程的日志句柄**）。
func (d Deps) spawnServer(config map[string]any, host string, port int, log bool) (Process, error) {
	return d.spawnServerWithEnv(config, host, port, log, nil)
}

func (d Deps) spawnServerWithEnv(config map[string]any, host string, port int, log bool,
	overrides map[string]string) (Process, error) {
	cmd := d.selfCommand(host, port)
	env := d.Environ()
	if env == nil {
		env = map[string]string{}
	}
	env["DEPLOYFIX_HOME"] = d.appDir(config) // 子进程必须与父进程同一数据目录（token/info 同源）
	for key, value := range overrides {
		env[key] = value
	}
	var handle File
	var err error
	if log {
		handle, err = d.FS.OpenAppend(d.LogPath(config), 0o644)
	} else {
		handle, err = d.FS.OpenDevNull()
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = handle.Close() }() // Popen 已把 fd 复制给子进程 → 父进程立即关闭
	return d.Spawn(cmd, env, handle, handle, SpawnOptions{StartNewSession: true, CloseFDs: true})
}

// waitReady 轮询就绪（health 200 **且** token 被接受）；`""` = 就绪，否则返回未就绪原因。
//
// 子进程中途退出（例如端口被抢、导入失败）→ 立即返回，**不等满 wait_s**。
//
// **§10.4 第 154 条同族**：截止比较写的是 `monotonic() >= deadline`（不是 `>`），
// 且 `deadline` 只算一次 —— 改一个字符，"等待窗口的轮询次数"就变了（金标逐次冻住）。
func (d Deps) waitReady(info *Info, proc Process, waitS float64) string {
	if waitS < 0 {
		waitS = 0
	}
	deadline := d.Clock.Monotonic() + waitS
	reason := "尚未探测"
	for {
		if proc != nil {
			if _, exited := proc.Poll(); exited {
				return ProcessExitedEarly
			}
		}
		reason = d.readyReason(info, ReadyTimeoutS)
		if reason == "" {
			return ""
		}
		if d.Clock.Monotonic() >= deadline {
			return reason
		}
		d.Clock.Sleep(ReadyIntervalS)
	}
}

// terminate SIGTERM → 等待 → SIGKILL（并回收，避免僵尸）。
//
// **登记在案（有意差异）**：参考实现走 `Popen.terminate()` / `Popen.kill()`（POSIX 上就是
// SIGTERM / SIGKILL 两个信号，Windows 上是 `TerminateProcess`）；Go 侧这两个动作由
// `Process` 的生产实现落到**同一个**平台信号实现上（Windows → `winhost.kill_pid` 的
// `taskkill`）。POSIX 上两者逐字节等价；Windows 上参考实现自己也承认"无法区分优雅/强制"
// （`engine.py::_signal_pid` 的注释原话），见 `docs_section.md` 的"有意差异"。
func (d Deps) terminate(proc Process, timeout float64) {
	if proc == nil {
		return
	}
	if _, exited := proc.Poll(); exited {
		return
	}
	_ = proc.Terminate()
	if err := proc.Wait(timeout); err == nil {
		return
	}
	_ = proc.Kill()
	_ = proc.Wait(timeout)
}

// waitPidGone 等 pid 消失（`_wait_pid_gone`）。
func (d Deps) waitPidGone(pid int, timeout float64) bool {
	if timeout < 0 {
		timeout = 0
	}
	deadline := d.Clock.Monotonic() + timeout
	for d.PidAlive(pid) {
		if d.Clock.Monotonic() >= deadline {
			return false
		}
		d.Clock.Sleep(0.1)
	}
	return true
}

// ── 生命周期 ────────────────────────────────────────────────────────────────

// StartOptions 是 `Start` 的可选参数。
//
// `WaitS` / `Log` 用**指针**：`--wait 0` 与"没给"是两件事（参考实现的默认值 30.0 / True
// 不能靠 Go 的零值表达）。
type StartOptions struct {
	// Host 绑定地址（默认 `127.0.0.1`；`config["engine"]["host"]` 会在"还是默认值"时覆盖它）。
	Host string
	// Port 端口（0 / 8988 = 自动顺延；其它 = 显式指定）。
	Port int
	// WaitS 等待就绪秒数（nil → 30.0）。
	WaitS *float64
	// Log 子进程 stdout/stderr 是否追加到 engine.log（nil → true）。
	Log *bool
}

// StopOptions 是 `Stop` 的可选参数。
type StopOptions struct {
	// Timeout 优雅等待秒数（nil → 10.0）。
	Timeout *float64
}

// engineConfigOf 复刻 `(config or {}).get("engine") or {}` + `isinstance(dict)` 兜底。
func engineConfigOf(config map[string]any) map[string]any {
	if config == nil {
		return nil
	}
	raw, present := config["engine"]
	if !present || !truthy(raw) {
		return nil
	}
	if typed, ok := raw.(map[string]any); ok {
		return typed
	}
	return nil
}

// Start 拉起引擎（幂等）并返回连接信息。
//
//   - 已有实例存活（engine.json + pid + /health 200 + token 被接受）→ 直接返回既有 `Info`；
//   - `port=0`（默认）或 8988 → 自动在 8988..8998 内选空闲端口（被占端口记 WARNING）；
//     显式端口被占用 → 报错；
//   - 每次**真正**启动都重新生成 token（旧 token 立即失效）；
//   - 就绪 = health 200 且 token 被接受；超时 → 杀掉子进程、清理 engine.json，
//     并返回带 engine.log 尾部的错误（**绝不返回"成功但请求 401"的实例**）。
func (d Deps) Start(config map[string]any, opts StartOptions) (*Info, error) {
	d.Require()
	// **进门第一步**：需要的那三道闸门（子进程 / 端口与连接 / 写盘）有一道关着就如实回
	// "这一步没做" —— 绝不落进参考实现里"端口全被占用 / 启动超时"那个形状。
	if err := d.requireGates("拉起引擎", EnvAllowSubprocess, EnvAllowNetwork,
		EnvAllowWrite); err != nil {
		return nil, err
	}
	requestedPort := opts.Port
	if requestedPort == 0 {
		if raw := strings.TrimSpace(d.Environ()["DEPLOYFIX_ENGINE_PORT"]); raw != "" {
			parsed, parseErr := strconv.Atoi(raw)
			if parseErr != nil || parsed <= 0 || parsed > 65535 {
				return nil, fmt.Errorf("DEPLOYFIX_ENGINE_PORT 不是有效端口：%q", raw)
			}
			requestedPort = parsed
		}
	}
	engineCfg := engineConfigOf(config)
	host := opts.Host
	if host == "" {
		host = "127.0.0.1"
	}
	port := requestedPort
	waitS := DefaultWaitS
	if opts.WaitS != nil {
		waitS = *opts.WaitS
	}
	log := true
	if opts.Log != nil {
		log = *opts.Log
	}

	// 数据目录可能被指针文件改过 —— 引擎（及其派生的所有路径）必须先对齐。
	d.BootstrapHome()
	if host == "127.0.0.1" && engineCfg != nil && truthy(engineCfg["host"]) {
		host = pyStr(engineCfg["host"])
	}
	if (port == 0 || port == DefaultPort) && engineCfg != nil && truthy(engineCfg["port"]) {
		parsed, ok := pyInt(engineCfg["port"])
		if !ok {
			return nil, fmt.Errorf("engine.port 不是整数：%v", engineCfg["port"])
		}
		port = parsed
	}

	existing := d.ReadInfo(config)
	if existing != nil {
		if d.IsAlive(existing, ReadyTimeoutS) {
			return existing, nil // 幂等：复用既有实例（不换 token、不重启）
		}
		// 陈旧/不可用实例（health 不通，或 health 通但 token 不被接受）尽力收掉；
		// 收不掉（pid 复用/不可中断）也不阻断启动：后续端口选择会自然绕开仍被占用的端口。
		_, _ = d.Stop(config, StopOptions{Timeout: floatPtr(5.0)})
	}

	d.cleanupFiles(config)
	chosen := 0
	var err error
	usingOverride := false
	if opts.Port == 0 && requestedPort != 0 {
		chosen = chooseStartPort(d.PortFree, host, opts.Port, requestedPort)
		usingOverride = chosen != 0
	}
	if chosen == 0 {
		chosen, err = d.PickPort(host, port, config)
	}
	if err != nil { // 先定端口：端口不满足就报错退出，不留副作用
		return nil, err
	}
	childEnv := map[string]string(nil)
	if usingOverride {
		childEnv = map[string]string{"DEPLOYFIX_ENGINE_PORT": strconv.Itoa(chosen)}
	} else if requestedPort >= DefaultPort && requestedPort <= PortScanLast &&
		chosen != requestedPort {
		// The child inherits this value. Keep it aligned with the port actually
		// selected after the normal 8988..8998 scan.
		childEnv = map[string]string{"DEPLOYFIX_ENGINE_PORT": strconv.Itoa(chosen)}
	}
	token, err := d.WriteToken(config) // 真启动才轮换 token
	if err != nil {
		return nil, err
	}

	// 引擎子进程也要继承一个**隐藏**控制台（它自己也会跑 tasklist/netstat 探测）：
	// 不给的话，窗口版产物拉起的引擎每探测一次就弹一个终端窗口（v0.39.0 用户报的"一直闪"）。
	d.EnsureHiddenConsole()
	proc, err := d.spawnServerWithEnv(config, host, chosen, log, childEnv)
	if err != nil {
		d.cleanupFiles(config)
		return nil, fmt.Errorf(SpawnFailedTemplate, d.Executable(), err)
	}

	startedAt := d.Clock.NowISO()
	info := &Info{Host: host, Port: chosen, Pid: proc.PID(), Token: token,
		StartedAt: startedAt, Version: d.Version, Home: d.appDir(config)}
	if err := d.writeInfo(config, info); err != nil {
		return nil, err
	}
	if reason := d.waitReady(info, proc, waitS); reason != "" {
		tail := d.logTail(config, LogTailLimit)
		d.terminate(proc, 5.0)
		d.cleanupFiles(config)
		if tail == "" {
			tail = LogEmpty
		}
		return nil, fmt.Errorf(StartTimeoutTemplate, waitS, reason,
			info.BaseURL(), HealthPath, info.BaseURL(), ProtocolPath, TokenHeader,
			proc.PID(), info.Port, d.LogPath(config), tail)
	}
	d.Children.Put(proc.PID(), proc)
	return info, nil
}

// chooseStartPort applies DEPLOYFIX_ENGINE_PORT only to a client-style
// automatic start. Explicit CLI ports keep their normal validation.
func chooseStartPort(portFree func(string, int) bool, host string, explicit, override int) int {
	if explicit != 0 || override == 0 || !portFree(host, override) {
		return 0
	}
	return override
}

// Stop 停止引擎：SIGTERM → 等待 → SIGKILL，清 `engine.json` / `engine.pid`
// （**保留** token 与 log）。
//
// 返回 `true` = 确实停掉了一个实例；`false` = 本来就没有实例（幂等）。
// 极少数情况下（SIGKILL 后仍存活）返回错误并附可行动提示。
func (d Deps) Stop(config map[string]any, opts StopOptions) (bool, error) {
	d.Require()
	// 进门第一步：停引擎要**给进程发信号**（子进程原语）并**清 engine.json/pid**（写盘）。
	if err := d.requireGates("停止引擎", EnvAllowSubprocess, EnvAllowWrite); err != nil {
		return false, err
	}
	timeout := DefaultStopTimeoutS
	if opts.Timeout != nil {
		timeout = *opts.Timeout
	}
	info := d.ReadInfo(config)
	if info == nil {
		d.cleanupFiles(config) // 只残留 engine.pid 的半状态
		return false, nil
	}

	if proc := d.Children.Pop(info.Pid); proc != nil {
		// 本进程亲手拉起：只有它能正确回收僵尸。
		_, exited := proc.Poll()
		d.terminate(proc, timeout)
		d.cleanupFiles(config)
		return !exited, nil
	}

	if !d.PidAlive(info.Pid) {
		d.cleanupFiles(config)
		return false, nil
	}

	// 防 pid 复用误杀：cmdline 可读却与部署引擎无关 → 不动它，只报错（**不**清陈旧文件：
	// 清掉会让"那个 pid 到底是什么"这件事无法复查）。
	if cmdline := d.Cmdline(info.Pid); cmdline != "" &&
		!strings.Contains(strings.ToLower(cmdline), "deployfix") {
		return false, fmt.Errorf(PidReuseTemplate, info.Pid, cmdline, info.BaseURL(), info.Pid)
	}

	// **Windows 上没有 `signal.SIGKILL`**（v0.31.0 真机实测：`DeployFix.exe engine stop`
	// 直接崩在 `AttributeError`，然后残留 engine.json 让后续 `start` 以为引擎还在）。
	// 所以一律经 `Signals` 两个包装，由 `Send` 在 Windows 上转成 taskkill。
	d.Signals.Send(info.Pid, d.Signals.Graceful())
	if d.waitPidGone(info.Pid, timeout) {
		d.cleanupFiles(config)
		return true, nil
	}
	d.Signals.Send(info.Pid, d.Signals.Force()) // 优雅失败 → 强制
	if d.waitPidGone(info.Pid, min(timeout, 5.0)) {
		d.cleanupFiles(config)
		return true, nil
	}
	return false, fmt.Errorf(KillFailedTemplate, info.Pid, info.Pid)
}

// Serve 前台运行引擎 —— 被 `Start` 以子进程方式拉起，也可手动跑（调试用）。
//
// token 幂等：不存在才生成（重复 `Start` 的 token 轮换由 `Start` 负责，不在这里做）。
//
// **自己也装一个隐藏控制台**（v0.39.0）：引擎跑的探测（`tasklist`/`netstat`/`sc`/
// `powershell`）在窗口版产物下会各自弹一个终端窗口。父进程通常会把它继承下来，但
// **不能指望**：引擎可能被旧版客户端拉起、被手工启动、或被 `start_new_session` 之类的
// 差异打断继承。这一步是幂等的：已经有控制台就什么都不做。
func (d Deps) Serve(host string, port int) error {
	d.Require()
	// 进门第一步：`serve` 要**占一个端口**（网络原语）并**保证 token 落盘**（写盘）。
	if err := d.requireGates("前台运行引擎", EnvAllowNetwork, EnvAllowWrite); err != nil {
		return err
	}
	d.EnsureHiddenConsole()
	// 引擎子进程可能由**旧版客户端**拉起（那时还没有 bootstrap）——自己再对齐一次数据目录，
	// 保证 token/info/sessions 与父进程同一个家。
	d.BootstrapHome()
	if _, present := d.ReadToken(nil); !present {
		if _, err := d.WriteToken(nil); err != nil {
			return err
		}
	}
	app, err := d.CreateApp()
	if err != nil {
		return err
	}
	return d.RunApp(app, host, port)
}

// ── 小工具 ──────────────────────────────────────────────────────────────────

func floatPtr(value float64) *float64 { return &value }
