// 命令：43 —— P4 第三块（`internal/install`）的**真机验收**。
//
// 金标能冻住"判据"，但**冻不住装配**（21 个注入点接没接上、闸门在不在生产原语上、
// 真文件系统 / 真目录分发包给不给同一批结果、回滚是不是真的把整个安装根删干净、
// 未迁移登记是不是**响亮**的）—— 那部分只能在真机上验。
//
// 必须在**仓库根**跑（下面的路径都是相对的：`testdata/golden/install/…`）。
// 两平台都要跑，缺一个不算验收：
//
//	bash /mnt/d/.new_project/_scratch/round_p4_3/build_43.sh
//	powershell -NoProfile -File D:\.new_project\_scratch\round_p4_3\accept_43.ps1
//
// 通过判据：最后一行 ACCEPT_RESULT=PASS 且退出码 0。
//
// ── 纪律（违反其一 = 这一轮白干）────────────────────────────────────────────
//
//	① **默认只读**：凡是真写盘的动作都发生在 `os.MkdirTemp` 造出来的**临时根**
//	   （`<tmp>/deployfix-accept-43-*`）里 —— 绝不碰真安装根 / `%LOCALAPPDATA%` /
//	   `~/.deployfix` / PATH / 注册表。收尾断言"这一层碰过的**每一个路径**都在临时根下"
//	   （`Deps.FS` / `Deps.ZIP` 全部套一层记账装饰器；生产 `Mkdtemp` 那条路一次都没走 ——
//	   走了就会在临时根之外造目录，立刻被这条断言抓住）。
//	② **零出网、零真子进程、零 docker、零 GUI**：`Deps.Run` 一律注入假件
//	   （`-c` → `3.12`、`version` → `妙手（DeployFix）v9.9.9`、`templates --json` → `[{},{}]`），
//	   全程断言落痕哨兵 `install.ExternalCalls()` 恒 0（真起过一个进程就红）。
//	   §10.4 第 55 条：真探端口 / 真 clone / `docker info` 曾把宿主断网。
//	③ **缺能力就 WARN**（`check` 只用于 PASS/FAIL，WARN 另打印一行），
//	   **不许把没做的事写成 PASS**：未迁移的那几条（`from_uv` / `--shortcut` / ARP）
//	   如实登记成"未迁移"，不伪装成成功、也不伪装成失败。
package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	stdpath "path"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"

	"deployfix/src/internal/deps"
	"deployfix/src/internal/install"
	"deployfix/src/internal/install/linux"
	"deployfix/src/internal/intake"
	"deployfix/src/internal/packaging"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/release"
	"deployfix/src/internal/selfcheck"
	"deployfix/src/internal/verify"
)

var (
	failures []string
	checks   int
	warnings []string

	// 临时根（唯一允许落盘的地方）。
	acceptRootHost    string
	acceptRootPosix   string
	acceptHome        string
	acceptInstallRoot string
	acceptDataRoot    string
	acceptRuntime     string
	acceptBundle      string
	acceptClientSrc   string
	acceptEnv         map[string]string

	pathLog *pathRecord
)

func check(name string, ok bool, detail string) {
	checks++
	if ok {
		fmt.Printf("PASS  %s\n", name)
		return
	}
	failures = append(failures, name)
	fmt.Printf("FAIL  %s —— %s\n", name, detail)
}

// warn 是"这条没做 / 这条在别的平台上判"的**如实**标注（绝不算 PASS，也绝不算 FAIL）。
func warn(name string, detail string) {
	warnings = append(warnings, name)
	fmt.Printf("WARN  %s —— %s\n", name, detail)
}

func main() {
	// 造样例失败等异常一律**当场判 FAIL**（别让 panic 把"这一项没验"伪装成崩溃）。
	defer func() {
		if recovered := recover(); recovered != nil {
			fmt.Println("FAIL  未捕获的 panic:", recovered)
			fmt.Println("ACCEPT_RESULT=FAIL")
			os.Exit(1)
		}
	}()

	root, err := os.Getwd()
	if err != nil {
		fmt.Println("FAIL  取工作目录:", err)
		os.Exit(1)
	}
	goldenDir := filepath.Join(root, "src", "testdata", "golden", "install")
	if _, statErr := os.Stat(goldenDir); statErr != nil {
		fmt.Println("FAIL  找不到金标目录（本程序必须在仓库根跑：它认相对路径）:", goldenDir)
		os.Exit(1)
	}

	pathLog = &pathRecord{}
	if err := prepareAcceptRoot(); err != nil {
		fmt.Println("FAIL  造临时根:", err)
		os.Exit(1)
	}
	defer func() { _ = os.RemoveAll(acceptRootHost) }()

	fmt.Printf("平台：%s/%s  金标：%s\n", runtime.GOOS, runtime.GOARCH, goldenDir)
	fmt.Printf("临时根：%s\n", acceptRootHost)
	fmt.Println("纪律：真写盘只在临时根里；Run 一律假件（零真子进程）；零出网；缺能力 WARN 不伪装")

	checkAssembly()                 // ① 生产装配（18 项）
	checkGates()                    // ② 两道闸门（写盘 + 子进程）
	checkRealInstall(goldenDir)     // ③ 金标在真机上的那一份：真装 / 真卸 / 真回滚
	checkNoUserEnvironmentTouched() // ③.14 的正面证据：不写 PATH、不改注册表
	checkGoldenRecompute(goldenDir) // ④ 用户可见期望值逐字复算 + 掩码自查
	checkMasking(goldenDir)         // ④.7 / ④.8 掩码自查
	checkNotMigrated()              // ⑤ 有意差异与未迁移（如实登记）

	fmt.Println()
	if len(failures) == 0 {
		fmt.Printf("PASS 项数：%d（WARN %d 条）\n", checks, len(warnings))
		fmt.Println("ACCEPT_RESULT=PASS")
		return
	}
	fmt.Printf("ACCEPT_RESULT=FAIL（%d 项）\n", len(failures))
	os.Exit(1)
}

// ── 临时根（唯一允许落盘的地方）─────────────────────────────────────────────

// prepareAcceptRoot 造临时根与样例（**不经被测层**：这是验收程序自己的准备动作）。
func prepareAcceptRoot() error {
	host, err := os.MkdirTemp("", "deployfix-accept-43-")
	if err != nil {
		return err
	}
	acceptRootHost = host
	acceptRootPosix = filepath.ToSlash(host)
	acceptHome = acceptRootPosix + "/home"
	acceptInstallRoot = acceptRootPosix + "/root"
	acceptDataRoot = acceptRootPosix + "/data"
	acceptRuntime = acceptRootPosix + "/fake-python"
	acceptBundle = acceptRootPosix + "/dist/engine"
	acceptClientSrc = acceptRootPosix + "/client-src"

	// 假解释器：**只是个存在的文件** —— 它永远不会被执行（`Run` 是假件），
	// 存在的意义是让 `FindRuntime` 的 `runtime_ok` 走到注入的 `Run`。
	if err := writeHostFile(acceptRuntime, "#!/bin/sh\nexit 0\n"); err != nil {
		return err
	}
	// 真的**目录**分发包（`<tmp>/dist/engine/{bundle.json,app/main.py}`）。
	if err := writeHostFile(acceptBundle+"/bundle.json",
		`{"version":"9.9.9","tree_sha256":"t"}`); err != nil {
		return err
	}
	if err := writeHostFile(acceptBundle+"/app/main.py", "print('hi')\n"); err != nil {
		return err
	}
	// 客户端源目录：含 `DeployFix` + `client-bundle.json`。
	if err := writeHostFile(acceptClientSrc+"/DeployFix", "#!/bin/sh\nexit 0\n"); err != nil {
		return err
	}
	if err := writeHostFile(acceptClientSrc+"/client-bundle.json", `{"version":"9.9.9"}`); err != nil {
		return err
	}

	acceptEnv = map[string]string{
		"HOME":                   acceptHome,
		"DEPLOYFIX_INSTALL_ROOT": acceptInstallRoot,
		"DEPLOYFIX_HOME":         acceptDataRoot,
		"DEPLOYFIX_PYTHON":       acceptRuntime,
		"XDG_DATA_HOME":          "",
		"LOCALAPPDATA":           "",
	}
	return nil
}

func hostPath(posixPath string) string { return filepath.FromSlash(posixPath) }

func writeHostFile(path string, text string) error {
	target := hostPath(path)
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}
	return os.WriteFile(target, []byte(text), 0o644)
}

// ── 落痕记账（验收程序自己的路径账；与 install 包那两个哨兵不是一回事）──────

type pathRecord struct {
	mu   sync.Mutex
	seen []string
}

func (r *pathRecord) add(path string) {
	if r == nil || path == "" {
		return
	}
	r.mu.Lock()
	r.seen = append(r.seen, path)
	r.mu.Unlock()
}

func (r *pathRecord) all() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string{}, r.seen...)
}

// recordingFS 把**生产**文件系统的每一次调用**记账**（方法全部转发，判据一份没改）。
type recordingFS struct {
	install.FileSystem
	log *pathRecord
}

