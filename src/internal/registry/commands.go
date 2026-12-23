package registry

import (
	"slices"
	"strings"
)

// 本文件是**读侧的派生语义**（`deployed.py` 里 v0.56.46 / v0.56.47 两个真机 bug 的修复）。
//
// 真机现场（会话 s4180653e13 → 用户点了「启动」）：登记里有 3 条命令，其中第 1、2 条是**同一个服务**
//
//	1) cmd /c D:\test\.deploy\run_backend.bat > D:\test\backend\logs\bootstrap.log 2>&1
//	2) cmd /c D:\test\.deploy\run_backend.bat      ← 同一次重试的第二条
//
// 两条一起起 → 第二个 java 抢 8080/日志文件失败 → 界面显示 ✗（服务其实已经起来了）。
// 修法：按"**去掉 shell 重定向后的命令本体**"去重，并优先保留**不带重定向**的那条。
//
// 第二个真机现场（会话 se10b382021 → LabSystem 前端，v0.56.99 补）：同一服务记成
//
//	1) cmd /c npm run dev
//	2) cmd /c npm run dev -- --port 8081      ← 为满足"用户指定端口"注入的尾巴
//
// 两条字符串不同 ⇒ 同一个 vite 被起两遍，第二个抢不到 8081 就自己退让
// （真机日志 `Port 8081 is in use, trying another one...` → 8082 → 实际 8083），
// 而登记里的 `port` 仍写着 8081。修法：**末尾的端口注入尾巴不算区别**（stripPortTail），
// 且同一服务只留**带端口尾巴**的那条 —— 端口是硬要求，重定向只是外壳。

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

// stripPortTail 去掉**末尾**"为满足用户指定端口而注入的尾巴"，返回去掉后的命令与是否真的去掉了。
//
// 真机现场（会话 se10b382021，LabSystem）：登记里同一条前端被记成两条命令 ——
// `cmd /c npm run dev` 与 `cmd /c npm run dev -- --port 8081`。两条一起被「一键启动」起起来，
// 第二个 vite 抢端口 → 日志里 8081 → 8082 → 8083 一路退让（`Port 8081 is in use, trying another one...`），
// 而登记里的 `port` 还写着旧的。两条其实是**同一个服务**，区别只在缀在末尾的端口尾巴。
//
// 只认末尾，且端口必须是纯数字：`… -- --port 9527`、`… -- --port=9527`、`… --port 9527`、
// `… -p 9527`（`--` 单独出现也一并收掉）。数值不是数字（`--port abc`）就**不动** ——
// 宁缺勿滥：认不出来的命令保持原样，绝不猜。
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

// DedupeStartCommands 按"命令本体"去重（`>`、`2>&1` 这类外壳语法不算区别，
// **末尾的端口注入尾巴也不算**），并优先留下**不带重定向**的那条。
// 顺序 = 首次出现顺序（= 真实启动顺序）；空命令丢弃。**纯函数**。
//
// 同一服务的两个变体（带/不带端口尾巴）里优先留**带端口尾巴**的那条：重定向是外壳管道、
// 越干净越好，而端口尾巴是"用户指定端口"这个硬要求本身 —— 丢了它就等于把服务起在别的端口上。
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

// StartCommands 这条登记"该怎么起"的**全部**命令（读取侧的唯一入口）。
//
// 老登记只有 `start_cmd`（一条）也能用 —— 于是界面/启动逻辑不必到处写
// `start_cmds or [start_cmd]`（漏一处就是一个"只起一半"的 bug）。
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

// KnownPorts 这条登记所有**已知端口**（`port` 优先，`ports` 补齐；去重、丢非法值）。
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

// pyTokenList 复刻 `[str(a) for a in cmd]`：数组逐项 `str()`；**字符串会被拆成字符**
// （Python 迭代字符串就是这个效果 —— 手改坏的登记表也得跟它一致）。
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

// pyTokenListOf 读某个字段并折成 token 列表（缺失/空 → 空）。
func pyTokenListOf(item *Item, key string) []string {
	value, ok := item.Get(key)
	if !ok || value == nil {
		return nil
	}
	return pyTokenList(value)
}
