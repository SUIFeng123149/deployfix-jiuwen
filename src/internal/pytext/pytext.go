// Package pytext 是**Python 文本语义**的唯一落脚点：`str.splitlines()`、`repr(str)`、`shlex.quote`。
//
// 为什么单独一个包（docs §10.4 第 14 条的约定）：这类"看起来等价、其实不等价"的语义在迁移里
// 反复咬人 —— `\w`/`\b`/`\s` 是 Unicode 语义、`str or ""` 是假值归一、`x[:n]` 按**字符**截断、
// `repr` 会把字符串包上引号、`splitlines()` 的边界不止 `\n`。分散在各包手写一遍的后果是
// "同一条规则四处不一样"，所以抽到这里，谁需要谁引（抽出之前 `internal/deployed` 与
// `internal/secrets` 各复制了一份 `pySplitLines`，`internal/shellenv` 自己有一份 `pyRepr`）。
//
// 边界：这里只放**纯函数**（没有 IO、没有平台判定），保持可以被任何包安全依赖。
package pytext

import (
	"fmt"
	"strings"
	"unicode"
)

// SplitLines 等价 Python 的 `str.splitlines()`。
//
// 与 Go 的 `strings.Split(text, "\n")` 有三处不同（都是真踩过的）：
//   - 边界字符不止 `\n`：还有 `\v` `\f` `\x1c` `\x1d` `\x1e` `\x85` `\u2028` `\u2029`；
//   - `\r\n` 算**一个**边界（`\r` 后面紧跟 `\n` 时一起吃掉）；
//   - 空串 → **空切片**（Go 的 Split 会给 `[""]`）；结尾的换行**不**产生空尾元素。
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

// SplitLinesKeepEnds 等价 Python 的 `str.splitlines(keepends=True)`。
//
// 边界字符与 `SplitLines` 完全一致，只是**边界本身留在每一段的末尾**。
// 为什么要它：参考实现里 `difflib.unified_diff` 的输入就是
// `content.splitlines(keepends=True)` —— diff 的行尾（`\n` / `\r\n` / 缺失的末尾换行）
// 全都会进用户可见的 `--- a/x` / `@@` / `+…` 正文（`tools._fs_patch`）。
//
// 与 `SplitLines` 的两处不同（照 CPython）：① 空串 → 空切片；
// ② 末尾的换行**会**产出最后一段（`"a\n".splitlines(True) == ["a\n"]`）。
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

// Repr 复刻 Python 的 `repr(str)`（CPython `unicode_repr` 的规则）。
//
// 为什么需要它：参考实现里有**把字符串的 repr 拼进用户可见文案**的地方 ——
// `remote._explain_ssh_failure` 的兜底分支写的是
//
//	f"SSH 失败（退出码 {code}）：{(output or '').strip().splitlines()[-1:] or ''}"
//
// 末尾那个 `[-1:]` 是**切片**（不是取元素），于是它在文案里渲染成 **Python 列表的 repr**：
// `['last line here']`（含引号与方括号），而且行里带单引号时会换成双引号（`["it's"]`）。
// 这不是笔误，是既有行为 → 逐字对齐。
//
// 引号规则（与 CPython 一致）：串里没有 `'` 用单引号；有 `'` 但没有 `"` 用双引号；
// 两者都有则仍用单引号并把 `'` 转义。控制字符用 `\n`/`\r`/`\t`/`\xNN`，
// 不可打印字符按码位走 `\xNN`/`\uXXXX`/`\UXXXXXXXX`。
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

// Quote 复刻 CPython 的 `shlex.quote`
// （`_find_unsafe = re.compile(r'[^\w@%+=:,./-]', re.ASCII)`）。
//
// 契约：空串 → `”`；只含"安全字符"（ASCII 字母数字与 `_`，外加 `@%+=:,./-`）→ 原样返回；
// 其余 → 单引号包住，内部的 `'` 写成 `'"'"'`。注意 `\w` 是 **ASCII** 语义 ——
// 中文/emoji 都算"不安全"（要被引号包住）。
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