func (f recordingFS) IsFile(path string) bool { f.log.add(path); return f.FileSystem.IsFile(path) }
func (f recordingFS) IsDir(path string) bool  { f.log.add(path); return f.FileSystem.IsDir(path) }
func (f recordingFS) Exists(path string) bool { f.log.add(path); return f.FileSystem.Exists(path) }

func (f recordingFS) StatSize(path string) (int64, bool) {
	f.log.add(path)
	return f.FileSystem.StatSize(path)
}

func (f recordingFS) ReadBytes(path string) ([]byte, error) {
	f.log.add(path)
	return f.FileSystem.ReadBytes(path)
}

func (f recordingFS) ReadText(path string) (string, error) {
	f.log.add(path)
	return f.FileSystem.ReadText(path)
}

func (f recordingFS) SHA256Stream(path string) (string, error) {
	f.log.add(path)
	return f.FileSystem.SHA256Stream(path)
}

func (f recordingFS) WriteText(path string, text string) error {
	f.log.add(path)
	return f.FileSystem.WriteText(path, text)
}

func (f recordingFS) WriteStream(path string, data []byte) error {
	f.log.add(path)
	return f.FileSystem.WriteStream(path, data)
}

func (f recordingFS) MkdirAll(path string) error { f.log.add(path); return f.FileSystem.MkdirAll(path) }

func (f recordingFS) Chmod(path string, mode uint32) error {
	f.log.add(path)
	return f.FileSystem.Chmod(path, mode)
}

func (f recordingFS) CopyFile(source string, target string) error {
	f.log.add(source)
	f.log.add(target)
	return f.FileSystem.CopyFile(source, target)
}

func (f recordingFS) Remove(path string) error { f.log.add(path); return f.FileSystem.Remove(path) }
func (f recordingFS) RemoveAll(path string) error {
	f.log.add(path)
	return f.FileSystem.RemoveAll(path)
}

func (f recordingFS) IterDir(path string) ([]string, error) {
	f.log.add(path)
	return f.FileSystem.IterDir(path)
}

func (f recordingFS) Resolve(path string) string { f.log.add(path); return f.FileSystem.Resolve(path) }

func (f recordingFS) Rglob(root string, pattern string) []string {
	f.log.add(root)
	return f.FileSystem.Rglob(root, pattern)
}

func (f recordingFS) Access(path string) bool { f.log.add(path); return f.FileSystem.Access(path) }

// recordingZIP 同理（zip 只读，但"碰过哪个包"也要在账上）。
type recordingZIP struct {
	install.ZIPArchive
	log *pathRecord
}

func (f recordingZIP) Infolist(archive string) ([]install.ZIPEntry, error) {
	f.log.add(archive)
	return f.ZIPArchive.Infolist(archive)
}

func (f recordingZIP) Read(archive string, filename string) ([]byte, error) {
	f.log.add(archive)
	return f.ZIPArchive.Read(archive, filename)
}

// posixResolveFS 只换 `Resolve` 一个方法（**真实现**的其余部分一份没改）。
//
// 为什么需要它：金标在 Linux 上生成，`_check_root_allowed` 的入参是 `/usr/local/lib`
// 这种 posix 绝对路径；而 Windows 上 `filepath.IsAbs("/usr/local/lib")` 是 **false**，
// 生产 `Resolve` 会把它接到当前工作目录上（`<cwd>\usr\local\lib`）→ 同一条用例
// 在两平台上给出两个结论。这一层只把"词法解析"这一维固定成 posix（金标那一维），
// **护栏判定本身走的是真实现**（`engineCheckRootAllowed` / `ClientCheckRootAllowed`）。
type posixResolveFS struct {
	install.FileSystem
}

func (f posixResolveFS) Resolve(path string) string { return stdpath.Clean(path) }

// ── 注入的假件（**绝不起真子进程**）────────────────────────────────────────

func containsArg(argv []string, want string) bool {
	for _, item := range argv {
		if item == want {
			return true
		}
	}
	return false
}

// fakeRun 回**固定输出**：版本探测 `3.12`、`version` 一句带 DeployFix 的话、
// `templates --json` 两条模板。**一个真进程都不起**。
func fakeRun(argv []string, options install.RunOptions) (*install.RunResult, error) {
	switch {
	case containsArg(argv, "-c"):
		return &install.RunResult{Code: 0, Stdout: "3.12\n"}, nil
	case containsArg(argv, "version"):
		return &install.RunResult{Code: 0, Stdout: "妙手（DeployFix）v9.9.9\n"}, nil
	case containsArg(argv, "templates"):
		return &install.RunResult{Code: 0, Stdout: "[{},{}]"}, nil
	}
	return &install.RunResult{Code: 0}, nil
}

// failingVerifyRun 只让**装后自检**（`-m deployfix version`）失败：
// 运行时探测仍然通过 —— 否则 `EngineInstall` 会卡在"找不到 Python"，
// 根本走不到"写完文件再自检、自检失败必须回滚"那一步。
func failingVerifyRun(argv []string, options install.RunOptions) (*install.RunResult, error) {
	if containsArg(argv, "version") && !containsArg(argv, "-c") {
		return &install.RunResult{Code: 1, Stderr: "accept: 故意让自检失败"}, nil
	}
	return fakeRun(argv, options)
}

// tempDeps 是"只在临时根里活动"的装配：**21 个注入点全部生产实现**，
// 只有 `Environ`（先查我给的 map、再回落 `os.Getenv`）与 `Run`（假件）被换掉；
// `record` 非 nil 时把 FS/ZIP 套一层记账装饰器（方法全部转发，判据一份没改）。
func tempDeps(env map[string]string, runner install.RunFunc, record *pathRecord) install.Deps {
	system := install.System(install.SystemOptions{GateEnv: func(string) string { return "1" }})
	system.Environ = func(name string) string {
		if value, present := env[name]; present {
			return value
		}
		return os.Getenv(name)
	}
	system.Run = runner
	if record != nil {
		system.FS = recordingFS{FileSystem: system.FS, log: record}
		system.ZIP = recordingZIP{ZIPArchive: system.ZIP, log: record}
	}
	return system
}

// posixDeps 在 tempDeps 之上只换 `Resolve`（见 posixResolveFS 的说明）。
func posixDeps(env map[string]string, runner install.RunFunc) install.Deps {
	system := tempDeps(env, runner, nil)
	system.FS = posixResolveFS{FileSystem: system.FS}
	return system
}

// tempDepsClosed 与 tempDeps 同形，但**闸门全关**。
//
// 为什么必须单独装一份（而不是事后改 `Deps.GateEnv`）：`install.System()` 里的每个原语
// 都是**构造时捕获** `getenv` 的闭包 —— 事后覆盖 `Deps.GateEnv` 只影响**业务层**那几句
// `GateClosedXxx(deps.GateEnv)`，原语里那道判定照样开着。这正是"闸门挂在生产原语上、
// 不是挂在业务层"的直接后果（§10.4 第 108 条），所以验收要关闸门就得**从头关**。
func tempDepsClosed(env map[string]string, runner install.RunFunc) install.Deps {
	return tempDepsWithGate(env, runner, func(string) string { return "" })
}

// tempDepsWithGate 与 tempDeps 同形，但闸门由 `gate` 逐名决定（**构造期**就决定）。
//
// 用途：像"只开写盘那道、故意不开捷径那道"这种**跨层闸门**判据必须能精确摆出来。
func tempDepsWithGate(env map[string]string, runner install.RunFunc,
	gate func(string) string) install.Deps {
	system := install.System(install.SystemOptions{GateEnv: gate})
	system.Environ = func(name string) string {
		if value, present := env[name]; present {
			return value
		}
		return os.Getenv(name)
	}
	system.Run = runner
	return system
}

// ── ① 生产装配 ──────────────────────────────────────────────────────────────

