package toolchain

import (
	"os"
	"strings"
)

// Which 是 `shutil.which` 的注入点（找不到返回空串；Python 侧是 `None`）。
type Which func(name string) string

// ProbeTimeoutS 是探版本命令的超时（`_probe_version` 里写死的 `timeout=20`，进契约）。
const ProbeTimeoutS = 20

type FS interface {
	IsFile(path string) bool
	Exists(path string) bool
}

type WriteFS interface {
	// MkdirAll = `Path(p).mkdir(parents=True, exist_ok=True)`。
	MkdirAll(path string) error
	// WriteFile = `Path(p).write_text(data, encoding="utf-8", newline=…)`（换行由调用方给）。
	WriteFile(path string, data []byte, mode os.FileMode) error
	// RemoveAll = `shutil.rmtree(p, ignore_errors=True)`。
	RemoveAll(path string) error
	// Remove = `Path(p).unlink(missing_ok=True)`（不存在不算错）。
	Remove(path string) error
	Rename(oldPath, newPath string) error
	// CopyFile = `shutil.copyfile(src, dst)`（离线包"本地路径就直接拷"那条路）。
	CopyFile(src, dst string) error
	// Glob = `Path(dir).glob(pattern)`（离线目录里按 `*<key>*<ver>*` 找归档）。
	Glob(dir, pattern string) []string
	ListDir(path string) []string
	// IsDir = `Path(p).is_dir()`。
	IsDir(path string) bool
}

type ReadBytes func(path string) ([]byte, error)

type ReadText func(path string) (string, error)

// Chmod 是 `Path(p).chmod(mode)` 的注入点（shim 的 0755、解包后可执行位的补齐）。
type Chmod func(path string, mode os.FileMode) error

// StatMode 是 `Path(p).stat().st_mode` 的注入点（`st_mode | 0o755` 的左半边）。
type StatMode func(path string) (os.FileMode, bool)

type Downloader func(url, dest string, timeout int) error

// FetchText 是 `_fetch_text` 的注入点（取 `<url>.sha512` 侧车校验和）。生产挂了同一道闸门。
type FetchText func(url string, timeout int) (string, error)

type Extractor interface {
	ExtractTar(archive, dest string, strip int) error
	ExtractZip(archive, dest string, strip int) error
}

type ExpandUser func(path string) string

// PlatformDeps 是 `_platform_tokens` 读的两个平台事实。
type PlatformDeps struct {
	// System = `platform.system()`（"Linux" / "Windows" / "Darwin"）；只在没显式给平台名时读。
	System  func() string
	Machine func() string
}

type Runner func(argv []string, timeout int) (stdout []byte, stderr []byte, err error)

type HostOSFunc func() string

// CRLFFunc 是 `winhost.enable_crlf_safe_scripts(paths)` 的注入点（Windows 的 `.cmd` 换行修正）。
type CRLFFunc func(paths []string) []string

type EnvironFunc func(key string) string

type Deps struct {
	// Which = `shutil.which`（宿主可执行文件、运行时、docker 全走它）。
	Which   Which
	FS      FS
	WriteFS WriteFS
	// ReadBytes = `_sha512` 的文件读（`open("rb")`）。
	ReadBytes ReadBytes
	// ReadText = 项目文件里的版本声明（`read_text`）。
	ReadText ReadText
	// Chmod = `Path.chmod`（shim 0755 / 可执行位）。
	Chmod Chmod
	// StatMode = `Path.stat().st_mode`。
	StatMode StatMode
	// Downloader = `install` 的下载路径（生产挂了安装闸门）。
	Downloader Downloader
	// FetchText = `<url>.sha512` 侧车（生产挂了安装闸门）。
	FetchText FetchText
	// Extractor = 解包（生产挂了安装闸门）。
	Extractor Extractor
	// ExpandUser = `os.path.expanduser`（`~/.deployfix/tools` 那一层）。
	ExpandUser ExpandUser
	// Platform = `platform.system` / `platform.machine`（`{os}`/`{arch}` 的取值）。
	Platform PlatformDeps
	Runner   Runner
	Specs    *SpecsState
	// HostOS = `winhost.host_os()`（`.cmd` 分流）。
	HostOS HostOSFunc
	// CRLF = `winhost.enable_crlf_safe_scripts`（Windows shim 换行）。
	CRLF CRLFFunc
	// Environ = `os.environ.get`（`toolchain_env` 读 PATH）。
	Environ EnvironFunc
	PathSep string
}

func (d Deps) Require() Deps {
	missing := []string{}
	add := func(absent bool, name string) {
		if absent {
			missing = append(missing, name)
		}
	}
	add(d.Which == nil, "Which")
	add(d.FS == nil, "FS")
	add(d.WriteFS == nil, "WriteFS")
	add(d.ReadBytes == nil, "ReadBytes")
	add(d.ReadText == nil, "ReadText")
	add(d.Chmod == nil, "Chmod")
	add(d.StatMode == nil, "StatMode")
	add(d.Downloader == nil, "Downloader")
	add(d.FetchText == nil, "FetchText")
	add(d.Extractor == nil, "Extractor")
	add(d.ExpandUser == nil, "ExpandUser")
	add(d.Platform.System == nil, "Platform.System")
	add(d.Platform.Machine == nil, "Platform.Machine")
	add(d.Runner == nil, "Runner")
	add(d.Specs == nil, "Specs")
	add(d.HostOS == nil, "HostOS")
	add(d.CRLF == nil, "CRLF")
	add(d.Environ == nil, "Environ")
	add(d.PathSep == "", "PathSep")
	if len(missing) > 0 {
		panic("toolchain: Deps 装配不全，缺：" + strings.Join(missing, "、") +
			"（工具链这一层没有安全兜底：缺 Which 恒「没装」、缺 FS 恒「没装过」、" +
			"缺 Runner 恒「版本未知」、缺 WriteFS/Chmod 静默不写、缺 PathSep 会把 PATH 拼错，" +
			"全是假结论）")
	}
	return d
}
