package main

import (
	"os"
	"path/filepath"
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

func TestSandboxPythonIsDiscoveredFromInstalledRuntime(t *testing.T) {
	root := t.TempDir()
	python := filepath.Join(root, "python", "python.exe")
	if err := os.MkdirAll(filepath.Dir(python), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(python, []byte("fake"), 0o600); err != nil {
		t.Fatal(err)
	}
	env := map[string]string{"DEPLOYFIX_JIUWEN_RUNTIME_ROOT": root}
	got := sandboxPythonFromRuntime(func(key string) string { return env[key] })
	if got != python {
		t.Fatalf("sandbox python = %q, want %q", got, python)
	}
	explicit := filepath.Join(root, "explicit-python.exe")
	if err := os.WriteFile(explicit, []byte("fake"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := sandboxPythonFromRuntime(func(key string) string {
		if key == "DEPLOYFIX_JIUWEN_SANDBOX_PYTHON" {
			return explicit
		}
		return env[key]
	}); got != explicit {
		t.Fatalf("explicit sandbox python was ignored: %q", got)
	}
}

func TestSandboxCommandTimeoutIsBounded(t *testing.T) {
	upstream := map[string]string{"DEPLOYFIX_JIUWEN_SANDBOX_TIMEOUT": "1500"}
	if got := sandboxCommandTimeout(func(key string) string { return upstream[key] }); got != "90" {
		t.Fatalf("agent timeout leaked into sandbox bridge: %q", got)
	}
	if got := sandboxCommandTimeout(func(string) string { return "" }); got != "60" {
		t.Fatalf("default sandbox timeout = %q, want 60", got)
	}
}
