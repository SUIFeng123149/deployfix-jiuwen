package remote

import (
	"strings"
)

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

func escapeInDoubleQuotes(text string) string {
	return strings.NewReplacer(`\`, `\\`, `"`, `\"`, "`", "\\`", `$`, `\$`).Replace(text)
}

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

const shellFallbackScript = `for p in "$1/DeployFix" "$1/engine"; do if [ -x "$p" ]; then exec "$p" agent --stdio; fi; done; exec "$1/engine" agent --stdio`
