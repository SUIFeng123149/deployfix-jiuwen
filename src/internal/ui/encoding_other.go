//go:build !windows

package ui

import (
	"os"
	"strings"
	"unicode/utf8"
)

func systemTargetEncoding(stream string) string {
	for _, name := range []string{"LC_ALL", "LC_CTYPE", "LANG"} {
		value := os.Getenv(name)
		if value == "" {
			continue
		}
		if charset := localeCharset(value); charset != "" {
			return charset
		}
	}
	return "utf-8" // 空环境 / C / POSIX：PEP 538 的强制转换结果
}

func localeCharset(value string) string {
	if value == "C" || value == "POSIX" {
		return ""
	}
	index := strings.Index(value, ".")
	if index < 0 {
		return ""
	}
	charset := value[index+1:]
	if at := strings.Index(charset, "@"); at >= 0 {
		charset = charset[:at]
	}
	return strings.ToLower(strings.TrimSpace(charset))
}

func systemCodePageCanEncode(code uint32, text string) bool {
	switch code {
	case 65001: // UTF-8 代码页
		return utf8.ValidString(text)
	case 28591: // ISO-8859-1
		return allRunes(text, func(r rune) bool { return r <= 0xFF })
	case 1252:
		return allRunes(text, cp1252CanRepresent)
	}
	return false
}
