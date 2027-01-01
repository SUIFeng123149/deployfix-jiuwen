package containerenv

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"deployfix/src/internal/proc"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/pytext"
)

// 状态取值（顺序即"从好到坏"的常见排查顺序）。
const (
	Ready             = "ready"              // 能跑 Linux 容器
	DaemonDown        = "daemon_down"        // 有 CLI，守护进程没起（可自动拉起）
	WindowsContainers = "windows_containers" // Docker 处于 Windows 容器模式
	CLIMissing        = "cli_missing"        // Docker Desktop 装了但 docker 命令不在 PATH
	DesktopMissing    = "desktop_missing"    // 没装 Docker Desktop（WSL 可用）
	WSLMissing        = "wsl_missing"
	Unknown           = "unknown" // 探不到（权限/异常）
)

// StateHeadline 每个状态的一句话（`/api/meta` 直接显示）。
var StateHeadline = map[string]string{
	Ready:             "容器环境就绪：本机 Docker 跑的是 Linux 容器",
	DaemonDown:        "Docker 已安装但守护进程没在跑",
	WindowsContainers: "Docker 处于 Windows 容器模式：跑不了 Linux 镜像",
	CLIMissing:        "装了 Docker Desktop，但 docker 命令不在 PATH 里",
	DesktopMissing:    "本机没有 Docker Desktop（docker 命令也不存在）",
	WSLMissing:        "本机既没有 Docker Desktop，也没有可用的 WSL",
	Unknown:           "容器环境未探明（探测过程出错，详见 detail）",
}

const CacheTTLS = 30.0

// registryRoot 卸载注册表项下的子键（两个根都看）。
const registrySubkey = `SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall`

// Env 一次探测的完整结果（可 JSON 化，直接给前端/能力表用）。
type Env struct {
	Platform         string
	InWSL            bool
	State            string
	Headline         string
	Detail           string
	Steps            []string
	Actions          []string
	DockerCLI        bool
	DockerPath       string
	DaemonOK         bool
	OSType           string
	ServerVersion    string
	DesktopInstalled bool
	DesktopPath      string
	WSLAvailable     bool
	WSLDetail        string
}

// Ready 能不能跑 Linux 容器。
func (e *Env) Ready() bool { return e != nil && e.State == Ready }

func (e *Env) ToDict() *pyjson.Object {
	if e == nil {
		return pyjson.NewObject()
	}
	return pyjson.NewObjectFrom(
		pyjson.F("platform", e.Platform),
		pyjson.F("in_wsl", e.InWSL),
		pyjson.F("state", e.State),
		pyjson.F("headline", e.Headline),
		pyjson.F("detail", e.Detail),
		pyjson.F("steps", pyjson.AsList(e.Steps)),
		pyjson.F("actions", pyjson.AsList(e.Actions)),
		pyjson.F("docker_cli", e.DockerCLI),
		pyjson.F("docker_path", e.DockerPath),
		pyjson.F("daemon_ok", e.DaemonOK),
		pyjson.F("ostype", e.OSType),
		pyjson.F("server_version", e.ServerVersion),
		pyjson.F("desktop_installed", e.DesktopInstalled),
		pyjson.F("desktop_path", e.DesktopPath),
		pyjson.F("wsl_available", e.WSLAvailable),
		pyjson.F("wsl_detail", e.WSLDetail),
		pyjson.F("ready", e.Ready()),
	)
}

// RunFunc 执行器：`(rc, 首行)`（与自检同一个约定；异常转非零码，绝不冒泡）。
type RunFunc func(argv []string, timeoutSeconds int) (int, string)

