package deployed

import (
	"time"

	"deployfix/src/internal/compose"
)

type ComposeDiscovery func(primary string) compose.Project

type ComposeProfiles func(entry string) []string

func (e Env) composeInvocationOf(entry string) compose.Invocation {
	invocation := compose.Invocation{File: entry}
	if entry == "" {
		return invocation
	}
	if e.ComposeDiscovery != nil {
		project := e.ComposeDiscovery(entry)
		if len(project.Files) > 1 {
			invocation.Extras = append(invocation.Extras, project.Files[1:]...)
		}
	}
	if e.ComposeProfiles != nil {
		invocation.Profiles = e.ComposeProfiles(entry)
	}
	return invocation
}

func composeEntryHasFile(entry string) bool {
	return entry != "" && fileExists(entry)
}

func (e Env) composeArgvOf(entry string, withFile bool) []string {
	invocation := e.composeInvocationOf(entry)
	if !withFile {
		invocation.File = ""
	}
	return invocation.Argv(e.ComposeCommand(entry))
}

func (e Env) composeEnvOf(entry string, withFile bool) map[string]string {
	if e.EnvOf == nil || entry == "" {
		return nil
	}
	invocation := e.composeInvocationOf(entry)
	if !withFile {
		invocation.File = ""
	}
	if invocation.EnvIsEmpty() {
		return nil
	}
	return invocation.Env(e.EnvOf())
}

func (e Env) runCompose(argv []string, cwd string, env map[string]string,
	timeout time.Duration) (int, string) {
	if len(env) > 0 && e.RunWithEnv != nil {
		return e.RunWithEnv(argv, cwd, env, timeout)
	}
	return e.runner()(argv, cwd, timeout)
}
