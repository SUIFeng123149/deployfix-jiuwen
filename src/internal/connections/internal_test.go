package connections

import (
	"os"
	"path/filepath"
	"testing"

	"deployfix/src/internal/remote"
	"deployfix/src/internal/secrets"
)

// 金标之外的那几条：**装配**（§10.4 第 33 条：金标冻不住"生产装配点忘了接原语"）与
// Python 假值语义的边界（金标用例有限，这里把规则本身钉死）。

// TestSystemWithLocalCapabilitiesWiresLocalColumn 本机那一列必须真的接上。
//
// `LocalCapabilities == nil` 时 `LocalCapabilitiesOf` 回 nil → 能力矩阵里**没有 local 这一列**，
// 而端点照样 200（"看似成功"）。这里用一个假 builder 把"接上了"钉死，并顺带确认
// `CollectCapabilities` 真的会把它放进 `by_remote` / `dimensions`。
func TestSystemWithLocalCapabilitiesWiresLocalColumn(t *testing.T) {
	home := t.TempDir()
	called := 0
	deps := SystemWithLocalCapabilities(func(config map[string]any) (map[string]any, error) {
		called++
		return map[string]any{
			"host":       map[string]any{"os": "linux", "python": "3.10.12"},
			"container":  map[string]any{"daemon": true},
			"forms":      map[string]any{"compose": true, "systemd": true, "helm": false},
			"toolchains": map[string]any{"maven": map[string]any{"kind": "host"}},
			"kb":         map[string]any{"mode": "bm25"},
		}, nil
	})
	deps.AppDir = func() string { return home }
	merged, err := deps.CollectCapabilities(
		Options{Config: map[string]any{"home": home}, Environ: map[string]string{}},
		CollectOptions{IncludeLocal: true, Timeout: 30})
	if err != nil {
		t.Fatalf("合并能力视图失败：%v", err)
	}
	if called != 1 {
		t.Fatalf("本机能力表的 builder 应当被调用一次，实际 %d", called)
	}
	names := merged.Names()
	if len(names) != 1 || names[0] != LocalName {
		t.Fatalf("names 应当只有 %q，实际 %v", LocalName, names)
	}
	if cell := merged.Dimensions[LocalName]["container"]; cell != "yes" {
		t.Fatalf("本机那一列的 container 维度应当是 yes，实际 %q", cell)
	}
	// 没接的形态：LocalCapabilities == nil → 没有 local 列（这正是上面那条守卫要防的"静默空表"）。
	bare := System()
	bare.AppDir = func() string { return home }
	silent, err := bare.CollectCapabilities(
		Options{Config: map[string]any{"home": home}, Environ: map[string]string{}},
		CollectOptions{IncludeLocal: true, Timeout: 30})
	if err != nil {
		t.Fatalf("合并失败：%v", err)
	}
	if len(silent.Names()) != 0 {
		t.Fatalf("没接 LocalCapabilities 时本机列会静默消失，实际 names=%v", silent.Names())
	}
}

// TestSystemWiringIsComplete 每个生产装配点都必须非 nil —— 零值 `Deps{}` 会让整层静默降级
// （v0.56.54 的教训：`deployed.System()` 少写一行 `ProcDeps`，所有进程都被判成"已退出"）。
func TestSystemWiringIsComplete(t *testing.T) {
	deps := System()
	if deps.AppDir == nil {
		t.Fatal("System() 没接 AppDir")
	}
	if deps.Environ == nil {
		t.Fatal("System() 没接 Environ")
	}
	if deps.Now == nil {
		t.Fatal("System() 没接 Now")
	}
	if deps.EnsurePrivateKey == nil {
		// 真机验收抓到的装配缺口：这一条漏了就是"看起来成功、其实什么都没做"（私钥一直松着）
		t.Fatal("System() 没接 EnsurePrivateKey（私钥权限收紧会静默失效）")
	}
	if deps.keychain() == nil {
		t.Fatal("System() 拿不到凭据库")
	}
	backend := deps.keychain().Backend()
	if backend.Name == "" {
		t.Fatalf("凭据后端没有名字：%+v", backend)
	}
}

