package packaging

import "deployfix/src/internal/pyjson"

type NotMigratedError struct {
	// What 是哪一件事（用户能看懂的一句）。
	What  string
	Where string
	Why   string
}

func (e NotMigratedError) Error() string {
	return "这一步没做（未迁移）：" + e.What + " —— 参考实现 " + e.Where + "；" + e.Why
}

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
