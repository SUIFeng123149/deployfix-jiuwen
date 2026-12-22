package ui

import (
	"strings"
	"unicode/utf8"
)

// ── 编码降级链（`console_safe.target_encoding` / `can_encode` / `safe_text`）────────
//
// 参考实现的三档，**一档都不许少**（真机事故 v0.24.0：GBK 控制台上 `✓` 让整条命令崩掉）：
//
//	① 目标编码能表示整段文本        → **原样**返回（UTF-8 环境下输出一个字节都不变）；
//	② 表示不了                      → 逐个**已知符号**换成 ASCII 替代（`✓`→`OK`、`⚠`→`!`…），
//	                                  **只换编码器真的表示不了的那些**；
//	③ 换完还是表示不了（含"编解码器不可用"）→ **逐字符**兜底成 `?`（= `errors="replace"` 的等价物）。
//
// 第 ③ 档有两个入口，金标各有一条用例：
//   - **真不可解码**：文本里有编码表外的字符（例如 cp1252 上的 `✓`）；
//   - **编解码器不可用**：编码**名字本身**不认识 —— `"abc".encode("no-such-codec")` 抛的是
//     `LookupError` 而不是 `UnicodeEncodeError`，所以**连纯 ASCII 也判 false**，结果全是 `?`。
//     这一档最容易写成"ASCII 总是能编码"的想当然（`go-lessons.md` 第 208 条的形态）。

// TargetEncoding 对应 `console_safe.target_encoding(stream)`：
// **流的编码，拿不到 → `utf-8`**（`getattr(stream,"encoding","") or "utf-8"`）。
//
// 那个 `or` 是**重定向 / 非 TTY** 那一档：被重定向的流、`StringIO` 之类的假件没有 `encoding`
// 属性（或它是空串）⇒ 一律当 UTF-8。`stream` 只有 "stdout"/"stderr" 两个取值（本层只用 stdout）。
func TargetEncoding(deps Deps, stream string) string {
	encoding := deps.TargetEncoding(stream)
	if encoding == "" {
		return "utf-8"
	}
	return encoding
}

// CanEncode 对应 `console_safe.can_encode(text, encoding="")`：目标编码能否表示这段文本，
// **不抛异常**（名字不认识 → false）。`encoding` 为空 ⇒ 用 stdout 的目标编码。
func CanEncode(deps Deps, text string, encoding string) bool {
	enc := encoding
	if enc == "" {
		enc = TargetEncoding(deps, "stdout")
	}
	return deps.CanEncode(text, enc)
}

// SafeText 对应 `console_safe.safe_text(text, *, encoding="")`：三档降级链（见文件头）。
//
// 只替换**已知符号表**里的字符（不做全量音译）：UTF-8 环境输出完全不变，GBK 环境也不会出现
// 一堆 `?`（`?` 看不出是"成功"还是"失败"）。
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
	// 兜底：仍有个别字符不可编码 → **逐字符**降级（保证绝不抛）。
	if !deps.CanEncode(out, enc) {
		var builder strings.Builder
		builder.Grow(len(out))
		for _, r := range out { // Python 的 `for ch in out` 遍历的是**码点**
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

// ── 生产实现（平台无关部分）──────────────────────────────────────────────────
//
// `target_encoding` 在 Python 里是 `stream.encoding` **一个属性**；Go 里没有任何对象可读
// ⇒ 必须由平台事实算出来（有意差异第 4 条）。**"算什么"抽在这里、可单测**，
// 否则那两条平台分支在 Linux CI 上永远走不到（第 208 条）。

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
	// EncodingCP1252 是 Windows-1252（含 0x80–0x9F 那 27 个映射）。
	EncodingCP1252
	// EncodingCodePage 是"某个 Windows 代码页"（`cp936` / `gbk` / `big5` / `cp932`…）——
	// 能不能表示由 OS 回答（POSIX 侧没有这些编解码器 ⇒ 一律 false，见 `systemCodePageCanEncode`）。
	EncodingCodePage
)

// CanonicalEncoding 把 Python 的编解码器名归一到本包认得的家族（返回家族 + 代码页号）。
//
// 归一规则照 CPython 的 `encodings.normalize_encoding`：小写、`-`/空格 → `_`。
// **不许"猜"**：认不出来就回 `EncodingUnknown`（= LookupError ⇒ `can_encode` 回 false）。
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

// CodePageAliases 是"编解码器名 → Windows 代码页号"（**只列本仓库真会碰到的那些**：
// 中文/日文/韩文/CJK 与俄语，其余一律 `EncodingUnknown` —— 认不出来比猜错强）。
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

// cp1252CanRepresent 问的是"Windows-1252 有没有这个字符的映射"。
//
// `0x80–0x9F` 那一段是 CP1252 的特例（不是 ISO-8859-1 的直接对应），其中
// `0x81` / `0x8D` / `0x8F` / `0x90` / `0x9D` **没有映射** ⇒ 那五个位置上的字符不可表示。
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

// allRunes 是"逐个码点都满足"（UTF-8 里坏字节解出来的 U+FFFD 不满足任何窄表 ⇒ 判不可表示）。
func allRunes(text string, ok func(rune) bool) bool {
	for _, r := range text {
		if !ok(r) {
			return false
		}
	}
	return true
}

// systemCanEncode 是 `can_encode` 的生产实现（平台无关部分 + 那道代码页缝）。
//
// **`utf-8` 这一档用 `utf8.ValidString`**（Go 的字符串就是 UTF-8 字节；非法字节解出来是
// U+FFFD，Python 侧那种 lone surrogate 在 Go 里根本表示不出来）。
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
