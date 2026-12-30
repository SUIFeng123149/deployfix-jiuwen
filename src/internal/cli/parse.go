package cli

import (
	"strconv"
	"strings"
)

// ── click 兼容的命令行解析 ────────────────────────────────────────────────────
//
// 这一层只做"把 argv 变成（命令路径 + 参数值）"这一件事，判据全部来自 `tree.go` 的
// click 规格（命令名 / flag / nargs / required 由参考实现导出，不是手抄）。
//
// 三处与 click 逐字对齐的形状（金标里有）：
//
//	未知命令      `No such command 'x'.`（+ `Did you mean 'y'?`）→ 退出码 2
//	缺必填参数    `Missing argument 'name'.`                     → 退出码 2
//	用法行        `Usage: <prog> <usage_suffix>` + `Try '<prog> --help' for help.`
//
// 错误走 **stderr**，成功输出走 **stdout** —— 金标把两条流分别冻住了。

// usageFailure 是一条 click 风格的用法错误（退出码 2）。
type usageFailure struct {
	node    *treeNode
	path    []string
	message string
}

// execute 是这一层的入口：走命令树 → 执行 → 返回退出码。
func execute(deps Deps, argv []string) int {
	node := commandTree
	path := []string{}
	rest := argv

	for {
		if len(node.Subs) > 0 {
			index := 0
			for index < len(rest) && isFlagToken(rest[index]) {
				token := rest[index]
				if isHelpToken(token) {
					writeHelp(deps, node, path)
					return ExitOK
				}
				if module, what, found := completionFlag(token); found {
					return writeNotMigrated(deps, strings.TrimPrefix(token, "--"),
						module, what)
				}
				if !declaresOption(node, token) {
					return writeUsageFailure(deps, usageFailure{node, path,
						"No such option: " + token})
				}
				index++
			}
			if index >= len(rest) {
				if node.NoArgsIsHelp {
					writeHelp(deps, node, path)
					return ExitOK
				}
				if node.InvokeWithoutCommand {
					// 组的 callback（`config` 那种 `invoke_without_command=True`）：
					// **选项是它的参数**，必须像叶子一样解析再交给命令体。
					//
					// ⚠ 这一处是第十一批 H 轨补的：原实现直接传 `nil`，于是
					// `deployfix config --all` 的 `--all` **静默消失**（命令体永远读不到它，
					// 而解析层已经"认过"这个选项了）—— 那是用户可见的行为错。
					values, failure := parseLeaf(node, rest)
					if failure != nil {
						failure.node, failure.path = node, path
						return writeUsageFailure(deps, *failure)
					}
					return runCommand(deps, node, path, values)
				}
				return writeUsageFailure(deps, usageFailure{node, path, "Missing command."})
			}
			name := rest[index]
			sub := findSub(node, name)
			if sub == nil {
				if len(path) == 1 && path[0] == "kb" && name == "backfill-comments" {
					return executeKBBackfillComments(deps, rest[index+1:])
				}
				return writeUsageFailure(deps, usageFailure{node, path,
					noSuchCommandMessage(node, name)})
			}
			node = sub
			path = append(path, name)
			rest = rest[index+1:]
			continue
		}

		// 叶子：`--help` 是 eager 的（位置无关）。
		if containsHelpToken(rest) {
			writeHelp(deps, node, path)
			return ExitOK
		}
		values, failure := parseLeaf(node, rest)
		if failure != nil {
			failure.node, failure.path = node, path
			return writeUsageFailure(deps, *failure)
		}
		return runCommand(deps, node, path, values)
	}
}

