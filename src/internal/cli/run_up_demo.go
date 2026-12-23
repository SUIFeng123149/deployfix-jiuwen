// `up demo` 的解析（v0.56.156）。
//
// 为什么解析放在 `commandUp` 而不是 `runDiagnose`：`diagnose demo` 不该也去落地样例
// （诊断一个不存在的路径，本来就该如实报「项目接入失败」）。只有 `up` 是「我要东西跑起来」，
// 才有理由替用户把样例准备好。
package cli

// demoLocation 把 `up` 的位置参数翻成样例目录。
//
// 返回 `("", false)` = 不是样例关键词（照旧按路径处理）；返回 `(dir, true)` = 样例已落地。
// 落地失败也返回 `("", false)` —— 让下游按原样路径报「项目接入失败」，
// 而不是在这里造一句只在此处出现的新错误（错在哪，由 intake 说实话）。
func demoLocation(deps Deps, location string) (string, bool) {
	if location == "" || deps.DemoProject == nil {
		return "", false
	}
	resolved, err := deps.DemoProject(location)
	if err != nil || resolved == "" {
		return "", false
	}
	return resolved, true
}
