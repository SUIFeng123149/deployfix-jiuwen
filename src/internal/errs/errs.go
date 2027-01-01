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
