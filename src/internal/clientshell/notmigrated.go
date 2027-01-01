package clientshell

import "deployfix/src/internal/pyjson"

type NotMigratedError struct {
	// What 是哪一件事（用户能看懂的一句）。
	What  string
	Where string
	Why   string
}

func (e *NotMigratedError) Error() string {
	return "这一步没做（未迁移）：" + e.What + " —— 参考实现 " + e.Where + "；" + e.Why
}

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

func NotMigratedNames() []string {
	out := make([]string, 0, len(NotMigratedModules))
	for _, item := range NotMigratedModules {
		out = append(out, item.Where)
	}
	return out
}

func NotMigratedIsEmpty() bool { return len(NotMigratedModules) == 0 }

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
