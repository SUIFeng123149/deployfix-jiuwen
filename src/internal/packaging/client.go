package packaging

import (
	"fmt"
	"os"
	"sort"
	"strings"

	"deployfix/src/internal/artifacts"
	"deployfix/src/internal/hostpath"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/pytext"
)

const (
	// ClientSpecName spec 文件名。
	ClientSpecName = "client.spec"
	// ClientManifestName 客户端清单文件名。
	ClientManifestName = "client-bundle.json"
	// ClientManifestSchema 清单 schema 号。
	ClientManifestSchema = 1
	// ClientDefaultName 可执行文件名（Windows 上自动加 `.exe`）。
	ClientDefaultName = "DeployFix"
)

var ClientAssetRoots = []string{"intake/templates", "services", "web/static"}

// ClientHiddenImports 源码内动态导入、PyInstaller 静态分析看不到的模块。
var ClientHiddenImports = []string{
	"deployfix.client", // 无参数入口才 import（PyInstaller 看不到这条路径）
	"deployfix.setup_wizard",
	"deployfix.diagnostics",
	"deployfix.installer",
	"deployfix.remote",
	"deployfix.agent_stdio",
	"deployfix.packaging",
	"uvicorn.logging",
	"uvicorn.loops.auto",
	"uvicorn.protocols.http.auto",
	"uvicorn.protocols.websockets.auto",
	"uvicorn.lifespan.on",
}

// ClientExtraHiddenImports `client=True` 时额外收的 GUI 依赖（tkinter 的目录选择器）。
var ClientExtraHiddenImports = []string{
	"tkinter", "tkinter.filedialog", "tkinter.constants",
	"tkinter.messagebox", "tkinter.ttk",
}

// ── 原语接口 ────────────────────────────────────────────────────────────────

// ClientFS 是这一层的文件系统原语（读 + 写）。
type ClientFS interface {
	IsFile(path string) bool
	IsDir(path string) bool
	Exists(path string) bool
	Stat(path string) (FileStat, error)
	ReadText(path string) (string, error)
	Rglob(base string, pattern string) []string
	Glob(base string, pattern string) []string
	Resolve(path string) string
	Access(path string, mode int) bool
	MkdirAll(path string) error
	WriteText(path string, text string) error
}

type WhichFunc func(name string) string

// ClientClock 对应 `time.gmtime()` + `time.strftime("%Y-%m-%dT%H:%M:%SZ", …)`。
type ClientClock interface {
	// NowStamp 是清单里的 `created_at`（UTC，秒精度）。
	NowStamp() string
}

// ClientZipBundleFunc 对应 `deployfix.packaging.zip_bundle(src, dst)`。
type ClientZipBundleFunc func(src string, dst string) (string, error)

type ClientDeps struct {
	FS ClientFS
	// Shutil 对应 `shutil.which`。
	Shutil WhichFunc
	// Run 对应 `subprocess.run`（PyInstaller 探测 / 构建 / 产物冒烟三条）。
	Run RunFunc
	// EnvironAll 对应 `dict(os.environ)`（冒烟与构建都把它整份交给子进程）。
	EnvironAll func() map[string]string
	// Executable 对应 `sys.executable`（`find_pyinstaller` 的缺省解释器）。
	Executable func() string
	ModuleFile func() string
	// Cwd 对应 `Path.cwd()`（zip 缺省落点那条路）。
	Cwd func() string
	// Clock 对应 `time.gmtime` + `time.strftime`（清单的 `created_at`）。
	Clock ClientClock
	// Version 对应 `deployfix.__version__`。
	Version func() string
	// Platform 返回 `platform.system()` / `platform.machine()`（产物平台只认构建机）。
	Platform func() (string, string)
	// OSName 对应 `os.name`（只用来选 `.ico` / `.png`）。
	OSName func() string
	// ZipBundle 对应 `deployfix.packaging.zip_bundle`。
	ZipBundle ClientZipBundleFunc
	// GateEnv 读闸门。
	GateEnv func(string) string
}

