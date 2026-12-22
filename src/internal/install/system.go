package install

import (
	"archive/zip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"deployfix/src/internal/artifacts"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/shellenv"
)

// 生产装配 —— 把 `Deps` 的 21 个注入点接上**真实现**（照 `internal/release` /
// `internal/install/linux` 的模式：装配集中在一处 + `Require()` 逐项点名 + 守卫单测）。
//
// **闸门挂在生产原语上**：
//
//	FS 的**写面** + `Mkdtemp`        DEPLOYFIX_INSTALL_ALLOW_WRITE
//	Run                              DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS
//
// 关着时原语自己也不许被绕过（第二道保险）：写面回 `ErrWriteGateClosed`、
// `Run` 回 `ErrSubprocessGateClosed`。业务层的"进门第一步"另有一道判定，
// 保证用户看到的是"这一步没做"而不是"目录已存在且不是本安装器的目录"（那是**另一个**结论）。
//
// 落痕哨兵 `ExternalCalls()` / `WriteCalls()` 关着时恒 0。

// SystemOptions 是生产装配里"由调用方决定"的部分。
type SystemOptions struct {
	// GateEnv 读闸门环境（nil → `os.Getenv`）。单测/验收传"全空"以**只跑闸门关着的那条路**。
	GateEnv func(string) string
}

// System 是**生产用**的 `Deps`（18 个注入点全部接上真实现）。
func System(opts SystemOptions) Deps {
	getenv := opts.GateEnv
	if getenv == nil {
		getenv = os.Getenv
	}
	return Deps{
		FS:          systemFS{getenv: getenv},
		ZIP:         systemZIP{},
		Run:         systemRun(getenv),
		Which:       systemWhich,
		Environ:     getenv,
		HomeDir:     osUserHomeDir,
		Platform:    func() string { return runtime.GOOS },
		OSName:      func() string { return osName() },
		Executable:  osExecutable,
		Frozen:      func() bool { return false },
		TempDir:     os.TempDir,
		Mkdtemp:     gatedMkdtemp(getenv),
		GMTime:      func() time.Time { return time.Now().UTC() },
		Strftime:    StrftimeC,
		PlatformKey: func() string { return artifacts.PlatformKey("", "") },
		UnregisterARP: func() error {
			// **装配缺省**（不是"没迁"）：真实现已经在 `internal/install/win/arp.go`，
			// 由**调用方装配处**注入（生产装配点 = `win.System`，见那里的
			// `wireParentUnregisterARP`）—— 因为本层 import `internal/install/win` 会成环
			// （`win` 已经 import 本层）。
			// 谁直接用 `install.System()` 而没覆盖这个字段，就拿到这句**响亮**的话，
			// 而不是一个静默成功的空壳（§10.4 第 75 条）。
			return &NotMigratedError{
				Function: "win_setup.unregister_arp",
				Depends:  "调用方装配注入（生产装配点 = `internal/install/win.System`）",
				Why: "父层**拿不到** ARP 删除面：`internal/install/win` 已经 import 本层，" +
					"反过来 import 它就是一个包环（Go 不允许）⇒ 由调用方在装配处覆盖。" +
					"自造第二份删除实现同样是错的（D29）",
			}
		},
		ErrorType: systemErrorType,
		GateEnv:   getenv,
		// **桌面目录（只读原语，不挂闸门）**：问 Windows 已知文件夹 API，拿不到再拼路径。
		DesktopDir: systemDesktopDir(getenv, osUserHomeDir),
		// **建捷径（本层唯一一处越界写）**：生产实现自己查两道闸门。
		ShortcutWrite: systemShortcutWrite(getenv),
		// **分发包形态（只读）**：读 `bundle.json` 里的 runtime / platforms / entrypoints。
		// 只读不挂闸门（读一眼清单不改机器）；认不出来（缺文件 / 不是 JSON）时回 ok=false，
		// 调用方就退回参考实现那条"Python 引擎包"的路。
		BundleForm: systemBundleForm,
		// **覆盖安装会删掉什么（只读）**：v0.56.183 起 --dry-run 与安装时那句话都过它，
		// 说的是同一件事（整根清空 + 其中哪些不是我们铺的）。
		WipeNotice: func(target string) (WipeNotice, bool) {
			return WipeNoticeFor(Deps{FS: systemFS{getenv: getenv}}, target)
		},
	}.Require()
}

