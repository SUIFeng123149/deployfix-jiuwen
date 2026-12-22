//go:build !windows

package nativewindow

// 非 Windows 的 stub：单实例这一档**在这一平台上不存在**（第 ⓪ 档内嵌窗口本来就是 Windows
// 专有 —— 客户端壳在别的平台上进不到"我们持有窗口"那一档，也就没有窗口可以叫回来）。
//
// 三条口径（与 `singleinstance_windows.go` 签名逐字一致，于是调用方不用分平台）：
//
//	AcquireInstance   回"我是第一个"（**不报错**：单实例只是"多拦一次"，拿不到判定时
//	                  宁可少拦，也绝不能让用户"双击没反应"）；
//	IsFirst           恒 true（调用方那条"已经有别的实例"的分支永远不走）；
//	ActivateExisting  恒 false（"没找到窗口"是实话）。
func AcquireInstance(name string, dataPath string) *Instance {
	return &Instance{first: true, name: name, dataPath: dataPath}
}

// ActivateExisting：这一档没有"我们的窗口"可叫（恒 false）。
func (i *Instance) ActivateExisting(string) bool { return false }

// Release：非 Windows 上根本没有互斥体要放。
func (i *Instance) Release() {}
