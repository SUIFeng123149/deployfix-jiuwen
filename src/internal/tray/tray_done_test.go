package tray

// v0.56.65：`Icon.Done()` 那一格是**给客户端壳的收尾信号**（"图标没了"）。
//
// 为什么它必须被验：壳卡在"等用户点退出"上时，如果托盘的消息循环先结束了，而壳收不到任何
// 信号，那就会留下一个**看不见也退不出**的客户端进程（用户只能去任务管理器杀）。
// 这个文件是**包内**测试（`tray_test` 那个外部包看不见未导出的发布者 `markDone`）。

import "testing"

func TestMarkDoneClosesDoneExactlyOnce(t *testing.T) {
	icon := newIcon("/tmp/tray-home", Actions{})
	select {
	case <-icon.Done():
		t.Fatal("刚建出来的图标不该已经「结束」")
	default:
	}
	icon.markDone()
	select {
	case <-icon.Done():
	default:
		t.Fatal("`markDone()` 之后 `Done()` 必须已经关上（否则壳等不到收尾信号）")
	}
	icon.markDone() // 重复调用不许 panic（`close` 不能来两次）
}

// 假件 / 手搓的图标（没有消息循环）⇒ `Done()` 回 nil（壳的 `select` 于是只等"用户点退出"）。
func TestDoneOnAHandMadeIconIsNil(t *testing.T) {
	var bare Icon
	if bare.Done() != nil {
		t.Error("没有消息循环的图标不该给出信号（否则壳会立刻以为「图标没了」）")
	}
	var none *Icon
	if none.Done() != nil {
		t.Error("nil 图标也要安全（回 nil）")
	}
	none.markDone() // nil 接收者不许 panic
}