// ClientInjectionPointCount 是客户端产物面的注入点个数。
func ClientInjectionPointCount() int { return 13 }

// Require 逐个点名缺的注入点（缺 `FS` 会把"没资产"当成"资产为空"、缺 `Run` 会把
// "没构建"伪装成"构建成功"）。
func (d ClientDeps) Require() {
	missing := []string{}
	check := func(name string, present bool) {
		if !present {
			missing = append(missing, name)
		}
	}
	check("FS", d.FS != nil)
	check("Shutil", d.Shutil != nil)
	check("Run", d.Run != nil)
	check("EnvironAll", d.EnvironAll != nil)
	check("Executable", d.Executable != nil)
	check("ModuleFile", d.ModuleFile != nil)
	check("Cwd", d.Cwd != nil)
	check("Clock", d.Clock != nil)
	check("Version", d.Version != nil)
	check("Platform", d.Platform != nil)
	check("OSName", d.OSName != nil)
	check("ZipBundle", d.ZipBundle != nil)
	check("GateEnv", d.GateEnv != nil)
	if len(missing) > 0 {
		panic("packaging: 客户端产物面缺少注入点 " + strings.Join(missing, "、") +
			"（缺一个都会给出「看着像成功」的假结论，见 docs/go-architecture.md §10.4 第 33/43 条）")
	}
}

// ── 资产发现（单一事实来源：源码树）────────────────────────────────────────

func (d ClientDeps) TreeAssets(srcDir string) ([]string, error) {
	root := hostpath.Str(srcDir)
	if !d.FS.IsDir(root) {
		return nil, fmt.Errorf("源码目录不存在：%s", root)
	}
	items := append([]string{}, d.FS.Rglob(root, "*")...)
	sort.Strings(items)
	picked := []string{}
	for _, item := range items {
		if !d.FS.IsFile(item) {
			continue
		}
		rel := hostpath.RelativeTo(item, root)
		if pathPartContains(rel, "__pycache__") || pathSuffix(item) == ".py" {
			continue
		}
		picked = append(picked, rel)
	}
	return picked, nil
}

func pathPartContains(path string, want string) bool {
	for _, part := range strings.FieldsFunc(hostpath.Str(path), func(r rune) bool {
		return os.IsPathSeparator(uint8(r))
	}) {
		if part == want {
			return true
		}
	}
	return false
}

func HiddenImports(client bool) []string {
	names := append([]string{}, ClientHiddenImports...)
	if client {
		return append(names, ClientExtraHiddenImports...)
	}
	out := make([]string, 0, len(names))
	for _, name := range names {
		if strings.HasPrefix(name, "pywebview") {
			continue
		}
		out = append(out, name)
	}
	return out
}

// ── spec 生成（纯函数：可单测，不用跑构建）─────────────────────────────────

// RenderSpecOptions 是 `render_spec(...)` 的参数。
type RenderSpecOptions struct {
	SrcDir  string
	Name    string
	Client  bool
	Console bool
	Icon    string
}

