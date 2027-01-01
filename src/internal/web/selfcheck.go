package web

import (
	"deployfix/src/internal/models"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/selfcheck"
)

type SelfcheckInputs struct {
	// Env `env`（`collect_env()` 的结论；复用 `internal/envfingerprint`）。
	Env selfcheck.EnvFacts
	// Config `app_cfg`（`_load_cfg()` 的结论：`mirror` / `deploy` / 自检里的工具链段都读它）。
	Config map[string]any
	// Profile `profile`（`None` = 还没有项目：`/api/selfcheck` 不带 location 那条路）。
	Profile *models.ProjectProfile
	// AutoFix `auto_fix`（请求体的 `fix`）。
	AutoFix bool
	// Progress `progress`（长操作状态句；可为 nil）。
	Progress func(string)
	// DeployMode `deploy_mode`（空 = 取配置里的 `[deploy].mode`）。
	DeployMode string
	// ReadMeta `intake.scaffold.read_meta(root)`（生产 = `intake.Deps.ReadMeta`）。
	ReadMeta func(root string) *pyjson.Object
	// ComposeFacts `preflight.selfcheck.compose_facts(compose_path)`（生产 = `selfcheck.ComposeFacts`）。
	ComposeFacts func(composePath string) ([]int, []string)
	Run          func(deps selfcheck.Deps, options selfcheck.Options) *selfcheck.Report
}

func SelfcheckPayload(deps selfcheck.Deps, in SelfcheckInputs) (*pyjson.Object, error) {
	rawMode := in.DeployMode
	if rawMode == "" {
		if section, ok := in.Config["deploy"].(map[string]any); ok {
			rawMode = pyStrOr(section["mode"])
		}
	}
	deployMode, err := Normalize(rawMode)
	if err != nil {
		return nil, err
	}

	options := selfcheck.DefaultOptions()
	options.Env = in.Env
	options.Config = in.Config
	options.AutoFix = in.AutoFix
	options.Progress = in.Progress
	options.Mirrors = mirrorRegistries(in.Config)
	options.DeployMode = deployMode

	if in.Profile != nil {
		profile := in.Profile
		meta := pyjson.NewObject()
		if in.ReadMeta != nil {
			if loaded := in.ReadMeta(profile.Root); loaded != nil {
				meta = loaded
			}
		}
		composePorts, composeImages := []int{}, []string{}
		if in.ComposeFacts != nil {
			composePath := ""
			if profile.ComposeFile != nil {
				composePath = *profile.ComposeFile
			}
			composePorts, composeImages = in.ComposeFacts(composePath)
		}
		options.ProjectRoot = profile.Root
		if profile.ComposeFile != nil {
			options.ComposePath = *profile.ComposeFile
		}
		options.Images = orStrings(metaValue(meta, "images"), composeImages)
		options.Ports = orInts(metaValue(meta, "ports"), composePorts)
		options.MemMB = pyIntOrZero(metaValue(meta, "mem_mb"))
		options.DiskGB = pyFloatOrZero(metaValue(meta, "disk_gb"))
		options.ComposeRequired = profile.DeployMethod == "compose"
		options.DeployMethod = profile.DeployMethod
		options.LocalViable = LocalForms[profile.DeployMethod] ||
			(profile.Stack != "" && profile.Stack != "unknown")
	}

	if in.Progress != nil {
		in.Progress("开始环境自检（docker / 端口 / 资源 / 镜像 / LLM）…")
	}
	run := in.Run
	if run == nil {
		run = selfcheck.RunSelfCheck
	}
	report := run(deps, options)
	return RenderSelfcheckReport(report), nil
}

func RenderSelfcheckReport(report *selfcheck.Report) *pyjson.Object {
	if report == nil {
		report = &selfcheck.Report{}
	}
	fixed := []any{}
	for _, check := range report.FixedChecks() {
		fixed = append(fixed, check.Title)
	}
	manual := []any{}
	for _, check := range report.ManualChecks() {
		manual = append(manual, pyjson.NewObjectFrom(
			pyjson.F("title", check.Title),
			pyjson.F("detail", check.Detail),
			pyjson.F("fix", check.Fix),
		))
	}
	checks := []any{}
	for _, check := range report.Checks {
		checks = append(checks, check.ToObject())
	}
	return pyjson.NewObjectFrom(
		pyjson.F("blocked", report.Blocked()),
		pyjson.F("summary", report.Summary()),
		pyjson.F("fixed", fixed),
		pyjson.F("manual", manual),
		pyjson.F("checks", checks),
	)
}

func ProjectSummary(profile *models.ProjectProfile) *pyjson.Object {
	if profile == nil {
		return pyjson.NewObjectFrom(
			pyjson.F("root", ""), pyjson.F("stack", ""), pyjson.F("deploy_method", ""))
	}
	return pyjson.NewObjectFrom(
		pyjson.F("root", profile.Root),
		pyjson.F("stack", profile.Stack),
		pyjson.F("deploy_method", profile.DeployMethod),
	)
}

// ── 小工具 ─────────────────────────────────────────────────────────────────

func mirrorRegistries(config map[string]any) []string {
	section, ok := config["mirror"].(map[string]any)
	if !ok {
		return nil
	}
	return orStrings(section["container_registries"], nil)
}

func metaValue(meta *pyjson.Object, key string) any {
	if meta == nil {
		return nil
	}
	value, _ := meta.Get(key)
	return value
}

func orStrings(primary any, fallback []string) []string {
	if pyTruthy(primary) {
		if out, ok := toStrings(primary); ok {
			return out
		}
	}
	return fallback
}

func orInts(primary any, fallback []int) []int {
	if pyTruthy(primary) {
		if out, ok := toInts(primary); ok {
			return out
		}
	}
	return fallback
}

func toStrings(value any) ([]string, bool) {
	switch item := value.(type) {
	case []string:
		return item, true
	case []any:
		out := make([]string, 0, len(item))
		for _, entry := range item {
			out = append(out, pyTextValue(entry))
		}
		return out, true
	}
	return nil, false
}

func toInts(value any) ([]int, bool) {
	switch item := value.(type) {
	case []int:
		return item, true
	case []any:
		out := make([]int, 0, len(item))
		for _, entry := range item {
			out = append(out, pyIntOrZero(entry))
		}
		return out, true
	}
	return nil, false
}
