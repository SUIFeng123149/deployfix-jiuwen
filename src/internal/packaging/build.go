// 这一文件是 `packaging.py` 的**构建面**（P4 第二块）：
// `bundle.json` 清单 + **树哈希** + **干净环境自检** + zip 打包。
//
// 它与同一包的 `find_engine_bundle`（P2 第十九块，**只读**）是两块互不依赖的面：
// 查找面读机器找现成的包，构建面**造**包。构建面会写盘、会起一次自检子进程，
// 所以它有自己的两道闸门（见下），而查找面一道都没有（纯读，§10.4 第 105 条）。
//
// # 注入面
//
//	FS          `pathlib.Path` 的**读+写**两面
//	Zip         `zipfile.ZipFile` / `ZipInfo`（**不真打包**是一条假件口径，不是实现口径）
//	Run         `subprocess.run`（干净环境自检）；生产只能走 `internal/proc`
//	Environ     `os.environ.get`（`PATH` / `HOME`）
//	Which       `shutil.which`（找 `python3` / `python`）
//	Clock       `time`（`bundle.json` 的 `created_at` + zip 条目的 `date_time`）
//	Executable  `sys.executable`（自检解释器的最后兜底）
//	Version     `deployfix.__version__`（清单的版本兜底）
//	GateEnv     读闸门
//
// # 闸门（默认全关，挂在生产原语上）
//
//	Run            → `DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS`（与全仓库那一串**逐字节相同**）
//	FS 的**写面**   → `DEPLOYFIX_PACKAGING_ALLOW_WRITE`（本层新增）
package packaging

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"sort"
	"strings"
	"sync/atomic"

	"deployfix/src/internal/gateenv"
	"deployfix/src/internal/hostpath"
	"deployfix/src/internal/pyjson"
	"github.com/BurntSushi/toml"
)

// ── 常量（**逐字节照抄**参考实现）────────────────────────────────────────────

// _LAUNCHER_SH POSIX 启动器（**脚本全文是契约**：用户拿到的东西）。
const launcherSH = `#!/bin/sh
# DeployFix 引擎启动器（由 deployfix.packaging 生成）
# 运行时 Python 由安装器提供：优先 $DEPLOYFIX_PYTHON，否则找 python3/python。
set -eu
DIR=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
PY="${DEPLOYFIX_PYTHON:-}"
if [ -z "$PY" ]; then
  for cand in python3 python; do
    if command -v "$cand" >/dev/null 2>&1; then PY=$(command -v "$cand"); break; fi
  done
fi
if [ -z "$PY" ]; then
  echo "未找到 Python 运行时：请设置 DEPLOYFIX_PYTHON 指向 Python 3.10+" >&2
  exit 127
fi
PYTHONPATH="$DIR/app:$DIR/site-packages${PYTHONPATH:+:$PYTHONPATH}" \
PYTHONNOUSERSITE=1 \
exec "$PY" -m deployfix "$@"
`

// _LAUNCHER_CMD Windows 启动器（**以 CRLF 落盘**）。
const launcherCMD = `@echo off
rem DeployFix 引擎启动器（由 deployfix.packaging 生成）
setlocal
set "DIR=%~dp0"
set "PY=%DEPLOYFIX_PYTHON%"
if "%PY%"=="" set "PY=python"
set "PYTHONPATH=%DIR%app;%DIR%site-packages;%PYTHONPATH%"
set "PYTHONNOUSERSITE=1"
"%PY%" -m deployfix %*
exit /b %ERRORLEVEL%
`

// LauncherSH 是 POSIX 启动器正文（金标 `constants` 用它对账）。
func LauncherSH() string { return launcherSH }

// LauncherCMD 是 Windows 启动器正文。
func LauncherCMD() string { return launcherCMD }

// ZipDeflated 是 `zipfile.ZIP_DEFLATED`。
const ZipDeflated = 8

// ── 闸门（默认全关）─────────────────────────────────────────────────────────

