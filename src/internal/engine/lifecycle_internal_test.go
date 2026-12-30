package engine

import "testing"

func TestPackagedPortOverrideTakesPriorityOnlyForAutomaticStart(t *testing.T) {
	calls := []int{}
	free := func(_ string, port int) bool {
		calls = append(calls, port)
		return true
	}

	if got := chooseStartPort(free, "127.0.0.1", 0, 19188); got != 19188 {
		t.Fatalf("打包启动器端口应优先：got %d", got)
	}
	if len(calls) != 1 || calls[0] != 19188 {
		t.Fatalf("应只探测启动器指定端口：%v", calls)
	}

	if got := chooseStartPort(free, "127.0.0.1", 8988, 19188); got != 0 {
		t.Fatalf("显式 CLI 端口应保留原有顺延语义：got %d", got)
	}
}
