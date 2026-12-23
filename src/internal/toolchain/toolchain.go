// Package toolchain 是宿主工具链环境对齐（**行为等价**迁移自 src/deployfix/toolchain.py，1046 行）。
//
// 一句话：`local` 形态的构建依赖宿主工具链，而"本机装了但版本不对"（apt 的 maven 3.6.3 <
// 项目要求的 3.8+）会让部署托底在第一步就断。参考实现给四级策略（`resolve`）：
//
//	| 级别 | 判据 | 结果 |
//	| T0 wrapper | 项目根有 `mvnw`/`gradlew` | 用项目自带版本（最准、零安装） |
//	| T1 本机 | PATH 上有且版本 ≥ `min_version` | 直接用 |
//	| T2 用户级安装 | 允许自动安装且运行时（java）就绪 | 装到 `~/.deployfix/tools/<key>-<ver>` |
//	| T3 容器兜底 | 有 docker + 镜像 | `docker run --rm -u $(id -u) -v $PWD:/workspace …` |
//	| T4 中止 | 都不行 | 明确告知需人工执行的精确步骤 |
//
// **本包是这一模块的"第一批"**（依赖顺序上的前半）：表加载（`load_specs` / `specs` / `get_spec`）、
// 纯派生（`parse_version` / `version_ok` / `_platform_tokens` / `urls_for` / `supported_versions`）、
// 用户级安装目录的判据（`installed_tool`）、探版本（`_probe_version` / `host_tool`）与
// **`resolve` / `resolve_for_project`**（这一条正是 `/api/v1/capabilities` 工具链段缺的最后一块）。
//
// **第二批（P2 第十三块）补齐了"安装面"**：`extract.go`（归档路径裁决）、`install.go`
// （下载 → 校验 → 解包 → 原子改名）、`shim.go`（容器命令 / shim 文本 / 写盘）、
// `plans.go`（项目声明的版本 + 四个 `*_plan`）、`env.go`（`toolchain_env`）、
// `listing.go`（`list_installed` / `remove`）。参考实现 `toolchain.py` 到此**全部迁完**。
//
// # 安全铁律（用户明令，违反 = 这一轮白干）
//
// 这台机器的 WSL 网络模式见 `DECISIONS` D51（2026-09-19 那次事故当时是 mirrored；2026-09-22 用户已切 NAT），历史上"真起子进程探版本"这类动作把宿主应用打断过网
// （§10.4 第 55 条）。所以**两处会碰外部世界**的路在生产装配里都挂了**显式闸门**、默认关着：
//
//	DEPLOYFIX_TOOLCHAIN_ALLOW_PROBE=1     真跑 `<tool> -v` 探版本（只读机器里的子进程）
//	DEPLOYFIX_TOOLCHAIN_ALLOW_INSTALL=1   真出网下载 / 真解包 / 真写盘装东西
//
// 关着时`ProbeVersion` → nil（参考实现里"探测失败/解析不出"那条**既有**分支）、
// `Install` 直接点名闸门返回（**绝不**返回假成功，也**绝不**返回"已尝试 N 个源"那种假失败形状）。
// 只**读**机器（`which` / 文件 / 表 / 目录）不挂闸门 —— 参考实现本来也这么做。
package toolchain

import (
	"os"
	"strings"
)

// Which 是 `shutil.which` 的注入点（找不到返回空串；Python 侧是 `None`）。
type Which func(name string) string

// ProbeTimeoutS 是探版本命令的超时（`_probe_version` 里写死的 `timeout=20`，进契约）。
const ProbeTimeoutS = 20

// FS 是"读这台机器"的文件系统面 —— 参考实现用了两种问法，缺一不可：
//
//   - `IsFile` = `Path(p).is_file()`（wrapper 判定、`argv[0]` 兜底、离线包候选）；
//   - `Exists` = `Path(p).exists()`（`installed_tool` / `install` 的幂等判据）。
//
// **为什么分成两个方法**：`is_file()` 对目录给假，而 `exists()` 对目录给真 ——
// 混用会让"用户级安装目录存在但可执行文件是个目录"这类形态判错。
type FS interface {
	IsFile(path string) bool
	Exists(path string) bool
}

