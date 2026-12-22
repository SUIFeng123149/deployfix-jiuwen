package main

import (
	"testing"

	"deployfix/src/integrations/jiuwen/internal/sandboxadapter"
	"deployfix/src/internal/models"
	"deployfix/src/internal/tools"
)

func TestProductionSandboxGateWiring(t *testing.T) {
	ctx := tools.NewToolContext(models.ProjectProfile{Root: t.TempDir()},
		models.EnvFingerprint{}, t.TempDir())

	configureSandbox(ctx, func(string) string { return "" })
	if ctx.SandboxRunner != nil {
		t.Fatal("closed sandbox gate must not install an execution sink")
	}

	configureSandbox(ctx, func(key string) string {
		if key == "DEPLOYFIX_JIUWEN_SANDBOX" {
			return "1"
		}
		return ""
	})
	if ctx.SandboxRunner == nil {
		t.Fatal("open sandbox gate must install the production bridge")
	}
	if _, ok := ctx.SandboxRunner.(*sandboxadapter.BridgeRunner); !ok {
		t.Fatalf("unexpected sandbox runner %T", ctx.SandboxRunner)
	}
}