const (
	// EnvAllowSubprocess 闸门：真起子进程（干净环境自检）。与全仓库那一串**逐字节相同**。
	EnvAllowSubprocess = "DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS"
	// EnvAllowWrite 闸门：真写盘（分发包目录 / zip / 清单）。**本层新增的同类命名**。
	EnvAllowWrite = "DEPLOYFIX_PACKAGING_ALLOW_WRITE"
)

// GateClosedError 生产原语在闸门关着时交回的 error。
type GateClosedError struct {
	Env  string
	What string
}

func (e GateClosedError) Error() string {
	return e.What + "未执行（闸门未开：" + e.Env + "=1）"
}

// Is 让 `errors.Is(err, ErrSubprocessGateClosed)` 按**闸门名**判等。
func (e GateClosedError) Is(target error) bool {
	switch other := target.(type) {
	case GateClosedError:
		return other.Env == e.Env
	case *GateClosedError:
		return other != nil && other.Env == e.Env
	}
	return false
}

var (
	// ErrSubprocessGateClosed 自检子进程闸门关着。
	ErrSubprocessGateClosed = GateClosedError{Env: EnvAllowSubprocess, What: "自检"}
	// ErrWriteGateClosed 写盘闸门关着。
	ErrWriteGateClosed = GateClosedError{Env: EnvAllowWrite, What: "写盘"}
)

// GateClosedSubprocess 如实回答"子进程闸门是不是关着"。
func GateClosedSubprocess(getenv func(string) string) bool {
	return !gateenv.On(getenv, EnvAllowSubprocess)
}

// GateClosedWrite 如实回答"写盘闸门是不是关着"。
func GateClosedWrite(getenv func(string) string) bool {
	return !gateenv.On(getenv, EnvAllowWrite)
}

// ── 落痕哨兵 ─────────────────────────────────────────────────────────────────

var (
	externalCalls atomic.Int64
	writeCalls    atomic.Int64
)

// ExternalCalls 生产子进程原语真的起了几次进程（干净环境自检）。
func ExternalCalls() int64 { return externalCalls.Load() }

// WriteCalls 生产写盘原语真的写了几次（分发包目录 / zip / 清单）。
func WriteCalls() int64 { return writeCalls.Load() }

// ResetSentinels 把哨兵清零（单测 / 验收分段测量用）。
func ResetSentinels() {
	externalCalls.Store(0)
	writeCalls.Store(0)
}

// ── 原语接口 ─────────────────────────────────────────────────────────────────

// FileStat 是 `Path.stat()` 的那三个被用到的字段（`Mode` 是 **POSIX st_mode**，
// 含文件类型位 —— zip 的 `external_attr` 靠它）。
type FileStat struct {
	Size  int64
	Mode  int
	Mtime float64
}

// BuildFS 是构建面的文件系统原语（读+写）。
type BuildFS interface {
	IsFile(path string) bool
	IsDir(path string) bool
	Exists(path string) bool
	Stat(path string) (FileStat, error)
	ReadText(path string) (string, error)
	ReadBytes(path string) ([]byte, error)
	Rglob(root string, pattern string) []string
	Glob(base string, pattern string) []string
	Resolve(path string) string
	MkdirAll(path string) error
	WriteText(path string, text string, newline string) error
	WriteBytes(path string, data []byte) error
	Chmod(path string, mode int) error
	RemoveAll(path string) error
	Copy2(src string, dst string) error
}

// ZipInfo 是 `zipfile.ZipInfo` 的三个被设过的字段。
type ZipInfo struct {
	Name         string
	DateTime     [6]int
	ExternalAttr uint32
	CompressType int
}

// ZipWriter 是一次 zip 写入（`ZipFile` 的上下文）。
type ZipWriter interface {
	Write(info ZipInfo, data []byte) error
	Close() error
}

// ZipOps 是 `zipfile.ZipFile(path, "w", compression=…)` 的注入点。
type ZipOps interface {
	Create(path string, compression int) (ZipWriter, error)
}

