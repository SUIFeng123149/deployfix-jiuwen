package cli

import (
	"path/filepath"
	"slices"
	"strings"

	"deployfix/src/internal/intake"
	"deployfix/src/internal/pytext"
	"deployfix/src/internal/secrets"
)

// ── `ask`：自然语言入口（第十三批 · S3 轨）────────────────────────────────────
//
// # 参考实现的哪几段 → 本层的哪个函数（**逐段对位**）
//
//	`cli/main.py::ask`             746–804  → commandAsk
//	`_resolve_location`            413–415  → askResolveLocation
//	`_looks_like_project`          418–420  → `Deps.LooksLikeProject`（转发）
//	`_prompt_project_path`         423–437  → askPromptProjectPath      ← **对话框 ①**
//	`_ask_existing_dir`            440–464  → askExistingDir
//	`_prompt_text`                 467–473  → askPromptText（②③④ 共用的读行底座）
//	`_ask_params`                  476–524  → askParams                  ← **对话框 ②**
//	`_print_scaffold`              527–542  → printScaffold
//	`_confirm_scaffold`            545–556  → askConfirmScaffold         ← **对话框 ③**
//	`_choose_template`             559–576  → askChooseTemplate
//	`_scaffold_flow`               579–678  → scaffoldFlow
//	`_ask_auto_deploy`             681–701  → askAutoDeploy              ← **对话框 ④**
//	`_run_preflight`               704–743  → runPreflight
//
// 三条意图分支落到**已迁好的**命令体上：`deploy` / `debug` → `runDiagnose`
//（`run_diagnose.go`，与 `up` / `diagnose` / `resume` **共用同一份**命令体），
// `preflight` → `runPreflight`（本文件）。意图判定 / 路径判定 / 环境需求这三块判据层
// 早已迁完（`internal/intake` + `internal/web/ask.go` 的 13 条分支），本层**一个字都不发明**。
//
// # 两块交互原语（本轨补出来的，`internal/secrets/readline.go`）
//
// 四段对话框都靠"**回车**（用默认值）"与"**EOF**（取消、立刻收场）"分开这件事活着。
// 本层**只用**这两块原语读输入，**不再**走 `Deps.SetupPrompt`（那一口的契约是
// "EOF / 非交互 → 空串"，两档同形 ⇒ 在管道 / CI 里 `_scaffold_flow` 的
// `while True` 会把 EOF 当成"再问一次"**死循环**）。
//
// # 三处**有意差异**（逐条在 docs §13.42，不是"顺手优化"）
//
//  1. **密值那一档真的关回显**：参考实现的 `_ask_params` 密值分支写的是
//     `console.input(f"  {prompt} > ")` —— Rich 的 `Console.input(password=…)`
//     **默认 `False`**，也就是说它**并没有真的关回显**（只是提示语写着"输入不回显"）。
//     本层按提示语的语义真关（POSIX termios / Windows `SetConsoleMode`）。
//  2. **非交互终端（管道 / CI）**：`ReadLineEOF` 在"这一步要问到真人"时对非 TTY
//     **一个字节都不读**，回 `LineNoTerminal` ⇒ 本层打一句
//     「没有交互终端（输入流不是 tty）…」并按参考实现那条"输入流关闭"的路收场（退出码 1）。
//     参考实现会去**读管道里的字节**。理由：赌"管道里也许有数据"赌输的形状，
//     正是在 CI 里挂住；脚本化输入有它自己的口（`--yes` / `--project` / `--template`）。
//  3. **生成期其它异常**：参考实现只捕 `FileExistsError`（其余带 traceback 崩）；
//     本层把 `generate_project` 的**任何** error 打成一行（"目录已存在且非空"那条
//     逐字还原成参考实现的红字）并回退出码 1 —— **同码不同形**。

