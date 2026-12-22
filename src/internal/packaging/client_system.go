package packaging

import (
	"os"
	"runtime"
	"strings"
	"time"
)

// 客户端产物面的**生产装配**（`client_packaging.py` 的模块级依赖接上真实现）。
//
// # 闸门（默认全关，挂在生产原语上）
//
//	Run（PyInstaller / 冒烟）  → `DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS`（与构建面**同一道**）
//	FS 的写面（mkdir / write_text）→ `DEPLOYFIX_PACKAGING_ALLOW_WRITE`（与构建面**同一道**）
//	ZipBundle                  → 走构建面的 zip 原语（写盘与闸门都在那一层）
//
// **没有出网原语** ⇒ 不新增网络闸门（§10.4 第 176 条）。
//
// # 有意差异（登记在 docs §13.8）
//
//   - `Path.resolve()` 走 `hostpath.Resolve`（**词法**，不碰文件系统）—— 与构建面同一口径。
//   - `os.environ` 是**整份**（`EnvironAll`），因为冒烟与构建都把它原样交给子进程。
//   - `time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime())` → `time.Now().UTC().Format(…)`
//     （同一个字节形状，不管构建机时区）。
//   - `os.access(path, os.X_OK)` 在 Windows 上**没有 POSIX x 位** ⇒ 按扩展名判
//     （`.exe`/`.cmd`/`.bat`/`.com`），**不假装**有 x 位（与 linux_package 的登记同族）。

// ClientSystemOptions 客户端产物面生产装配里"由调用方决定"的部分。
type ClientSystemOptions struct {
	// GateEnv 读闸门（nil → `os.Getenv`）。
	GateEnv func(string) string
	// Version `deployfix.__version__`（nil → 空串：清单里就是空版本，**不猜**）。
	Version func() string
	// Platform 构建机平台（nil → `runtime.GOOS` / `runtime.GOARCH`）。
	Platform func() (string, string)
	// ZipBundle zip 原语（nil → 构建面的真实现）。
	ZipBundle ClientZipBundleFunc
}

// SystemClient 是**生产用**的 `ClientDeps`。
func SystemClient(opts ClientSystemOptions) ClientDeps {
	getenv := opts.GateEnv
	if getenv == nil {
		getenv = os.Getenv
	}
	version := opts.Version
	if version == nil {
		version = func() string { return "" }
	}
	platform := opts.Platform
	if platform == nil {
		platform = func() (string, string) { return runtime.GOOS, runtime.GOARCH }
	}
	zipBundle := opts.ZipBundle
	if zipBundle == nil {
		build := SystemBuild(BuildOptions{GateEnv: getenv})
		zipBundle = func(src string, dst string) (string, error) { return build.ZipBundle(src, dst) }
	}
	deps := ClientDeps{
		FS:         clientSystemFS{buildSystemFS{getenv: getenv}},
		Shutil:     whichPath,
		Run:        gatedRun(getenv),
		EnvironAll: environAll,
		Executable: executablePath,
		ModuleFile: executablePath,
		Cwd:        currentDir,
		Clock:      clientSystemClock{},
		Version:    version,
		Platform:   platform,
		OSName:     systemOSName,
		ZipBundle:  zipBundle,
		GateEnv:    getenv,
	}
	deps.Require()
	return deps
}

// systemOSName 对应 `os.name`（只用来选 `.ico` / `.png`）。
func systemOSName() string {
	if runtime.GOOS == "windows" {
		return "nt"
	}
	return "posix"
}

// environAll 对应 `dict(os.environ)`。
func environAll() map[string]string {
	out := map[string]string{}
	for _, item := range os.Environ() {
		key, value, found := strings.Cut(item, "=")
		if !found {
			continue
		}
		out[key] = value
	}
	return out
}

// whichPath 对应 `shutil.which`（找不到 → 空串）。
func whichPath(name string) string {
	found, err := lookPath(name)
	if err != nil {
		return ""
	}
	return found
}

// clientSystemFS 客户端产物面的真文件系统：**读面复用构建面那份**（同一套 `Path.*` 口径），
// 只补 `Access`，并把 `write_text` 收敛成参考实现那个两参形状。
type clientSystemFS struct{ buildSystemFS }

func (f clientSystemFS) WriteText(path string, text string) error {
	return f.buildSystemFS.WriteText(path, text, "")
}

// Access 对应 `os.access(path, mode)`。
func (f clientSystemFS) Access(path string, mode int) bool {
	info, err := os.Stat(path)
	if err != nil {
		return false
	}
	if mode&accessXOK == 0 {
		return true
	}
	if runtime.GOOS == "windows" {
		// Windows 上"可执行"由扩展名决定（没有 POSIX x 位）——按后缀判，别假装有 x 位。
		switch strings.ToLower(pathSuffix(path)) {
		case ".exe", ".cmd", ".bat", ".com":
			return true
		}
		return false
	}
	if info.IsDir() {
		return false
	}
	return unixAccessExecutable(path)
}

// clientSystemClock 对应 `time.gmtime()` + `time.strftime("%Y-%m-%dT%H:%M:%SZ", …)`。
type clientSystemClock struct{}

// NowStamp 清单里的 `created_at`（UTC，秒精度）。
func (clientSystemClock) NowStamp() string {
	return time.Now().UTC().Format("2006-01-02T15:04:05Z")
}
