package install

import (
	"fmt"
	"strings"

	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/pytext"
)

// 这一份是 **engine 安装器**（`installer.py`，558 行）的迁移：把引擎分发包
// （`app/` + `site-packages/` + 启动器）装进**用户目录**，可校验、可卸载、**失败即回滚**。
//
// 五条纪律（`installer.py` 的文件头，都有用例钉住）：
//
//  1. **不越界写**：所有写入落在安装根内；拒绝 `--root` 指向系统目录；
//  2. **不动用户环境**：**不写 PATH、不改 shell 启动文件、不写注册表** —— 只放一个入口脚本
//     在安装根里，并给"把 PATH 加进去"的说明（D4：提权 / 改环境只给可复制命令，不代跑）；
//  3. **不删用户数据**：卸载默认只删安装目录；`~/.deployfix` 要 `--purge` 才动；
//  4. **装什么记什么**：`install.json` 记版本、运行时、**每个文件的 sha256**；
//  5. **装完必须验**：用**装好的运行时**在干净环境里跑一次 `engine version`，验不过**回滚**。

const (
	// InstallSchema 是 `install.json` 的 schema 号（两个安装器共用 1）。
	InstallSchema = 1
	// ManifestName 是安装清单的文件名（**跨进程契约**：更新器 / 客户端壳 / 本层都按它读）。
	ManifestName = "install.json"
	// EngineBundleName 是安装根里那份引擎分发包的文件名（Windows 装机时才铺进去；
	// 远程部署首次推送时界面上会拿它预填，见 `packaging.find_engine_bundle`）。
	//
	// **它不算"这次安装的文件"**（v0.56.94）：它是**用户在装机之后可以自己换/删/补的载荷**
	// （`win_setup` 的提示原话就是「要远程部署就把 engine.zip 放到安装根」），
	// 所以不许记进 `install.json` 的 `files` 表 —— 记了就会让用户换了包之后
	// 被 `status` 冤枉成「有文件与安装时不一致（用户改过？）」。理由与
	// `EngineBundleLegacyNames` / `clientHashFiles` 的注释同源。
	EngineBundleName = "engine.zip"
	// BundleManifest 是引擎分发包里的清单名（`packaging.build_bundle` 产出）。
	BundleManifest = "bundle.json"
	// EngineDir 是引擎被铺开的子目录名（`<root>/engine/`）。
	EngineDir = "engine"
	// RuntimeDir 是引擎运行时的子目录名（`packaging.bundle` 的自检用到的 PYTHONPATH 那一半）。
	RuntimeDir = "runtime"
)

// EngineForbiddenRoots 是 engine 安装器**拒绝**把安装根指到的位置（需要管理员 / 系统级）。
//
// **与 `ClientForbiddenRoots` 的差异是契约**（不许"顺手统一"）：这一份**没有** Windows 那四项，
// 而且比对时**不做小写归一**（见 `engineCheckRootAllowed`）。
var EngineForbiddenRoots = []string{
	"/usr", "/opt", "/etc", "/var", "/bin", "/sbin", "/lib", "/boot", "/System", "/Library",
}

// InstallError 复刻 `InstallError`：安装 / 卸载失败（**给用户看的可读原因**）。
type InstallError struct{ Msg string }

func (e *InstallError) Error() string { return e.Msg }

// IsInstallError 认出"这一步办不到"这一类错误（给验收与 CLI 用）。
func IsInstallError(err error) bool {
	var typed *InstallError
	return err != nil && errorAsInstall(err, &typed)
}

func errorAsInstall(err error, target **InstallError) bool {
	for err != nil {
		if typed, ok := err.(*InstallError); ok {
			*target = typed
			return true
		}
		unwrapper, ok := err.(interface{ Unwrap() error })
		if !ok {
			return false
		}
		err = unwrapper.Unwrap()
	}
	return false
}

// InstallPlan 复刻 `InstallPlan`（`steps` 是**用户可见**的安装计划，`--dry-run` 打印它）。
type InstallPlan struct {
	Root    string
	Bundle  string
	Runtime string
	DryRun  bool
	Steps   []string
}

// ToDict 复刻 `InstallPlan.to_dict()`（键序 = 参考实现的字面顺序）。
func (p *InstallPlan) ToDict() *pyjson.Object {
	return pyjson.NewObjectFrom(
		pyjson.F("root", p.Root),
		pyjson.F("bundle", p.Bundle),
		pyjson.F("runtime", p.Runtime),
		pyjson.F("dry_run", p.DryRun),
		pyjson.F("steps", pyjson.AsList(p.Steps)),
	)
}

// ── 路径解析（按平台，可用环境变量覆盖，便于测试与"装到别处"）──────────────

