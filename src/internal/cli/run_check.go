package cli

import (
	"deployfix/src/internal/checker"
)

// ── `check`（`cli/main.py::check`，1264–1291；第十批 C 轨留下的命令体）────────────
//
// 判据层整份在 `internal/checker.RunCommand`（它自己收 16 个注入点、自己 `Require()`），
// 本层只做两件事：把 flag 转成 `CommandOptions`、把 `Messages` 逐行写出去 + 用
// `CommandResult.ExitCode` 回退出码。**文案一个字都不重拼** —— `✓ 已生成 <path>` /
// `✓ 已生成 CI 模板 <path>（按部署方式改写启动步骤）` / `\n✓ 检查通过` 那些都在
// 判据层里拼好了（金标域 `checker` 46 例逐字冻着）。
//
// 一处**如实差异**（与判据层同一条，登记在 docs_section）：写盘被闸门挡住时
// （`DEPLOYFIX_CHECKER_ALLOW_WRITE` 关着）`RunCommand` 交回错误 ⇒ 本层响亮报错 +
// 退出码 1（**绝不**回一个"看起来生成了"的路径）。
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

// systemCheck 装配 `check` 的钩子（判据层 `internal/checker`）。
//
// 闸门入口复用 `ctx.Environ`（与 `toolchain` / `settings` / `wizard` / `doctor` 同一个入口）：
// `internal/checker` 的写盘原语自己看 `DEPLOYFIX_CHECKER_ALLOW_WRITE`，本层不替它决定。
func systemCheck(deps *Deps, ctx systemFacts) {
	deps.CheckRun = func(opts checker.CommandOptions) (checker.CommandResult, error) {
		return checker.RunCommand(checker.System(checker.SystemOptions{GateEnv: ctx.Environ}), opts)
	}
}
