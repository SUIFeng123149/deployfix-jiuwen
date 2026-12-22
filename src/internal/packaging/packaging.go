// Package packaging 是 `packaging.py::find_engine_bundle` 的 Go 实现（P2 第十九块）：
// **找一个可用的引擎分发包**（`engine.zip` 优先，其次目录）—— 界面「首次推送引擎」用它预填。
//
// 它是 `/api/v1/remote/bundle` 的实现（那一条是 http `notYet` 里最后两条之一）。
//
// 按"最可能"的顺序找：**环境变量 → 客户端安装目录 → LOCALAPPDATA → 仓库 `dist/artifacts`
// （按名字倒序）→ 老布局 `dist/engine.zip` / `dist/engine` → 当前目录 → extra**。
// 找不到**不是错误**（远端可能已经装过引擎了），所以返回 `found=false` + 候选清单，
// 让界面能告诉用户"怎么生成一个"。
//
// # 注入面（这一层真的会读这台机器的文件系统）
//
//	FS          `pathlib.Path` 的读面（is_dir / is_file / exists / stat / read_text /
//	            glob / rglob）+ `Path(p).resolve()`
//	ReadZip     `zipfile.ZipFile(path).open("bundle.json")`
//	Environ     `os.environ.get`
//	Executable  `sys.executable`（冻结客户端的安装根）
//	ModuleFile  `packaging.__file__`（源码仓库的 `dist/`）
//	Cwd         `Path.cwd()`
//
// 金标重放把这七个全换成假件、**一次真读盘都没有**；生产装配 `System()` 接真实现
// （**只读**：不写盘、不起子进程、不出网）。
//
// # 有意差异（登记在 docs §12.18）
//
//   - 路径归一用 `filepath.Clean`（`..` 会被吃掉），而 `PurePath` **保留 `..`** ——
//     本函数的候选全是自己拼出来的固定段，唯一可能带 `..` 的是 `DEPLOYFIX_ENGINE_BUNDLE`
//     那个环境变量值（真机上没人这么写）；
//   - `sorted(glob(...), reverse=True)` 的排序口径：Python 比的是 `PurePath`（即归一后的
//     字符串），Go 侧比的是 `filepath.Clean` 之后的字符串（同上）；
//   - `Path.suffix` 的"前导点不算后缀"口径照抄（`engine.ZIP` 不命中 `.zip`）。
package packaging

import (
	"encoding/json"
	"sort"
	"strconv"
	"strings"

	"deployfix/src/internal/hostpath"
	"deployfix/src/internal/pyjson"
)

// 常量表（**逐字节照抄**参考实现；常量表也是契约）。
const (
	// BundleSchema 分发包清单的 schema 号。
	BundleSchema = 1
	// ManifestName 清单文件名。
	ManifestName = "bundle.json"
	// RootPackage 引擎的顶层包名。
	RootPackage = "deployfix"
)

// FindHint 找到分发包时的提示（用户可见文案，逐字）。
const FindHint = "远端没装引擎时先推它（推一次就够，之后会复用）"

// NotFoundHint 找不到时的提示（**逐字**，里面有生成产物的完整命令）。
//
// ⚠ **2026-10-08 订正（有意变更契约，已重算金标）**：原来那句命令是
// `python -m deployfix.packaging build --zip` —— **Python 时代的入口，早就没了**
// （`src/` 里没有那个包；参考实现按 `D52` 归档在 `python-reference/`）。
// 照它敲只会得到"模块不存在"。改成**现行的 Go 发行链**命令，
// 并把产物落点补全（`dist/gobuild/` 是开发档、`dist/artifacts/` 是正式档，两条搜索都认）。
const NotFoundHint = "没找到引擎分发包：在源码仓库里跑 " +
	"`bash _scratch/round_batch16/blockD/build_engine_release.sh`" +
	"（Go 形态产物落 `dist/gobuild/deployfix-engine-<版本>.zip`；正式档才进 `dist/artifacts/`），" +
	"或把已有的包路径填进来"

// ZipReader 是 `zipfile.ZipFile(path).open(name).read()` 的注入点。
type ZipReader func(zipPath string, name string) ([]byte, error)

