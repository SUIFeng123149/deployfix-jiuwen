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

func PlatformCandidates(key string) []string {
	canon := NormalizePlatform(key)
	out := []string{}
	if canon != "" {
		out = append(out, canon)
	}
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
