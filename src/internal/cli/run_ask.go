package cli

import (
	"path/filepath"
	"slices"
	"strings"

	"deployfix/src/internal/intake"
	"deployfix/src/internal/pytext"
	"deployfix/src/internal/secrets"
)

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
		writeConsole(deps, "这句话看不出是部署还是排障诉求；请说清目标，或用 "+
			"`deployfix ask \"...\" --project <路径>` 直接指定项目。\n")
		return ExitBusiness
	}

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

func askResolveLocation(decisionLocation *string, override string, given bool) string {
	if given {
		return override
	}
	if decisionLocation != nil {
		return *decisionLocation
	}
	return ""
}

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

func askPromptText(deps Deps, text string, fallback string, closing string) (string, bool) {
	result := deps.ReadLineEOF(text + " [" + fallback + "]: ")
	if result.Kind == secrets.LineInput {
		return result.Text, true
	}
	askSayUnavailable(deps, result, closing)
	return "", false
}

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
	return fallback, true
}

func askSayUnavailable(deps Deps, result secrets.LineResult, closing string) {
	if result.Kind == secrets.LineNoTerminal {
		writeConsole(deps, "没有交互终端（输入流不是 tty）\n")
	}
	if closing != "" {
		writeConsole(deps, closing+"\n")
	}
}

// ── `_scaffold_flow`（579–678）─────────────────────────────────────────────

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
		writeConsole(deps, err.Error()+"\n")
		return ""
	}
	if generated == nil {
		writeConsole(deps, "生成部署工程没有回结果（注入点没接上？）\n")
		return ""
	}
	printScaffold(deps, generated)
	return askConfirmScaffold(deps, generated.Root, yes)
}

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

func optionGiven(values map[string][]string, name string) (string, bool) {
	items, ok := values[name]
	if !ok || len(items) == 0 {
		return "", false
	}
	return items[len(items)-1], true
}

func trimQuotes(text string) string {
	text = strings.TrimSpace(text)
	text = strings.Trim(text, "'\"")
	return strings.TrimSpace(text)
}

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

func systemAsk(deps *Deps, ctx systemFacts) {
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
