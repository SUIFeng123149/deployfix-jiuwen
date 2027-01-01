package pytext

import (
	"fmt"
	"strings"
	"unicode"
)

func SplitLines(text string) []string {
	if text == "" {
		return []string{}
	}
	out := []string{}
	current := strings.Builder{}
	runes := []rune(text)
	for index := 0; index < len(runes); index++ {
		char := runes[index]
		switch char {
		case '\n', '\v', '\f', 0x1c, 0x1d, 0x1e, 0x85, 0x2028, 0x2029:
			out = append(out, current.String())
			current.Reset()
		case '\r':
			out = append(out, current.String())
			current.Reset()
			if index+1 < len(runes) && runes[index+1] == '\n' {
				index++
			}
		default:
			current.WriteRune(char)
		}
	}
	if current.Len() > 0 {
		out = append(out, current.String())
	}
	return out
}

func SplitLinesKeepEnds(text string) []string {
	if text == "" {
		return []string{}
	}
	out := []string{}
	current := strings.Builder{}
	runes := []rune(text)
	for index := 0; index < len(runes); index++ {
		char := runes[index]
		switch char {
		case '\n', '\v', '\f', 0x1c, 0x1d, 0x1e, 0x85, 0x2028, 0x2029:
			current.WriteRune(char)
			out = append(out, current.String())
			current.Reset()
		case '\r':
			current.WriteRune(char)
			if index+1 < len(runes) && runes[index+1] == '\n' {
				index++
				current.WriteRune('\n')
			}
			out = append(out, current.String())
			current.Reset()
		default:
			current.WriteRune(char)
		}
	}
	if current.Len() > 0 {
		out = append(out, current.String())
	}
	return out
}

func Repr(text string) string {
	quote := byte('\'')
	if strings.ContainsRune(text, '\'') && !strings.ContainsRune(text, '"') {
		quote = '"'
	}
	var out strings.Builder
	out.WriteByte(quote)
	for _, char := range text {
		switch {
		case char == rune(quote) || char == '\\':
			out.WriteByte('\\')
			out.WriteRune(char)
		case char == '\n':
			out.WriteString(`\n`)
		case char == '\r':
			out.WriteString(`\r`)
		case char == '\t':
			out.WriteString(`\t`)
		case unicode.IsPrint(char):
			out.WriteRune(char)
		case char <= 0xFF:
			fmt.Fprintf(&out, `\x%02x`, char)
		case char <= 0xFFFF:
			fmt.Fprintf(&out, `\u%04x`, char)
		default:
			fmt.Fprintf(&out, `\U%08x`, char)
		}
	}
	out.WriteByte(quote)
	return out.String()
}

func Quote(text string) string {
	if text == "" {
		return "''"
	}
	if !hasUnsafeChar(text) {
		return text
	}
	return "'" + strings.ReplaceAll(text, "'", `'"'"'`) + "'"
}

// hasUnsafeChar 对应 `_find_unsafe(text) is not None`。
func hasUnsafeChar(text string) bool {
	for _, char := range text {
		safe := char == '_' || char == '@' || char == '%' || char == '+' || char == '=' ||
			char == ':' || char == ',' || char == '.' || char == '/' || char == '-'
		if !safe && !(char >= '0' && char <= '9') &&
			!(char >= 'a' && char <= 'z') && !(char >= 'A' && char <= 'Z') {
			return true
		}
	}
	return false
}

func TruncateRunes(text string, limit int) string {
	if limit < 0 {
		return text
	}
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit])
}

func TailRunes(text string, limit int) string {
	if limit < 0 {
		return text
	}
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[len(runes)-limit:])
}

func PathName(path string) string {
	name := ""
	for _, part := range strings.Split(path, "/") {
		if part == "" || part == "." {
			continue
		}
		name = part
	}
	return name
}

func PosixPathNormalize(path string) string {
	if path == "" {
		return "."
	}
	drive := ""
	body := path
	if strings.HasPrefix(body, "//") && !strings.HasPrefix(body, "///") {
		drive, body = "//", body[2:]
	}
	root := ""
	if strings.HasPrefix(body, "/") {
		root = "/"
		body = strings.TrimLeft(body, "/")
	}
	parts := []string{}
	for _, part := range strings.Split(body, "/") {
		if part == "" || part == "." {
			continue
		}
		parts = append(parts, part)
	}
	if len(parts) == 0 && drive == "" && root == "" {
		return "."
	}
	return drive + root + strings.Join(parts, "/")
}

func PosixPathJoin(base string, name string) string {
	return PosixPathNormalize(base + "/" + name)
}
