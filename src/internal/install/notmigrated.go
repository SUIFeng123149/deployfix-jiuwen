package install

import "strings"

// NotMigratedError 是**响亮**的"这一步没做"（不是静默返回成功值的桩）。
//
// 为什么要一个专门的错误类型（而不是 `errors.New`）：金标与真机验收要能**断言**
// "这条路走到的确实是未迁移，而不是恰好也失败了" —— 文本会漂，类型不会。
type NotMigratedError struct {
	// Function 是参考实现里的函数名（**逐字**，便于在 Python 侧搜到）。
	Function string
	// Depends 是它依赖的、还没迁的模块 / 面。
	Depends string
	// Why 是"为什么不在这里自造一个替代品"。
	Why string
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

// NotMigrated 是一行"未迁移"登记。
type NotMigrated struct {
	// Function 是参考实现里的函数名（**逐字**）。
	Function string
	// Depends 是它依赖的、还没迁的模块 / 面。
	Depends string
	// Why 是"为什么不在这里自造一个替代品"。
	Why string
}

// NotMigratedModules 是**这一层还没迁移的参考实现面**（诚实登记，别让它隐身）。
//
// 判据（D29）：参考实现里那几段要么依赖**别的还没迁的模块**、要么是"改用户环境"那一类
// 动作（D4：提权 / 改环境只给命令，不代跑）。自造一个替代品 = 造一条参考实现里
// 不存在的判据。所以这里如实登记，**绝不静默返回一个成功值**。
//
// **第十二批 V 轨销账两条**（这条表**变短了**，理由写在明处）：
//
//	· `client_installer._make_shortcut / _shortcut_paths / desktop_dir` —— **已落地**
//	  （`internal/install/shortcut.go` + `client.go::ClientMakeShortcut`，真机回读
//	  `.lnk` 的目标路径；越界写挂在 **新闸门** `DEPLOYFIX_INSTALL_ALLOW_SHORTCUT` +
//	  子进程闸门上，判据在 `acceptance/64`）；
//	· `installer.provision_runtime_with_uv` —— **已落地**（`ProvisionRuntimeWithUV`，
//	  真起 `uv` 子进程，闸门挂在子进程那道生产原语上）＋ 配套的金标用例
//	  （`eng_provision_uv` / `eng_install_from_uv`）。
//
// **第十七批 T1/T2 轨再销账一条**（2026-10-08）：
//
//	· `installer.main / client_installer.main`（两个 CLI **进程入口**）—— **已落地**：
//	  `src/cmd/deployfix-installer`（对标 `python -m deployfix.installer`）与
//	  `src/cmd/deployfix-client-installer`（对标 `python -m deployfix.client_installer`），
//	  两个命令体（`RunEngineMain` / `RunClientMain`）早在包内，缺的只是入口那五步
//	  （折 environ / 折配置路径 / `System(...)` 装配 / `ui.SafeWriter` 接符号降级 /
//	  `os.Exit`）。**旧登记里那句举证是错的**：它写"`harden_streams` / `safe_print`
//	  在 Go 侧还没有对位实现（`internal/` 全树 grep 零命中）"—— 真对位物一直在
//	  `internal/ui`，只是**名字不同**（`SafePrint` / `SafeText`；按旧名字 grep 当然零命中）。
//
// 剩下的那一条**不是"忘了"**：它**已经降级成装配缺省**（真实现早在
// `internal/install/win/arp.go`，父层拿不到它是因为包环 ⇒ 由调用方装配处注入）。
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

// NotMigratedFunctions 返回登记在案的函数名清单（金标 / 验收按它点名）。
func NotMigratedFunctions() []string {
	out := make([]string, 0, len(NotMigratedModules))
	for _, item := range NotMigratedModules {
		out = append(out, item.Function)
	}
	return out
}

// NotMigratedIsEmpty 让"归零"**可断言**（现在还不是空的 —— 上面那张表逐项都有名字）。
func NotMigratedIsEmpty() bool { return len(NotMigratedModules) == 0 }

// NotMigratedNames 把登记表折成一行（验收打印用）。
func NotMigratedNames() string {
	return strings.Join(NotMigratedFunctions(), " / ")
}
