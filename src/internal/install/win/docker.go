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

// `docker_setup.py`（242 行）的 Go 对位 —— P4 第八块。
//
// 五个函数逐一对位（**公开名实测**，不是照抄报告）：
//
//	detect_docker(*, runner=None, environ=None) -> dict      → DetectDocker
//	is_admin(*, runner=None) -> bool                         → IsAdmin
//	install_docker(*, say, runner, downloader, launcher, wait_s) -> dict → InstallDocker
//	plan_docker(*, runner=None) -> dict                      → PlanDocker
//	relaunch_as_admin(argv=None) -> bool                     → RelaunchAsAdmin
//	（私有 `_run(cmd, *, timeout=60)` → 生产子进程原语那一层，见 `dockerRunCall`）
//
// # 机器面在哪（"参考实现把什么当参数传进来 / 模块级原语是哪些"就是几条缝）
//
// 参考实现把机器面分成两层，Go 侧**逐条对位**：
//
//	函数参数（runner / downloader / launcher / say / wait_s / environ） → `DockerOptions` 的字段
//	模块级名字（shutil.which / os.name / os.environ / DOCKER_DESKTOP_EXE / time.time / time.sleep）
//	                                                                  → `Deps` 的字段（+ 可覆盖）
//
// **为什么不把这些塞进 `Deps` 的 29 个注入点**：参考实现里它们是**函数的关键字参数**
// （每次调用现传），不是进程级常量；塞进 `Deps` 会让 `InjectionPointCount()` 从 29 变多，
// 而那个数被 `acceptance/45` / `acceptance/49` 的注入点清单逐项钉着（判据不是"越细越好"）。
// `Deps` 只承载"模块级名字"那半边（`Run` / `Which` / `Environ` / `OSName` / `FS`）。
//
// # 闸门（先数原语再定闸门数）
//
// 这一族碰机器的原语只有三类，**新增一道、复用两道**（见 `docker_gates.go`）：
//
//	真出网（下载 Docker Desktop 安装器）      DEPLOYFIX_WININSTALL_ALLOW_NETWORK（**新增**）
//	真起子进程（docker version / sc query / net session / winget / 安装器 / 启动 Desktop）
//	                                        DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS（逐字节复用）
//	真写盘（下载下来的安装器落 `%LOCALAPPDATA%\DeployFix`）
//	                                        DEPLOYFIX_INSTALL_ALLOW_WRITE（与父层同一道）
//
// 关着时的措辞一律是「…未执行（闸门未开：ENV=1）」+ **零落痕**（哨兵恒 0），
// **绝不**折成参考实现里"命令失败"那三档（`-1/-2/-3`）—— 那会被当成真实结论（§10.4 第 187 条）。

// ── 常量（参考实现的四个模块级字面量，逐字节照抄）────────────────────────────

const (
	// DockerDesktopExe 复刻 `DOCKER_DESKTOP_EXE = Path(r"C:\Program Files\Docker\Docker\Docker Desktop.exe")`。
	DockerDesktopExe = `C:\Program Files\Docker\Docker\Docker Desktop.exe`
	// DockerDesktopURL 复刻 `DOCKER_DESKTOP_URL`（注意 `%20` 是**字面量**，不许"顺手"解码）。
	DockerDesktopURL = "https://desktop.docker.com/win/main/amd64/Docker%20Desktop%20Installer.exe"
	// DockerService 复刻 `DOCKER_SERVICE = "com.docker.service"`。
	DockerService = "com.docker.service"
	// WingetID 复刻 `WINGET_ID = "Docker.DockerDesktop"`。
	WingetID = "Docker.DockerDesktop"
)

// dockerWaitDefault 复刻 `install_docker(wait_s=240)` 的默认值。
const dockerWaitDefault = 240

// dockerPollSeconds 复刻等待循环里的 `time.sleep(5)`。
const dockerPollSeconds = 5

// DockerConstantsKeys 是这一族**会被用户看见**的口径常量（顺序即文档顺序）。
func DockerConstantsKeys() []string {
	return []string{"DOCKER_DESKTOP_EXE", "DOCKER_DESKTOP_URL", "DOCKER_SERVICE", "WINGET_ID"}
}

