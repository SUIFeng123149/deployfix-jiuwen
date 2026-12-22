//go:build !windows

package ui

import (
	"os"
	"strings"
	"unicode/utf8"
)

// `target_encoding` 的生产实现（POSIX 侧）。
//
// CPython 在这一侧读的是 `sys.stdout.encoding`，而它由 **locale** 决定
// （`locale.getpreferredencoding(False)`）：`zh_CN.UTF-8` → `UTF-8`，`C` / 未设置 →
// CPython 的 PEP 538 会把 C 区域**强制**升成 `C.UTF-8`（所以空环境不是 ASCII）。
//
// **Go 侧唯一的差别**：Python 装了 GBK 这类编解码器（标准库自带），Go 标准库没有、
// 又不许加依赖（`golang.org/x/text`）⇒ 真落到非 UTF-8 区域时，`can_encode` 会回
// "编解码器不可用"（全 `?`）。**这条不在发行面上**（WSL/Linux 全是 UTF-8 区域），
// 登记在 `docs_section.md` 的"有意差异"里，由真机验收 `acceptance/54` 自报本机
// 解析出来的编码（Linux 侧那一格）。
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

// localeCharset 从 `zh_CN.UTF-8@euro` 这样的区域串里取字符集（取不到 → "" = 继续往下找）。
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

// systemCodePageCanEncode 在 POSIX 上没有 OS 可问：只有**标准库能判的那几个**能答，
// 其余**如实回 false**（"编解码器不可用"这一档 —— 不许猜"大概能吧"：
// 猜 true 会让 GBK 控制台重新蹦出不可表示的符号，那正是 v0.24.0 的事故）。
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