func (d ClientDeps) RenderSpec(opts RenderSpecOptions) (string, error) {
	root := hostpath.Str(d.FS.Resolve(opts.SrcDir))
	name := opts.Name
	if name == "" {
		name = ClientDefaultName
	}
	entry := hostpath.Concat(root, "__main__.py")
	if !d.FS.IsFile(entry) {
		return "", fmt.Errorf("入口不存在：%s", entry)
	}
	assets, err := d.TreeAssets(root)
	if err != nil {
		return "", err
	}
	srcParent := hostpath.Parent(root)

	lines := []string{
		"# -*- mode: python ; coding: utf-8 -*-",
		"# 由 deployfix.client_packaging 生成 —— 不要手改（改生成器再重新 build）。",
		"",
		"from PyInstaller.utils.hooks import collect_all, collect_submodules",
		"",
		"# 路径：入口与资产一律**绝对路径**。实测踩坑：spec 里的相对路径按 **spec 所在目录**",
		"# 解析（不是仓库根、也不是 CWD），结果去 <仓库根>/deployfix/… 找文件而报 Unable to find。",
		"",
		"# 数据文件：由源码树遍历得出（新增模板/静态页会自动进包）",
		"datas = [",
	}
	for _, asset := range assets {
		// 资产路径统一用 POSIX 分隔符（PyInstaller 在 Windows 上也吃 `/`；反斜杠会被当转义）
		lines = append(lines, "    (r'"+hostpath.AsPosix(hostpath.Concat(root, asset))+"', 'deployfix/"+
			hostpath.AsPosix(hostpath.Parent(asset))+"'),")
	}
	lines = append(lines, "]")
	lines = append(lines, "hiddenimports = collect_submodules('deployfix')")
	lines = append(lines, "hiddenimports += [")
	for _, hidden := range HiddenImports(opts.Client) {
		lines = append(lines, "    '"+hidden+"',")
	}
	lines = append(lines, "]")
	lines = append(lines, "binaries = []")
	if opts.Client {
		lines = append(lines,
			"",
			"# pywebview/PIL/pystray 的隐藏模块与数据（Windows 上是 WebView2 后端）",
			"for pkg in ('webview', 'pystray', 'PIL'):",
			"    try:",
			"        d, b, h = collect_all(pkg)",
			"    except Exception:            # 没装（如无 GUI 的构建机）→ 壳自己降级到浏览器",
			"        continue",
			"    datas += d",
			"    binaries += b",
			"    hiddenimports += h",
		)
	}
	iconArg := ""
	if opts.Icon != "" {
		iconArg = "icon=r'" + opts.Icon + "',"
	}
	excludes := "['pytest', 'unittest', 'pydoc_data']"
	if !opts.Client {
		excludes = "['tkinter', 'pytest', 'unittest', 'pydoc_data']"
	}
	lines = append(lines,
		"",
		"a = Analysis(",
		"    [r'"+entry+"'],",
		"    pathex=[r'"+root+"', r'"+srcParent+"'],",
		"    binaries=binaries,",
		"    datas=datas,",
		"    hiddenimports=hiddenimports,",
		"    excludes="+excludes+",",
		")",
		"pyz = PYZ(a.pure)",
		"# onedir 的官方写法：EXE 只带脚本（exclude_binaries=True），依赖与数据交给 COLLECT。",
		"# 踩坑：把 a.binaries/a.datas 塞进 EXE 会产出**单文件**（73MB，每次启动都要解压一遍）。",
		"exe = EXE(",
		"    pyz,",
		"    a.scripts,",
		"    [],",
		"    exclude_binaries=True,",
		"    name='"+name+"',",
		"    console="+pyBool(opts.Console)+",",
		"    upx=False,",
		"    debug=False,",
		"    bootloader_ignore_signals=False,",
		"    disable_windowed_traceback=False,",
		"    argv_emulation=False,",
		"    "+iconArg,
		")",
		"coll = COLLECT(",
		"    exe,",
		"    a.binaries,",
		"    a.datas,",
		"    strip=False,",
		"    upx=False,",
		"    name='"+name+"',",
		")",
	)
	return strings.Join(lines, "\n") + "\n", nil
}

func pyBool(value bool) string {
	if value {
		return "True"
	}
	return "False"
}

// ── 构建 ───────────────────────────────────────────────────────────────────

func (d ClientDeps) FindPyInstaller(pythonExe string) ([]string, bool) {
	exe := pythonExe
	if exe == "" {
		exe = d.Executable()
	}
	seconds := 60
	result, err := d.Run([]string{exe, "-c", "import PyInstaller; print(PyInstaller.__version__)"},
		RunOptions{TimeoutSeconds: &seconds})
	if err == nil && result != nil && result.Code == 0 {
		return []string{exe, "-m", "PyInstaller"}, true
	}
	if which := d.Shutil("pyinstaller"); which != "" {
		return []string{which}, true
	}
	return nil, false
}

