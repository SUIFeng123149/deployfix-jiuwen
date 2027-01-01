package shellenv

import (
	"os"
	"regexp"
	"strings"

	"deployfix/src/internal/pytext"
)

var cmdBuiltins = map[string]bool{
	"assoc": true, "attrib": true, "break": true, "call": true, "cd": true, "chcp": true,
	"chdir": true, "cls": true, "color": true, "copy": true, "date": true, "del": true,
	"dir": true, "echo": true, "endlocal": true, "erase": true, "exit": true, "fc": true,
	"find": true, "for": true, "ftype": true, "goto": true, "if": true, "label": true,
	"md": true, "mkdir": true, "mklink": true, "move": true, "path": true, "pause": true,
	"popd": true, "prompt": true, "pushd": true, "rd": true, "rem": true, "ren": true,
	"rename": true, "rmdir": true, "set": true, "setlocal": true, "shift": true,
	"start": true, "subst": true, "time": true, "title": true, "tree": true, "type": true,
	"ver": true, "verify": true, "vol": true,
}

var shellOperators = []string{"2>&1", "1>&2", "&&", "||", ">>", ">", "<", "|", "&", "^"}

var mangledDriveRe = regexp.MustCompile(`^[A-Za-z]:[^\\/]*$`)

var execSuffixes = []string{".exe", ".cmd", ".bat", ".com", ".ps1", ".dll", ".jar"}

func SplitCommandLine(text string, platformName string) ([]string, error) {
	if strings.TrimSpace(text) == "" {
		return []string{}, nil
	}
	if !IsWindows(platformName) {
		return shlexSplit(text, true)
	}
	tokens, err := shlexSplit(text, false)
	if err != nil {
		return nil, err
	}
	out := []string{}
	for _, token := range tokens {
		runes := []rune(token)
		if len(runes) >= 2 && runes[0] == runes[len(runes)-1] &&
			(runes[0] == '"' || runes[0] == '\'') {
			token = string(runes[1 : len(runes)-1])
		}
		if token != "" {
			out = append(out, token)
		}
	}
	return out, nil
}

func FindShellOperator(text string) string {
	index := 0
	quote := rune(0)
	runes := []rune(text)
	for index < len(runes) {
		char := runes[index]
		if quote != 0 {
			if char == quote {
				quote = 0
			}
			index++
			continue
		}
		if char == '"' || char == '\'' {
			quote = char
			index++
			continue
		}
		for _, operator := range shellOperators {
			if strings.HasPrefix(string(runes[index:]), operator) {
				return operator
			}
		}
		index++
	}
	return ""
}

func OperatorProblem(operator string) string {
	return "这条命令含 shell 操作符 " + pyRepr(operator) + "，而本工具**不经过 shell**" +
		"（直接 CreateProcess/execve）—— 操作符只会被当字面参数，于是「命令执行了但什么都没发生」。请改用：\n" +
		"  ① 拆成多次 exec_command（例：先 `cmd /c chcp 65001`，再单独跑目标程序）；\n" +
		"  ② 需要 `&&`/`set`/`>` 这类外壳语义时，**写一个 .cmd/.bat 脚本再执行它**" +
		"（例：`D:\\<项目>\\.deployfix\\run.cmd`，脚本里可以自由使用），" +
		"然后用 `cmd /c <脚本绝对路径>` 执行；\n" +
		"  ③ 只是要收输出：把命令用 `background=true` 起（输出自动落到会话日志）。"
}

func pyRepr(text string) string { return pytext.Repr(text) }

func FirstMangledPath(argv []string) string {
	for _, token := range argv {
		text := strings.TrimSpace(token)
		if !mangledDriveRe.MatchString(text) {
			continue
		}
		tail := text[2:]
		if strings.Contains(tail, "~") || hasSuffixFold(tail, execSuffixes) {
			return text
		}
	}
	return ""
}

// pathlikeRe 对应 Python 的 `^(?:[A-Za-z]:[\\/]|\\\\|\.{0,2}[\\/])`。
var pathlikeRe = regexp.MustCompile(`^(?:[A-Za-z]:[\\/]|\\\\|\.{0,2}[\\/])`)

func MergeExistingPath(tokens []string, exists func(string) bool) []string {
	if len(tokens) < 2 {
		return tokens
	}
	head := tokens[0]
	if !(pathlikeRe.MatchString(head) || strings.Contains(head, "/") || strings.Contains(head, "\\")) {
		return tokens
	}
	check := exists
	if check == nil {
		check = func(path string) bool {
			info, err := os.Stat(path)
			return err == nil && !info.IsDir()
		}
	}
	for cut := len(tokens); cut > 1; cut-- {
		candidate := strings.Join(tokens[:cut], " ")
		if check(candidate) {
			return append([]string{candidate}, tokens[cut:]...)
		}
	}
	return tokens
}

