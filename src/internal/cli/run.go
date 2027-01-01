package cli

import (
	"encoding/json"
	"math"
	"strconv"
	"strings"

	"deployfix/src/internal/doctor"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/pytext"
	"deployfix/src/internal/setupwizard"
)

// runCommand 按命令路径分派。`values` 是解析出来的参数（叶子才有）。
func runCommand(deps Deps, node *treeNode, path []string, values map[string][]string) int {
	command := strings.Join(path, " ")
	if implementedCommands[command] {
		deps.Require()
	}
	switch command {
	case "version":
		return commandVersion(deps)
	case "status":
		return commandStatus(deps, values)
	case "templates":
		return commandTemplates(deps, values)
	case "tools list":
		return commandToolsList(deps)
	case "remote list":
		return commandRemoteList(deps, values)
	case "config list":
		return commandConfigList(deps, values)
	case "config get":
		return commandConfigGet(deps, values)
	case "config set":
		return commandConfigSet(deps, values)
	case "engine start":
		return commandEngineStart(deps, values)
	case "engine stop":
		return commandEngineStop(deps, values)
	case "engine status":
		return commandEngineStatus(deps)
	case "engine serve":
		return commandEngineServe(deps, values)
	case "pick-folder":
		return commandPickFolder(deps, values)
	case "setup":
		return commandSetup(deps, values)
	case "doctor":
		return commandDoctor(deps)
	// ── 第十一批 · H 轨（判据层已迁完、只差命令体的 26 条）────────────────────────
	case "init":
		return commandInit(deps, values)
	case "config":
		return commandConfig(deps, values)
	case "check":
		return commandCheck(deps, values)
	case "eval run":
		return commandEvalRun(deps, values)
	case "gc":
		return commandGC(deps, values)
	case "diag":
		return commandDiag(deps, values)
	case "selfcheck":
		return commandSelfcheck(deps, values)
	case "tools install":
		return commandToolsInstall(deps, values)
	case "tools remove":
		return commandToolsRemove(deps, values)
	case "deps up":
		return commandDepsUp(deps, values)
	case "deps down":
		return commandDepsDown(deps, values)
	case "kb search":
		return commandKBSearch(deps, values)
	case "kb case":
		return commandKBCase(deps, values)
	case "kb review":
		return commandKBReview(deps, values)
	case "kb vote":
		return commandKBVote(deps, values)
	case "kb drop":
		return commandKBDrop(deps, values)
	case "kb reindex":
		return commandKBReindex(deps, values)
	case "kb sync":
		return commandKBSync(deps, values)
	case "kb backfill-comments":
		return commandKBBackfillComments(deps, values)
	case "agent":
		return commandAgent(deps, values)
	case "web":
		return commandWeb(deps, values)
	case "service plan":
		return commandServicePlan(deps, values)
	case "service install":
		return commandServiceInstall(deps, values)
	case "service uninstall":
		return commandServiceUninstall(deps, values)
	case "service status":
		return commandServiceStatus(deps, values)
	case "remote add":
		return commandRemoteAdd(deps, values)
	case "remote remove":
		return commandRemoteRemove(deps, values)
	case "remote probe":
		return commandRemoteProbe(deps, values)
	case "remote capabilities":
		return commandRemoteCapabilities(deps, values)
	case "remote secret":
		return commandRemoteSecret(deps, values)
	case "remote doctor":
		return commandRemoteDoctor(deps, values)
	case "remote deploy":
		return commandRemoteDeploy(deps, values)
	case "report":
		return commandReport(deps, values)
	case "replay":
		return commandReplay(deps, values)
	case "rollback":
		return commandRollback(deps, values)
	// ── 第十二批 · S2 轨（把 CLI 剩下的命令体接完）────────────────────────────────
	case "diagnose":
		return commandDiagnose(deps, values)
	case "up":
		return commandUp(deps, values)
	case "resume":
		return commandResume(deps, values)
	// ── 第十三批 · S3 轨（CLI 最后一条命令体：`ask`）────────────────────────────
	case "ask":
		return commandAsk(deps, values)
	case "client":
		return commandClient(deps, values)
	case "update":
		return commandUpdate(deps, values)
	case "install-client":
		return commandInstallClient(deps, values)
	case "uninstall-client":
		return commandUninstallClient(deps, values)
	}
	if module, what, found := notMigratedFor(command); found {
		return writeNotMigrated(deps, command, module, what)
	}
	// 覆盖账本测试（`TestEveryCommandIsImplementedOrRegistered`）保证到不了这里：
	// 命令树的每一条要么在本 switch 里，要么在 notMigrated 表里。
	return writeNotMigrated(deps, command, "（未登记）",
		"这条命令既没有实现、也没有登记 —— 这是缺陷，请补 `notMigrated` 表")
}

