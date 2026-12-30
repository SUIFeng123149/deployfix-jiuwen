package doctor_test

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"deployfix/src/internal/assemblyguard"
	"deployfix/src/internal/checker"
	"deployfix/src/internal/doctor"
	"deployfix/src/internal/llm"
	"deployfix/src/internal/pyjson"
)

// 装配守卫（每个新包两条，逐项点名）——
// 一个注入点没接上就是**假判据**（缺 `NewProvider` 体检会假装"没有 provider 可达"、
// 缺 `ModelCacheDir` 会把 embedding 判成"未下载"、缺 `Now` 延迟那一列恒 0），
// 所以这里既钉"全接上"，也钉"少一个必须点名 panic"（`docs/dev/go-architecture.md` §10.4 第 69 条）。

// TestSystemHasEveryInjectionPoint 生产装配 13 项逐项非 nil。
func TestSystemHasEveryInjectionPoint(t *testing.T) {
	system := doctor.System(doctor.SystemOptions{GateEnv: func(string) string { return "" }})
	checks := []struct {
		name  string
		value any
	}{
		{"ProvidersFromConfig", system.ProvidersFromConfig},
		{"IsOllamaProvider", system.IsOllamaProvider},
		{"OllamaStatus", system.OllamaStatus},
		{"NewProvider", system.NewProvider},
		{"Now", system.Now},
		{"ModelCacheDir", system.ModelCacheDir},
		{"IsDir", system.IsDir},
		{"ListDir", system.ListDir},
		{"LoadConfig", system.LoadConfig},
		{"ListInstalled", system.ListInstalled},
		{"ToolsDir", system.ToolsDir},
		{"SpecByKey", system.SpecByKey},
		{"GateEnv", system.GateEnv},
	}
	if len(checks) != doctor.InjectionPointCount() {
		t.Fatalf("注入点个数变了：单测列了 %d 个、包自报 %d 个",
			len(checks), doctor.InjectionPointCount())
	}
	for _, check := range checks {
		if assemblyguard.InjectionMissing(check.value) {
			t.Errorf("生产装配漏了注入点：%s", check.name)
		}
	}
}

// TestRequireNamesEveryMissingPoint 逐项 drop → 必须 panic 且**点名那一个**。
func TestRequireNamesEveryMissingPoint(t *testing.T) {
	base := doctor.System(doctor.SystemOptions{GateEnv: func(string) string { return "" }})
	drops := []struct {
		name string
		drop func(d *doctor.Deps)
	}{
		{"ProvidersFromConfig", func(d *doctor.Deps) { d.ProvidersFromConfig = nil }},
		{"IsOllamaProvider", func(d *doctor.Deps) { d.IsOllamaProvider = nil }},
		{"OllamaStatus", func(d *doctor.Deps) { d.OllamaStatus = nil }},
		{"NewProvider", func(d *doctor.Deps) { d.NewProvider = nil }},
		{"Now", func(d *doctor.Deps) { d.Now = nil }},
		{"ModelCacheDir", func(d *doctor.Deps) { d.ModelCacheDir = nil }},
		{"IsDir", func(d *doctor.Deps) { d.IsDir = nil }},
		{"ListDir", func(d *doctor.Deps) { d.ListDir = nil }},
		{"LoadConfig", func(d *doctor.Deps) { d.LoadConfig = nil }},
		{"ListInstalled", func(d *doctor.Deps) { d.ListInstalled = nil }},
		{"ToolsDir", func(d *doctor.Deps) { d.ToolsDir = nil }},
		{"SpecByKey", func(d *doctor.Deps) { d.SpecByKey = nil }},
		{"GateEnv", func(d *doctor.Deps) { d.GateEnv = nil }},
	}
	if len(drops) != doctor.InjectionPointCount() {
		t.Fatalf("逐项 drop 的条数（%d）与 InjectionPointCount（%d）不一致",
			len(drops), doctor.InjectionPointCount())
	}
	for _, drop := range drops {
		func() {
			deps := base
			drop.drop(&deps)
			defer func() {
				recovered := recover()
				if recovered == nil {
					t.Errorf("drop %s 之后 Require() 没有 panic（= 假判据的入口）", drop.name)
					return
				}
				message := ""
				if err, ok := recovered.(error); ok {
					message = err.Error()
				} else {
					message, _ = recovered.(string)
				}
				if !strings.Contains(message, drop.name) {
					t.Errorf("drop %s 的 panic 没有点名它：%s", drop.name, message)
				}
			}()
			deps.Require()
		}()
	}
}

