package toolchain

import (
	"slices"
	"strings"
)

// `{os}` / `{arch}` 的取值与"多版本 URL 表 → 要下载哪些包" —— `_platform_tokens` / `urls_for`。
//
// **为什么要按平台过滤**（v0.56.39 的真机教训）：`[go.versions."1.23"]` 里 Windows 与 Linux 的
// 包在同一个 URL 表里，按顺序下会在 Linux 上先抓到 `.windows-` 那个 —— 能下载、也能解包，
// 装出来一个跑不起来的工具链。所以认得出平台就把"别的平台的包"滤掉。

// foreignTokens 是"平台 token"的全集（各家写法不同：Windows 既有 `win-` 也有 `.windows-`；
// macOS 有 `mac-`/`darwin-`/`macos-`）。
var foreignTokens = []string{"win", "windows", "linux", "darwin", "mac", "macos"}

// keepTokens 是"本平台自己人"的 token 组 —— **必须成组**：只留一个（比如 Windows 只留 `windows`）
// 会把自家 `win-x64` 的包也过滤掉，然后触发"全滤空就退回原列表"的兜底，等于没过滤
// （Windows 上实测就是这样）。取不到就退化成"只有 os_token 自己"。
var keepTokens = map[string][]string{
	"windows": {"win", "windows"},
	"linux":   {"linux"},
	"darwin":  {"darwin", "mac", "macos"},
}

// PlatformTokens 复刻 `_platform_tokens(platform_name="", *, spec_key="")`：`{os}` / `{arch}` 的取值。
//
// 各家的命名不一样，所以按工具给映射：
//   - Adoptium（java）：`windows` / `linux` / `mac`；
//   - Node.js：`win` / `linux` / `darwin`（归档名 `node-v20.18.0-win-x64.zip`）。
//
// 读机器的两条：`platform_name` 为空才读 `platform.system()`；`platform.machine()`
// **每次都读**（"该短路的地方短路了没有"由金标 calls 钉住）。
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

// URLsFor 复刻 `urls_for(spec, version="", *, platform_name="")`：该版本要下载的 URL。
//
// 三步：多版本表按**精确版本**取（取不到 → 空）→ `{os}`/`{arch}` 替换 → 过滤别的平台的包。
//
// **v0.56.168 起"全被滤空"就真的返回空**（参考实现是 `return kept or resolved`，退回原列表）。
// 理由：退回原列表等于让 Windows 的包冒充 Linux 的包 —— 本机 toml 里 node / python 只登记了
// Windows 包，`HasDownloadableArchive` 因此为真、`resolve` 许愿"将自动安装"，装到一半才发现
// 解不开（v0.56.145 修过同一类"空许愿"）。空手比给一份错的强：调用方（`PlatformArchiveAvailable`）
// 会据此说"本平台没有登记的包"，而不是许一个装不成的愿。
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

// hasForeignToken 复刻 `re.search(r"(?<![a-z])TOKEN(?=[-._/])", url, re.IGNORECASE)`。
//
// **不能用正则写**：RE2（Go 的 `regexp`）不支持 lookaround。两条边界逐条照抄：
//   - 前一个字符**不是** `[a-z]`（IGNORECASE 让它也吃大写，所以先把整串转小写再判）；
//   - 后一个字符是 `-` / `.` / `_` / `/`（各家分隔符不一：`-windows-`、`.windows-`、`_linux.`）。
//
// 边界用"非字母"而不是固定分隔符，正是为了让 `go1.23.4.windows-amd64.zip` 与
// `python-3.12.7-embed-amd64` 这类名字都能被认出来；而 `mywin-tool` 里的 `win`
// 前面是字母 → **不算**外来（金标 `urls_synthetic_foreign_token_word_boundary`）。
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