// commandAsk `cli/main.py::ask`（746–804）：自然语言入口，四分支。
func commandAsk(deps Deps, values map[string][]string) int {
	natural := firstValue(values, "natural")
	project, projectGiven := optionGiven(values, "project")
	templateKey := stringValue(values, "template", "")
	yes := flagValue(values, "yes")
	noAuto := flagValue(values, "no_auto")
	deployDir := stringValue(values, "deploy_dir", "")
	port := stringValue(values, "port", "")
	deployMode := stringValue(values, "deploy_mode", "")

	// ① `decision = classify_intent(natural, config=load_config())`
	appConfig, err := deps.LoadConfig()
	if err != nil {
		writeConsole(deps, err.Error()+"\n")
		return ExitBusiness
	}
	decision := deps.ClassifyIntent(natural, appConfig)
	line := "意图判定：" + decision.Label() + "（" + decision.Confidence + "）"
	if decision.Location != nil && *decision.Location != "" {
		line += "｜项目：" + *decision.Location
	}
	writeConsole(deps, line+"\n")
	if decision.Degraded() {
		reason := decision.DegradeReason
		if reason == "" {
			reason = "模型不可用"
		}
		writeConsole(deps, "⚠ 意图判定已降级为关键词规则（"+reason+
			"）——结果可能不准，可用 --project / --template 明确指定\n")
	}
	if decision.Intent == "other" && !projectGiven {
		// 参考实现：`if decision.intent == "other" and project is None:` → 黄字 + 退出码 1。
		writeConsole(deps, "这句话看不出是部署还是排障诉求；请说清目标，或用 "+
			"`deployfix ask \"...\" --project <路径>` 直接指定项目。\n")
		return ExitBusiness
	}

	// ② 路径判定：显式 `--project` > 自然语言提取；提取到但不是有效项目 → 按"新建工程"。
	location := askResolveLocation(decision.Location, project, projectGiven)
	if location != "" && !projectGiven && !deps.LooksLikeProject(location) {
		writeConsole(deps, "「"+location+"」不是有效项目路径，按新建部署工程处理\n")
		location = ""
	}
	if location == "" {
		location = scaffoldFlow(deps, natural, yes, templateKey)
	}
	if location == "" {
		location = askPromptProjectPath(deps)
	}
	if location == "" {
		return ExitBusiness
	}

	// ③ 三条意图分支（`deploy` / `preflight` / 其余按 `debug`）。
	switch decision.Intent {
	case "deploy":
		return runDiagnose(deps, runDiagnoseRequest{
			Location: location, Yes: yes, Mission: "bringup",
			DeployDir: deployDir, Port: port, DeployMode: deployMode,
		})
	case "preflight":
		return runPreflight(deps, location, yes, noAuto, func() int {
			return runDiagnose(deps, runDiagnoseRequest{
				Location: location, Yes: yes, Mission: "bringup",
				DeployDir: deployDir, Port: port, DeployMode: deployMode,
			})
		})
	default:
		code := runDiagnose(deps, runDiagnoseRequest{Location: location, Yes: yes})
		if decision.Note != "" {
			writeConsole(deps, "用户诉求注释："+pytext.TruncateRunes(decision.Note, 200)+"\n")
		}
		return code
	}
}

// askResolveLocation 复刻 `_resolve_location(decision_location, override)`：
// `--project` 显式指定 > 自然语言提取 > ""（调用方去问用户）。
//
// ⚠ `project is None` 与 `project == ""` 在参考实现里**不是同一件事**（前者走
// "意图 other ⇒ 退出码 1"、后者是"显式给了空串"）⇒ 这里用 `given` 把**给没给**
// 这件事单独带进来。
func askResolveLocation(decisionLocation *string, override string, given bool) string {
	if given {
		return override
	}
	if decisionLocation != nil {
		return *decisionLocation
	}
	return ""
}

// ── 对话框 ①：`_prompt_project_path` ────────────────────────────────────────

// askPromptProjectPath 循环询问项目路径，直到给出有效目录/URL；
// **EOF / 中断 / 没有交互终端 → 打印那一句并返回 ""**（不再直接退出，由调用方决定）。
func askPromptProjectPath(deps Deps) string {
	for {
		answer, ok := askPromptText(deps, "请提供项目路径或 git URL", "", "")
		if !ok {
			writeConsole(deps, "未提供项目路径（可用 --project 指定）\n")
			return ""
		}
		candidate := trimQuotes(strings.TrimSpace(answer))
		if candidate == "" {
			continue
		}
		if deps.LooksLikeProject(candidate) {
			return candidate
		}
		writeConsole(deps, "「"+candidate+"」不是有效目录或 git URL，请重新输入（Ctrl-C 取消）\n")
	}
}

