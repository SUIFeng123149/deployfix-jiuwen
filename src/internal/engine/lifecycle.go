package engine

import (
	"fmt"
	"strconv"
	"strings"
)

func (d Deps) selfCommand(host string, port int) []string {
	if d.Frozen() {
		return []string{d.Executable(), "engine", "serve", host, strconv.Itoa(port)}
	}
	return []string{d.Executable(), "-c",
		"import sys; from deployfix.engine import serve; serve(sys.argv[1], int(sys.argv[2]))",
		host, strconv.Itoa(port)}
}

func (d Deps) SelfCommand(host string, port int) []string { return d.selfCommand(host, port) }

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
	defer func() { _ = handle.Close() }()
	return d.Spawn(cmd, env, handle, handle, SpawnOptions{StartNewSession: true, CloseFDs: true})
}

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

type StartOptions struct {
	// Host 绑定地址（默认 `127.0.0.1`；`config["engine"]["host"]` 会在"还是默认值"时覆盖它）。
	Host string
	// Port 端口（0 / 8988 = 自动顺延；其它 = 显式指定）。
	Port  int
	WaitS *float64
	Log   *bool
}

// StopOptions 是 `Stop` 的可选参数。
type StopOptions struct {
	Timeout *float64
}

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

func (d Deps) Start(config map[string]any, opts StartOptions) (*Info, error) {
	d.Require()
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

func (d Deps) Stop(config map[string]any, opts StopOptions) (bool, error) {
	d.Require()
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

	if cmdline := d.Cmdline(info.Pid); cmdline != "" &&
		!strings.Contains(strings.ToLower(cmdline), "deployfix") {
		return false, fmt.Errorf(PidReuseTemplate, info.Pid, cmdline, info.BaseURL(), info.Pid)
	}

	d.Signals.Send(info.Pid, d.Signals.Graceful())
	if d.waitPidGone(info.Pid, timeout) {
		d.cleanupFiles(config)
		return true, nil
	}
	d.Signals.Send(info.Pid, d.Signals.Force())
	if d.waitPidGone(info.Pid, min(timeout, 5.0)) {
		d.cleanupFiles(config)
		return true, nil
	}
	return false, fmt.Errorf(KillFailedTemplate, info.Pid, info.Pid)
}

func (d Deps) Serve(host string, port int) error {
	d.Require()
	if err := d.requireGates("前台运行引擎", EnvAllowNetwork, EnvAllowWrite); err != nil {
		return err
	}
	d.EnsureHiddenConsole()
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