// Deps 这一层"读这台机器 / 起子进程"的注入点（生产用 `System()`）。
type Deps struct {
	// Environ 当前环境（`os.environ`）。
	Environ func() map[string]string
	// Platform `sys.platform`（`"linux"` / `"win32"` / `"darwin"`）。
	Platform func() string
	OSName   func() string
	// PlatformRelease `platform.release()`（WSL 判定要看里面有没有 `microsoft`）。
	PlatformRelease func() string
	// Which 找可执行文件（`shutil.which`；找不到返回 ""）。
	Which func(name string) string
	// IsFile 文件是否存在（`Path.is_file()`）。
	IsFile func(path string) bool
	// Run 默认执行器（`container_env._run`）。
	Run RunFunc
	// RegistryUninstallNames 卸载注册表项里的 DisplayName（非 Windows 恒空）。
	RegistryUninstallNames func() []string
	// Now `time.monotonic()`（缓存 TTL 用；注入便于测）。
	Now func() float64
}

type ProbeOptions struct {
	Runner  RunFunc
	Force   bool
	NoCache bool
}

// System 生产用注入点。
func System() Deps {
	return Deps{
		Environ:                environMap,
		Platform:               systemPlatform,
		OSName:                 systemOSName,
		PlatformRelease:        systemPlatformRelease,
		Which:                  whichPath,
		IsFile:                 isFile,
		Run:                    systemRun,
		RegistryUninstallNames: systemUninstallNames,
		Now:                    func() float64 { return float64(time.Now().UnixNano()) / 1e9 },
	}
}

type cacheState struct {
	at    float64
	value *Env
}

var cache cacheState

// ResetCache 清缓存（写配置/装完东西后想让界面立刻刷新时用，测试也用它）。
func ResetCache() { cache = cacheState{} }

// ── 状态判定 ─────────────────────────────────────────────────────────────────

func DecideState(env *Env) string {
	isWin := strings.HasPrefix(env.Platform, "win")
	if env.DockerCLI {
		if env.DaemonOK && env.OSType == "linux" {
			return Ready
		}
		if env.DaemonOK && env.OSType == "windows" {
			return WindowsContainers
		}
		if !env.DaemonOK {
			return DaemonDown
		}
	}
	// 没有可用的 docker（或守护进程在跑但 OSType 不认识）。
	if isWin {
		if env.DesktopInstalled {
			return CLIMissing
		}
		if env.WSLAvailable {
			return DesktopMissing
		}
		return WSLMissing
	}
	return CLIMissing
}

func StepsFor(state string, env *Env) ([]string, []string) {
	switch state {
	case Ready:
		return []string{}, []string{}
	case DaemonDown:
		return []string{
			"启动 Docker Desktop（开始菜单搜 “Docker Desktop”），等托盘图标变绿；",
			"等它在托盘里变成运行中后重试；自检里开了 auto_start_docker 时会尝试自动拉起。",
		}, []string{"auto_start_docker"}
	case WindowsContainers:
		return []string{
			"Docker Desktop 托盘图标右键 → 勾选 “Switch to Linux containers…”；",
			"切换后重试（项目镜像是 Linux 镜像，Windows 容器模式跑不了）。",
		}, []string{"switch_to_linux_containers"}
	case CLIMissing:
		path := "Docker Desktop.exe"
		if env != nil && env.DesktopPath != "" {
			path = env.DesktopPath
		}
		return []string{
			"Docker Desktop 已安装，但 `docker` 不在 PATH：**退出并重新登录**（或重启）让 PATH 生效；",
			"仍不行就确认 `" + path + "` 能双击启动，并在安装器里勾选 “Add to PATH”；",
			"也可以在 Docker Desktop → Settings → Advanced 里确认 CLI 插件目录已加入 PATH。",
		}, []string{"restart_session"}
	case DesktopMissing:
		return []string{
			"① 安装 Docker Desktop for Windows：https://www.docker.com/products/docker-desktop/",
			"② 安装时保持 “Use WSL 2 instead of Hyper-V” 勾选（本机 WSL 可用）；",
			"③ 装完启动 Docker Desktop，在 Settings → Resources → WSL Integration 勾选你的发行版；",
			"④ 回到妙手重试（`docker info` 里 OSType 应为 linux）。",
		}, []string{"install_docker_desktop"}
	case WSLMissing:
		return []string{
			"① 先启用 WSL2：**以管理员身份**打开 PowerShell 执行 `wsl --install`，" +
				"然后**重启电脑**（这一步必须有管理员权限，妙手不能代做）；",
			"② 重启后执行 `wsl --set-default-version 2` 与 `wsl --update` 确认 WSL2 就绪；",
			"③ 再装 Docker Desktop：https://www.docker.com/products/docker-desktop/",
			"   （安装时保持 “Use WSL 2 instead of Hyper-V” 勾选，装完在 " +
				"Settings → Resources → WSL Integration 勾选发行版）；",
			"④ 回到妙手重试：`docker info` 的 OSType 应为 linux。",
			"（说明：Docker Desktop 在 Windows 上依赖 WSL2 或 Hyper-V —— 两者都没有时，" +
				"只装 Docker Desktop 是装不成的。）",
		}, []string{"install_wsl", "install_docker_desktop"}
	}
	return []string{
		"容器环境探测未成功：可在终端执行 `docker info` 看具体报错；",
		"或者先用「环境自检」入口跑一次，把结果发出来。",
	}, []string{"diagnose"}
}

