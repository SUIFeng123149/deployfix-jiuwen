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

type RegistryCredential struct {
	Host string
	// Username 配置里写的账号名（私有仓库通常就是用户名）。
	Username     string
	Token        string
	ResolveError string
}

// String 打码：凭据结构体一旦被 `%v` 打进日志，令牌不能跟着出去。
func (c RegistryCredential) String() string {
	return "RegistryCredential{host=" + c.Host + ", username=" + c.Username + ", token=••••}"
}

type registryEntry struct {
	username string
	tokenRef string
}

type RegistryCreds struct {
	entries  map[string]registryEntry
	environ  func() map[string]string
	keychain secrets.KeychainEnv
	platform string
}

func RegistryCredsFromConfig(cfg map[string]any, environ func() map[string]string) *RegistryCreds {
	if len(registryEntriesOf(cfg)) == 0 {
		return nil
	}
	return registryCredsFrom(cfg, environ, secrets.RuntimeKeychain(), secrets.CurrentPlatform())
}

func registryCredsFrom(cfg map[string]any, environ func() map[string]string,
	keychain secrets.KeychainEnv, platform string) *RegistryCreds {
	entries := registryEntriesOf(cfg)
	if len(entries) == 0 {
		return nil
	}
	return &RegistryCreds{entries: entries, environ: environ, keychain: keychain, platform: platform}
}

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

func (c *RegistryCreds) ConfiguredFor(image string) bool {
	if c == nil {
		return false
	}
	_, ok := c.entries[strings.ToLower(RegistryOf(image))]
	return ok
}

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
	Env   map[string]string
	Token string
	// Cleanup 删除临时目录（nil = 没有要清理的）。
	Cleanup func()
	// Host 配置里的注册表主机（失败话术用；空 = 没配）。
	Host    string
	Problem string
}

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

func maskPullOutput(text string, token string) string {
	if token == "" || text == "" {
		return text
	}
	return secrets.MaskText(text, []string{token})
}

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