// ── 读行底座：`_prompt_text` / `typer.prompt` / `rich.prompt.Confirm` ────────

// askPromptText 复刻 `_prompt_text(text, default, console)` = `typer.prompt(text, default=…)`。
//
// 提示形状照 click 的 `_build_prompt`：**`<text> [<default>]: `**（`prompt_suffix=": "`）。
// 第二个返回值 = "**拿到了一行**"：EOF / 中断 / 没有交互终端都是 **false**
// （参考实现那边是 `except (EOFError, typer.Abort): … return None`）。
// `closing` 是这一档要说的话（"" = 由调用方自己说，例如 `_prompt_project_path` 的
// 「未提供项目路径（可用 --project 指定）」）。
func askPromptText(deps Deps, text string, fallback string, closing string) (string, bool) {
	result := deps.ReadLineEOF(text + " [" + fallback + "]: ")
	if result.Kind == secrets.LineInput {
		return result.Text, true
	}
	askSayUnavailable(deps, result, closing)
	return "", false
}

// askConfirm 复刻 `rich.prompt.Confirm.ask(prompt, default=…)`：
// 提示形状 = `<prompt> (Y/n) `（rich 的 `render_default` + `console.print(prompt, end=" ")`），
// **空输入 = 默认值**；EOF / 中断 / 没有交互终端 → `(默认值, false)`。
func askConfirm(deps Deps, prompt string, fallback bool) (bool, bool) {
	suffix := " (Y/n) "
	if !fallback {
		suffix = " (y/N) "
	}
	result := deps.ReadLineEOF(prompt + suffix)
	if result.Kind != secrets.LineInput {
		askSayUnavailable(deps, result, "")
		return fallback, false
	}
	answer := strings.ToLower(strings.TrimSpace(result.Text))
	switch answer {
	case "":
		return fallback, true
	case "y", "yes", "是", "好", "对":
		return true, true
	case "n", "no", "否", "不", "不是":
		return false, true
	}
	// rich 的 `Confirm.process_response` 对不认识的输入**回默认值**（不重问）。
	return fallback, true
}

// askSayUnavailable 打"这一问没拿到输入"的那一两句。
//
// **有意差异 ②**：「没有交互终端」在参考实现里**没有这一档**（它会去读管道里的字节），
// 本层对它单独响亮一句 —— 那一档在管道 / CI 里是**常态**，含糊成"输入流关闭"
// 会让用户以为是自己的流坏了。`closing` 是参考实现那一句（"" = 调用方自己说）。
func askSayUnavailable(deps Deps, result secrets.LineResult, closing string) {
	if result.Kind == secrets.LineNoTerminal {
		writeConsole(deps, "没有交互终端（输入流不是 tty）\n")
	}
	if closing != "" {
		writeConsole(deps, closing+"\n")
	}
}

// ── `_scaffold_flow`（579–678）─────────────────────────────────────────────