func (d ClientDeps) DefaultIcon(name string) string {
	if name == "" {
		name = ClientDefaultName
	}
	repo := pathNthParent(hostpath.Str(d.FS.Resolve(d.ModuleFile())), 2)
	assets := hostpath.Concat(repo, "assets")
	lower := strings.ToLower(name)
	candidates := []string{hostpath.Concat(assets, lower+".png")}
	if d.OSName() == "nt" {
		candidates = []string{hostpath.Concat(assets, lower+".ico"), candidates[0]}
	}
	for _, candidate := range candidates {
		if d.FS.IsFile(candidate) {
			return candidate
		}
	}
	return ""
}

func pathNthParent(path string, n int) string {
	parents := hostpath.Parents(path)
	if n < len(parents) {
		return parents[n]
	}
	return path
}

// ClientBuildOptions 是 `build_client(...)` 的参数。
type ClientBuildOptions struct {
	OutDir    string
	SrcDir    string
	Name      string
	Client    bool
	Console   bool
	Clean     bool
	Smoke     bool
	Live      bool
	Timeout   int
	PythonExe string
	Icon      string
}

// SmokeCheck 是一次产物冒烟（`result.smoke` 里的一条）。
type SmokeCheck struct {
	Cmd    string
	Passed bool
	Output string
}

// ClientBuildResult 一次构建的事实（给 CLI / 测试 / 文档用，别只靠 print）。
type ClientBuildResult struct {
	OutDir    string
	Exe       string
	Platform  string
	Version   string
	FileCount int
	SizeBytes int64
	DataFiles int
	Smoke     []SmokeCheck
}

func (r *ClientBuildResult) OK() bool {
	if len(r.Smoke) == 0 {
		return false
	}
	for _, check := range r.Smoke {
		if !check.Passed {
			return false
		}
	}
	return true
}

func (r *ClientBuildResult) ToDict(clock ClientClock) *pyjson.Object {
	smoke := make([]any, 0, len(r.Smoke))
	for _, check := range r.Smoke {
		smoke = append(smoke, pyjson.NewObjectFrom(
			pyjson.F("cmd", check.Cmd),
			pyjson.F("passed", check.Passed),
			pyjson.F("output", check.Output),
		))
	}
	return pyjson.NewObjectFrom(
		pyjson.F("schema", ClientManifestSchema),
		pyjson.F("version", r.Version),
		pyjson.F("platform", r.Platform),
		pyjson.F("exe", hostpath.Name(r.Exe)),
		pyjson.F("file_count", r.FileCount),
		pyjson.F("size_bytes", r.SizeBytes),
		pyjson.F("data_files", r.DataFiles),
		pyjson.F("smoke", smoke),
		pyjson.F("ok", r.OK()),
		pyjson.F("created_at", clock.NowStamp()),
	)
}