// systemBundleForm 是 `Deps.BundleForm` 的生产实现：把 `bundle.json` 读出来，
// 只取这一层要用的那几格（runtime / entrypoints / platforms）。
//
// 两条实现细节（都是"别在这里造第二个结论"）：
//
//   - **目录与 zip 两种源都认**（与 `extractBundle` 同形）——安装源可以是"已摊开的目录"；
//   - 读不出来（缺文件 / JSON 坏）时回 **ok=false**，而不是回一个"空形态"：
//     后者会让调用方以为"这是个没有 platforms 的包"，从而按 `entrypoints` 猜出错误的平台。
//     回 false 的语义是"**认不出形态**" ⇒ 走参考实现那一份（它只需要 Python 包那一套）。
func systemBundleForm(bundle string) (BundleForm, bool) {
	form := BundleForm{Platforms: map[string]string{}}
	var text string
	if info, err := os.Stat(bundle); err == nil && info.IsDir() {
		raw, readErr := os.ReadFile(filepath.Join(bundle, BundleManifest))
		if readErr != nil {
			return BundleForm{}, false
		}
		text = string(raw)
	} else {
		archive, err := zip.OpenReader(bundle)
		if err != nil {
			return BundleForm{}, false
		}
		defer func() { _ = archive.Close() }()
		found := false
		for _, entry := range archive.File {
			if entry.Name != BundleManifest {
				continue
			}
			handle, openErr := entry.Open()
			if openErr != nil {
				return BundleForm{}, false
			}
			raw, readErr := io.ReadAll(handle)
			_ = handle.Close()
			if readErr != nil {
				return BundleForm{}, false
			}
			text, found = string(raw), true
			break
		}
		if !found {
			return BundleForm{}, false
		}
	}
	obj, decodeErr := pyjson.DecodeObject([]byte(stripBOM(text)))
	if decodeErr != nil {
		return BundleForm{}, false
	}
	form.Version = pyStr(obj, "version")
	form.Runtime = pyStr(obj, "runtime")
	if entrypoints := objOf(mustGet(obj, "entrypoints")); entrypoints != nil {
		form.PosixEntry = pyStr(entrypoints, "posix")
		form.WindowsEntry = pyStr(entrypoints, "windows")
	}
	if platforms := objOf(mustGet(obj, "platforms")); platforms != nil {
		for _, field := range platforms.Fields() {
			if name := pyStrOf(field.Value); name != "" {
				form.Platforms[field.Key] = name
			}
		}
	}
	return form, true
}

// ── 平台自身信息 ────────────────────────────────────────────────────────────

// osName 复刻 `os.name`（`nt` / `posix`）。
func osName() string {
	if runtime.GOOS == "windows" {
		return "nt"
	}
	return "posix"
}

// osExecutable 复刻 `sys.executable`。
func osExecutable() string {
	path, err := os.Executable()
	if err != nil {
		return ""
	}
	return path
}

// osUserHomeDir 复刻 `Path.home()`（`os.UserHomeDir` 的薄封装）。
func osUserHomeDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return home
}

// ── 子进程原语（生产实现；挂子进程闸门）────────────────────────────────────

// systemRun 生产子进程原语（**闸门挂在它身上**：关着时一个进程都不起）。
//
// **子进程只能从 `internal/proc` 起**（源码守卫 `TestNoBareExecOutsideProcPackage`）——
// 容错解码 + 隐藏控制台 + 超时 + 杀子进程只有那一处实现。
func systemRun(getenv func(string) string) RunFunc {
	return func(argv []string, options RunOptions) (*RunResult, error) {
		if GateClosedSubprocess(getenv) {
			return nil, ErrSubprocessGateClosed
		}
		if len(argv) == 0 {
			return nil, errors.New("install: 空 argv")
		}
		externalCalls.Add(1)
		return runText(argv, options)
	}
}

