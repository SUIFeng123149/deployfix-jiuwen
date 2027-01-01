package capabilities_test

import (
	"fmt"
	"strings"
	"testing"

	"deployfix/src/internal/capabilities"
)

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
