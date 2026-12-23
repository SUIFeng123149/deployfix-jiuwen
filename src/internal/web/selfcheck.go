package web

// 部署前自检载荷（参考实现 `web/app.py::_selfcheck_payload`，文件名 `selfcheck.py`）。
//
// 这一层在参考实现里是**渲染**（判据全在 `deployfix/preflight/selfcheck.py` 里，Go 侧早已
// 迁到 `internal/selfcheck`）：`run_selfcheck(**kwargs)` → 折成可 JSON 序列化的结构。
// P3 第一块把一个端点整体挂起来等它（`SelfcheckWork` 没填 → `POST /api/selfcheck` 不注册），
// 这一轮把它接上。
//
// **键序是契约**（前端直接按字段读，`POST /api/selfcheck` 还会在末尾追加 `project`）：
//
//	blocked / summary / fixed / manual / checks
//
// 其中 `fixed` 是**标题字符串**的列表、`manual` 是 `{title, detail, fix}` 三键、
// `checks` 是 `{key, title, status, detail, fix, fixed, manual}` 七键 —— 三者形状**不同**，
// 别"顺手统一"。`internal/selfcheck.Report.ToObject()` 是**另一份**口径
// （`checks/blocked/counts/summary/fixed/manual`），不要拿它顶替。

import (
	"deployfix/src/internal/models"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/selfcheck"
)

// SelfcheckInputs 是 `_selfcheck_payload` 的入参（除两个注入点外逐项对位）。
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
	// Run 是"跑一遍自检引擎"的那一步（`run_selfcheck(**kwargs)`）。
	//
	// **生产永远 nil**（→ 真 `selfcheck.RunSelfCheck`）；金标/单测用它把引擎换成假件，
	// 于是这一层冻的恰好是"**交给引擎的那份 kwargs**"（含 `or` 的假值语义与镜像表），
	// 而不必真去探容器 / 拉镜像（§10.4 第 55 条）。
	Run func(deps selfcheck.Deps, options selfcheck.Options) *selfcheck.Report
}

// SelfcheckPayload 复刻 `_selfcheck_payload(env, app_cfg, profile, auto_fix, progress, deploy_mode)`。
//
// 返回的保序对象就是响应体（`POST /api/selfcheck` 的那条同步路会再 `Set("project", …)`）。
func SelfcheckPayload(deps selfcheck.Deps, in SelfcheckInputs) (*pyjson.Object, error) {
	// `deploy_mode or (app_cfg.get("deploy") or {}).get("mode")`：**空串**才落到配置值
	// （`"  "` 在 Python 里是真值 → 走 `normalize` → `""` → `auto`，不回落到配置）。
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

// RenderSelfcheckReport 是 `_selfcheck_payload` 的最后那个 dict 字面量（**键序照抄**）。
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

// ProjectSummary 是 `POST /api/selfcheck` 末尾追加的那一段（**只三键**）。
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

// mirrorRegistries 复刻 `tuple((app_cfg.get("mirror") or {}).get("container_registries") or ())`。
func mirrorRegistries(config map[string]any) []string {
	section, ok := config["mirror"].(map[string]any)
	if !ok {
		return nil
	}
	return orStrings(section["container_registries"], nil)
}

// metaValue 取 meta 里的一档（**没有就是 nil**，交给 `or` 的假值语义）。
func metaValue(meta *pyjson.Object, key string) any {
	if meta == nil {
		return nil
	}
	value, _ := meta.Get(key)
	return value
}

// orStrings 复刻 `a or b`（列表档）：`a` 为真值就用 `a`，否则用 `b`。
func orStrings(primary any, fallback []string) []string {
	if pyTruthy(primary) {
		if out, ok := toStrings(primary); ok {
			return out
		}
	}
	return fallback
}

// orInts 复刻 `a or b`（端口列表档）。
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