// DockerConstants 是常量表（金标 `constants` 那一条走它 —— 不许在测试里抄第二份）。
func DockerConstants() *pyjson.Object {
	return pyjson.NewObjectFrom(
		pyjson.F("DOCKER_DESKTOP_EXE", DockerDesktopExe),
		pyjson.F("DOCKER_DESKTOP_URL", DockerDesktopURL),
		pyjson.F("DOCKER_SERVICE", DockerService),
		pyjson.F("WINGET_ID", WingetID))
}

// ── 机器面（参考实现的关键字参数 + 模块级名字）──────────────────────────────

// DockerOptions 是 `docker_setup` 那一族的机器面。**nil 字段 ⇒ 从 `Deps` 取生产实现**。
//
// 为什么 `WaitS` 用指针：参考实现的默认值是 `wait_s=240`，而**显式给 0** 是合法输入
// （`max(0, 0)` ⇒ 一次都不等）。Go 的 `int` 零值分不开这两档 —— 那正是
// `go-lessons.md` 第 223 条（"金标盖不到默认值那一档"）的形状。
type DockerOptions struct {
	// Runner 复刻 `runner=`（默认 `_run` ⇒ 生产子进程原语，**挂子进程闸门**）。
	Runner RunFunc
	// Downloader 复刻 `downloader=`（默认 `urllib.request.urlretrieve` ⇒ 生产出网原语）。
	Downloader func(url string, target string) error
	// Launcher 复刻 `launcher=`（默认 `subprocess.Popen` ⇒ 生产子进程原语）。
	Launcher func(exe string) error
	// Which 复刻 `shutil.which`。
	Which func(name string) string
	// Environ 复刻 `os.environ`（`.get(name, default)` 语义：查不到回空串）。
	Environ func(name string) string
	// OSName 复刻 `os.name`（`is_admin` / `relaunch_as_admin` 的两处短路用它）。
	OSName func() string
	// Exists 复刻 `DOCKER_DESKTOP_EXE.exists()`（只读，不挂闸门）。
	Exists func(path string) bool
	// DesktopExe 复刻 `DOCKER_DESKTOP_EXE`（空 ⇒ 用常量）。
	DesktopExe string
	// DesktopCandidates 是 **Go 侧新增**的一格（v0.56.63，用户第 1 条）：Docker Desktop.exe
	// 的**候选路径表**（按序取第一个存在的）。**空 ⇒ 逐字节等于参考实现**（只看
	// `DesktopExe` / 常量那一条）—— 这正是 `dockersetup` 金标 29 例能继续逐条对账的原因。
	//
	// 为什么需要它：参考实现只认一个硬编码常量
	// `C:\Program Files\Docker\Docker\Docker Desktop.exe` ⇒ **per-user 安装**
	// （`%LOCALAPPDATA%\Docker`）的机器上永远"找不到 exe"，于是不启动、却安静地等满等待窗口。
	// 生产装配把它填成 `internal/containerenv` 那套更全的探测
	// （ProgramFiles / ProgramW6432 / ProgramFiles(x86) / LOCALAPPDATA / 常量 / 从 docker.exe 反推）。
	DesktopCandidates []string
	// Now 复刻 `time.time()`（默认 `time.Now`）。
	Now func() time.Time
	// Sleep 复刻 `time.sleep(5)`（默认 `time.Sleep`）。
	Sleep func(time.Duration)
	// Say 复刻 `say=`（默认丢弃）。
	Say func(string)
	// WaitS 复刻 `wait_s=240`（**nil ⇒ 240；显式 0 ⇒ 一次都不等**）。
	WaitS *int
}

// dockerWait 取等待秒数（nil ⇒ 参考实现的默认值）。
func dockerWait(opts DockerOptions) int {
	if opts.WaitS == nil {
		return dockerWaitDefault
	}
	return *opts.WaitS
}

// dockerRunnerOf 复刻 `runner or _run`：把 `RunFunc` 包成"只会回 (码, 文本) 或闸门错误"的形状。
//
// `_run` **从不抛异常**（文件不存在 / 超时 / OSError 三档都折成 `-1/-2/-3` + 一句说明）；
// Go 侧唯一多出来的是**闸门错误**：它必须**原样冒泡**，绝不折进那三档
// （折进去 = 把"未执行"说成"试过了但失败"，§10.4 第 187 条）。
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
		// `(proc.stdout or "") + (proc.stderr or "")` 之后 `.strip()` —— **两股拼起来再 strip**。
		return result.Code, strings.TrimSpace(result.Stdout + result.Stderr), nil
	}
}