// TestGateConstantsAreByteIdentical 闸门常量**逐字节对账**：
//
//	① 本层新闸门属于家族（`DEPLOYFIX_*_ALLOW_*`）；
//	② 与既有每一道**都不同名**（撞名 = 两道闸门联动，用户开一道连带开了另一道）
//	   —— 特别是 `internal/llm` 的 `DEPLOYFIX_LLM_ALLOW_NETWORK` 与 C 轨
//	   `internal/checker` 的 `DEPLOYFIX_CHECKER_ALLOW_NETWORK`：**两层各管各的**。
func TestGateConstantsAreByteIdentical(t *testing.T) {
	if doctor.EnvAllowNetwork != "DEPLOYFIX_DOCTOR_ALLOW_NETWORK" {
		t.Errorf("出网闸门名变了：%q", doctor.EnvAllowNetwork)
	}
	if !strings.HasPrefix(doctor.EnvAllowNetwork, "DEPLOYFIX_") ||
		!strings.Contains(doctor.EnvAllowNetwork, "_ALLOW_") {
		t.Errorf("闸门不在 DEPLOYFIX_*_ALLOW_* 家族里：%q", doctor.EnvAllowNetwork)
	}
	existing := map[string]string{
		"llm.Network":       llm.EnvAllowNetwork,
		"checker.Network":   checker.EnvAllowNetwork,
		"checker.Write":     checker.EnvAllowWrite,
		"verify.Network":    "DEPLOYFIX_VERIFY_ALLOW_NETWORK",
		"selfcheck.Network": "DEPLOYFIX_SELFCHECK_ALLOW_NETWORK",
		"release.Network":   "DEPLOYFIX_RELEASE_ALLOW_NETWORK",
		"kb.Network":        "DEPLOYFIX_KB_ALLOW_NETWORK",
		"tools.Network":     "DEPLOYFIX_TOOLS_ALLOW_NETWORK",
		"engine.Network":    "DEPLOYFIX_ENGINE_ALLOW_NETWORK",
		"linux.Network":     "DEPLOYFIX_LINUX_PACKAGE_ALLOW_NETWORK",
		"wininstall.Net":    "DEPLOYFIX_WININSTALL_ALLOW_NETWORK",
		"caps.LocalHTTP":    "DEPLOYFIX_CAPS_ALLOW_LOCAL_HTTP",
		"intake.Subprocess": "DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS",
	}
	for name, value := range existing {
		if doctor.EnvAllowNetwork == value {
			t.Errorf("本层闸门 %q 与 %s 撞名（两道闸门会联动）", doctor.EnvAllowNetwork, name)
		}
	}
	if llm.EnvAllowNetwork == doctor.EnvAllowNetwork {
		t.Error("体检那道闸门与 llm 里层那道撞名了 —— 两层必须能分别开门")
	}
}