func checkAssembly() {
	defer func() {
		if recovered := recover(); recovered != nil {
			check("①.0 install.System() 不 panic", false, fmt.Sprint(recovered))
		}
	}()
	system := install.System(install.SystemOptions{GateEnv: func(string) string { return "" }})

	// 键名与 `Deps.Require()` 里点名的名字**逐字一致**（少一个 = 那一步悄悄不做）。
	points := []struct {
		name  string
		value any
	}{
		{"FS", system.FS}, {"ZIP", system.ZIP}, {"Run", system.Run}, {"Which", system.Which},
		{"Environ", system.Environ}, {"HomeDir", system.HomeDir}, {"Platform", system.Platform},
		{"OSName", system.OSName}, {"Executable", system.Executable}, {"Frozen", system.Frozen},
		{"TempDir", system.TempDir}, {"Mkdtemp", system.Mkdtemp}, {"GMTime", system.GMTime},
		{"Strftime", system.Strftime}, {"PlatformKey", system.PlatformKey},
		{"UnregisterARP", system.UnregisterARP}, {"ErrorType", system.ErrorType},
		{"GateEnv", system.GateEnv},
		// 第十二批 V 轨：`DesktopDir`（读"桌面在哪"，只读 ⇒ 不挂闸门）+
		// `ShortcutWrite`（本层唯一一处**越界写**：桌面/开始菜单；生产实现挂两道闸门）。
		{"DesktopDir", system.DesktopDir}, {"ShortcutWrite", system.ShortcutWrite},
		// 第十七条轨道：`BundleForm`（读分发包的**形态**；空缝 = 不认形态 ⇒ 参考实现那条路
		// 一个调用都不多做，所以它必须由**生产装配**接上，判据在这里钉）。
		{"BundleForm", system.BundleForm},
		// v0.56.183：`WipeNotice`（覆盖安装会删掉什么；空缝 ⇒ 老路径零额外调用，生产装配必须接上）。
		{"WipeNotice", system.WipeNotice},
	}
	missing := []string{}
	for _, point := range points {
		if point.value == nil {
			missing = append(missing, point.name)
		}
	}
	check("①.1 install 生产装配逐项非 nil（22 项）", len(missing) == 0, strings.Join(missing, "、"))
	check("①.2 注入点个数与包自报一致（22）", len(points) == install.InjectionPointCount(),
		"验收列了 "+strconv.Itoa(len(points))+" 个 / 包自报 "+
			strconv.Itoa(install.InjectionPointCount())+" 个")

	// 逐项 drop 必须**点名那一个** panic（值类型装箱进 any 之后不等于 nil，
	// 所以必须在 `Deps` 上直接置 nil，不能经 `any` 中转）。
	drops := []struct {
		name string
		drop func(d *install.Deps)
	}{
		{"FS", func(d *install.Deps) { d.FS = nil }},
		{"ZIP", func(d *install.Deps) { d.ZIP = nil }},
		{"Run", func(d *install.Deps) { d.Run = nil }},
		{"Which", func(d *install.Deps) { d.Which = nil }},
		{"Environ", func(d *install.Deps) { d.Environ = nil }},
		{"HomeDir", func(d *install.Deps) { d.HomeDir = nil }},
		{"Platform", func(d *install.Deps) { d.Platform = nil }},
		{"OSName", func(d *install.Deps) { d.OSName = nil }},
		{"Executable", func(d *install.Deps) { d.Executable = nil }},
		{"Frozen", func(d *install.Deps) { d.Frozen = nil }},
		{"TempDir", func(d *install.Deps) { d.TempDir = nil }},
		{"Mkdtemp", func(d *install.Deps) { d.Mkdtemp = nil }},
		{"GMTime", func(d *install.Deps) { d.GMTime = nil }},
		{"Strftime", func(d *install.Deps) { d.Strftime = nil }},
		{"PlatformKey", func(d *install.Deps) { d.PlatformKey = nil }},
		{"UnregisterARP", func(d *install.Deps) { d.UnregisterARP = nil }},
		{"ErrorType", func(d *install.Deps) { d.ErrorType = nil }},
		{"GateEnv", func(d *install.Deps) { d.GateEnv = nil }},
		{"DesktopDir", func(d *install.Deps) { d.DesktopDir = nil }},
		{"ShortcutWrite", func(d *install.Deps) { d.ShortcutWrite = nil }},
		{"BundleForm", func(d *install.Deps) { d.BundleForm = nil }},
		{"WipeNotice", func(d *install.Deps) { d.WipeNotice = nil }},
	}
	unnamed := []string{}
	for _, item := range drops {
		broken := system
		item.drop(&broken)
		message := recoverMessage(func() { broken.Require() })
		if message == "" || !strings.Contains(message, item.name) {
			unnamed = append(unnamed, item.name)
		}
	}
	check("①.3 逐项 drop（直接置 nil）必须点名 panic（22 项）",
		len(unnamed) == 0 && len(drops) == install.InjectionPointCount(),
		strings.Join(unnamed, "、")+"；验收列了 "+strconv.Itoa(len(drops))+" 个 / 包自报 "+
			strconv.Itoa(install.InjectionPointCount())+" 个")

	// 未迁移登记是**响亮**的（不是静默返回成功值的桩）。
	functions := install.NotMigratedFunctions()
	registered := len(functions) > 0 && install.IsNotMigrated(&install.NotMigratedError{
		Function: "accept.synthetic", Depends: "验收自证", Why: "只为断言这个类型认得出"})
	check("①.4 未迁移登记非空且 IsNotMigrated 认得出", registered,
		"登记条数 "+strconv.Itoa(len(functions))+"："+install.NotMigratedNames())
}

func recoverMessage(call func()) (message string) {
	defer func() {
		if recovered := recover(); recovered != nil {
			if err, ok := recovered.(error); ok {
				message = err.Error()
			} else {
				message, _ = recovered.(string)
			}
		}
	}()
	call()
	return message
}

// ── ② 闸门（只有两道：写盘 + 子进程；本层没有出网面）──────────────────────

func checkGates() {
	// ②.1 写闸门：家族命名 + 与既有每一道**都不同名**（撞名 = 用户开一道连带开了另一道）。
	problems := []string{}
	if !strings.HasPrefix(install.EnvAllowWrite, "DEPLOYFIX_") ||
		!strings.Contains(install.EnvAllowWrite, "_ALLOW_") {
		problems = append(problems, "写闸门不在 DEPLOYFIX_*_ALLOW_* 家族里："+install.EnvAllowWrite)
	}
	existingWrite := map[string]string{
		"selfcheck":     selfcheck.EnvAllowWrite,
		"deps":          deps.EnvAllowWrite,
		"release":       release.EnvAllowWrite,
		"install/linux": linux.EnvAllowWrite,
		"packaging":     packaging.EnvAllowWrite,
	}
	for what, name := range existingWrite {
		if name == install.EnvAllowWrite {
			problems = append(problems, "与 "+what+" 撞名："+name)
		}
	}
	if install.EnvAllowWrite == install.EnvAllowSubprocess {
		problems = append(problems, "本层两道闸门自己撞名了")
	}
	check("②.1 写闸门属于家族、且与 selfcheck/deps/release/linux_package/packaging 都不同名",
		len(problems) == 0, strings.Join(problems, "、"))

	// ②.2 子进程闸门：与全仓库**逐字节相同**（子进程原语是共用的那一套）。
	problems = []string{}
	sameSubprocess := map[string]string{
		"intake":        intake.EnvAllowSubprocess,
		"deps":          deps.EnvAllowSubprocess,
		"verify":        verify.EnvAllowSubprocess,
		"selfcheck":     selfcheck.EnvAllowSubprocess,
		"install/linux": linux.EnvAllowSubprocess,
	}
	for what, name := range sameSubprocess {
		if name != install.EnvAllowSubprocess {
			problems = append(problems, what+"="+name)
		}
	}
	if install.EnvAllowSubprocess != "DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS" {
		problems = append(problems, "不是 DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS")
	}
	check("②.2 子进程闸门与 intake/deps/verify/selfcheck/linux_package 逐字节相同",
		len(problems) == 0, strings.Join(problems, "、"))

	// ②.3 闸门**关着**时零落点：措辞是"未执行（闸门未开：…=1）"，不是"试过了但失败"。
	install.ResetSentinels()
	closed := func(string) string { return "" }
	system := install.System(install.SystemOptions{GateEnv: closed})
	probeDir := acceptRootPosix + "/closed-probe"
	gateDir := acceptRootPosix + "/closed-gate"
	mustMkdirHost(probeDir)
	mustMkdirHost(gateDir)
	// plan 阶段要"分发包存在"：给一个真实存在的**文件**即可（这里根本不解析它）。
	closedBundle := gateDir + "/bundle.zip"
	mustWriteHost(closedBundle, "x")
	mustWriteHost(gateDir+"/fake-python", "#!/bin/sh\nexit 0\n")
	mustWriteHost(gateDir+"/client-src/DeployFix", "#!/bin/sh\nexit 0\n")

	problems = []string{}
	if _, err := system.Run([]string{"python3", "-c", "x"}, install.RunOptions{}); err == nil ||
		!strings.Contains(err.Error(), install.EnvAllowSubprocess) {
		problems = append(problems, "Run 闸门措辞没有点名 "+install.EnvAllowSubprocess)
	}
	closedFile := probeDir + "/x.txt"
	if err := system.FS.WriteText(closedFile, "x"); err == nil ||
		!strings.Contains(err.Error(), install.EnvAllowWrite) {
		problems = append(problems, "WriteText 闸门措辞没有点名 "+install.EnvAllowWrite)
	}
	if err := system.FS.MkdirAll(probeDir + "/d"); err == nil ||
		!strings.Contains(err.Error(), install.EnvAllowWrite) {
		problems = append(problems, "MkdirAll 闸门措辞没有点名 "+install.EnvAllowWrite)
	}
	if _, err := system.Mkdtemp("deployfix-accept-43-closed-"); err == nil ||
		!strings.Contains(err.Error(), install.EnvAllowWrite) {
		problems = append(problems, "Mkdtemp 闸门措辞没有点名 "+install.EnvAllowWrite)
	}
	check("②.3 闸门关着时原语零落点、且措辞点名环境变量（Run/WriteText/MkdirAll/Mkdtemp）",
		len(problems) == 0, strings.Join(problems, "、"))

	// ②.4 真实临时目录里**一个字节都没落**（探测目录必须完全空着）。
	leftovers := []string{}
	if _, err := os.Stat(hostPath(closedFile)); err == nil {
		leftovers = append(leftovers, closedFile)
	}
	if entries, err := os.ReadDir(hostPath(probeDir)); err == nil {
		for _, entry := range entries {
			leftovers = append(leftovers, entry.Name())
		}
	} else {
		leftovers = append(leftovers, "读不到探测目录："+err.Error())
	}
	check("②.4 闸门关着时真实临时目录里一个字节都没落", len(leftovers) == 0,
		strings.Join(leftovers, "、"))

	// ②.5 整条业务调用在闸门关着时**必然失败**，且措辞是"未执行"（点名闸门），
	// **不是**"目录已存在且不是本安装器的目录" / "安装后自检失败" / "找不到安装源"。
	// 引擎那份：运行时探测要走到注入的 Run（否则会卡在"找不到 Python"，
	// 根本到不了写盘那一步）—— 只换 Run，**一个真进程都不起**。
	probe := install.System(install.SystemOptions{GateEnv: closed})
	probe.Environ = envFunc(map[string]string{
		"HOME":                   gateDir + "/home",
		"DEPLOYFIX_INSTALL_ROOT": gateDir + "/engine-root",
		"DEPLOYFIX_HOME":         gateDir + "/data",
		"DEPLOYFIX_PYTHON":       gateDir + "/fake-python",
	})
	probe.Run = fakeRun
	engErr := errorOnly(install.EngineInstall(probe, closedBundle, install.EngineInstallOptions{
		Runtime: gateDir + "/fake-python", Verify: true}))

	client := install.System(install.SystemOptions{GateEnv: closed})
	client.Environ = envFunc(map[string]string{
		"HOME":                   gateDir + "/home",
		"DEPLOYFIX_INSTALL_ROOT": gateDir + "/client-root",
		"DEPLOYFIX_HOME":         gateDir + "/data",
	})
	clientErr := errorOnlyClient(install.ClientInstall(client, gateDir+"/client-src",
		install.ClientInstallOptions{Root: gateDir + "/client-root", Verify: true}))

	forbidden := []string{
		"已存在且不是本安装器的目录", // 另一个结论（目标目录非空）
		"安装后自检失败",       // 另一个结论（真装过又验不过）
		"找不到安装源",        // 另一个结论（源路径不对）
		"找不到可用的 Python", // 另一个结论（运行时没找到）
	}
	problems = []string{}
	for _, item := range []struct {
		what string
		err  error
	}{{"EngineInstall", engErr}, {"ClientInstall", clientErr}} {
		if item.err == nil {
			problems = append(problems, item.what+" 在闸门关着时竟然成功了")
			continue
		}
		text := item.err.Error()
		// 两道闸门**任一**被点名都算"如实报未执行"：引擎那条在**运行时探测**就撞上
		// 子进程闸门（`FindRuntime` 进门第一步），客户端那条在**写安装根**时撞上写闸门。
		// 判据是"点名了某一道闸门 + 措辞是未执行"，不是"必须点名写闸门"
		// （那会逼着实现把闸门判定挪到业务层，反而更差）。
		if !strings.Contains(text, install.EnvAllowWrite) &&
			!strings.Contains(text, install.EnvAllowSubprocess) &&
			!strings.Contains(text, "写盘未执行") {
			problems = append(problems, item.what+" 的错误没有点名任何一道闸门："+text)
		}
		if !strings.Contains(text, "未执行") {
			problems = append(problems, item.what+" 的措辞不是「未执行」："+text)
		}
		if !install.IsGateClosed(item.err) {
			problems = append(problems, item.what+" 回的不是闸门错误："+text)
		}
		for _, shape := range forbidden {
			if strings.Contains(text, shape) {
				problems = append(problems, item.what+" 落进了「试过了但失败」的形状："+shape)
			}
		}
	}
	check("②.5 闸门关着时 EngineInstall/ClientInstall 必然失败且措辞是「未执行」",
		len(problems) == 0, strings.Join(problems, "、"))

	// ②.6 业务调用也没落盘（两个目标目录都不许存在）。
	problems = []string{}
	for _, target := range []string{gateDir + "/engine-root", gateDir + "/client-root"} {
		if _, err := os.Stat(hostPath(target)); err == nil {
			problems = append(problems, target+" 竟然被建出来了")
		}
	}
	check("②.6 闸门关着时业务调用的目标目录一个都没建出来", len(problems) == 0,
		strings.Join(problems, "、"))

	// ②.7 闸门关着时两个落痕哨兵**恒 0**（假件不动生产哨兵，闸门在真写盘/真起进程之前拦下）。
	check("②.7 闸门关着时落痕哨兵恒 0（ExternalCalls/WriteCalls）",
		install.ExternalCalls() == 0 && install.WriteCalls() == 0,
		fmt.Sprintf("external=%d write=%d", install.ExternalCalls(), install.WriteCalls()))
}