// EngineDefaultRoot 复刻 `installer.default_root(platform, environ=…)`。
func EngineDefaultRoot(deps Deps, platformName string) string {
	if override := strings.TrimSpace(deps.Environ("DEPLOYFIX_INSTALL_ROOT")); override != "" {
		return expandUserFor(deps, override)
	}
	system := strings.ToLower(platformOr(deps, platformName))
	home := deps.Environ("HOME")
	if home == "" {
		home = deps.HomeDir()
	}
	home = posix(home)
	if strings.HasPrefix(system, "win") {
		base := deps.Environ("LOCALAPPDATA")
		if base == "" {
			base = joinPath(home, "AppData", "Local")
		}
		return joinPath(base, "DeployFix")
	}
	if strings.HasPrefix(system, "darwin") {
		return joinPath(home, "Library", "Application Support", "DeployFix")
	}
	base := deps.Environ("XDG_DATA_HOME")
	if base == "" {
		base = joinPath(home, ".local", "share")
	}
	return joinPath(base, "deployfix")
}

// EngineDataRoot 复刻 `installer.data_root()`：数据目录（会话/知识库/配置），
// **卸载默认不动它**。
func EngineDataRoot(deps Deps) string {
	if override := deps.Environ("DEPLOYFIX_HOME"); override != "" {
		return posix(override)
	}
	home := deps.Environ("HOME")
	if home == "" {
		home = deps.HomeDir()
	}
	return joinPath(posix(home), ".deployfix")
}

// platformOr 复刻 `(platform or sys.platform or "")`。
func platformOr(deps Deps, platformName string) string {
	if platformName != "" {
		return platformName
	}
	return deps.Platform()
}

// engineCheckRootAllowed 复刻 `installer._check_root_allowed`。
//
// **两处与客户端那份不同（都是契约）**：`_FORBIDDEN_ROOTS` 里没有 Windows 那四项；
// 而且比对**不做小写归一**（`client_installer` 那份做了 —— 金标各有一条用例冻它）。
func engineCheckRootAllowed(deps Deps, root string) error {
	resolved := deps.FS.Resolve(expandUserFor(deps, root))
	text := strings.TrimRight(strings.ReplaceAll(resolved, "\\", "/"), "/")
	for _, forbidden := range EngineForbiddenRoots {
		mark := strings.ReplaceAll(forbidden, "\\", "/")
		if text == mark || strings.HasPrefix(text, mark+"/") {
			return &InstallError{Msg: "拒绝安装到系统目录 " + resolved +
				"（那需要管理员权限，与「免管理员一键安装」目标冲突）；" +
				"请用 --root 指定用户目录，或不传 --root 用默认位置"}
		}
	}
	if resolved == "/" || pathPartCount(resolved) <= 2 {
		return &InstallError{Msg: "安装根目录过浅（" + resolved + "）：请给一个专属目录，避免误删"}
	}
	return nil
}

// ── 运行时发现 ─────────────────────────────────────────────────────────────

// FindRuntime 复刻 `find_runtime`：找一个可用的 Python ≥3.10（显式指定优先）。
// 找不到 → 可读错误 + 三条出路。
func FindRuntime(deps Deps, explicit string) (string, error) {
	// **闸门关着时进门第一步就如实回"未执行"**：探版本要起子进程，
	// 关着时一个进程都不许起，而"找不到可用的 Python"是**另一个**结论
	// （用户会去装 Python，而真正的原因是闸门没开）。
	if GateClosedSubprocess(deps.GateEnv) {
		return "", GateClosedError{Env: EnvAllowSubprocess, What: "运行时探测"}
	}
	candidates := []string{}
	if explicit != "" {
		candidates = append(candidates, explicit)
	}
	if envPython := deps.Environ("DEPLOYFIX_PYTHON"); envPython != "" {
		candidates = append(candidates, envPython)
	}
	// **五次 `which` 都要打**（参考实现没有提前退出）：少打一次，金标的 `calls` 就少一条。
	for _, name := range []string{"python3.12", "python3.11", "python3.10", "python3", "python"} {
		if found := deps.Which(name); found != "" {
			candidates = append(candidates, found)
		}
	}
	candidates = append(candidates, deps.Executable())
	for _, candidate := range candidates {
		if candidate != "" && runtimeOK(deps, candidate, 20) {
			return candidate, nil
		}
	}
	return "", &InstallError{Msg: "找不到可用的 Python ≥3.10：请任选其一 —— ① 安装 Python 后重试；" +
		"② 传 --runtime /path/to/python；③ 用 --from-uv 让 uv 自举一份独立 CPython（需联网一次）"}
}

// runtimeOK 复刻 `_runtime_ok(exe, timeout=20)`。
func runtimeOK(deps Deps, exe string, timeout int) bool {
	if exe == "" || !deps.FS.Exists(exe) {
		return false
	}
	proc, err := deps.Run(
		[]string{exe, "-c", "import sys;print('%d.%d' % sys.version_info[:2])"},
		RunOptions{TimeoutSeconds: timeout})
	if err != nil || proc == nil {
		return false
	}
	if proc.Code != 0 {
		return false
	}
	major, minor, found := strings.Cut(strings.TrimSpace(proc.Stdout), ".")
	if !found {
		return false
	}
	// **`parseDigits` 回的是 (值, 好不好)** —— 名字里那个 bool 是"解析成功"而不是"出错"
	// （第一版把它当 err 用，于是 `1.0.0` 那种"能解析"的输入全被判成失败）。
	majorNumber, majorOK := parseDigits(major)
	minorNumber, minorOK := parseDigits(minor)
	if !majorOK || !minorOK {
		return false
	}
	return majorNumber > 3 || (majorNumber == 3 && minorNumber >= 10)
}

