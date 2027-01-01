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

func commandSelfcheck(deps Deps, values map[string][]string) int {
	appConfig, err := deps.LoadConfig()
	if err != nil {
		writeConsole(deps, err.Error()+"\n")
		return ExitBusiness
	}

	location := firstValue(values, "location")
	options := selfcheck.DefaultOptions()
	options.Config = appConfig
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

func versionOrMissing(value *string) string {
	if value == nil || *value == "" {
		return "未安装"
	}
	return *value
}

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

func systemSelfcheck(deps *Deps, ctx systemFacts) {
	selfcheckDeps := selfcheck.System(selfcheck.SystemOptions{GateEnv: ctx.Environ})
	envDeps := envfingerprint.System(envfingerprint.SystemOptions{GateEnv: ctx.Environ})
	intakeDeps := intakeSystem(ctx)

	deps.PrepareProject = func(location string, destDir *string) (*models.ProjectProfile, error) {
		return intakeDeps.PrepareProject(location, destDir)
	}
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