// envFunc 先查我给的 map、再回落 `os.Getenv`（`Environ` 的唯一替换件）。
func envFunc(env map[string]string) func(string) string {
	return func(name string) string {
		if value, present := env[name]; present {
			return value
		}
		return os.Getenv(name)
	}
}

func errorOnly(result *pyjson.Object, err error) error { return err }

func errorOnlyClient(result *install.ClientInstallResult, err error) error { return err }

func mustMkdirHost(posixPath string) {
	if err := os.MkdirAll(hostPath(posixPath), 0o755); err != nil {
		panic("造目录失败 " + posixPath + "：" + err.Error())
	}
}

func mustWriteHost(posixPath string, text string) {
	if err := writeHostFile(posixPath, text); err != nil {
		panic("造文件失败 " + posixPath + "：" + err.Error())
	}
}

// ── ③ 金标在真机上的那一份（真装一遍 → 校验 → 回滚 → 卸载）───────────────

func checkRealInstall(goldenDir string) {
	// ③.1 用例条数（与已提交金标对账；expected.json 的键数也要对上）。
	//
	// **92 → 98（第十二批 V 轨）**：这一域新增了 6 条用例（`eng_provision_uv` 5 条 +
	// `eng_install_from_uv` 1 条，见 `_scratch/round_batch12/V/docs_section.md` §1 的表）。
	// ⚠ 这个数字是**手抄的第二份名单**（§10.4 第 226 / 231 条那一族）：金标扩组/加用例时
	// 它**不会自己跟着变**，只会在这里红 —— 红的时候先来这条注释核对，别怀疑金标。
	const wantInstallCases = 98
	casesRaw := loadObject(filepath.Join(goldenDir, "cases.json"))
	rows, _ := casesRaw["cases"].([]any)
	expectedRaw := loadObject(filepath.Join(goldenDir, "expected.json"))
	expectedCases, _ := expectedRaw["cases"].(map[string]any)
	check("③.1 金标用例条数（cases.json 98 条，与 expected.json 的键数一致）",
		len(rows) == wantInstallCases && len(expectedCases) == wantInstallCases,
		"cases.json "+strconv.Itoa(len(rows))+" 条 / expected.json "+
			strconv.Itoa(len(expectedCases))+" 键（期望 "+strconv.Itoa(wantInstallCases)+"）")

	install.ResetSentinels()
	engine := tempDeps(acceptEnv, fakeRun, pathLog)

	// ③.2 真装一遍（临时根里）：manifest 与实际目录逐文件对账。
	manifest, err := install.EngineInstall(engine, acceptBundle, install.EngineInstallOptions{
		Runtime: acceptRuntime, Verify: true})
	if err != nil {
		check("③.2 真装一遍（临时根）", false, err.Error())
		return
	}
	walked, walkErr := walkFiles(acceptInstallRoot)
	filesObj := objectField(manifest, "files")
	countValue, _ := manifest.Get("file_count")
	countInt, _ := intOf(countValue)
	expectedCount := 0
	mismatches := []string{}
	if walkErr != nil {
		mismatches = append(mismatches, walkErr.Error())
	}
	for _, rel := range walked {
		if rel == install.ManifestName {
			continue
		}
		expectedCount++
		data, readErr := os.ReadFile(hostPath(acceptInstallRoot + "/" + rel))
		if readErr != nil {
			mismatches = append(mismatches, rel+"：读不到")
			continue
		}
		sum := sha256.Sum256(data)
		want := hex.EncodeToString(sum[:])
		got, present := filesObj.Get(rel)
		if !present || got != want {
			mismatches = append(mismatches, rel+"：sha256 对不上")
			continue
		}
	}
	if filesObj == nil {
		mismatches = append(mismatches, "manifest.files 不是对象")
	} else if filesObj.Len() != expectedCount {
		mismatches = append(mismatches, "files 条数 "+strconv.Itoa(filesObj.Len())+
			" != 目录里的 "+strconv.Itoa(expectedCount))
	}
	if countInt != expectedCount {
		mismatches = append(mismatches, "file_count "+strconv.Itoa(countInt)+
			" != 目录里的 "+strconv.Itoa(expectedCount))
	}
	check("③.2 真装一遍：file_count/files 与实际目录逐文件一致（sha256 手工复算 用 crypto/sha256）",
		len(mismatches) == 0, strings.Join(mismatches, "、"))

	// ③.3 install.json 落盘、且能被生产读回那条路读回来。
	problems := []string{}
	if _, statErr := os.Stat(hostPath(acceptInstallRoot + "/" + install.ManifestName)); statErr != nil {
		problems = append(problems, "install.json 不在盘上")
	}
	onDisk := install.EngineReadManifest(engine, acceptInstallRoot)
	if onDisk == nil {
		problems = append(problems, "EngineReadManifest 读不回")
	} else {
		if root, _ := onDisk.Get("root"); root != acceptInstallRoot {
			problems = append(problems, fmt.Sprintf("root=%v", root))
		}
		if version, _ := onDisk.Get("version"); version != "9.9.9" {
			problems = append(problems, fmt.Sprintf("version=%v", version))
		}
		if schema, _ := onDisk.Get("schema"); intOf2(schema) != 1 {
			problems = append(problems, fmt.Sprintf("schema=%v", schema))
		}
		if files := objectField(onDisk, "files"); files == nil || files.Len() != expectedCount {
			problems = append(problems, "读回后的 files 条数不对")
		}
	}
	check("③.3 install.json 落盘且能被 EngineReadManifest 读回（root/version/schema/files）",
		len(problems) == 0, strings.Join(problems, "、"))

	// ③.4 三个文件真的在：README.txt / uninstall.sh / manifest 记的启动器（**绝对路径**）。
	launcherValue, _ := manifest.Get("launcher")
	launcher, _ := launcherValue.(string)
	missing := []string{}
	for _, name := range []string{
		acceptInstallRoot + "/README.txt",
		acceptInstallRoot + "/uninstall.sh",
		launcher,
	} {
		if name == "" {
			missing = append(missing, "<launcher 为空>")
			continue
		}
		if _, statErr := os.Stat(hostPath(name)); statErr != nil {
			missing = append(missing, name)
		}
	}
	check("③.4 README.txt / uninstall.sh / manifest 记的启动器都真的在", len(missing) == 0,
		strings.Join(missing, "、"))
	if runtime.GOOS == "windows" {
		warn("③ 引擎启动器名按平台",
			"Windows 上是 DeployFix.cmd（POSIX 上是 deployfix）—— 本条按 manifest.launcher 判定落点，"+
				"两个名字都算在；启动器文件本身两种平台都已存在性验证")
	}

	// ③.5 装完必须验（用装好的运行时、干净环境）。
	ok, output := install.EngineVerifyInstall(engine, acceptInstallRoot, 120)
	check("③.5 EngineVerifyInstall 回 true（装后自检通过）", ok, output)

	// ③.6 状态：装了 / 完整 / missing 为空。
	status := install.EngineStatus(engine, acceptInstallRoot)
	installed, _ := status.Get("installed")
	healthy, _ := status.Get("healthy")
	missingValue, _ := status.Get("missing")
	missingList, _ := missingValue.([]any)
	check("③.6 EngineStatus installed==true、healthy==true、missing 为空",
		installed == true && healthy == true && len(missingList) == 0, renderJSON(status))

	// ③.7 回滚：装后自检失败 → 必须回错，且**整个安装根被删干净**。
	rollback := tempDeps(acceptEnv, failingVerifyRun, pathLog)
	rollbackErr := errorOnly(install.EngineInstall(rollback, acceptBundle,
		install.EngineInstallOptions{Runtime: acceptRuntime, Verify: true}))
	problems = []string{}
	if rollbackErr == nil {
		problems = append(problems, "自检失败却回了成功")
	} else {
		text := rollbackErr.Error()
		if !strings.Contains(text, "安装后自检失败") || !strings.Contains(text, "回滚") {
			problems = append(problems, "错误文本不是「安装后自检失败，已回滚」："+text)
		}
	}
	if _, statErr := os.Stat(hostPath(acceptInstallRoot)); statErr == nil {
		problems = append(problems, "回滚后安装根还在（半成品留给用户了）")
	}
	check("③.7 校验失败必须回滚：安装根被整个删干净（os.Stat 失败）", len(problems) == 0,
		strings.Join(problems, "、"))

	// ③.8 卸载 + `--purge`：安装根与数据目录都消失。
	if _, err := install.EngineInstall(engine, acceptBundle, install.EngineInstallOptions{
		Runtime: acceptRuntime, Verify: true}); err != nil {
		check("③.8 卸载 + --purge", false, "重装失败："+err.Error())
		return
	}
	mustWriteHost(acceptDataRoot+"/marker", "keep\n")
	purgeResult, purgeErr := install.EngineUninstall(engine, install.EngineUninstallOptions{
		Root: acceptInstallRoot, Purge: true})
	problems = []string{}
	if purgeErr != nil {
		problems = append(problems, purgeErr.Error())
	}
	if purgeResult == nil {
		problems = append(problems, "卸载结果为空")
	} else if purged, _ := purgeResult.Get("purged"); purged != true {
		problems = append(problems, "结果里 purged 不是 true")
	}
	if _, statErr := os.Stat(hostPath(acceptInstallRoot)); statErr == nil {
		problems = append(problems, "安装根还在")
	}
	if _, statErr := os.Stat(hostPath(acceptDataRoot)); statErr == nil {
		problems = append(problems, "数据目录还在（--purge 没生效）")
	}
	check("③.8 卸载 + --purge：安装根与数据目录都消失", len(problems) == 0,
		strings.Join(problems, "、"))

	// ③.9 卸载（**不** purge）绝不删数据目录。
	if _, err := install.EngineInstall(engine, acceptBundle, install.EngineInstallOptions{
		Runtime: acceptRuntime, Verify: true}); err != nil {
		check("③.9 卸载（不 purge）不删数据目录", false, "重装失败："+err.Error())
		return
	}
	mustWriteHost(acceptDataRoot+"/marker", "keep\n")
	_, keepErr := install.EngineUninstall(engine, install.EngineUninstallOptions{
		Root: acceptInstallRoot})
	problems = []string{}
	if keepErr != nil {
		problems = append(problems, keepErr.Error())
	}
	if _, statErr := os.Stat(hostPath(acceptInstallRoot)); statErr == nil {
		problems = append(problems, "安装根还在")
	}
	if _, statErr := os.Stat(hostPath(acceptDataRoot + "/marker")); statErr != nil {
		problems = append(problems, "数据目录（或 marker）被删了 —— 不 purge 时绝不许动它")
	}
	check("③.9 卸载（不 purge）不删数据目录（marker 还在）", len(problems) == 0,
		strings.Join(problems, "、"))

	// ③.10 客户端那一半：install（源目录含 DeployFix + client-bundle.json）→ status。
	clientRoot := acceptRootPosix + "/client-root"
	clientResult, clientErr := install.ClientInstall(engine, acceptClientSrc,
		install.ClientInstallOptions{Root: clientRoot, Verify: true, Timeout: 120})
	problems = []string{}
	if clientErr != nil {
		problems = append(problems, clientErr.Error())
	} else {
		if clientResult == nil {
			problems = append(problems, "结果为空")
		} else {
			if !engine.FS.IsFile(clientResult.Exe) {
				problems = append(problems, "装好的 exe 不在："+clientResult.Exe)
			}
			clientStatus := install.ClientStatus(engine, clientRoot)
			clientInstalled, _ := clientStatus.Get("installed")
			changedValue, _ := clientStatus.Get("changed_count")
			changedCount, _ := intOf(changedValue)
			if clientInstalled != true || changedCount != 0 {
				problems = append(problems, "ClientStatus 不对："+renderJSON(clientStatus))
			}
		}
	}
	check("③.10 客户端 install → ClientStatus（installed 且没有 changed）", len(problems) == 0,
		strings.Join(problems, "、"))

	// ③.11 客户端卸载 + `--purge`。
	uninstallResult, clientUninstallErr := install.ClientUninstall(engine,
		install.ClientUninstallOptions{Root: clientRoot, Purge: true})
	problems = []string{}
	if clientUninstallErr != nil {
		problems = append(problems, clientUninstallErr.Error())
	}
	if uninstallResult == nil {
		problems = append(problems, "卸载结果为空")
	} else if removed, _ := uninstallResult.Get("removed"); removed != true {
		problems = append(problems, "结果里 removed 不是 true")
	}
	if _, statErr := os.Stat(hostPath(clientRoot)); statErr == nil {
		problems = append(problems, "客户端安装根还在")
	}
	if _, statErr := os.Stat(hostPath(acceptDataRoot)); statErr == nil {
		problems = append(problems, "数据目录还在（--purge 没生效）")
	}
	check("③.11 客户端 ClientUninstall + --purge：安装根与数据目录都消失",
		len(problems) == 0, strings.Join(problems, "、"))

	// ③.12 落痕：真写过盘（闸门不是写死的）但**一个真子进程都没起**（Run 是假件）。
	check("③.12 真写过盘（WriteCalls>0）且零真子进程（ExternalCalls==0）",
		install.WriteCalls() > 0 && install.ExternalCalls() == 0,
		fmt.Sprintf("write=%d external=%d", install.WriteCalls(), install.ExternalCalls()))

	// ③.13 全程只在临时根里。
	checkPathConfinement("③.13 验收全程只在 os.MkdirTemp 的临时根里活动（路径账）")
}