// executeKBBackfillComments parses the Go-only maintenance subcommand without
// mutating the frozen Python-derived command tree.
func executeKBBackfillComments(deps Deps, tokens []string) int {
	values := map[string][]string{}
	for index := 0; index < len(tokens); index++ {
		token := tokens[index]
		if isHelpToken(token) {
			writeText(deps.Stdout, "Usage: "+deps.ProgName+
				" kb backfill-comments [OPTIONS]\n\n"+
				"  --issue-url TEXT  exact canonical Issue URL already indexed\n"+
				"  --repo TEXT       restrict indexed Issues to owner/repo\n"+
				"  --limit INTEGER   maximum targets (default 10, max 50)\n"+
				"  --allow-new       import one missing Issue from an enabled source\n"+
				"  --apply           fetch and replace chunks (default: dry-run)\n"+
				"  --json            machine-readable report\n\n")
			return ExitOK
		}
		name, inline, hasInline := token, "", false
		if cut := strings.Index(token, "="); cut >= 0 {
			name, inline, hasInline = token[:cut], token[cut+1:], true
		}
		switch name {
		case "--apply", "--json", "--allow-new":
			if hasInline {
				return writeUsageFailure(deps, usageFailure{
					path:    []string{"kb", "backfill-comments"},
					message: "Option '" + name + "' does not take a value.",
				})
			}
			values[strings.TrimPrefix(name, "--")] = []string{"true"}
		case "--issue-url", "--repo", "--limit":
			if hasInline {
				values[strings.TrimPrefix(name, "--")] = []string{inline}
				continue
			}
			if index+1 >= len(tokens) || isFlagToken(tokens[index+1]) {
				return writeUsageFailure(deps, usageFailure{
					path:    []string{"kb", "backfill-comments"},
					message: "Option '" + name + "' requires an argument.",
				})
			}
			index++
			values[strings.TrimPrefix(name, "--")] = []string{tokens[index]}
		default:
			return writeUsageFailure(deps, usageFailure{
				path:    []string{"kb", "backfill-comments"},
				message: "No such option: " + name,
			})
		}
	}
	deps.Require()
	return commandKBBackfillComments(deps, values)
}

// isFlagToken 判断一个 token 是不是选项（`-` 单独出现算位置参数，click 同口径）。
func isFlagToken(token string) bool {
	return len(token) > 1 && token[0] == '-'
}

func isHelpToken(token string) bool { return token == "--help" }

func containsHelpToken(tokens []string) bool {
	for _, token := range tokens {
		if isHelpToken(token) {
			return true
		}
	}
	return false
}

// completionFlag 是 typer 给根命令加的两个补全开关（它们会**改用户的 shell 配置**）。
//
// 本轮**未迁移**：Go 版不写用户的 shell rc —— 与"提权/改 shell 这类动作要显式"同一条纪律。
func completionFlag(token string) (module string, what string, found bool) {
	switch token {
	case "--install-completion", "--show-completion":
		return "click 的 shell completion（`--install-completion`）",
			"往用户的 shell 配置里写补全脚本（Go 版不代写）", true
	}
	return "", "", false
}

// declaresOption 这个选项在当前节点声明过吗（`--x` 与 `--x=value` 都算）。
func declaresOption(node *treeNode, token string) bool {
	name := token
	if index := strings.Index(name, "="); index >= 0 {
		name = name[:index]
	}
	for _, param := range node.Params {
		if param.Kind != "option" {
			continue
		}
		for _, opt := range splitOpts(param.LongOpts) {
			if opt == name {
				return true
			}
		}
		for _, opt := range splitOpts(param.ShortOpts) {
			if opt == name {
				return true
			}
		}
		for _, opt := range splitOpts(param.NegLongOpts) {
			if opt == name {
				return true
			}
		}
	}
	return false
}

// splitOpts 拆 tree.go 里记的 `",".join(...)` 形状（空串 → 空表）。
func splitOpts(text string) []string {
	if text == "" {
		return nil
	}
	return strings.Split(text, ",")
}

func findSub(node *treeNode, name string) *treeNode {
	for _, sub := range node.Subs {
		if sub.Name == name {
			return sub
		}
	}
	return nil
}

