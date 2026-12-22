package sandbox

import (
	"slices"
	"strings"
)

// 内联程序（v0.56.165 / `CURRENT.md` 下一轮候选 ⑧）
//
// `node -e "…"`、`python -c "…"`、`pwsh -Command "…"` 与「跑一个已经躺在磁盘上的东西」是两回事：
// 这段代码是在**这一刻**由模型写出来的，事前没有人看过它。`node -e "while(true){}"` 那次能跑满
// 16 分 55 秒，一半原因就是它落在「未知命令 ⇒ 默认 T2」，而 `approval.tier2=auto` 把 T2 直接放行了 ——
// **档位没错，是「谁都没看过」这件事没有被表达出来**。
//
// 所以这里不打分、不改档：只把「这是内联程序」这个事实标出来（`CommandAnalysis.InlineForm`），
// 由 policy 层决定「即使 tier2=auto 也要问一次」。打分仍然只在 `RuleSources` 一处。

type inlineFamily int

const (
	inlineNone inlineFamily = iota
	inlineNode
	inlinePython
	inlineShell
)

// inlineNodeFlags / inlineShellFlags 是「把一段代码当参数」的开关。
// python 只有 `-c`（`-m` 是跑已安装的模块，不是现写代码，不算）。
// pwsh 另有 `-File -`（从 stdin 读脚本），单独判，见 inlineProgramOf。
var inlineNodeFlags = []string{"-e", "--eval", "-p", "--print"}

var inlineShellFlags = []string{"-c", "-command", "-encodedcommand"}

// inlineFlagFamily 认解释器；`python3.11` / `python3.11.exe` 这类带版本号的也算 python。
func inlineFlagFamily(name string) inlineFamily {
	base := strings.TrimSuffix(strings.ToLower(hostPathName(name)), ".exe")
	switch base {
	case "node", "nodejs":
		return inlineNode
	case "pwsh", "powershell":
		return inlineShell
	}
	if strings.HasPrefix(base, "python") {
		rest := strings.TrimPrefix(base, "python")
		if strings.Trim(rest, "0123456789.") == "" {
			return inlinePython
		}
	}
	return inlineNone
}

// inlineProgramOf 判一条命令段是不是内联程序；是就返回形态（如 `node -e`）和那段代码。
func inlineProgramOf(argv []string) (string, string) {
	if len(argv) == 0 {
		return "", ""
	}
	family := inlineFlagFamily(argv[0])
	if family == inlineNone {
		return "", ""
	}
	head := strings.ToLower(hostPathName(argv[0]))
	for index := 1; index < len(argv); index++ {
		name, value, hasValue := splitInlineFlag(argv[index])
		if name == "--" {
			// `--` 之后全是位置参数：`node -- -e x` 里的 -e 不是开关。
			return "", ""
		}
		switch family {
		case inlineNode:
			if slices.Contains(inlineNodeFlags, name) {
				return head + " " + name, inlinePayload(value, hasValue, argv, index)
			}
		case inlinePython:
			if name == "-c" {
				return head + " -c", inlinePayload(value, hasValue, argv, index)
			}
		case inlineShell:
			if slices.Contains(inlineShellFlags, name) {
				return head + " " + name, inlinePayload(value, hasValue, argv, index)
			}
			if (name == "-f" || name == "-file") && !hasValue && index+1 < len(argv) &&
				strings.TrimSpace(argv[index+1]) == "-" {
				return head + " " + name + " -", "-"
			}
		}
	}
	return "", ""
}

// splitInlineFlag 把 `--eval=code` 拆成 (名字, 值, 有值)；`-e code` 这种分开写的有值为 false。
func splitInlineFlag(arg string) (string, string, bool) {
	lower := strings.ToLower(arg)
	if index := strings.Index(lower, "="); index >= 0 {
		return lower[:index], arg[index+1:], true
	}
	return lower, "", false
}

func inlinePayload(value string, hasValue bool, argv []string, index int) string {
	if hasValue {
		return value
	}
	if index+1 < len(argv) {
		return argv[index+1]
	}
	return ""
}

// hasStatementSeparator 判「不止一条语句」。
//
// 只认 `;` 与换行：`|` 不算 —— 管道仍是一条语句（`Get-Process | Select-Object` 是常见的只读用法，
// 把它也算进来只会变成噪音），而多条语句才是「一段小程序」的判据。
func hasStatementSeparator(code string) bool {
	return strings.ContainsAny(code, ";\n\r")
}