// TestRegistryPathPrecedence 数据目录的优先级：`config.home` → `DEPLOYFIX_HOME` → `APP_DIR`。
func TestRegistryPathPrecedence(t *testing.T) {
	deps := System()
	deps.AppDir = func() string { return "/app" }
	if got := deps.RegistryPath(Options{Config: map[string]any{"home": "/cfg"}}); got != "/cfg/remotes.json" {
		t.Fatalf("config.home 应优先：%s", got)
	}
	if got := deps.RegistryPath(Options{Environ: map[string]string{"DEPLOYFIX_HOME": "/env"}}); got != "/env/remotes.json" {
		t.Fatalf("DEPLOYFIX_HOME 应覆盖 APP_DIR：%s", got)
	}
	if got := deps.RegistryPath(Options{Environ: map[string]string{}}); got != "/app/remotes.json" {
		t.Fatalf("兜底应是 APP_DIR：%s", got)
	}
}

// TestRegistryRoundTripKeepsBytes 写出来的注册表能被自己读回，且**权限是 0600**。
func TestRegistryRoundTripKeepsBytes(t *testing.T) {
	home := t.TempDir()
	deps := System()
	entry := NewEntry()
	entry.Name = "prod"
	entry.Host = "example.com"
	entry.Tags = []string{"web"}
	path, err := deps.SaveRegistry(map[string]Entry{"prod": entry}, Options{
		Config: map[string]any{"home": home}})
	if err != nil {
		t.Fatalf("写注册表失败：%v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("注册表不在：%v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("注册表权限应当是 0600：%#o", info.Mode().Perm())
	}
	entries, err := deps.LoadRegistry(Options{Config: map[string]any{"home": home}})
	if err != nil {
		t.Fatalf("读注册表失败：%v", err)
	}
	back, ok := entries["prod"]
	if !ok {
		t.Fatalf("读回来的表里没有 prod：%v", entries)
	}
	if back.Host != "example.com" || len(back.Tags) != 1 || back.Tags[0] != "web" {
		t.Fatalf("读回来的条目不对：%+v", back)
	}
	if filepath.Base(path) != RegistryName {
		t.Fatalf("文件名应当是 %s：%s", RegistryName, path)
	}
}

// TestLoadRegistryEmptyFileIsEmpty 空文件 / 坏 JSON 的处理口径不同：
// Python 的 `json.loads("")` 抛错 → 这里如实报"注册表读取失败"，**不静默丢用户配置**。
func TestLoadRegistryBrokenFileIsError(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, RegistryName)
	if err := os.WriteFile(path, []byte("{not json"), 0o644); err != nil {
		t.Fatalf("写坏文件失败：%v", err)
	}
	if _, err := System().LoadRegistry(Options{Config: map[string]any{"home": home}}); err == nil {
		t.Fatal("坏 JSON 应当报错")
	}
	if err := os.Remove(path); err != nil {
		t.Fatalf("删文件失败：%v", err)
	}
	entries, err := System().LoadRegistry(Options{Config: map[string]any{"home": home}})
	if err != nil || len(entries) != 0 {
		t.Fatalf("文件不在应当是空表：%v %v", entries, err)
	}
}

// TestTruthyMatchesPython 假值归一（`str(x or "")` / `bool(x)` 的 Python 语义）。
func TestTruthyMatchesPython(t *testing.T) {
	cases := []struct {
		value any
		want  bool
	}{
		{nil, false}, {"", false}, {"0", true}, {0, false}, {0.0, false},
		{[]any{}, false}, {map[string]any{}, false}, {[]any{1}, true},
		{false, false}, {true, true},
	}
	for _, item := range cases {
		if got := truthy(item.value); got != item.want {
			t.Errorf("truthy(%#v) = %v，期望 %v", item.value, got, item.want)
		}
	}
	if got := asString(nil); got != "" {
		t.Errorf("asString(nil) 应为空串：%q", got)
	}
	if got := asString(true); got != "True" {
		t.Errorf("asString(true) 应为 True（Python 的 str()）：%q", got)
	}
	if _, err := asInt("abc"); err == nil {
		t.Error("asInt(\"abc\") 应当报错（Python 的 int() 抛 ValueError）")
	}
}

