package ui

import (
	"strings"
	"unicode/utf8"
)

func TargetEncoding(deps Deps, stream string) string {
	encoding := deps.TargetEncoding(stream)
	if encoding == "" {
		return "utf-8"
	}
	return encoding
}

func CanEncode(deps Deps, text string, encoding string) bool {
	enc := encoding
	if enc == "" {
		enc = TargetEncoding(deps, "stdout")
	}
	return deps.CanEncode(text, enc)
}

func SafeText(deps Deps, text string, encoding string) string {
	enc := encoding
	if enc == "" {
		enc = TargetEncoding(deps, "stdout")
	}
	if deps.CanEncode(text, enc) {
		return text
	}
	out := text
	for _, pair := range SymbolFallback {
		if strings.Contains(out, pair.Symbol) && !deps.CanEncode(pair.Symbol, enc) {
			out = strings.ReplaceAll(out, pair.Symbol, pair.Fallback)
		}
	}
	if !deps.CanEncode(out, enc) {
		var builder strings.Builder
		builder.Grow(len(out))
		for _, r := range out {
			single := string(r)
			if deps.CanEncode(single, enc) {
				builder.WriteString(single)
				continue
			}
			builder.WriteByte('?')
		}
		out = builder.String()
	}
	return out
}

// EncodingKind 是编码名的归一结果（本包认得的家族）。
type EncodingKind int

const (
	// EncodingUnknown 不认识这个名字（= CPython 的 `LookupError`）。
	EncodingUnknown EncodingKind = iota
	// EncodingUTF8 是 UTF-8 家族（`utf-8` / `utf8` / `u8` / `cp65001`）。
	EncodingUTF8
	// EncodingASCII 是 ASCII 家族（`ascii` / `us-ascii` / `646`）。
	EncodingASCII
	// EncodingLatin1 是 Latin-1 家族（`latin-1` / `iso-8859-1` / `cp819`）。
	EncodingLatin1
	EncodingCP1252
	EncodingCodePage
)

func CanonicalEncoding(name string) (EncodingKind, uint32) {
	key := strings.ToLower(name)
	key = strings.NewReplacer("-", "_", " ", "_").Replace(key)
	switch key {
	case "utf_8", "utf8", "u8", "utf", "cp65001":
		return EncodingUTF8, 0
	case "ascii", "us_ascii", "646", "ansi_x3.4_1968":
		return EncodingASCII, 0
	case "latin_1", "latin1", "latin", "iso_8859_1", "iso8859_1", "8859", "cp819", "l1":
		return EncodingLatin1, 0
	case "cp1252", "windows_1252":
		return EncodingCP1252, 0
	}
	if code, ok := CodePageAliases[key]; ok {
		return EncodingCodePage, code
	}
	if code, ok := bareCodePage(key); ok {
		return EncodingCodePage, code
	}
	return EncodingUnknown, 0
}

var CodePageAliases = map[string]uint32{
	"gbk": 936, "gb2312": 936, "cp936": 936, "ms936": 936, "euc_cn": 936,
	"gb18030": 54936,
	"big5":    950, "cp950": 950,
	"shift_jis": 932, "sjis": 932, "cp932": 932, "ms932": 932,
	"euc_jp": 51932, "euc_kr": 51949, "cp949": 949, "uhc": 949,
	"cp1251": 1251, "windows_1251": 1251,
	"koi8_r": 20866, "cp866": 866, "cp437": 437, "cp850": 850,
	"cp1250": 1250, "cp1254": 1254, "cp1255": 1255, "cp1256": 1256,
}

// bareCodePage 认得 `cp936` / `936` 这种"裸代码页号"写法（CPython 的 `cp936` 别名家族）。
func bareCodePage(key string) (uint32, bool) {
	digits := strings.TrimPrefix(key, "cp")
	if digits == "" || len(digits) > 6 {
		return 0, false
	}
	code := uint32(0)
	for _, r := range digits {
		if r < '0' || r > '9' {
			return 0, false
		}
		code = code*10 + uint32(r-'0')
	}
	if code < 100 {
		return 0, false // `cp8` 这种不是代码页写法
	}
	return code, true
}

func cp1252CanRepresent(r rune) bool {
	if r < 0x80 || (r >= 0xA0 && r <= 0xFF) {
		return true
	}
	switch r {
	case 0x20AC, 0x201A, 0x0192, 0x201E, 0x2026, 0x2020, 0x2021, 0x02C6,
		0x2030, 0x0160, 0x2039, 0x0152, 0x017D, 0x2018, 0x2019, 0x201C,
		0x201D, 0x2022, 0x2013, 0x2014, 0x02DC, 0x2122, 0x0161, 0x203A,
		0x0153, 0x017E, 0x0178:
		return true
	}
	return false
}

func allRunes(text string, ok func(rune) bool) bool {
	for _, r := range text {
		if !ok(r) {
			return false
		}
	}
	return true
}

func systemCanEncode(text string, encoding string) bool {
	kind, code := CanonicalEncoding(encoding)
	switch kind {
	case EncodingUTF8:
		return utf8.ValidString(text)
	case EncodingASCII:
		return allRunes(text, func(r rune) bool { return r < 0x80 })
	case EncodingLatin1:
		return allRunes(text, func(r rune) bool { return r <= 0xFF })
	case EncodingCP1252:
		return allRunes(text, cp1252CanRepresent)
	case EncodingCodePage:
		return systemCodePageCanEncode(code, text)
	default:
		return false
	}
}