// BundleFS 是这一层的文件原语（**只读**：这一层不写盘）。
type BundleFS interface {
	// Resolve 对应 `Path(p).resolve()`（`sys.executable` / `__file__` 两条要先解析）。
	Resolve(path string) string
	IsDir(path string) bool
	IsFile(path string) bool
	Exists(path string) bool
	// StatSize 对应 `Path(p).stat().st_size`（取不到 → false）。
	StatSize(path string) (int64, bool)
	// ReadText 对应 `Path(p).read_text(encoding="utf-8")`。
	ReadText(path string) (string, error)
	// Glob 对应 `Path(base).glob(pattern)`（**一层**；目录不存在 → 空表）。
	Glob(base string, pattern string) []string
	// RGlob 对应 `Path(base).rglob("*")`（**递归**；目录不存在 → 空表）。
	RGlob(base string, pattern string) []string
}

// Deps 这一层的注入点（**逐个点名**，`Require()` 缺哪个 panic 哪个）。
type Deps struct {
	FS         BundleFS
	ReadZip    ZipReader
	Environ    func(name string) (string, bool)
	Executable func() string
	ModuleFile func() string
	Cwd        func() string
}

// Require 逐个点名缺的注入点（缺 FS 会静默"什么都没找到"、缺 Environ 会看不见
// `DEPLOYFIX_ENGINE_BUNDLE`、缺 ModuleFile 会找不到源码仓库里的 `dist/`）。
func (d Deps) Require() {
	missing := []string{}
	check := func(name string, present bool) {
		if !present {
			missing = append(missing, name)
		}
	}
	check("FS", d.FS != nil)
	check("ReadZip", d.ReadZip != nil)
	check("Environ", d.Environ != nil)
	check("Executable", d.Executable != nil)
	check("ModuleFile", d.ModuleFile != nil)
	check("Cwd", d.Cwd != nil)
	if len(missing) > 0 {
		panic("packaging: FindEngineBundle 缺少注入点 " + strings.Join(missing, "、") +
			"（缺一个都会给出「看着像成功」的假结论，见 docs/go-architecture.md §10.4 第 33/43 条）")
	}
}

// FindOptions 复刻 `find_engine_bundle(extra=…, roots=…)` 的两个参数。
//
// **`UseRoots` 对应"`roots is not None`"**：给定时**只用这些候选**（测试用；默认那批会顺着
// `__file__` 找到开发机上的真包，让"找不到"这类用例没法测）。
type FindOptions struct {
	Extra    []string
	Roots    []string
	UseRoots bool
}

