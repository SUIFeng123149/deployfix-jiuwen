package toolchain

import (
	"slices"
	"strings"
)

// foreignTokens 是"平台 token"的全集（各家写法不同：Windows 既有 `win-` 也有 `.windows-`；
// macOS 有 `mac-`/`darwin-`/`macos-`）。
var foreignTokens = []string{"win", "windows", "linux", "darwin", "mac", "macos"}

var keepTokens = map[string][]string{
	"windows": {"win", "windows"},
	"linux":   {"linux"},
	"darwin":  {"darwin", "mac", "macos"},
}

func PlatformTokens(deps Deps, platformName string, specKey string) (string, string) {
	name := strings.ToLower(platformName)
	if name == "" {
		name = strings.ToLower(deps.Platform.System())
	}
	win := strings.HasPrefix(name, "win")
	mac := strings.HasPrefix(name, "mac") || strings.HasPrefix(name, "darwin")
	osToken := "linux"
	if win {
		osToken = "windows"
	} else if mac {
		osToken = "mac"
	}
	machine := strings.ToLower(deps.Platform.Machine())
	archToken := "x64"
	switch machine {
	case "arm64", "aarch64":
		archToken = "aarch64"
	case "i386", "i686", "x86":
		archToken = "x86"
	}
	if specKey == "node" {
		switch {
		case win:
			osToken = "win"
		case mac:
			osToken = "darwin"
		default:
			osToken = "linux"
		}
	}
	return osToken, archToken
}

func URLsFor(deps Deps, spec *Spec, version string, platformName string) []string {
	trimmed := strings.TrimSpace(version)
	osToken, archToken := PlatformTokens(deps, platformName, spec.Key)
	var raw []string
	if trimmed != "" && len(spec.VersionURLs) > 0 {
		raw = []string{}
		for _, item := range spec.VersionURLs {
			if item.Version == trimmed {
				raw = item.URLs
				break
			}
		}
	} else {
		raw = spec.URLs
	}
	resolved := make([]string, 0, len(raw))
	for _, url := range raw {
		resolved = append(resolved,
			strings.ReplaceAll(strings.ReplaceAll(url, "{os}", osToken), "{arch}", archToken))
	}
	keep, ok := keepTokens[osToken]
	if !ok {
		keep = []string{osToken}
	}
	foreign := make([]string, 0, len(foreignTokens))
	for _, token := range foreignTokens {
		if !slices.Contains(keep, token) {
			foreign = append(foreign, token)
		}
	}
	kept := make([]string, 0, len(resolved))
	for _, url := range resolved {
		if !hasForeignToken(url, foreign) {
			kept = append(kept, url)
		}
	}
	return kept
}

func hasForeignToken(url string, foreign []string) bool {
	lower := strings.ToLower(url)
	for _, token := range foreign {
		index := 0
		for index < len(lower) {
			found := strings.Index(lower[index:], token)
			if found < 0 {
				break
			}
			start := index + found
			end := start + len(token)
			beforeOK := start == 0 || !isLowerASCII(lower[start-1])
			afterOK := end < len(lower) && strings.IndexByte("-._/", lower[end]) >= 0
			if beforeOK && afterOK {
				return true
			}
			index = start + 1
		}
	}
	return false
}

func isLowerASCII(char byte) bool { return char >= 'a' && char <= 'z' }