// ── 探测 ─────────────────────────────────────────────────────────────────────

func (d Deps) Probe(opts ProbeOptions) *Env {
	useCache := !opts.NoCache
	run := opts.Runner
	if run == nil {
		run = d.run
	}
	if useCache && opts.Runner == nil && !opts.Force {
		if cached := d.cached(); cached != nil {
			return cached
		}
	}

	env := &Env{Platform: d.platform()}
	func() {
		defer func() {
			if recovered := recover(); recovered != nil {
				env.State = Unknown
				env.Detail = fmt.Sprintf("%T: %v", recovered, recovered)
			}
		}()
		environ := d.environ()
		env.InWSL = strings.TrimSpace(environ["WSL_DISTRO_NAME"]) != "" ||
			strings.Contains(strings.ToLower(d.platformRelease()), "microsoft")
		env.DockerPath = d.which("docker")
		env.DockerCLI = env.DockerPath != ""
		if env.DockerCLI {
			code, out := run([]string{"docker", "info", "--format",
				"{{.OSType}}|{{.ServerVersion}}"}, 20)
			if code == 0 && strings.Contains(out, "|") {
				parts := strings.SplitN(out, "|", 2)
				env.OSType = strings.TrimSpace(parts[0])
				env.ServerVersion = strings.TrimSpace(parts[1])
				env.DaemonOK = true
			} else {
				env.Detail = fmt.Sprintf("docker info 退出码 %d：%s",
					code, pytext.TruncateRunes(out, 120))
			}
		}
		env.DesktopInstalled, env.DesktopPath = d.ProbeDesktop(env.DockerPath)
		env.WSLAvailable, env.WSLDetail = d.ProbeWSL()
		env.State = DecideState(env)
	}()

	env.Headline = headlineOf(env.State)
	env.Steps, env.Actions = StepsFor(env.State, env)
	if useCache && opts.Runner == nil {
		cache = cacheState{at: d.now(), value: env}
	}
	return env
}

func (d Deps) ProbeDesktop(dockerPath string) (bool, string) {
	if !strings.HasPrefix(d.platform(), "win") {
		return false, ""
	}
	for _, path := range d.WindowsDesktopPaths() {
		if d.isFile(path) {
			return true, path
		}
	}
	if inferred := DesktopFromDockerPath(dockerPath, d.isFile); inferred != "" {
		return true, inferred
	}
	for _, name := range d.registryUninstallNames() {
		if strings.Contains(strings.ToLower(name), "docker desktop") {
			return true, "(注册表：已安装，未找到 Docker Desktop.exe 路径)"
		}
	}
	return false, ""
}

