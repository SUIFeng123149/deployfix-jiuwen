package install

import (
	"strings"

	"deployfix/src/internal/artifacts"
)

const (
	// GoBundleRuntime 是 Go 形态分发包在 `bundle.json` 的 `runtime` 字段里的取值。
	GoBundleRuntime = "go"
	// RuntimeKindGo 是 Go 形态装完之后写进 `install.json` 的形态标记（键 `runtime_kind`）。
	RuntimeKindGo = "go"
)

type BundleForm struct {
	Version      string
	Runtime      string
	PosixEntry   string
	WindowsEntry string
	Platforms    map[string]string
}

func (f BundleForm) IsGo() bool { return f.Runtime == GoBundleRuntime }

func bundleFormOf(deps Deps, bundle string) (BundleForm, bool) {
	if deps.BundleForm == nil {
		return BundleForm{}, false
	}
	return deps.BundleForm(bundle)
}

func bundlePlatformKeys(form BundleForm) []string {
	if len(form.Platforms) == 0 {
		return []string{"（清单里没有 platforms 段）"}
	}
	keys := make([]string, 0, len(form.Platforms))
	for key := range form.Platforms {
		keys = append(keys, key)
	}
	sortStrings(keys)
	return keys
}

func BundleEntryFor(form BundleForm, platformKey string) string {
	key := strings.TrimSpace(platformKey)
	if len(form.Platforms) > 0 {
		if name := form.Platforms[key]; name != "" {
			return name
		}
		// 老键/别名（`darwin-x86_64` 这类）也认一遍：与查清单同一套退让规则。
		for _, candidate := range artifacts.PlatformCandidates(key) {
			if name := form.Platforms[candidate]; name != "" {
				return name
			}
		}
		return ""
	}
	// 没写 `platforms` 的包：按目标平台键退回 `entrypoints`（POSIX 一份 / Windows 一份）。
	if strings.HasPrefix(key, "windows") {
		return form.WindowsEntry
	}
	if key == "" {
		return ""
	}
	return form.PosixEntry
}

func GoEngineExe(deps Deps, engineDir string, form BundleForm) string {
	candidates := []string{}
	if entry := BundleEntryFor(form, deps.PlatformKey()); entry != "" {
		candidates = append(candidates, entry)
	}
	if isWindowsPlatform(deps) {
		candidates = append(candidates, form.WindowsEntry, "engine.exe")
	} else {
		candidates = append(candidates, form.PosixEntry, "engine")
	}
	candidates = append(candidates, "engine", "engine.exe")
	for _, name := range candidates {
		if strings.TrimSpace(name) == "" {
			continue
		}
		path := joinPath(engineDir, name)
		if deps.FS.IsFile(path) {
			return path
		}
	}
	return ""
}
