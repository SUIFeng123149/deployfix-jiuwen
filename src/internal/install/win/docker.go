package win

import (
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"time"

	"deployfix/src/internal/proc"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/pytext"
)

const (
	DockerDesktopExe = `C:\Program Files\Docker\Docker\Docker Desktop.exe`
	DockerDesktopURL = "https://desktop.docker.com/win/main/amd64/Docker%20Desktop%20Installer.exe"
	DockerService    = "com.docker.service"
	WingetID         = "Docker.DockerDesktop"
)

const dockerWaitDefault = 240

const dockerPollSeconds = 5

func DockerConstantsKeys() []string {
	return []string{"DOCKER_DESKTOP_EXE", "DOCKER_DESKTOP_URL", "DOCKER_SERVICE", "WINGET_ID"}
}

func DockerConstants() *pyjson.Object {
	return pyjson.NewObjectFrom(
		pyjson.F("DOCKER_DESKTOP_EXE", DockerDesktopExe),
		pyjson.F("DOCKER_DESKTOP_URL", DockerDesktopURL),
		pyjson.F("DOCKER_SERVICE", DockerService),
		pyjson.F("WINGET_ID", WingetID))
}

type DockerOptions struct {
	Runner            RunFunc
	Downloader        func(url string, target string) error
	Launcher          func(exe string) error
	Which             func(name string) string
	Environ           func(name string) string
	OSName            func() string
	Exists            func(path string) bool
	DesktopExe        string
	DesktopCandidates []string
	Now               func() time.Time
	Sleep             func(time.Duration)
	Say               func(string)
	WaitS             *int
}

func dockerWait(opts DockerOptions) int {
	if opts.WaitS == nil {
		return dockerWaitDefault
	}
	return *opts.WaitS
}

func dockerRunnerOf(deps Deps, opts DockerOptions) func(argv []string, timeoutSeconds int) (int, string, error) {
	run := opts.Runner
	if run == nil {
		run = deps.Run
	}
	return func(argv []string, timeoutSeconds int) (int, string, error) {
		if run == nil {
			return 0, "", ErrSubprocessGateClosed
		}
		result, err := run(argv, RunOptions{TimeoutSeconds: timeoutSeconds, HiddenConsole: true})
		if err != nil {
			if IsGateClosed(err) {
				return 0, "", err
			}
			return dockerRunFailure(argv, timeoutSeconds, err)
		}
		if result == nil {
			return 0, "", nil
		}
		return result.Code, strings.TrimSpace(result.Stdout + result.Stderr), nil
	}
}

func dockerRunFailure(argv []string, timeoutSeconds int, err error) (int, string, error) {
	if errors.Is(err, proc.ErrTimeout) {
		return -2, fmt.Sprintf("命令超时（%ds）：%s", timeoutSeconds, strings.Join(argv, " ")), nil
	}
	if dockerExecMissing(err) {
		name := ""
		if len(argv) > 0 {
			name = argv[0]
		}
		return -1, "找不到命令：" + name, nil
	}
	return -3, "命令执行失败：" + err.Error(), nil
}

func dockerExecMissing(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, fs.ErrNotExist) {
		return true
	}
	return strings.Contains(err.Error(), "executable file not found")
}

func pyRunes(text string) []rune { return []rune(text) }

func pyTail(text string, limit int) string {
	runes := pyRunes(text)
	if limit <= 0 {
		return ""
	}
	if len(runes) <= limit {
		return text
	}
	return string(runes[len(runes)-limit:])
}

func pyHead(text string, limit int) string {
	if limit <= 0 {
		return ""
	}
	runes := pyRunes(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit])
}

func dockerUnknown(value string, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}

func dockerSet(object *pyjson.Object, fields ...pyjson.Field) {
	for _, field := range fields {
		object.Set(field.Key, field.Value)
	}
}

func dockerSlice(text string) []string { return pytext.SplitLines(text) }

func dockerWhich(deps Deps, opts DockerOptions) func(string) string {
	if opts.Which != nil {
		return opts.Which
	}
	if deps.Which != nil {
		return deps.Which
	}
	return func(string) string { return "" }
}

func dockerEnviron(deps Deps, opts DockerOptions) func(string) string {
	if opts.Environ != nil {
		return opts.Environ
	}
	if deps.Environ != nil {
		return deps.Environ
	}
	return func(string) string { return "" }
}

