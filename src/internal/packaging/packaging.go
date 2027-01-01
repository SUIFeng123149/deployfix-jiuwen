package packaging

import (
	"encoding/json"
	"sort"
	"strconv"
	"strings"

	"deployfix/src/internal/hostpath"
	"deployfix/src/internal/pyjson"
)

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

const NotFoundHint = "没找到引擎分发包：在源码仓库里跑 " +
	"`bash _scratch/round_batch16/blockD/build_engine_release.sh`" +
	"（Go 形态产物落 `dist/gobuild/deployfix-engine-<版本>.zip`；正式档才进 `dist/artifacts/`），" +
	"或把已有的包路径填进来"

// ZipReader 是 `zipfile.ZipFile(path).open(name).read()` 的注入点。
type ZipReader func(zipPath string, name string) ([]byte, error)

type BundleFS interface {
	// Resolve 对应 `Path(p).resolve()`（`sys.executable` / `__file__` 两条要先解析）。
	Resolve(path string) string
	IsDir(path string) bool
	IsFile(path string) bool
	Exists(path string) bool
	StatSize(path string) (int64, bool)
	// ReadText 对应 `Path(p).read_text(encoding="utf-8")`。
	ReadText(path string) (string, error)
	Glob(base string, pattern string) []string
	RGlob(base string, pattern string) []string
}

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

type FindOptions struct {
	Extra    []string
	Roots    []string
	UseRoots bool
}

func (d Deps) FindEngineBundle(opts FindOptions) *pyjson.Object {
	candidates := []string{}
	if opts.UseRoots {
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

func (d Deps) GlobDescending(base string, pattern string) []string {
	return d.globDescending(base, pattern)
}

func (d Deps) globDescending(base string, pattern string) []string {
	matches := append([]string{}, d.FS.Glob(base, pattern)...)
	sort.Sort(sort.Reverse(sort.StringSlice(matches)))
	return matches
}

func cleanPath(path string) string { return hostpath.Str(path) }

func joinPath(base string, names ...string) string { return hostpath.Join(base, names...) }

func pathParents(path string, limit int) []string {
	parents := hostpath.Parents(path)
	if len(parents) > limit {
		return parents[:limit]
	}
	return parents
}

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

func Constants() *pyjson.Object {
	return pyjson.NewObjectFrom(
		pyjson.F("BUNDLE_SCHEMA", BundleSchema),
		pyjson.F("MANIFEST_NAME", ManifestName),
		pyjson.F("ROOT_PACKAGE", RootPackage),
	)
}

func FormatSizeMB(sizeMB float64) string { return strconv.FormatFloat(sizeMB, 'f', -1, 64) }