// FindEngineBundle 复刻 `find_engine_bundle`：找一个可用的引擎分发包。
//
// 返回**保序对象**（键序 = 参考实现的 dict 字面量：found / path / version / size_mb /
// candidates / hint）—— 它会原样进 `/api/v1/remote/bundle` 的响应体（§10.4 第 77 条）。
func (d Deps) FindEngineBundle(opts FindOptions) *pyjson.Object {
	candidates := []string{}
	if opts.UseRoots {
		// 参考实现：`candidates = roots + extra`、`roots = []`、`env = None`
		// ——后面那段默认搜索整个跳过（判据是 `roots is None`）。
		for _, item := range opts.Roots {
			candidates = append(candidates, cleanPath(item))
		}
		for _, item := range opts.Extra {
			candidates = append(candidates, cleanPath(item))
		}
	} else {
		if env, _ := d.Environ("DEPLOYFIX_ENGINE_BUNDLE"); env != "" {
			candidates = append(candidates, cleanPath(env))
		}
		// 冻结客户端：<安装根>\app\DeployFix\DeployFix.exe → 安装根（engine.zip 就放安装根）
		if exe := cleanPath(d.FS.Resolve(d.Executable())); exe != "" {
			for _, up := range pathParents(exe, 4) {
				candidates = append(candidates, joinPath(up, "engine.zip"), joinPath(up, "engine"))
			}
		}
		if local, _ := d.Environ("LOCALAPPDATA"); local != "" {
			candidates = append(candidates,
				joinPath(local, "DeployFix", "engine.zip"),
				joinPath(local, "DeployFix", "engine"))
		}
		// 源码仓库：标准交付物 `dist/artifacts/deployfix-engine-<版本>.zip` 优先，
		// 再兼容老布局 `dist/engine.zip` / `dist/engine`（v0.56.44 改名，老工作区仍能用）
		if here := cleanPath(d.FS.Resolve(d.ModuleFile())); here != "" {
			for _, up := range pathParents(here, 5) {
				candidates = append(candidates, d.globDescending(
					joinPath(up, "dist", "artifacts"), "deployfix-engine-*.zip")...)
				candidates = append(candidates,
					joinPath(up, "dist", "build", "engine"),
					joinPath(up, "dist", "engine.zip"),
					joinPath(up, "dist", "engine"))
			}
		}
		// 注意 `Path.cwd()` 在参考实现里被调了**三次**（glob 的基、`engine.zip`、`engine`）——
		// 调用次数本身进契约（`calls` 逐条对账），所以这里不许"顺手复用一次结果"。
		cwdForGlob := cleanPath(d.Cwd())
		candidates = append(candidates, d.globDescending(
			joinPath(cwdForGlob, "dist", "artifacts"), "deployfix-engine-*.zip")...)
		cwdForZip := cleanPath(d.Cwd())
		cwdForDir := cleanPath(d.Cwd())
		candidates = append(candidates,
			joinPath(cwdForZip, "dist", "engine.zip"), joinPath(cwdForDir, "dist", "engine"))
		for _, item := range opts.Extra {
			candidates = append(candidates, cleanPath(item))
		}
	}

	seen := []string{}
	for _, cand := range candidates {
		size := int64(0)
		switch {
		case d.FS.IsDir(cand):
			// `if not (cand / "bundle.json").exists(): continue`
			if !d.FS.Exists(joinPath(cand, ManifestName)) {
				continue
			}
			total, ok := d.dirSize(cand)
			if !ok {
				continue
			}
			size = total
		case d.FS.IsFile(cand) && pathSuffix(cand) == ".zip":
			value, ok := d.FS.StatSize(cand)
			if !ok {
				continue
			}
			size = value
		default:
			continue
		}
		seen = append(seen, cand)
		return pyjson.NewObjectFrom(
			pyjson.F("found", true),
			pyjson.F("path", cand),
			pyjson.F("version", d.VersionOf(cand)),
			pyjson.F("size_mb", roundTwoDecimals(size)),
			pyjson.F("candidates", pyjson.AsList(seen)),
			pyjson.F("hint", FindHint),
		)
	}
	return pyjson.NewObjectFrom(
		pyjson.F("found", false),
		pyjson.F("path", ""),
		pyjson.F("version", ""),
		pyjson.F("size_mb", float64(0)),
		pyjson.F("candidates", pyjson.AsList(candidates)),
		pyjson.F("hint", NotFoundHint),
	)
}

// VersionOf 复刻 `version_of(path)`：目录读 `bundle.json`，zip 读包里同名条目；**探测不该抛**，
// 任何失败 → 空串。
func (d Deps) VersionOf(path string) string {
	if d.FS.IsDir(path) {
		text, err := d.FS.ReadText(joinPath(path, ManifestName))
		if err != nil {
			return ""
		}
		return versionFromJSON([]byte(text))
	}
	data, err := d.ReadZip(path, ManifestName)
	if err != nil {
		return ""
	}
	return versionFromJSON(data)
}

// versionFromJSON 复刻 `str(json.loads(text).get("version") or "")`。
func versionFromJSON(data []byte) string {
	parsed, err := pyjson.DecodeObject(data)
	if err != nil {
		return ""
	}
	value, present := parsed.Get("version")
	if !present {
		return ""
	}
	return truthyString(value)
}

// truthyString 复刻 `str(x or "")`（`0` / `false` / `null` / `""` 都落到空串）。
//
// **登记在案**：容器类型的 `str()` 走 `fmt` 的表示（与 Python 的 `repr` 不同）——
// 真配置里 `version` 永远是字符串，金标也没覆盖容器（与 capabilities 的 `pyStr` 同族）。
func truthyString(value any) string {
	switch item := value.(type) {
	case nil:
		return ""
	case bool:
		if item {
			return "True"
		}
		return ""
	case string:
		return item
	case json.Number:
		if number, err := item.Float64(); err == nil && number == 0 {
			return ""
		}
		return item.String()
	}
	return ""
}