// scaffoldFlow 无本地项目时的入口：自然语言 → 组件模板（LLM 兜底）→ 落盘部署工程 → 目录。
// 返回 "" = 用户取消（或输入流关了），调用方接着去问项目路径。
func scaffoldFlow(deps Deps, natural string, yes bool, templateKey string) string {
	appConfig, err := deps.LoadConfig()
	if err != nil {
		writeConsole(deps, "配置读取失败，按默认值处理: "+err.Error()+"\n")
		appConfig = map[string]any{}
	}
	scaffoldSection, _ := appConfig["scaffold"].(map[string]any)

	var tpl *intake.Template
	switch {
	case templateKey != "":
		tpl = deps.AskTemplates().Get(templateKey)
		if tpl == nil {
			writeConsole(deps, "未知组件模板："+templateKey+"（可用："+
				strings.Join(deps.AskTemplates().Keys(), ", ")+"）\n")
			return ""
		}
	default:
		matches := deps.AskTemplates().Match(natural)
		if len(matches) == 1 {
			tpl = matches[0].Template
		} else if len(matches) > 1 {
			if yes {
				tpl = matches[0].Template
				others := make([]string, 0, len(matches)-1)
				for _, match := range matches[1:] {
					others = append(others, match.Template.Key)
				}
				writeConsole(deps, "还匹配到 "+strings.Join(others, "、")+"；--yes 按得分最高的 "+
					tpl.Key+" 处理（可用 --template 指定）\n")
			} else {
				tpl = askChooseTemplate(deps, matches)
				if tpl == nil {
					return ""
				}
			}
		}
	}

	if tpl == nil {
		if !truthyDefault(scaffoldSection["llm_fallback"], true) {
			writeConsole(deps, "没有匹配的内置组件模板（可用 --project 指定已有项目）\n")
			return ""
		}
		writeConsole(deps, "没有内置模板，尝试用 LLM 生成部署工程…\n")
		generated, err := deps.GenerateWithLLM(natural, appConfig, yes)
		if err != nil {
			writeConsole(deps, err.Error()+"\n")
			return ""
		}
		if generated == nil {
			writeConsole(deps, "LLM 未能生成可用的 compose；可手动指定项目：--project <路径>\n")
			return ""
		}
		printScaffold(deps, generated)
		return askConfirmScaffold(deps, generated.Root, yes)
	}

	writeConsole(deps, "匹配组件模板："+tpl.Title+" — "+tpl.Description+"\n")
	params := askParams(deps, tpl, yes)
	if params == nil {
		return ""
	}

	defaultRoot, _, _ := deps.ScaffoldTarget("", appConfig, tpl.Key)
	outDir := ""
	overwrite := yes
	if !yes {
		answer, ok := askPromptText(deps, "生成目录", defaultRoot, "输入流关闭，取消建工程")
		if !ok {
			return ""
		}
		outDir = strings.TrimSpace(answer)
		if outDir == "" {
			outDir = defaultRoot
		}
	}

	// 目录已存在且非空 → 问复用 / 覆盖 / 换目录 / 取消（而不是直接失败退出）。
	for {
		root, exists, nonEmpty := deps.ScaffoldTarget(outDir, appConfig, tpl.Key)
		if !exists || !nonEmpty {
			break
		}
		if yes {
			overwrite = true
			break
		}
		choice := askExistingDir(deps, root)
		switch choice {
		case "":
			return ""
		case "reuse":
			writeConsole(deps, "复用已有工程："+root+"\n")
			return askConfirmScaffold(deps, root, yes)
		case "overwrite":
			overwrite = true
		case "other":
			answer, ok := askPromptText(deps, "生成目录", defaultRoot, "输入流关闭，取消建工程")
			if !ok {
				return ""
			}
			outDir = strings.TrimSpace(answer)
			if outDir == "" {
				outDir = defaultRoot
			}
		}
		if overwrite {
			break
		}
	}

	generated, err := deps.GenerateProject(tpl, params, outDir, overwrite, appConfig)
	if err != nil {
		// 参考实现：`except FileExistsError as exc: console.print(f"[red]{exc}[/red]"); return None`
		//（那一句文案由 `internal/intake` 冻住，本层**逐字照打**，不自己编）。
		writeConsole(deps, err.Error()+"\n")
		return ""
	}
	if generated == nil {
		// 钩子一个结果都没回（注入点没接上）——**响亮**，绝不把"没有工程"说成"已生成"。
		writeConsole(deps, "生成部署工程没有回结果（注入点没接上？）\n")
		return ""
	}
	printScaffold(deps, generated)
	return askConfirmScaffold(deps, generated.Root, yes)
}

// ── 对话框 ②：`_ask_params`（476–524）──────────────────────────────────────

