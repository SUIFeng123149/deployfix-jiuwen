package doctor_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"deployfix/src/internal/config"
	"deployfix/src/internal/doctor"
	"deployfix/src/internal/goldentest"
	"deployfix/src/internal/llm"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/toolchain"
)

func TestRunCommandRendersEveryPart(t *testing.T) {
	deps := commandDeps()
	deps.ListInstalled = func(map[string]any) ([]any, error) {
		return []any{
			pyjson.NewObjectFrom(
				pyjson.F("key", "jdk"), pyjson.F("title", "JDK"),
				pyjson.F("installed", "/home/u/.deployfix/tools/jdk"), pyjson.F("host", ""),
				pyjson.F("shim", "")),
			pyjson.NewObjectFrom(
				pyjson.F("key", "maven"), pyjson.F("title", "Maven"),
				pyjson.F("installed", ""), pyjson.F("host", "3.9.6"),
				pyjson.F("shim", "/home/u/.deployfix/bin/mvn")),
		}, nil
	}
	deps.ToolsDir = func(map[string]any) string { return "/home/u/.deployfix/tools" }
	deps.SpecByKey = func(key string) *toolchain.Spec {
		if key == "maven" {
			return &toolchain.Spec{ContainerImage: "maven:3.9-eclipse-temurin-17"}
		}
		return nil
	}
	result, err := doctor.RunCommand(deps, doctor.CommandOptions{})
	if err != nil {
		t.Fatalf("RunCommand 失败：%v", err)
	}

	provider := result.ProviderCells()
	if len(provider) != 3 {
		t.Fatalf("provider 表格行数不对：%d", len(provider))
	}
	if strings.Join(provider[0], doctor.CellSeparator) != doctor.ProviderTableTitle {
		t.Errorf("表题不对：%q", provider[0])
	}
	if strings.Join(provider[1], doctor.CellSeparator) != strings.Join(doctor.ProviderColumns, doctor.CellSeparator) {
		t.Errorf("列名不对：%q", provider[1])
	}
	// `model or "—"` / `f"{ms}ms" if ms else "—"` 两处默认值。
	if provider[2][1] != doctor.NoValue || provider[2][3] != doctor.NoValue {
		t.Errorf("provider 行的占位不对：%q", provider[2])
	}

	tools := result.ToolCells()
	if len(tools) != 4 {
		t.Fatalf("工具链表格行数不对：%d", len(tools))
	}
	if tools[0][0] != doctor.ToolTablePrefix+"/home/u/.deployfix/tools"+doctor.ToolTableSuffix {
		t.Errorf("工具链表题不对：%q", tools[0])
	}
	if strings.Join(tools[1], doctor.CellSeparator) != strings.Join(doctor.ToolColumns, doctor.CellSeparator) {
		t.Errorf("工具链列名不对：%q", tools[1])
	}
	wantJDK := []string{"JDK", doctor.NoValue, "/home/u/.deployfix/tools/jdk", doctor.NoValue, doctor.NoValue}
	if strings.Join(tools[2], ",") != strings.Join(wantJDK, ",") {
		t.Errorf("JDK 那一行不对：%q（期望 %q）", tools[2], wantJDK)
	}
	wantMaven := []string{"Maven", "3.9.6", doctor.NoValue, "/home/u/.deployfix/bin/mvn",
		"maven:3.9-eclipse-temurin-17"}
	if strings.Join(tools[3], ",") != strings.Join(wantMaven, ",") {
		t.Errorf("Maven 那一行不对：%q（期望 %q）", tools[3], wantMaven)
	}

	wantEmbedding := doctor.EmbeddingPrefix + "local）: " + doctor.MarkWarn +
		" sentence-transformers/paraphrase-multilingual-MiniLM-L12-v2" + doctor.EmbeddingSeparator +
		doctor.EmbedMissingDetail
	if result.EmbeddingLine() != wantEmbedding {
		t.Errorf("embedding 行不对\n  参考: %q\n  Go  : %q", wantEmbedding, result.EmbeddingLine())
	}

	rendered := result.Render()
	if len(rendered) != 3+4+1 {
		t.Fatalf("渲染行数不对：%d（%q）", len(rendered), rendered)
	}
	if rendered[len(rendered)-1] != wantEmbedding {
		t.Errorf("渲染顺序不对（embedding 行必须在最后）：%q", rendered)
	}
	if result.AllFailed || result.ExitCode != 0 {
		t.Errorf("有 provider 可达时不该判失败：%+v", result)
	}
}

