package shellenv

import "errors"

var (
	// ErrNoClosingQuotation 对应 CPython 的 `ValueError("No closing quotation")`。
	ErrNoClosingQuotation = errors.New("No closing quotation")
	// ErrNoEscapedCharacter 对应 CPython 的 `ValueError("No escaped character")`。
	ErrNoEscapedCharacter = errors.New("No escaped character")
)

const shlexWhitespace = " \t\r\n"

func isShlexWhitespace(c rune) bool {
	switch c {
	case ' ', '\t', '\r', '\n':
		return true
	}
	return false
}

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
			if eof {
				return string(token), index, quoted, nil
			}
			if isShlexWhitespace(c) {
				if len(token) > 0 || (posix && quoted) {
					return string(token), index, quoted, nil
				}
				continue
			}
			if posix && c == '\\' {
				escapedState = 'a'
				state = '\\'
				continue
			}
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
			token = append(token, c)
		}
	}
}