// TruncateRunes 等价 Python 的 `text[:limit]`（按**字符**截断，不是字节）。
//
// **负数一律当"不截"**（原样返回）。这是本仓库对 `s[:n]` 的**唯一口径**：
// 调用方给的 limit 全部来自常量或配置，负数只可能来自"配置写错了 / 算错了"，
// 那种情况下**宁可多给内容，也不许 panic**（`runes[:limit]` 在 limit<0 时是
// `slice bounds out of range`，会把整条会话打成 ERROR）。
// 2026-11-03 收敛：全树曾有 21 份同义实现，其中 16 份没有这个守卫。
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

// TailRunes 等价 Python 的 `text[-limit:]`（按**字符**从尾部切，不是字节）。
//
// 负数同样当"不截"（同 TruncateRunes 的理由：宁可多给，不许 panic）。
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

// PathName 复刻 Python `pathlib.PurePosixPath(p).name` 的**词法**语义。
//
// 与 Go 的 `filepath.Base` / `path.Base` 有三处不同（都是会静默出错的）：
//   - 只按 `/` 切 —— Windows 的反斜杠**不是**分隔符（`Path("C:\\Windows\\cmd.exe").name`
//     在 Linux/macOS 上是整串；docs §10.4 第 15 条记的就是这一类"路径语义跟着平台变"）；
//   - 尾随斜杠被吃掉（`Path("/usr/bin/zsh/").name == "zsh"`，而 `rsplit` 那种写法给 `""`）；
//   - `.` 分量被丢掉（`Path("a/./b").name == "b"`，`Path(".").name == ""`），`..` 保留。
//
// 注意它与 `internal/shellenv` 里的 `rsplit("/", 1)[-1]` 写法**不是同一个语义**
// （那个是 Python 字符串的 `rsplit`，尾随斜杠会给出空串），两边各自按参考实现照抄。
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

// PosixPathNormalize 复刻 `str(pathlib.PurePosixPath(p))` 的**词法**归一。
//
// 为什么需要：参考实现里 `_kb_path` 返回的是 `Path(os.path.expanduser(raw))`，而这个字符串
// 会直接被拿去拼 `chroma` / `kb.db` **并原样进能力表**（用户可见）。`PurePosixPath` 的归一
// 既不是 `filepath.Clean` 也不是恒等：
//
//	""  → "."          （空串在 __str__ 里特判成当前目录）
//	"a//b"    → "a/b"  （空分量丢掉）
//	"./x"     → "x"    （`.` 分量丢掉）
//	"/srv/./kb//x" → "/srv/kb/x"
//	"/srv/kb/"     → "/srv/kb"   （尾随分隔符丢掉）
//	"a/../b"  → "a/../b"         （`..` **原样保留** —— filepath.Clean 会吃掉它，不许换）
//	"//x"     → "//x"            （恰好两个前导斜杠被当成 drive）
//	"///x"    → "/x"             （三个及以上 → 只剩一个根）
//	"C:\\kb"  → "C:\\kb"         （反斜杠不是分隔符）
//
// `..` 那条是"照抄不修"的典型：真机上的等价写法（filepath.Clean）会把 `/a/../b` 变成 `/b`，
// 那是**改行为**，得单独论证（同 docs §10.4 第 37/41/51 条的迁移纪律）。
func PosixPathNormalize(path string) string {
	if path == "" {
		return "."
	}
	drive := ""
	body := path
	// 恰好两个前导斜杠 = drive（`//x` → `//` + `x`）；三个及以上退化成单根。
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

// PosixPathJoin 复刻 `PurePosixPath(base) / name`：先拼再走同一套词法归一。
//
// `PurePosixPath(".") / "chroma"` 是 `chroma`（`.` 分量在拼接时被丢掉），
// `PurePosixPath("/") / "chroma"` 是 `/chroma`，`PurePosixPath("a/../b") / "chroma"` 是
// `a/../b/chroma`（`..` 仍然保留）—— 这三条都由 `PosixPathNormalize` 一并给出。
func PosixPathJoin(base string, name string) string {
	return PosixPathNormalize(base + "/" + name)
}
