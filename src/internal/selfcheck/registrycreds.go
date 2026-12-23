package selfcheck

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"deployfix/src/internal/secrets"
)

// 本文件是**私有镜像仓库凭据**（M1 · E1）的判据层。
//
// 要治的病（审查第 24 条）：今天只在拉取失败之后提示 `docker login <registry>`，
// 配置里没有任何凭据入口 ⇒ 私有仓库（企业内网最常见）永远拉不下来，用户得手动 login
// 到每一台机器上。
//
// 三条纪律（与 `internal/secrets` 的 D41/D47 同一族）：
//
//  1. **配置里只存引用**：`[registry.credentials."<host>"]` 只有 `username` 与 `token_ref`，
//     token_ref 只认 `env:名字` / `keychain:deployfix/registry/<host>` 两种写法；
//     真值不进配置文件（也不进 git）。
//  2. **令牌不进 argv**：拉取前把它摊成一次性 `DOCKER_CONFIG` 目录（0700 + 0600 的
//     config.json），子进程环境里只有**目录路径**，命令行里一个字都没有。
//  3. **令牌不进日志**：进度句 / 失败结论 / 返回的 `why` 都不含真值；万一 docker
//     自己把令牌回显到输出里，出口处再过一遍 `secrets.MaskText`。
//
// 可空缝：`Deps.RegistryCreds` 为 nil（= 没配）时 `PullImage` 走**与今天逐字节相同**的老路
// （既不解析引用、也不建临时目录，更不会多出任何一个子进程）。

// RegistryCredential 是**一张镜像会用到的**仓库凭据。
//
// `Token` 是明文，但它只活在本层与一次性的 config.json 里 —— **绝不进 argv、绝不进
// 日志/结论文案**。`String()` 打码，防止哪天有人 `%v` 打日志把令牌带出去。
type RegistryCredential struct {
	// Host 是镜像引用的注册表主机（`RegistryOf` 的口径：没有 host 就是 `docker.io`）。
	Host string
	// Username 配置里写的账号名（私有仓库通常就是用户名）。
	Username string
	// Token 解析后的令牌明文。**只在 PrepareDockerConfig 里落盘一次**。
	Token string
	// ResolveError 是 token_ref 取不到真值时的原因（人话，**不含真值**）。
	//
	// 非空 = 配置里**确实配了**这个 host，但引用取不到 ⇒ 调用方必须如实报错，
	// 不许"当没配"静默假装凭据生效了。
	ResolveError string
}

// String 打码：凭据结构体一旦被 `%v` 打进日志，令牌不能跟着出去。
func (c RegistryCredential) String() string {
	return "RegistryCredential{host=" + c.Host + ", username=" + c.Username + ", token=••••}"
}

// registryEntry 是配置里的一行（host → 账号 + 引用）；真值在 Lookup 时才解析。
type registryEntry struct {
	username string
	tokenRef string
}

// RegistryCreds 是 `[registry.credentials]` 的只读视图（按 host 查）。
//
// 构造见 `RegistryCredsFromConfig`；单测用 `registryCredsFrom` 注入假凭据库。
type RegistryCreds struct {
	entries  map[string]registryEntry
	environ  func() map[string]string
	keychain secrets.KeychainEnv
	platform string
}

// RegistryCredsFromConfig 从应用配置里读出 `[registry.credentials]`。
//
// **没配就回 nil**（可空缝的语义）：这样 `PullImage` 的调用序列与今天逐字节相同，
// 既有的 selfcheck 金标一个字都不动。提前判空还有第二个作用：默认配置下**不碰凭据库**
// （`RuntimeKeychain()` 在 Windows 上会问一次 `os.Executable()` —— 金标/单测里完全不必）。
func RegistryCredsFromConfig(cfg map[string]any, environ func() map[string]string) *RegistryCreds {
	if len(registryEntriesOf(cfg)) == 0 {
		return nil
	}
	return registryCredsFrom(cfg, environ, secrets.RuntimeKeychain(), secrets.CurrentPlatform())
}

