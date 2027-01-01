package tools

import (
	"testing"

	"deployfix/src/internal/models"
	"deployfix/src/internal/pyjson"
)

func sandboxProbeCtx(t *testing.T) *ToolContext {
	t.Helper()
	root := t.TempDir()
	ctx := NewToolContext(models.ProjectProfile{Root: root, DeployMethod: "script"}, models.NewEnvFingerprint(), root)
	ctx.Config = map[string]any{"approval": map[string]any{"tier2": "auto"}}
	ctx.RequireOwnedProbe = true
	ctx.OwnedProbe = func(int) (bool, string) { return false, "宿主端口不可见（沙箱内运行）" }
	return ctx
}

func TestVerifyProbeAcceptsSandboxInternalHTTP200(t *testing.T) {
	ctx := sandboxProbeCtx(t)
	ctx.SandboxHTTPProbe = func(port int, path string) (bool, string) {
		if port != 18091 || path != "/" {
			t.Fatalf("unexpected probe target port=%d path=%q", port, path)
		}
		return true, "沙箱内 HTTP 可达（SANDBOX_HTTP_STATUS=200）"
	}
	result := VerifyProbe(sandboxProbeDeps(t), pyjson.NewObjectFrom(
		pyjson.F("port", 18091), pyjson.F("url", "http://127.0.0.1:18091/")), ctx)
	if !result.OK {
		t.Fatalf("sandbox HTTP 200 must verify: %+v", result)
	}
	if result.Data == nil {
		t.Fatalf("sandbox verification must carry execution_plane data")
	}
}

func TestVerifyProbeRejectsSandboxInternalFailure(t *testing.T) {
	ctx := sandboxProbeCtx(t)
	ctx.SandboxHTTPProbe = func(int, string) (bool, string) {
		return false, "沙箱内 HTTP 不可达（exit=1）"
	}
	result := VerifyProbe(sandboxProbeDeps(t), pyjson.NewObjectFrom(
		pyjson.F("port", 18091), pyjson.F("url", "http://127.0.0.1:18091/")), ctx)
	if result.OK {
		t.Fatalf("failed sandbox probe must not be reported healthy: %+v", result)
	}
}

type sandboxProbeVerifyFake struct{ scriptEvidenceFake }

func (sandboxProbeVerifyFake) ExecutedScript([]models.HealthTarget, string, string) (bool, []string, error) {
	return false, []string{"no port target"}, nil
}

func sandboxProbeDeps(t *testing.T) Deps {
	t.Helper()
	return Deps{Verify: sandboxProbeVerifyFake{}}
}