// TestPrivateKeyHookIsHonest 私钥权限钩子返回 `ok=false` 时要如实说出原因（不假装修好了）。
func TestPrivateKeyHookIsHonest(t *testing.T) {
	entry := NewEntry()
	entry.Credential.Identity = "/k/id_rsa"
	deps := System()
	deps.EnsurePrivateKey = func(string) map[string]any {
		return map[string]any{"ok": false, "changed": false, "message": "拿不到可靠主体"}
	}
	if got := deps.EnsureKeyPermissions(entry); got != "拿不到可靠主体" {
		t.Fatalf("应当如实返回原因：%q", got)
	}
	entry.Credential.Identity = ""
	if got := deps.EnsureKeyPermissions(entry); got != "" {
		t.Fatalf("没有私钥时不该动手：%q", got)
	}
}

// TestKeychainDefaultsAreReal 生产凭据库真的接上了 `internal/secrets`（拿得到后端名）。
func TestKeychainDefaultsAreReal(t *testing.T) {
	kc := SystemKeychain()
	backend := kc.Backend()
	if backend.Name != "libsecret" && backend.Name != "macos-security" &&
		backend.Name != "windows-credential-manager" {
		t.Fatalf("后端名不认识：%+v", backend)
	}
	if backend.Available && backend.Detail == "" {
		t.Fatalf("可用时应当有说明：%+v", backend)
	}
	var _ secrets.Backend = backend
	var _ remote.Target = NewEntry().Target(false, nil)
}

// TestCapabilityDimensionsReadsProductionShape 能力矩阵的 systemd / k8s 两格必须读**生产能力表**
// 里的真值，而不是历史遗留形状（P1b，审查 §7.1 连带项）。
//
// 现场：`capabilities.Host()` 只发 os / distro / arch / is_wsl / kernel / shell / python /
// elevation —— **没有 systemd、也没有 kubectl**。服务管理器在顶层 `services.systemd` /
// `services.windows_scm`，kubectl 在 `forms.k8s`。旧实现读 `host["systemd"]` /
// `host["kubectl"]` ⇒ 两格**永远取不到**，于是 Windows 那台明明有 SCM 报 no，
// 「装了 helm 就算能 k8s」把 k8s 维度的语义整个搞错。
//
// 判据（表驱动，都是生产能力表的真实形状）：
//
//	· 有 windows_scm、没有 systemd ⇒ systemd=yes（Windows 目标也算"有服务管理器"）
//	· forms.k8s=false 而 forms.helm=true ⇒ k8s=no（装了 helm ≠ 能 k8s）
//	· 老形状（host.systemd / host.kubectl）仍然生效（冻结金标与旧快照不许变）
func TestCapabilityDimensionsReadsProductionShape(t *testing.T) {
	cases := []struct {
		name string
		caps map[string]any
		want map[string]string
	}{
		{
			name: "windows_target_with_scm_is_systemd_yes",
			caps: map[string]any{
				"host":     map[string]any{"os": "windows"},
				"services": map[string]any{"systemd": false, "windows_scm": true},
				"forms":    map[string]any{"k8s": false},
			},
			want: map[string]string{"systemd": "yes", "k8s": "no"},
		},
		{
			name: "helm_without_kubectl_is_not_k8s",
			caps: map[string]any{
				"host":  map[string]any{"os": "linux"},
				"forms": map[string]any{"k8s": false, "helm": true},
			},
			want: map[string]string{"k8s": "no", "systemd": "unknown"},
		},
		{
			name: "kubectl_present_is_k8s_yes",
			caps: map[string]any{
				"forms": map[string]any{"k8s": true, "helm": false},
			},
			want: map[string]string{"k8s": "yes"},
		},
		{
			name: "legacy_host_keys_still_win_as_fallback",
			caps: map[string]any{
				"host": map[string]any{"systemd": true, "kubectl": true},
			},
			want: map[string]string{"systemd": "yes", "k8s": "yes"},
		},
		{
			name: "systemd_false_and_no_scm_is_no",
			caps: map[string]any{
				"services": map[string]any{"systemd": false, "windows_scm": false},
				"forms":    map[string]any{"k8s": false},
			},
			want: map[string]string{"systemd": "no", "k8s": "no"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := CapabilityDimensions(tc.caps)
			for key, want := range tc.want {
				if got[key] != want {
					t.Errorf("%s 维度：想要 %q，得到 %q（整表 %v）", key, want, got[key], got)
				}
			}
		})
	}
}