// ProvisionRuntimeWithUV 复刻 `installer.provision_runtime_with_uv`：用 uv 自举一份
// **独立 CPython**（首次需联网一次，约 30MB），返回其解释器路径。
//
// 装到 uv 自己的托管目录（`~/.local/share/uv/python/…`）而不是我们家目录：uv 自己管版本
// 与校验，我们只在 `install.json` 里记路径（省 60MB 拷贝，也让多个安装共享同一份运行时）。
//
// **闸门（§10.4 第 108 / 176 条：先数原语，再定闸门数）**：本函数只有**一条**生产原语 ——
// 起 `uv` 子进程（下载、校验、落地**全发生在那个子进程里面**）。所以：
//
//	① 不新增网络闸门："出网"与"起子进程"在这里**不可分**（不是两种能分开的机器状态）；
//	   凭空造一道没人挂着的网络闸门就是一条假的"已防护"证据（第 176 条）。
//	② 闸门挂在那条原语上（`Deps.Run` 的生产实现 = `systemRun`，查
//	   `DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS` 并 +1 落痕哨兵）；
//	③ 业务层另有一道"进门第一步"的判定（与 `FindRuntime` 同形）：闸门关着时
//	   **连 `which` 都不打**，如实回"未执行（闸门未开：…）"——
//	   而不是让用户去读"uv python install 失败"（那是**另一个**结论）。
//
// **一条保守取值（记录在案）**：参考实现在 `uv python find` 的输出"只有空白"时会
// `IndexError`（`.strip().splitlines()[-1]`）—— Go 侧回空串，走"解释器不可用"那一条。
func ProvisionRuntimeWithUV(deps Deps, root string, say func(string)) (string, error) {
	if say == nil {
		say = func(string) {}
	}
	if GateClosedSubprocess(deps.GateEnv) {
		return "", GateClosedError{Env: EnvAllowSubprocess, What: "uv 自举运行时"}
	}
	_ = root // 参考实现收了这个参数却没用（运行时装在 uv 的托管目录里）
	uv := deps.Which("uv")
	if uv == "" {
		return "", &InstallError{Msg: "未找到 uv：请先安装 uv（https://docs.astral.sh/uv/），" +
			"或改用 --runtime 指定 Python"}
	}
	say("用 uv 自举 CPython 3.12（首次需联网，约 30MB）…")
	code, out, err := runUV(deps, uv, "python", "install", "3.12")
	if err != nil {
		return "", err
	}
	if code != 0 {
		return "", &InstallError{Msg: fmt.Sprintf("uv python install 失败（退出码 %d）：%s",
			code, pytext.TruncateRunes(strings.TrimSpace(out), 300))}
	}
	code, found, err := runUV(deps, uv, "python", "find", "3.12")
	if err != nil {
		return "", err
	}
	runtime := ""
	if found != "" { // 参考实现那个 `… if path else ""` 的分支
		runtime = lastStrippedLine(found)
	}
	if code != 0 || runtime == "" || !runtimeOK(deps, runtime, 20) {
		return "", &InstallError{Msg: "uv 报告的解释器不可用：" + pyStrRepr(runtime)}
	}
	say("运行时就绪：" + runtime)
	return runtime, nil
}

// runUV 复刻参考实现的 `_run(argv, timeout=900)`：`run_text` 的
// `(returncode, stdout + stderr)`（**两份输出拼在一起**，中间不加分隔符）。
//
// 起不来（`OSError`）时参考实现让异常**冒泡**（它没有 catch）⇒ Go 侧也原样上交 error，
// 而不是编一个"退出码 1"出来。
func runUV(deps Deps, uv string, args ...string) (int, string, error) {
	argv := append([]string{uv}, args...)
	result, err := deps.Run(argv, RunOptions{TimeoutSeconds: 900})
	if err != nil {
		return 0, "", err
	}
	if result == nil {
		return 0, "", nil
	}
	return result.Code, result.Stdout + result.Stderr, nil
}

// parseDigits 复刻 `int(text)`：回 `(值, 能不能解析)`。
// 只接受十进制整数（前后可有空白）；负号 / 空串 / 非数字一律 `(0, false)`。
func parseDigits(text string) (int, bool) {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return 0, false
	}
	value := 0
	for index, r := range trimmed {
		if index == 0 && (r == '+' || r == '-') {
			if r == '-' {
				return 0, false
			}
			continue
		}
		if r < '0' || r > '9' {
			return 0, false
		}
		value = value*10 + int(r-'0')
	}
	return value, true
}

// ── 安装 ───────────────────────────────────────────────────────────────────

// EnginePlanOptions 是 `plan_install` 的几个可选入参（`root` 空 = 用平台默认位置）。
type EnginePlanOptions struct {
	Root     string
	Runtime  string
	DryRun   bool
	Platform string
}