func (d ClientDeps) BuildClient(opts ClientBuildOptions) (*ClientBuildResult, error) {
	if GateClosedSubprocess(d.GateEnv) {
		return nil, ErrSubprocessGateClosed
	}
	if GateClosedWrite(d.GateEnv) {
		return nil, ErrWriteGateClosed
	}
	name := opts.Name
	if name == "" {
		name = ClientDefaultName
	}
	repo := pathNthParent(hostpath.Str(d.FS.Resolve(d.ModuleFile())), 2)
	source := opts.SrcDir
	if source == "" {
		source = hostpath.Concat(hostpath.Concat(repo, "src"), "deployfix")
	}
	out := hostpath.Str(hostpath.ExpandUser(opts.OutDir, d.homeDir()))
	out = hostpath.Str(d.FS.Resolve(out))
	work := hostpath.Concat(out, "build")
	dist := hostpath.Concat(out, "dist")
	icon := opts.Icon
	if icon == "" {
		icon = d.DefaultIcon(name)
	}
	timeout := opts.Timeout
	if timeout == 0 {
		timeout = 1800
	}
	pyinstaller, found := d.FindPyInstaller(opts.PythonExe)
	if !found {
		return nil, fmt.Errorf("找不到 PyInstaller：" +
			"`uv sync --group dev`（或 pip install pyinstaller）")
	}
	if err := d.FS.MkdirAll(out); err != nil {
		return nil, err
	}
	spec, err := d.RenderSpec(RenderSpecOptions{SrcDir: source, Name: name,
		Client: opts.Client, Console: opts.Console, Icon: icon})
	if err != nil {
		return nil, err
	}
	if err := d.FS.WriteText(hostpath.Concat(out, ClientSpecName), spec); err != nil {
		return nil, err
	}

	argv := append([]string{}, pyinstaller...)
	argv = append(argv, hostpath.Concat(out, ClientSpecName), "--distpath", dist,
		"--workpath", work, "--noconfirm")
	if opts.Clean {
		argv = append(argv, "--clean")
	}
	env := d.environMap()
	if _, present := env["PYTHONHASHSEED"]; !present {
		env["PYTHONHASHSEED"] = "0"
	}
	seconds := timeout
	proc, err := d.Run(argv, RunOptions{TimeoutSeconds: &seconds, Env: env})
	if err != nil {
		return nil, err
	}
	if proc == nil || proc.Code != 0 {
		code := 0
		stdout, stderr := "", ""
		if proc != nil {
			code, stdout, stderr = proc.Code, proc.Stdout, proc.Stderr
		}
		tail := lastLines(strings.TrimSpace(stdout+stderr), 25)
		return nil, fmt.Errorf("PyInstaller 构建失败（退出码 %d）：\n%s", code, tail)
	}

	exe, found := d.FindExe(hostpath.Concat(dist, name), name)
	if !found {
		return nil, fmt.Errorf("构建完成但没找到可执行文件：%s", hostpath.Concat(dist, name))
	}
	assets, err := d.TreeAssets(source)
	if err != nil {
		return nil, err
	}
	result := &ClientBuildResult{OutDir: out, Exe: exe, Platform: d.PlatformKey(),
		Version: d.Version(), DataFiles: len(assets)}
	count, size := d.TreeStats(hostpath.Parent(exe))
	result.FileCount, result.SizeBytes = count, size
	if opts.Smoke {
		smokeTimeout := timeout
		if smokeTimeout > 600 {
			smokeTimeout = 600
		}
		result.Smoke = d.SmokeTest(exe, smokeTimeout, opts.Live, "")
		if !result.OK() {
			failed := []string{}
			detail := []string{}
			for _, check := range result.Smoke {
				if !check.Passed {
					failed = append(failed, check.Cmd)
				}
				detail = append(detail, "["+check.Cmd+"] "+check.Output)
			}
			return nil, fmt.Errorf("产物冒烟失败（%s）：\n%s", strings.Join(failed, "；"),
				strings.Join(detail, "\n"))
		}
	}
	manifest, err := pyjson.Indent(result.ToDict(d.Clock), "  ")
	if err != nil {
		return nil, err
	}
	if err := d.FS.WriteText(hostpath.Concat(out, ClientManifestName), manifest); err != nil {
		return nil, err
	}
	return result, nil
}

// homeDir 是 `Path.expanduser()` 用的家目录（这一层只用来展开 `--out ~/…`）。
func (d ClientDeps) homeDir() string {
	environ := d.EnvironAll()
	if home := environ["HOME"]; home != "" {
		return home
	}
	if profile := environ["USERPROFILE"]; profile != "" {
		return profile
	}
	return ""
}

