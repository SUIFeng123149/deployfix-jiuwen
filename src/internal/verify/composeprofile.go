package verify

import (
	"deployfix/src/internal/compose"
)

type ComposeDiscovery func(primary string) compose.Project

var composeSelectedProfiles = func(root string, composeFile *string) []string {
	return nil
}

func composeInvocationOf(deps Deps, root string, composeFile *string) compose.Invocation {
	primary := ""
	if composeFile != nil {
		primary = *composeFile
	}
	invocation := compose.Invocation{File: primary}
	if primary == "" {
		return invocation
	}
	if deps.ComposeDiscovery != nil {
		project := deps.ComposeDiscovery(primary)
		extras := []string{}
		if len(project.Files) > 1 {
			extras = append(extras, project.Files[1:]...)
		}
		invocation.Extras = extras
	}
	invocation.Profiles = composeSelectedProfiles(root, composeFile)
	return invocation
}

// composeArgv 返回这次验证要用的 compose 命令前缀（`<base> [-f 主文件] [--profile …]`）。
func composeArgv(deps Deps, root string, composeFile *string) []string {
	return composeInvocationOf(deps, root, composeFile).Argv(deps.ResolveCompose())
}

func composeEnv(deps Deps, root string, composeFile *string) map[string]string {
	if deps.EnvOf == nil {
		return nil
	}
	invocation := composeInvocationOf(deps, root, composeFile)
	if invocation.EnvIsEmpty() {
		return nil
	}
	return invocation.Env(deps.EnvOf())
}

func runCompose(deps Deps, cwd string, argv []string, env map[string]string,
	timeoutSeconds int) (*RunResult, error) {
	if len(env) > 0 && deps.RunWithEnv != nil {
		return deps.RunWithEnv(argv, cwd, env, timeoutSeconds)
	}
	return deps.Run(argv, cwd, timeoutSeconds)
}