// gatedMkdtemp 造临时目录（`tempfile.mkdtemp(prefix=…)`）—— **也是写盘**，同样挂闸门。
func gatedMkdtemp(getenv func(string) string) func(string) (string, error) {
	return func(prefix string) (string, error) {
		if GateClosedWrite(getenv) {
			return "", ErrWriteGateClosed
		}
		writeCalls.Add(1)
		return os.MkdirTemp("", prefix)
	}
}

// ── zip 原语（只读，不挂闸门）──────────────────────────────────────────────

// systemZIP 是 `zipfile.ZipFile` 的生产对位。
//
// **实现说明**：`Read` 每次重开一次包（参考实现是同一个句柄上 `zf.open(info)`）。
// 判据（条目名 / 权限位 / 条目字节）两侧完全一致；安装包只有几 MB，
// 换来的是"不缓存句柄、不泄漏 fd"（Go 侧没有 `with` 语句）。
type systemZIP struct{}

func (systemZIP) Infolist(archive string) ([]ZIPEntry, error) {
	reader, err := zip.OpenReader(osPath(archive))
	if err != nil {
		return nil, err
	}
	defer func() { _ = reader.Close() }()
	out := make([]ZIPEntry, 0, len(reader.File))
	for _, item := range reader.File {
		out = append(out, ZIPEntry{
			Filename:     item.Name,
			IsDir:        item.FileInfo().IsDir(),
			ExternalAttr: item.ExternalAttrs,
		})
	}
	return out, nil
}

func (systemZIP) Read(archive string, filename string) ([]byte, error) {
	reader, err := zip.OpenReader(osPath(archive))
	if err != nil {
		return nil, err
	}
	defer func() { _ = reader.Close() }()
	for _, item := range reader.File {
		if item.Name != filename {
			continue
		}
		handle, err := item.Open()
		if err != nil {
			return nil, err
		}
		defer func() { _ = handle.Close() }()
		return io.ReadAll(handle)
	}
	return nil, os.ErrNotExist
}

// ── 文件系统原语（生产实现；写面挂写闸门）──────────────────────────────────

// systemFS 是这一层的生产文件系统原语：读面不挂闸门；**写面挂写闸门**，
// 关着时一个字节都不落盘（`ErrWriteGateClosed`，点名环境变量）。
type systemFS struct {
	getenv func(string) string
}

// 源码守卫要求 `os.Chmod` 的权限位是 `os.FileMode`。
func fileModeOf(mode uint32) os.FileMode { return os.FileMode(mode & 0o777) }

// osPath 把这一层的 posix 契约形态换回宿主形态（Windows 需要反斜杠）。
//
// 这一层的**业务变量一律 posix**（路径会进契约：`calls` 里的每一次读写、
// `install.json` 的 `root`/`exe`/`files` 键），只有真正碰机器的那一刻才换回来。
func osPath(path string) string {
	if filepath.Separator == '/' {
		return path
	}
	return filepath.FromSlash(path)
}

// contractPath 是反向的一半：把宿主路径换回 posix 契约形态。
func contractPath(path string) string {
	if filepath.Separator == '/' {
		return path
	}
	return filepath.ToSlash(path)
}

func (f systemFS) IsFile(path string) bool {
	info, err := os.Stat(osPath(path))
	return err == nil && info.Mode().IsRegular()
}

func (f systemFS) IsDir(path string) bool {
	info, err := os.Stat(osPath(path))
	return err == nil && info.IsDir()
}

func (f systemFS) Exists(path string) bool {
	_, err := os.Stat(osPath(path))
	return err == nil
}

func (f systemFS) StatSize(path string) (int64, bool) {
	info, err := os.Stat(osPath(path))
	if err != nil || info.IsDir() {
		return 0, false
	}
	return info.Size(), true
}

func (f systemFS) ReadBytes(path string) ([]byte, error) { return os.ReadFile(osPath(path)) }

func (f systemFS) ReadText(path string) (string, error) {
	data, err := os.ReadFile(osPath(path))
	if err != nil {
		return "", err
	}
	return strings.ToValidUTF8(string(data), "\uFFFD"), nil
}