// askParams 逐个询问模板参数；`--yes` 时取默认值（非交互可复现）。
//
// 返回 nil = 用户取消（EOF / 中断 / 没有交互终端），调用方**立刻收场**。
//
// 三条逐字照抄（v0.49.0 用户报的那三件事）：
//   - 密值（`secret=True`，如 MinIO 管理员密码）**不回显**、也不写进工程；
//   - 必填项（`required=True`）留空要**重问**，不许静默用空值糊过去；
//   - 密值项把"请自行保存"提醒当场打出来（存哪、丢了怎么办）。
func askParams(deps Deps, tpl *intake.Template, yes bool) *intake.Params {
	params := intake.DefaultParams(tpl)
	if yes {
		return params
	}
	for _, param := range tpl.Params {
		if param.Secret {
			if param.Hint != "" {
				writeConsole(deps, param.Hint+"\n")
			}
			if param.SaveHint != "" {
				writeConsole(deps, param.SaveHint+"\n")
			}
			prompt := "  " + param.Label + "（输入不回显） > "
			for {
				result := deps.ReadSecretHidden(prompt)
				if result.Kind != secrets.LineInput {
					askSayUnavailable(deps, result, "输入流关闭，取消建工程")
					return nil
				}
				value := strings.TrimSpace(result.Text)
				if value != "" {
					params.Set(param.Key, value)
					break
				}
				if !param.Required {
					params.Set(param.Key, "") // 留空 = 沿用敏感目录里已存的那份
					break
				}
				writeConsole(deps, "这一项必填（密码留空会导致容器起不来）\n")
			}
			continue
		}
		hint := ""
		if len(param.Choices) > 0 {
			hint = "（可选：" + strings.Join(param.Choices, " / ") + "）"
		}
		if param.Hint != "" {
			hint += " " + param.Hint
		}
		for {
			answer, ok := askPromptText(deps, param.Label+hint, params.Get(param.Key),
				"输入流关闭，取消建工程")
			if !ok {
				return nil
			}
			value := strings.TrimSpace(answer)
			if value == "" {
				value = params.Get(param.Key)
			}
			if len(param.Choices) > 0 && !slices.Contains(param.Choices, value) {
				writeConsole(deps, "「"+value+"」不在候选中（"+
					strings.Join(param.Choices, " / ")+"）\n")
				continue
			}
			if param.Required && strings.TrimSpace(value) == "" {
				writeConsole(deps, "这一项必填\n")
				continue
			}
			params.Set(param.Key, value)
			break
		}
	}
	return params
}

// ── `_print_scaffold`（527–542）────────────────────────────────────────────

// printScaffold 打"已生成部署工程"面板 + compose 预览 + 注意事项。
//
// v0.49.0：密码类值不在工程里 —— 如实告诉用户**存哪了、怎么启动、要备份**。
func printScaffold(deps Deps, result *intake.ScaffoldResult) {
	images := "—"
	if result.Project != nil && len(result.Project.Images) > 0 {
		images = strings.Join(result.Project.Images, " · ")
	}
	if result.SecretsPath != nil && *result.SecretsPath != "" {
		writeConsole(deps, "敏感数据已保存到："+*result.SecretsPath+"\n")
		if result.SaveHint != "" {
			writeConsole(deps, result.SaveHint+"\n")
		}
		if result.StartHint != "" {
			writeConsole(deps, "启动方式："+result.StartHint+"\n")
		}
	}
	body := []string{"目录：" + result.Root, "镜像：" + images, "文件："}
	for _, name := range result.Files {
		body = append(body, "  · "+name)
	}
	writeLines(deps.Stdout, renderWrappedPanel(RichPanel{
		Title: "已生成部署工程", Body: body}, deps.width()))
	compose := ""
	if result.Project != nil && result.Project.Files != nil {
		if value, present := result.Project.Files.Get("docker-compose.yml"); present {
			compose = pyStr(value)
		}
	}
	preview := strings.Split(compose, "\n")
	if len(preview) > 14 {
		preview = preview[:14]
	}
	writeLines(deps.Stdout, renderWrappedPanel(RichPanel{
		Title: "docker-compose.yml 预览", Body: preview}, deps.width()))
	if result.Project != nil {
		for _, note := range result.Project.Notes {
			writeConsole(deps, "ℹ "+note+"\n")
		}
	}
}

// ── 对话框 ③：`_confirm_scaffold`（545–556）─────────────────────────────────

// askConfirmScaffold 确认使用生成的工程；返回项目目录或 ""（不使用）。
func askConfirmScaffold(deps Deps, root string, yes bool) string {
	if yes {
		return root
	}
	answer, ok := askConfirm(deps, "用这个工程开始部署（"+root+"）？", true)
	if !ok {
		writeConsole(deps, "输入流关闭，按不使用处理\n")
		return ""
	}
	if answer {
		return root
	}
	return ""
}