// walkFiles 用**真 filepath.Walk** 数出临时根里的文件（相对路径、posix 形态、已排序）。
func walkFiles(rootPosix string) ([]string, error) {
	root := hostPath(rootPosix)
	out := []string{}
	err := filepath.Walk(root, func(current string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() {
			return nil
		}
		rel, relErr := filepath.Rel(root, current)
		if relErr != nil {
			return relErr
		}
		out = append(out, filepath.ToSlash(rel))
		return nil
	})
	sort.Strings(out)
	return out, err
}

// checkPathConfinement 断言**出现过的每一个路径**都在临时根下（含读面：清单/状态那些也要在）。
func checkPathConfinement(name string) {
	outside := []string{}
	for _, path := range pathLog.all() {
		if path == acceptRootPosix || strings.HasPrefix(path, acceptRootPosix+"/") {
			continue
		}
		outside = append(outside, path)
	}
	detail := "全部 " + strconv.Itoa(len(pathLog.all())) + " 条路径都在 " + acceptRootPosix + " 下"
	if len(outside) > 0 {
		shown := outside
		if len(shown) > 5 {
			shown = shown[:5]
		}
		detail = "落在临时根之外：" + strings.Join(shown, "、")
	}
	check(name, len(outside) == 0, detail)
}

// ── ④ 用户可见的期望值在真机上复算（逐字比对已提交金标）────────────────────