// dockerRunFailure 复刻 `_run` 的三个 except 分支（顺序即参考实现的顺序）。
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

// dockerExecMissing 认「找不到可执行文件」（`FileNotFoundError` 的对位）。
//
// **为什么不 `errors.Is(err, exec.ErrNotFound)`**：本包的源码守卫（`assembly_test.go` 的
// `TestSourceHasNoPathOrRegistryEscalation`）把 `os/exec` 列为禁区 —— 那是"这一层没有第二个
// 起进程的地方"的机械证据，判据比省一行代码值钱。判据没丢：绝对路径起不来走
// `fs.ErrNotExist`，PATH 查不到走 `proc` 原样透出的 `exec.Error` 文本；两条都只判"起不来"。
func dockerExecMissing(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, fs.ErrNotExist) {
		return true
	}
	return strings.Contains(err.Error(), "executable file not found")
}

// ── 小工具（**逐字节**对位 Python 的切片 / 判空语义）──────────────────────────

// pyRunes 把文本按**码位**切开（Python 的 `str` 是码位序列，Go 的 `s[:n]` 是字节）。
//
// 这一条不是洁癖：`out[-600:]` 落在中文输出上时，按字节切会把最后一个字劈成半个
// （金标里有一条 CJK 用例专门钉它）。
func pyRunes(text string) []rune { return []rune(text) }

// pyTail 复刻 `text[-limit:]`（**按码位**）。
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

// pyHead 复刻 `text[:limit]`（**按码位**）。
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

// dockerUnknown 复刻 `value or "版本未知"` / `value or "未知"` 那一族。
func dockerUnknown(value string, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}

// dockerSet 复刻 `dict.update(**kwargs)`：**已在的键留在原位**，新键追加在后面。
//
// 键序是契约（参考实现那个 dict 字面量的次序就是它 —— §10.4 第 2 条），
// 所以这里不许改用 `map` 再序列化。
func dockerSet(object *pyjson.Object, fields ...pyjson.Field) {
	for _, field := range fields {
		object.Set(field.Key, field.Value)
	}
}

// dockerSlice 复刻 `out.splitlines()`（Python 的**完整**换行集合，不是 `\n` 一刀切）。
func dockerSlice(text string) []string { return pytext.SplitLines(text) }

// ── 机器面的取法（nil ⇒ 生产/`Deps`）────────────────────────────────────────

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

// dockerDesktopExe 复刻 `DOCKER_DESKTOP_EXE`（空 ⇒ 用常量）。
//
// v0.56.63（用户第 1 条）：有**候选表**时按序取**第一个存在的**；一个都不存在 ⇒ 仍回常量
// （调用方那句"没找到 Docker Desktop.exe"照旧 —— 不假装找到了）。候选表为空 ⇒ 与参考实现
// 逐字节相同（这也是金标继续对账的前提）。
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

// dockerFaceOnly 只留下"模块级名字"那半边（`runner` 之外的调用参数丢掉）。
//
// 为什么需要它：参考实现里 `install_docker` 调的是 `detect_docker(runner=runner)` ——
// **只转交 runner**，其余模块级名字（`shutil.which` / `os.environ` / `DOCKER_DESKTOP_EXE`）
// 在两次调用之间是**同一份**。Go 侧的"模块级名字"就是 `Deps` 的字段 ⇒ 这里把 face 原样带过去，
// 与参考实现"全局打桩"的效果逐条等价。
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

// DetectDocker 复刻 `docker_setup.detect_docker`：装没装 / 服务在不在跑 / 引擎能不能应答 / 有没有 winget。
//
// `engine_ok` 是**真正有说服力的那个**（`docker version` 能报出服务端版本 ⇒ 引擎真的在跑）。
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

// IsAdmin 复刻 `docker_setup.is_admin`：Windows 上跑 `net session`，**退出码 == 0** 即为真。
//
// ⚠ **不是** `verify.IsElevated` 的 token 检查：两者在 UAC 虚拟化 / 服务账户 / 组策略受限的
// 机器上会分叉（`net session` 被安全软件或服务账户拒绝，而进程其实已提权）。这一条口径
// 由 `setupinstall.RealAdminProbe` 的注释与金标 `dockersetup` 的 `is_admin_*` 用例共同钉住。
//
// 返回 `error` 的**唯一**来源是闸门关着（子进程原语根本没跑）—— 参考实现里没有这一档，
// 它是 Go 侧的安全层。直接调用方要**响亮**；`setupinstall.RealAdminProbe` 那条契约没有
// error 通道，按参考实现"命令失败 = False"的口径折成 false（保守方向：计划会显示
// "可能需要管理员"，而不是假装已经提权了）。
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

