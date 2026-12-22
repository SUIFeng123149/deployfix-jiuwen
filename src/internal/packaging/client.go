// 这一文件是 `client_packaging.py`（525 行，客户端可执行产物）的 Go 实现（P4 第四块）。
//
// 它与同一包里另外两块互不依赖：`find_engine_bundle`（P2 第十九块，**只读**）与构建面
// `build.go`（P4 第二块，引擎分发包）。这一块**造客户端产物**：`client.spec` + PyInstaller
// + 产物冒烟 + `client-bundle.json`。
//
// **和引擎分发包的区别（两者都留，别混）**：
//
//	| | `packaging`（引擎 bundle） | 本文件（客户端产物） |
//	|---|---|---|
//	| 产物 | 目录 + zip，**要目标机有 Python** | **自带解释器的可执行产物**（用户机器无需 Python） |
//	| 用途 | 远程 agent 推包、安装器落盘 | 用户"双击就能用"的客户端 |
//
// 三条纪律（与 `packaging.py` 一致，理由同源）：
//
//  1. **不靠人肉列表**：数据文件由 `TreeAssets()` **遍历源码树**得出（`*.py` 之外全是资产）；
//  2. **平台锁定**：PyInstaller **不交叉编译** —— `PlatformKey()` 取的是**构建机**平台
//     （DECISIONS **D20**：没构建过的平台不许假装有产物）；
//  3. **构建完必须冒烟**：跑真产物（`version` → `templates --json`），验证资产真的进了包。
//
// # 注入面
//
//	FS          `pathlib.Path` 的**读+写**两面（`is_file`/`is_dir`/`exists`/`stat`/`read_text`/
//	            `rglob`/`glob`/`resolve`/`mkdir`/`write_text`）+ `os.access`
//	Shutil      `shutil.which`
//	Run         `subprocess.run`（PyInstaller 探测 / 构建 / 产物冒烟三条）
//	Environ     `os.environ`
//	Executable  `sys.executable`（`find_pyinstaller` 的缺省解释器）
//	ModuleFile  `client_packaging.__file__`（仓库根 → `assets/` 图标）
//	Cwd         `Path.cwd()`（zip 缺省落点那条路）
//	Clock       `time.gmtime` + `time.strftime`（清单的 `created_at`）
//	Version     `deployfix.__version__`
//	Platform    `platform.system()` / `platform.machine()`（**只用来推构建机平台**）
//	ZipBundle   `deployfix.packaging.zip_bundle`
//	GateEnv     读闸门
//
// # 闸门（默认全关，挂在生产原语上）
//
//	Run（PyInstaller / 冒烟）  → `DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS`（与全仓库那一串逐字节相同）
//	FS 的**写面** + zip        → `DEPLOYFIX_PACKAGING_ALLOW_WRITE`（与构建面**同一道**）
//
// **本层没有出网原语**（`_http_probe` / `_smoke_live` 未迁，见 `NotMigratedClient`）⇒
// **不新增网络闸门**（§10.4 第 176 条）。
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

// ── 常量（**逐字节照抄**参考实现；常量表也是契约）────────────────────────────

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

// ClientAssetRoots 资产根：这些目录下的**非 `.py` 文件**全部进包（模板 / compose 片段 / 前端页面）。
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
	// Access 对应 `os.access(path, mode)`（mode 用 `os.X_OK` 那个口径）。
	Access(path string, mode int) bool
	MkdirAll(path string) error
	WriteText(path string, text string) error
}

// WhichFunc 对应 `shutil.which(name)`（找不到 → 空串）。
type WhichFunc func(name string) string

// ClientClock 对应 `time.gmtime()` + `time.strftime("%Y-%m-%dT%H:%M:%SZ", …)`。
type ClientClock interface {
	// NowStamp 是清单里的 `created_at`（UTC，秒精度）。
	NowStamp() string
}

// ClientZipBundleFunc 对应 `deployfix.packaging.zip_bundle(src, dst)`。
type ClientZipBundleFunc func(src string, dst string) (string, error)

// ClientDeps 客户端产物这一面的注入点（**逐个点名**，`Require()` 缺哪个 panic 哪个）。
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
	// ModuleFile 对应 `client_packaging.__file__`（仓库根 → `assets/` 图标）。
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

// TreeAssets 源码树里除 `*.py` / `__pycache__` 之外的全部文件（相对 `src/deployfix` 的路径）。
//
// PyInstaller 的 `datas` 要的是相对包根的路径：`intake/templates/flink.toml` 等，运行时会落在
// `sys._MEIPASS/deployfix/…` —— 与 `importlib.resources` 的读法一致。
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

// pathPartContains 复刻 `"__pycache__" in Path(p).parts`（**按分量比，不是子串**）。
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

// HiddenImports 需要显式收进来的模块（动态 import / 插件式加载的）。
//
// v0.56.43：客户端壳还要收 **tkinter**（`pick-folder` 子命令靠它弹系统目录选择器）。
// `client=False`（无 GUI 环境，如 Linux CI / 引擎包）**不收** pywebview 一族 ——
// 参考实现写的是"从名字里滤掉 `pywebview*`"（`HIDDEN_IMPORTS` 里本来就没有它，
// 那一句是给将来留的），这里**照抄那个过滤**，不擅自加东西。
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

