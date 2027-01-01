package intake

import (
	"regexp"
	"strings"
)

var GITURLPrefixes = []string{"http://", "https://", "git@", "ssh://", "file://"}

const URLTrailing = ".,;:!?，。；：！？、)]}】》>\"'"

const urlTrailing = URLTrailing

const URLStop = "\\s\\\"'，。、（）【】《》「」；：！？…“”‘’"

const pySpaceClass = "\\t\\n\\v\\f\\r \\x{001C}-\\x{001F}\\x{0085}\\x{00A0}\\x{1680}" +
	"\\x{2000}-\\x{200A}\\x{2028}\\x{2029}\\x{202F}\\x{205F}\\x{3000}"

const urlPunctClass = "\"'，。、（）【】《》「」；：！？…“”‘’"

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

func LooksLikeGitURLPrefix(text string) bool {
	for _, prefix := range GITURLPrefixes {
		if strings.HasPrefix(text, prefix) {
			return true
		}
	}
	return false
}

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