// EnginePlanInstall 复刻 `plan_install`：只做检查与规划（`dry_run` 时**不写任何东西**）。
func EnginePlanInstall(deps Deps, bundle string, opts EnginePlanOptions) (*InstallPlan, error) {
	bundlePath := expandUserFor(deps, bundle)
	if !deps.FS.Exists(bundlePath) {
		return nil, &InstallError{Msg: "分发包不存在：" + bundlePath +
			"（先用 python -m deployfix.packaging build 生成）"}
	}
	targetRoot := ""
	if opts.Root != "" {
		targetRoot = expandUserFor(deps, opts.Root)
	} else {
		targetRoot = EngineDefaultRoot(deps, opts.Platform)
	}
	if err := engineCheckRootAllowed(deps, targetRoot); err != nil {
		return nil, err
	}
	// **先看形态、再找运行时**（第十七条轨道）：Go 引擎包自带引擎 ⇒ 不该去找 Python，
	// 更不该在找不到时回「找不到可用的 Python ≥3.10」（那会把用户指到完全错的方向）。
	// 形态走注入面（空缝 = 不认形态 = 参考实现那条路**一个调用都不多做**，见 `deps.go`）。
	form, known := bundleFormOf(deps, bundlePath)
	if known && form.IsGo() {
		entry := BundleEntryFor(form, deps.PlatformKey())
		if entry == "" {
			return nil, &InstallError{Msg: "这个 Go 引擎包里没有 " + deps.PlatformKey() +
				" 的二进制（它带的是 " + strings.Join(bundlePlatformKeys(form), "、") +
				"）：请在目标平台上跑构建脚本，或用 Python 形态的引擎包"}
		}
		// 装完之后那个可执行文件的位置是**算得出来的**（启动器与自检都按它走）。
		exe := joinPath(targetRoot, EngineDir, entry)
		steps := []string{
			"分发包：" + bundlePath,
			"安装到：" + targetRoot,
			"运行时：随包（Go 单文件引擎）→ " + exe,
			"数据目录（不动）：" + EngineDataRoot(deps),
		}
		return &InstallPlan{Root: targetRoot, Bundle: bundlePath, Runtime: exe,
			DryRun: opts.DryRun, Steps: steps}, nil
	}
	exe, err := FindRuntime(deps, opts.Runtime)
	if err != nil {
		return nil, err
	}
	steps := []string{
		"分发包：" + bundlePath,
		"安装到：" + targetRoot,
		"运行时：" + exe,
		"数据目录（不动）：" + EngineDataRoot(deps),
	}
	return &InstallPlan{Root: targetRoot, Bundle: bundlePath, Runtime: exe,
		DryRun: opts.DryRun, Steps: steps}, nil
}

// EngineInstallOptions 是 `install(...)` 的几个入参。
type EngineInstallOptions struct {
	Root     string
	Runtime  string
	Force    bool
	FromUV   bool
	Platform string
	// Verify 对应 `verify=True`（装完必须自检）。
	Verify bool
	// Say 是进度回调（对应 `say=`；默认不打印）。
	Say func(string)
}