// registryCredsFrom 是上一行的**注入版**（单测给假凭据库 / 假平台，不碰真 keyring）。
func registryCredsFrom(cfg map[string]any, environ func() map[string]string,
	keychain secrets.KeychainEnv, platform string) *RegistryCreds {
	entries := registryEntriesOf(cfg)
	if len(entries) == 0 {
		return nil
	}
	return &RegistryCreds{entries: entries, environ: environ, keychain: keychain, platform: platform}
}

// Lookup 按镜像引用找凭据。
//
// 第二个返回值是「这个 host **在配置里**」——它**不等于**取到了真值：取不到时
// `Token == ""` 且 `ResolveError` 说清原因。调用方必须把这两档分开处理：
// 没配 → 老路；配了但取不到 → 如实点破（同一次拉取仍然会试，免得好好的公开镜像
// 因为一条过期的私有仓库配置而拉不下来；但失败文案必须说清是凭据的问题）。
func (c *RegistryCreds) Lookup(image string) (RegistryCredential, bool) {
	if c == nil {
		return RegistryCredential{}, false
	}
	host := strings.ToLower(RegistryOf(image))
	entry, ok := c.entries[host]
	if !ok {
		return RegistryCredential{}, false
	}
	credential := RegistryCredential{Host: host, Username: entry.username}
	token, err := c.resolve(entry.tokenRef)
	if err != nil {
		credential.ResolveError = err.Error()
		return credential, true
	}
	credential.Token = token
	return credential, true
}

// ConfiguredFor 只回答"这个 host 在配置里有没有凭据"（**不解析引用、不碰凭据库**）。
//
// 失败话术用它判断"是不是已经试过配置里的凭据"，所以它不能有副作用。
func (c *RegistryCreds) ConfiguredFor(image string) bool {
	if c == nil {
		return false
	}
	_, ok := c.entries[strings.ToLower(RegistryOf(image))]
	return ok
}

// resolve 把 token_ref 解析成真值。两种写法（**只有这两种**）：
//
//	env:NAME                              令牌在环境变量里（CI / 一次性最直白）
//	keychain:deployfix/registry/<host>    OS 凭据库（复用 internal/secrets 的抽象）
//
// ⚠ 认不出来时**不回显**收到的内容：用户如果把令牌本身误填进 token_ref，回显就是泄漏。
func (c *RegistryCreds) resolve(ref string) (string, error) {
	text := strings.TrimSpace(ref)
	switch {
	case text == "":
		return "", errors.New("token_ref 为空：写 `env:名字` 或 " +
			"`keychain:deployfix/registry/<host>`")
	case strings.HasPrefix(text, "env:"):
		name := strings.TrimSpace(text[len("env:"):])
		if name == "" {
			return "", errors.New("token_ref 的 `env:` 后面没写环境变量名")
		}
		env := map[string]string{}
		if c.environ != nil {
			env = c.environ()
		}
		token := strings.TrimSpace(env[name])
		if token == "" {
			return "", errors.New("环境变量 " + name + " 是空的（token_ref 指向它）——" +
				"先在当前 shell / 服务环境里设置它，或改用 `keychain:` 引用")
		}
		return token, nil
	case strings.HasPrefix(text, secrets.RefPrefix):
		token, ok := c.keychain.GetRef(text, c.platform)
		if !ok || strings.TrimSpace(token) == "" {
			return "", errors.New("凭据库取不到 " + text + "（后端不可用或没登记过；" +
				"服务器/无桌面 Linux 通常没有 keyring ⇒ 改用 `env:名字`）")
		}
		return strings.TrimSpace(token), nil
	default:
		return "", errors.New("token_ref 只认 `env:名字` 或 `keychain:服务/账户` 两种写法；" +
			"**不要把令牌明文写进配置文件**（这里不回显收到的内容，避免把误填的令牌打进日志）")
	}
}

