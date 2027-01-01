package jiuwenbridge

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestProbeParsesStatusAndDoesNotRunAgents(t *testing.T) {
	runtimeDir := t.TempDir()
	python := filepath.Join(runtimeDir, "python.exe")
	mcp := filepath.Join(runtimeDir, "deployfix-mcp.exe")
	writeTestFile(t, python)
	writeTestFile(t, mcp)
	if err := os.MkdirAll(filepath.Join(runtimeDir, "ojw"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(runtimeDir, "ojw", "runtime.py"))
	var gotArgs []string
	var gotEnv []string
	bridge := New(Options{
		Python: python, RuntimeDir: runtimeDir, MCP: mcp,
		Environ: func() []string { return []string{"DEPLOYFIX_HOME=" + runtimeDir} },
		Start: func(_ context.Context, name string, args []string, env []string,
			out io.Writer) (Process, error) {
			if name != python {
				t.Fatalf("Python 路径 %q，期望 %q", name, python)
			}
			gotArgs = append([]string{}, args...)
			gotEnv = append([]string{}, env...)
			_, _ = io.WriteString(out, `{"event":"status","status":"ready","installed":true,"model_configured":true,"model":"demo","api_base":"https://example.invalid/v1","mcp_available":true,"mcp_path":"`+filepath.ToSlash(mcp)+`","agents":{"enabled":true,"invoked":false,"mode":"degraded","status":"unknown"},"sandbox":{"enabled":true,"available":false,"detail":"external"},"memory":{"enabled":false,"available":false,"detail":"disabled"}}`+"\n")
			return &fakeProcess{}, nil
		},
	})

	status := bridge.Probe(context.Background())

	if status.Status != StatusReady || !status.ModelConfigured || !status.Installed {
		t.Fatalf("探测结果不对：%+v", status)
	}
	if !status.MCPAvailable || filepath.Clean(status.MCPPath) != filepath.Clean(mcp) {
		t.Fatalf("MCP 可执行文件存在时应报告可用：%+v", status)
	}
	if strings.Join(gotArgs, " ") !=
		"-m ojw.runtime probe --binary "+mcp {
		t.Fatalf("探测参数不对：%v", gotArgs)
	}
	if got := envMap(gotEnv)["PYTHONPATH"]; got != runtimeDir {
		t.Fatalf("探测未使用运行时 PYTHONPATH：%q，期望 %q", got, runtimeDir)
	}
	if status.ProjectVerdict != "not_run" {
		t.Fatalf("仅探测时项目结论应为 not_run，实际 %q", status.ProjectVerdict)
	}
}

func TestRuntimeSelectionWinsOverStaleInheritedExecutablePaths(t *testing.T) {
	expected := t.TempDir()
	stale := t.TempDir()
	for _, dir := range []string{expected, stale} {
		if err := os.MkdirAll(filepath.Join(dir, "python"), 0o755); err != nil {
			t.Fatal(err)
		}
		writeTestFile(t, filepath.Join(dir, "python", "python.exe"))
		writeTestFile(t, filepath.Join(dir, "deployfix-mcp.exe"))
	}
	bridge := New(Options{
		RuntimeDir: expected,
		Python:     filepath.Join(stale, "python", "python.exe"),
		MCP:        filepath.Join(stale, "deployfix-mcp.exe"),
		Environ: func() []string {
			return []string{
				"DEPLOYFIX_JIUWEN_RUNTIME=" + expected,
				"DEPLOYFIX_JIUWEN_PYTHON=" + filepath.Join(stale, "python", "python.exe"),
				"DEPLOYFIX_JIUWEN_MCP_BIN=" + filepath.Join(stale, "deployfix-mcp.exe"),
			}
		},
	})
	python, runtimeDir, mcp, err := bridge.paths()
	if err != nil {
		t.Fatal(err)
	}
	if runtimeDir != expected ||
		python != filepath.Join(expected, "python", "python.exe") ||
		mcp != filepath.Join(expected, "deployfix-mcp.exe") {
		t.Fatalf("stale executable paths escaped runtime selection: %q %q %q",
			python, runtimeDir, mcp)
	}
	bridge.opts.Python = filepath.Join(stale, "python.exe")
	bridge.opts.MCP = filepath.Join(expected, "deployfix-mcp.exe")
	if python, _, _, err := bridge.paths(); err != nil ||
		python != filepath.Join(expected, "python", "python.exe") {
		t.Fatalf("explicit stale Python must be replaced by runtime Python: %q %v",
			python, err)
	}
	bridge.opts.Python = filepath.Join(expected, "python", "python.exe")
	bridge.opts.MCP = filepath.Join(stale, "deployfix-mcp.exe")
	if _, _, mcp, err := bridge.paths(); err != nil ||
		mcp != filepath.Join(expected, "deployfix-mcp.exe") {
		t.Fatalf("explicit stale MCP must be replaced by runtime MCP: %q %v",
			mcp, err)
	}
}

func TestPythonImportCheckUsesTheSelectedRuntimePackage(t *testing.T) {
	runtimeDir := t.TempDir()
	python := filepath.Join(runtimeDir, "python", "python.exe")
	if err := os.MkdirAll(filepath.Dir(python), 0o755); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, python)
	writeTestFile(t, filepath.Join(runtimeDir, "deployfix-mcp.exe"))
	var gotArgs, gotEnv []string
	bridge := New(Options{
		RuntimeDir: runtimeDir,
		Environ: func() []string {
			return []string{
				"DEPLOYFIX_HOME=" + runtimeDir,
				"PYTHONPATH=D:\\stale-runtime",
				"PYTHONHOME=D:\\stale-python",
			}
		},
	})
	bridge.startProcess = func(_ context.Context, name string, args []string,
		runtime string, project []string, authorizer *sessionAuthorizer,
	) (*outputStreams, error) {
		if name != python {
			t.Fatalf("import check used %q, want %q", name, python)
		}
		gotArgs = append([]string(nil), args...)
		cmd := bridge.runtimeCommand(
			context.Background(), name, args, runtime, project, authorizer)
		gotEnv = append([]string(nil), cmd.Env...)
		return &outputStreams{
			stdout: io.NopCloser(strings.NewReader("")),
			stderr: io.NopCloser(strings.NewReader("")),
			wait:   func() error { return nil },
			kill:   func() error { return nil },
		}, nil
	}
	if err := bridge.verifyPythonImport(python, runtimeDir); err != nil {
		t.Fatal(err)
	}
	if len(gotArgs) != 2 ||
		!strings.Contains(gotArgs[1], "sys.path.insert") ||
		!strings.Contains(gotArgs[1], strconv.Quote(runtimeDir)) ||
		!strings.Contains(gotArgs[1], "import ojw.runtime") {
		t.Fatalf("unexpected import check: %v", gotArgs)
	}
	env := envMap(gotEnv)
	if env["PYTHONPATH"] != runtimeDir ||
		env["DEPLOYFIX_JIUWEN_RUNTIME_ROOT"] != runtimeDir {
		t.Fatalf("import check resolved another runtime: %v", env)
	}
	if _, present := env["PYTHONHOME"]; present {
		t.Fatal("inherited PYTHONHOME must not override the bundled runtime")
	}
}

