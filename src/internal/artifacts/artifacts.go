// Package artifacts 是**产物命名与目录标准**的唯一实现（行为等价迁移自 src/deployfix/artifacts.py）。
//
// 命名即合同（用户 2026-09-16 报的「构建产物命名改标准」）：
//
//	文件名：deployfix-<kind>-<platform>-<arch>-<version>[.<ext>]
//	        kind: client | setup | engine
//	        platform: windows | linux | macos      （engine 与平台无关 → 省略）
//	        arch: x86_64 | arm64                   （统一词表；各生态自己的元数据里仍是 amd64/aarch64）
//
//	目录：  dist/artifacts/  交付物（给人下载的 + release/apt/winget 清单目录）
//	        dist/build/      中间产物（onedir / spec / work，不进发布）
//
// **与 Python 的两处有意差异**（写在这里免得被当成 bug）：
//  1. `ArtifactName` **没有 arch 参数** —— Python 侧的 `arch=` 从来没用过（已知债 D5），
//     保留只会让调用方以为"传了就会写进名字"。要保持兼容，所以名字里也**不加** arch；
//  2. "当前平台"取自 `runtime.GOOS/GOARCH`（Python 用 `platform.system()/machine()`）——
//     经归一表换算后两者同值（linux+amd64 → linux-x86_64）。
package artifacts

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
)

const (
	// Product 是产物名的产品前缀。
	Product = "deployfix"
	// ArtifactsDir 是交付物目录（相对仓库根）。
	ArtifactsDir = "dist/artifacts"
	// BuildDir 是中间产物目录（相对仓库根）。
	BuildDir = "dist/build"
)

// Kinds 是允许的产物类型。
var Kinds = []string{"client", "setup", "engine"}

// PlatformAliases 是"老键 → 新键"（老 install.json / 老 versions.json 里写过，读的时候要认）。
var PlatformAliases = map[string]string{
	"darwin-x86_64":   "macos-x86_64",
	"darwin-arm64":    "macos-arm64",
	"linux-aarch64":   "linux-arm64",
	"macos-aarch64":   "macos-arm64",
	"windows-aarch64": "windows-arm64",
}

var archAliases = map[string]string{
	"amd64": "x86_64", "x64": "x86_64", "x86-64": "x86_64", "x86_64": "x86_64",
	"arm64": "arm64", "aarch64": "arm64",
}

var systemAliases = map[string]string{
	"win": "windows", "windows": "windows", "win32": "windows",
	"linux": "linux", "linux2": "linux",
	"darwin": "macos", "macos": "macos", "mac": "macos", "osx": "macos",
}

var defaultExt = map[string]string{"client": "zip", "setup": "exe", "engine": "zip"}

// ArtifactError 表示产物名不合法（kind/platform/version 不认识）。
type ArtifactError struct{ Msg string }

func (e *ArtifactError) Error() string { return e.Msg }

func newArtifactError(format string, args ...any) *ArtifactError {
	return &ArtifactError{Msg: fmt.Sprintf(format, args...)}
}

// ArchKey 架构归一：`amd64`/`x64` → `x86_64`，`aarch64` → `arm64`；未知则**原样返回**（不改写事实）。
// 空入参 → 用当前进程的 `runtime.GOARCH`。
func ArchKey(machine string) string {
	text := strings.ToLower(strings.TrimSpace(machine))
	if text == "" {
		text = strings.ToLower(strings.TrimSpace(runtime.GOARCH))
		if text == "" {
			text = "unknown"
		}
	}
	if mapped, ok := archAliases[text]; ok {
		return mapped
	}
	return text
}

// PlatformKey 返回 `<平台>-<架构>`（产物平台标识）。
//
// PyInstaller 不交叉编译，产物只属于构建机平台 —— 所以它必须由**构建时的真实平台**推出来，不能猜
// （老实现返回 `darwin-*`，与本标准词表不一致）。空入参 → 用 `runtime.GOOS`/`GOARCH`。
func PlatformKey(system, machine string) string {
	text := strings.ToLower(strings.TrimSpace(system))
	if text == "" {
		text = strings.ToLower(strings.TrimSpace(runtime.GOOS))
		if text == "" {
			text = "unknown"
		}
	}
	systemKey, ok := systemAliases[text]
	if !ok {
		systemKey = text
	}
	return systemKey + "-" + ArchKey(machine)
}

// NormalizePlatform 把老键归一到新键（读老清单/老 install.json 用；认不出就原样返回）。
//
// 注意与 Python 一致的**两个怪癖**：没有 `-` 的键（连 `darwin`）不做系统词表归一；
// 空串返回空串。
func NormalizePlatform(key string) string {
	text := strings.ToLower(strings.TrimSpace(key))
	if mapped, ok := PlatformAliases[text]; ok {
		return mapped
	}
	if strings.Contains(text, "-") {
		system, machine, _ := strings.Cut(text, "-")
		return PlatformKey(system, machine)
	}
	return text
}

// PlatformCandidates 查清单时该试哪些键：新键优先，再补上历史别名（老客户端仍能拿到包）。
func PlatformCandidates(key string) []string {
	canon := NormalizePlatform(key)
	out := []string{}
	if canon != "" {
		out = append(out, canon)
	}
	// 保持 PLATFORM_ALIASES 的稳定顺序（Python 是 dict 插入序；Go 的 map 无序 → 按新键再按老键排序）
	olds := []string{}
	for old, newKey := range PlatformAliases {
		if newKey == canon {
			olds = append(olds, old)
		}
	}
	sort.Strings(olds)
	out = append(out, olds...)
	return dedupe(out)
}