// TestGateClosedNeverTouchesNetwork 闸门关着时**一次连接都不发**，
// 而且措辞是"这一步没做"（点名环境变量）——**不是**"试过了但连不上"
// （§10.4 第 55 / 72 条：那会被用户当成真实体检结论）。
//
// **判据是落痕哨兵**：把闸门判定从生产原语上摘掉，这条立刻红；而它红的时候
// **不会真的出网**（哨兵在真发请求之前就 +1）。
func TestGateClosedNeverTouchesNetwork(t *testing.T) {
	doctor.ResetSentinels()
	deps := doctor.System(doctor.SystemOptions{GateEnv: func(string) string { return "" }})

	// ① 构造网关那道原语：如实回错 + 点名环境变量，**且哨兵恒 0**。
	provider := llm.ProviderConfig{Name: "api", BaseURL: "https://api.example.com/v1", Model: "gpt-x"}
	if _, err := deps.NewProvider(provider, doctor.DefaultTimeout, doctor.GatewayRetries); err == nil {
		t.Error("闸门关着时 NewProvider 没有如实回错")
	} else if !strings.Contains(err.Error(), doctor.EnvAllowNetwork) {
		t.Errorf("出网闸门关着的错误没有点名环境变量：%v", err)
	}
	// ② Ollama 就绪度那道原语：同样不许碰网。
	if _, err := deps.OllamaStatus(provider); err == nil {
		t.Error("闸门关着时 OllamaStatus 没有如实回错")
	} else if !strings.Contains(err.Error(), doctor.EnvAllowNetwork) {
		t.Errorf("出网闸门关着的 OllamaStatus 错误没有点名环境变量：%v", err)
	}
	if calls := doctor.NetworkCalls(); calls != 0 {
		t.Errorf("闸门关着却发了 %d 次网络调用（落痕哨兵）", calls)
	}

	// ③ 整条体检：一行 `未执行`、`ms` 恒 0、聚合为假、零落痕。
	config := map[string]any{"llm": map[string]any{"providers": []any{
		map[string]any{"name": "api", "model": "gpt-x"},
	}}}
	rows, err := doctor.Run(deps, config, doctor.DefaultTimeout)
	if err != nil {
		t.Fatalf("闸门关着时 Run 不该回原语错误：%v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("应当只有一行结论，实际 %d 行", len(rows))
	}
	row := rows[0]
	if row.OK || row.MS != 0 {
		t.Errorf("闸门关着时的结论字段不对：%+v", row)
	}
	if row.Detail != doctor.GateNote(doctor.EnvAllowNetwork) {
		t.Errorf("闸门关着时的措辞不对：%q（期望 %q）",
			row.Detail, doctor.GateNote(doctor.EnvAllowNetwork))
	}
	for _, forbidden := range []string{"不可达", "未运行", "HTTP", "连接"} {
		if strings.Contains(row.Detail, forbidden) {
			t.Errorf("落进了「试过了但连不上」的形状（含 %q）：%s", forbidden, row.Detail)
		}
	}
	if doctor.AnyOK(rows) {
		t.Error("闸门关着时竟然判「有 provider 可达」")
	}
	if calls := doctor.NetworkCalls(); calls != 0 {
		t.Errorf("闸门关着却发了 %d 次网络调用（落痕哨兵）", calls)
	}

	// ④ Ollama 那一条分支也不许漏（前置检查会先问就绪度）。
	config = map[string]any{"llm": map[string]any{"providers": []any{
		map[string]any{"name": "ollama", "model": "qwen:7b", "base_url": "http://localhost:11434"},
	}}}
	rows, err = doctor.Run(deps, config, doctor.DefaultTimeout)
	if err != nil {
		t.Fatalf("闸门关着时 Run（ollama）不该回原语错误：%v", err)
	}
	if len(rows) != 1 || rows[0].Detail != doctor.GateNote(doctor.EnvAllowNetwork) {
		t.Errorf("Ollama 前置检查那一档没有如实回「未执行」：%+v", rows)
	}
	if calls := doctor.NetworkCalls(); calls != 0 {
		t.Errorf("闸门关着却发了 %d 次网络调用（落痕哨兵）", calls)
	}
}

// TestGateOpenUsesPrimitives 闸门**开着**时原语真的被走到 —— 而且**不用真出网**就能证：
// `NewProvider` 生产实现的第一件事是记落痕、然后才是构造网关（请求发生在更后面），
// 所以"哨兵 +1"就是"闸门没写死"的一手证据（§10.4 第 55 条：单测不许真出网）。
func TestGateOpenUsesPrimitives(t *testing.T) {
	open := func(string) string { return "1" }
	if doctor.GateClosedNetwork(open) {
		t.Fatal("闸门开着却仍报关着")
	}
	if !doctor.GateClosedNetwork(func(string) string { return "" }) {
		t.Fatal("闸门关着却没报关着")
	}
	doctor.ResetSentinels()
	deps := doctor.System(doctor.SystemOptions{GateEnv: open})
	provider := llm.ProviderConfig{Name: "api", BaseURL: "https://api.example.com/v1", Model: "gpt-x"}
	if _, err := deps.NewProvider(provider, doctor.DefaultTimeout, doctor.GatewayRetries); err != nil {
		t.Fatalf("闸门开着时 NewProvider 竟然失败：%v", err)
	}
	if calls := doctor.NetworkCalls(); calls != 1 {
		t.Errorf("闸门开着时原语没记落痕：NetworkCalls=%d", calls)
	}
}

// TestProductionModelCacheDirFollowsReference 生产那一份**两级回落**规则本身
// （金标里的 `model_cache_dir` 是注入的假件，按同一规则给值 ⇒ 规则漂移它看不出来，
// 所以这里用真 `setenv` 直接钉）。
func TestProductionModelCacheDirFollowsReference(t *testing.T) {
	deps := doctor.System(doctor.SystemOptions{GateEnv: func(string) string { return "" }})
	home := filepath.Join(t.TempDir(), "home")
	t.Setenv("HOME", home)
	if runtime.GOOS == "windows" {
		// os.UserHomeDir reads USERPROFILE on Windows.
		t.Setenv("USERPROFILE", home)
	}
	t.Setenv(doctor.EmbedCacheEnv, "")
	want := filepath.Join(home, "deployfix-data", "models")
	if got := deps.ModelCacheDir(); got != want {
		t.Errorf("默认落点不对：%q（期望 %q）", got, want)
	}
	override := filepath.Join(t.TempDir(), "cache")
	t.Setenv(doctor.EmbedCacheEnv, override)
	if got := deps.ModelCacheDir(); got != override {
		t.Errorf("环境变量覆盖没生效：%q（期望 %q）", got, override)
	}
}

// TestIsDirAndListDirAreRealReads 只读面走真文件系统（读面不挂闸门；写面这一层没有）。
func TestIsDirAndListDirAreRealReads(t *testing.T) {
	deps := doctor.System(doctor.SystemOptions{GateEnv: func(string) string { return "" }})
	root := t.TempDir()
	if !deps.IsDir(root) {
		t.Errorf("IsDir 对真目录回了假：%s", root)
	}
	file := filepath.Join(root, "models--org--name")
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	names := deps.ListDir(root)
	if len(names) != 1 || names[0] != "models--org--name" {
		t.Errorf("ListDir 读数不对：%v", names)
	}
	if deps.IsDir(file) {
		t.Error("IsDir 对文件回了真")
	}
}

// TestConstantsKeyOrder 常量表的键序是契约（保序对象，HTTP 面按它读）。
func TestConstantsKeyOrder(t *testing.T) {
	obj := doctor.Constants()
	got := []string{}
	for _, field := range obj.Fields() {
		got = append(got, field.Key)
	}
	want := []string{"ping_message", "default_timeout_s", "gateway_retries", "detail_limit",
		"other_detail_limit", "reply_limit", "no_provider_name", "no_providers_detail",
		"ollama_precheck_prefix", "reply_prefix", "default_embed_model", "embed_cache_env",
		"embed_api_detail", "embed_missing_detail", "embed_model_dir_prefix", "gates"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("常量表键序变了：%v", got)
	}
	if gates := goldenObj(obj, "gates"); gates == nil || len(gates.Fields()) != 1 {
		t.Error("gates 那一格不对")
	}
}

func goldenObj(object *pyjson.Object, key string) *pyjson.Object {
	value, ok := object.Get(key)
	if !ok {
		return nil
	}
	target, _ := value.(*pyjson.Object)
	return target
}
