package tray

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