func TestRunCommandAllFailedWordingAndExitCode(t *testing.T) {
	deps := commandDeps()
	deps.NewProvider = func(provider llm.ProviderConfig, timeoutSeconds float64,
		retries int) (doctor.Provider, error) {
		return failingProvider{}, nil
	}
	deps.ListInstalled = func(map[string]any) ([]any, error) { return []any{}, nil }
	result, err := doctor.RunCommand(deps, doctor.CommandOptions{})
	if err != nil {
		t.Fatalf("RunCommand 失败：%v", err)
	}
	if !result.AllFailed || result.ExitCode != 1 {
		t.Errorf("全不可达时应当判失败并回退出码 1：%+v", result)
	}
	rendered := result.Render()
	const wantAllFailed = "所有 provider 均不可达：检查网络（代理/直连）、api_key 或本地 Ollama。"
	if rendered[len(rendered)-1] != wantAllFailed {
		t.Errorf("全不可达那一句没落在最后（或文案被改过）：got %q want %q", rendered, wantAllFailed)
	}
	if result.ToolTitle != "" || len(result.ToolCells()) != 0 {
		t.Errorf("没有工具链时不该有工具链表：%q", result.ToolTitle)
	}
}

func TestRunCommandLoadConfigErrorIsLoud(t *testing.T) {
	deps := commandDeps()
	deps.LoadConfig = func() (map[string]any, error) {
		return nil, &config.ConfigError{Msg: "配置解析失败: 第 3 行"}
	}
	_, err := doctor.RunCommand(deps, doctor.CommandOptions{})
	if err == nil {
		t.Fatal("load_config 失败时 RunCommand 没有如实回错")
	}
	var typed *config.ConfigError
	if !errors.As(err, &typed) {
		t.Errorf("错误类型不是 *config.ConfigError：%v", err)
	}
}

// TestCommandResultKeyOrder 保序对象的键序是契约（HTTP 响应体 / 客户端壳都按它读）。
func TestCommandResultKeyOrder(t *testing.T) {
	result := doctor.CommandResult{Rows: []doctor.Row{{Name: "api", OK: true}}}
	obj := result.ToObject()
	got := []string{}
	for _, field := range obj.Fields() {
		got = append(got, field.Key)
	}
	want := []string{"providers", "provider_columns", "tool_title", "tool_columns",
		"tools", "embedding", "all_failed", "exit_code"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("键序变了：%v（期望 %v）", got, want)
	}
	if value, ok := obj.Get("providers"); !ok {
		t.Error("providers 字段丢了")
	} else if rows, ok := value.([]any); !ok || len(rows) != 1 {
		t.Errorf("providers 的值不对：%v", value)
	}
}

// ── 假件 ────────────────────────────────────────────────────────────────────
type failingProvider struct{}

func (failingProvider) Chat(messages []any, temperature int) (string, error) {
	return "", errors.New("connection refused")
}

func commandDeps() doctor.Deps {
	config := map[string]any{"llm": map[string]any{"providers": []any{
		map[string]any{"name": "api", "model": ""},
	}}}
	return doctor.Deps{
		ProvidersFromConfig: func(map[string]any) ([]llm.ProviderConfig, error) {
			return []llm.ProviderConfig{{Name: "api", BaseURL: "https://api.example.com/v1"}}, nil
		},
		IsOllamaProvider: func(llm.ProviderConfig) bool { return false },
		OllamaStatus:     func(llm.ProviderConfig) (string, error) { return "", nil },
		NewProvider: func(provider llm.ProviderConfig, timeoutSeconds float64,
			retries int) (doctor.Provider, error) {
			return okProvider{}, nil
		},
		Now:           func() float64 { return 0 },
		ModelCacheDir: func() string { return "/home/u/deployfix-data/models" },
		IsDir:         func(string) bool { return false },
		ListDir:       func(string) []string { return nil },
		LoadConfig:    func() (map[string]any, error) { return config, nil },
		ListInstalled: func(map[string]any) ([]any, error) { return []any{}, nil },
		ToolsDir:      func(map[string]any) string { return "" },
		SpecByKey:     func(string) *toolchain.Spec { return nil },
		GateEnv:       func(string) string { return "1" },
	}
}

type okProvider struct{}

func (okProvider) Chat(messages []any, temperature int) (string, error) { return "OK", nil }

func TestAllFailedMessageIsVerbatimFromReferenceSource(t *testing.T) {
	ref := goldentest.PyRefDir(t)
	refPath := filepath.Join(ref, "deployfix", "cli", "main.py")
	raw, err := os.ReadFile(refPath)
	if err != nil {
		t.Fatalf("读不到参考实现（%s）：%v —— 解包出来的那份结构不对？", refPath, err)
	}
	want := ""
	for _, line := range strings.Split(string(raw), "\n") {
		if !strings.Contains(line, "[yellow]") || !strings.Contains(line, "Ollama") {
			continue
		}
		start := strings.Index(line, "[yellow]")
		end := strings.Index(line, "[/yellow]")
		if end <= start {
			continue
		}
		want = line[start+len("[yellow]") : end]
		break
	}
	if want == "" {
		t.Fatalf("没在 %s 里找到那句 `[yellow]…[/yellow]`（参考实现改法了？）", refPath)
	}
	if doctor.AllFailedMessage != want {
		t.Errorf("与参考实现的原话不一致：\n  Go : %q\n  py : %q", doctor.AllFailedMessage, want)
	}
}