func dockerOSName(deps Deps, opts DockerOptions) func() string {
	if opts.OSName != nil {
		return opts.OSName
	}
	if deps.OSName != nil {
		return deps.OSName
	}
	return func() string { return "" }
}

func dockerExists(deps Deps, opts DockerOptions) func(string) bool {
	if opts.Exists != nil {
		return opts.Exists
	}
	if deps.FS != nil {
		return deps.FS.Exists
	}
	return func(string) bool { return false }
}

func dockerDesktopExe(opts DockerOptions, exists func(string) bool) string {
	if opts.DesktopExe != "" {
		return opts.DesktopExe
	}
	for _, candidate := range opts.DesktopCandidates {
		if candidate != "" && exists(candidate) {
			return candidate
		}
	}
	return DockerDesktopExe
}

func dockerSay(opts DockerOptions) func(string) {
	if opts.Say != nil {
		return opts.Say
	}
	return func(string) {}
}

func dockerNow(opts DockerOptions) func() time.Time {
	if opts.Now != nil {
		return opts.Now
	}
	return time.Now
}

func dockerSleep(opts DockerOptions) func(time.Duration) {
	if opts.Sleep != nil {
		return opts.Sleep
	}
	return time.Sleep
}

func dockerFaceOnly(opts DockerOptions) DockerOptions {
	return DockerOptions{
		Runner:            opts.Runner,
		Which:             opts.Which,
		Environ:           opts.Environ,
		OSName:            opts.OSName,
		Exists:            opts.Exists,
		DesktopExe:        opts.DesktopExe,
		DesktopCandidates: opts.DesktopCandidates,
	}
}

// ── detect_docker ───────────────────────────────────────────────────────────

func DetectDocker(deps Deps, opts DockerOptions) (*pyjson.Object, error) {
	run := dockerRunnerOf(deps, opts)
	env := dockerEnviron(deps, opts)
	which := dockerWhich(deps, opts)
	exists := dockerExists(deps, opts)
	desktop := dockerDesktopExe(opts, exists)

	exe := which("docker")
	compose := which("docker-compose")

	engineOK, engineVersion, engineNote := false, "", ""
	if exe != "" {
		code, out, err := run([]string{exe, "version", "--format", "{{.Server.Version}}"}, 30)
		if err != nil {
			return nil, err
		}
		trimmed := strings.TrimSpace(out)
		if code == 0 && trimmed != "" {
			engineOK = true
			engineVersion = dockerSlice(trimmed)[0]
		} else {
			engineNote = pyHead(trimmed, 200)
			if engineNote == "" {
				engineNote = fmt.Sprintf("docker version 退出码 %d", code)
			}
		}
		// compose v2 插件形态。
		code2, out2, err2 := run([]string{exe, "compose", "version"}, 30)
		if err2 != nil {
			return nil, err2
		}
		if code2 == 0 && strings.TrimSpace(out2) != "" {
			if compose == "" {
				compose = "docker compose"
			}
		}
	}

	serviceState := ""
	code, out, err := run([]string{"sc", "query", DockerService}, 30)
	if err != nil {
		return nil, err
	}
	if code == 0 {
		for _, line := range dockerSlice(out) {
			if strings.Contains(strings.ToUpper(line), "STATE") {
				parts := strings.SplitN(line, ":", 2)
				serviceState = strings.TrimSpace(parts[len(parts)-1])
				break
			}
		}
		if serviceState == "" {
			serviceState = "已注册"
		}
	}

	return pyjson.NewObjectFrom(
		pyjson.F("docker", exe),
		pyjson.F("compose", compose),
		pyjson.F("desktop", exists(desktop)),
		pyjson.F("service", serviceState),
		pyjson.F("engine_ok", engineOK),
		pyjson.F("engine_version", engineVersion),
		pyjson.F("engine_note", engineNote),
		pyjson.F("winget", which("winget")),
		pyjson.F("localappdata", env("LOCALAPPDATA")),
		pyjson.F("installed", exe != "" || exists(desktop))), nil
}

// ── is_admin ────────────────────────────────────────────────────────────────

func IsAdmin(deps Deps, opts DockerOptions) (bool, error) {
	if dockerOSName(deps, opts)() != "nt" {
		return false, nil
	}
	code, _, err := dockerRunnerOf(deps, opts)([]string{"net", "session"}, 20)
	if err != nil {
		return false, err
	}
	return code == 0, nil
}

// ── plan_docker ─────────────────────────────────────────────────────────────

