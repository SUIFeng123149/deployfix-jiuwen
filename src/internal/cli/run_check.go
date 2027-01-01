package cli

import (
	"deployfix/src/internal/checker"
)

func commandCheck(deps Deps, values map[string][]string) int {
	result, err := deps.CheckRun(checker.CommandOptions{
		Location: firstValue(values, "location"),
		Init:     flagValue(values, "init"),
		CI:       flagValue(values, "ci"),
	})
	if err != nil {
		writeConsole(deps, err.Error()+"\n")
		return ExitBusiness
	}
	for _, message := range result.Messages {
		writeConsole(deps, message+"\n")
	}
	return result.ExitCode
}

func systemCheck(deps *Deps, ctx systemFacts) {
	deps.CheckRun = func(opts checker.CommandOptions) (checker.CommandResult, error) {
		return checker.RunCommand(checker.System(checker.SystemOptions{GateEnv: ctx.Environ}), opts)
	}
}