// RunOptions 复刻参考实现真正传进去的关键字参数。
type RunOptions struct {
	TimeoutSeconds *int
	Env            map[string]string
}

// RunResult 是 `subprocess.run(...)` 的三个被用到的字段。
type RunResult struct {
	Code   int
	Stdout string
	Stderr string
}

// RunFunc 是子进程唯一入口（生产实现只能走 `internal/proc`）。
type RunFunc func(argv []string, opts RunOptions) (*RunResult, error)

// TimeParts 是 `time.struct_time` 的前六个字段。
type TimeParts struct {
	Year, Month, Day, Hour, Min, Sec int
}

// Clock 是 `time` 这一层的四个被用到的名字。
type Clock interface {
	Now() float64
	Gmtime(seconds float64) TimeParts
	Localtime(seconds float64) TimeParts
	Strftime(format string, parts TimeParts) string
}

// BuildDeps 构建面的注入点（**逐个点名**，`Require()` 缺哪个 panic 哪个）。
type BuildDeps struct {
	FS         BuildFS
	Zip        ZipOps
	Run        RunFunc
	Environ    func(name string) (string, bool)
	Which      func(name string) string
	Clock      Clock
	Executable func() string
	Version    func() string
	GateEnv    func(string) string
}

// Require 逐个点名缺的注入点（缺 `Zip` 会产出一个空 zip、缺 `Clock` 会让清单时间恒为 0、
// 缺 `Run` 会把"没自检"伪装成"自检通过"）。
func (d BuildDeps) Require() {
	missing := []string{}
	check := func(name string, present bool) {
		if !present {
			missing = append(missing, name)
		}
	}
	check("FS", d.FS != nil)
	check("Zip", d.Zip != nil)
	check("Run", d.Run != nil)
	check("Environ", d.Environ != nil)
	check("Which", d.Which != nil)
	check("Clock", d.Clock != nil)
	check("Executable", d.Executable != nil)
	check("Version", d.Version != nil)
	check("GateEnv", d.GateEnv != nil)
	if len(missing) > 0 {
		panic("packaging: 构建面缺少注入点 " + strings.Join(missing, "、") +
			"（缺一个都会给出「看着像成功」的假结论，见 docs/go-architecture.md §10.4 第 33/43 条）")
	}
}

// InjectionPointCount 是构建面 `BuildDeps` 的注入点个数。
func BuildInjectionPointCount() int { return 9 }

// ── 依赖闭包（来自 uv.lock） ───────────────────────────────────────────────

type lockDocument struct {
	Package []struct {
		Name         string `toml:"name"`
		Version      string `toml:"version"`
		Dependencies []struct {
			Name string `toml:"name"`
		} `toml:"dependencies"`
	} `toml:"package"`
}

func (d BuildDeps) readLock(lockPath string) (*lockDocument, error) {
	text, err := d.FS.ReadText(lockPath)
	if err != nil {
		return nil, err
	}
	var doc lockDocument
	if err := toml.Unmarshal([]byte(text), &doc); err != nil {
		return nil, err
	}
	return &doc, nil
}

// RuntimeClosure 按 `uv.lock` 求运行时依赖闭包（传递、去重、稳定排序）。
//
// 只用 `dependencies` 字段：**可选 extras 不进闭包**（例如 vector 的 chromadb/fastembed）。
func (d BuildDeps) RuntimeClosure(lockPath string, root string) ([]string, error) {
	doc, err := d.readLock(lockPath)
	if err != nil {
		return nil, err
	}
	packages := map[string][]string{}
	for _, entry := range doc.Package {
		name := entry.Name
		if name == "" {
			continue
		}
		deps := []string{}
		for _, dep := range entry.Dependencies {
			if dep.Name != "" {
				deps = append(deps, dep.Name)
			}
		}
		packages[name] = deps
	}
	if _, ok := packages[root]; !ok {
		return nil, fmt.Errorf("uv.lock 里没有 %s 包：%s", root, lockPath)
	}
	seen := map[string]bool{}
	order := []string{}
	stack := append([]string{}, packages[root]...)
	for len(stack) > 0 {
		name := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if seen[name] {
			continue
		}
		if _, ok := packages[name]; !ok {
			continue
		}
		seen[name] = true
		order = append(order, name)
		stack = append(stack, packages[name]...)
	}
	sort.Strings(order)
	return order, nil
}