func TestEnginePrefersInstallRuntimeOverAdjacentTemplate(t *testing.T) {
	root := t.TempDir()
	bin := filepath.Join(root, "app", "DeployFix")
	installed := filepath.Join(root, ".runtime")
	if err := os.MkdirAll(filepath.Join(installed, "ojw"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(installed, "python"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(installed, "ojw", "runtime.py"))
	writeTestFile(t, filepath.Join(installed, "python", "python.exe"))
	writeTestFile(t, filepath.Join(installed, "deployfix-mcp.exe"))
	original := executablePath
	executablePath = func() (string, error) {
		return filepath.Join(bin, "DeployFix.exe"), nil
	}
	t.Cleanup(func() { executablePath = original })
	bridge := New(Options{Environ: func() []string { return nil }})
	python, selected, mcp, err := bridge.paths()
	if err != nil {
		t.Fatal(err)
	}
	if !sameTestPath(selected, installed) ||
		!sameTestPath(python, filepath.Join(installed, "python", "python.exe")) ||
		!sameTestPath(mcp, filepath.Join(installed, "deployfix-mcp.exe")) {
		t.Fatalf("engine selected template runtime instead of install root: %q %q %q",
			python, selected, mcp)
	}
}

func sameTestPath(left, right string) bool {
	return strings.EqualFold(filepath.Clean(left), filepath.Clean(right))
}

func TestEngineFindsRuntimeUnpackedBesideInstalledExecutable(t *testing.T) {
	root := t.TempDir()
	bin := filepath.Join(root, "app", "DeployFix")
	installed := filepath.Join(bin, "jiuwen")
	if err := os.MkdirAll(filepath.Join(installed, "ojw"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(installed, "python"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(installed, "ojw", "runtime.py"))
	writeTestFile(t, filepath.Join(installed, "python", "python.exe"))
	writeTestFile(t, filepath.Join(installed, "deployfix-mcp.exe"))
	original := executablePath
	executablePath = func() (string, error) {
		return filepath.Join(bin, "DeployFix.exe"), nil
	}
	t.Cleanup(func() { executablePath = original })
	bridge := New(Options{Environ: func() []string { return nil }})
	python, selected, mcp, err := bridge.paths()
	if err != nil {
		t.Fatal(err)
	}
	if !sameTestPath(selected, installed) ||
		!sameTestPath(python, filepath.Join(installed, "python", "python.exe")) ||
		!sameTestPath(mcp, filepath.Join(installed, "deployfix-mcp.exe")) {
		t.Fatalf("installed runtime beside executable was not selected: %q %q %q",
			python, selected, mcp)
	}
}

func TestProbeRunsOneRealModelRequestAndNeverReturnsTheSecret(t *testing.T) {
	runtimeDir := t.TempDir()
	python := filepath.Join(runtimeDir, "python.exe")
	mcp := filepath.Join(runtimeDir, "deployfix-mcp.exe")
	writeTestFile(t, python)
	writeTestFile(t, mcp)
	const secret = "sk-probe-secret"
	var calls int
	bridge := New(Options{
		Python: python, RuntimeDir: runtimeDir, MCP: mcp,
		Environ: func() []string { return nil },
		LoadConfig: func() map[string]any {
			return map[string]any{"llm": map[string]any{
				"providers": []map[string]any{{
					"name": "api", "base_url": "https://example.invalid/v1",
					"model": "demo", "api_key": secret, "priority": int64(1),
				}},
			}}
		},
		ProbeModel: func(model, baseURL, key string) error {
			calls++
			if model != "demo" || baseURL != "https://example.invalid/v1" || key != secret {
				t.Fatalf("unexpected selected model: %q %q %q", model, baseURL, key)
			}
			return errors.New("HTTP 401: key " + key + " rejected")
		},
		Start: func(_ context.Context, _ string, _ []string, _ []string,
			out io.Writer) (Process, error) {
			_, _ = io.WriteString(out, `{"event":"status","status":"ready","installed":true,"model_configured":true,"model":"demo","api_base":"https://example.invalid/v1","model_verified":false,"mcp_available":true,"agents":{"enabled":true,"invoked":false,"mode":"live","status":"ready"}}`+"\n")
			return &fakeProcess{}, nil
		},
	})
	status := bridge.Probe(context.Background())
	if calls != 1 || status.ModelVerified || !status.ModelConfigured {
		t.Fatalf("probe should make one real request and preserve auth failure: %+v calls=%d", status, calls)
	}
	if strings.Contains(status.ModelVerifyDetail, secret) ||
		!strings.Contains(status.ModelVerifyDetail, "HTTP 401") {
		t.Fatalf("probe detail must explain failure without leaking the key: %q", status.ModelVerifyDetail)
	}
}

func TestParseProbeIgnoresLogNoiseAndKeepsLatestStatus(t *testing.T) {
	text := strings.Join([]string{
		"WARNING: frozen runtime imported a local module",
		`{"event":"status","status":"unavailable","detail":"bootstrap warning"}`,
		"Traceback (most recent call last):",
		"  File \"<runtime>\", line 1",
		`{"event":"status","status":"ready","installed":true,"model_configured":true}`,
		"probe finished",
	}, "\n")

	status, err := parseProbe(text)
	if err != nil {
		t.Fatalf("parseProbe rejected valid status amid log noise: %v", err)
	}
	if status.Status != StatusReady || !status.Installed || !status.ModelConfigured {
		t.Fatalf("parseProbe did not preserve the latest status: %+v", status)
	}
}

func TestBridgeEnvironmentIsolatesBundledPython(t *testing.T) {
	root := t.TempDir()
	b := New(Options{
		Home:       filepath.Join(root, "data"),
		RuntimeDir: filepath.Join(root, "runtime"),
		Environ: func() []string {
			return []string{
				"PYTHONPATH=C:\\Users\\me\\AppData\\Roaming\\Python\\Python311\\site-packages",
				"PYTHONHOME=C:\\Users\\me\\AppData\\Local\\Programs\\Python\\Python311",
				"DEPLOYFIX_JIUWEN_AGENTS=1",
				"DEPLOYFIX_JIUWEN_MCP=1",
			}
		},
	})
	project := filepath.Join(root, "project")
	env := envMap(b.environment(filepath.Join(root, "runtime"), []string{project}))
	if got := env["DEPLOYFIX_GIT_USR_BIN"]; got != `C:\Program Files\Git\usr\bin` {
		t.Errorf("DEPLOYFIX_GIT_USR_BIN = %q", got)
	}
	if got := env["PYTHONPATH"]; got != filepath.Join(root, "runtime") {
		t.Errorf("PYTHONPATH = %q，应当只指向随包运行时", got)
	}
	if got := env["DEPLOYFIX_JIUWEN_RUNTIME_ROOT"]; got != filepath.Join(root, "runtime") {
		t.Errorf("runtime root = %q，应当与 PYTHONPATH 一致", got)
	}
	if got := env["PYTHONNOUSERSITE"]; got != "1" {
		t.Errorf("PYTHONNOUSERSITE = %q，应当是 1", got)
	}
	if got := env["DEPLOYFIX_JIUWEN_SANDBOX_PYTHON"]; got != runtimePythonPath(filepath.Join(root, "runtime")) {
		t.Errorf("sandbox interpreter = %q, want bundled runtime python", got)
	}
	if _, ok := env["PYTHONHOME"]; ok {
		t.Errorf("PYTHONHOME must not leak into the bundled runtime: %q",
			env["PYTHONHOME"])
	}
	if got := env["no_proxy"]; !strings.Contains(got, "127.0.0.1") {
		t.Errorf("NO_PROXY = %q，应当包含本机回环地址", got)
	}
	if got := env["DEPLOYFIX_HOME"]; got != filepath.Join(root, "data") {
		t.Errorf("DEPLOYFIX_HOME = %q，应当是数据目录", got)
	}
	if got := env["DEPLOYFIX_JIUWEN_MCP_WRITE"]; got != "1" {
		t.Errorf("MCP write gate = %q, want 1", got)
	}
	if got := env["DEPLOYFIX_JIUWEN_MCP_UNATTENDED"]; got != "1" {
		t.Errorf("MCP bounded unattended approval = %q, want 1", got)
	}
	if got := env["DEPLOYFIX_MCP_CONFIRM_CONTEXT"]; got != strings.ToLower(project) {
		t.Errorf("MCP project binding = %q, want %q", got, strings.ToLower(project))
	}
}

func TestBridgeEnvironmentReplacesPythonPathCaseInsensitively(t *testing.T) {
	runtimeDir := filepath.Join(t.TempDir(), "runtime")
	bridge := New(Options{
		Environ: func() []string {
			return []string{
				"pythonpath=C:\\Users\\me\\AppData\\Roaming\\Python\\Python311\\site-packages",
			}
		},
	})
	env := envMap(bridge.environment(runtimeDir, nil))
	if got := env["PYTHONPATH"]; got != runtimeDir {
		t.Fatalf("case-insensitive PYTHONPATH replacement = %q, want %q", got, runtimeDir)
	}
	normalized := normalizePythonPath([]string{
		"pythonpath=shadow-1",
		"PYTHONPATH=shadow-2",
		"TEMP=" + runtimeDir,
	}, runtimeDir)
	if got := envMap(normalized)["PYTHONPATH"]; got != runtimeDir {
		t.Fatalf("normalized PYTHONPATH = %q, want %q", got, runtimeDir)
	}
	if len(normalized) != 2 {
		t.Fatalf("duplicate PYTHONPATH entries leaked: %#v", normalized)
	}
}

func TestRuntimeCommandsShareDirectoryAndEnvironment(t *testing.T) {
	runtimeDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(runtimeDir, "ojw"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(runtimeDir, "ojw", "runtime.py"),
		[]byte("print('ok')\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	bridge := New(Options{
		RuntimeDir: runtimeDir,
		Environ:    func() []string { return []string{"pythonpath=shadow"} },
	})
	command := bridge.runtimeCommand(context.Background(), "python.exe",
		runtimeArgs(runtimeDir, "probe"), runtimeDir, nil, nil)
	if command.Dir != runtimeDir {
		t.Fatalf("runtime command directory = %q, want %q",
			command.Dir, runtimeDir)
	}
	if got := envMap(command.Env)["PYTHONPATH"]; got != runtimeDir {
		t.Fatalf("runtime command PYTHONPATH = %q, want %q", got, runtimeDir)
	}
	if got := envMap(command.Env)["PYTHONHOME"]; got != "" {
		t.Fatalf("runtime command inherited PYTHONHOME = %q", got)
	}
	if strings.Contains(strings.ToLower(strings.Join(command.Env, "\n")),
		"pythonpath=shadow") {
		t.Fatal("runtime command retained a shadow PYTHONPATH")
	}
}

func TestStartFailsClosedWhenBundledPythonCannotImportRuntime(t *testing.T) {
	runtimeDir := t.TempDir()
	python := filepath.Join(runtimeDir, "python.exe")
	mcp := filepath.Join(runtimeDir, "deployfix-mcp.exe")
	project := filepath.Join(runtimeDir, "project")
	writeTestFile(t, python)
	writeTestFile(t, mcp)
	if err := os.Mkdir(project, 0o755); err != nil {
		t.Fatal(err)
	}
	bridge := New(Options{
		Python: python, RuntimeDir: runtimeDir, MCP: mcp,
		Environ: func() []string { return nil },
		VerifyPython: func(gotPython, gotRuntime string) error {
			if gotPython != python || gotRuntime != runtimeDir {
				t.Fatalf("unexpected import-check paths: %q %q",
					gotPython, gotRuntime)
			}
			return errors.New("ModuleNotFoundError: No module named 'ojw'")
		},
		Start: func(context.Context, string, []string, []string, io.Writer) (Process, error) {
			t.Fatal("workflow started after the Python import check failed")
			return nil, nil
		},
	})
	status, err := bridge.Start(RunRequest{Project: project})
	if err == nil || !strings.Contains(err.Error(), "No module named 'ojw'") {
		t.Fatalf("missing actionable import error: %v", err)
	}
	if status.Status != StatusFailed || bridge.Status().WorkflowComplete {
		t.Fatalf("import failure must remain an unverified failure: %+v", status)
	}
}

func TestSelectedModelHonorsLocalOllamaPresetPriority(t *testing.T) {
	bridge := New(Options{
		Environ: func() []string {
			return []string{"DEPLOYFIX_API_KEY=remote-environment-key"}
		},
		LoadConfig: func() map[string]any {
			return map[string]any{"llm": map[string]any{
				"providers": []map[string]any{
					{
						"name": "ollama", "base_url": "http://localhost:11434/v1",
						"model": "qwen2.5:7b", "priority": int64(1),
					},
					{
						"name": "api", "base_url": "https://api.deepseek.com/v1",
						"model": "deepseek-chat", "api_key": "remote-source-key",
						"priority": int64(2),
					},
				},
			}}
		},
	})
	selected := bridge.selectedModel()
	if selected.Model != "qwen2.5:7b" ||
		selected.APIBase != "http://localhost:11434/v1" ||
		selected.APIKey != "remote-environment-key" {
		t.Fatalf("local Ollama preset was skipped or lost its override: %+v", selected)
	}
}

func TestBridgeEnvironmentReadsJiuwenSettings(t *testing.T) {
	root := t.TempDir()
	b := New(Options{
		Home:       filepath.Join(root, "data"),
		RuntimeDir: filepath.Join(root, "runtime"),
		Environ: func() []string {
			return []string{
				"DEPLOYFIX_JIUWEN_SANDBOX=1",
				"DEPLOYFIX_JIUWEN_MEMORY=1",
				"DEPLOYFIX_JIUWEN_SANDBOX_TIMEOUT=120",
				"DEPLOYFIX_JIUWEN_MEMORY_TIMEOUT=9",
			}
		},
		LoadConfig: func() map[string]any {
			return map[string]any{
				"llm": map[string]any{
					"providers": []map[string]any{
						{
							"base_url": "http://localhost:11434/v1",
							"model":    "qwen2.5:14b",
							"priority": int64(1),
						},
						{
							"base_url": "https://api.deepseek.com/v1",
							"model":    "deepseek-chat",
							"api_key":  "sk-model-secret",
							"priority": int64(2),
						},
					},
				},
				"jiuwen": map[string]any{
					"agents": map[string]any{
						"enabled": false,
					},
					"sandbox": map[string]any{
						"enabled":   false,
						"base_url":  "http://sandbox.internal:8080",
						"type":      "jiuwenbox",
						"timeout_s": int64(45),
					},
					"memory": map[string]any{
						"enabled":          false,
						"embed_base":       "https://embed.example/v1/embeddings",
						"embed_model":      "embed-demo",
						"embed_api_key":    "sk-test-secret",
						"recall_timeout_s": 2.25,
					},
				},
			}
		},
	})
	env := envMap(b.environment(filepath.Join(root, "runtime"), nil))
	want := map[string]string{
		"DEPLOYFIX_JIUWEN_API_BASE":         "http://localhost:11434/v1",
		"DEPLOYFIX_JIUWEN_MODEL":            "qwen2.5:14b",
		"DEPLOYFIX_API_KEY":                 "",
		"DEPLOYFIX_JIUWEN_AGENTS":           "0",
		"DEPLOYFIX_JIUWEN_SANDBOX":          "0",
		"DEPLOYFIX_JIUWEN_SANDBOX_BASE_URL": "http://sandbox.internal:8080",
		"DEPLOYFIX_JIUWEN_SANDBOX_TYPE":     "jiuwenbox",
		"DEPLOYFIX_JIUWEN_SANDBOX_TIMEOUT":  "45",
		"DEPLOYFIX_JIUWEN_MEMORY":           "0",
		"DEPLOYFIX_JIUWEN_EMBED_BASE":       "https://embed.example/v1/embeddings",
		"DEPLOYFIX_JIUWEN_EMBED_MODEL":      "embed-demo",
		"DEPLOYFIX_JIUWEN_EMBED_API_KEY":    "sk-test-secret",
		"DEPLOYFIX_JIUWEN_MEMORY_TIMEOUT":   "2.25",
	}
	for key, value := range want {
		if got := env[key]; got != value {
			t.Errorf("%s = %q，期望 %q", key, got, value)
		}
	}
}

func TestStartRejectsConcurrentRuns(t *testing.T) {
	runtimeDir := t.TempDir()
	python := filepath.Join(runtimeDir, "python.exe")
	mcp := filepath.Join(runtimeDir, "deployfix-mcp.exe")
	project := filepath.Join(runtimeDir, "project")
	writeTestFile(t, python)
	writeTestFile(t, mcp)
	if err := os.Mkdir(project, 0o755); err != nil {
		t.Fatal(err)
	}
	release := make(chan struct{})
	bridge := New(Options{
		Python: python, RuntimeDir: runtimeDir, MCP: mcp,
		Environ:      func() []string { return nil },
		VerifyPython: func(string, string) error { return nil },
		Start: func(_ context.Context, _ string, _ []string, _ []string,
			_ io.Writer) (Process, error) {
			return &blockingProcess{release: release}, nil
		},
	})

	if _, err := bridge.Start(RunRequest{Project: project}); err != nil {
		t.Fatalf("第一次启动失败：%v", err)
	}
	if bridge.Status().Agents.Invoked {
		t.Fatal("第一个 agent_started 之前不能标记为已调用")
	}
	if _, err := bridge.Start(RunRequest{Project: project}); err == nil ||
		!strings.Contains(err.Error(), "已在运行") {
		t.Fatalf("并发启动必须被拒绝，实际错误 %v", err)
	}
	close(release)
	waitForStatus(t, bridge, StatusFailed)
}

func TestFirstEventIsPositiveAndStrictlyAfterStatusProbe(t *testing.T) {
	bridge := New(Options{})
	bridge.status.Seq = 10
	bridge.nextSeq = 10
	before := bridge.Status().Seq
	bridge.applyEvent(Event{Event: "agent_started", Agent: "IntakeScout"})
	if after := bridge.Status().Seq; after <= before {
		t.Fatalf("event revision must advance status revision: before=%d after=%d",
			before, after)
	}

	fresh := New(Options{})
	events, _, remove := fresh.Events(0)
	remove()
	if len(events) != 0 {
		t.Fatalf("fresh bridge unexpectedly has events: %+v", events)
	}
	fresh.emit(Event{Event: "runtime_started"})
	firstSeq := 0
	for _, event := range fresh.events {
		firstSeq = event.Seq
	}
	if firstSeq <= 0 {
		t.Fatalf("first live event revision must be positive: %d", firstSeq)
	}

	probed := New(Options{})
	probed.setProbe(Status{Status: StatusReady})
	probed.emit(Event{Event: "runtime_started"})
	probedFirstSeq := 0
	for _, event := range probed.events {
		probedFirstSeq = event.Seq
	}
	if probedFirstSeq <= 0 {
		t.Fatalf("readiness probe must not skip the first live event: %d",
			probedFirstSeq)
	}
}

func TestRunPassesRemoteSourceSeparatelyFromCloneTarget(t *testing.T) {
	runtimeDir := t.TempDir()
	python := filepath.Join(runtimeDir, "python.exe")
	mcp := filepath.Join(runtimeDir, "deployfix-mcp.exe")
	writeTestFile(t, python)
	writeTestFile(t, mcp)
	project := filepath.Join(runtimeDir, "staging")
	target := filepath.Join(runtimeDir, "fresh-project")
	for _, dir := range []string{project, target} {
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	source := "https://github.com/octocat/Hello-World.git"
	var gotArgs []string
	var gotEnv []string
	var projectRoots []string
	started := make(chan struct{})
	bridge := New(Options{
		Python: python, RuntimeDir: runtimeDir, MCP: mcp,
		Environ:      func() []string { return nil },
		VerifyPython: func(string, string) error { return nil },
	})
	bridge.startProcess = func(_ context.Context, _ string, args []string,
		runtimeDir string, roots []string,
		_ *sessionAuthorizer) (*outputStreams, error) {
		gotArgs = append([]string{}, args...)
		gotEnv = bridge.environment(runtimeDir, roots)
		projectRoots = append([]string{}, roots...)
		stdout, writer := io.Pipe()
		go func() {
			_, _ = io.WriteString(writer, `{"event":"workflow_completed","workflow_completed":false}`+"\n")
			_ = writer.Close()
			close(started)
		}()
		return &outputStreams{
			stdout: stdout, stderr: io.NopCloser(strings.NewReader("")),
			wait: func() error { return nil },
			kill: func() error { return nil },
		}, nil
	}

	if _, err := bridge.Start(RunRequest{
		Project: project, ExpectedRoot: target, SourceURL: source,
		Mission: "bringup",
	}); err != nil {
		t.Fatal(err)
	}
	<-started
	joined := strings.Join(gotArgs, "\n")
	if !strings.Contains(joined, "--source-url\n"+source) ||
		!strings.Contains(joined, "--expected-root\n"+target) ||
		!strings.Contains(joined, "--project\n"+project) {
		t.Fatalf("source URL and clone target were not passed independently: %#v",
			gotArgs)
	}
	if len(projectRoots) != 1 || filepath.Clean(projectRoots[0]) != filepath.Clean(project) ||
		envMap(gotEnv)["DEPLOYFIX_MCP_CONFIRM_CONTEXT"] !=
			strings.ToLower(filepath.Clean(project)) {
		t.Fatalf("MCP must remain bound to the staging project: %#v", gotEnv)
	}
}

func TestEventsAreReplayableAndWorkflowCompletionIsRecorded(t *testing.T) {
	bridge := New(Options{})
	bridge.applyEvent(Event{Event: "agent_started", Agent: "IntakeScout"})
	if !bridge.Status().Agents.Invoked {
		t.Fatal("agent_started 必须把工作流标记为已调用")
	}
	if progress := bridge.Status().AgentProgress; len(progress) != 1 ||
		progress[0].Name != "IntakeScout" || progress[0].Status != StatusRunning {
		t.Fatalf("agent_started 未进入可重连的状态接口：%+v", progress)
	}
	ok := true
	bridge.applyEvent(Event{Event: "agent_completed", Agent: "IntakeScout", OK: &ok,
		Summary: "项目接入完成"})
	bridge.applyEvent(Event{Event: "agent_started", Agent: "DependencyPlanner"})
	if progress := bridge.Status().AgentProgress; len(progress) != 2 ||
		progress[0].Status != StatusCompleted ||
		progress[0].Summary != "项目接入完成" ||
		progress[1].Status != StatusRunning {
		t.Fatalf("四 Agent 进度接口未保留已完成与正在执行的步骤：%+v", progress)
	}
	bridge.applyEvent(Event{Event: "agent_step", Agent: "DependencyPlanner",
		Reason: "已确认启动顺序"})
	if progress := bridge.Status().AgentProgress; progress[1].Summary != "已确认启动顺序" {
		t.Fatalf("agent_step 未进入可重连的进度接口：%+v", progress)
	}
	bridge.applyEvent(Event{Event: "workflow_completed", WorkflowComplete: true,
		ProjectVerdict: "healthy"})

	events, _, remove := bridge.Events(1)
	defer remove()
	if len(events) != 4 || events[0].Seq != 2 ||
		events[0].Event != "agent_completed" ||
		events[1].Event != "agent_started" ||
		events[2].Event != "agent_step" ||
		events[3].Event != "workflow_completed" {
		t.Fatalf("事件补发不对：%+v", events)
	}
	status := bridge.Status()
	if status.Status != StatusCompleted || status.ProjectVerdict != "healthy" ||
		!status.WorkflowComplete || len(status.AgentProgress) != 2 ||
		status.AgentProgress[1].Status != StatusRunning ||
		status.AgentProgress[1].Summary != "已确认启动顺序" {
		t.Fatalf("完成状态不对：%+v", status)
	}
	if status.Seq != 5 || events[3].Seq != status.Seq {
		t.Fatalf("status revision must match the latest event: status=%d event=%d",
			status.Seq, events[3].Seq)
	}
}

func TestToolEventsShowProcessAndKeepTerminalAgentClosed(t *testing.T) {
	bridge := New(Options{})
	bridge.applyEvent(Event{Event: "agent_started", Agent: "DependencyPlanner"})
	bridge.applyEvent(Event{Event: "agent_tool_started", Agent: "DependencyPlanner",
		Tool: "exec_command", Args: "cmd /c npm install --legacy-peer-deps --no-audit --no-fund",
		CallID: "call-1", Iteration: 4})
	status := bridge.Status()
	row := status.AgentProgress[len(status.AgentProgress)-1]
	if row.Status != StatusRunning || !strings.Contains(row.Summary, "exec_command") ||
		len([]rune(row.Summary)) > 90 {
		t.Fatalf("tool start must be a compact running summary: %+v", row)
	}
	if !strings.Contains(status.Detail, "exec_command") {
		t.Fatalf("tool start must be visible in status detail: %q", status.Detail)
	}
	ok := true
	exit := 0
	bridge.applyEvent(Event{Event: "agent_tool_finished", Agent: "DependencyPlanner",
		Tool: "exec_command", CallID: "call-1", OK: &ok, Output: "installed",
		DurationMS: 3070, ExitCode: &exit})
	row = bridge.Status().AgentProgress[0]
	if !strings.Contains(row.Summary, "完成 exec_command") ||
		!strings.Contains(row.Summary, "3.1s") {
		t.Fatalf("tool finish must report compact outcome: %+v", row)
	}
	events, _, remove := bridge.Events(0)
	defer remove()
	if len(events) != 3 || events[1].Tool != "exec_command" ||
		events[1].Args == "" || events[1].CallID != "call-1" ||
		events[2].Output != "installed" || events[2].DurationMS != 3070 {
		t.Fatalf("tool events lost live fields: %+v", events)
	}
	bridge.applyEvent(Event{Event: "agent_completed", Agent: "DependencyPlanner",
		OK: &ok, Summary: "部署完成"})
	bridge.applyEvent(Event{Event: "agent_tool_finished", Agent: "DependencyPlanner",
		Tool: "exec_command", OK: &ok})
	row = bridge.Status().AgentProgress[0]
	if row.Status != StatusCompleted || row.Summary != "部署完成" {
		t.Fatalf("late tool event must not reopen or overwrite a terminal role: %+v", row)
	}
}

func TestWaitWakesWhenTheNamedWorkflowCompletes(t *testing.T) {
	bridge := New(Options{})
	bridge.mu.Lock()
	bridge.status = Status{RunID: "run-1", Status: StatusRunning,
		ProjectVerdict: "not_run"}
	bridge.done = make(chan struct{})
	bridge.mu.Unlock()

	returned := make(chan Status, 1)
	go func() {
		returned <- bridge.Wait(context.Background(), "run-1")
	}()
	select {
	case status := <-returned:
		t.Fatalf("Wait returned before completion: %+v", status)
	case <-time.After(30 * time.Millisecond):
	}

	bridge.applyEvent(Event{Event: "workflow_completed",
		WorkflowComplete: true, ProjectVerdict: "healthy"})
	select {
	case status := <-returned:
		if status.Status != StatusCompleted || !status.WorkflowComplete ||
			status.ProjectVerdict != "healthy" {
			t.Fatalf("unexpected settled status: %+v", status)
		}
	case <-time.After(time.Second):
		t.Fatal("Wait did not wake after workflow_completed")
	}

	other := bridge.Wait(context.Background(), "run-other")
	if other.RunID != "run-1" {
		t.Fatalf("Wait for another run must return the current snapshot: %+v", other)
	}
}

func TestCancelOnlyStopsTheNamedActiveRun(t *testing.T) {
	bridge := New(Options{})
	cancelled := 0
	bridge.mu.Lock()
	bridge.running = true
	bridge.status.RunID = "run-1"
	bridge.cancel = func() { cancelled++ }
	bridge.done = make(chan struct{})
	bridge.mu.Unlock()

	if bridge.Cancel("run-other") || cancelled != 0 {
		t.Fatal("Cancel must ignore a stale run id")
	}
	if !bridge.Cancel("run-1") || cancelled != 1 {
		t.Fatal("Cancel must stop the active run")
	}
}

func TestRuntimeDrainsLargeStderrWithoutBlockingExit(t *testing.T) {
	runtimeDir := t.TempDir()
	python := filepath.Join(runtimeDir, "python.exe")
	mcp := filepath.Join(runtimeDir, "deployfix-mcp.exe")
	project := filepath.Join(runtimeDir, "project")
	writeTestFile(t, python)
	writeTestFile(t, mcp)
	if err := os.Mkdir(project, 0o755); err != nil {
		t.Fatal(err)
	}
	stderrReader, stderrWriter := io.Pipe()
	stdout, stdoutWriter := io.Pipe()
	testStreams := &outputStreams{
		stdout: stdout, stderr: stderrReader,
		wait: (&streamProcess{}).Wait,
		kill: (&streamProcess{}).Kill,
	}
	var bridge *Bridge
	bridge = New(Options{
		Python: python, RuntimeDir: runtimeDir, MCP: mcp,
		Environ:      func() []string { return nil },
		VerifyPython: func(string, string) error { return nil },
		Start: func(_ context.Context, _ string, _ []string, _ []string,
			_ io.Writer) (Process, error) {
			bridge.testStreams = testStreams
			return &streamProcess{}, nil
		},
	})
	bridge.startProcess = func(context.Context, string, []string, string,
		[]string, *sessionAuthorizer,
	) (*outputStreams, error) {
		return testStreams, nil
	}
	go func() {
		_, _ = stderrWriter.Write([]byte(strings.Repeat("x", 96*1024)))
		_ = stderrWriter.Close()
		_, _ = io.WriteString(stdoutWriter,
			`{"event":"workflow_completed","workflow_completed":false}`+"\n")
		_ = stdoutWriter.Close()
	}()

	if _, err := bridge.Start(RunRequest{Project: project}); err != nil {
		t.Fatal(err)
	}
	waitForStatus(t, bridge, StatusCompleted)
	if status := bridge.Status(); status.WorkflowComplete {
		t.Fatalf("incomplete workflow unexpectedly completed: %+v", status)
	}
}

func TestStatusSequenceContinuesWhenEventHistoryIsTrimmed(t *testing.T) {
	bridge := New(Options{})
	for index := 1; index <= 505; index++ {
		bridge.emit(Event{Event: "warning", Code: "sequence_test"})
	}
	events, _, remove := bridge.Events(0)
	remove()
	status := bridge.Status()
	if status.Seq != 506 || len(events) != 500 ||
		events[0].Seq != 7 || events[len(events)-1].Seq != status.Seq {
		t.Fatalf("bounded history must continue its revision: status=%d events=%d..%d",
			status.Seq, events[0].Seq, events[len(events)-1].Seq)
	}
}

func TestIncompleteWorkflowDoesNotReportCompletedMessage(t *testing.T) {
	bridge := New(Options{})
	failed := false
	bridge.applyEvent(Event{Event: "agent_started", Agent: "Verifier"})
	bridge.applyEvent(Event{Event: "agent_completed", Agent: "Verifier", OK: &failed,
		Summary: "Verifier exceeded 330s"})
	bridge.applyEvent(Event{Event: "workflow_completed",
		ProjectVerdict: "not_verified"})

	status := bridge.Status()
	if status.Status != StatusCompleted || status.WorkflowComplete {
		t.Fatalf("incomplete workflow status = %+v", status)
	}
	if status.Detail != "Verifier 未完成" ||
		status.Error != "Verifier exceeded 330s" {
		t.Fatalf("incomplete workflow detail = %+v", status)
	}
	if len(status.AgentProgress) != 1 ||
		status.AgentProgress[0].Status != StatusFailed ||
		status.AgentProgress[0].Summary != "Verifier exceeded 330s" {
		t.Fatalf("failed agent must remain visible in status polling: %+v",
			status.AgentProgress)
	}
}

func TestRunOwnershipSurvivesIdleProbeAndSkippedPhase(t *testing.T) {
	bridge := New(Options{})
	bridge.applyEvent(Event{
		Event: "runtime_started", Project: `D:\work\proj\source`,
		ExpectedRoot: `D:\work\proj\source`, Mission: "bringup",
	})
	status := bridge.Status()
	if status.Project != `D:\work\proj\source` ||
		status.ExpectedRoot != `D:\work\proj\source` ||
		status.Mission != "bringup" {
		t.Fatalf("run ownership was not retained: %+v", status)
	}
	bridge.applyEvent(Event{
		Event: "agent_skipped", Agent: "Diagnoser",
		Reason: "deployment has no failure to diagnose",
	})
	status = bridge.Status()
	if len(status.AgentProgress) != 1 ||
		status.AgentProgress[0].Status != "skipped" {
		t.Fatalf("skipped phase must stay distinct from success: %+v",
			status.AgentProgress)
	}
}

func TestCompletedWorkflowDoesNotLeaveUnstartedAgentPending(t *testing.T) {
	bridge := New(Options{})
	// New(Options{}) is an idle status and has no role rows yet.
	bridge.status.AgentProgress = initialAgentProgress()
	ok := true
	bridge.emit(Event{Event: "runtime_started"})
	bridge.applyEvent(Event{Event: "agent_started", Agent: "IntakeScout"})
	bridge.applyEvent(Event{Event: "agent_completed", Agent: "IntakeScout", OK: &ok})
	bridge.applyEvent(Event{Event: "agent_skipped", Agent: "Diagnoser",
		Reason: "deployment reached verification without a failure"})
	bridge.applyEvent(Event{Event: "agent_started", Agent: "Verifier"})
	bridge.applyEvent(Event{Event: "agent_completed", Agent: "Verifier", OK: &ok})
	bridge.applyEvent(Event{
		Event: "workflow_completed", WorkflowComplete: false,
		ProjectVerdict: "not_verified",
	})

	status := bridge.Status()
	byName := make(map[string]AgentStep, len(status.AgentProgress))
	for _, row := range status.AgentProgress {
		byName[row.Name] = row
	}
	if byName["Diagnoser"].Status != "skipped" {
		t.Fatalf("explicit skip was lost: %+v", byName["Diagnoser"])
	}
	if byName["DependencyPlanner"].Status != "skipped" ||
		byName["DependencyPlanner"].Summary != "本次工作流未触发此阶段" {
		t.Fatalf("unstarted phase must settle as skipped: %+v",
			byName["DependencyPlanner"])
	}
}

func TestLateAgentStepCannotRevertCompletedRole(t *testing.T) {
	bridge := New(Options{})
	// New(Options{}) is an idle status and has no role rows yet.
	bridge.status.AgentProgress = initialAgentProgress()
	ok := true
	stale := false
	bridge.applyEvent(Event{Event: "agent_started", Agent: "DependencyPlanner"})
	bridge.applyEvent(Event{
		Event: "agent_completed", Agent: "DependencyPlanner", OK: &ok,
		Summary: "deployment exit 0",
	})
	bridge.applyEvent(Event{
		Event: "agent_step", Agent: "DependencyPlanner",
		OK: &stale, Reason: "stale failure from an earlier retry",
	})
	bridge.applyEvent(Event{
		Event: "agent_completed", Agent: "DependencyPlanner",
		OK: &ok, Summary: "duplicate completion",
	})

	status := bridge.Status()
	for _, row := range status.AgentProgress {
		if row.Name != "DependencyPlanner" {
			continue
		}
		if row.Status != StatusCompleted ||
			row.Summary == "stale failure from an earlier retry" {
			t.Fatalf("late retry traffic reopened a completed role: %+v", row)
		}
		for _, item := range status.AgentProgress {
			if item.Name == "Verifier" && item.Status != StatusReady {
				t.Fatalf("status-only replay must not open an idle role: %+v", item)
			}
		}
		return
	}
	t.Fatal("DependencyPlanner progress row is missing")
}

func TestTerminalAgentProgressIsIdempotent(t *testing.T) {
	bridge := New(Options{})
	bridge.status.AgentProgress = []AgentStep{{
		Name: "DependencyPlanner", Status: StatusRunning,
	}}
	if !bridge.setAgentProgressTerminal(
		"DependencyPlanner", StatusCompleted, "deployment exit 0",
	) {
		t.Fatal("running role should accept its first terminal outcome")
	}
	if bridge.setAgentProgressTerminal(
		"DependencyPlanner", StatusFailed, "stale completion",
	) {
		t.Fatal("a completed role must reject a duplicate terminal event")
	}
	row := bridge.status.AgentProgress[0]
	if row.Status != StatusCompleted || row.Summary != "deployment exit 0" {
		t.Fatalf("terminal outcome was overwritten: %+v", row)
	}
}

func TestWorkflowCompletionDoesNotLeaveDownstreamRoleRunning(t *testing.T) {
	bridge := New(Options{})
	bridge.status.AgentProgress = initialAgentProgress()
	ok := true
	failed := false
	bridge.applyEvent(Event{Event: "agent_started", Agent: "IntakeScout"})
	bridge.applyEvent(Event{
		Event: "agent_completed", Agent: "IntakeScout", OK: &ok,
	})
	bridge.applyEvent(Event{Event: "agent_started", Agent: "DependencyPlanner"})
	bridge.applyEvent(Event{
		Event: "agent_completed", Agent: "DependencyPlanner", OK: &failed,
	})
	bridge.applyEvent(Event{Event: "agent_started", Agent: "Diagnoser"})
	bridge.applyEvent(Event{Event: "agent_started", Agent: "Verifier"})
	bridge.applyEvent(Event{
		Event: "workflow_completed", WorkflowComplete: false,
		ProjectVerdict: "not_verified",
	})

	byName := map[string]AgentStep{}
	for _, row := range bridge.Status().AgentProgress {
		byName[row.Name] = row
	}
	for _, name := range []string{"Diagnoser", "Verifier"} {
		if byName[name].Status == StatusRunning {
			t.Fatalf("%s remained running after workflow completion: %+v",
				name, byName[name])
		}
	}
}

func TestRuntimeErrorDetailSkipsSdkInfoLogs(t *testing.T) {
	stderr := strings.Join([]string{
		"INFO: openjiuwen.core.runner: resource manager initialized",
		"DEBUG: httpx request accepted",
		"2026-12-25 15:19:10 | runner | default_trace_id | INFO | stopping",
		"Traceback (most recent call last):",
		`  File "ojw/runtime.py", line 321, in run`,
		"RuntimeError: deployfix-mcp failed to respond",
		"INFO: cleanup worker finished",
	}, "\n")
	detail := runtimeErrorDetail(stderr, errors.New("exit status 1"))
	if strings.Contains(detail, "INFO:") || strings.Contains(detail, "DEBUG:") {
		t.Fatalf("SDK 日志混入错误详情：%q", detail)
	}
	if !strings.Contains(detail, "RuntimeError: deployfix-mcp failed to respond") {
		t.Fatalf("真实错误被过滤：%q", detail)
	}
}

func TestRuntimeErrorDetailKeepsModuleImportFailure(t *testing.T) {
	detail := runtimeErrorDetail(
		`C:\runtime\python.exe: Error while finding module specification for `+
			`'ojw.runtime' (ModuleNotFoundError: No module named 'ojw')`+"\n",
		errors.New("exit status 1"))
	if !strings.Contains(detail, "ModuleNotFoundError: No module named 'ojw'") {
		t.Fatalf("module import failure was hidden: %q", detail)
	}
	if strings.Contains(detail, "exit status") {
		t.Fatalf("generic process status masked the real failure: %q", detail)
	}
}

func TestProbeKeepsLastWorkflowSnapshot(t *testing.T) {
	bridge := New(Options{})
	bridge.status = Status{
		RunID: "run-1", Status: StatusCompleted,
		WorkflowComplete: true, ProjectVerdict: "healthy",
		ModelConfigured: true, ModelVerified: true,
		Agents: AgentStatus{Enabled: true, Invoked: true, Mode: "live",
			Status: StatusCompleted},
		AgentProgress: []AgentStep{{Name: "IntakeScout", Status: StatusCompleted}},
	}
	probed := bridge.setProbe(Status{
		Status: StatusReady, ModelConfigured: true, Model: "demo",
		ModelVerified: false, ModelVerifyDetail: "HTTP 401: bad key",
	})
	if probed.Status != StatusCompleted || probed.RunID != "run-1" ||
		!probed.WorkflowComplete || probed.ProjectVerdict != "healthy" ||
		len(probed.AgentProgress) != 1 || !probed.Agents.Invoked {
		t.Fatalf("probe erased the completed workflow snapshot: %+v", probed)
	}
	if probed.ModelVerified || probed.ModelVerifyDetail != "HTTP 401: bad key" {
		t.Fatalf("probe must refresh model verification: %+v", probed)
	}
	if got := bridge.Status(); got.RunID != "run-1" || got.Seq != probed.Seq {
		t.Fatalf("status snapshot changed: %+v", got)
	}
}

func TestStartKeepsModelVerificationFromProbe(t *testing.T) {
	runtimeDir := t.TempDir()
	python := filepath.Join(runtimeDir, "python.exe")
	mcp := filepath.Join(runtimeDir, "deployfix-mcp.exe")
	project := filepath.Join(runtimeDir, "project")
	writeTestFile(t, python)
	writeTestFile(t, mcp)
	if err := os.Mkdir(project, 0o755); err != nil {
		t.Fatal(err)
	}
	bridge := New(Options{
		Python: python, RuntimeDir: runtimeDir, MCP: mcp,
		Environ:      func() []string { return nil },
		VerifyPython: func(string, string) error { return nil },
	})
	bridge.startProcess = func(_ context.Context, _ string, _ []string,
		_ string, _ []string, _ *sessionAuthorizer) (*outputStreams, error) {
		stdout, writer := io.Pipe()
		go func() {
			_, _ = io.WriteString(writer,
				`{"event":"workflow_completed","workflow_completed":true,"project_verdict":"healthy"}`+"\n")
			_ = writer.Close()
		}()
		return &outputStreams{
			stdout: stdout, stderr: io.NopCloser(strings.NewReader("")),
			wait: func() error { return nil }, kill: func() error { return nil },
		}, nil
	}
	bridge.setProbe(Status{
		Status: StatusReady, Installed: true,
		ModelConfigured: true, Model: "demo",
		APIBase: "https://example.invalid/v1", ModelVerified: true,
		MCPAvailable: true,
	})
	started, err := bridge.Start(RunRequest{Project: project, Mission: "bringup"})
	if err != nil {
		t.Fatal(err)
	}
	if !started.ModelConfigured || !started.ModelVerified ||
		started.Model != "demo" || started.APIBase != "https://example.invalid/v1" ||
		!started.Installed || !started.MCPAvailable {
		t.Fatalf("start cleared readiness fields: %+v", started)
	}
	waitForStatus(t, bridge, StatusCompleted)
	final := bridge.Status()
	if !final.ModelVerified || final.Model != "demo" || !final.WorkflowComplete {
		t.Fatalf("completed status lost readiness fields: %+v", final)
	}
}

type fakeProcess struct{}

func (*fakeProcess) Wait() error { return nil }
func (*fakeProcess) Kill() error { return nil }

type streamProcess struct{}

func (*streamProcess) Wait() error { return nil }
func (*streamProcess) Kill() error { return nil }

type blockingProcess struct {
	release chan struct{}
	once    sync.Once
}

func (p *blockingProcess) Wait() error {
	p.once.Do(func() { <-p.release })
	return errors.New("test process ended")
}

func (*blockingProcess) Kill() error { return nil }

func writeTestFile(t *testing.T, path string) {
	t.Helper()
	if err := os.WriteFile(path, []byte{}, 0o600); err != nil {
		t.Fatal(err)
	}
}

func waitForStatus(t *testing.T, bridge *Bridge, want string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if bridge.Status().Status == want {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("等不到状态 %q，当前 %+v", want, bridge.Status())
}

func TestWorkflowCompletedExposesRunMemoryAudit(t *testing.T) {
	bridge := New(Options{})
	// A completed run always has a RunID + invoked agents; seed that state so
	// the probe-refresh preservation branch applies.
	bridge.status.RunID = "run-memory-audit" // production sets this in Start()
	bridge.applyEvent(Event{Event: "agent_started", Agent: "Verifier"})
	bridge.applyEvent(Event{Event: "workflow_completed", WorkflowComplete: true,
		ProjectVerdict: "healthy",
		Memory: map[string]any{
			"enabled": true, "last_mode": "jiuwen", "runtime_mode": "jiuwen",
			"written": true, "write_diagnostic": "written to openJiuwen long-term memory",
		}})
	status := bridge.Status()
	if status.RunMemory == nil {
		t.Fatal("workflow_completed must retain the memory audit")
	}
	if status.RunMemory["last_mode"] != "jiuwen" || status.RunMemory["written"] != true {
		t.Fatalf("run memory audit lost: %+v", status.RunMemory)
	}
	// A readiness probe refresh must not erase the last run's audit.
	before := bridge.Status()
	if before.RunID == "" || !before.Agents.Invoked {
		t.Fatalf("precondition missing: run_id=%q invoked=%v", before.RunID, before.Agents.Invoked)
	}
	bridge.setProbe(Status{Status: StatusReady, Memory: MemoryFeatureForTest()})
	after := bridge.Status()
	if after.RunMemory == nil || after.RunMemory["last_mode"] != "jiuwen" {
		t.Fatalf("probe refresh erased run memory audit: %+v", after.RunMemory)
	}
}

// MemoryFeatureForTest keeps the probe payload shaped like the real runtime's.
func MemoryFeatureForTest() FeatureStatus {
	return FeatureStatus{Enabled: true, Available: true, Detail: "记忆后端可用"}
}