// WriteFS 是"改这台机器"的那一面（写文件 / 建目录 / 删 / 改名 / 拷 / 列举 / 问目录）。
//
// 与读侧的 `FS` **分开**：这一批的路径全都既问又写（`install` / `write_shim` / `remove`），
// 混成一个接口会让"读"与"写"的注入点各自少一半（金标的 `calls` 也分不开了）。
type WriteFS interface {
	// MkdirAll = `Path(p).mkdir(parents=True, exist_ok=True)`。
	MkdirAll(path string) error
	// WriteFile = `Path(p).write_text(data, encoding="utf-8", newline=…)`（换行由调用方给）。
	WriteFile(path string, data []byte, mode os.FileMode) error
	// RemoveAll = `shutil.rmtree(p, ignore_errors=True)`。
	RemoveAll(path string) error
	// Remove = `Path(p).unlink(missing_ok=True)`（不存在不算错）。
	Remove(path string) error
	// Rename = `Path(src).rename(dst)`（解包目录 → 最终目录的原子改名）。
	Rename(oldPath, newPath string) error
	// CopyFile = `shutil.copyfile(src, dst)`（离线包"本地路径就直接拷"那条路）。
	CopyFile(src, dst string) error
	// Glob = `Path(dir).glob(pattern)`（离线目录里按 `*<key>*<ver>*` 找归档）。
	Glob(dir, pattern string) []string
	// ListDir = `Path(dir).iterdir()`（扫已装目录；返回**完整路径**）。
	ListDir(path string) []string
	// IsDir = `Path(p).is_dir()`。
	IsDir(path string) bool
}

// ReadBytes 是 `_sha512` 里 `Path(p).open("rb")` 的注入点（读归档算校验和）。
//
// **登记在案**：参考实现是 `fh.read(1 << 20)` 分块喂 hashlib，这里一次读完 ——
// "分块粒度"是内部实现，"打开了哪个文件"才是契约（金标 `open` 记录钉住后者）。
type ReadBytes func(path string) ([]byte, error)

// ReadText 是 `Path(p).read_text(encoding="utf-8")` 的注入点（项目文件里的版本声明：
// `.java-version` / `pom.xml` / `build.gradle*` / `.nvmrc` / `package.json` / `go.mod` /
// `.python-version` / `pyproject.toml`）。
//
// 与 `ReadBytes` **分开**：参考实现是两次不同的问法（`open("rb")` vs `read_text`），
// 金标的 `calls` 里它们是两个不同的条目。
type ReadText func(path string) (string, error)

// Chmod 是 `Path(p).chmod(mode)` 的注入点（shim 的 0755、解包后可执行位的补齐）。
type Chmod func(path string, mode os.FileMode) error

// StatMode 是 `Path(p).stat().st_mode` 的注入点（`st_mode | 0o755` 的左半边）。
type StatMode func(path string) (os.FileMode, bool)

// Downloader 是 `install(fetcher=…)` 那条下载路径（参考实现的**真入参**，缺省是 `_fetch`）。
// 生产实现挂了 `DEPLOYFIX_TOOLCHAIN_ALLOW_INSTALL` 闸门。
type Downloader func(url, dest string, timeout int) error

// FetchText 是 `_fetch_text` 的注入点（取 `<url>.sha512` 侧车校验和）。生产挂了同一道闸门。
type FetchText func(url string, timeout int) (string, error)

// Extractor 是"解包"的注入点（参考实现是 `tarfile.open` / `zipfile.ZipFile`）。
//
// 口径：**"读归档里的条目 + 落盘"由实现方负责**，而"哪些条目该落、落到哪"的裁决
// （`_safe_extract_*` 的语义）在本包的 `SafePlan` 里真实现 —— 生产实现会调它，
// 假件也必须调它（金标 `extract` 组单独冻 `SafePlan`，`install` 组冻调用序列）。
type Extractor interface {
	ExtractTar(archive, dest string, strip int) error
	ExtractZip(archive, dest string, strip int) error
}

