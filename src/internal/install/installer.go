package install

import (
	"fmt"
	"strings"

	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/pytext"
)

const (
	// InstallSchema 是 `install.json` 的 schema 号（两个安装器共用 1）。
	InstallSchema    = 1
	ManifestName     = "install.json"
	EngineBundleName = "engine.zip"
	// BundleManifest 是引擎分发包里的清单名（`packaging.build_bundle` 产出）。
	BundleManifest = "bundle.json"
	// EngineDir 是引擎被铺开的子目录名（`<root>/engine/`）。
	EngineDir = "engine"
	// RuntimeDir 是引擎运行时的子目录名（`packaging.bundle` 的自检用到的 PYTHONPATH 那一半）。
	RuntimeDir = "runtime"
)

var EngineForbiddenRoots = []string{
	"/usr", "/opt", "/etc", "/var", "/bin", "/sbin", "/lib", "/boot", "/System", "/Library",
}

type InstallError struct{ Msg string }

func (e *InstallError) Error() string { return e.Msg }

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

type InstallPlan struct {
	Root    string
	Bundle  string
	Runtime string
	DryRun  bool
	Steps   []string
}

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

func platformOr(deps Deps, platformName string) string {
	if platformName != "" {
		return platformName
	}
	return deps.Platform()
}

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

func FindRuntime(deps Deps, explicit string) (string, error) {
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
	majorNumber, majorOK := parseDigits(major)
	minorNumber, minorOK := parseDigits(minor)
	if !majorOK || !minorOK {
		return false
	}
	return majorNumber > 3 || (majorNumber == 3 && minorNumber >= 10)
}

func ProvisionRuntimeWithUV(deps Deps, root string, say func(string)) (string, error) {
	if say == nil {
		say = func(string) {}
	}
	if GateClosedSubprocess(deps.GateEnv) {
		return "", GateClosedError{Env: EnvAllowSubprocess, What: "uv 自举运行时"}
	}
	_ = root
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
	if found != "" {
		runtime = lastStrippedLine(found)
	}
	if code != 0 || runtime == "" || !runtimeOK(deps, runtime, 20) {
		return "", &InstallError{Msg: "uv 报告的解释器不可用：" + pyStrRepr(runtime)}
	}
	say("运行时就绪：" + runtime)
	return runtime, nil
}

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
	form, known := bundleFormOf(deps, bundlePath)
	if known && form.IsGo() {
		entry := BundleEntryFor(form, deps.PlatformKey())
		if entry == "" {
			return nil, &InstallError{Msg: "这个 Go 引擎包里没有 " + deps.PlatformKey() +
				" 的二进制（它带的是 " + strings.Join(bundlePlatformKeys(form), "、") +
				"）：请在目标平台上跑构建脚本，或用 Python 形态的引擎包"}
		}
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

	form, known := bundleFormOf(deps, plan.Bundle)
	goForm := known && form.IsGo()
	runtimeExe := plan.Runtime
	if opts.FromUV {
		if goForm {
			return nil, &InstallError{Msg: "这个分发包是 Go 单文件引擎包（" + BundleManifest +
				" 的 runtime=" + GoBundleRuntime + "）：它自带引擎，不需要 --from-uv" +
				"（那条路是给 Python 包自举 CPython 的）"}
		}
		provisioned, provisionErr := ProvisionRuntimeWithUV(deps, target, say)
		if provisionErr != nil {
			return nil, provisionErr
		}
		runtimeExe = provisioned
	}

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
		runtimeExe = GoEngineExe(deps, engineTarget, form)
		if runtimeExe == "" {
			return fail(&InstallError{Msg: "Go 引擎包里没找到 " + deps.PlatformKey() +
				" 的可执行文件（包里带的是 " + strings.Join(bundlePlatformKeys(form), "、") + "）"})
		}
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

func EngineVerifyInstall(deps Deps, root string, timeout int) (bool, string) {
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
	env := []string{
		"PATH=" + envOr(deps.Environ("PATH"), "/usr/bin:/bin"),
		"PYTHONPATH=" + joinPath(engine, "app") + osPathSep(deps.OSName()) +
			joinPath(engine, "site-packages"),
		"PYTHONNOUSERSITE=1",
		"PYTHONDONTWRITEBYTECODE=1",
		"HOME=" + envOr(deps.Environ("HOME"), "/tmp"),
		"DEPLOYFIX_HOME=" + dataDir,
	}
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
