// Package errs 是**错误文本归一化与签名**（行为等价迁移自 src/deployfix/errors/{normalizer,signature}.py）。
//
// 为什么它必须逐字一致：`sig_hash` 是知识库 `error_sigs` 表的**主键**（`~/deployfix-data/kb/kb.db`），
// 也是"同一类错误只沉淀一次"的判据 —— Go 侧算出的哈希与 Python 侧不同，就等于把老案例全丢了。
//
// 两个容易被忽视的**Python 语义**（本项目已踩过一次同类坑，见 docs/dev/go-architecture.md §10.4）：
//
//  1. Python 的 `\w` 是 **Unicode 语义**（中文算 word char）→ 路径/UNC 模式里的 `\w` 在 Go 侧必须写成
//     `[\p{L}\p{N}_]`，否则 `/home/用户/项目/主文件.py` 只会吃掉 `/home/` 一段；
//  2. Python 的 `\b` 也是 **Unicode 语义** —— RE2 没有向后的 lookaround，所以带 `\b` 的模式
//     （UUID/HEX/IP/VERSION）走**手工边界判定**（见 boundary.go），不信 Go 的 ASCII `\b`。
package errs

import (
	"crypto/sha1"
	"encoding/hex"
	"regexp"
	"sort"
	"strings"

	"deployfix/src/internal/pytext"
)

var (
	ansiRe      = regexp.MustCompile(`\x1b\[[0-9;?]*[a-zA-Z]`)
	timestampRe = regexp.MustCompile(`\d{4}-\d{2}-\d{2}[T ]\d{2}:\d{2}:\d{2}(?:[.,]\d+)?Z?`)
	uuidBody    = `[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`
	hexBody     = `[0-9a-fA-F]{8,}`
	ipBody      = `\d{1,3}(?:\.\d{1,3}){3}`
	versionBody = `\d+(?:\.\d+){1,3}`
	// `\w` → `[\p{L}\p{N}_]`：Python 的 `\w` 认中文等 Unicode 字母/数字（否则 `/home/用户/项目/主文件.py`
	// 只会被吃掉 `/home/` 一段）。下面两个字符类就是"路径里允许出现的字符"。
	pathChar    = `[\p{L}\p{N}_.\-]`
	winPathChar = `[\p{L}\p{N}_.\- ]`
	winPathRe   = regexp.MustCompile(`(?:[A-Za-z]:\\|\.{1,2}\\)(?:` + winPathChar + `+\\?)+|\\\\` + winPathChar + `+(?:\\` + winPathChar + `+)+`)
	pathRe      = regexp.MustCompile(`(?:[A-Za-z]:)?(?:/` + pathChar + `+)+`)
	wsRe        = regexp.MustCompile(`[ \t]+`)
	blankRe     = regexp.MustCompile(`\n{3,}`)
	tokenSplit  = regexp.MustCompile(`[^\p{L}\p{N}_]+`)
)

// 错误签名相关的正则（对应 Python 同名常量）。
var (
	errorCodeRe  = regexp.MustCompile(`\b(?:code\s+)?(ERESOLVE|ENOENT|EACCES|ECONNREFUSED|ECONNRESET|ETIMEDOUT|EADDRINUSE|ENOTFOUND|ERESOLVED|MODULE_NOT_FOUND|EAI_AGAIN|128|1241)\b`)
	pyExcRe      = regexp.MustCompile(`\b(ModuleNotFoundError|ImportError|KeyError|ValueError|TypeError|PermissionError|FileNotFoundError|RuntimeError|ConnectionRefusedError|AttributeError|IndexError|IndentationError|SyntaxError)\b`)
	genericMsgRe = regexp.MustCompile(`(?:Error|ERROR|Failure|Failed|panic)\s*[:：]\s*(\S.*)`)
	exitRe       = regexp.MustCompile(`\[exit=(\d+)\]`)
	toolRe       = regexp.MustCompile(`(?m)^(npm|yarn|pnpm|pip|pip3|python\d*|docker|docker-compose|git|make|cmake|go|mvn|gradle|dotnet|java|ruby|php)\b`)
)

// Normalize 归一化错误文本：去 ANSI → 依序占位（TS→UUID→HEX→IP→VER→WINPATH→PATH）→ 折叠空白。
func Normalize(text string) string {
	if text == "" {
		return ""
	}
	out := ansiRe.ReplaceAllLiteralString(text, "")
	out = timestampRe.ReplaceAllLiteralString(out, "TS")
	out = replaceWordBoundary(out, uuidBody, "UUID", true, true)
	out = replaceWordBoundary(out, hexBody, "HEX", true, true)
	out = replaceWordBoundary(out, ipBody, "IP", true, true)
	out = replaceWordBoundary(out, versionBody, "VER", false, true)
	out = winPathRe.ReplaceAllLiteralString(out, "WINPATH")
	out = pathRe.ReplaceAllLiteralString(out, "PATH")
	out = wsRe.ReplaceAllLiteralString(out, " ")
	out = blankRe.ReplaceAllLiteralString(out, "\n\n")
	return strings.TrimSpace(out)
}