func (d Deps) ProbeWSL() (bool, string) {
	run := d.run
	if !strings.HasPrefix(d.platform(), "win") {
		return false, ""
	}
	exe := d.which("wsl")
	if exe == "" {
		return false, "未找到 wsl.exe（WSL 功能未安装）"
	}
	code, out := run([]string{exe, "-l", "-q"}, 20)
	text := strings.TrimSpace(strings.ReplaceAll(out, "\x00", ""))
	if code == 0 && text != "" {
		return true, "WSL 可用（发行版示例：" + firstNonEmptyLine(text) + "）"
	}
	lowered := strings.ToLower(text)
	notEnabled := strings.Contains(text, "0x8007019e") || strings.Contains(text, "未安装") ||
		strings.Contains(lowered, "not installed") ||
		strings.Contains(lowered, "no installed distributions")
	if notEnabled {
		return false, "WSL 功能未启用（需要管理员执行 wsl --install 并重启）"
	}
	shown := text
	if shown == "" {
		shown = "无输出"
	}
	return false, fmt.Sprintf("WSL 不可用（wsl -l -q 退出码 %d：%s）", code,
		pytext.TruncateRunes(shown, 80))
}

func (d Deps) WindowsDesktopPaths() []string {
	environ := d.environ()
	out := []string{}
	for _, name := range []string{"ProgramFiles", "ProgramW6432", "ProgramFiles(x86)"} {
		if root := environ[name]; root != "" {
			out = append(out, filepath.Join(root, "Docker", "Docker", "Docker Desktop.exe"))
		}
	}
	if local := environ["LOCALAPPDATA"]; local != "" {
		out = append(out, filepath.Join(local, "Docker", "Docker Desktop.exe"))
	}
	out = append(out, `C:\Program Files\Docker\Docker\Docker Desktop.exe`)
	return out
}

func DesktopFromDockerPath(dockerPath string, isFile func(string) bool) string {
	if dockerPath == "" {
		return ""
	}
	dir := filepath.Dir(dockerPath)
	for dir != "" && dir != "." && dir != string(filepath.Separator) {
		parent := filepath.Dir(dir)
		if strings.EqualFold(filepath.Base(dir), "docker") &&
			strings.EqualFold(filepath.Base(parent), "docker") {
			exe := filepath.Join(dir, "Docker Desktop.exe")
			if isFile(exe) {
				return exe
			}
		}
		if parent == dir {
			break
		}
		dir = parent
	}
	return ""
}

func UninstallNames(lister func(root string) ([]string, error)) []string {
	out := []string{}
	for _, root := range []string{"HKLM", "HKCU"} {
		names, err := lister(root)
		if err != nil {
			continue
		}
		out = append(out, names...)
	}
	return out
}

func (d Deps) LaunchDesktop(env *Env, run RunFunc) (bool, string) {
	if env == nil {
		env = d.Probe(ProbeOptions{NoCache: true})
	}
	if run == nil {
		run = d.run
	}
	exe := env.DesktopPath
	if exe == "" || !strings.HasSuffix(strings.ToLower(exe), ".exe") || !d.isFile(exe) {
		return false, "没找到 Docker Desktop.exe（已查常见安装路径与卸载注册表）——" +
			"不使用「别名启动」：那会让 Windows 弹「找不到应用」并跳转应用商店；" +
			"请从开始菜单手动启动，或先安装 Docker Desktop"
	}
	code, out := run([]string{"powershell.exe", "-NoProfile", "-Command",
		"Start-Process '" + exe + "'"}, 25)
	if code != 0 {
		shown := pytext.TruncateRunes(out, 120)
		if shown == "" {
			shown = exe
		}
		return false, fmt.Sprintf("启动失败（退出码 %d）：%s", code, shown)
	}
	return true, "已请求启动 " + exe
}

// SummaryForUI 给前端的精简版（`/api/meta` 用）：状态 + 一句话 + 步骤 + 是否就绪。
func SummaryForUI(env *Env) *pyjson.Object {
	if env == nil {
		env = (Deps{}).Probe(ProbeOptions{})
	}
	return pyjson.NewObjectFrom(
		pyjson.F("ready", env.Ready()),
		pyjson.F("state", env.State),
		pyjson.F("headline", env.Headline),
		pyjson.F("steps", pyjson.AsList(env.Steps)),
		pyjson.F("actions", pyjson.AsList(env.Actions)),
		pyjson.F("platform", env.Platform),
		pyjson.F("detail", env.Detail),
		pyjson.F("wsl_available", env.WSLAvailable),
		pyjson.F("desktop_installed", env.DesktopInstalled),
		pyjson.F("ostype", env.OSType),
	)
}