// PackageVersions 取闭包里每个包的版本（uv.lock 是单一事实来源）。
func (d BuildDeps) PackageVersions(lockPath string, names []string) (map[string]any, error) {
	doc, err := d.readLock(lockPath)
	if err != nil {
		return nil, err
	}
	wanted := map[string]bool{}
	for _, name := range names {
		wanted[name] = true
	}
	versions := map[string]any{}
	for _, entry := range doc.Package {
		if wanted[entry.Name] {
			versions[entry.Name] = entry.Version
		}
	}
	return versions, nil
}

// ── 从 site-packages 精确取文件（按 RECORD） ───────────────────────────────

// DistInfoDir 找包的 `.dist-info` 目录（名字里的 `-`/`_`/大小写都不敏感）。
func (d BuildDeps) DistInfoDir(sitePackages string, name string) (string, bool) {
	normalized := strings.ToLower(strings.ReplaceAll(name, "-", "_"))
	matches := d.FS.Glob(sitePackages, "*.dist-info")
	sort.Strings(matches)
	for _, candidate := range matches {
		base := hostpath.Name(candidate)
		if len(base) < len(".dist-info") {
			continue
		}
		stem := strings.Split(base[:len(base)-len(".dist-info")], "-")[0]
		if strings.ToLower(strings.ReplaceAll(stem, "-", "_")) == normalized {
			return candidate, true
		}
	}
	return "", false
}

// CollectFiles 返回 `{相对 site-packages 的路径: 源路径}` 与"没找到的包"列表。
//
// 以 `RECORD` 为准；没有 RECORD 时退化为"复制该包同名目录/模块文件"。
func (d BuildDeps) CollectFiles(sitePackages string, names []string) (map[string]string, []string, error) {
	files := map[string]string{}
	missing := []string{}
	for _, name := range names {
		distInfo, found := d.DistInfoDir(sitePackages, name)
		record := ""
		if found {
			record = hostpath.Join(distInfo, "RECORD")
		}
		picked := 0
		if record != "" && d.FS.IsFile(record) {
			text, err := d.FS.ReadText(record)
			if err != nil {
				return nil, nil, err
			}
			for _, line := range pySplitLines(text) {
				rel := strings.TrimSpace(strings.SplitN(line, ",", 2)[0])
				if rel == "" || strings.HasPrefix(rel, "/") || hasDotDot(rel) {
					continue // 绝对路径 / 装到 bin 的脚本：不进包
				}
				if strings.HasSuffix(rel, ".pyc") || strings.Contains(rel, "__pycache__") {
					continue
				}
				source := hostpath.Join(sitePackages, rel)
				if !d.FS.IsFile(source) {
					continue
				}
				if strings.HasSuffix(rel, ".dist-info/RECORD") {
					continue // RECORD 自身不复刻（哈希会自指）
				}
				files[rel] = source
				picked++
			}
		}
		if picked == 0 { // 兜底：无 RECORD 的包
			picked = d.copyByName(sitePackages, name, files)
		}
		if picked == 0 {
			missing = append(missing, name)
		}
	}
	return files, missing, nil
}