// dirSize 复刻 `sum(f.stat().st_size for f in cand.rglob("*") if f.is_file())`。
func (d Deps) dirSize(root string) (int64, bool) {
	total := int64(0)
	for _, item := range d.FS.RGlob(root, "*") {
		if !d.FS.IsFile(item) {
			continue
		}
		value, ok := d.FS.StatSize(item)
		if !ok {
			return 0, false
		}
		total += value
	}
	return total, true
}

// globDescending 复刻 `sorted(Path(base).glob(pattern), reverse=True)`。
// GlobDescending 复刻 `sorted(Path(base).glob(pattern), reverse=True)`。
//
// **导出**（2026-10-08）：CLI 侧要按同样的"倒序"口径给 `FindEngineBundle` 补候选
// （Go 发行链的产物在 `dist/gobuild/`，不在被冻结的默认搜索里），复用同一份实现，
// 免得再抄一份排序语义（`docs/dev/go-architecture.md` §10.4 第 122 条：同一种词法抄三份就是教训）。
func (d Deps) GlobDescending(base string, pattern string) []string {
	return d.globDescending(base, pattern)
}

func (d Deps) globDescending(base string, pattern string) []string {
	matches := append([]string{}, d.FS.Glob(base, pattern)...)
	sort.Sort(sort.Reverse(sort.StringSlice(matches)))
	return matches
}

// ── 路径小工具（宿主语义；实现统一在 `internal/hostpath`）────────────────────
//
// P2 第二十块收口：这三处原来各写一份宿主路径词法（`filepath.Clean` 一族），
// 是 docs §10.4 第 122 条登记的**第三份**拷贝。实现已搬到 `internal/hostpath`。
// **口径变化（有意）**：`cleanPath` 以前用 `filepath.Clean`（会吃掉 `..`），
// 现在与 `PurePath` 一致地**保留 `..`** —— 那正是文件头"有意差异"里登记的那一条，
// 收口之后差异消失（金标 `packaging` 域逐条未变，见 §12.19）。

// cleanPath 复刻 `str(Path(p))`（**归一但不解析**）。
func cleanPath(path string) string { return hostpath.Str(path) }

// joinPath 复刻 `Path(base) / name / …`。
func joinPath(base string, names ...string) string { return hostpath.Join(base, names...) }

// pathParents 复刻 `list(Path(p).parents)[:limit]`。
func pathParents(path string, limit int) []string {
	parents := hostpath.Parents(path)
	if len(parents) > limit {
		return parents[:limit]
	}
	return parents
}

// pathSuffix 复刻 `Path(p).suffix`（**前导点不算后缀**：`.zip` 给空串）。
func pathSuffix(path string) string {
	name := hostpath.Name(path)
	if name == "" {
		return ""
	}
	if strings.HasPrefix(name, ".") && !strings.Contains(name[1:], ".") {
		return ""
	}
	index := strings.LastIndex(name, ".")
	if index <= 0 {
		return ""
	}
	return name[index:]
}

// roundTwoDecimals 复刻 `round(size / 1048576, 2)`（半值取偶、整数运算，见 envfingerprint
// 的 `roundOneDecimalKB` 同族说明）。
func roundTwoDecimals(size int64) float64 {
	scaled := size * 100
	quotient := scaled >> 20
	remainder := scaled & ((1 << 20) - 1)
	half := int64(1) << 19
	if remainder > half || (remainder == half && quotient%2 != 0) {
		quotient++
	}
	return float64(quotient) / 100
}

// Constants 把常量表交给金标对账（`constants` 那一段）。
func Constants() *pyjson.Object {
	return pyjson.NewObjectFrom(
		pyjson.F("BUNDLE_SCHEMA", BundleSchema),
		pyjson.F("MANIFEST_NAME", ManifestName),
		pyjson.F("ROOT_PACKAGE", RootPackage),
	)
}

// FormatSizeMB 复刻 `f"{size_mb}"` 之外的展示口径（诊断用，不进契约）。
func FormatSizeMB(sizeMB float64) string { return strconv.FormatFloat(sizeMB, 'f', -1, 64) }
