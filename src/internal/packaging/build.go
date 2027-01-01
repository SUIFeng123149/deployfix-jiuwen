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

func LauncherSH() string { return launcherSH }

// LauncherCMD 是 Windows 启动器正文。
func LauncherCMD() string { return launcherCMD }

// ZipDeflated 是 `zipfile.ZIP_DEFLATED`。
const ZipDeflated = 8

// ── 闸门（默认全关）─────────────────────────────────────────────────────────

const (
	EnvAllowSubprocess = "DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS"
	EnvAllowWrite      = "DEPLOYFIX_PACKAGING_ALLOW_WRITE"
)

// GateClosedError 生产原语在闸门关着时交回的 error。
type GateClosedError struct {
	Env  string
	What string
}

func (e GateClosedError) Error() string {
	return e.What + "未执行（闸门未开：" + e.Env + "=1）"
}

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

func ResetSentinels() {
	externalCalls.Store(0)
	writeCalls.Store(0)
}

// ── 原语接口 ─────────────────────────────────────────────────────────────────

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
					continue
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

func hasDotDot(rel string) bool {
	for _, part := range strings.Split(strings.ReplaceAll(rel, "\\", "/"), "/") {
		if part == ".." {
			return true
		}
	}
	return false
}

// ── 树哈希 ───────────────────────────────────────────────────────────────────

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

type BuildBundleOptions struct {
	OutDir       string
	LockPath     string
	SrcDir       string
	SitePackages string
	Version      string
	Verify       bool
	RepoRoot     string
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