func PlanDocker(deps Deps, opts DockerOptions) (*pyjson.Object, error) {
	state, err := DetectDocker(deps, opts)
	if err != nil {
		return nil, err
	}
	if pyTruthy(pyGet(state, "engine_ok")) {
		return pyjson.NewObjectFrom(
			pyjson.F("need_ask", false),
			pyjson.F("kind", "ready"),
			pyjson.F("state", state),
			pyjson.F("blocked", false),
			pyjson.F("message", "Docker 引擎已在跑（"+
				dockerUnknown(pyStr(state, "engine_version"), "版本未知")+"）")), nil
	}
	if !pyTruthy(pyGet(state, "installed")) {
		return pyjson.NewObjectFrom(
			pyjson.F("need_ask", true),
			pyjson.F("kind", "install"),
			pyjson.F("state", state),
			pyjson.F("blocked", false),
			pyjson.F("message", "本机没有 Docker：妙手的容器化部署（含全部内置模板）需要它")), nil
	}
	return pyjson.NewObjectFrom(
		pyjson.F("need_ask", true),
		pyjson.F("kind", "start"),
		pyjson.F("state", state),
		pyjson.F("blocked", false),
		pyjson.F("message", "Docker 已安装但引擎没在跑（服务："+
			dockerUnknown(pyStr(state, "service"), "未知")+"）")), nil
}

// ── install_docker ──────────────────────────────────────────────────────────