func (d ClientDeps) environMap() map[string]string {
	out := map[string]string{}
	for key, value := range d.EnvironAll() {
		out[key] = value
	}
	return out
}

func lastLines(text string, limit int) string {
	if text == "" {
		return ""
	}
	lines := pySplitLines(text)
	if len(lines) > limit {
		lines = lines[len(lines)-limit:]
	}
	return strings.Join(lines, "\n")
}

func (d ClientDeps) PlatformKey() string {
	system, machine := d.Platform()
	return artifacts.PlatformKey(system, machine)
}

// FindExe onedir 里的可执行文件：`dist/<name>/<name>[.exe]`（PyInstaller 6 的布局）。
func (d ClientDeps) FindExe(distDir string, name string) (string, bool) {
	if name == "" {
		name = ClientDefaultName
	}
	candidates := []string{
		hostpath.Concat(hostpath.Concat(distDir, name), name+".exe"),
		hostpath.Concat(hostpath.Concat(distDir, name), name),
		hostpath.Concat(distDir, name+".exe"),
		hostpath.Concat(distDir, name),
	}
	for _, candidate := range candidates {
		if d.FS.IsFile(candidate) {
			return candidate, true
		}
	}
	if d.FS.IsDir(distDir) {
		for _, item := range d.FS.Rglob(distDir, name+"*") { // 兜底：自定义 name
			if d.FS.IsFile(item) && d.FS.Access(item, accessXOK) {
				return item, true
			}
		}
	}
	return "", false
}

// accessXOK 是 `os.X_OK` 的 POSIX 取值（这一层只判"可执行"）。
const accessXOK = 1

func (d ClientDeps) TreeStats(root string) (int, int64) {
	count := 0
	size := int64(0)
	for _, item := range d.FS.Rglob(root, "*") {
		if !d.FS.IsFile(item) {
			continue
		}
		count++
		stat, err := d.FS.Stat(item)
		if err != nil {
			continue
		}
		size += stat.Size
	}
	return count, size
}

// ── 冒烟：跑真产物 ─────────────────────────────────────────────────────────

func (d ClientDeps) SmokeTest(exe string, timeout int, live bool, home string) []SmokeCheck {
	checks := [][]string{{"version"}, {"templates", "--json"}}
	results := []SmokeCheck{}
	baseEnv := d.environMap()
	baseEnv["DEPLOYFIX_NO_UPDATE_CHECK"] = "1" // 产物冒烟要离线可跑
	for _, args := range checks {
		cmd := strings.Join(args, " ")
		argv := append([]string{exe}, args...)
		seconds := timeout
		proc, err := d.Run(argv, RunOptions{TimeoutSeconds: &seconds, Env: baseEnv})
		if err != nil {
			results = append(results, SmokeCheck{Cmd: cmd, Passed: false,
				Output: "OSError: " + err.Error()})
			continue
		}
		output := strings.TrimSpace(proc.Stdout + proc.Stderr)
		ok := proc.Code == 0
		if ok && args[0] == "templates" {
			ok = TemplatesOK(output)
		}
		results = append(results, SmokeCheck{Cmd: cmd, Passed: ok, Output: pytext.TailRunes(output, 400)})
	}
	if live {
		results = append(results, SmokeCheck{
			Cmd: "client --url-only（含 HTTP 200 + 页面）", Passed: false,
			Output: "这一步没做（未迁移）：`client_packaging._smoke_live` —— 它要真起一次引擎" +
				"并做 HTTP 探活；Go 侧由真机验收在临时目录里另行钉（见 NotMigratedClient）"})
	}
	return results
}

func TemplatesOK(output string) bool {
	index := strings.Index(output, "[")
	if index < 0 {
		return false
	}
	parsed, err := pyjson.Decode([]byte(output[index:]))
	if err != nil {
		return false
	}
	items, ok := parsed.([]any)
	return ok && len(items) >= 2
}