// EngineInstall 复刻 `installer.install`：把分发包装进用户目录（免管理员）。
//
// 返回 `install.json` 的内容（**键序就是契约** —— 更新器与客户端壳按它读）。
// **失败即回滚**：把本次写入的整个安装根删掉，不给用户留半成品。
func EngineInstall(deps Deps, bundle string, opts EngineInstallOptions) (*pyjson.Object, error) {
	say := opts.Say
	if say == nil {
		say = func(string) {}
	}
	plan, err := EnginePlanInstall(deps, bundle, EnginePlanOptions{
		Root: opts.Root, Runtime: opts.Runtime, Platform: opts.Platform})
	if err != nil {
		return nil, err
	}
	target := plan.Root
	for _, step := range plan.Steps {
		say(step)
	}

	if deps.FS.Exists(target) {
		entries, iterErr := deps.FS.IterDir(target)
		if iterErr != nil {
			return nil, iterErr
		}
		if len(entries) > 0 {
			if !deps.FS.Exists(joinPath(target, ManifestName)) && !opts.Force {
				return nil, &InstallError{Msg: target + " 已存在且不是本安装器的目录（没有 " +
					ManifestName + "）：为避免误删，请换 --root，或加 --force 明确覆盖"}
			}
			say("检测到既有安装，先清理：" + target)
			if err := deps.FS.RemoveAll(target); err != nil {
				return nil, err
			}
		}
	}

	// **形态在动手之前定**：`--from-uv` 是给 Python 包在目标机上自举 CPython 的路，
	// 对自带引擎的 Go 包毫无意义 —— 此时回一句点名的错，而不是白自举一份 CPython。
	form, known := bundleFormOf(deps, plan.Bundle)
	goForm := known && form.IsGo()
	runtimeExe := plan.Runtime
	if opts.FromUV {
		if goForm {
			return nil, &InstallError{Msg: "这个分发包是 Go 单文件引擎包（" + BundleManifest +
				" 的 runtime=" + GoBundleRuntime + "）：它自带引擎，不需要 --from-uv" +
				"（那条路是给 Python 包自举 CPython 的）"}
		}
		// **接线**（参考实现 `installer.py:216-218`）：`from_uv` 走完就换掉运行时，
		// 后面每一步用的都是它。失败时**直接回错、不落盘也不回滚** ——
		// 参考实现那一步在 `try:` **之前**（那时一个字节都还没写）。
		provisioned, provisionErr := ProvisionRuntimeWithUV(deps, target, say)
		if provisionErr != nil {
			return nil, provisionErr
		}
		runtimeExe = provisioned
	}

	// **回滚点**：从这里往下任何一步失败，都把整个安装根删掉（参考实现的 `except: rmtree`）。
	fail := func(cause error) (*pyjson.Object, error) {
		_ = deps.FS.RemoveAll(target)
		return nil, cause
	}

	created := []string{}
	if err := deps.FS.MkdirAll(target); err != nil {
		return fail(err)
	}
	engineTarget := joinPath(target, EngineDir)
	if err := deps.FS.MkdirAll(engineTarget); err != nil {
		return fail(err)
	}
	bundleMeta, err := extractBundle(deps, plan.Bundle, engineTarget, &created, say)
	if err != nil {
		return fail(err)
	}
	if goForm {
		// 装完之后"运行时"那一格就是**包里的引擎本体**（启动器与自检都直接跑它）。
		runtimeExe = GoEngineExe(deps, engineTarget, form)
		if runtimeExe == "" {
			return fail(&InstallError{Msg: "Go 引擎包里没找到 " + deps.PlatformKey() +
				" 的可执行文件（包里带的是 " + strings.Join(bundlePlatformKeys(form), "、") + "）"})
		}
		// 解压那一步已经按 zip 里的权限位还原过；这里是**双保险**（手工拼的包 / Windows 那半边
		// 本来就没有权限位）。
		if err := deps.FS.Chmod(runtimeExe, 0o755); err != nil {
			return fail(err)
		}
	}
	launcher, err := engineWriteLauncher(deps, target, runtimeExe, goForm)
	if err != nil {
		return fail(err)
	}
	created = append(created, launcher)

	uninstallScript := joinPath(target, "uninstall.sh")
	uninstallText := EngineUninstallScript(runtimeExe)
	if goForm {
		// Go 形态那一份自己做完带闸门的删除（见 `texts.go` 的"有意差异"）。
		uninstallText = EngineUninstallScriptGo()
	}
	if err := deps.FS.WriteText(uninstallScript, uninstallText); err != nil {
		return fail(err)
	}
	if err := deps.FS.Chmod(uninstallScript, 0o755); err != nil {
		return fail(err)
	}
	readme := joinPath(target, "README.txt")
	if err := deps.FS.WriteText(readme, EngineReadme(target, runtimeExe)); err != nil {
		return fail(err)
	}

	// 清单必须在**所有文件写完**之后算（含 uninstall.sh/README）：否则卸载时
	// "被用户改过的文件"检测会漏掉它们（v0.14.4 实测踩到）。
	//
	// **次序也是契约**（金标逐条对账）：参考实现是一个 dict 字面量，
	// `installed_at` 的 `strftime(gmtime())` 在**字典前部**求值，而 `files: _hash_files(...)`
	// 是**最后一项** —— 所以"读时钟"必须发生在"逐文件哈希"**之前**。
	installedAt := deps.Strftime("%Y-%m-%dT%H:%M:%SZ", deps.GMTime())
	files, err := engineHashFiles(deps, target)
	if err != nil {
		return fail(err)
	}
	manifest := pyjson.NewObjectFrom(
		pyjson.F("schema", InstallSchema),
		pyjson.F("version", pyStr(bundleMeta, "version")),
		pyjson.F("installed_at", installedAt),
		pyjson.F("root", target),
		pyjson.F("engine_dir", engineTarget),
		pyjson.F("runtime", runtimeExe),
		// `runtime_managed_by_uv` **就是 `from_uv`**（参考实现 `installer.py:245`：
		// `"runtime_managed_by_uv": bool(from_uv)`）—— 第十二批 V 轨之前这一格写死 `false`，
		// 因为那条路整个是"未迁移"；现在落地了，它必须如实反映**这份运行时是不是 uv 管的**
		// （更新器与卸载会按它决定要不要动 uv 的托管目录）。
		pyjson.F("runtime_managed_by_uv", opts.FromUV),
		pyjson.F("bundle_tree_sha256", pyStr(bundleMeta, "tree_sha256")),
		pyjson.F("data_dir", EngineDataRoot(deps)),
		pyjson.F("launcher", launcher),
		pyjson.F("files", files),
	)
	fileCount := files.Len()
	manifest.Set("file_count", fileCount)
	sizeBytes, err := engineTotalSize(deps, target)
	if err != nil {
		return fail(err)
	}
	manifest.Set("size_bytes", sizeBytes)
	if goForm {
		// **形态标记**（只在 Go 形态下出现）：自检按它决定"怎么跑那个 runtime"
		// —— Python 形态是解释器（`-m deployfix`），Go 形态就是引擎本体（直接跑它）。
		// 追加在末尾 ⇒ **Python 形态那份清单一个字节都没变**（键序是契约）。
		manifest.Set("runtime_kind", RuntimeKindGo)
	}

	manifestText, err := pyjson.Indent(manifest, "  ")
	if err != nil {
		return fail(err)
	}
	if err := deps.FS.WriteText(joinPath(target, ManifestName), manifestText); err != nil {
		return fail(err)
	}

	if opts.Verify {
		ok, output := EngineVerifyInstall(deps, target, 120)
		mark := "✓ 安装自检通过："
		if !ok {
			mark = "✗ 安装自检失败："
		}
		say(mark + output)
		if !ok {
			return fail(&InstallError{Msg: "安装后自检失败，已回滚：" + output})
		}
	}
	say(fmt.Sprintf("✓ 已安装到 %s（%d 个文件，%.1f MB）", target, fileCount,
		float64(sizeBytes)/1048576))
	return manifest, nil
}

