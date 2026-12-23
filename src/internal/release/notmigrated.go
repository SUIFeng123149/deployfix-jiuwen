package release

// NotMigratedModules 是**这一层还没迁移的参考实现面**（诚实登记，别让它隐身）。
//
// 每一项都点名"参考实现里的哪个函数 + 它依赖哪个还没迁的模块"，并由
// `NotMigratedIsEmpty()` 让"归零"**可断言**（本包没有同名的单测：判据在
// `src/acceptance/41` ⑤.1 —— 那条断言的是"表非空"，销账时必须**同时**翻它）。
//
// # 这一轮（P4 第十一块）销掉的五条
//
// 参考实现 `release.py` 的"应用更新"那 600+ 行已经整块落地（`apply.go`）：
//
//	release._stage_and_probe（zip 那条路）      → `FS.ExtractZip`（生产转发 `internal/install.ExtractZip`）
//	release.apply_update                        → `ApplyUpdate` + `ClientInstallBridge`
//	release._prepare_deferred_apply / _deferred_script_text → `PrepareDeferredApply` / `DeferredScriptText`
//	release.apply_appimage_update               → `ApplyAppImageUpdate`
//	release.apply_deb_update                    → `ApplyDebUpdate`（转发 `internal/install/linux.InspectDeb`）
//
// **绝不静默返回一个成功值**这条口径没有变：`ApplyUpdate` 的 `Installer` 没被注入时
// **响亮回「安装动作未接线」**（理由见 `apply.go` 文件头"有意差异 ①"），
// 而不是回落到一条没被注入面覆盖的真装路径。
//
// # 仍然留着的那一条（**订正：不是"功能没写"，是"入口没接"**）
//
// `release.main` / `release_repo.main` 的**命令体**从来就落在包内可调用入口
// （`release.RunMain` / `release.RunMainRepo`：参数解析 + 文案 + 退出码）。
//
// **2026-10-08 销账（第十七批 · T1 轨）**：缺的那一面**进程入口**已经补上 ——
// `src/cmd/deployfix-release`（对标 `python -m deployfix.release`）与
// `src/cmd/deployfix-release-repo`（对标 `python -m deployfix.release_repo`），
// 控制台适配走 `internal/ui.SafeWriter`（符号降级那一半的真对位物，见
// `internal/ui/console.go:147 SafePrint` / `internal/ui/encoding.go:50 SafeText`；
// `harden_streams` 那一半按 `internal/ui.NotNeededSteps` 的口径**不需要**）。
//
// **旧登记里那句举证是错的**：它写"`grep -rn 'harden_streams\|safe_print' internal/`
// 零命中"⇒"Go 侧还没有对位实现"。真对位物一直在 `internal/ui`，只是**名字不同**
// （Go 侧叫 `SafePrint` / `SafeText` / `SafeWriter`）—— 按名字 grep 当然零命中。
// 借这次销账把这条口径订正掉：**"按名字 grep 不到"不等于"没有对位物"**。
//
// 于是这张表**归零**了。它**不是**"把欠账藏起来"：`NotMigratedIsEmpty()` 现在回真，
// 判据在 `src/acceptance/41` ⑤.1（销账那一条必须**同时**翻那里，否则"表空了"反而红）。
var NotMigratedModules = []NotMigrated{}

// NotMigrated 是一行"未迁移"登记。
type NotMigrated struct {
	// Function 是参考实现里的函数名（**逐字**，便于在 Python 侧搜到）。
	Function string
	// Depends 是它依赖的、还没迁的模块 / 面。
	Depends string
	// Why 是"为什么不在这里自造一个替代品"。
	Why string
}

// NotMigratedFunctions 返回登记在案的函数名清单（金标 / 验收按它点名）。
func NotMigratedFunctions() []string {
	out := make([]string, 0, len(NotMigratedModules))
	for _, item := range NotMigratedModules {
		out = append(out, item.Function)
	}
	return out
}

// NotMigratedIsEmpty 让"归零"**可断言**（2026-10-08 之后它回真 —— "入口没接"那一条
// 已随 `src/cmd/deployfix-release` / `deployfix-release-repo` 销账，见上面的说明段）。
func NotMigratedIsEmpty() bool { return len(NotMigratedModules) == 0 }
