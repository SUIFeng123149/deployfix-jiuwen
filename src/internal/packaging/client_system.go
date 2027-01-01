package packaging

import (
	"os"
	"runtime"
	"strings"
	"time"
)

// ClientSystemOptions 客户端产物面生产装配里"由调用方决定"的部分。
type ClientSystemOptions struct {
	GateEnv   func(string) string
	Version   func() string
	Platform  func() (string, string)
	ZipBundle ClientZipBundleFunc
}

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

func whichPath(name string) string {
	found, err := lookPath(name)
	if err != nil {
		return ""
	}
	return found
}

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