// registryEntriesOf 把 `[registry.credentials]` 摊平成 host(小写) → 行。
//
// 空表 / 缺段 / 类型不对一律当"没配"（回 nil）—— 默认配置里那张表就是空的。
func registryEntriesOf(cfg map[string]any) map[string]registryEntry {
	if cfg == nil {
		return nil
	}
	registry, ok := cfg["registry"].(map[string]any)
	if !ok {
		return nil
	}
	credentials, ok := registry["credentials"].(map[string]any)
	if !ok || len(credentials) == 0 {
		return nil
	}
	out := make(map[string]registryEntry, len(credentials))
	for key, value := range credentials {
		host := strings.ToLower(strings.TrimSpace(key))
		if host == "" {
			continue
		}
		table, ok := value.(map[string]any)
		if !ok {
			continue
		}
		username := strings.TrimSpace(registryText(table["username"]))
		tokenRef := strings.TrimSpace(registryText(table["token_ref"]))
		if username == "" && tokenRef == "" {
			continue
		}
		out[host] = registryEntry{username: username, tokenRef: tokenRef}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// registryText 把配置里的标量读成字符串（不是标量就给空串）。
func registryText(value any) string {
	if text, ok := value.(string); ok {
		return text
	}
	return ""
}

// ── 一次性 DOCKER_CONFIG ────────────────────────────────────────────────────

// PrepareDockerConfig 为一次镜像拉取准备**一次性** DOCKER_CONFIG：
// 0700 的临时目录 + 0600 的 config.json（`auths.<host>.auth = base64(user:token)`）。
//
// 返回的 env 只含 `DOCKER_CONFIG=<目录>` —— 令牌只在文件里，argv 与环境变量里都没有它。
// 调用方**必须**执行返回的 cleanup（`defer cleanup()`，成功/失败/异常路径都要）：
// 令牌在盘上只活这一次调用。
//
// 为什么这里直接走 os（而不是 Deps.FS）：与 `secrets.Askpass` 同一条先例 —— 这是**临时的、
// 自动删除的、在工程树之外**的支撑目录，不是"改用户的机器"；挂写闸门反而会让"子进程闸门
// 开着、写闸门关着"的半开组合把私有仓库拉取变成一句看不懂的报错。
func PrepareDockerConfig(credential RegistryCredential) (map[string]string, func(), error) {
	if strings.TrimSpace(credential.Host) == "" {
		return nil, nil, errors.New("凭据缺少 host，没法写 docker config.json 的 auths")
	}
	if credential.Token == "" {
		return nil, nil, errors.New("凭据没有令牌真值（token_ref 没解析出来），不写空的 auths")
	}
	directory, err := os.MkdirTemp("", "deployfix-docker-config-")
	if err != nil {
		return nil, nil, errors.New("建临时 DOCKER_CONFIG 目录失败：" + err.Error())
	}
	cleanup := func() { _ = os.RemoveAll(directory) }
	// MkdirTemp 默认就是 0700；显式 chmod 一次，免得受 umask / 平台默认影响。
	if err := os.Chmod(directory, 0o700); err != nil {
		cleanup()
		return nil, nil, errors.New("临时 DOCKER_CONFIG 目录改不成 0700：" + err.Error())
	}
	payload, err := json.Marshal(dockerConfigDocument(credential))
	if err != nil {
		cleanup()
		return nil, nil, errors.New("序列化 docker config.json 失败：" + err.Error())
	}
	path := filepath.Join(directory, "config.json")
	if err := os.WriteFile(path, payload, 0o600); err != nil {
		cleanup()
		return nil, nil, errors.New("写临时 docker config.json 失败：" + err.Error())
	}
	_ = os.Chmod(path, 0o600)
	return map[string]string{"DOCKER_CONFIG": directory}, cleanup, nil
}

// dockerConfigDocument 是 docker CLI 认的 `{"auths": {host: {"auth": base64}}}`。
func dockerConfigDocument(credential RegistryCredential) map[string]any {
	encoded := base64.StdEncoding.EncodeToString(
		[]byte(credential.Username + ":" + credential.Token))
	auths := map[string]any{}
	for _, key := range dockerConfigHostKeys(credential.Host) {
		auths[key] = map[string]any{"auth": encoded}
	}
	return map[string]any{"auths": auths}
}

// dockerConfigHostKeys 是 config.json 里 auths 的键。
//
// Docker Hub 的历史键是 `https://index.docker.io/v1/`（docker login 写的就是它），
// 其它注册表就是 host 本身。两个都写：docker 只认它认识的那一个，多写不碍事。
func dockerConfigHostKeys(host string) []string {
	if host == "docker.io" {
		return []string{"docker.io", "https://index.docker.io/v1/"}
	}
	return []string{host}
}

// ── PullImage 的接缝 ───────────────────────────────────────────────────────

// pullCredentials 是一次 PullImage 用到的凭据（含一次性环境与清理钩子）。
type pullCredentials struct {
	// Env 要并进拉取子进程的环境变量（只有 `DOCKER_CONFIG=<临时目录>`；nil = 不注入）。
	Env map[string]string
	// Token 明文，**只用于出口处脱敏**，绝不进 argv / 日志。
	Token string
	// Cleanup 删除临时目录（nil = 没有要清理的）。
	Cleanup func()
	// Host 配置里的注册表主机（失败话术用；空 = 没配）。
	Host string
	// Problem 非空 = 配置里有这个 host 但这次没法用（引用取不到 / 临时目录建不出来）。
	// 调用方**仍然**试拉取（公开镜像/加速源可能好用），但失败结论必须带上它。
	Problem string
}

// pullCredentialsFor 按镜像引用准备凭据（可空缝：没配 → 零值，PullImage 逐字节走老路）。
func pullCredentialsFor(d Deps, image string) pullCredentials {
	if d.RegistryCreds == nil {
		return pullCredentials{}
	}
	credential, configured := d.RegistryCreds.Lookup(image)
	if !configured {
		return pullCredentials{}
	}
	host := credential.Host
	if host == "" {
		host = RegistryOf(image)
	}
	base := pullCredentials{Host: host, Token: credential.Token}
	if credential.ResolveError != "" {
		base.Token = ""
		base.Problem = "镜像 " + image + " 配了私有仓库凭据（" + host +
			"），但令牌引用取不到真值：" + credential.ResolveError
		return base
	}
	env, cleanup, err := PrepareDockerConfig(credential)
	if err != nil {
		base.Token = ""
		base.Problem = "准备私有仓库凭据失败（" + host + "）：" + err.Error()
		return base
	}
	base.Env = env
	base.Cleanup = cleanup
	return base
}

// maskPullOutput 把令牌从**任何要回显的文本**里抹掉（docker 的 stderr / 返回的结论）。
func maskPullOutput(text string, token string) string {
	if token == "" || text == "" {
		return text
	}
	return secrets.MaskText(text, []string{token})
}

// pullCredentialsConfigured 报告这批失败镜像里有没有"配置了凭据"的（失败话术用它点明
// 「已尝试用配置里的凭据」）。**不解析引用、不碰凭据库**。
func pullCredentialsConfigured(d Deps, failed [][2]string) bool {
	if d.RegistryCreds == nil {
		return false
	}
	for _, entry := range failed {
		if d.RegistryCreds.ConfiguredFor(entry[0]) {
			return true
		}
	}
	return false
}

// mergePullEnv 把凭据环境并进一次子进程的环境变量（nil 语义：两边都空 ⇒ nil，老路逐字节不变）。
//
// 注意**并**的顺序：凭据环境（DOCKER_CONFIG）覆盖同名基底，其余保留 —— NO_PROXY 重试那条
// 路会拿 Environ() 当前基底再叠 NO_PROXY，这里给的是"基底 + 凭据"。
func mergePullEnv(base map[string]string, extra map[string]string) map[string]string {
	if len(extra) == 0 {
		return base
	}
	merged := map[string]string{}
	for key, value := range base {
		merged[key] = value
	}
	for key, value := range extra {
		merged[key] = value
	}
	return merged
}
