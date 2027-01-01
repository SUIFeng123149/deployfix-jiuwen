package win

import "deployfix/src/internal/shellenv"

func AskYesNo(say func(string), ask AskFunc, prompt string, defaultValue bool) bool {
	return askYesNo(say, ask, prompt, defaultValue)
}

func NotMigratedTable() []NotMigrated {
	return append([]NotMigrated{}, NotMigratedModules...)
}

// NotNeededTable 是"Go 版不需要"那张表的快照。
func NotNeededTable() []NotMigrated {
	return append([]NotMigrated{}, NotNeededModules...)
}

func LookPath(name string) string { return shellenv.LookPath(name) }