// copyByName 是"无 RECORD 时的兜底"：按包名的目录 / 模块文件复制。
//
// **登记在案**：参考实现的 `variants` 是**集合**（迭代序受 `PYTHONHASHSEED` 影响），
// Go 侧用固定顺序 `[原名, _ 形态, 小写 _ 形态]`。两侧对"只有一种写法的包名"结果一致；
// 带 `-`/`_` 的包名在参考实现里本来就不是确定性的，所以那一支不进契约。
func (d BuildDeps) copyByName(sitePackages string, name string, files map[string]string) int {
	variants := []string{name, strings.ReplaceAll(name, "-", "_"),
		strings.ToLower(strings.ReplaceAll(name, "-", "_"))}
	seen := map[string]bool{}
	picked := 0
	for _, variant := range variants {
		if seen[variant] {
			continue
		}
		seen[variant] = true
		directory := hostpath.Join(sitePackages, variant)
		if d.FS.IsDir(directory) && !strings.Contains(directory, "__pycache__") {
			for _, item := range d.FS.Rglob(directory, "*") {
				if d.FS.IsFile(item) && !strings.Contains(item, "__pycache__") &&
					pathSuffix(item) != ".pyc" {
					files[relativeTo(item, sitePackages)] = item
					picked++
				}
			}
			break
		}
		module := hostpath.Join(sitePackages, variant+".py")
		if d.FS.IsFile(module) {
			files[hostpath.Name(module)] = module
			picked++
			break
		}
	}
	return picked
}

// hasDotDot 复刻 `".." in Path(rel).parts`。
func hasDotDot(rel string) bool {
	for _, part := range strings.Split(strings.ReplaceAll(rel, "\\", "/"), "/") {
		if part == ".." {
			return true
		}
	}
	return false
}

// ── 树哈希 ───────────────────────────────────────────────────────────────────

// TreeStats 复刻 `_tree_stats`：文件数 / 体积 / 树哈希
// （排序后的 `相对路径:sha256(字节)` 串再哈希，用于安装完整性校验）。
func (d BuildDeps) TreeStats(root string) (int, int64, string, error) {
	items := d.FS.Rglob(root, "*")
	sort.Strings(items)
	count := 0
	size := int64(0)
	digest := sha256.New()
	for _, item := range items {
		if !d.FS.IsFile(item) {
			continue
		}
		data, err := d.FS.ReadBytes(item)
		if err != nil {
			return 0, 0, "", err
		}
		count++
		size += int64(len(data))
		sum := sha256.Sum256(data)
		digest.Write([]byte(relativeTo(item, root) + ":" + hex.EncodeToString(sum[:]) + "\n"))
	}
	return count, size, hex.EncodeToString(digest.Sum(nil)), nil
}

// ── 清单 ─────────────────────────────────────────────────────────────────────

// BundleManifest 是 `bundle.json` 的字段（**键序是契约**：安装器与远程 agent 都读它）。
type BundleManifest struct {
	Version        string
	CreatedAt      string
	PythonRequires string
	Packages       map[string]string
	FileCount      int
	SizeBytes      int64
	TreeSHA256     string
	Entrypoints    map[string]string
	Verified       bool
	VerifyOutput   string
}

// ToDict 复刻 `BundleManifest.to_dict()`（**键序照抄**；`packages` 按键排序）。
func (m *BundleManifest) ToDict() *pyjson.Object {
	packages := pyjson.NewObject()
	keys := make([]string, 0, len(m.Packages))
	for key := range m.Packages {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		packages.Set(key, m.Packages[key])
	}
	entrypoints := pyjson.NewObject()
	eKeys := make([]string, 0, len(m.Entrypoints))
	for key := range m.Entrypoints {
		eKeys = append(eKeys, key)
	}
	sort.Strings(eKeys)
	for _, key := range eKeys {
		entrypoints.Set(key, m.Entrypoints[key])
	}
	return pyjson.NewObjectFrom(
		pyjson.F("schema", BundleSchema),
		pyjson.F("version", m.Version),
		pyjson.F("created_at", m.CreatedAt),
		pyjson.F("python_requires", m.PythonRequires),
		pyjson.F("packages", packages),
		pyjson.F("file_count", m.FileCount),
		pyjson.F("size_bytes", m.SizeBytes),
		pyjson.F("tree_sha256", m.TreeSHA256),
		pyjson.F("entrypoints", entrypoints),
		pyjson.F("verified", m.Verified),
	)
}