func dedupe(items []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(items))
	for _, item := range items {
		if seen[item] {
			continue
		}
		seen[item] = true
		out = append(out, item)
	}
	return out
}

// ArtifactName 返回标准产物名：`deployfix-<kind>[-<平台>-<架构>]-<版本>.<ext>`。
//
// `kind="engine"`（平台无关）会省略平台/架构；其它 kind 必须给平台（不给就报错，
// 免得又出现"名字里没有平台"的模糊产物）。
func ArtifactName(kind, version, platform, ext string) (string, error) {
	kindKey := strings.ToLower(strings.TrimSpace(kind))
	suffix, ok := defaultExt[kindKey]
	if !ok {
		return "", newArtifactError("未知产物类型：%s（只能是 %s）", kind, strings.Join(Kinds, " / "))
	}
	ver := strings.TrimPrefix(strings.TrimSpace(version), "v")
	if ver == "" {
		return "", newArtifactError("产物名必须带版本号（版本一定在文件名里）")
	}
	extText := strings.TrimPrefix(strings.TrimSpace(ext), ".")
	if extText == "" {
		extText = suffix
	}
	parts := []string{Product, kindKey}
	if kindKey != "engine" {
		plat := strings.ToLower(strings.TrimSpace(platform))
		if plat == "" {
			return "", newArtifactError("%s 产物必须给平台（如 windows-x86_64）", kindKey)
		}
		parts = append(parts, NormalizePlatform(plat))
	}
	parts = append(parts, ver)
	return strings.Join(parts, "-") + "." + extText, nil
}

// ArtifactPath 返回标准产物**落点**：`<root>/dist/artifacts/<标准名>`。
//
// `root` 给的是**仓库根**（缺省 = 当前工作目录）；`root` 本身已经是 `dist/artifacts`
// 时退化成直接用该目录（幂等，不叠两层）。
func ArtifactPath(kind, version, platform, ext, root string) (string, error) {
	base := baseDir(root)
	plat := ""
	if strings.TrimSpace(platform) != "" {
		plat = NormalizePlatform(platform)
	}
	name, err := ArtifactName(kind, version, plat, ext)
	if err != nil {
		return "", err
	}
	if filepath.Base(base) == "artifacts" && filepath.Base(filepath.Dir(base)) == "dist" {
		return filepath.Join(base, name), nil
	}
	return filepath.Join(base, ArtifactsDir, name), nil
}

// BuildPath 返回中间产物目录：`<root>/dist/build/<kind>[-<platform>]`。
// （对应 Python 的 `build_dir()`；常量 `BuildDir` 是那个相对目录名，两者名字不同是 Go 的命名限制。）
func BuildPath(kind, platform, root string) string {
	base := baseDir(root)
	name := strings.ToLower(strings.TrimSpace(kind))
	if strings.TrimSpace(platform) != "" {
		name = name + "-" + NormalizePlatform(platform)
	}
	return filepath.Join(base, "dist", "build", name)
}

// ArtifactsDirPath 返回交付物目录（`dist/artifacts`）。
func ArtifactsDirPath(root string) string {
	return filepath.Join(baseDir(root), "dist", "artifacts")
}

// FindArtifacts 在交付物目录里找某类产物（按名字倒序；找不到就回退到老的 `dist/` 位置）。
//
// 老位置回退是为了**不把老工作区一脚踢翻**：改名之前构建的 `dist/engine.zip` 仍要能找到。
func FindArtifacts(kind, root, version string) ([]string, error) {
	base := baseDir(root)
	kindKey := strings.ToLower(strings.TrimSpace(kind))
	pattern := Product + "-*"
	if _, ok := defaultExt[kindKey]; ok {
		pattern = fmt.Sprintf("%s-%s-*", Product, kindKey)
	}
	matches, err := filepath.Glob(filepath.Join(base, "dist", "artifacts", pattern))
	if err != nil {
		return nil, err
	}
	found := []string{}
	for _, item := range matches {
		info, err := os.Stat(item)
		if err != nil || info.IsDir() {
			continue
		}
		found = append(found, item)
	}
	if kindKey == "engine" && len(found) == 0 {
		legacy := filepath.Join(base, "dist", "engine.zip")
		if info, err := os.Stat(legacy); err == nil && !info.IsDir() {
			found = append(found, legacy)
		}
	}
	if strings.TrimSpace(version) != "" {
		want := "-" + strings.TrimPrefix(strings.TrimSpace(version), "v")
		filtered := []string{}
		for _, item := range found {
			if strings.Contains(filepath.Base(item), want) {
				filtered = append(filtered, item)
			}
		}
		found = filtered
	}
	sort.Strings(found)
	reverse(found)
	return found, nil
}

// Summary 给诊断/`--json` 用的标准说明（人也读得懂）。
func Summary() map[string]any {
	return map[string]any{
		"product":          Product,
		"artifacts_dir":    ArtifactsDir,
		"build_dir":        BuildDir,
		"pattern":          fmt.Sprintf("%s-<kind>-<platform>-<arch>-<version>.<ext>", Product),
		"platform_key_now": PlatformKey("", ""),
		"kinds":            append([]string{}, Kinds...),
	}
}

func baseDir(root string) string {
	if strings.TrimSpace(root) != "" {
		return root
	}
	cwd, err := os.Getwd()
	if err != nil {
		return "."
	}
	return cwd
}

func reverse(items []string) {
	for i, j := 0, len(items)-1; i < j; i, j = i+1, j-1 {
		items[i], items[j] = items[j], items[i]
	}
}
