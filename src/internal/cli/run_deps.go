package cli

import (
	"strings"

	"deployfix/src/internal/deps"
	"deployfix/src/internal/intake"
)

// ── `deps up` / `deps down`（`cli/main.py` 2342–2363）──────────────────────────
//
// 两条命令体都很短，但**每一行都是契约**：
//
//	up    未检测到依赖 → 一句黄字后**退出码 0**（不是错误）；
//	      有依赖 → 暗色一行 `依赖: <kind>:<port>(<database>)、…` + 逐条 `✓ <line>`
//	down  只有一行：`down_deps(profile.root)` 的返回值（原样，含它自己的失败文案）
//
// `prepare_project` 是两条都要的第一步（画像的 `root` / `stack` / `deploy_method` 三个字段
// 就是 `detect_dependencies` 的全部入参）。
func commandDepsUp(deps Deps, values map[string][]string) int {
	profile, err := deps.PrepareProject(firstValue(values, "location"), nil)
	if err != nil {
		writeConsole(deps, err.Error()+"\n")
		return ExitBusiness
	}
	items, err := deps.DepsDetect(profile.Root, profile.Stack, profile.DeployMethod)
	if err != nil {
		writeConsole(deps, err.Error()+"\n")
		return ExitBusiness
	}
	if len(items) == 0 {
		writeConsole(deps, "未检测到需要编排的服务依赖（仅 local 模式的 DB 类依赖）\n")
		return ExitOK
	}
	parts := make([]string, 0, len(items))
	for _, item := range items {
		parts = append(parts, item.Kind+":"+pyStr(int64(item.Port))+"("+item.Database+")")
	}
	writeConsole(deps, "依赖: "+strings.Join(parts, ", ")+"\n")
	lines, err := deps.DepsEnsure(items, profile.Root)
	if err != nil {
		writeConsole(deps, err.Error()+"\n")
		return ExitBusiness
	}
	for _, line := range lines {
		writeConsole(deps, "✓ "+line+"\n")
	}
	return ExitOK
}

// commandDepsDown `cli/main.py::deps_down`（2357–2363）：`console.print(down_deps(root))`。
func commandDepsDown(deps Deps, values map[string][]string) int {
	profile, err := deps.PrepareProject(firstValue(values, "location"), nil)
	if err != nil {
		writeConsole(deps, err.Error()+"\n")
		return ExitBusiness
	}
	text, err := deps.DepsDown(profile.Root)
	if err != nil {
		writeConsole(deps, err.Error()+"\n")
		return ExitBusiness
	}
	writeConsole(deps, text+"\n")
	return ExitOK
}

// intakeSystem 造一份 `internal/intake` 的生产 deps（`prepare_project` 与读 `meta.json` 都走它）。
//
// 为什么收成一个助手：`selfcheck` 与 `deps up|down` 三条命令共用同一份"项目接入"装配 ——
// 各写一份就会出现"同一台机器上两条命令认不同的项目根"这种最难查的错（与 `System()` 里
// `EngineStart` 显式给 `AppDir` 是同一条理由）。
//
// `Secrets` 留 nil ⇒ `internal/intake` 按**装配缺省**绑（它的 `secrets.Store` 是写面，
// 只有建工程那条链用得到；`prepare_project` / `read_meta` 一个字节都不写）。
func intakeSystem(ctx systemFacts) intake.Deps {
	return intake.System(intake.SystemOptions{
		Config:  ctx.loadConfig(),
		GateEnv: ctx.Environ,
	})
}

// systemDeps 装配 `deps up|down` 的三条钩子（判据层 `internal/deps`）。
//
// `PrepareProject` 由 `systemSelfcheck` 装配（两个 `system<组>` 共用 `intakeSystem` 那一份
// 项目接入装配）—— 这里不重复接（重复接就会出现"同一台机器上两条命令认不同项目根"）。
func systemDeps(depsOut *Deps, ctx systemFacts) {
	depsDeps := deps.System(deps.SystemOptions{GateEnv: ctx.Environ})

	depsOut.DepsDetect = func(root string, stack string, deployMethod string) ([]deps.Dependency, error) {
		return deps.DetectDependencies(depsDeps, root, stack, deployMethod)
	}
	depsOut.DepsEnsure = func(items []deps.Dependency, projectRoot string) ([]string, error) {
		return deps.EnsureDeps(depsDeps, items, projectRoot)
	}
	depsOut.DepsDown = func(projectRoot string) (string, error) {
		return deps.DownDeps(depsDeps, projectRoot)
	}
}