// extractBundle 复刻 `_extract_bundle`：把分发包（zip 或目录）铺到 `engine/` 下，
// 返回 `bundle.json`。
//
// zip 那条路**手工补权限位**（Python 的 `extractall` 不还原 Unix 权限，v0.14.3 踩过），
// 所以这里按 `external_attr` 自己 chmod。
func extractBundle(deps Deps, bundle string, engineTarget string, created *[]string, say func(string)) (*pyjson.Object, error) {
	if deps.FS.IsDir(bundle) {
		for _, item := range rglobSorted(deps, bundle, "*") {
			if !deps.FS.IsFile(item) {
				continue
			}
			rel := relativeTo(item, bundle)
			dest := joinPath(engineTarget, rel)
			if err := deps.FS.MkdirAll(parentOf(dest)); err != nil {
				return nil, err
			}
			if err := deps.FS.CopyFile(item, dest); err != nil {
				return nil, err
			}
			*created = append(*created, dest)
		}
	} else {
		entries, err := deps.ZIP.Infolist(bundle)
		if err != nil {
			return nil, err
		}
		for _, info := range entries {
			if info.IsDir {
				continue
			}
			if zipPathIllegal(info.Filename) {
				return nil, &InstallError{Msg: "分发包里有非法路径：" + info.Filename}
			}
			rel := posix(info.Filename)
			dest := joinPath(engineTarget, rel)
			if err := deps.FS.MkdirAll(parentOf(dest)); err != nil {
				return nil, err
			}
			data, readErr := deps.ZIP.Read(bundle, info.Filename)
			if readErr != nil {
				return nil, readErr
			}
			if err := deps.FS.WriteStream(dest, data); err != nil {
				return nil, err
			}
			mode := (info.ExternalAttr >> 16) & 0o777
			if mode != 0 {
				if err := deps.FS.Chmod(dest, mode); err != nil {
					return nil, err
				}
			}
			*created = append(*created, dest)
		}
	}
	metaFile := joinPath(engineTarget, BundleManifest)
	if !deps.FS.IsFile(metaFile) {
		return nil, &InstallError{Msg: "分发包里缺少 " + BundleManifest +
			"（不是 deployfix.packaging 产出的包？）"}
	}
	text, err := deps.FS.ReadText(metaFile)
	if err != nil {
		return nil, &InstallError{Msg: BundleManifest + " 解析失败：" + deps.ErrorType(err) + ": " + err.Error()}
	}
	meta, decodeErr := pyjson.DecodeObject([]byte(text))
	if decodeErr != nil {
		return nil, &InstallError{Msg: BundleManifest + " 解析失败：" + decodeErr.Error()}
	}
	return meta, nil
}

// engineWriteLauncher 复刻 `_write_launcher`（Windows 走 `.cmd` + CRLF，POSIX 走 `deployfix` + 0755）。
//
// `goForm` 决定正文用哪一份模板：Go 形态那份二进制叫 `DeployFix[.exe]`（**必须** ——
// `engine stop` 的 pid 复用防护要求 cmdline 里含 `deployfix`，见 `texts.go` 的说明），
// 所以参考实现那两份写死 `engine/engine` 的模板在这里不适用。
func engineWriteLauncher(deps Deps, root string, runtimeExe string, goForm bool) (string, error) {
	if isWindowsPlatform(deps) {
		text := EngineLauncherCMD(runtimeExe)
		if goForm {
			text = EngineLauncherCMDGo()
		}
		path := joinPath(root, "DeployFix.cmd")
		if err := deps.FS.WriteText(path, crlf(text)); err != nil {
			return "", err
		}
		return path, nil
	}
	text := EngineLauncherSH(runtimeExe)
	if goForm {
		text = EngineLauncherSHGo()
	}
	path := joinPath(root, "deployfix")
	if err := deps.FS.WriteText(path, text); err != nil {
		return "", err
	}
	if err := deps.FS.Chmod(path, 0o755); err != nil {
		return "", err
	}
	return path, nil
}