func InstallDocker(deps Deps, opts DockerOptions) (*pyjson.Object, error) {
	run := dockerRunnerOf(deps, opts)
	say := dockerSay(opts)
	exists := dockerExists(deps, opts)
	desktop := dockerDesktopExe(opts, exists)
	env := dockerEnviron(deps, opts)

	state, err := DetectDocker(deps, dockerFaceOnly(opts))
	if err != nil {
		return nil, err
	}
	steps := []any{}
	result := pyjson.NewObjectFrom(
		pyjson.F("action", "install"),
		pyjson.F("before", state),
		pyjson.F("ok", false),
		pyjson.F("steps", steps))

	if pyTruthy(pyGet(state, "engine_ok")) {
		version := dockerUnknown(pyStr(state, "engine_version"), "版本未知")
		dockerSet(result,
			pyjson.F("ok", true),
			pyjson.F("action", "reuse"),
			pyjson.F("reason", "引擎已在跑（"+version+"）"))
		say("✓ Docker 引擎已在跑：" + version)
		return result, nil
	}

	admin, err := IsAdmin(deps, dockerFaceOnly(opts))
	if err != nil {
		return nil, err
	}
	if !admin && !pyTruthy(pyGet(state, "installed")) {
		dockerSet(result,
			pyjson.F("ok", false),
			pyjson.F("action", "blocked"),
			pyjson.F("needs_admin", true),
			pyjson.F("reason", "安装 Docker Desktop 需要管理员权限：请以管理员身份重跑安装器，"+
				"或在安装向导里选择「先不装」稍后手动装"))
		say("✗ 需要管理员权限才能装 Docker Desktop")
		return result, nil
	}

	switch {
	case pyTruthy(pyGet(state, "installed")):
		say("· 已安装 Docker Desktop，直接启动并等就绪")
	case pyStr(state, "winget") != "":
		winget := pyStr(state, "winget")
		say("· 用 winget 安装 Docker Desktop（会弹 UAC）…")
		code, out, runErr := run([]string{winget, "install", "--id", WingetID, "-e", "--silent",
			"--accept-package-agreements", "--accept-source-agreements"}, 3600)
		if runErr != nil {
			return nil, runErr
		}
		steps = append(steps, pyjson.NewObjectFrom(
			pyjson.F("step", "winget"), pyjson.F("code", int64(code)),
			pyjson.F("out", pyTail(out, 600))))
		result.Set("steps", steps)
		if code != 0 {
			trimmed := strings.TrimSpace(out)
			dockerSet(result,
				pyjson.F("ok", false),
				pyjson.F("action", "failed"),
				pyjson.F("reason", fmt.Sprintf("winget 安装失败（退出码 %d）：%s", code, pyHead(trimmed, 300))))
			say("✗ winget 安装失败：" + pyHead(trimmed, 200))
			return result, nil
		}
	default:
		base := pyStr(state, "localappdata")
		if base == "" {
			base = env("TEMP")
			if base == "" {
				base = "."
			}
		}
		tmp := joinPath(base, "DeployFix")
		installer := joinPath(tmp, "DockerDesktopInstaller.exe")
		say("· 下载 Docker Desktop 安装器（约 500MB）→ " + installer)
		if err := dockerDownloader(deps, opts)(DockerDesktopURL, installer); err != nil {
			if IsGateClosed(err) {
				return nil, err
			}
			dockerSet(result,
				pyjson.F("ok", false),
				pyjson.F("action", "failed"),
				pyjson.F("reason", "下载安装器失败："+dockerErrorType(deps, err)+": "+err.Error()))
			say("✗ 下载失败：" + err.Error())
			return result, nil
		}
		steps = append(steps, pyjson.NewObjectFrom(
			pyjson.F("step", "download"), pyjson.F("path", installer)))
		result.Set("steps", steps)
		say("· 静默安装（会弹 UAC；可能需要几分钟）…")
		code, out, runErr := run([]string{installer, "install", "--quiet", "--accept-license"}, 3600)
		if runErr != nil {
			return nil, runErr
		}
		steps = append(steps, pyjson.NewObjectFrom(
			pyjson.F("step", "install"), pyjson.F("code", int64(code)),
			pyjson.F("out", pyTail(out, 600))))
		result.Set("steps", steps)
		if code != 0 && code != 3010 { // 3010 = 装好但需重启
			trimmed := strings.TrimSpace(out)
			dockerSet(result,
				pyjson.F("ok", false),
				pyjson.F("action", "failed"),
				pyjson.F("reason", fmt.Sprintf("安装器退出码 %d：%s", code, pyHead(trimmed, 300))))
			say(fmt.Sprintf("✗ 安装失败（退出码 %d）：%s", code, pyHead(trimmed, 200)))
			return result, nil
		}
		if code == 3010 {
			result.Set("reboot_required", true)
		}
	}

	// 启动（GUI 进程；首次可能要用户接受协议）。
	if exists(desktop) {
		say("· 启动 Docker Desktop…")
		if err := dockerLauncher(deps, opts)(desktop); err != nil {
			if IsGateClosed(err) {
				return nil, err
			}
			result.Set("start_error", err.Error())
			say("· 启动失败（稍后可手动点开 Docker Desktop）：" + err.Error())
		}
	} else {
		say("· 没找到 Docker Desktop.exe（可能装到了别处或需要重启）")
	}

	waitS := dockerWait(opts)
	say(fmt.Sprintf("· 等引擎就绪（最多 %ds）…", waitS))
	now := dockerNow(opts)
	sleep := dockerSleep(opts)
	wait := waitS
	if wait < 0 {
		wait = 0
	}
	deadline := now().Add(time.Duration(wait) * time.Second)
	for now().Before(deadline) {
		state2, err := DetectDocker(deps, dockerFaceOnly(opts))
		if err != nil {
			return nil, err
		}
		if pyTruthy(pyGet(state2, "engine_ok")) {
			version := pyStr(state2, "engine_version")
			dockerSet(result,
				pyjson.F("ok", true),
				pyjson.F("action", "installed"),
				pyjson.F("after", state2),
				pyjson.F("reason", "Docker 已就绪（"+version+"）"))
			say("✓ Docker 已就绪：" + version)
			return result, nil
		}
		sleep(time.Duration(dockerPollSeconds) * time.Second)
	}

	after, err := DetectDocker(deps, dockerFaceOnly(opts))
	if err != nil {
		return nil, err
	}
	dockerSet(result,
		pyjson.F("after", after),
		pyjson.F("reason", "Docker 已安装但引擎还没就绪：首次启动可能要接受协议/重启，"+
			"装完可以先继续用妙手（非容器形态），或手动打开 Docker Desktop 等它就绪"))
	result.Set("ok", pyTruthy(pyGet(after, "engine_ok")))
	say("⚠ Docker 已安装但还没就绪（首次启动常需要手动点一下/重启）")
	return result, nil
}

func dockerErrorType(deps Deps, err error) string {
	if deps.ErrorType != nil {
		return deps.ErrorType(err)
	}
	return "Exception"
}

// ── relaunch_as_admin ───────────────────────────────────────────────────────

func RelaunchAsAdmin(deps Deps, opts DockerOptions, argv []string) (bool, error) {
	if dockerOSName(deps, opts)() != "nt" {
		return false, nil
	}
	return false, NotMigratedFor("docker_setup.relaunch_as_admin")
}
