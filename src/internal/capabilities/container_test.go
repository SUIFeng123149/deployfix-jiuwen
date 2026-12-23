package capabilities_test

import (
	"fmt"
	"strings"
	"testing"

	"deployfix/src/internal/capabilities"
)

// 装配守卫：探测面**必须显式注入 runner**（§10.4 第 43 条 —— 忘了接注入点会让"假结论"静默生效：
// 兜底桩返回"命令在但守护进程不可达"，用户看到的是"docker 已安装，请先启动它"这种假话）。
//
// 金标冻不住装配（金标里 runner 永远是注入的），所以这条单独钉住。
func TestContainerCapsRequiresRunner(t *testing.T) {
	defer func() {
		recovered := recover()
		if recovered == nil {
			t.Fatal("没接 Runner 时应当 panic（装配缺口不许静默降级）")
		}
		if !strings.Contains(fmt.Sprint(recovered), "Runner") {
			t.Fatalf("panic 文案应当点明缺的是 Runner：%v", recovered)
		}
	}()
	_, _ = capabilities.ContainerCaps(capabilities.ContainerDeps{})
}

// 后端表的**顺序**是契约（选择顺序 = "第一个守护进程可用的"，候选表顺序也是它），而金标里的
// `load_backends_table` 走 `CanonicalString`（键排序）看不出顺序 —— 这里单独钉死。
//
// 顺序由 TOML 元数据按文件顺序取（不靠 Go map 迭代）；这条断言同时是"表被重排"的报警器。
func TestLoadBackendsKeepsFileOrder(t *testing.T) {
	got := capabilities.LoadBackends().Keys
	want := []string{"docker", "podman", "nerdctl", "remote"}
	if len(got) != len(want) {
		t.Fatalf("后端表项数不对：got %v want %v", got, want)
	}
	for index := range want {
		if got[index] != want[index] {
			t.Fatalf("后端表顺序不对（顺序即选择优先级）：got %v want %v", got, want)
		}
	}
}
