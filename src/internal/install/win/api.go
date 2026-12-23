package win

import "deployfix/src/internal/shellenv"

// 这一份是**对外公开面**（CLI / 验收 / 单测从这调）。
//
// 参考实现里那些 `_private` 步骤在 Go 侧保持同名的私有函数，这里给一层**同名去下划线**
// 的公开包装 —— 好处是"参考实现里有哪些步骤"与"Go 侧公开了哪些步骤"一对一可查
// （§10.4 第 156 条：缝按"这个调用点用到了什么"划）。
//
// **公开不等于可以乱用**：本层的每一个函数都要求调用方给一个**装好的 `Deps`**
// （`System(...).Require()` 或注入的假件），绝不在内部偷偷用真机器。

// AskYesNo 复刻 `win_setup._ask_yes_no`（回车 = 默认；不认的输入 → 再问一次）。
//
// **为什么公开**：向导的"无效输入不许自己猜"这条语义**不在金标里**
// （参考实现那一句提示走内建 `print`、Go 侧走 `say`，见 `InteractiveWizard` 的注释），
// 它由单测 `TestAskYesNoRepromptsOnGarbage` 直接钉。
func AskYesNo(say func(string), ask AskFunc, prompt string, defaultValue bool) bool {
	return askYesNo(say, ask, prompt, defaultValue)
}

// NotMigratedTable 是"还没迁"那张表的**快照**（调用方改不动登记表本身）。
func NotMigratedTable() []NotMigrated {
	return append([]NotMigrated{}, NotMigratedModules...)
}

// NotNeededTable 是"Go 版不需要"那张表的快照。
func NotNeededTable() []NotMigrated {
	return append([]NotMigrated{}, NotNeededModules...)
}

// LookPath 复刻 `shutil.which`（**只查 PATH，不起进程**；薄转发 `internal/shellenv`）。
//
// 单测/验收要"这台机器上有没有 winget / git"时用它，别自己 import `os/exec`
// （本包源码守卫把 `os/exec` 列为禁区）。
func LookPath(name string) string { return shellenv.LookPath(name) }
