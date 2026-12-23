package selfcheck

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"deployfix/src/internal/secrets"
)

// ── E1 私有镜像仓库凭据：判据 ─────────────────────────────────────────────
//
// 这几条纪律各有一条判据，且**都能被"挖空修复"反证**：
//
//	0700 临时目录   ← PrepareDockerConfig 不 chmod / MkdirTemp 换成 MkdirAll(0777) 就红
//	调用后删除      ← 去掉 defer cleanup() 就红
//	argv 不含令牌   ← 把令牌塞进 argv（比如 docker login -p）就红
//	日志脱敏        ← 去掉 maskPullOutput 就红
//	未配置走老路    ← 把 nil 缝当"也要建临时目录"就红

// testCredentialToken 是一个"长得像真令牌"的串（够长，MaskText 会打码成点号 + 后 4 位）。
const testCredentialToken = "s3cr3t-registry-token-abcdef"

// credentialPullDeps 装配 PullImage 用到的原语，并**记录每次调用的 argv 与 env**。
func credentialPullDeps(t *testing.T, script map[string]*ProcResult,
	calls *[]string, envs *[]map[string]string) Deps {
	t.Helper()
	return Deps{
		Proc: func(argv []string, timeoutSeconds int, env map[string]string, stream bool) (*ProcResult, error) {
			key := strings.Join(argv, " ")
			*calls = append(*calls, key)
			// **nil 与空 map 要分开记**：老路径的子进程 env 是 nil（金标 calls 里就是 {"env":null}），
			// 记成 map{} 就把"多传了一个空环境"这个差异藏起来了。
			if env == nil {
				*envs = append(*envs, nil)
			} else {
				copied := map[string]string{}
				for name, value := range env {
					copied[name] = value
				}
				*envs = append(*envs, copied)
			}
			if result, present := script[key]; present {
				return result, nil
			}
			t.Fatalf("没有预期的命令：%v", argv)
			return nil, nil
		},
		Environ: func() map[string]string { return map[string]string{} },
	}
}

// TestPrepareDockerConfigIsPrivateAndSelfCleaning 钉 0700 目录 + 调用后删除 + 令牌只在文件里。
func TestPrepareDockerConfigIsPrivateAndSelfCleaning(t *testing.T) {
	env, cleanup, err := PrepareDockerConfig(RegistryCredential{
		Host: "registry.corp.example", Username: "ci", Token: testCredentialToken})
	if err != nil {
		t.Fatalf("准备临时 DOCKER_CONFIG 失败：%v", err)
	}
	directory := env["DOCKER_CONFIG"]
	if directory == "" {
		t.Fatal("返回的 env 里没有 DOCKER_CONFIG（令牌没地方给 docker 用）")
	}
	defer cleanup()

	// 0700 / 0600 只在 POSIX 上判得了（Windows 的 os.Stat 把目录报成 0777，那是宿主语义）。
	if runtime.GOOS != "windows" {
		info, statErr := os.Stat(directory)
		if statErr != nil {
			t.Fatalf("临时目录不存在：%v", statErr)
		}
		if perm := info.Mode().Perm(); perm != 0o700 {
			t.Errorf("临时 DOCKER_CONFIG 目录权限 = %#o（必须 0700：别的用户不能读令牌）", perm)
		}
		configInfo, statErr := os.Stat(filepath.Join(directory, "config.json"))
		if statErr != nil {
			t.Fatalf("config.json 不存在：%v", statErr)
		}
		if perm := configInfo.Mode().Perm(); perm != 0o600 {
			t.Errorf("config.json 权限 = %#o（必须 0600）", perm)
		}
	}

	// 令牌只在文件里：内容必须是 docker 认的 auths.<host>.auth = base64(user:token)。
	raw, readErr := os.ReadFile(filepath.Join(directory, "config.json"))
	if readErr != nil {
		t.Fatalf("读 config.json 失败：%v", readErr)
	}
	var document map[string]any
	if jsonErr := json.Unmarshal(raw, &document); jsonErr != nil {
		t.Fatalf("config.json 不是合法 JSON：%v", jsonErr)
	}
	auths, _ := document["auths"].(map[string]any)
	entry, present := auths["registry.corp.example"].(map[string]any)
	if !present || entry == nil {
		t.Fatalf("auths 里没有 registry.corp.example：%s", string(raw))
	}
	encoded, _ := entry["auth"].(string)
	decoded, decodeErr := base64.StdEncoding.DecodeString(encoded)
	if decodeErr != nil {
		t.Fatalf("auth 不是 base64：%v", decodeErr)
	}
	if string(decoded) != "ci:"+testCredentialToken {
		t.Errorf("auth 解出来是 %q（期望 用户名:令牌）", string(decoded))
	}
	// 环境变量的值里**没有**令牌：DOCKER_CONFIG 只给目录路径。
	for name, value := range env {
		if strings.Contains(value, testCredentialToken) {
			t.Fatalf("环境变量 %s 的值里出现了令牌（应当只有目录路径）", name)
		}
	}

	// 调用后删除。
	cleanup()
	if _, statErr := os.Stat(directory); !os.IsNotExist(statErr) {
		t.Errorf("cleanup 之后临时目录还在：%v", statErr)
	}
}