// ── `_choose_template`（559–576）──────────────────────────────────────────

// askChooseTemplate 一句话匹配到多个组件时让用户选一个（避免静默丢弃其它组件）。
func askChooseTemplate(deps Deps, matches []*intake.TemplateMatch) *intake.Template {
	writeConsole(deps, "匹配到多个组件，请选择要生成的工程（一次一个工程；要多个请分次运行）：\n")
	for index, match := range matches {
		writeConsole(deps, "  "+pyStr(int64(index+1))+" "+match.Template.Key+" — "+
			match.Template.Title+"（命中「"+match.Alias+"」）\n")
	}
	writeConsole(deps, "  0 取消\n")
	for {
		answer, ok := askPromptText(deps, "请选择", "1", "输入流关闭，取消建工程")
		if !ok {
			return nil
		}
		choice := strings.ToLower(strings.TrimSpace(answer))
		if choice == "0" || choice == "q" || choice == "取消" {
			return nil
		}
		if number, ok := parsePositiveInt(choice); ok && number >= 1 && number <= len(matches) {
			return matches[number-1].Template
		}
		writeConsole(deps, "请输入 1-"+pyStr(int64(len(matches)))+" 或 0\n")
	}
}

// ── `_ask_existing_dir`（440–464）─────────────────────────────────────────

// askExistingDir 目录已存在且非空时的选择：reuse / overwrite / other / ""（取消）。
func askExistingDir(deps Deps, root string) string {
	meta := deps.ReadProjectMeta(root)
	hint := ""
	if component := pyStrOr(rowGet(meta, "component"), ""); component != "" {
		hint = "（现有工程：" + component + "）"
	}
	writeConsole(deps, root+" 已存在且非空"+hint+"\n")
	writeConsole(deps, "  1 复用已有工程，直接部署（不动文件）\n")
	writeConsole(deps, "  2 覆盖重建（同名文件会被覆盖）\n")
	writeConsole(deps, "  3 换个目录\n")
	writeConsole(deps, "  0 取消\n")
	for {
		answer, ok := askPromptText(deps, "请选择", "1", "输入流关闭，取消建工程")
		if !ok {
			return ""
		}
		switch strings.ToLower(strings.TrimSpace(answer)) {
		case "1", "y", "yes", "复用", "用":
			return "reuse"
		case "2", "覆盖", "重建":
			return "overwrite"
		case "3", "换", "换目录", "其他":
			return "other"
		case "0", "n", "no", "取消", "q":
			return ""
		}
		writeConsole(deps, "请输入 1 / 2 / 3 / 0\n")
	}
}

// ── 对话框 ④：`_ask_auto_deploy`（681–701）─────────────────────────────────

// askAutoDeploy preflight 后的自动部署决策。
//
// 优先级：`--no-auto`（仅体检，不部署）> `--yes`（非交互自动部署）> 交互询问。
// 两者同时给出时按 `--no-auto` 处理并提示 —— "不部署"是更保守的显式诉求。
func askAutoDeploy(deps Deps, yes bool, noAuto bool) bool {
	if noAuto {
		if yes {
			writeConsole(deps, "--yes 与 --no-auto 同时给出：按 --no-auto 处理（仅体检，不自动部署）\n")
		}
		return false
	}
	if yes {
		return true
	}
	answer, ok := askConfirm(deps, "是否自动部署（进入部署托底流程）？", true)
	if !ok {
		writeConsole(deps, "输入流关闭，按不自动部署处理\n")
		return false
	}
	return answer
}

// ── `_run_preflight`（704–743）────────────────────────────────────────────