// CommandPlan 是 `exec_command` 实际该跑什么（+ 真要拒绝时的原因）。
type CommandPlan struct {
	Argv    []string
	Note    string // 改写过就说明原因（展示/审计用）
	Problem string // 非空 = 不能安全执行，直接把它当错误回给模型
}

func (p CommandPlan) OK() bool { return p.Problem == "" && len(p.Argv) > 0 }

func PlanCommand(argv []string, platformName string, exists func(string) bool) (CommandPlan, error) {
	args := make([]string, 0, len(argv))
	for _, item := range argv {
		args = append(args, item)
	}
	if len(args) == 0 {
		return CommandPlan{Argv: []string{}}, nil
	}
	if !IsWindows(platformName) {
		return CommandPlan{Argv: args}, nil
	}
	resolved, problem := ResolveWindowsSh(args[0], exists)
	if problem != "" {
		return CommandPlan{Argv: args, Problem: problem}, nil
	}
	if resolved != "" {
		args[0] = resolved
	}
	base := strings.ToLower(lastPathComponent(args[0]))
	if (base != "cmd" && base != "cmd.exe") || len(args) < 3 ||
		(strings.ToLower(args[1]) != "/c" && strings.ToLower(args[1]) != "/k") {
		return CommandPlan{Argv: args}, nil
	}

	tail := args[2:]
	text := strings.Join(tail, " ")
	if operator := FindShellOperator(text); operator != "" {
		return CommandPlan{Argv: args, Problem: OperatorProblem(operator)}, nil
	}
	tokens := tail
	if len(tail) == 1 {
		parsed, err := SplitCommandLine(tail[0], platformName)
		if err != nil {
			return CommandPlan{Argv: args}, err
		}
		tokens = MergeExistingPath(parsed, exists)
	}
	if len(tokens) == 0 {
		return CommandPlan{Argv: args}, nil
	}
	head := tokens[0]
	headName := strings.ToLower(lastPathComponent(head))
	if cmdBuiltins[headName] || strings.ToLower(pySuffix(head)) != ".exe" {
		return CommandPlan{Argv: append([]string{args[0], args[1]}, tokens...),
			Note: "保留了 cmd 包装（内置命令或脚本）"}, nil
	}
	return CommandPlan{Argv: tokens, Note: "去掉了多余的 `cmd /c` 包装（直接跑 exe 更可靠）"}, nil
}

func ResolveWindowsSh(name string, exists func(string) bool) (string, string) {
	base := strings.ToLower(lastPathComponent(name))
	if base != "sh" && base != "sh.exe" {
		return "", ""
	}
	if strings.ContainsAny(name, `\/`) && exists != nil && exists(name) {
		return "", ""
	}
	candidates := []string{}
	for _, key := range []string{"DEPLOYFIX_GIT_USR_BIN", "DEPLOYFIX_GIT_BIN"} {
		if root := os.Getenv(key); root != "" {
			candidates = append(candidates, windowsPathJoin(root, "sh.exe"))
		}
	}
	for _, key := range []string{"USR_BIN", "GIT_USR_BIN"} {
		if root := os.Getenv(key); root != "" {
			candidates = append(candidates, windowsPathJoin(root, "sh.exe"))
		}
	}
	for _, key := range []string{"ProgramFiles", "ProgramFiles(x86)"} {
		if root := os.Getenv(key); root != "" {
			candidates = append(candidates,
				windowsPathJoin(root, "Git", "usr", "bin", "sh.exe"),
				windowsPathJoin(root, "Git", "bin", "sh.exe"))
		}
	}
	if root := os.Getenv("LOCALAPPDATA"); root != "" {
		candidates = append(candidates,
			windowsPathJoin(root, "Programs", "Git", "usr", "bin", "sh.exe"),
			windowsPathJoin(root, "Programs", "Git", "bin", "sh.exe"))
	}
	for _, candidate := range candidates {
		if exists != nil && exists(candidate) {
			return candidate, ""
		}
	}
	return "", "Windows 上找不到 sh.exe；请安装 Git for Windows，或改为本机 sh.exe 的绝对路径"
}

// windowsPathJoin builds a Windows path even when PlanCommand is invoked with
// an explicit win32 target on a non-Windows host (golden replay and tests).
func windowsPathJoin(base string, parts ...string) string {
	base = strings.TrimRight(base, `\\/`)
	for _, part := range parts {
		part = strings.Trim(part, `\\/`)
		if part == "" {
			continue
		}
		if base == "" {
			base = part
			continue
		}
		base += `\` + part
	}
	return base
}

func hasSuffixFold(text string, suffixes []string) bool {
	low := strings.ToLower(text)
	for _, suffix := range suffixes {
		if strings.HasSuffix(low, suffix) {
			return true
		}
	}
	return false
}
