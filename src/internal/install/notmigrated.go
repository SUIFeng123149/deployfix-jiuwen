package install

import "strings"

type NotMigratedError struct {
	Function string
	// Depends 是它依赖的、还没迁的模块 / 面。
	Depends string
	Why     string
}

func (e *NotMigratedError) Error() string {
	return "未迁移：" + e.Function + "（依赖 " + e.Depends + "）——" + e.Why
}

// IsNotMigrated 认出"这一步没做"这一类错误。
func IsNotMigrated(err error) bool {
	var typed *NotMigratedError
	return err != nil && errorAs(err, &typed)
}

// errorAs 是 `errors.As` 的薄封装（把 `errors` 的导入收在一处）。
func errorAs(err error, target **NotMigratedError) bool {
	for err != nil {
		if typed, ok := err.(*NotMigratedError); ok {
			*target = typed
			return true
		}
		unwrapper, ok := err.(interface{ Unwrap() error })
		if !ok {
			return false
		}
		err = unwrapper.Unwrap()
	}
	return false
}

type NotMigrated struct {
	Function string
	// Depends 是它依赖的、还没迁的模块 / 面。
	Depends string
	Why     string
}

var NotMigratedModules = []NotMigrated{
	{Function: "win_setup.unregister_arp（`client_installer.uninstall` 在 Windows 上调它）",
		Depends: "调用方装配注入（生产装配点 = `internal/install/win.System` 的 " +
			"`wireParentUnregisterARP`）",
		Why: "**订正（第六批合并轮）：这一条已经从「功能没迁」降级成「装配缺省」。**" +
			"真实现早就在 `internal/install/win/arp.go`（P4 第五块，薄转发 `HKCU` 下我们自己" +
			"写过的卸载条目，D4：免提权、只碰 `HKCU`），只是**本层拿不到它** —— " +
			"`internal/install/win` 已经 import 本层，反过来 import 它就是一个包环（Go 不允许）。" +
			"⇒ 正解是**调用方装配处注入**（已落地：`win.System` 覆盖本层 `Deps.UnregisterARP`），" +
			"**不是**在这里造第二份删除实现（D29）。本层 `System()` 留的那份是装配缺省，" +
			"没被注入时如实回 `NotMigratedError`（响亮），调用点照参考实现" +
			"`contextlib.suppress(Exception)` 的口径**吞掉**它（那一步本来就是尽力而为）"},
}

func NotMigratedFunctions() []string {
	out := make([]string, 0, len(NotMigratedModules))
	for _, item := range NotMigratedModules {
		out = append(out, item.Function)
	}
	return out
}

func NotMigratedIsEmpty() bool { return len(NotMigratedModules) == 0 }

func NotMigratedNames() string {
	return strings.Join(NotMigratedFunctions(), " / ")
}
