package toolchain

import (
	"errors"
	"slices"
	"strings"
)

// 归档里的一条（名字 + 内容 + 是不是目录）。
type ArchiveEntry struct {
	// Name = 归档里的原始条目名（tar 的 `member.name` / zip 的 `info.filename`）。
	Name string
	// Data = 条目内容（目录为空）。
	Data []byte
	// Dir = 目录条目（名字通常以 `/` 结尾）。
	Dir bool
}

type ErrArchiveMismatch struct {
	// Actual 是实际认出来的类型（"zip" / "tar"）。
	Actual string
}

func (e ErrArchiveMismatch) Error() string {
	return "归档实际是 " + e.Actual + "，与声明的类型不符"
}

const illegalArchivePathPrefix = "归档含非法路径: "

func SafePlan(entries []ArchiveEntry, strip int) ([]ArchiveEntry, error) {
	out := make([]ArchiveEntry, 0, len(entries))
	for _, entry := range entries {
		parts := posixParts(entry.Name)
		if strings.HasPrefix(entry.Name, "/") || slices.Contains(parts, "..") {
			return nil, errors.New(illegalArchivePathPrefix + entry.Name)
		}
		name := entry.Name
		if strip != 0 {
			if len(parts) <= strip {
				continue
			}
			name = PosixJoin(parts[strip:]...)
		}
		item := entry
		item.Name = name
		out = append(out, item)
	}
	return out, nil
}

func posixParts(path string) []string {
	if path == "" {
		return nil
	}
	parts := []string{}
	body := path
	if strings.HasPrefix(body, "//") && !strings.HasPrefix(body, "///") {
		parts = append(parts, "//")
		body = body[2:]
	} else if strings.HasPrefix(body, "/") {
		parts = append(parts, "/")
		body = strings.TrimLeft(body, "/")
	}
	for _, part := range strings.Split(body, "/") {
		if part == "" || part == "." {
			continue
		}
		parts = append(parts, part)
	}
	return parts
}

func posixParent(path string) string {
	trimmed := strings.TrimRight(path, "/")
	if trimmed == "" {
		if strings.HasPrefix(path, "/") {
			return "/"
		}
		return "."
	}
	if index := strings.LastIndex(trimmed, "/"); index > 0 {
		return trimmed[:index]
	} else if index == 0 {
		return "/"
	}
	return "."
}

// asURISafe 是 `urllib.parse.quote_from_bytes(bytes, safe="/")` 的"永不转义"集合
// （Python 的 `_ALWAYS_SAFE` = ASCII 字母 + 数字 + `_.-~`，再加 `/`）。
const asURISafe = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789_.-~"

const hexDigits = "0123456789ABCDEF"

func AsURI(path string) (string, error) {
	if strings.HasPrefix(path, "/") {
		return "file://" + quoteURIPath(path), nil
	}
	if len(path) >= 2 && path[1] == ':' && isASCIILetter(path[0]) {
		rest := strings.TrimLeft(strings.ReplaceAll(path[2:], `\`, "/"), "/")
		return "file:///" + path[:2] + "/" + quoteURIPath(rest), nil
	}
	return "", errors.New("relative path can't be expressed as a file URI")
}

func isASCIILetter(ch byte) bool {
	return (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z')
}

func quoteURIPath(path string) string {
	var builder strings.Builder
	builder.Grow(len(path))
	for index := 0; index < len(path); index++ {
		ch := path[index]
		if strings.IndexByte(asURISafe, ch) >= 0 || ch == '/' {
			builder.WriteByte(ch)
			continue
		}
		builder.WriteByte('%')
		builder.WriteByte(hexDigits[ch>>4])
		builder.WriteByte(hexDigits[ch&0x0f])
	}
	return builder.String()
}