func checkGoldenRecompute(goldenDir string) {
	expected := loadObject(filepath.Join(goldenDir, "expected.json"))
	inputs := caseInputs(goldenDir)
	const goldenHome = "/home/tester"
	const goldenRoot = "/proj/root"
	if runtime.GOOS == "windows" {
		warn("④ 金标路径语义（Linux 生成）",
			"本组只把 `FS.Resolve` 换成 posix 词法（护栏判定本身仍是真实现）："+
				"否则 Windows 上 `/usr/local/lib` 会被解析成 `<cwd>\\usr\\local\\lib`，"+
				"同一条用例在两平台给出两个结论；其余注入点全是生产实现")
	}

	// ④.1 constants 的 26 项逐项对平。
	// 注意 `CLIENT_README`：金标里那一条是 regen **跑出来的那一份**
	// （`CI._readme(Path("/proj/root"), Path("/proj/root/app/DeployFix/DeployFix"))`），
	// 而 `Constants()` 里放的是**模板原文**（模块级常量本来就是模板）——
	// 所以这一条用**同一份入参**复算，其余 25 条与 `Constants()` 逐字比。
	want := goldenCase(expected, "constants")
	keys := make([]string, 0, len(want))
	for key := range want {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	constants := install.Constants()
	mismatches := []string{}
	for _, key := range keys {
		wantValue := want[key]
		if key == "CLIENT_README" {
			wantText, _ := wantValue.(string)
			gotText := maskHome(install.ClientReadme(goldenRoot,
				goldenRoot+"/app/DeployFix/DeployFix", goldenHome+"/.deployfix", false), goldenHome)
			if gotText != wantText {
				mismatches = append(mismatches, key+"："+diffText(wantText, gotText))
			}
			continue
		}
		gotValue, present := constants.Get(key)
		if !present {
			mismatches = append(mismatches, key+"：Constants() 里没有这一项")
			continue
		}
		if canonical(wantValue) != canonical(gotValue) {
			mismatches = append(mismatches, key+"："+diffText(canonical(wantValue), canonical(gotValue)))
		}
	}
	check("④.1 金标 constants 逐项对平（25 项键与值逐字比）",
		len(mismatches) == 0, strings.Join(head(mismatches, 6), "、"))

	// ④.2 键集：Go 侧与金标**逐键一致**（多一个少一个都红 —— 常量表就是契约）。
	goldenKeys := append([]string{}, keys...)
	sort.Strings(goldenKeys)
	goKeys := objectKeys(constants)
	missingKeys := difference(goldenKeys, goKeys)
	extraKeys := difference(goKeys, goldenKeys)
	problems := []string{}
	if len(missingKeys) > 0 {
		problems = append(problems, "Go 少了："+strings.Join(missingKeys, "、"))
	}
	if strings.Join(extraKeys, ",") != "" {
		problems = append(problems, "Go 多出来的不是那三道："+strings.Join(extraKeys, "、"))
	}
	check("④.2 constants 键集：Go 侧与金标逐键一致（多一个少一个都红）",
		len(problems) == 0, strings.Join(problems, "、"))

	// ④.3 三条（此处四条）`eng_root_allowed_*` 的错误文本与真实现**逐字**相同。
	engineBase := posixDeps(map[string]string{
		"HOME":                   acceptHome,
		"XDG_DATA_HOME":          "",
		"LOCALAPPDATA":           "",
		"DEPLOYFIX_INSTALL_ROOT": "",
	}, fakeRun)
	problems = []string{}
	for _, id := range []string{"eng_root_allowed_usr", "eng_root_allowed_opt_exact",
		"eng_root_allowed_too_shallow", "eng_root_allowed_slash"} {
		row := goldenCase(expected, id)
		wantMessage, _ := row["message"].(string)
		root := stringField(inputs[id], "root")
		err := install.EngineCheckRootAllowed(engineBase, root)
		switch {
		case err == nil:
			problems = append(problems, id+"：竟然通过了")
		case err.Error() != wantMessage:
			problems = append(problems, id+"："+diffText(wantMessage, err.Error()))
		case !install.IsInstallError(err):
			problems = append(problems, id+"：不是 InstallError")
		}
	}
	check("④.3 四条 eng_root_allowed_* 的错误文本与金标逐字相同（且是 InstallError）",
		len(problems) == 0, strings.Join(problems, "、"))

	// ④.4 两条"通过"的那半边（大小写不归一 / 普通用户目录）。
	problems = []string{}
	for _, id := range []string{"eng_root_allowed_ok", "eng_root_allowed_case_not_folded"} {
		root := stringField(inputs[id], "root")
		if err := install.EngineCheckRootAllowed(engineBase, root); err != nil {
			problems = append(problems, id+"：不该拒绝（"+err.Error()+"）")
		}
	}
	check("④.4 两条 eng_root_allowed_* 通过的那半边与金标一致（金标 ok=true）",
		len(problems) == 0, strings.Join(problems, "、"))

	// ④.5 两条默认安装根：与 `install.EngineDefaultRoot` 在同一份假 environ 下逐字相同。
	// 金标里的 `<HOME>` 是**掩码**（regen 把跑金标那台机器的 home 换掉了），
	// 所以比对前把临时 home 也掩成同一个占位符。
	absentEnv := []string{"eng_root_home_xdg_absent"}
	wantAbsent := goldenResultText(expected, absentEnv[0])
	gotAbsent := install.EngineDefaultRoot(posixDeps(map[string]string{
		"HOME":                   acceptHome,
		"XDG_DATA_HOME":          "",
		"DEPLOYFIX_INSTALL_ROOT": "",
	}, fakeRun), "linux")
	okAbsent := maskHome(gotAbsent, acceptHome) == wantAbsent
	wantOverride := goldenResultText(expected, "eng_root_override")
	gotOverride := install.EngineDefaultRoot(posixDeps(map[string]string{
		"HOME":                   acceptHome,
		"DEPLOYFIX_INSTALL_ROOT": "/custom/root",
	}, fakeRun), "linux")
	okOverride := gotOverride == wantOverride
	check("④.5 eng_root_home_xdg_absent / eng_root_override 与 EngineDefaultRoot 逐字相同",
		okAbsent && okOverride,
		"xdg_absent got="+maskHome(gotAbsent, acceptHome)+" want="+wantAbsent+
			" / override got="+gotOverride+" want="+wantOverride)

	// ④.6 两份护栏的差异对账：`/USR/local` 客户端那份（做小写归一）必须报错，
	// 引擎那份（不归一）必须通过 —— 这是"两份名单的差异是契约"的正面对账。
	root := stringField(inputs["cli_root_allowed_case_folded"], "root")
	wantMessage, _ := goldenCase(expected, "cli_root_allowed_case_folded")["message"].(string)
	clientErr := install.ClientCheckRootAllowed(engineBase, root)
	problems = []string{}
	if clientErr == nil {
		problems = append(problems, "客户端那份竟然放过了 "+root)
	} else {
		var typed *install.ClientInstallError
		if !errors.As(clientErr, &typed) {
			problems = append(problems, "不是 ClientInstallError")
		}
		if clientErr.Error() != wantMessage {
			problems = append(problems, "客户端文本："+diffText(wantMessage, clientErr.Error()))
		}
	}
	if err := install.EngineCheckRootAllowed(engineBase, root); err != nil {
		problems = append(problems, "引擎那份竟然拒绝了："+err.Error())
	}
	check("④.6 cli_root_allowed_case_folded：客户端归一后拒绝、引擎那份通过（护栏差异对账）",
		len(problems) == 0, strings.Join(problems, "、"))
}

// ── ⑤ 有意差异与未迁移（如实登记，不许伪装 PASS）────────────────────────────

func checkNotMigrated() {
	// ⑤.1 `install(from_uv=True)`：**第十二批 V 轨它落地了** —— 判据从"响亮报未迁移"
	// 改成三条**如实的行为**判据（销账之后，"这一步没做"只剩闸门那一档）：
	//
	//	⑤.1a 闸门关着 ⇒ "未执行（闸门未开：…）"，**一个字节都不落**；
	//	⑤.1b 闸门开着但找不到 `uv` ⇒ 逐字文案（**不是** NotMigratedError）；
	//	⑤.1c `uv python install` 成功但 `uv python find` 给的地址不可用 ⇒ 逐字文案。
	problems := []string{}
	engine := tempDeps(acceptEnv, fakeRun, pathLog)
	uvRoot := acceptRootPosix + "/uv-root"

	// ⚠ **闸门必须在构造时就关**：`install.System()` 的每个原语都在**构造时捕获**
	// `getenv`，事后改 `Deps.GateEnv` 是改不动的（这正是"闸门挂在生产原语上、
	// 而不是挂在业务层"的必然结果，§10.4 第 108 条）⇒ 用 `tempDepsClosed` 另装一份。
	closedDeps := tempDepsClosed(acceptEnv, fakeRun)
	closedErr := errorOnly(install.EngineInstall(closedDeps, acceptBundle, install.EngineInstallOptions{
		Root: uvRoot, Runtime: acceptRuntime, FromUV: true, Verify: true}))
	if closedErr == nil {
		problems = append(problems, "闸门关着时 from_uv=True 竟然回了成功")
	} else if !install.IsGateClosed(closedErr) {
		problems = append(problems, "闸门关着时不是闸门错误："+closedErr.Error())
	}
	if _, statErr := os.Stat(hostPath(uvRoot)); statErr == nil {
		problems = append(problems, "闸门关着却落了盘")
	}
	check("⑤.1a install(from_uv=True) 闸门关着 ⇒ 未执行、零落盘", len(problems) == 0,
		strings.Join(problems, "、"))

	noUvDeps := tempDeps(acceptEnv, fakeRun, pathLog)
	noUvDeps.Which = func(string) string { return "" }
	noUvErr := errorOnly(install.EngineInstall(noUvDeps, acceptBundle, install.EngineInstallOptions{
		Root: uvRoot, Runtime: acceptRuntime, FromUV: true, Verify: true}))
	problems = []string{}
	if noUvErr == nil {
		problems = append(problems, "找不到 uv 竟然回了成功（= 静默假成功）")
	} else if install.IsNotMigrated(noUvErr) {
		problems = append(problems, "还报未迁移（这一条已经落地了）："+noUvErr.Error())
	} else if !strings.Contains(noUvErr.Error(), "未找到 uv：请先安装 uv") {
		problems = append(problems, "文案不是参考实现那一句："+noUvErr.Error())
	}
	if _, statErr := os.Stat(hostPath(uvRoot)); statErr == nil {
		problems = append(problems, "找不到 uv 却落了盘")
	}
	check("⑤.1b install(from_uv=True) 找不到 uv ⇒ 逐字文案、零落盘", len(problems) == 0,
		strings.Join(problems, "、"))

	// fakeRun 对 `uv python install 3.12` 回 0、对 `uv python find 3.12` 回空输出 ⇒
	// 落进"解释器不可用"那一档（`repr` 形状：`''`）。
	unusableDeps := tempDeps(acceptEnv, fakeRun, pathLog)
	unusableDeps.Which = func(name string) string {
		if name == "uv" {
			return "/usr/local/bin/uv"
		}
		return ""
	}
	unusableErr := errorOnly(install.EngineInstall(unusableDeps, acceptBundle, install.EngineInstallOptions{
		Root: uvRoot, Runtime: acceptRuntime, FromUV: true, Verify: true}))
	problems = []string{}
	if unusableErr == nil {
		problems = append(problems, "解释器不可用竟然回了成功")
	} else if !strings.Contains(unusableErr.Error(), "uv 报告的解释器不可用：''") {
		problems = append(problems, "文案不是参考实现那一句："+unusableErr.Error())
	}
	if _, statErr := os.Stat(hostPath(uvRoot)); statErr == nil {
		problems = append(problems, "解释器不可用却落了盘")
	}
	check("⑤.1c install(from_uv=True) 解释器不可用 ⇒ 逐字文案、零落盘", len(problems) == 0,
		strings.Join(problems, "、"))
	warn("⑤.1 真机证据（真 uv + 真出网）",
		"本程序只走注入的假件（不起真子进程、不出网）；真跑 `uv python install/find 3.12` "+
			"的真机判据在 `acceptance/64`（显式开闸、只跑一次）")

	// ⑤.2 `install(shortcut=True)`：**第十二批 V 轨它也落地了**。
	//
	// ⚠ **这里绝不许真写用户桌面**：Windows 上快捷方式的真机回读判据在
	// `acceptance/64`（它把 `DesktopDir` 与 `APPDATA` 都**注入到临时目录**、
	// 并且显式开两道闸门）。本程序这一条只钉**闸门关着时的零落点**：
	// 桌面/开始菜单是**安装根之外**，闸门没开就必须"未执行 + 一个文件都不建"。
	shortcutRoot := acceptRootPosix + "/shortcut-root"
	// ⚠ **写盘那道必须开着**：`ClientInstall` 先写一堆文件（安装根本身），一路走到
	// `shortcut=True` 那一步才轮得到捷径闸门 —— 全关的话第一个红的是**写盘**那道
	// （实测：`写盘未执行（闸门未开：DEPLOYFIX_INSTALL_ALLOW_WRITE=1）`），
	// 那验的就不是这一条想验的东西了。所以这里**精确摆**：写盘开、捷径关。
	closedShortcutDeps := tempDepsWithGate(acceptEnv, fakeRun, func(name string) string {
		if name == install.EnvAllowWrite {
			return "1"
		}
		return ""
	})
	_, shortcutErr := install.ClientInstall(closedShortcutDeps, acceptClientSrc,
		install.ClientInstallOptions{Root: shortcutRoot, Shortcut: true, Verify: false, Timeout: 120})
	problems = []string{}
	if runtime.GOOS == "windows" {
		if shortcutErr == nil {
			problems = append(problems, "Windows 上闸门关着却装成功了")
		} else if !strings.Contains(shortcutErr.Error(), install.EnvAllowShortcut) {
			problems = append(problems, "不是捷径闸门的错误："+shortcutErr.Error())
		}
	} else {
		if shortcutErr != nil {
			problems = append(problems, "非 Windows 上不该报错（参考实现只 say 一句）："+shortcutErr.Error())
		}
	}
	check("⑤.2 client install(shortcut=True)：Windows 闸门关着 ⇒ 点名闸门 + 零落点 / POSIX 不报错",
		len(problems) == 0, strings.Join(problems, "、"))
	if runtime.GOOS != "windows" && shortcutErr == nil {
		// 收干净（这一步不是被验对象；失败也不影响上面的结论）。
		_, _ = install.ClientUninstall(engine, install.ClientUninstallOptions{Root: shortcutRoot})
	}

	// ⑤.3 `UnregisterARP()` 的**父层装配缺省**如实回未迁移（真实现由调用方装配注入）。
	//
	// **订正（第六批合并轮）**：这一条以前叫"Windows ARP 条目清理未迁移"。实情是
	// 真实现早在 `internal/install/win/arp.go`（P4 第五块），父层拿不到它只是因为
	// **包环**（`win` 已经 import 本层）⇒ 正解是"谁装配谁注入"（`win.System`）。
	// 这里断言的是**装配缺省仍然响亮**：没被注入时绝不许静默成功。
	closed := install.System(install.SystemOptions{GateEnv: func(string) string { return "" }})
	arpErr := closed.UnregisterARP()
	problems = []string{}
	if arpErr == nil {
		problems = append(problems, "竟然回了 nil（= 静默假成功）")
	} else if !install.IsNotMigrated(arpErr) {
		problems = append(problems, "不是 NotMigratedError："+arpErr.Error())
	}
	check("⑤.3 Deps.UnregisterARP() 的父层装配缺省响亮回未迁移且能被 IsNotMigrated 认出",
		len(problems) == 0, strings.Join(problems, "、"))
	warn("⑤ Windows ARP 条目清理：真实现已迁、由调用方装配注入",
		"真实现在 `internal/install/win/arp.go`，生产装配点 `win.System` 用 "+
			"`wireParentUnregisterARP` 覆盖本层 `Deps.UnregisterARP`（父层直接 import 会成环）；"+
			"本层 `System()` 留的那份是**装配缺省**，没被注入时回 NotMigratedError —— "+
			"install.ClientUninstall 在 os.name==nt 时照参考实现 contextlib.suppress 的口径吞掉它，"+
			"绝不假装做过。跨包守卫见 `internal/install/win/system_internal_test.go`")

	// ⑤.4 连 ⑤ 一起再核一次路径账。
	checkPathConfinement("⑤.4 未迁移那几条也没在临时根之外落任何东西（路径账）")
}

// ── ③ 的正面证据：不写 PATH、不改注册表 ────────────────────────────────────

func checkNoUserEnvironmentTouched() {
	constants := install.Constants()
	problems := []string{}

	// 客户端 README 由 `ClientReadme` **现算**（参考实现里它就是一个函数，
	// 不是模块级常量 —— 所以它不在这张常量表里；金标那一份输出由 install 用例冻住）。
	clientReadme := install.ClientReadme("/proj/root",
		"/proj/root/app/DeployFix/DeployFix", "/home/tester/.deployfix", false)
	if !strings.Contains(clientReadme, "不写注册表") || !strings.Contains(clientReadme, "不改 PATH") {
		problems = append(problems, "ClientReadme 里没有「不写注册表 / 不改 PATH」这两句")
	}

	engineReadme := install.EngineReadme("/proj/root", "/usr/bin/python3")
	for _, phrase := range []string{"没有写进 PATH", "想全局可用，自己执行（示例）"} {
		if !strings.Contains(engineReadme, phrase) {
			problems = append(problems, "EngineReadme 里没有「"+phrase+"」")
		}
	}
	// README 里出现 PATH 的行**必须都是"给用户复制的命令"那一段**（只给命令，不代跑）。
	for _, line := range strings.Split(engineReadme, "\n") {
		if !strings.Contains(line, "PATH") {
			continue
		}
		trimmed := strings.TrimSpace(line)
		allowed := strings.HasPrefix(trimmed, "没有写进 PATH") ||
			strings.HasPrefix(trimmed, "echo 'export PATH=") ||
			strings.HasPrefix(trimmed, "setx PATH")
		if !allowed {
			problems = append(problems, "EngineReadme 里有一行不只是「给命令」："+trimmed)
		}
	}
	// 启动器里不许有**写 PATH 的动作**（注意 `CDPATH=` 不是写 PATH —— `\b` 把它排除掉了）。
	if hit := pathWriteHit(fmt.Sprint(mustValue(constants, "ENGINE_LAUNCHER_SH"))); hit != "" {
		problems = append(problems, "ENGINE_LAUNCHER_SH 里有写 PATH 的动作："+hit)
	}
	if hit := pathWriteHit(fmt.Sprint(mustValue(constants, "ENGINE_LAUNCHER_CMD"))); hit != "" {
		problems = append(problems, "ENGINE_LAUNCHER_CMD 里有写 PATH 的动作："+hit)
	}
	// 全层的**函数名 / 常量名**里不许出现 PATH 写入或 registry。
	names := append([]string{}, install.NotMigratedFunctions()...)
	for _, field := range constants.Fields() {
		names = append(names, field.Key)
	}
	for _, name := range names {
		if strings.Contains(name, "PATH") || strings.Contains(strings.ToLower(name), "registry") {
			problems = append(problems, "名字里带 PATH 写入 / registry："+name)
		}
	}
	check("③.14 不写 PATH、不改注册表：README 只给可复制命令、全层名字里没有 PATH 写入或 registry",
		len(problems) == 0, strings.Join(problems, "、"))
}

// ── 掩码自查 ────────────────────────────────────────────────────────────────

func checkMasking(goldenDir string) {
	raw, err := os.ReadFile(filepath.Join(goldenDir, "expected.json"))
	if err != nil {
		check("④.7 读 expected.json", false, err.Error())
		return
	}
	text := string(raw)
	secrets := []string{}
	if home, err := os.UserHomeDir(); err == nil {
		secrets = append(secrets, home)
	}
	if user := os.Getenv("USERNAME") + os.Getenv("USER"); user != "" {
		secrets = append(secrets, user)
	}
	if host, err := os.Hostname(); err == nil {
		secrets = append(secrets, host)
	}
	leaked := []string{}
	for _, secret := range secrets {
		if len(secret) >= 4 && strings.Contains(text, secret) {
			leaked = append(leaked, "<敏感值 "+strconv.Itoa(len(secret))+" 字符>")
		}
	}
	check("④.7 已提交金标里没有这台机器的 home/用户名/主机名", len(leaked) == 0,
		strings.Join(leaked, "、"))
	check("④.8 掩码真的生效过（金标里出现过 <HOME>）", strings.Contains(text, "<HOME>"), "")
}

// ── 小工具 ──────────────────────────────────────────────────────────────────

// loadObject 读 JSON（读不到就**当场 exit** —— 别让它伪装成"这一项通过"）。
func loadObject(path string) map[string]any {
	raw, err := os.ReadFile(path)
	if err != nil {
		fmt.Println("FAIL  读金标（请在仓库根跑：本程序认相对路径）:", err)
		os.Exit(1)
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		fmt.Println("FAIL  解析金标:", err)
		os.Exit(1)
	}
	return out
}

// goldenCase 取某条用例的 `result`（必须是对象；取不到 → 当场 exit，别静默成 nil）。
func goldenCase(expected map[string]any, id string) map[string]any {
	cases, _ := expected["cases"].(map[string]any)
	row, ok := cases[id].(map[string]any)
	if !ok {
		fmt.Println("FAIL  金标里没有用例:", id)
		os.Exit(1)
	}
	result, ok := row["result"].(map[string]any)
	if !ok {
		fmt.Println("FAIL  金标用例没有 result 对象:", id)
		os.Exit(1)
	}
	return result
}

// goldenResultText 取某条用例的 `result`（必须是字符串）。
func goldenResultText(expected map[string]any, id string) string {
	cases, _ := expected["cases"].(map[string]any)
	row, ok := cases[id].(map[string]any)
	if !ok {
		fmt.Println("FAIL  金标里没有用例:", id)
		os.Exit(1)
	}
	text, ok := row["result"].(string)
	if !ok {
		fmt.Println("FAIL  金标用例的 result 不是字符串:", id)
		os.Exit(1)
	}
	return text
}

// caseInputs 把 cases.json 折成 id → 用例（要拿 root 这类入参）。
func caseInputs(goldenDir string) map[string]map[string]any {
	raw := loadObject(filepath.Join(goldenDir, "cases.json"))
	rows, _ := raw["cases"].([]any)
	out := map[string]map[string]any{}
	for _, item := range rows {
		row, ok := item.(map[string]any)
		if !ok {
			continue
		}
		id, _ := row["id"].(string)
		if id != "" {
			out[id] = row
		}
	}
	return out
}

func stringField(row map[string]any, key string) string {
	text, _ := row[key].(string)
	return text
}

// maskHome 复刻 regen 的掩码（把 home 换成金标里的占位符）。
func maskHome(text string, home string) string {
	if home == "" {
		return text
	}
	return strings.ReplaceAll(text, home, "<HOME>")
}

// canonical 把值折成可比形态（JSON 文本：整数 / 列表 / 字符串一视同仁）。
func canonical(value any) string {
	raw, err := json.Marshal(value)
	if err != nil {
		return fmt.Sprintf("!err:%v", err)
	}
	return string(raw)
}

func objectField(obj *pyjson.Object, key string) *pyjson.Object {
	if obj == nil {
		return nil
	}
	value, _ := obj.Get(key)
	typed, _ := value.(*pyjson.Object)
	return typed
}

func mustValue(obj *pyjson.Object, key string) any {
	value, _ := obj.Get(key)
	return value
}

// pathWritePattern 只认**真的写 PATH 的动作**（`\b` 把 `CDPATH=` 这种排除掉）：
// 赋值 / `setx` / `export PATH` / Windows API。**只是提到** PATH 的那句话不算动作。
var pathWritePattern = regexp.MustCompile(`(?i)(\bPATH=|\bsetx\b|export[ \t]+PATH|SetEnvironmentVariable)`)

// pathWriteHit 回第一个命中的写 PATH 动作（没有则空串）。
func pathWriteHit(text string) string {
	if found := pathWritePattern.FindString(text); found != "" {
		return found
	}
	return ""
}

func objectKeys(obj *pyjson.Object) []string {
	out := []string{}
	if obj == nil {
		return out
	}
	for _, field := range obj.Fields() {
		out = append(out, field.Key)
	}
	sort.Strings(out)
	return out
}

func difference(left []string, right []string) []string {
	seen := map[string]bool{}
	for _, item := range right {
		seen[item] = true
	}
	out := []string{}
	for _, item := range left {
		if !seen[item] {
			out = append(out, item)
		}
	}
	sort.Strings(out)
	return out
}

func head(items []string, limit int) []string {
	if limit >= 0 && len(items) > limit {
		return items[:limit]
	}
	return items
}

func intOf(value any) (int, bool) {
	switch typed := value.(type) {
	case int:
		return typed, true
	case int64:
		return int(typed), true
	case float64:
		return int(typed), true
	case json.Number:
		if number, err := typed.Int64(); err == nil {
			return int(number), true
		}
	}
	return 0, false
}

func intOf2(value any) int {
	number, _ := intOf(value)
	return number
}

// renderJSON 把保序对象印成可比文本（详情用）。
func renderJSON(value any) string {
	if value == nil {
		return "<nil>"
	}
	text, err := pyjson.Indent(value, "  ")
	if err != nil {
		return fmt.Sprintf("%v", value)
	}
	return text
}

// diffText 报出**首处差异**（比"两个长串不相等"有用得多）。
func diffText(want string, got string) string {
	for index := 0; index < len(want) && index < len(got); index++ {
		if want[index] != got[index] {
			return "首处差异在 " + strconv.Itoa(index) + "：" +
				quoteAround(want, index) + " vs " + quoteAround(got, index)
		}
	}
	return "长度不同：" + strconv.Itoa(len(want)) + " vs " + strconv.Itoa(len(got))
}

func quoteAround(text string, index int) string {
	from := index - 20
	if from < 0 {
		from = 0
	}
	to := index + 20
	if to > len(text) {
		to = len(text)
	}
	return strconv.Quote(text[from:to])
}
