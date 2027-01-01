package release

var NotMigratedModules = []NotMigrated{}

type NotMigrated struct {
	Function string
	// Depends 是它依赖的、还没迁的模块 / 面。
	Depends string
	Why     string
}

func NotMigratedFunctions() []string {
	out := make([]string, 0, len(NotMigratedModules))
	for _, item := range NotMigratedModules {
		out = append(out, item.Function)
	}
	return out
}

func NotMigratedIsEmpty() bool { return len(NotMigratedModules) == 0 }