// TestPullImageKeepsTheTokenOutOfArgvAndLogs 钉 argv 不含令牌 + 日志脱敏。
//
// 手法：让假 docker 把**令牌原样回显**到 stderr（真 docker 在 401 里会带回显），
// 再看 PullImage 返回的原因有没有把它漏出去 —— 漏了就说明出口没脱敏。
func TestPullImageKeepsTheTokenOutOfArgvAndLogs(t *testing.T) {
	calls := []string{}
	envs := []map[string]string{}
	echoing := "Error response from daemon: unauthorized: bad token " + testCredentialToken
	deps := credentialPullDeps(t, map[string]*ProcResult{
		"docker pull registry.corp.example/team/app:1.0": {Code: 1, Stderr: []byte(echoing)},
	}, &calls, &envs)
	deps.RegistryCreds = registryCredsFrom(map[string]any{
		"registry": map[string]any{"credentials": map[string]any{
			"registry.corp.example": map[string]any{
				"username": "ci", "token_ref": "env:TEST_REGISTRY_TOKEN"}}},
	}, func() map[string]string {
		return map[string]string{"TEST_REGISTRY_TOKEN": testCredentialToken}
	}, secrets.KeychainEnv{}, "linux")

	var progress []string
	ok, why := PullImage(deps, "registry.corp.example/team/app:1.0", 60, "", nil,
		func(message string) { progress = append(progress, message) })
	if ok {
		t.Fatalf("docker 回了 401 却报成功：%s", why)
	}

	// argv 一个字都不能有令牌。
	for _, call := range calls {
		if strings.Contains(call, testCredentialToken) {
			t.Fatalf("argv 里出现了令牌（会进 ps / 进程表 history）：%s", call)
		}
	}
	// 但**应该**有 DOCKER_CONFIG 环境（否则凭据根本没交给 docker）。
	foundDockerConfig := false
	for _, env := range envs {
		if directory := env["DOCKER_CONFIG"]; directory != "" {
			foundDockerConfig = true
			if strings.Contains(directory, testCredentialToken) {
				t.Fatalf("DOCKER_CONFIG 的值里出现了令牌：%s", directory)
			}
			if _, err := os.Stat(directory); !os.IsNotExist(err) {
				t.Errorf("PullImage 返回后临时 DOCKER_CONFIG 目录还在：%s", directory)
			}
		}
	}
	if !foundDockerConfig {
		t.Error("配置了凭据却没把 DOCKER_CONFIG 传给 docker（凭据等于没生效）")
	}

	// 日志/结论脱敏。
	if strings.Contains(why, testCredentialToken) {
		t.Fatalf("失败原因里出现了令牌明文：%s", why)
	}
	if !strings.Contains(why, "••••") {
		t.Errorf("失败原因里没看到打码痕迹（说明这条判据没真的经过 maskPullOutput）：%s", why)
	}
	for _, message := range progress {
		if strings.Contains(message, testCredentialToken) {
			t.Fatalf("进度句里出现了令牌：%s", message)
		}
	}

	// 失败话术必须明确"已经试过配置里的凭据"（否则用户会以为产品没读配置）。
	if !strings.Contains(why, "已尝试用") || !strings.Contains(why, "registry.corp.example") {
		t.Errorf("失败话术没点明「已经用配置里的凭据试过」：%s", why)
	}
}