// ── 生产装配 ─────────────────────────────────────────────────────────────────

func (d Deps) environ() map[string]string {
	if d.Environ == nil {
		return environMap()
	}
	return d.Environ()
}

func (d Deps) platform() string {
	if d.Platform == nil {
		return systemPlatform()
	}
	return d.Platform()
}

func (d Deps) osName() string {
	if d.OSName == nil {
		return systemOSName()
	}
	return d.OSName()
}

func (d Deps) platformRelease() string {
	if d.PlatformRelease == nil {
		return systemPlatformRelease()
	}
	return d.PlatformRelease()
}

func (d Deps) which(name string) string {
	if d.Which == nil {
		return whichPath(name)
	}
	return d.Which(name)
}

func (d Deps) isFile(path string) bool {
	if d.IsFile == nil {
		return isFile(path)
	}
	return d.IsFile(path)
}

func (d Deps) run(argv []string, timeoutSeconds int) (int, string) {
	if d.Run == nil {
		return systemRun(argv, timeoutSeconds)
	}
	return d.Run(argv, timeoutSeconds)
}

func (d Deps) registryUninstallNames() []string {
	if d.RegistryUninstallNames == nil {
		return systemUninstallNames()
	}
	return d.RegistryUninstallNames()
}

func (d Deps) now() float64 {
	if d.Now == nil {
		return float64(time.Now().UnixNano()) / 1e9
	}
	return d.Now()
}

func (d Deps) cached() *Env {
	if cache.value == nil {
		return nil
	}
	if d.now()-cache.at >= CacheTTLS {
		return nil
	}
	return cache.value
}

func systemPlatform() string {
	switch runtime.GOOS {
	case "windows":
		return "win32"
	case "darwin":
		return "darwin"
	default:
		return runtime.GOOS
	}
}

// systemOSName `os.name` 的 Go 对应（`"nt"` / `"posix"`）。
func systemOSName() string {
	if runtime.GOOS == "windows" {
		return "nt"
	}
	return "posix"
}

// systemPlatformRelease `platform.release()`：Linux 上读内核版本（WSL 判定要看 `microsoft`）。
func systemPlatformRelease() string {
	raw, err := os.ReadFile("/proc/sys/kernel/osrelease")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(raw))
}

// whichPath `shutil.which`：找不到返回 ""。
func whichPath(name string) string {
	found, err := exec.LookPath(name)
	if err != nil {
		return ""
	}
	return found
}

// isFile `Path.is_file()`。
func isFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

func systemRun(argv []string, timeoutSeconds int) (int, string) {
	result, err := proc.RunText(argv, proc.Options{
		Timeout: time.Duration(timeoutSeconds) * time.Second})
	if err != nil {
		if errors.Is(err, proc.ErrTimeout) {
			return 124, fmt.Sprintf("timeout > %ds", timeoutSeconds)
		}
		var execErr *exec.Error
		if errors.As(err, &execErr) {
			return 127, "command not found"
		}
		return 1, err.Error()
	}
	if result == nil {
		return 1, ""
	}
	raw := result.Stdout
	if raw == "" {
		raw = result.Stderr
	}
	return result.ReturnCode, firstNonEmptyLine(raw)
}

func firstNonEmptyLine(text string) string {
	for _, line := range pytext.SplitLines(text) {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func headlineOf(state string) string {
	if headline, ok := StateHeadline[state]; ok {
		return headline
	}
	return state
}

func environMap() map[string]string {
	out := map[string]string{}
	for _, item := range os.Environ() {
		if name, value, found := strings.Cut(item, "="); found {
			out[name] = value
		}
	}
	return out
}