// runPreflight preflight 意图：项目需求（机器可读源）vs 本机环境 → 对比表 → 询问自动部署。
//
// `autoDeploy` 是那个回调（参考实现的 `auto_deploy_callback=_deploy`）：用户答"要"时**真的**
// 进部署托底；返回值就是那条命令体的退出码。
func runPreflight(deps Deps, location string, yes bool, noAuto bool, autoDeploy func() int) int {
	profile, err := deps.PrepareProject(location, nil)
	if err != nil {
		writeConsole(deps, "项目接入失败: "+err.Error()+"\n")
		return ExitBusiness
	}
	environment := deps.CollectEnv()
	writeLines(deps.Stdout, RenderTable(profileTable(profile, environment), deps.width()))
	requirements, err := deps.ExtractRequirements(profile.Root)
	if err != nil {
		// 参考实现这一层没有 error 面（`extract_requirements` 是纯函数）；Go 侧读盘会失败
		// ⇒ **响亮交回**，绝不折成"没识别到需求"（那是"看着像体检过、其实没跑"）。
		writeConsole(deps, err.Error()+"\n")
		return ExitBusiness
	}
	if len(requirements) == 0 {
		writeConsole(deps, "未从项目识别到机器可读的环境需求"+
			"（package.json engines / .nvmrc / pom / Dockerfile FROM / go.mod / "+
			"pyproject requires-python）——请人工对照 README\n")
		return ExitOK
	}
	rows := intake.MergeRequirements(intake.CompareRequirements(requirements,
		environment.Runtimes, environment.Tools))
	writeLines(deps.Stdout, RenderTable(requirementsTable(rows), deps.width()))
	missing := []intake.ComparedRequirement{}
	for _, row := range rows {
		if !row.OK {
			missing = append(missing, row)
		}
	}
	if len(missing) > 0 {
		parts := make([]string, 0, len(missing))
		for _, row := range missing {
			parts = append(parts, row.Name+" "+row.Need)
		}
		writeConsole(deps, "\n需要准备："+strings.Join(parts, "；")+"\n")
		writeConsole(deps, "系统包级安装（apt 等）需用户完成（sudo 被策略禁止）；"+
			"可安装后重新运行本入口继续。\n")
	} else {
		writeConsole(deps, "环境已就绪（需求全部满足）\n")
	}
	if askAutoDeploy(deps, yes, noAuto) {
		writeConsole(deps, "进入部署托底流程…\n")
		return autoDeploy()
	}
	return ExitOK
}

// requirementsTable 复刻 `_run_preflight` 里那张表（126–151 的兄弟版）：
// 五列「组件 / 项目需求 / 本机 / 缺口/建议 / 来源」，标题逐字。
func requirementsTable(rows []intake.ComparedRequirement) RichTable {
	table := RichTable{
		Title:      "环境需求对比（项目需求 vs 本机）",
		Box:        "HEAVY_HEAD",
		Padding:    [2]int{1, 1},
		PadEdge:    true,
		ShowHeader: true,
		Columns: []RichColumn{{Header: "组件", Overflow: "fold"},
			{Header: "项目需求", Overflow: "fold"}, {Header: "本机", Overflow: "fold"},
			{Header: "缺口/建议", Overflow: "fold"}, {Header: "来源", Overflow: "fold"}},
	}
	for _, row := range rows {
		table.Rows = append(table.Rows, []string{row.Name, row.Need, row.Have,
			row.Advice, row.Source})
	}
	return table
}

// ── 小助手（全部照抄参考实现里那几句 Python 的语义）────────────────────────

// optionGiven 回答"这个选项**给没给**"（`typer.Option(None)` 的 `is None` 对位）。
func optionGiven(values map[string][]string, name string) (string, bool) {
	items, ok := values[name]
	if !ok || len(items) == 0 {
		return "", false
	}
	return items[len(items)-1], true
}

// trimQuotes 复刻 `(raw or "").strip().strip("'\"").strip()`。
func trimQuotes(text string) string {
	text = strings.TrimSpace(text)
	text = strings.Trim(text, "'\"")
	return strings.TrimSpace(text)
}

// parsePositiveInt 复刻 `choice.isdigit()` 之后那一步 `int(choice)`
// （Python 的 `isdigit()` 只认十进制数字 ⇒ 这里也拒绝 `+1` / `-1` / `1.0`）。
func parsePositiveInt(text string) (int, bool) {
	if text == "" {
		return 0, false
	}
	value := 0
	for _, symbol := range text {
		if symbol < '0' || symbol > '9' {
			return 0, false
		}
		value = value*10 + int(symbol-'0')
	}
	return value, true
}

