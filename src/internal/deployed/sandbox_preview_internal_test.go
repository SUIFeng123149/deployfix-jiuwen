package deployed

import (
	"os"
	"strings"
	"testing"

	"deployfix/src/internal/procs"
	"deployfix/src/internal/registry"
)

func sandboxPreviewItem(url, root string) *registry.Item {
	item := registry.NewItem(registry.Deployed)
	item.Set("id", "sbx-1")
	item.Set("name", "sandbox-app")
	item.Set("form", "local")
	item.Set("root", root)
	item.Set("port", 5000)
	item.Set("url", url)
	return item
}

func sandboxPreviewEnv() Env {
	return Env{Deps: Deps{
		Home:      os.TempDir(),
		ProcDeps:  procs.Deps{Alive: func(int) bool { return false }},
		PortOpen:  func(int) bool { return false },
		Listeners: func() []Listener { return nil },
	}}
}

func TestStatusDoesNotCallSandboxPreviewStopped(t *testing.T) {
	item := sandboxPreviewItem("http://5000-app.localhost:8080/", t.TempDir())
	env := sandboxPreviewEnv()
	env.URLProbe = func(raw string) bool { return true }

	got := env.Status(item, nil, nil)
	if got["state"] != "running" {
		t.Fatalf("沙箱预览地址可达时应为 running，实际 %v：%v", got["state"], got["detail"])
	}
	detail := strOf(got["detail"])
	if !strings.Contains(detail, "沙箱预览") || !strings.Contains(detail, "5000-app.localhost:8080") {
		t.Fatalf("running detail 应说明验证了沙箱预览地址：%q", detail)
	}
	if strings.Contains(detail, "127.0.0.1:5000 都没响应") {
		t.Fatalf("running detail 不应再报告宿主机端口失败：%q", detail)
	}
}

func TestStatusSandboxPreviewUnreachableIsUnknownNotStopped(t *testing.T) {
	item := sandboxPreviewItem("http://5000-app.localhost:8080/", t.TempDir())
	env := sandboxPreviewEnv()
	env.URLProbe = func(raw string) bool { return false }

	got := env.Status(item, nil, nil)
	if got["state"] == "stopped" {
		t.Fatalf("沙箱服务不能被宿主机端口判成 stopped：%v", got)
	}
	if got["state"] != "unknown" {
		t.Fatalf("预览地址不可达时状态应为 unknown，实际 %v：%v", got["state"], got["detail"])
	}
	detail := strOf(got["detail"])
	if !strings.Contains(detail, "沙箱") || !strings.Contains(detail, "不能用宿主机") {
		t.Fatalf("unknown detail 应说明沙箱探活限制：%q", detail)
	}
}

func TestStatusHostLocalServiceStillUsesHostPortProbe(t *testing.T) {
	item := sandboxPreviewItem("http://localhost:5000/", t.TempDir())
	env := sandboxPreviewEnv()
	env.URLProbe = func(raw string) bool {
		t.Fatalf("普通宿主机服务不应走沙箱预览探针：%q", raw)
		return true
	}

	got := env.Status(item, nil, nil)
	if got["state"] != "stopped" {
		t.Fatalf("普通宿主机服务停着时应仍为 stopped，实际 %v：%v", got["state"], got["detail"])
	}
}