// TestPullImageWithNoCredentialConfigIsByteIdenticalToOldPath 钉"未配置 ⇒ 老路逐字节不变"。
//
// 判据下在**可观察面**上：既没有 DOCKER_CONFIG 注入（env 仍为 nil，与老代码一致），
// 也没有多出任何一次子进程（不多问一次凭据、不多建一个目录、不多起一条 docker load）。
func TestPullImageWithNoCredentialConfigIsByteIdenticalToOldPath(t *testing.T) {
	calls := []string{}
	envs := []map[string]string{}
	deps := credentialPullDeps(t, map[string]*ProcResult{
		"docker pull nginx:1.25": {Code: 0, Stdout: []byte("done")},
	}, &calls, &envs)
	// **不设** RegistryCreds / OfflineImageDir（= 默认配置那一档）。
	if deps.RegistryCreds != nil || deps.OfflineImageDir != "" {
		t.Fatal("这个用例的前提是两条缝都空着")
	}
	if RegistryCredsFromConfig(map[string]any{}, nil) != nil {
		t.Fatal("空配置却造出了 RegistryCreds（可空缝没生效）")
	}
	if RegistryCredsFromConfig(map[string]any{
		"registry": map[string]any{"credentials": map[string]any{}},
	}, nil) != nil {
		t.Fatal("空的 [registry.credentials] 却造出了 RegistryCreds（默认配置会让老路多跑一截）")
	}

	ok, why := PullImage(deps, "nginx:1.25", 600, "", nil, nil)
	if !ok || why != "已拉取" {
		t.Fatalf("老路径的结论变了：ok=%v why=%q", ok, why)
	}
	if len(calls) != 1 || calls[0] != "docker pull nginx:1.25" {
		t.Fatalf("老路径的调用序列变了：%v", calls)
	}
	if envs[0] != nil {
		t.Fatalf("老路径的子进程 env 本该是 nil（现在是 %v）—— 金标 calls 会看出这个差异", envs[0])
	}
}

// TestRegistryCredsResolveReadsRefsAndNeverEchoesTheValue 钉"只存引用"与"不回显"。
func TestRegistryCredsResolveReadsRefsAndNeverEchoesTheValue(t *testing.T) {
	environ := func() map[string]string {
		return map[string]string{
			"TEST_REGISTRY_TOKEN": testCredentialToken,
			"EMPTY_TOKEN":         "  ",
		}
	}
	keychain := secrets.KeychainEnv{
		Which: func(string) string { return "/usr/bin/secret-tool" },
		Run: func(argv []string, input string) (int, string) {
			return 0, "keychain-secret-value"
		},
	}
	creds := registryCredsFrom(map[string]any{
		"registry": map[string]any{"credentials": map[string]any{
			"registry.corp.example": map[string]any{
				"username": "ci", "token_ref": "env:TEST_REGISTRY_TOKEN"},
			"keychain.corp.example": map[string]any{
				"username": "ci", "token_ref": "keychain:deployfix/registry/keychain.corp.example"},
			"empty.corp.example": map[string]any{
				"username": "ci", "token_ref": "env:EMPTY_TOKEN"},
			// 用户把令牌明文误填进 token_ref 的档：**不许回显**（否则日志里就是明文令牌）。
			"mistake.corp.example": map[string]any{
				"username": "ci", "token_ref": testCredentialToken},
		}},
	}, environ, keychain, "linux")
	if creds == nil {
		t.Fatal("配了凭据却回了 nil")
	}

	fromEnv, configured := creds.Lookup("registry.corp.example/team/app:1.0")
	if !configured || fromEnv.Token != testCredentialToken {
		t.Fatalf("env: 引用没解析出来：configured=%v token=%q", configured, fromEnv.Token)
	}
	fromKeychain, configured := creds.Lookup("keychain.corp.example/team/app:1.0")
	if !configured || fromKeychain.Token != "keychain-secret-value" {
		t.Fatalf("keychain: 引用没解析出来：configured=%v token=%q", configured, fromKeychain.Token)
	}
	empty, configured := creds.Lookup("empty.corp.example/team/app:1.0")
	if !configured {
		t.Fatal("配了的 host 应当 configured=true（取不到值也算配置过）")
	}
	if empty.Token != "" || empty.ResolveError == "" {
		t.Fatalf("取不到值时应当 Token 空 + ResolveError 说原因：%+v", empty)
	}
	if strings.Contains(empty.ResolveError, testCredentialToken) {
		t.Fatal("ResolveError 里出现了令牌")
	}
	mistake, _ := creds.Lookup("mistake.corp.example/team/app:1.0")
	if mistake.ResolveError == "" {
		t.Fatal("明文令牌填进 token_ref 时必须报错（而不是当成合法引用用掉）")
	}
	if strings.Contains(mistake.ResolveError, testCredentialToken) {
		t.Fatalf("报错把误填的令牌原样回显了（就是泄漏）：%s", mistake.ResolveError)
	}
	// 没配的 host 不算"配置过"（否则每次拉公开镜像都会被记一笔）。
	if _, configured := creds.Lookup("nginx:1.25"); configured {
		t.Error("docker.io 没配凭据却报 configured")
	}
	// 打码：%v 一个凭据结构体不能把令牌带出去。
	if strings.Contains(fromEnv.String(), testCredentialToken) {
		t.Errorf("RegistryCredential.String() 泄漏了令牌：%s", fromEnv.String())
	}
}