// FindErrorLines 抽取疑似错误行（供签名与向量化聚焦）：按行扫描，命中关键词就收一行。
// 长行按**字符**截到 300（与 Python 的 `line.strip()[:300]` 一致）。
func FindErrorLines(text string, limit int) []string {
	if limit <= 0 {
		limit = 5
	}
	keywords := []string{"error", "failed", "exception", "traceback", "panic", "not found",
		"cannot", "denied", "fatal", "错误", "失败", "拒绝"}
	found := []string{}
	for _, line := range strings.Split(text, "\n") {
		low := strings.ToLower(line)
		hit := false
		for _, keyword := range keywords {
			if strings.Contains(low, keyword) {
				hit = true
				break
			}
		}
		if !hit {
			continue
		}
		found = append(found, pytext.TruncateRunes(strings.TrimSpace(line), 300))
		if len(found) >= limit {
			break
		}
	}
	return found
}

// ErrorSignature 是错误签名（对应 Python 的 dataclass）。
type ErrorSignature struct {
	SigHash        string
	Kind           string // structured | text
	NormalizedText string
	Structured     map[string]any // {module, code, exception, msg_head, exit_code}
	RawText        string
}

// ExtractSignature 对原始错误文本提取签名（归一化 + 结构化 or 文本指纹）。
func ExtractSignature(rawText string) *ErrorSignature {
	normalized := Normalize(rawText)
	structured := extractStructured(normalized)
	if structured != nil {
		parts := []string{}
		for _, key := range []string{"module", "code", "exception", "msg_head", "exit_code"} {
			// Python 的 `if v)` 是**真值**判定：exit_code=0 与空串都被丢掉。
			if value := structured[key]; isTruthy(value) {
				parts = append(parts, pyString(value))
			}
		}
		sigHead := strings.Join(parts, "|")
		return &ErrorSignature{
			SigHash:        sha1Hex10(sigHead),
			Kind:           "structured",
			NormalizedText: normalized,
			Structured:     structured,
			RawText:        pytext.TruncateRunes(rawText, 500),
		}
	}
	return &ErrorSignature{
		SigHash:        textFingerprint(normalized),
		Kind:           "text",
		NormalizedText: normalized,
		Structured:     map[string]any{},
		RawText:        pytext.TruncateRunes(rawText, 500),
	}
}

// extractStructured 尝试抽结构化签名；失败返回 nil（并保证五个键都在 —— 与 Python setdefault 一致）。
func extractStructured(text string) map[string]any {
	structured := map[string]any{}
	if m := toolRe.FindStringSubmatch(text); m != nil {
		structured["module"] = m[1]
	}
	if m := errorCodeRe.FindStringSubmatch(text); m != nil {
		structured["code"] = m[1]
	}
	if m := pyExcRe.FindStringSubmatch(text); m != nil {
		structured["exception"] = m[1]
	}
	if m := genericMsgRe.FindStringSubmatch(text); m != nil && len([]rune(m[1])) > 3 {
		structured["msg_head"] = strings.TrimSpace(pytext.TruncateRunes(m[1], 60))
	}
	if m := exitRe.FindStringSubmatch(text); m != nil {
		structured["exit_code"] = atoi(m[1])
	}
	if len(structured) == 0 {
		return nil
	}
	for _, key := range []string{"module", "code", "exception", "msg_head", "exit_code"} {
		if _, ok := structured[key]; !ok {
			structured[key] = nil
		}
	}
	return structured
}

// textFingerprint 文本兜底指纹：归一化文本的**有序 token 集合**哈希（确定性）。
func textFingerprint(normalized string) string {
	seen := map[string]bool{}
	tokens := []string{}
	for _, token := range tokenSplit.Split(strings.ToLower(normalized), -1) {
		if token == "" || seen[token] {
			continue
		}
		if len([]rune(token)) <= 2 {
			continue
		}
		seen[token] = true
		tokens = append(tokens, token)
	}
	sort.Strings(tokens)
	return sha1Hex10(strings.Join(tokens, "|"))
}

func sha1Hex10(text string) string {
	sum := sha1.Sum([]byte(text))
	return hex.EncodeToString(sum[:])[:10]
}

func isTruthy(value any) bool {
	switch x := value.(type) {
	case nil:
		return false
	case string:
		return x != ""
	case int:
		return x != 0
	case int64:
		return x != 0
	case bool:
		return x
	default:
		return true
	}
}

// pyString 复刻 Python 的 `str(value)`（用于拼接 sig_head）。
func pyString(value any) string {
	switch x := value.(type) {
	case nil:
		return "None"
	case string:
		return x
	case int:
		return itoa(x)
	case int64:
		return itoa64(x)
	case bool:
		if x {
			return "True"
		}
		return "False"
	default:
		return ""
	}
}

func atoi(text string) int {
	value := 0
	for _, r := range text {
		if r < '0' || r > '9' {
			break
		}
		value = value*10 + int(r-'0')
	}
	return value
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	out := []byte{}
	for n > 0 {
		out = append([]byte{byte('0' + n%10)}, out...)
		n /= 10
	}
	if neg {
		return "-" + string(out)
	}
	return string(out)
}

func itoa64(n int64) string {
	return itoa(int(n))
}
