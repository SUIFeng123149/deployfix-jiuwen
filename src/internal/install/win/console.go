package win

// `win_setup.attach_parent_console` —— **窗口版 exe 从命令行调用时接回父控制台**。
//
// 参考实现的原话（为什么要它）：Windows 上把安装器编成 GUI 程序（双击不弹黑框）后，
// `sys.stdout` 会是 `None`；从 cmd/PowerShell 调用时用
// `AttachConsole(ATTACH_PARENT_PROCESS)` 接回去，否则 `--dry-run`、`--json`
// 这些命令行用法看起来"什么都没输出"。
//
// ── 这一条以前是**未迁移登记**，本轮为什么能迁（登记订正，见 `notmigrated.go`）──────
//
// 原登记的理由是"`internal/winhost` 只有 `AllocConsole`（**另一个用途**：给无控制台的
// 进程开一个），没有 `AttachConsole` + 重开 `CONOUT$` 这条缝 ⇒ 薄转发不过去"。
// **实测核对（不是凭印象）**：`internal/winhost/console.go` 的 `GuiPrimitives`
// 五个原语（`ConsoleWindow` / `WindowVisible` / `AllocConsole` / `HideConsole` /
// `EnumerateWindows` …）里确实**没有** `AttachConsole`，而"接回父控制台"与
// "凭空开一个控制台"是 Win32 两个不同的调用（后者对命令行用法是**有害的**：
// 会多出一个空白控制台窗口）。⇒ 这里不是"第二实现"，是**唯一一处实现**：
// 平台原语（`systemStdoutPresent` / `systemAttachConsole`）住在
// `console_windows.go` / `console_other.go` 两个构建标签文件里，接在 `Deps` 上，
// 与 `registry_windows.go` 同一条口径（**只用标准库 `syscall`**，不新增模块依赖）。
//
// ── 两条短路**必须同序**（金标逐条冻）──────────────────────────────────────
//
//	① `os.name != "nt"`      → false（非 Windows 上什么都不做）
//	② `sys.stdout is not None` → false（**已经有输出通道就别动它**）
//
// 第 ② 条的 Go 对位写在 `Deps.StdoutPresent` 的注释里（`os.Stdout` 在 Go 里永不为 nil，
// 所以问的是一个**语义等价的问题**：本进程是不是已经有一个标准输出句柄）。
func AttachParentConsole(deps Deps) bool {
	if deps.OSName() != "nt" || deps.StdoutPresent() {
		return false
	}
	return deps.AttachConsole()
}
