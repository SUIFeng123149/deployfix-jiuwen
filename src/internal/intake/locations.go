package intake

import (
	"regexp"
	"strings"
)

// 本文件是 `intake/locations.py`（67 行）的**行为等价**迁移：路径 / URL 归一化。
//
// 背景（参考实现的注释，v0.11.8 实测）：用户输入
//
//	`https://github.com/YunaiV/ruoyi-vue-pro 帮我给这个项目部署下来`
//
// LLM 意图判定把「URL + 中文说明」**整段**当成 location，于是 `git clone` 收到带空格的 URL。
// **URL 里不可能有空格**，所以：以 URL 前缀开头的输入只取第一个空白之前的片段；
// 本地路径**可能**含空格（`/mnt/d/my app`），必须原样保留 —— 这是两者唯一的区别。

// GITURLPrefixes 五种"这是 git 地址"的前缀（参考实现的 `GIT_URL_PREFIXES`）。
var GITURLPrefixes = []string{"http://", "https://", "git@", "ssh://", "file://"}

// URLTrailing URL 尾随的标点/括号（中文全角标点常被直接粘在 URL 后面）。
//
// 导出是为了让"常量表"也能被金标对账（`TestDetectConstants`）；实现里用的就是它。
const URLTrailing = ".,;:!?，。；：！？、)]}】》>\"'"

// urlTrailing 内部别名（保持实现处读起来与参考实现的 `_TRAILING` 一致）。
const urlTrailing = URLTrailing

// URLStop URL 的"终止字符"（正则片段，供文档与表比对用）：空白 + 中英文全角标点。
//
// 半角 `,;()` **不**排除（查询串里可能出现），只排除全角标点与引号。
//
// **逐字节照抄**：参考实现写的是 raw string `r"\s\"'…"` —— raw string 不处理转义，但
// `\"` 里那个**反斜杠会保留**（正则字符类里 `\"` 就是 `"`，语义等价）。所以这个常量的
// 正文里真的多一个 `\`，Go 侧照样留着（金标 `constants` 段按文本对账）。
const URLStop = "\\s\\\"'，。、（）【】《》「」；：！？…“”‘’"

// pySpaceClass 是 Python `\s` 在 **str** 上的语义（Go 的 `\s` 只有 ASCII 那六个）。
//
// 为什么必须显式写全：`_URL_RE` 用的是 `[^{URL_STOP}]`，而 `URL_STOP` 以 `\s` 开头 ——
// 于是"全角空格 / 不换行空格能不能终止 URL"这件事直接进契约（本域有
// `extract_url_ideographic_space` / `extract_url_nbsp` 两条用例钉住）。
const pySpaceClass = "\\t\\n\\v\\f\\r \\x{001C}-\\x{001F}\\x{0085}\\x{00A0}\\x{1680}" +
	"\\x{2000}-\\x{200A}\\x{2028}\\x{2029}\\x{202F}\\x{205F}\\x{3000}"

const urlPunctClass = "\"'，。、（）【】《》「」；：！？…“”‘’"

// urlRE 从自由文本里捞第一个 URL（与 `intent._PATH_RE` 的 URL 分支共用同一终止字符集）。
var urlRE = regexp.MustCompile(`(?:https?://|ssh://|file://|git@)[^` + pySpaceClass + urlPunctClass + `]+`)

// LooksLikeGitURL 对应 `looks_like_git_url`：五个前缀之一，或 `.git` 结尾。
func LooksLikeGitURL(location string) bool {
	for _, prefix := range GITURLPrefixes {
		if strings.HasPrefix(location, prefix) {
			return true
		}
	}
	return strings.HasSuffix(location, ".git")
}

// StripURLTail URL 开头的字符串 → 只保留 URL 片段并去掉尾随标点（本地路径不动）。
func StripURLTail(text string) string {
	if !LooksLikeGitURLPrefix(text) {
		return text
	}
	if match := urlRE.FindString(text); match != "" {
		return strings.TrimRight(match, urlTrailing)
	}
	head := text
	if fields := strings.Fields(text); len(fields) > 0 {
		head = fields[0]
	}
	return strings.TrimRight(head, urlTrailing)
}

// LooksLikeGitURLPrefix 对应 `text.startswith(GIT_URL_PREFIXES)`（**不含** `.git` 后缀那条）。
func LooksLikeGitURLPrefix(text string) bool {
	for _, prefix := range GITURLPrefixes {
		if strings.HasPrefix(text, prefix) {
			return true
		}
	}
	return false
}

// NormalizeLocation 接入前归一化 location：去首尾空白/引号，切掉 URL 后面的说明文字。
//
//   - `"https://github.com/a/b 帮我部署"` → `"https://github.com/a/b"`
//   - `"/mnt/d/my app"`（含空格的本地路径）→ 原样保留
//   - `None` / 非字符串 / 空串 → `nil`
func NormalizeLocation(location any) *string {
	text, ok := location.(string)
	if !ok {
		return nil
	}
	trimmed := strings.TrimSpace(text)
	trimmed = strings.Trim(trimmed, "`\"'")
	trimmed = strings.TrimSpace(trimmed)
	if trimmed == "" {
		return nil
	}
	out := StripURLTail(trimmed)
	if out == "" {
		return nil
	}
	return &out
}

// ExtractURL 从自由文本里提取第一个 git URL（没有则 nil）。
func ExtractURL(text string) *string {
	match := urlRE.FindString(text)
	if match == "" {
		return nil
	}
	out := strings.TrimRight(match, urlTrailing)
	if out == "" {
		return nil
	}
	return &out
}