// engineIterFiles 复刻 `_iter_files`：**逐个**产出（生成器 —— `is_file` 与后续动作交错记账）。
func engineIterFiles(deps Deps, root string, each func(path string) error) error {
	for _, item := range rglobSorted(deps, root, "*") {
		if !deps.FS.IsFile(item) {
			continue
		}
		if err := each(item); err != nil {
			return err
		}
	}
	return nil
}

// engineHashFiles 复刻 `_hash_files`：相对路径 → sha256（跳过清单自身）。
//
// 记账次序是契约：`is_file` 与 `read_bytes` **逐文件交错**（参考实现走的是生成器）。
func engineHashFiles(deps Deps, root string) (*pyjson.Object, error) {
	out := pyjson.NewObject()
	err := engineIterFiles(deps, root, func(item string) error {
		if baseNameOf(item) == ManifestName {
			return nil
		}
		data, readErr := deps.FS.ReadBytes(item)
		if readErr != nil {
			return readErr
		}
		out.Set(relativeTo(item, root), sha256Hex(data))
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// engineTotalSize 复刻 `sum(p.stat().st_size for p in _iter_files(root))`
// （`is_file` 与 `stat` **逐文件交错**）。
func engineTotalSize(deps Deps, root string) (int64, error) {
	total := int64(0)
	err := engineIterFiles(deps, root, func(item string) error {
		size, ok := deps.FS.StatSize(item)
		if !ok {
			return nil
		}
		total += size
		return nil
	})
	if err != nil {
		return 0, err
	}
	return total, nil
}

// ── 校验 / 状态 / 卸载 ─────────────────────────────────────────────────────

// EngineVerifyInstall 复刻 `verify_install`：用安装后的运行时在**干净环境**跑
// `engine version`（安装是否真的可用）。
func EngineVerifyInstall(deps Deps, root string, timeout int) (bool, string) {
	// 闸门关着时**进门第一步**如实回"未执行"（不是"自检无法执行：…"那个
	// "试过了但失败"的形状 —— 自检要起子进程，关着时一个进程都不起）。
	if GateClosedSubprocess(deps.GateEnv) {
		return false, GateClosedError{Env: EnvAllowSubprocess, What: "安装后自检"}.Error()
	}
	target := expandUserFor(deps, root)
	manifest := EngineReadManifest(deps, target)
	if manifest == nil {
		return false, target + " 不是本安装器装的（没有 " + ManifestName + "）"
	}
	runtimeExe := pyStr(manifest, "runtime")
	if runtimeExe == "" || !deps.FS.Exists(runtimeExe) {
		return false, "运行时不存在：" + runtimeExe + "（可能被删了；重装或用 --runtime 指定）"
	}
	engine := joinPath(target, EngineDir)
	dataDir := pyStr(manifest, "data_dir")
	if dataDir == "" {
		dataDir = EngineDataRoot(deps)
	}
	// **干净环境**是判据的一部分：刻意不带 VIRTUAL_ENV / PYTHONHOME。
	env := []string{
		"PATH=" + envOr(deps.Environ("PATH"), "/usr/bin:/bin"),
		"PYTHONPATH=" + joinPath(engine, "app") + osPathSep(deps.OSName()) +
			joinPath(engine, "site-packages"),
		"PYTHONNOUSERSITE=1",
		"PYTHONDONTWRITEBYTECODE=1",
		"HOME=" + envOr(deps.Environ("HOME"), "/tmp"),
		"DEPLOYFIX_HOME=" + dataDir,
	}
	// **怎么跑那个 `runtime` 由形态决定**：Python 形态那一格是**解释器**（跑 `-m deployfix`），
	// Go 形态那一格就是**引擎本体**（单文件，直接跑它的 `version`）。`PYTHONPATH` 那两行
	// 对 Go 二进制是无害的多余环境（它不看），所以两条路共用同一份"干净环境"。
	argv := []string{runtimeExe, "-m", "deployfix", "version"}
	if pyStr(manifest, "runtime_kind") == RuntimeKindGo {
		argv = []string{runtimeExe, "version"}
	}
	proc, err := deps.Run(argv, RunOptions{TimeoutSeconds: timeout, Env: env})
	if err != nil {
		return false, "自检无法执行：" + deps.ErrorType(err) + ": " + err.Error()
	}
	if proc == nil {
		return false, "自检无法执行：OSError: 空结果"
	}
	output := strings.TrimSpace(proc.Stdout + proc.Stderr)
	return proc.Code == 0 && strings.Contains(output, "DeployFix"), output
}

// EngineReadManifest 复刻 `installer.read_manifest`：读 `<root>/install.json`。
//
// **与客户端那份的差异是契约**：engine 用 `encoding="utf-8"` ——
// 带 BOM 的清单在这里**解析失败**（回 nil），而客户端那份用 `utf-8-sig` 容忍 BOM
// （v0.56.43 真机踩到的就是客户端那一侧）。金标各有一条用例冻它。
func EngineReadManifest(deps Deps, root string) *pyjson.Object {
	path := joinPath(expandUserFor(deps, root), ManifestName)
	if !deps.FS.IsFile(path) {
		return nil
	}
	text, err := deps.FS.ReadText(path)
	if err != nil {
		return nil
	}
	obj, decodeErr := pyjson.DecodeObject([]byte(text))
	if decodeErr != nil {
		return nil
	}
	return obj
}

// EngineStatus 复刻 `installer.status`：装了没、完整不完整、运行时在不在。
func EngineStatus(deps Deps, root string) *pyjson.Object {
	target := ""
	if root != "" {
		target = expandUserFor(deps, root)
	} else {
		target = EngineDefaultRoot(deps, "")
	}
	manifest := EngineReadManifest(deps, target)
	if manifest == nil {
		return pyjson.NewObjectFrom(
			pyjson.F("installed", false),
			pyjson.F("root", target),
		)
	}
	missing := []string{}
	changed := []string{}
	files := objOf(mustGet(manifest, "files"))
	if files != nil {
		for _, field := range files.Fields() {
			item := joinPath(target, field.Key)
			if !deps.FS.IsFile(item) {
				missing = append(missing, field.Key)
				continue
			}
			data, err := deps.FS.ReadBytes(item)
			if err != nil || sha256Hex(data) != pyStrOf(field.Value) {
				changed = append(changed, field.Key)
			}
		}
	}
	runtimeExe := pyStr(manifest, "runtime")
	return pyjson.NewObjectFrom(
		pyjson.F("installed", true),
		pyjson.F("root", target),
		pyjson.F("version", mustGet(manifest, "version")),
		pyjson.F("installed_at", mustGet(manifest, "installed_at")),
		pyjson.F("runtime", runtimeExe),
		pyjson.F("runtime_ok", runtimeExe != "" && deps.FS.Exists(runtimeExe)),
		pyjson.F("file_count", mustGet(manifest, "file_count")),
		pyjson.F("missing", pyjson.AsList(headStrings(missing, 10))),
		pyjson.F("changed", pyjson.AsList(headStrings(changed, 10))),
		pyjson.F("healthy", len(missing) == 0),
		pyjson.F("data_dir", mustGet(manifest, "data_dir")),
	)
}

// EngineUninstallOptions 是 `uninstall(...)` 的入参。
type EngineUninstallOptions struct {
	Root  string
	Purge bool
	Force bool
	Say   func(string)
}

// EngineUninstall 复刻 `installer.uninstall`：删安装目录（按清单核对，用户改过的文件
// 默认保留并告警）；`purge=true` 才删数据目录。
func EngineUninstall(deps Deps, opts EngineUninstallOptions) (*pyjson.Object, error) {
	say := opts.Say
	if say == nil {
		say = func(string) {}
	}
	target := ""
	if opts.Root != "" {
		target = expandUserFor(deps, opts.Root)
	} else {
		target = EngineDefaultRoot(deps, "")
	}
	manifest := EngineReadManifest(deps, target)
	result := pyjson.NewObjectFrom(
		pyjson.F("root", target),
		pyjson.F("removed", false),
		pyjson.F("kept", []any{}),
		pyjson.F("purged", false),
	)
	if !deps.FS.Exists(target) {
		say(target + " 不存在（已经是卸载状态）")
		return result, nil
	}
	if manifest == nil && !opts.Force {
		return nil, &InstallError{Msg: target + " 里没有 " + ManifestName +
			"，看起来不是本安装器装的；确认要删请加 --force"}
	}
	if manifest != nil {
		changed := []string{}
		files := objOf(mustGet(manifest, "files"))
		if files != nil {
			for _, field := range files.Fields() {
				item := joinPath(target, field.Key)
				if !deps.FS.IsFile(item) {
					continue
				}
				data, err := deps.FS.ReadBytes(item)
				if err == nil && sha256Hex(data) != pyStrOf(field.Value) {
					changed = append(changed, field.Key)
				}
			}
		}
		if len(changed) > 0 {
			result.Set("kept", pyjson.AsList(headStrings(changed, 10)))
			say(fmt.Sprintf("⚠ 有 %d 个文件被改过（不是你装的原始内容）：%s…",
				len(changed), pyListRepr(headStrings(changed, 3))))
			if !opts.Force {
				return nil, &InstallError{Msg: "检测到被修改的文件：确认要一起删就加 --force"}
			}
		}
	}
	if opts.Purge {
		data := pyStr(manifest, "data_dir")
		if data == "" {
			data = EngineDataRoot(deps)
		}
		if deps.FS.Exists(data) {
			// 同样不许删系统目录。
			if err := engineCheckRootAllowed(deps, data); err != nil {
				return nil, err
			}
			if err := deps.FS.RemoveAll(data); err != nil {
				return nil, err
			}
			result.Set("purged", true)
			say("✓ 已删除数据目录 " + data)
		}
	}
	if err := deps.FS.RemoveAll(target); err != nil {
		return nil, err
	}
	result.Set("removed", true)
	say("✓ 已卸载（" + target + "）")
	return result, nil
}