// SHA256Stream 复刻 `_sha256(path)`：`open("rb")` + 分块读。
//
// 判据只有"文件字节的 sha256"（分块大小不进契约）；生产侧一次读完，
// 与 `internal/release.SHA256File` 是同一件事（那一份没有注入面，本层这一份有）。
func (f systemFS) SHA256Stream(path string) (string, error) {
	data, err := os.ReadFile(osPath(path))
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}

func (f systemFS) WriteText(path string, text string) error {
	if GateClosedWrite(f.getenv) {
		return ErrWriteGateClosed
	}
	writeCalls.Add(1)
	return os.WriteFile(osPath(path), []byte(text), 0o644)
}

func (f systemFS) WriteStream(path string, data []byte) error {
	if GateClosedWrite(f.getenv) {
		return ErrWriteGateClosed
	}
	writeCalls.Add(1)
	return os.WriteFile(osPath(path), data, 0o644)
}

func (f systemFS) MkdirAll(path string) error {
	if path == "" {
		return nil
	}
	if GateClosedWrite(f.getenv) {
		return ErrWriteGateClosed
	}
	writeCalls.Add(1)
	return os.MkdirAll(osPath(path), 0o755)
}

func (f systemFS) Chmod(path string, mode uint32) error {
	if GateClosedWrite(f.getenv) {
		return ErrWriteGateClosed
	}
	writeCalls.Add(1)
	return os.Chmod(osPath(path), fileModeOf(mode))
}

// CopyFile 复刻 `shutil.copy2`（内容 + 权限位；**时间戳不承诺**）。
func (f systemFS) CopyFile(source, target string) error {
	if GateClosedWrite(f.getenv) {
		return ErrWriteGateClosed
	}
	writeCalls.Add(1)
	data, err := os.ReadFile(osPath(source))
	if err != nil {
		return err
	}
	mode := os.FileMode(0o644)
	if info, statErr := os.Stat(osPath(source)); statErr == nil {
		mode = info.Mode().Perm()
	}
	return os.WriteFile(osPath(target), data, mode)
}

// Remove 复刻 `Path.unlink(missing_ok=True)`（写面）。
func (f systemFS) Remove(path string) error {
	if GateClosedWrite(f.getenv) {
		return ErrWriteGateClosed
	}
	writeCalls.Add(1)
	if err := os.Remove(osPath(path)); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// RemoveAll 复刻 `shutil.rmtree`（写面；不存在不算错 —— 与 `ignore_errors=True` 同形）。
func (f systemFS) RemoveAll(path string) error {
	if GateClosedWrite(f.getenv) {
		return ErrWriteGateClosed
	}
	writeCalls.Add(1)
	return os.RemoveAll(osPath(path))
}

// IterDir 复刻 `target.iterdir()`。
//
// **已排序**：Python 侧有两种用法 —— `any(target.iterdir())`（只关心"非不非空"）
// 与 `sorted(target.iterdir())`（卸载时按名字逐个删）。排序对前者无影响，
// 对后者正是参考实现要的；统一成"排序 + 全部返回"，`calls` 里仍然只记一次 `iterdir`。
func (f systemFS) IterDir(path string) ([]string, error) {
	entries, err := os.ReadDir(osPath(path))
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(entries))
	for _, entry := range entries {
		out = append(out, contractPath(filepath.Join(osPath(path), entry.Name())))
	}
	sort.Strings(out)
	return out, nil
}

// Resolve 复刻 `Path(p).resolve()`：**词法**消 `.` / `..`；相对路径接到当前工作目录上
// （Python 的 `resolve()` 会这么做，金标里所有安装根都是绝对路径）。
func (f systemFS) Resolve(path string) string {
	base := path
	if !filepath.IsAbs(osPath(path)) {
		if cwd, err := os.Getwd(); err == nil {
			base = filepath.Join(cwd, osPath(path))
		}
	}
	return contractPath(filepath.Clean(base))
}

