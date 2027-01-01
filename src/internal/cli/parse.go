package cli

import (
	"strconv"
	"strings"
)

// usageFailure 是一条 click 风格的用法错误（退出码 2）。
type usageFailure struct {
	node    *treeNode
	path    []string
	message string
}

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

func writeNotMigrated(deps Deps, command, module, what string) int {
	err := &NotMigratedError{Command: command, Module: module, What: what}
	writeText(deps.Stderr, err.Error()+"\n")
	return ExitNotMigrated
}

func writeText(writer interface{ Write([]byte) (int, error) }, text string) {
	_, _ = writer.Write([]byte(text))
}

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

func stringValue(values map[string][]string, name string, fallback string) string {
	items, ok := values[name]
	if !ok || len(items) == 0 {
		return fallback
	}
	return items[len(items)-1]
}