// commandVersion `cli/main.py::version`（2574）：`妙手（DeployFix）v{__version__}`。
func commandVersion(deps Deps) int {
	writeConsole(deps, "妙手（DeployFix）v"+deps.Version+"\n")
	return ExitOK
}

func commandSetup(deps Deps, values map[string][]string) int {
	appCfg, err := deps.LoadConfig()
	if err != nil {
		writeConsole(deps, err.Error()+"\n")
		return ExitBusiness
	}
	asJSON := flagValue(values, "json_out")
	yes := flagValue(values, "yes")
	tty := deps.SetupInteractive != nil && deps.SetupInteractive()
	interactive := !yes && tty && !asJSON
	if !yes && !tty && !asJSON {
		writeConsole(deps, "未检测到交互终端：以只读模式运行（不写配置、不装东西）\n")
	}

	options := setupwizard.RunSetupOptions{
		Config:          appCfg,
		Interactive:     interactive,
		WithSelfcheck:   !flagValue(values, "no_selfcheck"),
		BackendOverride: firstValue(values, "backend"),
	}
	if !asJSON {
		// `console.print(f"[dim]{m}[/dim]")` 的对位（非 tty 下 rich 本来就把样式剥掉）。
		options.Say = func(message string) { writeConsole(deps, message+"\n") }
	}
	if interactive {
		// `typer.prompt(prompt, default="", show_default=False)` 的对位；
		// EOF / 非交互一律回空串（由 `Deps.SetupPrompt` 那一层的原语保证）。
		options.Ask = func(prompt string) string { return deps.SetupPrompt(prompt, deps.Stdout) }
	}

	result, err := deps.SetupRun(options)
	if err != nil {
		writeConsole(deps, err.Error()+"\n")
		return ExitBusiness
	}
	if asJSON {
		text, err := pyjson.Indent(result.ToObject(), "  ")
		if err != nil {
			writeConsole(deps, err.Error()+"\n")
			return ExitBusiness
		}
		writeText(deps.Stdout, text+"\n")
		return ExitOK
	}

	panel := RichPanel{
		Title:   "妙手（DeployFix）开箱向导",
		Body:    []string{"v" + deps.Version + "｜" + result.ConfigPath},
		Padding: [2]int{1, 1},
	}
	writeLines(deps.Stdout, RenderPanel(panel, deps.width()))

	icons := map[string]string{"ok": "✔", "warn": "⚠", "block": "✖", "skipped": "·"}
	for index, step := range result.Steps {
		icon := icons[step.Status]
		if icon == "" {
			icon = "·"
		}
		writeConsole(deps, icon+" "+pyStr(int64(index+1))+". "+step.Title+" — "+step.Detail+"\n")
		for _, action := range step.Actions {
			writeConsole(deps, "      → "+action+"\n")
		}
	}
	if result.Blocked() {
		writeConsole(deps, "\n存在阻断项：按上面的动作补齐后重跑 deployfix setup\n")
		return ExitBusiness
	}
	writeConsole(deps, "\n✓ 可以开始用了：deployfix ask \"把 /path/to/project 部署起来\"\n")
	return ExitOK
}