// noSuchCommandMessage 复刻 click 8.4 的 `NoSuchCommand`：
// 消息后接 `Did you mean 'x'?`（唯一候选）或 `(Did you mean one of: 'x', 'y'?)`。
//
// 候选来自 `difflib.get_close_matches(name, possibilities)`（n=3、cutoff=0.6），
// `possibilities` 是**该层全部子命令名**（含 hidden —— click 把 hidden 也注册进 commands）。
func noSuchCommandMessage(node *treeNode, name string) string {
	message := "No such command '" + name + "'."
	possibilities := make([]string, 0, len(node.Subs))
	for _, sub := range node.Subs {
		possibilities = append(possibilities, sub.Name)
	}
	matches := getCloseMatches(name, possibilities)
	if len(matches) == 0 {
		return message
	}
	sorted := append([]string(nil), matches...)
	sortStrings(sorted)
	quoted := make([]string, 0, len(sorted))
	for _, item := range sorted {
		quoted = append(quoted, "'"+item+"'")
	}
	joined := strings.Join(quoted, ", ")
	if len(sorted) == 1 {
		return message + " Did you mean " + joined + "?"
	}
	return message + " (Did you mean one of: " + joined + "?)"
}

// parseLeaf 解析一个叶子命令的 token 序列。
//
// 只做金标覆盖到的那几件事：布尔开关、`--k=v` / `--k v`、位置参数按声明顺序分配
// （`nargs=-1` 吃剩下的全部）、必填参数缺失 → `Missing argument '<name>'.`。
func parseLeaf(node *treeNode, tokens []string) (map[string][]string, *usageFailure) {
	values := map[string][]string{}
	positional := []string{}
	for index := 0; index < len(tokens); index++ {
		token := tokens[index]
		if !isFlagToken(token) {
			positional = append(positional, token)
			continue
		}
		name, inline := token, ""
		hasInline := false
		if cut := strings.Index(token, "="); cut >= 0 {
			name, inline = token[:cut], token[cut+1:]
			hasInline = true
		}
		param, found := lookupOption(node, name)
		if !found {
			if node.Name == "sync" {
				if name == "--source" {
					if _, seen := values["source-extension"]; seen {
						return nil, &usageFailure{message: "Option '--source' given more than once."}
					}
					if hasInline {
						values["source-extension"] = []string{inline}
						continue
					}
					if index+1 >= len(tokens) || isFlagToken(tokens[index+1]) {
						return nil, &usageFailure{message: "Option '--source' requires an argument."}
					}
					index++
					values["source-extension"] = []string{tokens[index]}
					continue
				}
			}
			return nil, &usageFailure{message: "No such option: " + name}
		}
		if param.IsFlag || param.Count {
			// click 的**取反拼法**（`--fix/--no-fix`、`--local/--no-local`）落成 False：
			// 这里记一个**空串**（`flagValue` 的口径就是"非空 = 真"），
			// 与 `values[name]` 缺席（= 没给这个开关）在语义上等价 —— click 那边同样如此
			// （默认值就是 False，取反拼法给的结果也是 False）。
			//
			// ⚠ 这一处是第十一批 H 轨补的：原实现把 `--no-fix` 也记成 `"true"`，
			// 于是 `deployfix selfcheck --no-fix` 会**反向**关掉用户的 `--no-fix`
			// （命令体读到的 fix 为真）—— 那是用户可见的行为错，不是"少一个分支"。
			if isNegatedOption(param, name) {
				values[param.Name] = append(values[param.Name], "")
				continue
			}
			values[param.Name] = append(values[param.Name], "true")
			continue
		}
		if hasInline {
			values[param.Name] = append(values[param.Name], inline)
			continue
		}
		if index+1 >= len(tokens) {
			return nil, &usageFailure{message: "Option '" + name + "' requires an argument."}
		}
		index++
		values[param.Name] = append(values[param.Name], tokens[index])
	}

	cursor := 0
	for _, param := range node.Params {
		if param.Kind != "argument" {
			continue
		}
		if param.Nargs < 0 {
			if cursor < len(positional) {
				values[param.Name] = append(values[param.Name], positional[cursor:]...)
				cursor = len(positional)
			}
			continue
		}
		want := param.Nargs
		if want < 1 {
			want = 1
		}
		for taken := 0; taken < want && cursor < len(positional); taken++ {
			values[param.Name] = append(values[param.Name], positional[cursor])
			cursor++
		}
	}
	for _, param := range node.Params {
		if param.Kind != "argument" || !param.Required {
			continue
		}
		if len(values[param.Name]) == 0 {
			name := param.ArgName
			if name == "" {
				name = param.Name
			}
			return nil, &usageFailure{message: "Missing argument '" + name + "'."}
		}
	}
	if cursor < len(positional) {
		return nil, &usageFailure{message: "Got unexpected extra argument (" +
			strings.Join(positional[cursor:], " ") + ")"}
	}
	return values, nil
}

