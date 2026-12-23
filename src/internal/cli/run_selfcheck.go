package cli

import (
	"strings"

	"deployfix/src/internal/demo"
	"deployfix/src/internal/envfingerprint"
	"deployfix/src/internal/models"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/pytext"
	"deployfix/src/internal/selfcheck"
)

// ── `selfcheck`（`cli/main.py::selfcheck`，357–409）────────────────────────────
//
// 判据层整份在 `internal/selfcheck`（`run_selfcheck` 的九段 + 四个闸门），本层做三件事：
//
//	① 有 `location` 时先 `prepare_project` + `collect_env` → 打一张**项目画像**表；
//	② 把 `meta.json` / `compose_facts` 的事实折成 `Options`；
//	③ `_print_selfcheck`：表格 + 汇总 + 已自动修复 + **需要你手动完成**（逐条带修复建议）。
//
// 一处**如实差异（登记在 docs_section）**：参考实现在 `_selfcheck_table` 里给单元格套 rich 标记
// （`[green]✔ 标题[/green]` 之类），本层打的是**去掉标记的纯文本**（与 `internal/setupwizard` /
// `internal/checker` 的命令体同一口径：颜色不进契约）。阻断项仍然回退出码 1。
func commandSelfcheck(deps Deps, values map[string][]string) int {
	appConfig, err := deps.LoadConfig()
	if err != nil {
		writeConsole(deps, err.Error()+"\n")
		return ExitBusiness
	}

	location := firstValue(values, "location")
	options := selfcheck.DefaultOptions()
	options.Config = appConfig
	// `fix: bool = typer.Option(True, "--fix/--no-fix")` ⇒ **不给就是 True**（默认开自愈）。
	options.AutoFix = flagValueDefault(values, "fix", true)

	var environment *envfingerprint.Fingerprint
	if location != "" {
		profile, err := deps.PrepareProject(location, nil)
		if err != nil {
			writeConsole(deps, "项目接入失败: "+err.Error()+"\n")
			return ExitBusiness
		}
		environment = deps.CollectEnv()
		writeLines(deps.Stdout, RenderTable(profileTable(profile, environment), deps.width()))

		composePath := ""
		if profile.ComposeFile != nil {
			composePath = *profile.ComposeFile
		}
		composePorts, composeImages := deps.SelfcheckComposeFacts(composePath)
		meta := deps.ReadProjectMeta(profile.Root)
		options.ProjectRoot = profile.Root
		options.ComposePath = composePath
		options.Ports = metaPorts(meta, "ports", composePorts)
		options.Images = metaStrings(meta, "images", composeImages)
		options.MemMB = metaInt(meta, "mem_mb")
		options.DiskGB = metaFloat(meta, "disk_gb")
		options.ComposeRequired = profile.DeployMethod == "compose"
		options.DeployMethod = profile.DeployMethod
	} else {
		environment = deps.CollectEnv()
	}
	options.Env = envFactsOf(environment)
	options.Mirrors = mirrorRegistries(appConfig)
	options.Progress = func(message string) { writeConsole(deps, "⏳ "+message+"\n") }

	report := deps.SelfcheckRun(options)
	printSelfcheck(deps, report)
	if report.Blocked() {
		return ExitBusiness
	}
	return ExitOK
}

// profileTable 复刻 `cli/main.py::_profile_table`（98–114）。
func profileTable(profile *models.ProjectProfile, environment *envfingerprint.Fingerprint) RichTable {
	table := RichTable{
		Title: "项目画像 — " + profile.Root,
		Box:   "HEAVY_HEAD",
		// rich 的 `Table(padding=(0,1))`（列与列之间一个空格，首尾各一个）。
		Padding:    [2]int{1, 1},
		PadEdge:    true,
		ShowHeader: true,
		Columns: []RichColumn{
			{Header: "项"}, {Header: "值", Overflow: "fold"},
		},
	}
	stacks := "—"
	if len(profile.Stacks) > 0 {
		stacks = strings.Join(profile.Stacks, ", ")
	}
	table.Rows = append(table.Rows, []string{"技术栈", profile.Stack + " (" + stacks + ")"})
	deployMethod := profile.DeployMethod
	if profile.LocalHint != "" {
		deployMethod += "（" + profile.LocalHint + "）"
	}
	table.Rows = append(table.Rows, []string{"部署方式", deployMethod})
	if len(profile.LocalSteps) > 0 {
		table.Rows = append(table.Rows, []string{"构建/启动", strings.Join(profile.LocalSteps, " → ")})
	}
	headCommit := "—"
	if profile.HeadCommit != nil {
		headCommit = pytext.TruncateRunes(*profile.HeadCommit, 8) + "…"
	}
	table.Rows = append(table.Rows, []string{"git 提交", headCommit})
	table.Rows = append(table.Rows, []string{"健康目标", healthTargetsText(profile)})
	table.Rows = append(table.Rows, []string{"docker", versionOrMissing(environment.DockerVersion)})
	table.Rows = append(table.Rows, []string{"compose", versionOrMissing(environment.ComposeVersion)})
	return table
}

