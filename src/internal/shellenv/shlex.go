package shellenv

import "errors"

// 本文件把 **CPython 3.10.12 的 `shlex.split`** 逐字复刻（参考实现就是它，见
// `src/deployfix/shellenv.py` 里的 `shlex.split(text)` 与 `shlex.split(text, posix=False)`）。
//
// 为什么要抄源码而不是"差不多地切词"：`shlex_split` 在本模块里决定的是 **Windows 上通往
// CreateProcess 的 argv**，差一个字符就是"命令执行了但什么都没发生"（v0.56.47 真机：POSIX 规则
// 把 `C:\PROGRA~1\Java\...` 的反斜杠当转义吃掉 → 畸形命令 `C:PROGRA~1Javajdk-21binjava.exe`
// 还被后台执行了）。实现细节以 `_scratch/shlex_reference_310.py` 为准：
//
//   - `split()` 会设 `whitespace_split=True`、`commenters=''`、`punctuation_chars=''`；
//   - 于是 CPython 的 `read_token()` 状态机只剩五个状态：空白 `' '`、词 `'a'`、两种引号、转义；
//   - `wordchars` 在 split 模式下**不起作用**（任何非空白字符都开新词），所以这里不抄字符表；
//   - 空白字符集合**恰好**是 `' \t\r\n'`（不含 `\v`/`\f`，也不含 U+00A0 这类 Unicode 空白）；
//   - posix 与非 posix 的差别：非 posix **保留引号字符**、且右引号**直接结束当前 token**；
//   - 收尾规则：posix 下"没加引号的空 token"等价 EOF（`result = None`），非 posix 下 `''` 才是 EOF。

var (
	// ErrNoClosingQuotation 对应 CPython 的 `ValueError("No closing quotation")`。
	ErrNoClosingQuotation = errors.New("No closing quotation")
	// ErrNoEscapedCharacter 对应 CPython 的 `ValueError("No escaped character")`。
	ErrNoEscapedCharacter = errors.New("No escaped character")
)

// shlexWhitespace 与 CPython 的 `self.whitespace` 一致（**不是** Go 的 unicode.IsSpace）。
const shlexWhitespace = " \t\r\n"

func isShlexWhitespace(c rune) bool {
	switch c {
	case ' ', '\t', '\r', '\n':
		return true
	}
	return false
}

// shlexSplit 等价 `shlex.split(text, posix=posix)`（comments=False）。
//
// 语法错误时返回 CPython 同名的两个错误（文案不进口径，见 docs/dev/go-architecture.md §10.2）。
func shlexSplit(text string, posix bool) ([]string, error) {
	out := []string{}
	chars := []rune(text)
	index := 0
	for {
		token, next, quoted, err := shlexReadToken(chars, index, posix)
		if err != nil {
			return nil, err
		}
		index = next
		// `get_token()` 把"等于 eof 的 raw"当成迭代结束：posix 是 None（未加引号的空 token），
		// 非 posix 是 ''（空 token）。两种情况在下面合并成一条判据。
		if token == "" && !quoted {
			return out, nil
		}
		out = append(out, token)
	}
}

// shlexReadToken 是 CPython `shlex.read_token()` 的直译：从 index 起读**一个** token，
// 返回 token 文本、新下标（空白/右引号已被吃掉）、这个 token 里是否出现过引号。
func shlexReadToken(chars []rune, index int, posix bool) (string, int, bool, error) {
	token := make([]rune, 0, 16)
	quoted := false
	escapedState := ' '
	state := ' '

	for {
		var c rune
		eof := index >= len(chars)
		if !eof {
			c = chars[index]
			index++
		}

		switch {
		case state == ' ':
			// CPython 注释：state is None → EOF；这里 eof 直接返回（等价 state=None + break）。
			if eof {
				return string(token), index, quoted, nil
			}
			if isShlexWhitespace(c) {
				if len(token) > 0 || (posix && quoted) {
					return string(token), index, quoted, nil
				}
				continue
			}
			// commenters 在 split() 里被清空 → 没有注释分支
			if posix && c == '\\' {
				escapedState = 'a'
				state = '\\'
				continue
			}
			// punctuation_chars 为空 → 没有 'c' 状态
			if c == '\'' || c == '"' {
				if !posix {
					token = append(token, c)
				}
				state = c
				continue
			}
			// whitespace_split=True：其余任何字符都从这里开一个词（wordchars 与否都一样）
			token = append(token, c)
			state = 'a'

		case state == '\'' || state == '"':
			quoted = true
			if eof {
				return "", index, quoted, ErrNoClosingQuotation
			}
			if c == state {
				if !posix {
					// 非 posix：右引号**留在 token 上**，并且它自己结束这个 token
					token = append(token, c)
					return string(token), index, quoted, nil
				}
				state = 'a'
				continue
			}
			if posix && c == '\\' && state == '"' {
				// escapedquotes = '"'：只有双引号内的反斜杠才进转义状态
				escapedState = state
				state = '\\'
				continue
			}
			token = append(token, c)

		case state == '\\':
			if eof {
				return "", index, quoted, ErrNoEscapedCharacter
			}
			// 引号内的 `\x`（x 既不是 `\` 也不是那个引号）要**保留反斜杠**（CPython 原样抄）
			if (escapedState == '\'' || escapedState == '"') && c != '\\' && c != escapedState {
				token = append(token, '\\')
			}
			token = append(token, c)
			state = escapedState

		default: // state == 'a'
			if eof {
				return string(token), index, quoted, nil
			}
			if isShlexWhitespace(c) {
				state = ' '
				if len(token) > 0 || (posix && quoted) {
					return string(token), index, quoted, nil
				}
				continue
			}
			if posix && (c == '\'' || c == '"') {
				state = c
				continue
			}
			if posix && c == '\\' {
				escapedState = 'a'
				state = '\\'
				continue
			}
			// `whitespace_split=True` 且 punctuation_chars 为空 → 这个分支恒真
			token = append(token, c)
		}
	}
}