func commandStatus(deps Deps, values map[string][]string) int {
	limit := intValue(values, "limit", 10)
	state := ""
	if items := values["state"]; len(items) > 0 {
		state = items[len(items)-1]
	}
	rows, err := deps.Sessions(limit)
	if err != nil {
		writeConsole(deps, err.Error()+"\n")
		return ExitBusiness
	}
	if state != "" {
		filtered := make([]any, 0, len(rows))
		for _, row := range rows {
			if pyStr(rowGet(row, "state")) == state {
				filtered = append(filtered, row)
			}
		}
		rows = filtered
		if len(rows) == 0 {
			writeConsole(deps, "无 "+state+" 状态的会话（最近 "+
				pyStr(int64(limit))+" 条内）\n")
			return ExitOK
		}
	}
	if len(rows) == 0 {
		writeConsole(deps, "暂无会话。运行 `deployfix diagnose <path>` 开始第一次诊断。\n")
		return ExitOK
	}
	table := RichTable{
		Title:      "最近会话",
		Box:        "HEAVY_HEAD",
		ShowHeader: true,
		Padding:    [2]int{1, 1},
		PadEdge:    true,
		Columns: []RichColumn{
			{Header: "id"}, {Header: "state"}, {Header: "deploy_method"},
			{Header: "iter"}, {Header: "耗时"}, {Header: "tokens"},
		},
	}
	for _, row := range rows {
		table.Rows = append(table.Rows, []string{
			pyStrOr(rowGet(row, "id"), "—"),
			pyStrOr(rowGet(row, "state"), "—"),
			pyStrOr(rowGet(row, "deploy_method"), "—"),
			pyStrOr(rowGet(row, "iteration"), "—"),
			durationText(rowGet(row, "created_at"), rowGet(row, "updated_at")),
			tokensText(rowGet(row, "tokens")),
		})
	}
	writeLines(deps.Stdout, RenderTable(table, deps.width()))
	return ExitOK
}

// commandTemplates `cli/main.py::templates`（314）。
func commandTemplates(deps Deps, values map[string][]string) int {
	rows, err := deps.Templates()
	if err != nil {
		writeConsole(deps, err.Error()+"\n")
		return ExitBusiness
	}
	total := len(rows)

	needle := ""
	if items := values["search"]; len(items) > 0 {
		needle = strings.ToLower(strings.TrimSpace(items[len(items)-1]))
	}
	category := ""
	if items := values["category"]; len(items) > 0 {
		category = strings.ToLower(strings.TrimSpace(items[len(items)-1]))
	}
	filtered := make([]any, 0, len(rows))
	for _, row := range rows {
		if needle != "" {
			haystack := strings.ToLower(pyStr(rowGet(row, "key"))) + "\x00" +
				strings.ToLower(pyStr(rowGet(row, "title"))) + "\x00" +
				strings.ToLower(pyStr(rowGet(row, "description")))
			for _, alias := range asList(rowGet(row, "aliases")) {
				haystack += "\x00" + strings.ToLower(pyStr(alias))
			}
			if !strings.Contains(haystack, needle) {
				continue
			}
		}
		if category != "" && strings.ToLower(pyStr(rowGet(row, "category"))) != category {
			continue
		}
		filtered = append(filtered, row)
	}

	if flagValue(values, "as_json") {
		text, err := pyjson.Indent(anyListToPy(filtered), "  ")
		if err != nil {
			writeConsole(deps, err.Error()+"\n")
			return ExitBusiness
		}
		writeText(deps.Stdout, text+"\n")
		return ExitOK
	}
	if len(filtered) == 0 {
		writeConsole(deps, "没有匹配的组件模板（deployfix templates 可看全部）\n")
		return ExitOK
	}
	table := RichTable{
		Title:      "内置组件模板（" + pyStr(int64(len(filtered))) + "/" + pyStr(int64(total)) + "）",
		Box:        "HEAVY_HEAD",
		Padding:    [2]int{1, 1},
		PadEdge:    true,
		ShowHeader: true,
		Columns: []RichColumn{
			{Header: "key", Overflow: "fold"},
			{Header: "名称", Overflow: "fold"},
			{Header: "分类", Overflow: "fold"},
			{Header: "别名", Overflow: "fold"},
			{Header: "默认端口", Overflow: "fold"},
			{Header: "镜像", Overflow: "fold"},
		},
	}
	for _, row := range filtered {
		aliases := joinAny(asList(rowGet(row, "aliases")), "、")
		if aliases == "" {
			aliases = "—"
		}
		images := joinAny(asList(rowGet(row, "images")), " · ")
		if images == "" {
			images = "—"
		}
		table.Rows = append(table.Rows, []string{
			pyStr(rowGet(row, "key")),
			pyStr(rowGet(row, "title")),
			pyStr(rowGet(row, "category")),
			aliases,
			pyStrOr(rowGet(row, "port"), "—"),
			images,
		})
	}
	writeLines(deps.Stdout, RenderTable(table, deps.width()))
	writeConsole(deps, "用法：deployfix ask \"<自然语言>\" --template <key>（或用 --project 指定已有项目）\n")
	return ExitOK
}

