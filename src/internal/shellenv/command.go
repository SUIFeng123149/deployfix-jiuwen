package shellenv

import (
	"os"
	"regexp"
	"strings"

	"deployfix/src/internal/pytext"
)

// 本文件对应 Python 侧的"命令串 → argv / argv 归一化"（v0.56.47：Windows 真机踩坑）。
//
// **真机现场**（三条会话各踩一次，见 docs/dev/roadmap.md v0.56.47 行）：
//
//   - 模型把整条命令行当**一个 argv 元素**交给 `cmd /c`：
//     `["cmd","/c","\"C:\\Program Files\\Java\\jdk-21\\bin\\java.exe\" -version"]`
//     而 `exec_command` **不走 shell**、直接 CreateProcess —— cmd 面对"带引号的整串"时不会按
//     模型期待的方式剥引号 → 报 `'"C:\...java.exe"' is not recognized`（exit 1）；
//   - 模型给 8.3 短路径时被 `shlex.split(..., posix=True)` 把反斜杠当转义吃掉：
//     `dir C:\PROGRA~1\Java\jdk-21\bin` → `['dir','C:PROGRA~1Javajdk-21bin']`，
//     真机上出现过一个**畸形命令还被后台执行**。
//
// 所以这里做三件事：① Windows 上按**非 POSIX** 规则切词；② 把 `cmd /c <整串>` 展开成能直接执行
// 的 argv（只在能保证正确时展开，内置命令/脚本 shim 仍保留 cmd）；③ 认不出来（含 shell 操作符 /
// 畸形路径）就**明确拒绝并给可行替代** —— 绝不静默当字面参数执行。

// cmdBuiltins 是 cmd.exe 的内置命令（argv 直接执行时它们只会被当**字面参数**）。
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

// shellOperators 是必须交给外壳才有意义的东西（argv 直接执行时它们只会被当**字面参数**）。
//
// **顺序是契约**：`find_shell_operator` 返回"在当前位置最先匹配上的那个"，
// 所以 `2>&1` 必须排在 `>` 前面（否则 `cmd /c foo 2>&1` 会报成 `>`）。
var shellOperators = []string{"2>&1", "1>&2", "&&", "||", ">>", ">", "<", "|", "&", "^"}

var mangledDriveRe = regexp.MustCompile(`^[A-Za-z]:[^\\/]*$`)

var execSuffixes = []string{".exe", ".cmd", ".bat", ".com", ".ps1", ".dll", ".jar"}

// SplitCommandLine 命令串 → argv。
//
// **Windows 上必须非 POSIX**：POSIX 规则会把 `C:\a\b` 的反斜杠当转义吃掉（真机出现过
// `C:PROGRA~1Javajdk-21binjava.exe` 这种畸形命令）。非 POSIX 模式会把成对引号留在 token 上，
// 所以再手工脱一层。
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
		// Python 用的是 `len(token) >= 2 and token[0] == token[-1]`：按**字符**判首尾。
		// 首尾都是 ASCII 引号，所以按 rune 判与按字节判在这里等价；但长度必须按字符
		// （一个 token 全是多字节字符时，按字节长度会误判）。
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

// FindShellOperator 命令串里**引号之外**的第一个 shell 操作符（没有则空串）。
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

// OperatorProblem 含 shell 操作符时的**可执行替代方案**（给模型看的，别只说"不支持"）。
func OperatorProblem(operator string) string {
	return "这条命令含 shell 操作符 " + pyRepr(operator) + "，而本工具**不经过 shell**" +
		"（直接 CreateProcess/execve）—— 操作符只会被当字面参数，于是「命令执行了但什么都没发生」。请改用：\n" +
		"  ① 拆成多次 exec_command（例：先 `cmd /c chcp 65001`，再单独跑目标程序）；\n" +
		"  ② 需要 `&&`/`set`/`>` 这类外壳语义时，**写一个 .cmd/.bat 脚本再执行它**" +
		"（例：`D:\\<项目>\\.deployfix\\run.cmd`，脚本里可以自由使用），" +
		"然后用 `cmd /c <脚本绝对路径>` 执行；\n" +
		"  ③ 只是要收输出：把命令用 `background=true` 起（输出自动落到会话日志）。"
}

// pyRepr 复刻 Python 的 `repr(str)`（规则与边界见 `internal/pytext.Repr`）。
func pyRepr(text string) string { return pytext.Repr(text) }

// FirstMangledPath 找出**像是被 shell 转义吃掉反斜杠**的路径 token（没有则空串）。
//
// 判据：`C:` 之后**一个分隔符都没有**，却带可执行后缀或 `~`（8.3 短名）。
// 例：`C:PROGRA~1Javajdk-21binjava.exe`（真机实录，还被后台执行了）。
// 正常的盘符相对路径 `C:temp` 不含后缀、也不会带 `~`，不会误报。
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

// MergeExistingPath 把**没加引号的带空格路径**还原（只在"拼出来的路径真的是个文件"时才做，绝不猜）。
//
// 真机形态（`s4180653e13` #21）：
//
//	cmd /c C:\Program Files\MySQL\MySQL Server 8.0\bin\mysql.exe -uroot -p123456 -e "SHOW DATABASES;"
//
// 未加引号的路径按空格一切就散架，cmd 只会去找 `C:\Program` → 必然失败。
// 这里从后往前试：前缀拼起来若是一个**真实存在的文件**，就当作那个程序 + 其余参数。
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

// OK 等价 Python 的 `CommandPlan.ok`（没有 problem 且有 argv 才算能跑）。
func (p CommandPlan) OK() bool { return p.Problem == "" && len(p.Argv) > 0 }

// PlanCommand 把"模型写的命令形态"归一化成**能直接执行**的 argv（或明确拒绝）。
//
// 只处理真机上真实出现过的形态：
//   - `["cmd","/c","<整串>"]`：含操作符 → 拒绝并给替代方案；不含 → 切词（并试着把被空格切散的
//     路径拼回去）；切出来的**内置命令**（dir/type/set…）保留 cmd 包装，**绝对路径 exe** 直接跑；
//   - `["cmd","/c",a,b,c]`（>1 个尾元素，无操作符）→ 原样（`cmd /c dir "C:\Program Files"` 本来就能跑）；
//   - 其它 → 原样。
//
// 第二个返回值对应 Python 侧从 `split_command_line` 抛出来的 `ValueError`（未闭合引号 /
// 结尾反斜杠）—— **不静默执行**是这一层的纪律，所以它必须是 error 而不是"某条 note"。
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
		// 内置命令 / 脚本 shim（.cmd/.bat）/ 无扩展名的名字（可能是 shim）→ 必须留着 cmd
		return CommandPlan{Argv: append([]string{args[0], args[1]}, tokens...),
			Note: "保留了 cmd 包装（内置命令或脚本）"}, nil
	}
	return CommandPlan{Argv: tokens, Note: "去掉了多余的 `cmd /c` 包装（直接跑 exe 更可靠）"}, nil
}

// ResolveWindowsSh maps the Unix shell name used by many deployment scripts to
// the sh.exe shipped with Git for Windows. Native Windows does not normally put
// sh on PATH, and treating it as an unknown system command blocks the workflow
// with a misleading T2 approval.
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
