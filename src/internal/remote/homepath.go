package remote

import (
	"strings"
)

// HomeExpr 把注册时写的远端根变成远端 shell 里**能展开**的表达式。
//
// 为什么要换：注册时允许写 `~/.deployfix/agent`（人这么写最自然），但一旦它进了引号
// （`'~/.deployfix/agent'`），远端 shell **不会**展开 `~` —— 装出来的东西落在
// `~/~/.deployfix/agent` 这种地方，看着像产品把文件装错了位置（v0.56.150 真机抓到的）。
// 换成 `$HOME` 之后用**双引号**包住就能展开。
func HomeExpr(root string) string {
	if root == "" {
		return ""
	}
	if root == "~" {
		return "$HOME"
	}
	if strings.HasPrefix(root, "~/") {
		return "$HOME/" + root[2:]
	}
	return root
}

// plainPathRe 里出现过的字符都不需要引号 —— 所有金标用例的路径（`/tmp/...`、`/home/...`）
// 都落在这一档，所以这一层**不会**改动它们的 argv 一个字节。
const plainPathChars = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789/._@%+,:=-"

func isPlainPath(text string) bool {
	if text == "" {
		return false
	}
	for _, r := range text {
		if !strings.ContainsRune(plainPathChars, r) {
			return false
		}
	}
	return true
}

// escapeInDoubleQuotes 只在双引号里合法转义那几个字符。`$HOME` 是**我们自己拼的**，
// 调用方要把它留在外面（见 remoteWord），否则它也会被转义成字面量。
func escapeInDoubleQuotes(text string) string {
	return strings.NewReplacer(`\`, `\\`, `"`, `\"`, "`", "\\`", `$`, `\$`).Replace(text)
}

// remoteWord 把任意远端路径变成可在远端命令里安全出现的 shell 词。
//
// 三档，顺序有讲究：
//  1. 不需要引号的普通路径 ⇒ **原样返回**（保住金标里那些 `/tmp/...` argv 的字节）；
//  2. 以 `~` 开头 ⇒ 换成 `"$HOME/..."`，让它真的展开；
//  3. 其余（空格/引号/分号…）⇒ 双引号包起来并转义。
func remoteWord(path string) string {
	if path == "" {
		return `""`
	}
	if isPlainPath(path) {
		return path
	}
	expr := HomeExpr(path)
	if strings.HasPrefix(expr, "$HOME") {
		return `"$HOME` + escapeInDoubleQuotes(expr[len("$HOME"):]) + `"`
	}
	return `"` + escapeInDoubleQuotes(expr) + `"`
}

// shellFallbackScript 让远端在 `DeployFix` 与 `engine` 之间二选一。
//
// 两者都是"引擎入口"：Go 单文件包叫 `DeployFix`（bootstrap 就落这个名字），
// Python 包叫 `engine`。v0.56.149 之前这里写死 `engine` —— Go 形态装完就**永远打不开通道**
// （等 hello 超时，用户看到的却是"ssh 连不上？"）。`$1` 是远端根。
const shellFallbackScript = `for p in "$1/DeployFix" "$1/engine"; do if [ -x "$p" ]; then exec "$p" agent --stdio; fi; done; exec "$1/engine" agent --stdio`