// TestPullImageReportsUnusableCredentialInsteadOfPretending 钉"配了但取不到 ⇒ 明说"。
func TestPullImageReportsUnusableCredentialInsteadOfPretending(t *testing.T) {
	calls := []string{}
	envs := []map[string]string{}
	deps := credentialPullDeps(t, map[string]*ProcResult{
		"docker pull registry.corp.example/team/app:1.0": {Code: 1, Stderr: []byte("unauthorized")},
	}, &calls, &envs)
	deps.RegistryCreds = registryCredsFrom(map[string]any{
		"registry": map[string]any{"credentials": map[string]any{
			"registry.corp.example": map[string]any{
				"username": "ci", "token_ref": "env:MISSING_TOKEN"}}},
	}, func() map[string]string { return map[string]string{} }, secrets.KeychainEnv{}, "linux")

	ok, why := PullImage(deps, "registry.corp.example/team/app:1.0", 60, "", nil, nil)
	if ok {
		t.Fatalf("拉取应当失败：%s", why)
	}
	for _, needle := range []string{"取不到真值", "MISSING_TOKEN", "keychain:"} {
		if !strings.Contains(why, needle) {
			t.Errorf("失败话术缺 %q：%s", needle, why)
		}
	}
	// 没解析出令牌 ⇒ 绝不建临时 config.json（不该写一个空 auths 骗 docker）。
	for _, env := range envs {
		if env["DOCKER_CONFIG"] != "" {
			t.Errorf("凭据没解析出来却注入了 DOCKER_CONFIG：%v", env)
		}
	}
}

// TestPullCredentialsConfiguredDrivesTheFailureWording 钉「配了凭据 ⇒ 失败话术点明」这条组装。
//
// runselfcheck.go 的两处 AuthHint 分支用这个组合决定话术：配置里有没有这个 host
// （pullCredentialsConfigured）→ 有就换成带"已用配置里的凭据试过"的那一版。
func TestPullCredentialsConfiguredDrivesTheFailureWording(t *testing.T) {
	creds := registryCredsFrom(map[string]any{
		"registry": map[string]any{"credentials": map[string]any{
			"registry.corp.example": map[string]any{
				"username": "ci", "token_ref": "env:TEST_REGISTRY_TOKEN"}}},
	}, func() map[string]string { return map[string]string{} },
		secrets.KeychainEnv{}, "linux")

	withCreds := Deps{RegistryCreds: creds}
	if !pullCredentialsConfigured(withCreds, [][2]string{{"registry.corp.example/team/app:1.0", "401"}}) {
		t.Fatal("配了凭据却报「没配」（失败话术会退回到不提配置的老版本）")
	}
	if pullCredentialsConfigured(withCreds, [][2]string{{"nginx:1.25", "401"}}) {
		t.Fatal("没配凭据的 host 不该报「配了」")
	}
	if pullCredentialsConfigured(Deps{}, [][2]string{{"registry.corp.example/team/app:1.0", "401"}}) {
		t.Fatal("空缝（nil）时不该报「配了」—— 老路径的话术必须逐字节不变")
	}
	// 组装出来的那一版话术必须同时带「已用配置里的凭据」与手动兜底。
	wording := AuthNextStepsFor("registry.corp.example", pullCredentialsConfigured(withCreds,
		[][2]string{{"registry.corp.example/team/app:1.0", "401"}}))
	if !strings.Contains(wording, "已用 config.toml 里 [registry.credentials] 配置的凭据试过") {
		t.Errorf("话术没点明已经试过配置里的凭据：%s", wording)
	}
	if !strings.Contains(wording, "docker login registry.corp.example") {
		t.Errorf("话术丢了手动兜底的 docker login：%s", wording)
	}
}

// TestAuthNextStepsForSaysCredentialWasTried 钉"已尝试用配置里的凭据"那一档话术。
func TestAuthNextStepsForSaysCredentialWasTried(t *testing.T) {
	plain := AuthNextSteps("registry.corp.example")
	if got := AuthNextStepsFor("registry.corp.example", false); got != plain {
		t.Errorf("tried=false 必须逐字节等于 AuthNextSteps： got %q want %q", got, plain)
	}
	tried := AuthNextStepsFor("registry.corp.example", true)
	if !strings.Contains(tried, "已用 config.toml 里 [registry.credentials] 配置的凭据试过") {
		t.Errorf("没点明「已经试过配置里的凭据」：%s", tried)
	}
	// 手动兜底 docker login 仍在（它是用户第二条路，不是被删掉的旧路）。
	if !strings.Contains(tried, "docker login registry.corp.example") {
		t.Errorf("手动兜底 docker login 丢了：%s", tried)
	}
}