// ── 干净环境自检 ─────────────────────────────────────────────────────────────

// VerifyBundle 在**干净环境**里跑 `python -m deployfix version`：不继承 VIRTUAL_ENV/PYTHONPATH/代理。
//
// 这是"包是否真的自包含"的**唯一可信证据** —— 只在本机 venv 里跑通不算。
func (d BuildDeps) VerifyBundle(outDir string, pythonExe string, timeout int) (bool, string, error) {
	out := outDir
	exe := pythonExe
	if exe == "" {
		exe = d.Which("python3")
	}
	if exe == "" {
		exe = d.Which("python")
	}
	if exe == "" {
		exe = d.Executable()
	}
	pathValue, ok := d.Environ("PATH")
	if !ok {
		pathValue = "/usr/bin:/bin"
	}
	homeValue, ok := d.Environ("HOME")
	if !ok {
		homeValue = "/tmp"
	}
	env := map[string]string{
		"PATH":                    pathValue,
		"PYTHONPATH":              hostpath.Join(out, "app") + string(os.PathListSeparator) + hostpath.Join(out, "site-packages"),
		"PYTHONNOUSERSITE":        "1",
		"PYTHONDONTWRITEBYTECODE": "1",
		"HOME":                    homeValue,
		// 刻意不带 VIRTUAL_ENV / PYTHONHOME：证明分发包不依赖开发环境
	}
	seconds := timeout
	result, err := d.Run([]string{exe, "-m", "deployfix", "version"},
		RunOptions{TimeoutSeconds: &seconds, Env: env})
	if err != nil {
		return false, "自检无法执行：" + err.Error(), nil
	}
	output := strings.TrimSpace(result.Stdout + result.Stderr)
	return result.Code == 0 && strings.Contains(output, "DeployFix"), output, nil
}

// ── zip ─────────────────────────────────────────────────────────────────────

// ZipBundle 把分发包目录打成 zip（安装器与远程 agent 都用这个形态搬运）。
//
// **必须自己写 `ZipInfo.external_attr`**：`ZipFile.write` 默认不带 Unix 权限位，
// 解压后启动器 `engine` 会丢掉可执行位（实测踩到 `Permission denied`）。
func (d BuildDeps) ZipBundle(outDir string, zipPath string) (string, error) {
	out := outDir
	target := zipPath
	if target == "" {
		target = withSuffix(out, ".zip")
	}
	writer, err := d.Zip.Create(target, ZipDeflated)
	if err != nil {
		return "", err
	}
	items := d.FS.Rglob(out, "*")
	sort.Strings(items)
	for _, item := range items {
		if !d.FS.IsFile(item) {
			continue
		}
		stat, err := d.FS.Stat(item)
		if err != nil {
			_ = writer.Close()
			return "", err
		}
		parts := d.Clock.Localtime(stat.Mtime)
		data, err := d.FS.ReadBytes(item)
		if err != nil {
			_ = writer.Close()
			return "", err
		}
		info := ZipInfo{
			Name:         strings.ReplaceAll(relativeTo(item, out), string(os.PathSeparator), "/"),
			DateTime:     [6]int{parts.Year, parts.Month, parts.Day, parts.Hour, parts.Min, parts.Sec},
			ExternalAttr: uint32(stat.Mode&0xFFFF) << 16,
			CompressType: ZipDeflated,
		}
		if err := writer.Write(info, data); err != nil {
			_ = writer.Close()
			return "", err
		}
	}
	if err := writer.Close(); err != nil {
		return "", err
	}
	return target, nil
}

// ── 构建 ─────────────────────────────────────────────────────────────────────