// commandToolsList `cli/main.py::tools_list`（1453）。
func commandToolsList(deps Deps) int {
	config, err := deps.LoadConfig()
	if err != nil {
		writeConsole(deps, err.Error()+"\n")
		return ExitBusiness
	}
	rows, err := deps.ToolList(config)
	if err != nil {
		writeConsole(deps, err.Error()+"\n")
		return ExitBusiness
	}
	table := RichTable{
		Title:      "工具链（用户级目录 " + deps.ToolsDir(config) + "）",
		Box:        "HEAVY_HEAD",
		Padding:    [2]int{1, 1},
		PadEdge:    true,
		ShowHeader: true,
		Columns: []RichColumn{
			{Header: "key"}, {Header: "工具"}, {Header: "本机"},
			{Header: "用户级安装"}, {Header: "shim"}, {Header: "容器兜底"},
		},
	}
	for _, row := range rows {
		key := pyStr(rowGet(row, "key"))
		image := "—"
		if value, found := deps.ToolImage(key); found && value != "" {
			image = value
		}
		table.Rows = append(table.Rows, []string{
			key,
			pyStr(rowGet(row, "title")),
			pyStrOr(rowGet(row, "host"), "—"),
			pyStrOr(rowGet(row, "installed"), "—"),
			pyStrOr(rowGet(row, "shim"), "—"),
			image,
		})
	}
	writeLines(deps.Stdout, RenderTable(table, deps.width()))
	writeConsole(deps, "对齐优先级：项目自带 wrapper → 本机 → 用户级安装 → 容器兜底\n")
	return ExitOK
}

func commandRemoteList(deps Deps, values map[string][]string) int {
	rows, err := deps.ListRemotes()
	if err != nil {
		writeConsole(deps, "✗ "+err.Error()+"\n")
		return ExitBusiness
	}
	if flagValue(values, "as_json") {
		text, err := pyjson.Indent(anyListToPy(rows), "  ")
		if err != nil {
			writeConsole(deps, err.Error()+"\n")
			return ExitBusiness
		}
		writeText(deps.Stdout, text+"\n")
		return ExitOK
	}
	if len(rows) == 0 {
		writeConsole(deps,
			"还没有登记任何远程目标：`deployfix remote add deploy@host --name prod`\n")
		return ExitOK
	}
	table := RichTable{
		Title:      "远程目标",
		Box:        "HEAVY_HEAD",
		Padding:    [2]int{1, 1},
		PadEdge:    true,
		ShowHeader: true,
		Columns: []RichColumn{
			{Header: "连接名"}, {Header: "目标"}, {Header: "凭据"},
			{Header: "远端根"}, {Header: "上次可达"}, {Header: "标签"},
		},
	}
	for _, row := range rows {
		reachable := "未体检"
		if probe := rowGet(row, "last_probe"); probe != nil {
			if truthy(rowGet(probe, "reachable")) {
				reachable = "✓"
			} else {
				reachable = "×"
			}
		}
		user := pyStr(rowGet(row, "user"))
		target := ""
		if user != "" {
			target = user + "@"
		}
		target += pyStr(rowGet(row, "host")) + ":" + pyStr(rowGet(row, "port"))
		table.Rows = append(table.Rows, []string{
			pyStr(rowGet(row, "name")),
			target,
			pyStr(rowGet(row, "credential_kind")),
			pyStr(rowGet(row, "root")),
			reachable,
			joinAny(asList(rowGet(row, "tags")), "、"),
		})
	}
	writeLines(deps.Stdout, RenderTable(table, deps.width()))
	return ExitOK
}