func FirstURL(text string) string {
	cleaned := strings.ReplaceAll(strings.ReplaceAll(text, "（", " "), "）", " ")
	for _, token := range strings.Fields(cleaned) {
		if !strings.HasPrefix(token, "http://") && !strings.HasPrefix(token, "https://") {
			continue
		}
		token = strings.TrimRight(token, "/，。")
		return strings.TrimRight(token, "/")
	}
	return ""
}

// ── zip ────────────────────────────────────────────────────────────────────

func ClientZipTarget(version string, platform string, root string) (string, error) {
	return artifacts.ArtifactPath("client", version, platform, "", root)
}

func ClientBuildDir(platform string, root string) string {
	return artifacts.BuildPath("client", platform, root)
}

// ZipClientOptions 是 `zip_client(out_dir, zip_path=None)` 的参数（版本 / 平台只在缺省
// 落点那条路上用到；不给就取构建机自己的）。
type ZipClientOptions struct {
	OutDir   string
	ZipPath  string
	Version  string
	Platform string
}

func (d ClientDeps) ZipClient(opts ZipClientOptions) (string, error) {
	if GateClosedWrite(d.GateEnv) {
		return "", ErrWriteGateClosed
	}
	dist := hostpath.Concat(opts.OutDir, "dist")
	target := opts.ZipPath
	if target == "" {
		version := opts.Version
		if version == "" {
			version = d.Version()
		}
		platform := opts.Platform
		if platform == "" {
			platform = d.PlatformKey()
		}
		buildRoot := hostpath.Str(d.FS.Resolve(hostpath.Str(
			hostpath.ExpandUser(opts.OutDir, d.homeDir()))))
		repoRoot := d.Cwd()
		if hostpath.Name(hostpath.Parent(buildRoot)) == "build" {
			parents := hostpath.Parents(buildRoot)
			if len(parents) > 1 && hostpath.Name(parents[1]) == "dist" {
				repoRoot = parents[1]
			}
		}
		computed, err := ClientZipTarget(version, platform, repoRoot)
		if err != nil {
			return "", err
		}
		target = computed
	} else {
		target = hostpath.Str(target)
	}
	if err := d.FS.MkdirAll(hostpath.Parent(target)); err != nil {
		return "", err
	}
	return d.ZipBundle(dist, target)
}

var NotMigratedClient = []NotMigratedError{
	{
		What:  "`_smoke_live`（冒烟加强：真起一次引擎 + HTTP 200 验证）",
		Where: "`client_packaging._smoke_live` / `_http_probe`",
		Why: "它要真起引擎、真探端口；本层没有出网原语 ⇒ 不新增网络闸门（§10.4 第 176 条），" +
			"改由真机验收在临时目录里另行钉",
	},
	{
		What:  "`main()`（`python -m deployfix.client_packaging build/…` 的 argparse 入口）",
		Where: "`client_packaging.main`",
		Why:   "属于 CLI 命令树那一块（`internal/cli` 不在本轮轨道可写范围内）",
	},
}

// NotMigratedClientNames "哪一件事"（可断言）。
func NotMigratedClientNames() []string {
	out := make([]string, 0, len(NotMigratedClient))
	for _, item := range NotMigratedClient {
		out = append(out, item.What)
	}
	return out
}

func ClientConstants() *pyjson.Object {
	return pyjson.NewObjectFrom(
		pyjson.F("SPEC_NAME", ClientSpecName),
		pyjson.F("MANIFEST_NAME", ClientManifestName),
		pyjson.F("MANIFEST_SCHEMA", ClientManifestSchema),
		pyjson.F("DEFAULT_NAME", ClientDefaultName),
		pyjson.F("ASSET_ROOTS", pyjson.AsList(ClientAssetRoots)),
		pyjson.F("HIDDEN_IMPORTS", pyjson.AsList(ClientHiddenImports)),
	)
}