// RenderSpec 生成 PyInstaller spec 文本（**全文是契约**：构建机与产物形状都靠它）。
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
		"    [r'"+entry+"'],", // 入口用**绝对路径**（相对路径按 spec 所在目录解析，实测踩坑）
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

// pyBool 复刻 f-string 里的 `{True}` / `{False}`（**首字母大写**）。
func pyBool(value bool) string {
	if value {
		return "True"
	}
	return "False"
}

// ── 构建 ───────────────────────────────────────────────────────────────────

// FindPyInstaller 返回可用的 PyInstaller 调用前缀（优先当前解释器的 `-m PyInstaller`）。
//
// 第二个返回值是"找到没有"（参考实现返回 `None`）。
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

// DefaultIcon 仓库里的默认图标（`assets/deployfix.ico` / `.png`）；没有就返回空串。
//
// v0.35.0 加的：此前 `--icon` 一直留空 → 产物用的是 **PyInstaller 默认图标**。
// Windows 用 `.ico`（PyInstaller 只认它），其余平台用 `.png`。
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

// pathNthParent 复刻 `Path(p).parents[n]`（取不到 → 原样返回，免得拼出一个假仓库根）。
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

// OK 复刻 `ClientBuildResult.ok`（**没有冒烟结果 = 不 ok**）。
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

// ToDict 复刻 `ClientBuildResult.to_dict()`（**键序照抄**：schema / version / platform /
// exe / file_count / size_bytes / data_files / smoke / ok / created_at）。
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

// BuildClient 构建客户端可执行产物（onedir）到 `out_dir`，并（默认）对产物做冒烟验证。
//
// **进门第一步**查两道闸门（子进程 / 写盘）：关着就如实回"这一步没做"，
// **绝不**落进参考实现里"找不到 PyInstaller" / "构建失败"那个"试过了但失败"的形状。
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
	// 参考实现第一步就是 `Path(__file__).resolve().parents[2]` —— **那一次 resolve 进契约**
	// （缺省 `SrcDir` 才用得着它，但调用本身照抄）。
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

// environMap 复刻 `dict(os.environ)`（整份交给子进程）。
func (d ClientDeps) environMap() map[string]string {
	out := map[string]string{}
	for key, value := range d.EnvironAll() {
		out[key] = value
	}
	return out
}

// lastLines 复刻 `"\n".join(text.splitlines()[-25:])`。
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

// PlatformKey 产物平台标识（**不能靠猜**：PyInstaller 本机构建，产物只属于构建机平台）。
//
// 统一词表来自 `internal/artifacts`（**命名/落点只认它**，DECISIONS D18）；
// 老键（`darwin-*` / `*-aarch64`）在读取侧仍认（`artifacts.PlatformAliases`）。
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

// TreeStats 复刻 `_tree_stats`：文件数 / 体积（取不到 `stat` 的那一项**跳过体积但仍计数**）。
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

// SmokeTest 对产物跑只读命令，验证"能跑 + 资产进包了"。
//
//   - `templates --json` 是关键那条：模板库来自**打包进包里的** toml，缺一个就是
//     "用户少一个模板"（开发机上永远看不出来）；
//   - `live=true` 额外跑一次 `client --url-only`（参考实现里那一段会**真起一次引擎**并做
//     HTTP 探活）—— Go 侧**未迁**（见 `NotMigratedClient`），如实回一条失败项 + 理由，
//     **不假装跑过**。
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

// TemplatesOK 复刻 `_templates_ok`：`templates --json` 输出里必须有不少于 2 个模板。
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

// FirstURL 复刻 `_first_url`：从一段文本里挑出第一个 http(s) 地址。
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

// ClientZipTarget 客户端交付物 zip 的**标准落点**（`artifacts.artifact_path(...)` 的对位）。
//
// **落点只有一处定义**（DECISIONS **D18**）：`<root>/dist/artifacts/deployfix-client-<平台>-<版本>.zip`。
// 边界守卫 `TestClientZipTargetIsStandardLayout` + 金标 `cp_artifact_matrix` 钉住它。
func ClientZipTarget(version string, platform string, root string) (string, error) {
	return artifacts.ArtifactPath("client", version, platform, "", root)
}

// ClientBuildDir 客户端**中间产物**目录：`<root>/dist/build/client-<平台>`。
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

// ZipClient 把产物目录压成 zip（交付形态：解压即用）。
//
// v0.56.44：缺省落点改成**标准交付物路径**（见 `ClientZipTarget`）。
//
// **进门第一步**查写闸门（`mkdir` + `zip_bundle` 都是真正的写盘）。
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

// ── 未迁移登记（客户端产物面）──────────────────────────────────────────────

// NotMigratedClient 是客户端产物面**故意没做**的那几件事（响亮、可断言）。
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

// ClientConstants 客户端产物面的常量表（金标 `constants` 里那一半）。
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