// healthTargetsText 复刻 `", ".join(f"{h.compose_service or '?'}:{h.port or '?'}" …) or "—"`。
func healthTargetsText(profile *models.ProjectProfile) string {
	parts := make([]string, 0, len(profile.HealthTargets))
	for _, target := range profile.HealthTargets {
		service := "?"
		if target.ComposeService != nil && *target.ComposeService != "" {
			service = *target.ComposeService
		}
		port := "?"
		if target.Port != nil {
			port = pyStr(int64(*target.Port))
		}
		parts = append(parts, service+":"+port)
	}
	if len(parts) == 0 {
		return "—"
	}
	return strings.Join(parts, ", ")
}

// versionOrMissing 复刻 `env.docker_version or "未安装"`（参考实现给的是红字，颜色不进契约）。
func versionOrMissing(value *string) string {
	if value == nil || *value == "" {
		return "未安装"
	}
	return *value
}

// printSelfcheck 复刻 `cli/main.py::_print_selfcheck`（258–269）+ `_selfcheck_table`（241–255）。
func printSelfcheck(deps Deps, report *selfcheck.Report) {
	writeLines(deps.Stdout, RenderTable(selfcheckTable(report), deps.width()))
	writeConsole(deps, report.Summary()+"\n")
	fixed := report.FixedChecks()
	if len(fixed) > 0 {
		titles := make([]string, 0, len(fixed))
		for _, check := range fixed {
			titles = append(titles, check.Title)
		}
		writeConsole(deps, "已自动修复："+strings.Join(titles, "、")+"\n")
	}
	manual := report.ManualChecks()
	if len(manual) == 0 {
		return
	}
	writeConsole(deps, "\n需要你手动完成（自动修复无法处理）：\n")
	for index, check := range manual {
		writeConsole(deps, "  "+pyStr(int64(index+1))+"."+" "+check.Title+" — "+check.Detail+"\n")
		if check.Fix != "" {
			writeConsole(deps, "     → "+check.Fix+"\n")
		}
	}
}

// selfcheckTable 复刻 `_selfcheck_table`：四列（项 / 结论 / 说明 / 修复建议），结论列按
// `fixed` / `manual` / 状态三档取词。
func selfcheckTable(report *selfcheck.Report) RichTable {
	table := RichTable{
		Title:      "部署前环境自检",
		Box:        "HEAVY_HEAD",
		Padding:    [2]int{1, 1},
		PadEdge:    true,
		ShowHeader: true,
		Columns: []RichColumn{
			{Header: "项", Overflow: "fold"}, {Header: "结论", Overflow: "fold"},
			{Header: "说明", Overflow: "fold"}, {Header: "修复建议", Overflow: "fold"},
		},
	}
	for _, check := range report.Checks {
		label := selfcheckStatusLabel(check.Status)
		switch {
		case check.Fixed:
			label = "已修复"
		case check.Manual:
			label = "需人工"
		}
		fix := check.Fix
		if fix == "" {
			fix = "—"
		}
		table.Rows = append(table.Rows, []string{
			selfcheckIcon(check.Status) + " " + check.Title, label, check.Detail, fix,
		})
	}
	return table
}

// selfcheckIcon 复刻 `_SELFCHECK_ICON`（取不到 → `?`）。
func selfcheckIcon(status string) string {
	switch status {
	case selfcheck.OK:
		return "✔"
	case selfcheck.WARN:
		return "⚠"
	case selfcheck.BLOCK:
		return "✖"
	}
	return "?"
}

