package clientshell

import "deployfix/src/internal/pyjson"

// 未迁移登记（**响亮的、可断言的**）—— P4 第四块只做"客户端壳"这一层，
// 下面这几件事**故意没做**，理由逐条写在这里（不是忘了，也不是做不了）：
//
//	① 真 pywebview 绑定：Go 没有 `webview` 这个包（Python 侧的 WebView2 壳）。
//	   生产 `Webview.Available()` **如实回 false** ⇒ 降级链自动落到第 ② / ③ 档
//	   （这正是 `client.py` 设计降级链的意图），**不假装**有一个原生窗。
//	② pystray 托盘：同上（可选依赖）。生产 `Tray` 回 `*NotMigratedError`；
//	   `run_tray` 的措辞会变成"托盘不可用（…）"——**响亮**，不是静默成功。
//
// **一个都不许有"静默返回成功值"的桩**：①②回 `*NotMigratedError`（非 nil error），
// `NotMigratedFunctions()` 让"有几条没迁"可被单测 / 验收读到。
//
// **2026-10-08 销账一条**（第十七批 · T4 轨）：原第 ③ 条"托盘菜单里的「导出诊断包」"已落地 ——
// `internal/tray` 的 `Menu()` 三项（打开界面 / 导出诊断包 / 退出）与 `Actions.Diag`，
// 菜单体接在 `internal/clientshell/closing.go` 的 `Shell.exportDiag`，
// 生产闭包由 `internal/cli` 的 `clientDiagExport` 经 `ShellOptions.DiagExport` 装上
// （复用 `systemDiag` 已装配的 `DiagCollect` / `DiagWrite`，落点 = 进程 cwd，与参考实现
// `Path.cwd()` 一致；异常**不吞** —— 参考实现那边是 `contextlib.suppress(Exception)`）。
// 于是本表 4 条 → 3 条。
//
// **2026-10-08 再销账一条**（第十七批 · T5 轨）：原第 ③ 条"`cmd/deployfix` 的无参数默认动作"
// 也**从来不是缺口** —— 那两句话**都错**，逐条订正：
//   - 参考实现的 `cli/main.py:51` 是 `typer.Typer(help=…, no_args_is_help=True)`，**全文件没有
//     `@app.callback`**（只有 `config` 子组有一个），⇒ typer 树根本**没有**"无参数起壳"的默认回调；
//     它的"裸跑起壳"在**上一层**：`__main__.py:36 if len(sys.argv) == 1:` 才 import `ClientShell`
//     并 `run(window=True, check_update=True)`，否则转交 `cli.main.app`。而 Python 版装出来的客户端
//     exe 恰恰就是 `__main__.py`（`client_packaging.py:139-141 entry = root / "__main__.py"`，
//     `:184` 以绝对路径写进 PyInstaller spec）⇒ **双击那条路本来就是"无参数起壳"**。
//   - Go 侧把这两件事**有意拆成两个二进制**：`src/cmd/deployfix` 是**控制台 CLI**（无参数时按冻结树
//     的 `no_args_is_help=true` 打帮助，与参考 `cli/main.py` **逐字节对平**，金标
//     `src/testdata/golden/cli/expected.json` 的 `help_top` 钉着；解析层
//     `src/internal/cli/parse.go:53-57`）；`src/cmd/deployfix-client` 才是**产品入口**
//     （`-H=windowsgui`），它的 `clientArgv`（`src/cmd/deployfix-client/main.go:173-181`）在无参数时
//     补 `"client"`、首 token 以 `-` 开头时也补 —— **这就是参考 `__main__.py:36` 那条起壳路径**，
//     与之配套的还有 `productGateDefaults()`（只在这条交互路上补闸门缺省）。
//   ⇒ 该条从登记表里**销掉**（它不是"没做"，是"按另一条路做了"），于是本表 3 条 → 2 条。

// NotMigratedError 表示"这一步故意没做"，并且**点名**该去哪儿找参考实现。
type NotMigratedError struct {
	// What 是哪一件事（用户能看懂的一句）。
	What string
	// Where 是参考实现里的落点（模块 + 函数）。
	Where string
	// Why 是为什么不自造（一句话）。
	Why string
}

func (e *NotMigratedError) Error() string {
	return "这一步没做（未迁移）：" + e.What + " —— 参考实现 " + e.Where + "；" + e.Why
}

// NotMigratedModules 是未迁移清单（**逐项点名**；顺序稳定，便于断言）。
var NotMigratedModules = []NotMigratedError{
	{
		What:  "真 pywebview 原生窗（第 ① 档）",
		Where: "`client._open_window` / `webview.create_window`（Python 的 WebView2 壳）",
		Why:   "Go 侧没有 webview 绑定；生产 `Webview.Available()` 如实回 false，降级链自动落到浏览器 / 打印 URL 两档",
	},
	{
		What:  "pystray 托盘",
		Where: "`client._run_tray`（打开界面 / 导出诊断包 / 退出 三个菜单项）",
		Why:   "可选依赖且是 GUI 事件循环；生产 `Tray` 回 NotMigratedError，`run_tray` 如实提示「托盘不可用（…）」",
	},
}

// NotMigratedFunctions 是未迁移清单里的"哪一件事"（可断言）。
func NotMigratedFunctions() []string {
	out := make([]string, 0, len(NotMigratedModules))
	for _, item := range NotMigratedModules {
		out = append(out, item.What)
	}
	return out
}

// NotMigratedNames 是未迁移清单里"参考实现落点"（可断言）。
func NotMigratedNames() []string {
	out := make([]string, 0, len(NotMigratedModules))
	for _, item := range NotMigratedModules {
		out = append(out, item.Where)
	}
	return out
}

// NotMigratedIsEmpty 让"归零"可被断言（这一层**不空**，所以是 false）。
func NotMigratedIsEmpty() bool { return len(NotMigratedModules) == 0 }

// NotMigratedConstants 把未迁移登记交给金标 / 验收对账。
func NotMigratedConstants() *pyjson.Object {
	items := make([]any, 0, len(NotMigratedModules))
	for _, item := range NotMigratedModules {
		items = append(items, pyjson.NewObjectFrom(
			pyjson.F("what", item.What),
			pyjson.F("where", item.Where),
			pyjson.F("why", item.Why),
		))
	}
	return pyjson.NewObjectFrom(
		pyjson.F("count", len(NotMigratedModules)),
		pyjson.F("items", items),
	)
}