// ── 生产装配（第十三批 · S3 轨）─────────────────────────────────────────────
//
// 九格：两块**交互原语**（`internal/secrets/readline.go`，平台分文件：POSIX termios /
// Windows `SetConsoleMode`；**不起 `stty` 子进程** —— 教训 176）+ `ask` 的七缝判据面
// （`internal/intake` 的 `Deps` 方法：它们读机器 —— LLM 网关 / 文件系统 / `~`）。
//
// 两条纪律：
//  1. **一个 `Stream`**：九格里的读行两格共用 `ctx.LineStream` 那**唯一**的缓冲读入器
//     （对话框是循环问的，每次现造会把预读的字节吃掉 —— 单测
//     `TestOneReaderSurvivesTheWholeDialog` 钉着它）；`SetupPrompt` 也走它（见 system.go）。
//  2. **纯函数不进注入面**：`intake.DefaultParams` / `ValidateParams` /
//     `ApplyScaffoldPort` / `CompareRequirements` / `MergeRequirements` 本层直接调。
func systemAsk(deps *Deps, ctx systemFacts) {
	// `internal/intake` 的生产 deps：与本层**同一份**注册表、**同一个**闸门入口
	// （出网那条路 `GenerateWithLLM` 自己挂 `DEPLOYFIX_INTAKE_ALLOW_LLM`，关着时
	// 它进门第一步就回 `intake.ErrLLMGateClosed` —— 本层不替它决定）。
	intakeDeps := intake.System(intake.SystemOptions{
		Registry: ctx.Registry,
		GateEnv:  ctx.Environ,
	})
	stream := ctx.LineStream

	deps.ReadLineEOF = func(prompt string) secrets.LineResult {
		return secrets.ReadLineEOF(stream, prompt)
	}
	deps.ReadSecretHidden = func(prompt string) secrets.LineResult {
		return secrets.ReadSecretHidden(stream, prompt)
	}
	deps.ClassifyIntent = func(text string, config map[string]any) intake.IntentDecision {
		return intakeDeps.ClassifyIntent(text, intake.ClassifyOptions{Config: config})
	}
	deps.LooksLikeProject = intakeDeps.LooksLikeProject
	deps.AskTemplates = func() *intake.Registry { return ctx.Registry }

	// `_scaffold_flow` 那个 `while` 循环要的三个事实：`Path(out_dir).expanduser()`
	// （或「默认工作区 / 模板 key」）+ 存不存在 + 目录里有没有东西。
	//
	// ⚠ 与参考实现同一条短路顺序：`not root.exists() or not any(root.iterdir())`
	// —— 目录不存在时**不问** `iterdir`（读不了就按"空"处置，与 pathlib 那条
	// `any(...)` 在空目录上的结果同形）。
	deps.ScaffoldTarget = func(outDir string, config map[string]any,
		templateKey string) (string, bool, bool) {
		root := ""
		if strings.TrimSpace(outDir) != "" {
			root = filepath.Clean(intakeDeps.ExpandUser(outDir))
		} else {
			root = filepath.Join(intakeDeps.DefaultWorkspace(config), templateKey)
		}
		if !intakeDeps.FS.Exists(root) {
			return root, false, false
		}
		entries, err := intakeDeps.FS.ListDir(root)
		if err != nil {
			return root, true, false
		}
		return root, true, len(entries) > 0
	}
	deps.GenerateProject = func(tpl *intake.Template, params *intake.Params, outDir string,
		force bool, config map[string]any) (*intake.ScaffoldResult, error) {
		// `HasOutDir = outDir != ""`：参考实现那边 `out_dir` 为 None 时用
		// 「默认工作区 / 模板 key」（`--yes` 那一档就是 None）。
		return intakeDeps.GenerateProject(tpl, intake.GenerateOptions{
			Params: params, OutDir: outDir, HasOutDir: outDir != "",
			Force: force, Config: config,
		})
	}
	deps.GenerateWithLLM = func(text string, config map[string]any,
		force bool) (*intake.ScaffoldResult, error) {
		return intakeDeps.GenerateWithLLM(text, intake.LLMOptions{Config: config, Force: force})
	}
	deps.ExtractRequirements = func(root string) ([]intake.Requirement, error) {
		return intakeDeps.ExtractRequirements(&root)
	}
}