// ExpandUser 是 `os.path.expanduser` 的注入点（HOME 属于跑测试/跑验收那台机器）。
type ExpandUser func(path string) string

// PlatformDeps 是 `_platform_tokens` 读的两个平台事实。
type PlatformDeps struct {
	// System = `platform.system()`（"Linux" / "Windows" / "Darwin"）；只在没显式给平台名时读。
	System func() string
	// Machine = `platform.machine()`（"AMD64" / "x86_64" / "aarch64" …）；**每次都读**。
	Machine func() string
}

// Runner 是"跑一条探版本命令"的注入点，对应
// `subprocess.run(argv, capture_output=True, timeout=20, check=False)`。
//
// 返回**原始字节**（`[]byte`）而不是字符串：参考实现拿到的是 bytes，`_probe_version`
// 用 `bytes.decode("utf-8", "replace")` 解码 —— 解码粒度（每个非法字节一个 U+FFFD）本身也是契约
// （金标 `probe_invalid_utf8_replaced_per_byte`）。
//
// `error` = 起不来 / 超时（对应 Python 的 `OSError` / `TimeoutExpired`）—— 调用方
// **一律降级成"没探到版本"（nil）**，绝不上抛。
type Runner func(argv []string, timeout int) (stdout []byte, stderr []byte, err error)

// HostOSFunc 是 `winhost.host_os()` 的注入点（`shim_path` / `write_shim` 的 `.cmd` 分流；
// 显式给了 `platform_name` 时**不读它** —— 那是契约的一部分）。
type HostOSFunc func() string

// CRLFFunc 是 `winhost.enable_crlf_safe_scripts(paths)` 的注入点（Windows 的 `.cmd` 换行修正）。
type CRLFFunc func(paths []string) []string

// EnvironFunc 是 `os.environ` 的读面（只有 `toolchain_env` 读它：`os.environ.get("PATH", "")`）。
//
// 它同样是"读机器"（§10.4 第 67 条）：跑测试那台机器的 PATH 不能进金标，必须注入。
type EnvironFunc func(key string) string

// Deps 是这一层的注入面（对应参考实现里那些"读/写机器"的模块级名字）。
//
// 每个注入点在 `Require()` 里**逐个点名**：缺哪个 panic 哪个（§10.4 第 43 条 ——
// 装配缺口不许静默降级成"没装/版本未知"这种看着像成功的假结论）。
type Deps struct {
	// Which = `shutil.which`（宿主可执行文件、运行时、docker 全走它）。
	Which Which
	// FS = 文件系统**读**侧（wrapper 判定、用户级安装目录、幂等判据）。
	FS FS
	// WriteFS = 文件系统**写**侧（安装 / shim / 删除）。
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
	// Runner = 探版本子进程（**生产挂了闸门**，见包注释）。
	Runner Runner
	// Specs = 工具链表 + 它的进程级缓存（参考实现的 `_SPECS` 模块级全局）。
	Specs *SpecsState
	// HostOS = `winhost.host_os()`（`.cmd` 分流）。
	HostOS HostOSFunc
	// CRLF = `winhost.enable_crlf_safe_scripts`（Windows shim 换行）。
	CRLF CRLFFunc
	// Environ = `os.environ.get`（`toolchain_env` 读 PATH）。
	Environ EnvironFunc
	// PathSep = `os.pathsep`（`:` / `;`）。不是"读机器"而是**平台常量**，但同样注入 ——
	// 否则金标会被跑测试那台机器定死（§10.4 第 33 条的同族）。
	PathSep string
}

// Require 断言每一个注入点都接上了 —— 缺哪个就点哪个的名。
//
// **必须逐项写 `== nil`**，不能装进 `any` 再判空：Go 里"值为 nil 的函数"装箱进接口后
// **不等于 nil**（类型有了），那样整张清单会静默失效（§10.4 第 69 条，能力表那批踩过）。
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