// BuildBundleOptions 是 `build_bundle(...)` 的参数。
//
// **登记在案**：参考实现的 `site_packages` 缺省值取**当前解释器**的站点包
// （`_current_site_packages()`）—— Go 没有解释器，所以这里**必须显式给**
// （不给就报错，而不是悄悄用一个"猜出来的"目录）。
type BuildBundleOptions struct {
	OutDir       string
	LockPath     string
	SrcDir       string
	SitePackages string
	Version      string
	Verify       bool
	// RepoRoot 只在缺省 `LockPath` / `SrcDir` 时用到（参考实现按 `__file__` 推）。
	RepoRoot string
}

// BuildBundle 构建分发包目录（幂等：先清空目标目录）。返回清单（含自检结果）。
func (d BuildDeps) BuildBundle(opts BuildBundleOptions) (*BundleManifest, error) {
	if GateClosedWrite(d.GateEnv) {
		return nil, ErrWriteGateClosed
	}
	lockFile := opts.LockPath
	if lockFile == "" {
		lockFile = hostpath.Join(opts.RepoRoot, "uv.lock")
	}
	source := opts.SrcDir
	if source == "" {
		source = hostpath.Join(opts.RepoRoot, "src", "deployfix")
	}
	if opts.SitePackages == "" {
		return nil, fmt.Errorf("packaging: 必须显式给 SitePackages" +
			"（Go 没有解释器，参考实现那处取的是当前解释器的站点包）")
	}
	out := opts.OutDir
	if d.FS.Exists(out) {
		if err := d.FS.RemoveAll(out); err != nil {
			return nil, err
		}
	}
	if err := d.FS.MkdirAll(hostpath.Join(out, "app")); err != nil {
		return nil, err
	}
	if err := d.FS.MkdirAll(hostpath.Join(out, "site-packages")); err != nil {
		return nil, err
	}

	names, err := d.RuntimeClosure(lockFile, RootPackage)
	if err != nil {
		return nil, err
	}
	files, missing, err := d.CollectFiles(opts.SitePackages, names)
	if err != nil {
		return nil, err
	}
	relKeys := make([]string, 0, len(files))
	for rel := range files {
		relKeys = append(relKeys, rel)
	}
	sort.Strings(relKeys)
	for _, rel := range relKeys {
		target := hostpath.Join(out, "site-packages", rel)
		if err := d.FS.Copy2(files[rel], target); err != nil {
			return nil, err
		}
	}

	appTarget := hostpath.Join(out, "app", "deployfix")
	if err := d.FS.MkdirAll(appTarget); err != nil {
		return nil, err
	}
	srcItems := d.FS.Rglob(source, "*")
	sort.Strings(srcItems)
	for _, item := range srcItems {
		if !d.FS.IsFile(item) {
			continue
		}
		if strings.Contains(item, "__pycache__") || pathSuffix(item) == ".pyc" {
			continue
		}
		target := hostpath.Join(appTarget, relativeTo(item, source))
		if err := d.FS.Copy2(item, target); err != nil {
			return nil, err
		}
	}

	if err := d.FS.WriteText(hostpath.Join(out, "engine"), launcherSH, "\n"); err != nil {
		return nil, err
	}
	if err := d.FS.Chmod(hostpath.Join(out, "engine"), 0o755); err != nil {
		return nil, err
	}
	if err := d.FS.WriteText(hostpath.Join(out, "engine.cmd"), launcherCMD, "\r\n"); err != nil {
		return nil, err
	}

	version := opts.Version
	if version == "" {
		version = d.Version()
	}
	now := d.Clock.Now()
	createdAt := d.Clock.Strftime("%Y-%m-%dT%H:%M:%SZ", d.Clock.Gmtime(now))
	versions, err := d.PackageVersions(lockFile, names)
	if err != nil {
		return nil, err
	}
	packages := map[string]string{}
	for key, value := range versions {
		packages[key] = fmt.Sprint(value)
	}
	manifest := &BundleManifest{
		Version:        version,
		CreatedAt:      createdAt,
		PythonRequires: d.pythonRequires(opts.RepoRoot),
		Packages:       packages,
		Entrypoints:    map[string]string{"posix": "engine", "windows": "engine.cmd"},
	}
	if len(missing) > 0 {
		manifest.Entrypoints["missing_packages"] = strings.Join(sortedCopy(missing), ",")
	}
	count, size, digest, err := d.TreeStats(out)
	if err != nil {
		return nil, err
	}
	manifest.FileCount = count
	manifest.SizeBytes = size
	manifest.TreeSHA256 = digest

	if opts.Verify {
		if GateClosedSubprocess(d.GateEnv) {
			return nil, ErrSubprocessGateClosed
		}
		ok, output, err := d.VerifyBundle(out, "", 120)
		if err != nil {
			return nil, err
		}
		manifest.Verified = ok
		manifest.VerifyOutput = output
		if !ok {
			return nil, fmt.Errorf("分发包自检失败（产物不完整）：\n%s", output)
		}
	}

	text, err := pyjson.Indent(manifest.ToDict(), "  ")
	if err != nil {
		return nil, err
	}
	if err := d.FS.WriteText(hostpath.Join(out, ManifestName), text, "\n"); err != nil {
		return nil, err
	}
	return manifest, nil
}