// PlanDocker 复刻 `docker_setup.plan_docker`：只是"要不要问用户"的决策（纯函数 + 一次探测）。
//
// 键序照参考实现的那个 dict 字面量：`need_ask` / `kind` / `state` / `blocked` / `message`。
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

// InstallDocker 复刻 `docker_setup.install_docker`：装 → 启动 → 等引擎就绪。
//
// 返回**结构化结果**（含每一步的真实结果）。键序逐字节照参考实现：
//
//	{"action", "before", "ok", "steps"} 起步；`.update(...)` 已在的键留在原位、新键追加；
//	`steps` 逐条 append；`reboot_required` / `start_error` / `after` / `reason` 按分支追加。
//
// **两条不静默降级**（与参考实现同形，闸门那一档除外）：
//
//   - 下载失败折成 `action="failed"` + 人话原因（参考实现的 `except Exception`）；
//   - **闸门关着 ⇒ 原样冒泡**（不折进 `failed` —— 那是"试过了但失败"的形状）。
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
	// v0.56.63（用户第 1 条「安装时选择启动docker并不能成功拉起docker」）：**管理员门只拦"装"**。
	//
	// 参考实现把 `if not is_admin: return blocked` 判在 `if state["installed"]` **之前**
	// ⇒ "Docker 已装、只是没在跑"这一档也**必然** blocked，一个进程都不会起；而
	// `DeployFix-Setup.exe` 的清单是 **asInvoker**（双击不弹 UAC，D4 又明令不代跑提权）
	// ⇒ 用户在向导里勾「现在启动 Docker」永远看到的是"需要管理员权限"。
	//
	// 这不成立：**启动一个已经装在机器上的 GUI 程序不需要提权**。所以只把"要不要管理员"的
	// **用途**收紧成"仅装的那一支"，`IsAdmin(...)` 的**调用与次序一个字不动**
	// （金标 `install_blocked_not_admin`（installed=false）与三例 installed+admin=true
	// 的 `calls` 序列逐条不变）。
	//
	// 这是**有意差异**（参考实现"一律要管理员"），登记在 `docs/dev/go-architecture.md` §13.50 与
	// `docs/dev/roadmap.md` 这一行里。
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
			// `os.environ.get("TEMP", ".")`：查不到回 "."；查到空串时 `Path("")` 也是 `.`
			// （Python 的 `Path("")` 就是 `PosixPath('.')`）—— 两条同值，不用再分。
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
				// 闸门关着 ⇒ **响亮**（绝不落成"下载失败"那种"试过了但失败"的形状）。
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

// dockerErrorType 复刻 `type(exc).__name__`（走父层那条注入的 `ErrorType`）。
//
// 为什么经 `Deps` 而不自己判：`type(exc).__name__` 是参考实现里的一个名字，
// Go 的 `error` 没有"类名"—— 这一格的判据是**模板**（金标注入参考实现真正会给的类名）。
func dockerErrorType(deps Deps, err error) string {
	if deps.ErrorType != nil {
		return deps.ErrorType(err)
	}
	return "Exception"
}

// ── relaunch_as_admin ───────────────────────────────────────────────────────

// RelaunchAsAdmin 复刻 `docker_setup.relaunch_as_admin`：提权重跑自己。
//
// **只迁了"不是 Windows"那一支**（照参考实现回 false）。Windows 那一支要真弹 UAC
// （`ShellExecuteW` + `runas`）—— `D4`：**提权步骤永不代跑**，本轮**不落地提权原语**，
// 于是它在 Windows 上**响亮回 `*NotMigratedError`**（登记见 `notmigrated.go`），
// **绝不**假装"已经以管理员身份重开了"。推进方式见 `§13.27`②（P2 的 Setup.exe 带 `--elevate`）。
func RelaunchAsAdmin(deps Deps, opts DockerOptions, argv []string) (bool, error) {
	if dockerOSName(deps, opts)() != "nt" {
		return false, nil
	}
	return false, NotMigratedFor("docker_setup.relaunch_as_admin")
}
