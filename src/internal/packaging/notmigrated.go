package packaging

import "deployfix/src/internal/pyjson"

// 未迁移登记（**响亮的、可断言的**）——P4 第四块把 `client_packaging.py` 的"造产物"这一面
// 迁完了，下面两件事**故意没做**（理由逐条写在这里）。
//
// 与 `internal/install/notmigrated.go` 同一条纪律：**一个都不许有"静默返回成功值"的桩**。
// `NotMigratedClientNames()` 让"有几条没迁"可被单测 / 验收读到。

// NotMigratedError 表示"这一步故意没做"，并且**点名**该去哪儿找参考实现。
type NotMigratedError struct {
	// What 是哪一件事（用户能看懂的一句）。
	What string
	// Where 是参考实现里的落点（模块 + 函数）。
	Where string
	// Why 是为什么不自造（一句话）。
	Why string
}

func (e NotMigratedError) Error() string {
	return "这一步没做（未迁移）：" + e.What + " —— 参考实现 " + e.Where + "；" + e.Why
}

// NotMigratedClientDiagnostics 是客户端产物面的未迁移登记（供验收打印）。
func NotMigratedClientDiagnostics() *pyjson.Object {
	items := make([]any, 0, len(NotMigratedClient))
	for _, item := range NotMigratedClient {
		items = append(items, pyjson.NewObjectFrom(
			pyjson.F("what", item.What),
			pyjson.F("where", item.Where),
			pyjson.F("why", item.Why),
		))
	}
	return pyjson.NewObjectFrom(
		pyjson.F("count", len(NotMigratedClient)),
		pyjson.F("items", items),
	)
}
