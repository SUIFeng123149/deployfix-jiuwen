package registry

import (
	"slices"
	"strings"
)

// 重定向/串联操作符（与 Python 侧三个集合一一对应；比较时 strip + 小写）。
var (
	redirWithTarget = map[string]bool{">": true, ">>": true, "1>": true, "2>": true, "&>": true, "<": true}
	redirNoTarget   = map[string]bool{"2>&1": true, "1>&2": true}
	redirChain      = map[string]bool{"&": true, "|": true, "&&": true, "||": true}
)

func isRedirAny(token string) bool {
	low := strings.ToLower(strings.TrimSpace(token))
	return redirWithTarget[low] || redirNoTarget[low] || redirChain[low]
}

// stripRedirects 去掉 shell 重定向/管道/链式操作符与它们的文件参数（保留命令本体，用于去重）。
func stripRedirects(argv []string) []string {
	out := []string{}
	skipNext := false
	for _, token := range argv {
		if skipNext {
			skipNext = false
			continue
		}
		low := strings.ToLower(strings.TrimSpace(token))
		if redirWithTarget[low] {
			skipNext = true
			continue
		}
		if redirNoTarget[low] || redirChain[low] {
			continue
		}
		out = append(out, token)
	}
	return out
}

// 端口注入尾巴的旗标名（小写）。见 stripPortTail。
var portFlagNames = map[string]bool{"--port": true, "-p": true}

func stripPortTail(argv []string) ([]string, bool) {
	tokens := argv
	removed := false
	for len(tokens) > 0 {
		last := strings.ToLower(strings.TrimSpace(tokens[len(tokens)-1]))
		// `--port=9527` 这种单 token 形态
		if name, value, ok := strings.Cut(last, "="); ok && portFlagNames[name] && isAllDigits(value) {
			tokens = tokens[:len(tokens)-1]
			removed = true
			continue
		}
		// `--port 9527` 这种两 token 形态
		if len(tokens) >= 2 && isAllDigits(last) && portFlagNames[strings.ToLower(strings.TrimSpace(tokens[len(tokens)-2]))] {
			tokens = tokens[:len(tokens)-2]
			removed = true
			continue
		}
		// 尾巴前面那个纯分隔符 `--`（`npm run dev -- --port 9527`）
		if last == "--" {
			tokens = tokens[:len(tokens)-1]
			removed = true
			continue
		}
		break
	}
	return tokens, removed
}

func isAllDigits(text string) bool {
	if text == "" {
		return false
	}
	for _, char := range text {
		if char < '0' || char > '9' {
			return false
		}
	}
	return true
}

func DedupeStartCommands(cmds [][]string) [][]string {
	type candidate struct {
		redirs  int
		portful bool
		tokens  []string
	}
	best := map[string]candidate{}
	order := []string{}
	for _, cmd := range cmds {
		tokens := []string{}
		for _, token := range cmd {
			if strings.TrimSpace(token) != "" {
				tokens = append(tokens, token)
			}
		}
		if len(tokens) == 0 {
			continue
		}
		stripped := stripRedirects(tokens)
		if len(stripped) == 0 {
			stripped = tokens
		}
		body, portful := stripPortTail(stripped)
		if len(body) == 0 {
			body = stripped
		}
		key := strings.Join(body, "\x00")
		redirs := 0
		for _, token := range tokens {
			if isRedirAny(token) {
				redirs++
			}
		}
		current, seen := best[key]
		switch {
		case !seen:
			best[key] = candidate{redirs, portful, tokens}
			order = append(order, key)
		case portful != current.portful:
			// 端口尾巴是硬要求：带的那条赢，不管重定向多少
			if portful {
				best[key] = candidate{redirs, portful, tokens}
			}
		case redirs < current.redirs:
			best[key] = candidate{redirs, portful, tokens}
		}
	}
	out := make([][]string, 0, len(order))
	for _, key := range order {
		out = append(out, best[key].tokens)
	}
	return out
}

func StartCommands(item *Item) [][]string {
	cmds := [][]string{}
	for _, raw := range item.List("start_cmds") {
		tokens := pyTokenList(raw)
		if len(tokens) > 0 {
			cmds = append(cmds, tokens)
		}
	}
	if len(cmds) == 0 {
		if legacy := pyTokenListOf(item, "start_cmd"); len(legacy) > 0 {
			cmds = [][]string{legacy}
		}
	}
	return DedupeStartCommands(cmds)
}

func KnownPorts(item *Item) []int {
	raw := []any{}
	if value, ok := item.Get("port"); ok {
		raw = append(raw, value)
	}
	raw = append(raw, item.List("ports")...)
	out := []int{}
	for _, candidate := range raw {
		port, ok := asInt(candidate)
		if !ok {
			continue
		}
		if port > 0 && port < 65536 && !slices.Contains(out, port) {
			out = append(out, port)
		}
	}
	return out
}

func pyTokenList(raw any) []string {
	switch value := raw.(type) {
	case []any:
		out := make([]string, 0, len(value))
		for _, token := range value {
			out = append(out, pyStr(token))
		}
		return out
	case string:
		out := []string{}
		for _, char := range value {
			out = append(out, string(char))
		}
		return out
	}
	return nil
}

func pyTokenListOf(item *Item, key string) []string {
	value, ok := item.Get(key)
	if !ok || value == nil {
		return nil
	}
	return pyTokenList(value)
}