// isNegatedOption 判断这次命中的是不是**取反拼法**（`--no-x` / NegShortOpts）。
//
// 它只对**布尔开关**有意义（`--fix/--no-fix` 这种二态开关）；普通选项不走这条路。
func isNegatedOption(param treeParam, given string) bool {
	for _, opt := range splitOpts(param.NegLongOpts) {
		if opt == given {
			return true
		}
	}
	for _, opt := range splitOpts(param.NegShortOpts) {
		if opt == given {
			return true
		}
	}
	return false
}

func lookupOption(node *treeNode, name string) (treeParam, bool) {
	for _, param := range node.Params {
		if param.Kind != "option" {
			continue
		}
		for _, candidate := range append(append(splitOpts(param.LongOpts), splitOpts(param.ShortOpts)...),
			splitOpts(param.NegLongOpts)...) {
			if candidate == name {
				return param, true
			}
		}
	}
	return treeParam{}, false
}

// ── 输出 ─────────────────────────────────────────────────────────────────────

// writeHelp 打印 `--help`：rich 渲染的行 + click `echo(ctx.get_help())` 多出来的那个空行。
func writeHelp(deps Deps, node *treeNode, path []string) {
	for _, line := range helpLines(deps, node, path) {
		writeText(deps.Stdout, line+"\n")
	}
	writeText(deps.Stdout, "\n")
}

// writeUsageFailure 打印一条用法错误（**stderr**，退出码 2）。
func writeUsageFailure(deps Deps, failure usageFailure) int {
	progPath := deps.ProgName
	if len(failure.path) > 0 {
		progPath += " " + strings.Join(failure.path, " ")
	}
	usage := "Usage: " + progPath
	if failure.node != nil && failure.node.UsageSuffix != "" {
		usage += " " + failure.node.UsageSuffix
	}
	writeText(deps.Stderr, usage+"\n")
	writeText(deps.Stderr, "Try '"+progPath+" --help' for help.\n")
	for _, line := range renderErrorPanel(deps, failure.message) {
		writeText(deps.Stderr, line+"\n")
	}
	return ExitUsage
}

// writeNotMigrated 打印一条"这一步没做"（**stderr**，退出码 3）。
func writeNotMigrated(deps Deps, command, module, what string) int {
	err := &NotMigratedError{Command: command, Module: module, What: what}
	writeText(deps.Stderr, err.Error()+"\n")
	return ExitNotMigrated
}

func writeText(writer interface{ Write([]byte) (int, error) }, text string) {
	_, _ = writer.Write([]byte(text))
}

// intValue 读一个选项的整数值（缺省 → fallback）；解析不了也回落（click 会在参数层报错，
// 本层不重复那道判据）。
func intValue(values map[string][]string, name string, fallback int) int {
	items, ok := values[name]
	if !ok || len(items) == 0 {
		return fallback
	}
	parsed, err := strconv.Atoi(strings.TrimSpace(items[len(items)-1]))
	if err != nil {
		return fallback
	}
	return parsed
}

// stringValue 读一个选项的**字符串**值（不给 → fallback = click 的默认值）。
//
// 为什么必须有它（而不是一律 `firstValue`）：参考实现里 `typer.Option("bringup", "--mission")`
// 这类**带默认值的选项**在不给时是那个默认值，而 `firstValue` 回空串 ⇒ `remote deploy`
// 会变成 `mission=""`（`auto_deploy=bool("")` = 假），**默认档整条行为都不一样**。
// 与 `flagValueDefault`（默认 True 的布尔开关）同一族。
func stringValue(values map[string][]string, name string, fallback string) string {
	items, ok := values[name]
	if !ok || len(items) == 0 {
		return fallback
	}
	return items[len(items)-1]
}