// commandConfigList `cli/main.py::config_list`（2481）。
func commandConfigList(deps Deps, values map[string][]string) int {
	snap := deps.SettingsSnapshot()
	if flagValue(values, "json_out") {
		text, err := pyjson.Indent(anyMapToPy(snap), "  ")
		if err != nil {
			writeConsole(deps, err.Error()+"\n")
			return ExitBusiness
		}
		writeText(deps.Stdout, text+"\n")
		return ExitOK
	}
	writeConsole(deps, "配置文件："+pyStr(snap["config_path"])+"\n")
	for _, rawGroup := range asList(snap["groups"]) {
		table := RichTable{
			Title:      pyStr(rowGet(rawGroup, "title")),
			Caption:    pyStr(rowGet(rawGroup, "hint")),
			Box:        "HEAVY_HEAD",
			Padding:    [2]int{1, 1},
			PadEdge:    true,
			ShowHeader: true,
			Columns: []RichColumn{
				{Header: "设置项", Overflow: "fold"},
				{Header: "当前值", Overflow: "fold"},
				{Header: "默认值", Overflow: "fold"},
				{Header: "来源", Overflow: "fold"},
				{Header: "生效", Overflow: "fold"},
			},
		}
		for _, item := range asList(rowGet(rawGroup, "items")) {
			value := ""
			if pyStr(rowGet(item, "kind")) == "providers" {
				parts := []string{}
				for _, provider := range asList(rowGet(item, "value")) {
					part := pyStr(rowGet(provider, "name")) + ":" + pyStr(rowGet(provider, "model"))
					if truthy(rowGet(provider, "has_key")) {
						part += "（已配密钥）"
					}
					parts = append(parts, part)
				}
				value = strings.Join(parts, "、")
			} else {
				value = pyStr(rowGet(item, "value"))
			}
			source := "默认"
			if pyStr(rowGet(item, "source")) == "user" {
				source = "已改"
			}
			table.Rows = append(table.Rows, []string{
				pyStr(rowGet(item, "path")),
				pytext.TruncateRunes(value, 46),
				pytext.TruncateRunes(pyStr(rowGet(item, "default")), 22),
				source,
				pyStr(rowGet(item, "scope_text")),
			})
		}
		writeLines(deps.Stdout, RenderTable(table, deps.width()))
	}
	return ExitOK
}

func commandConfigGet(deps Deps, values map[string][]string) int {
	path := firstValue(values, "path")
	snap := deps.SettingsSnapshot()
	for _, group := range asList(snap["groups"]) {
		for _, item := range asList(rowGet(group, "items")) {
			if pyStr(rowGet(item, "path")) == path {
				text, err := pyjson.Indent(orderedItemPayload(item), "  ")
				if err != nil {
					writeConsole(deps, err.Error()+"\n")
					return ExitBusiness
				}
				writeText(deps.Stdout, text+"\n")
				return ExitOK
			}
		}
	}
	writeConsole(deps, "未知设置项："+path+"（可用项见 `deployfix config list`）\n")
	return ExitBusiness
}

var settingsItemKeys = []string{
	"path", "label", "kind", "hint", "scope", "scope_text", "source",
	"choices", "minimum", "maximum", "default", "value",
}

func orderedItemPayload(item any) *pyjson.Object {
	out := pyjson.NewObject()
	for _, key := range settingsItemKeys {
		value, found := lookupKey(item, key)
		if !found {
			continue
		}
		out.Set(key, normalizeItemValue(key, value))
	}
	return out
}