// Rglob 复刻 `sorted(root.rglob(pattern))`（= Python 的 `glob("**/" + pattern)`）：
// 逐层遍历，匹配**条目名**，返回**已排序**的候选路径（文件与目录都在里面，
// 参考实现随后用 `is_file()` 过滤 —— 那次 `is_file` 也要进契约）。
func (f systemFS) Rglob(root string, pattern string) []string {
	out := []string{}
	base := osPath(root)
	_ = filepath.WalkDir(base, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if path == base {
			return nil
		}
		matched, matchErr := filepath.Match(pattern, entry.Name())
		if matchErr != nil || !matched {
			return nil
		}
		out = append(out, contractPath(path))
		return nil
	})
	sort.Strings(out)
	return out
}

// Access 复刻 `os.access(p, os.X_OK)`。
func (f systemFS) Access(path string) bool {
	info, err := os.Stat(osPath(path))
	if err != nil {
		return false
	}
	return info.Mode().Perm()&0o111 != 0
}

// ── 环境里找命令（`shutil.which`）──────────────────────────────────────────

// systemWhich 复刻 `shutil.which(name)`：从 `PATH` 里找可执行文件。
//
// **两个平台是两套语义**（第十二批 V 轨实测补上 Windows 那一套）：
//
//	POSIX  ：看**执行位**（`os.access(p, os.X_OK)`）；
//	Windows：看**扩展名**（`PATHEXT`：`.COM;.EXE;.BAT;.CMD;…`）—— **不看权限位**。
//
// **为什么必须分开**（这不是"顺手优化"，是实测出来的真 bug）：Go 在 Windows 上给普通文件
// 合成的 mode 是 `0666`（只读是 `0444`）⇒ `info.Mode().Perm()&0o111` **恒为 0**，
// 旧写法在 Windows 上**永远找不到任何命令**。实测（`acceptance/64` ③.2 的第一次真机运行）：
// `Which("powershell")` 回 `""` ⇒ `ClientMakeShortcut` 一路只说
// 「找不到 PowerShell：跳过快捷方式（可手动把入口拖到桌面）」—— 一条**静默降级**，
// 而真相是"我们根本没去找"（§10.4 第 75 条那一族）。
//
// 与 `internal/release/util.go` 的同名实现**同形**（那边是包内私有、没有跨包共享点；
// 这里照抄一份而不是把 `internal/release` 的内部函数导出来 —— 那会给 release 造一条
// 它并不需要的公开面）。
func systemWhich(name string) string {
	if strings.TrimSpace(name) == "" {
		return ""
	}
	if strings.ContainsAny(name, `/\`) {
		if info, err := os.Stat(name); err == nil && !info.IsDir() {
			return name
		}
		return ""
	}
	path := os.Getenv("PATH")
	for _, dir := range strings.Split(path, string(os.PathListSeparator)) {
		if dir == "" {
			continue
		}
		for _, candidate := range whichCandidates(dir, name) {
			info, err := os.Stat(candidate)
			if err != nil || info.IsDir() {
				continue
			}
			if whichIsExecutable(info) {
				return candidate
			}
		}
	}
	// **第三档**：PowerShell 有"固定落点"（见 wellKnownPowerShell）——
	// PATH 被裁剪过的机器上（安装器由脚本/提权链拉起、精简系统、从别的宿主继承环境）
	// `where powershell` 一个都找不到，而它其实就住在 %SystemRoot%\System32\WindowsPowerShell\v1.0\。
	return wellKnownPowerShell(name, os.Getenv, func(path string) bool {
		info, err := os.Stat(path)
		return err == nil && !info.IsDir()
	})
}

// wellKnownPowerShell 是 `Which` 的**第三档**：只认 PowerShell 这一族，且只在 PATH 里
// 找不到时才被问到。
//
// # 为什么要它（2026-10-22，同一根因的另一半）
//
// v0.56.111 修的是**安装器**那一半（`win.enumerationShell` 的第三档）：另一台电脑上
// 双击 Setup 时 PATH 里没有 PowerShell ⇒ 整个安装第一步就失败。这一版修的是**客户端**那一半：
// `ClientMakeShortcut` 只用 `deps.Which` ⇒ 同一台机器上桌面/开始菜单图标会**静默**少掉两条，
// 用户只看到一句"可手动把入口拖到桌面"（而那台机器上 PowerShell 明明就在）。
//
// # 口径（照 `shellenv.PowerShellWellKnown` 的次序，别调换）
//
//	Windows 自带的 `powershell.exe` → `Sysnative` 别名 → PowerShell 7 / 7-preview（`pwsh.exe`）
//
// 问 `pwsh` 时只回 PowerShell 7 那几条（"我要 7"不能被 5.1 顶替）；问 `powershell` 时
// 两者都行（**能跑起来的那一条就是对的**）。
//
// ⚠ 只有 PowerShell 有这一档：别的工具没有"固定落点"这回事，硬兜会把"没装"说成"装了"。
func wellKnownPowerShell(name string, getenv func(string) string, isFile func(string) bool) string {
	base := strings.ToLower(filepath.Base(strings.ReplaceAll(strings.TrimSpace(name), `\`, "/")))
	if base != "powershell" && base != "powershell.exe" && base != "pwsh" && base != "pwsh.exe" {
		return ""
	}
	want7 := base == "pwsh" || base == "pwsh.exe"
	for _, candidate := range shellenv.PowerShellWellKnown(getenv) {
		if want7 && !strings.HasSuffix(strings.ToLower(candidate), "pwsh.exe") {
			continue
		}
		if isFile != nil && isFile(candidate) {
			return candidate
		}
	}
	return ""
}

// pathExts 复刻 `shutil.which` 的候选后缀：Windows 上是 `PATHEXT`（缺省
// `.COM;.EXE;.BAT;.CMD`），其它平台是"没有后缀"这一档。
func pathExts() []string {
	if runtime.GOOS != "windows" {
		return []string{""}
	}
	raw := strings.TrimSpace(os.Getenv("PATHEXT"))
	if raw == "" {
		raw = ".COM;.EXE;.BAT;.CMD"
	}
	out := []string{}
	for _, item := range strings.Split(raw, ";") {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		if !strings.HasPrefix(item, ".") {
			item = "." + item
		}
		out = append(out, strings.ToLower(item))
	}
	return out
}

// whichCandidates 一个目录下要试的那几个文件名（照 `shutil.which` 的口径）。
func whichCandidates(dir string, name string) []string {
	exts := pathExts()
	if runtime.GOOS == "windows" {
		lower := strings.ToLower(name)
		for _, ext := range exts {
			if strings.HasSuffix(lower, ext) {
				// 名字**自己就带**一个 PATHEXT 后缀 ⇒ 只试它本身（不再拼后缀）。
				return []string{filepath.Join(dir, name)}
			}
		}
	}
	out := make([]string, 0, len(exts))
	for _, ext := range exts {
		out = append(out, filepath.Join(dir, name+ext))
	}
	return out
}

// whichIsExecutable POSIX 看执行位；Windows 上"存在且不是目录"就算数
// （`os.access(f, X_OK)` 在 Windows 上对任何存在的文件都回真）。
func whichIsExecutable(info os.FileInfo) bool {
	if runtime.GOOS == "windows" {
		return true
	}
	return info.Mode().Perm()&0o111 != 0
}

// ── 异常类名 ───────────────────────────────────────────────────────────────

// systemErrorType 复刻 `type(exc).__name__`（**生产实现**）。
//
// 为什么是一条缝而不是在业务层猜：参考实现把异常类名**写进了展示给用户的文案**
// （`自检无法执行：{type(exc).__name__}: {exc}`），而 Go 的 error 没有"类名"这个概念。
// 生产实现给 Go 侧最接近的归类名，金标/验收注入**参考实现真正会给出的那个类名**。
func systemErrorType(err error) string {
	if err == nil {
		return ""
	}
	switch {
	case IsGateClosed(err):
		return "GateClosedError"
	case errors.Is(err, os.ErrNotExist):
		return "FileNotFoundError"
	case errors.Is(err, os.ErrPermission):
		return "PermissionError"
	case errors.Is(err, os.ErrDeadlineExceeded):
		return "TimeoutExpired"
	}
	return "OSError"
}
