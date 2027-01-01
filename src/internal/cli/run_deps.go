package cli

import (
	"strings"

	"deployfix/src/internal/deps"
	"deployfix/src/internal/intake"
)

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

func intakeSystem(ctx systemFacts) intake.Deps {
	return intake.System(intake.SystemOptions{
		Config:  ctx.loadConfig(),
		GateEnv: ctx.Environ,
	})
}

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