func normalizeItemValue(key string, value any) any {
	if key != "minimum" && key != "maximum" {
		return value
	}
	number, ok := value.(float64)
	if !ok || number != math.Trunc(number) {
		return value
	}
	if number > math.MaxInt64 || number < math.MinInt64 {
		return value
	}
	return json.Number(strconv.FormatInt(int64(number), 10))
}

// commandConfigSet `cli/main.py::config_set`（2525）。
func commandConfigSet(deps Deps, values map[string][]string) int {
	pairs := values["pairs"]
	items := []any{}
	for _, pair := range pairs {
		index := strings.Index(pair, "=")
		if index < 0 {
			writeConsole(deps, "格式应为 path=value："+pair+"\n")
			return ExitBusiness
		}
		key := strings.TrimSpace(pair[:index])
		raw := pair[index+1:]
		var value any = raw
		if strings.HasSuffix(key, "providers") {
			parsed, err := pyjson.Decode([]byte(raw))
			if err != nil {
				writeConsole(deps, "providers 要用 JSON 列表："+err.Error()+"\n")
				return ExitBusiness
			}
			value = parsed
		}
		items = append(items, map[string]any{"path": key, "value": value})
	}
	result, err := deps.SettingsApply(items)
	if err != nil {
		writeConsole(deps, err.Error()+"\n")
		return ExitBusiness
	}
	changed := asList(result["changed"])
	if len(changed) == 0 {
		writeConsole(deps, "没有变化（值已经是这样）\n")
		return ExitOK
	}
	names := make([]string, 0, len(changed))
	for _, name := range changed {
		names = append(names, pyStr(name))
	}
	writeConsole(deps, "✓ 已更新 "+pyStr(int64(len(changed)))+" 项："+strings.Join(names, ", ")+"\n")
	writeConsole(deps, "配置："+pyStr(result["config_path"])+"｜备份："+pyStr(result["backup"])+"\n")
	for _, scope := range sortedKeys(result["scopes"]) {
		if scope == "" {
			continue
		}
		writeConsole(deps, scope+"："+joinAny(asList(lookupScopes(result["scopes"], scope)), ", ")+"\n")
	}
	return ExitOK
}

// ── 小工具（取值 / 真值 / 文本）──────────────────────────────────────────────

func writeLines(writer interface{ Write([]byte) (int, error) }, lines []string) {
	for _, line := range lines {
		writeText(writer, line+"\n")
	}
}

func flagValue(values map[string][]string, name string) bool {
	items, ok := values[name]
	if !ok || len(items) == 0 {
		return false
	}
	return items[len(items)-1] != ""
}

func flagValueDefault(values map[string][]string, name string, fallback bool) bool {
	items, ok := values[name]
	if !ok || len(items) == 0 {
		return fallback
	}
	return items[len(items)-1] != ""
}

func firstValue(values map[string][]string, name string) string {
	items := values[name]
	if len(items) == 0 {
		return ""
	}
	return items[0]
}

func sortedKeys(value any) []string {
	table, ok := value.(map[string][]string)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(table))
	for key := range table {
		out = append(out, key)
	}
	sortStrings(out)
	return out
}

func lookupScopes(value any, key string) any {
	if table, ok := value.(map[string][]string); ok {
		if items, found := table[key]; found {
			out := make([]any, 0, len(items))
			for _, item := range items {
				out = append(out, item)
			}
			return out
		}
	}
	return nil
}

// anyMapToPy 把 `map[string]any` 转成保序对象的形状（键序按 Python dict 的插入顺序不可考，
// 这里只在 `--json` 分支用；`config list` 的表格分支走的是显式列）。
func anyMapToPy(value map[string]any) any { return value }

func anyListToPy(items []any) any { return items }

func commandDoctor(deps Deps) int {
	result, err := deps.DoctorRun(doctor.CommandOptions{})
	if err != nil {
		writeConsole(deps, err.Error()+"\n")
		return ExitBusiness
	}
	for _, line := range result.Render() {
		writeConsole(deps, line+"\n")
	}
	if result.ExitCode != 0 {
		return ExitBusiness
	}
	return ExitOK
}