// pythonRequires 读 `pyproject.toml` 的 `requires-python`（读不到 → 空串）。
func (d BuildDeps) pythonRequires(repoRoot string) string {
	if repoRoot == "" {
		return ""
	}
	text, err := d.FS.ReadText(hostpath.Join(repoRoot, "pyproject.toml"))
	if err != nil {
		return ""
	}
	var doc struct {
		Project struct {
			RequiresPython string `toml:"requires-python"`
		} `toml:"project"`
	}
	if err := toml.Unmarshal([]byte(text), &doc); err != nil {
		return ""
	}
	return doc.Project.RequiresPython
}

// ── 小工具 ───────────────────────────────────────────────────────────────────

func relativeTo(path string, base string) string { return hostpath.RelativeTo(path, base) }

// withSuffix 复刻 `Path(p).with_suffix(suffix)`。
func withSuffix(path string, suffix string) string {
	name := hostpath.Name(path)
	index := strings.LastIndex(name, ".")
	stem := name
	if index > 0 {
		stem = name[:index]
	}
	parent := path[:len(path)-len(name)]
	return hostpath.Str(parent + stem + suffix)
}

// pathSuffix 复刻 `Path(p).suffix` 的那一份实现**复用** `packaging.go` 里的（`find_engine_bundle`
// 那块先用上的）—— 宿主路径词法在本包只有一份。

// pySplitLines 复刻 `str.splitlines()` 的常见分支（`\n` / `\r\n` / `\r`）。
func pySplitLines(text string) []string {
	if text == "" {
		return []string{}
	}
	normalized := strings.ReplaceAll(text, "\r\n", "\n")
	normalized = strings.ReplaceAll(normalized, "\r", "\n")
	return strings.Split(normalized, "\n")
}

func sortedCopy(items []string) []string {
	out := append([]string{}, items...)
	sort.Strings(out)
	return out
}

// BuildConstants 把构建面的常量交给金标对账（`constants` 那一段）。
func BuildConstants() *pyjson.Object {
	return pyjson.NewObjectFrom(
		pyjson.F("BUNDLE_SCHEMA", BundleSchema),
		pyjson.F("MANIFEST_NAME", ManifestName),
		pyjson.F("ROOT_PACKAGE", RootPackage),
		pyjson.F("LAUNCHER_SH", launcherSH),
		pyjson.F("LAUNCHER_CMD", launcherCMD),
		pyjson.F("ENGINE_ENTRYPOINTS", pyjson.NewObjectFrom(
			pyjson.F("posix", "engine"), pyjson.F("windows", "engine.cmd"))),
	)
}