// selfcheckStatusLabel 复刻 `_SELFCHECK_LABEL.get(status, status)`（取不到 → 原样）。
func selfcheckStatusLabel(status string) string {
	switch status {
	case selfcheck.OK:
		return "通过"
	case selfcheck.WARN:
		return "警告"
	case selfcheck.BLOCK:
		return "阻断"
	}
	return status
}

// envFactsOf 把环境指纹折成 `run_selfcheck(env=…)` 要的那五个事实。
func envFactsOf(environment *envfingerprint.Fingerprint) selfcheck.EnvFacts {
	if environment == nil {
		return selfcheck.EnvFacts{}
	}
	return selfcheck.EnvFacts{
		EnvKind:    environment.EnvKind,
		PortsInUse: environment.PortsInUse,
		FreeMemMB:  environment.FreeMemMB,
		DiskFreeGB: environment.DiskFreeGB,
		ProxyEnv:   environment.ProxyEnv,
	}
}

// mirrorRegistries 复刻 `tuple((app_cfg.get("mirror") or {}).get("container_registries") or ())`。
func mirrorRegistries(config map[string]any) []string {
	section, _ := config["mirror"].(map[string]any)
	if section == nil {
		return nil
	}
	out := []string{}
	for _, item := range asList(section["container_registries"]) {
		out = append(out, pyStr(item))
	}
	return out
}

// metaPorts / metaStrings / metaInt / metaFloat 复刻 `meta.get(k) or fallback` 那四行。
func metaPorts(meta any, key string, fallback []int) []int {
	value := rowGet(meta, key)
	if !truthy(value) {
		return fallback
	}
	out := []int{}
	for _, item := range asList(value) {
		out = append(out, intNumber(item))
	}
	return out
}

func metaStrings(meta any, key string, fallback []string) []string {
	value := rowGet(meta, key)
	if !truthy(value) {
		return fallback
	}
	out := []string{}
	for _, item := range asList(value) {
		out = append(out, pyStr(item))
	}
	return out
}

func metaInt(meta any, key string) int {
	value := rowGet(meta, key)
	if !truthy(value) {
		return 0
	}
	return intNumber(value)
}

func metaFloat(meta any, key string) float64 {
	value := rowGet(meta, key)
	if !truthy(value) {
		return 0
	}
	return floatOf(value)
}

// systemSelfcheck 装配 `selfcheck` 的五条钩子（判据层 `internal/selfcheck` + 三份复用）。
//
// 三处复用与 `internal/selfcheck` / `internal/checker` 的装配**同源**：
// `PrepareProject` 走 `internal/intake`、环境指纹走 `internal/envfingerprint`、
// `compose_facts` 走 `internal/selfcheck` 自己（它内部用同一份 `Deps`）。
func systemSelfcheck(deps *Deps, ctx systemFacts) {
	selfcheckDeps := selfcheck.System(selfcheck.SystemOptions{GateEnv: ctx.Environ})
	envDeps := envfingerprint.System(envfingerprint.SystemOptions{GateEnv: ctx.Environ})
	intakeDeps := intakeSystem(ctx)

	deps.PrepareProject = func(location string, destDir *string) (*models.ProjectProfile, error) {
		return intakeDeps.PrepareProject(location, destDir)
	}
	// `up demo` 的样例落地（v0.56.156）。数据目录走 `ctx.Home`（`DEPLOYFIX_HOME` >
	// `~/.deployfix/home.txt` > `~/.deployfix`），**不用** `os.UserHomeDir` —— 否则
	// 临时 home 的取证会写进用户真数据目录（D52 同款纪律）。
	demoDeps := demo.System()
	demoDeps.Home = func() (string, error) { return ctx.Home, nil }
	deps.DemoProject = func(location string) (string, error) {
		return demo.Resolve(demoDeps, location)
	}
	deps.CollectEnv = func() *envfingerprint.Fingerprint {
		return envfingerprint.CollectEnv(envDeps)
	}
	deps.SelfcheckComposeFacts = func(composePath string) ([]int, []string) {
		return selfcheck.ComposeFacts(selfcheckDeps, composePath)
	}
	deps.ReadProjectMeta = func(root string) *pyjson.Object {
		return intakeDeps.ReadMeta(root)
	}
	deps.SelfcheckRun = func(opts selfcheck.Options) *selfcheck.Report {
		return selfcheck.RunSelfCheck(selfcheckDeps, opts)
	}
}
